// Package egress runs the WARP MASQUE egress: usque processes in two slots,
// make-before-break hops, spare identities, and the internal control API.
//
// State lives in WARP_STATE_DIR (default /var/lib/ocproxyhop/warp):
//
//	upstreams.json              read by the front proxy (active slot port)
//	egress-state.json           active slot, health, burnt /64 blocks, epoch
//	masque/slot-{a,b}/          one usque identity + process per slot
//	masque/spare/               pre-registered identities for the next hop
//	masque/register-state.json  registration backoff (Cloudflare rate limit)
//
// Fail-closed: if usque is not healthy the front proxy returns an error.
// There is no direct egress path.
package egress

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Slots are the two usque instances: one serving, one idle or draining.
var Slots = []string{"a", "b"}

// Drain is the previous slot that keeps serving in-flight relays after a hop.
type Drain struct {
	Slot  string  `json:"slot"`
	Until float64 `json:"until"`
}

// State is egress-state.json. Field names match the Python egress so a
// running volume upgrades in place.
type State struct {
	ActiveProvider string             `json:"active_provider"`
	Health         string             `json:"health"`
	Burnt          map[string]float64 `json:"burnt"`
	Epoch          int                `json:"epoch"`
	ProviderCanon  map[string]string  `json:"provider_canon"`
	RepairFailures int                `json:"repair_failures"`
	LastRepairAt   float64            `json:"last_repair_at"`
	LastIP         string             `json:"last_ip"`
	LastError      string             `json:"last_error"`
	ActiveSlot     string             `json:"active_slot"`
	Drain          *Drain             `json:"drain,omitempty"`
	// Standby is the idle slot already running a verified spare identity,
	// so the next hop is a switch instead of a cold start.
	Standby *Standby `json:"standby,omitempty"`
}

// Standby describes a pre-started, verified idle slot.
type Standby struct {
	Slot  string  `json:"slot"`
	IP    string  `json:"ip"`
	Since float64 `json:"since"`
}

func validSlot(s string) bool { return s == "a" || s == "b" }

// OtherSlot returns the idle slot for slot.
func OtherSlot(slot string) string {
	if slot == "b" {
		return "a"
	}
	return "b"
}

func unix(t time.Time) float64 { return float64(t.UnixNano()) / 1e9 }

// CanonEgress is the quota bucket key: IPv4 as-is, IPv6 as its /64.
func CanonEgress(ip string) string {
	clean := strings.TrimSpace(ip)
	clean = strings.TrimSuffix(strings.TrimPrefix(clean, "["), "]")
	if i := strings.IndexByte(clean, '%'); i >= 0 {
		clean = clean[:i]
	}
	if clean == "" {
		return ""
	}
	addr := net.ParseIP(clean)
	if addr == nil {
		if strings.Contains(clean, ":") {
			parts := strings.Split(clean, ":")
			if len(parts) > 4 {
				parts = parts[:4]
			}
			return strings.Join(parts, ":")
		}
		return clean
	}
	if v4 := addr.To4(); v4 != nil {
		return v4.String()
	}
	network := addr.Mask(net.CIDRMask(64, 128))
	return network.String()
}

// NextFreeReset is the next 01:05 UTC (OpenCode resets per-IP counters
// between 00:00 and 01:00 UTC).
func NextFreeReset(now time.Time) float64 {
	u := now.UTC()
	reset := time.Date(u.Year(), u.Month(), u.Day(), 1, 5, 0, 0, time.UTC)
	if !reset.After(u) {
		reset = reset.Add(24 * time.Hour)
	}
	return unix(reset)
}

func saneUntil(value float64, now time.Time) float64 {
	n := unix(now)
	if value == 0 || value <= n-60 || value > n+26*3600 {
		return NextFreeReset(now)
	}
	return value
}

// PruneBurnt drops expired buckets and keeps at most 400 entries.
func (s *State) PruneBurnt(now time.Time) {
	n := unix(now)
	type kv struct {
		k string
		v float64
	}
	var keep []kv
	for k, v := range s.Burnt {
		if k != "" && v > n {
			keep = append(keep, kv{k, v})
		}
	}
	sort.Slice(keep, func(i, j int) bool { return keep[i].v < keep[j].v })
	if len(keep) > 400 {
		keep = keep[len(keep)-400:]
	}
	s.Burnt = make(map[string]float64, len(keep))
	for _, e := range keep {
		s.Burnt[e.k] = e.v
	}
}

// MarkBurnt records a spent bucket until the next reset (or a sane until).
func (s *State) MarkBurnt(ip string, until float64, now time.Time) string {
	key := CanonEgress(ip)
	if key == "" {
		return ""
	}
	if s.Burnt == nil {
		s.Burnt = map[string]float64{}
	}
	s.Burnt[key] = saneUntil(until, now)
	s.PruneBurnt(now)
	return key
}

// IsBurnt reports whether ip's bucket is still spent.
func (s *State) IsBurnt(ip string, now time.Time) bool {
	key := CanonEgress(ip)
	if key == "" {
		return false
	}
	return s.Burnt[key] > unix(now)
}

func (s *State) bumpEpoch() { s.Epoch++ }

func (s *State) normalize(now time.Time) {
	if s.ActiveProvider == "" {
		s.ActiveProvider = "masque"
	}
	if s.Health == "" {
		s.Health = "degraded"
	}
	if s.Burnt == nil {
		s.Burnt = map[string]float64{}
	}
	if s.ProviderCanon == nil {
		s.ProviderCanon = map[string]string{}
	}
	if !validSlot(s.ActiveSlot) {
		s.ActiveSlot = "a"
	}
	s.PruneBurnt(now)
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// writeJSON writes atomically (temp file + fsync + rename).
func writeJSON(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".state-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}
