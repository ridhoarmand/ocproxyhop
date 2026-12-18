package egress

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Trace is one verification of an egress through a slot's SOCKS port.
type Trace struct {
	OK    bool   `json:"ok"`
	Warp  string `json:"warp"`
	IP    string `json:"ip"`
	Error string `json:"error"`
}

// Ops is everything that touches usque or the network. Tests replace it.
type Ops interface {
	Start(slot string) error
	Stop(slot string)
	Running(slot string) bool
	// Register writes a new identity to configPath. The returned text is
	// usque's output, used to classify a failure.
	Register(configPath string) (string, error)
	Trace(port int, timeout time.Duration) Trace
	Target(port int, timeout time.Duration) error
}

// Config is the egress configuration (environment, see .env docs).
type Config struct {
	StateDir      string
	UpstreamsFile string
	StateFile     string

	UsqueBin      string
	SocksPort     int
	SocksPortAlt  int
	TraceURL      string
	TargetURL     string
	HTTP2         bool
	Insecure      bool
	UpstreamProxy string
	ShimPort      int

	HopDrain        time.Duration
	HotStandby      bool
	SpareIdentities int
	SpareRefillMin  time.Duration
	SpareMaxAge     time.Duration
	// ReconnectTries is how many times a hop restarts the idle slot's own
	// identity before it takes a new one: WARP hands out another /64 on
	// almost every reconnect, so most hops need no registration at all.
	ReconnectTries int
	// StandbyTries bounds the reconnects per check while the hot standby
	// looks for a fresh, preferred address.
	StandbyTries int
	// AvoidPrefixes are address prefixes passed over while another candidate
	// can still be tried (WARP's 2a09:bac1:... pool is four /64s shared by
	// everyone and is nearly always limited).
	AvoidPrefixes []string

	ControlHost    string
	ControlPort    int
	HopToken       string
	AllowNoToken   bool
	EnsureOK       time.Duration
	EnsureBad      time.Duration
	RepairLogEvery time.Duration
	SpareCheck     time.Duration
}

// RegisterBackoff is the escalating pause after a registration rate limit.
var RegisterBackoff = []time.Duration{10 * time.Minute, 20 * time.Minute, 30 * time.Minute}

func envStr(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
}

func envInt(name string, def int) int {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func envBool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func secs(n int) time.Duration { return time.Duration(n) * time.Second }

func splitList(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.ToLower(strings.TrimSpace(p)); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Avoided reports whether ip is in one of the AvoidPrefixes.
func (e *Egress) Avoided(ip string) bool {
	ip = strings.ToLower(ip)
	for _, p := range e.Cfg.AvoidPrefixes {
		if strings.HasPrefix(ip, p) {
			return true
		}
	}
	return false
}

// ConfigFromEnv reads the same variables the Python egress used.
func ConfigFromEnv() Config {
	dir := os.Getenv("WARP_STATE_DIR")
	if dir == "" {
		if base := strings.TrimSpace(os.Getenv("OC_PROXYHOP_STATE_DIR")); base != "" {
			dir = filepath.Join(base, "warp")
		} else {
			dir = "/var/lib/ocproxyhop/warp"
		}
	}
	port := envInt("MASQUE_SOCKS_PORT", 40000)
	return Config{
		StateDir:        dir,
		UpstreamsFile:   envStr("UPSTREAMS_FILE", filepath.Join(dir, "upstreams.json")),
		StateFile:       envStr("EGRESS_STATE_FILE", filepath.Join(dir, "egress-state.json")),
		UsqueBin:        envStr("USQUE_BIN", "usque"),
		SocksPort:       port,
		SocksPortAlt:    envInt("MASQUE_SOCKS_PORT_ALT", port+1),
		TraceURL:        envStr("TRACE_URL", "https://cloudflare.com/cdn-cgi/trace"),
		TargetURL:       envStr("TARGET_URL", "https://opencode.ai/"),
		HTTP2:           envBool("MASQUE_HTTP2"),
		Insecure:        envBool("MASQUE_INSECURE"),
		UpstreamProxy:   strings.TrimSpace(os.Getenv("MASQUE_UPSTREAM_PROXY")),
		ShimPort:        envInt("MASQUE_SHIM_PORT", 18081),
		HopDrain:        secs(max(0, envInt("HOP_DRAIN_S", 60))),
		HotStandby:      strings.ToLower(os.Getenv("HOT_STANDBY")) != "false",
		SpareIdentities: envInt("SPARE_IDENTITIES", 2),
		SpareRefillMin:  secs(envInt("SPARE_REFILL_MIN_S", 300)),
		SpareMaxAge:     secs(envInt("SPARE_MAX_AGE_S", 7*86400)),
		ReconnectTries:  max(0, envInt("RECONNECT_TRIES", 6)),
		StandbyTries:    max(1, envInt("STANDBY_TRIES", 4)),
		AvoidPrefixes:   splitList(envStr("AVOID_PREFIXES", "2a09:bac1:")),
		ControlHost:     envStr("CONTROL_HOST", "127.0.0.1"),
		ControlPort:     envInt("CONTROL_PORT", 18080),
		HopToken:        os.Getenv("HOP_TOKEN"),
		AllowNoToken:    os.Getenv("ALLOW_NO_HOP_TOKEN") == "1",
		EnsureOK:        secs(envInt("CONTROL_ENSURE_OK_S", 60)),
		EnsureBad:       secs(envInt("CONTROL_ENSURE_BAD_S", 10)),
		RepairLogEvery:  secs(envInt("CONTROL_REPAIR_LOG_EVERY_S", 600)),
		SpareCheck:      secs(envInt("SPARE_CHECK_S", 30)),
	}
}

// Egress owns the slots, the state file and the hop lock.
type Egress struct {
	Cfg   Config
	Ops   Ops
	Now   func() time.Time
	Sleep func(time.Duration)

	mu    sync.Mutex // hop / repair / drain
	regMu sync.Mutex // register-state.json read-modify-write

	lastRegister RegisterResult
}

// RegisterResult describes the last registration attempt.
type RegisterResult struct {
	OK    bool
	Kind  string // rate_limited, network, other
	Error string
}

// New returns an egress with real clocks.
func New(cfg Config, ops Ops) *Egress {
	return &Egress{Cfg: cfg, Ops: ops, Now: time.Now, Sleep: time.Sleep}
}

// ---------------------------------------------------------------------------
// Paths and files
// ---------------------------------------------------------------------------

func (e *Egress) masqueDir() string          { return filepath.Join(e.Cfg.StateDir, "masque") }
func (e *Egress) SlotDir(slot string) string { return filepath.Join(e.masqueDir(), "slot-"+slot) }

// SlotConfig is the usque config path of a slot.
func (e *Egress) SlotConfig(slot string) string { return filepath.Join(e.SlotDir(slot), "config.json") }
func (e *Egress) spareDir() string              { return filepath.Join(e.masqueDir(), "spare") }
func (e *Egress) registerStateFile() string {
	return filepath.Join(e.masqueDir(), "register-state.json")
}

// SlotPort is the local SOCKS port of a slot.
func (e *Egress) SlotPort(slot string) int {
	if slot == "b" {
		return e.Cfg.SocksPortAlt
	}
	return e.Cfg.SocksPort
}

// LoadState reads egress-state.json (missing file = defaults).
func (e *Egress) LoadState() *State {
	st := &State{}
	_ = readJSON(e.Cfg.StateFile, st)
	st.normalize(e.Now())
	return st
}

// SaveState writes egress-state.json atomically.
func (e *Egress) SaveState(st *State) {
	st.normalize(e.Now())
	if err := writeJSON(e.Cfg.StateFile, st); err != nil {
		logEvent("state_write_failed", "error", err.Error())
	}
}

// ConfigDevice64 is the /64 of the device address in a usque config.
func ConfigDevice64(path string) string {
	var doc struct {
		IPv6 string `json:"ipv6"`
	}
	if readJSON(path, &doc) != nil {
		return ""
	}
	return CanonEgress(doc.IPv6)
}

type upstreamsDoc struct {
	Mode          string                       `json:"mode"`
	AdvertiseHost string                       `json:"advertise_host"`
	Providers     map[string]map[string][]upst `json:"providers"`
}

type upst struct {
	Kind     string `json:"kind"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password"`
	Label    string `json:"label"`
}

// WriteUpstreams points the front proxy at port.
func (e *Egress) WriteUpstreams(port int) error {
	ups := []upst{}
	if port > 0 {
		ups = append(ups, upst{Kind: "socks5", Host: "127.0.0.1", Port: port, Label: "masque-1"})
	}
	return writeJSON(e.Cfg.UpstreamsFile, upstreamsDoc{
		Mode: "masque", AdvertiseHost: "127.0.0.1",
		Providers: map[string]map[string][]upst{"masque": {"upstreams": ups}},
	})
}

// UpstreamsPort is the port upstreams.json currently names (0 if none).
func (e *Egress) UpstreamsPort() int {
	var doc upstreamsDoc
	if readJSON(e.Cfg.UpstreamsFile, &doc) != nil {
		return 0
	}
	ups := doc.Providers["masque"]["upstreams"]
	if len(ups) == 0 {
		return 0
	}
	return ups[0].Port
}

func (e *Egress) syncUpstreams(slot string) {
	if e.UpstreamsPort() != e.SlotPort(slot) {
		_ = e.WriteUpstreams(e.SlotPort(slot))
	}
}

// MigrateLayout moves a pre-slot identity (masque/config.json) into slot a.
func (e *Egress) MigrateLayout() bool {
	legacy := filepath.Join(e.masqueDir(), "config.json")
	target := e.SlotConfig("a")
	if !fileExists(legacy) || fileExists(target) {
		return false
	}
	if os.MkdirAll(e.SlotDir("a"), 0o700) != nil || os.Rename(legacy, target) != nil {
		return false
	}
	for _, name := range []string{"usque.pid", "config.json.bak", "config.json.new"} {
		_ = os.Remove(filepath.Join(e.masqueDir(), name))
	}
	return true
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// InitState resets health at start; burnt registry, epoch and slot survive.
func (e *Egress) InitState(health string) (*State, bool) {
	migrated := e.MigrateLayout()
	st := e.LoadState()
	st.ActiveProvider = "masque"
	st.Health = health
	st.Drain = nil // no usque survives a restart
	st.Standby = nil
	e.SaveState(st)
	return st, migrated
}

// ---------------------------------------------------------------------------
// Registration, backoff, spares
// ---------------------------------------------------------------------------

// usque cannot parse Cloudflare's plain-text rate-limit page
// ("error code: 1015"), so its stderr reads "invalid character 'e'".
var (
	rateLimitMarkers = []string{"invalid character 'e'", "error code: 1015", "1015",
		"429", "too many requests", "rate limit"}
	networkMarkers = []string{"timeout", "timed out", "dial tcp", "no such host",
		"connection refused", "network is unreachable", "connection reset",
		"i/o timeout", "tls handshake"}
)

// ClassifyRegisterError maps usque output to rate_limited, network or other.
func ClassifyRegisterError(text string) string {
	low := strings.ToLower(text)
	for _, m := range rateLimitMarkers {
		if strings.Contains(low, m) {
			return "rate_limited"
		}
	}
	for _, m := range networkMarkers {
		if strings.Contains(low, m) {
			return "network"
		}
	}
	return "other"
}

// RegisterState is masque/register-state.json.
type RegisterState struct {
	BackoffUntil float64 `json:"backoff_until"`
	Level        int     `json:"level"`
	LastKind     string  `json:"last_kind"`
	LastError    string  `json:"last_error"`
	LastSpareAt  float64 `json:"last_spare_at"`
}

func (e *Egress) loadRegisterState() RegisterState {
	var st RegisterState
	_ = readJSON(e.registerStateFile(), &st)
	return st
}

// RegisterBackoffLeft is the remaining registration pause.
func (e *Egress) RegisterBackoffLeft() time.Duration {
	left := e.loadRegisterState().BackoffUntil - unix(e.Now())
	if left <= 0 {
		return 0
	}
	return time.Duration(left * float64(time.Second))
}

func (e *Egress) noteRegister(ok bool, kind, errText string) RegisterState {
	e.regMu.Lock()
	defer e.regMu.Unlock()
	st := e.loadRegisterState()
	if ok {
		st.Level, st.BackoffUntil, st.LastKind, st.LastError = 0, 0, "", ""
	} else {
		st.LastKind = kind
		st.LastError = tail(errText, 300)
		if kind == "rate_limited" {
			level := min(st.Level, len(RegisterBackoff)-1)
			st.BackoffUntil = unix(e.Now().Add(RegisterBackoff[level]))
			st.Level = level + 1
		}
	}
	_ = writeJSON(e.registerStateFile(), st)
	return st
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// Register writes a new identity to path and records the outcome.
func (e *Egress) Register(path string) bool {
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	// usque asks "overwrite? y/n" when the target exists; start clean.
	_ = os.Remove(path)
	out, err := e.Ops.Register(path)
	if err == nil && ConfigDevice64(path) != "" {
		e.lastRegister = RegisterResult{OK: true}
		e.noteRegister(true, "", "")
		return true
	}
	text := strings.TrimSpace(out)
	if text == "" && err != nil {
		text = err.Error()
	}
	if text == "" {
		text = "register produced no config"
	}
	kind := ClassifyRegisterError(text)
	e.lastRegister = RegisterResult{Kind: kind, Error: tail(text, 300)}
	_ = writeJSON(filepath.Join(e.masqueDir(), "last-register.json"), map[string]any{
		"error": tail(text, 500), "kind": kind, "ts": e.Now().Unix()})
	e.noteRegister(false, kind, text)
	return false
}

// SpareFiles lists spare identities, oldest first.
func (e *Egress) SpareFiles() []string {
	entries, err := os.ReadDir(e.spareDir())
	if err != nil {
		return nil
	}
	var out []string
	for _, ent := range entries {
		n := ent.Name()
		if strings.HasPrefix(n, "spare-") && strings.HasSuffix(n, ".json") {
			out = append(out, filepath.Join(e.spareDir(), n))
		}
	}
	sort.Strings(out)
	return out
}

// TakeSpare moves the oldest usable spare identity to dest.
func (e *Egress) TakeSpare(dest, avoid64 string) bool {
	now := e.Now()
	for _, p := range e.SpareFiles() {
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		dev := ConfigDevice64(p)
		if dev == "" || now.Sub(info.ModTime()) > e.Cfg.SpareMaxAge || (avoid64 != "" && dev == avoid64) {
			_ = os.Remove(p)
			continue
		}
		_ = os.MkdirAll(filepath.Dir(dest), 0o700)
		if os.Rename(p, dest) == nil {
			return true
		}
	}
	return false
}

// RefillResult is the outcome of one spare refill check.
type RefillResult struct {
	Action  string `json:"action"` // none, wait, backoff, added, failed
	Spares  int    `json:"spares"`
	Kind    string `json:"kind,omitempty"`
	Error   string `json:"error,omitempty"`
	Backoff int    `json:"backoff_s,omitempty"`
}

// RefillSpare registers one spare when the pool is short. It never takes
// the hop lock: it only writes into masque/spare and the register state.
func (e *Egress) RefillSpare() RefillResult {
	have := len(e.SpareFiles())
	if e.Cfg.SpareIdentities <= 0 || have >= e.Cfg.SpareIdentities {
		return RefillResult{Action: "none", Spares: have}
	}
	now := e.Now()
	e.regMu.Lock()
	st := e.loadRegisterState()
	if left := st.BackoffUntil - unix(now); left > 0 {
		e.regMu.Unlock()
		return RefillResult{Action: "backoff", Spares: have, Backoff: int(left)}
	}
	if unix(now)-st.LastSpareAt < e.Cfg.SpareRefillMin.Seconds() {
		e.regMu.Unlock()
		return RefillResult{Action: "wait", Spares: have}
	}
	st.LastSpareAt = unix(now)
	_ = writeJSON(e.registerStateFile(), st)
	e.regMu.Unlock()

	stamp := now.UnixMilli()
	tmp := filepath.Join(e.spareDir(), fmt.Sprintf(".new-%d.json", stamp))
	if !e.Register(tmp) {
		_ = os.Remove(tmp)
		return RefillResult{Action: "failed", Spares: have, Kind: e.lastRegister.Kind,
			Error: tail(e.lastRegister.Error, 200)}
	}
	if err := os.Rename(tmp, filepath.Join(e.spareDir(), fmt.Sprintf("spare-%d.json", stamp))); err != nil {
		return RefillResult{Action: "failed", Spares: have, Kind: "other", Error: err.Error()}
	}
	return RefillResult{Action: "added", Spares: have + 1}
}

// obtainIdentity puts a usable identity at dest: a spare first, else a
// registration. It returns the source ("spare", "register") or "" with an
// error kind.
func (e *Egress) obtainIdentity(dest, avoid64 string) (source, kind, errText string) {
	if e.TakeSpare(dest, avoid64) {
		return "spare", "", ""
	}
	if left := e.RegisterBackoffLeft(); left > 0 {
		return "", "rate_limited", fmt.Sprintf("WARP registration is rate limited; retry in %ds", int(left.Seconds()))
	}
	if e.Register(dest) {
		return "register", "", ""
	}
	kind = e.lastRegister.Kind
	if kind == "" {
		kind = "other"
	}
	errText = e.lastRegister.Error
	if errText == "" {
		errText = "registration failed"
	}
	return "", kind, tail(errText, 200)
}

// ---------------------------------------------------------------------------
// Repair, drain, hop
// ---------------------------------------------------------------------------

func (e *Egress) startAndWait(timeout time.Duration, slot string) Trace {
	if err := e.Ops.Start(slot); err != nil {
		return Trace{Error: "start usque failed: " + err.Error()}
	}
	deadline := e.Now().Add(timeout)
	last := Trace{Error: "not ready"}
	for e.Now().Before(deadline) {
		last = e.Ops.Trace(e.SlotPort(slot), 10*time.Second)
		if last.OK {
			return last
		}
		if !e.Ops.Running(slot) {
			return Trace{Error: "usque exited during startup"}
		}
		e.Sleep(500 * time.Millisecond)
	}
	return last
}

// finishDrain stops the previous slot once its window passed. Caller holds mu.
func (e *Egress) finishDrain(st *State, force bool) bool {
	if st.Drain == nil {
		return false
	}
	d := st.Drain
	if !validSlot(d.Slot) || d.Slot == st.ActiveSlot {
		st.Drain = nil
		return true
	}
	if !force && unix(e.Now()) < d.Until {
		return false
	}
	e.Ops.Stop(d.Slot)
	st.Drain = nil
	return true
}

// FinishDrain is for timers: it skips when a hop or repair is running.
func (e *Egress) FinishDrain() bool {
	if !e.mu.TryLock() {
		return false
	}
	defer e.mu.Unlock()
	st := e.LoadState()
	if e.finishDrain(st, false) {
		// The freed slot becomes the next hot standby right away.
		e.prepareStandby(st)
		e.SaveState(st)
		return true
	}
	return false
}

// EnsureResult is one reconcile outcome.
type EnsureResult struct {
	OK             bool   `json:"ok"`
	Action         string `json:"action"` // none, restart, register, failed, busy
	Source         string `json:"source,omitempty"`
	Egress         Trace  `json:"egress"`
	Error          string `json:"error,omitempty"`
	ErrorKind      string `json:"error_kind,omitempty"`
	RepairFailures int    `json:"repair_failures,omitempty"`
}

// HopLockWait is how long a hop waits for a running check or repair.
var HopLockWait = 60 * time.Second

// lockWait takes the hop lock, waiting up to d (real time).
func (e *Egress) lockWait(d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		if e.mu.TryLock() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// ErrBusy means another hop or repair holds the lock.
var ErrBusy = errors.New("another repair/hop is running")

// Ensure keeps the active slot healthy; a new identity after repeated failures.
func (e *Egress) Ensure(force bool) EnsureResult {
	if !e.mu.TryLock() {
		return EnsureResult{Action: "busy", Error: ErrBusy.Error()}
	}
	defer e.mu.Unlock()
	st := e.LoadState()
	slot := st.ActiveSlot
	port := e.SlotPort(slot)
	e.finishDrain(st, false)
	idle := OtherSlot(slot)
	standbyIdle := st.Standby != nil && st.Standby.Slot == idle
	if !standbyIdle {
		st.Standby = nil
	}
	if (st.Drain == nil || st.Drain.Slot != idle) && !standbyIdle && e.Ops.Running(idle) {
		e.Ops.Stop(idle) // leftover from a crashed hop
	}
	e.syncUpstreams(slot)

	current := Trace{Error: "usque not running"}
	if e.Ops.Running(slot) {
		current = e.Ops.Trace(port, 10*time.Second)
	}
	if current.OK && !force {
		if st.LastIP != "" && current.IP != "" && CanonEgress(st.LastIP) != CanonEgress(current.IP) {
			st.bumpEpoch()
		}
		st.Health, st.LastIP, st.RepairFailures, st.LastError = "healthy", current.IP, 0, ""
		st.ProviderCanon["masque"] = CanonEgress(current.IP)
		e.prepareStandby(st)
		e.SaveState(st)
		return EnsureResult{OK: true, Action: "none", Egress: current}
	}

	st.RepairFailures++
	st.LastRepairAt = unix(e.Now())
	// Publish the outage before usque stops so the front proxy holds CONNECTs.
	st.Health = "degraded"
	e.SaveState(st)

	cfgPath := e.SlotConfig(slot)
	after := Trace{Error: current.Error}
	if after.Error == "" {
		after.Error = "usque not running"
	}
	succeed := func(action, source string, t Trace, bump bool) EnsureResult {
		if bump || (st.LastIP != "" && t.IP != "" && CanonEgress(st.LastIP) != CanonEgress(t.IP)) {
			st.bumpEpoch()
		}
		st.Health, st.LastIP, st.RepairFailures, st.LastError, st.ActiveProvider = "healthy", t.IP, 0, "", "masque"
		st.ProviderCanon["masque"] = CanonEgress(t.IP)
		e.SaveState(st)
		return EnsureResult{OK: true, Action: action, Source: source, Egress: t}
	}

	// Step 1: same identity, fresh process.
	if fileExists(cfgPath) {
		e.Ops.Stop(slot)
		after = e.startAndWait(25*time.Second, slot)
		if after.OK {
			return succeed("restart", "", after, false)
		}
	}

	// Step 2: new identity (immediately on first boot: no config).
	errKind := ""
	if st.RepairFailures >= 2 || force || !fileExists(cfgPath) {
		staging := cfgPath + ".new"
		old64 := ConfigDevice64(cfgPath)
		source := ""
		for attempt := 1; attempt <= 4; attempt++ {
			var errText string
			source, errKind, errText = e.obtainIdentity(staging, old64)
			if source == "" {
				after = Trace{Error: errText}
				if errKind == "rate_limited" {
					break
				}
				continue
			}
			if n := ConfigDevice64(staging); n != "" && old64 != "" && n == old64 && attempt < 4 {
				source = ""
				continue
			}
			if err := os.Rename(staging, cfgPath); err != nil {
				source = ""
				after = Trace{Error: "installing config failed: " + err.Error()}
				continue
			}
			break
		}
		if source != "" {
			e.Ops.Stop(slot)
			after = e.startAndWait(35*time.Second, slot)
			if after.OK {
				return succeed("register", source, after, true)
			}
		}
	}

	st.Health = "degraded"
	st.LastError = tail(after.Error, 300)
	e.SaveState(st)
	return EnsureResult{OK: false, Action: "failed", Egress: after, Error: st.LastError,
		ErrorKind: errKind, RepairFailures: st.RepairFailures}
}

// HopResult is the /hop response body (field names match the Python egress).
type HopResult struct {
	OK               bool   `json:"ok"`
	Provider         string `json:"provider"`
	ActiveProvider   string `json:"active_provider"`
	OldIP            string `json:"old_ip"`
	NewIP            string `json:"new_ip"`
	OldPrefix        string `json:"old_prefix,omitempty"`
	NewPrefix        string `json:"new_prefix,omitempty"`
	Error            string `json:"error"`
	ErrorKind        string `json:"error_kind"`
	Attempts         int    `json:"attempts,omitempty"`
	UsedSpare        bool   `json:"used_spare"`
	Reconnects       int    `json:"reconnects,omitempty"`
	Registered       bool   `json:"registered,omitempty"`
	Standby          bool   `json:"standby,omitempty"`
	Slot             string `json:"slot,omitempty"`
	DrainS           int    `json:"drain_s,omitempty"`
	SwitchMS         int64  `json:"switch_ms,omitempty"`
	Device64Old      string `json:"device_64_old,omitempty"`
	Device64New      string `json:"device_64_new,omitempty"`
	RegisterBackoffS int    `json:"register_backoff_s,omitempty"`
}

// HopRequest is the optional /hop body.
type HopRequest struct {
	Reason  string  `json:"reason"`
	BackAt  float64 `json:"back_at"`
	BurntIP string  `json:"burnt_ip"`
}

// Hop is make-before-break: the new identity starts and is verified on the
// idle slot while the active slot keeps serving. Only a verified candidate
// is published; a failed one is stopped and the serving slot is untouched.
func (e *Egress) Hop(req HopRequest, maxTries int, drain time.Duration) HopResult {
	res := HopResult{Provider: "masque", ActiveProvider: "masque"}
	// A routine health check holds the lock for about a second; a user
	// wall must not be dropped because it landed in that window.
	if !e.lockWait(HopLockWait) {
		res.Error, res.ErrorKind = ErrBusy.Error(), "busy"
		return res
	}
	defer e.mu.Unlock()
	if maxTries <= 0 {
		maxTries = 4
	}
	now := e.Now()
	st := e.LoadState()
	switch req.Reason {
	case "limit", "hang", "user_wall", "startup_smoke":
		burnt := req.BurntIP
		if burnt == "" {
			burnt = st.LastIP
		}
		if burnt != "" {
			st.MarkBurnt(burnt, req.BackAt, now)
			e.SaveState(st)
		}
	}

	oldSlot := st.ActiveSlot
	newSlot := OtherSlot(oldSlot)
	oldPort, newPort := e.SlotPort(oldSlot), e.SlotPort(newSlot)
	old64 := ConfigDevice64(e.SlotConfig(oldSlot))
	oldIP := st.LastIP
	if e.Ops.Running(oldSlot) {
		if t := e.Ops.Trace(oldPort, 8*time.Second); t.IP != "" {
			oldIP = t.IP
		}
	}
	oldCanon := CanonEgress(oldIP)
	res.OldIP = oldIP
	started := time.Now()
	// Hot standby: the idle slot already runs a verified identity. Re-check
	// it (a shared address can be spent meanwhile) and switch at once.
	if sb := st.Standby; sb != nil && sb.Slot == newSlot && e.Ops.Running(newSlot) {
		st.Standby = nil
		t := e.Ops.Trace(newPort, 5*time.Second)
		if t.OK && (t.Warp == "on" || t.Warp == "plus") && t.IP != "" &&
			(oldCanon == "" || CanonEgress(t.IP) != oldCanon) && !st.IsBurnt(t.IP, now) &&
			e.Ops.Target(newPort, 8*time.Second) == nil {
			res.Attempts, res.Standby = 1, true
			if e.publishHop(st, &res, req, oldSlot, newSlot, oldCanon, old64, t, drain, now, started) {
				return res
			}
		}
	}
	// The idle slot may still drain the previous hop; that egress is gone
	// for good now, so free its port.
	e.Ops.Stop(newSlot)
	if st.Drain != nil && st.Drain.Slot == newSlot {
		st.Drain = nil
	}

	// Reconnect the idle slot's own identity first (a new /64 almost every
	// time, no registration). Only a missing or broken identity is replaced
	// by a spare or a registration, and that new one is then reconnected too.
	lastErr, errKind := "", ""
	newCfg := e.SlotConfig(newSlot)
	canReuse := false
	if d := ConfigDevice64(newCfg); d != "" && d != old64 {
		canReuse = true
	}
	reconnLeft, identLeft := e.Cfg.ReconnectTries, maxTries
	for attempt := 1; ; attempt++ {
		reuse := canReuse && reconnLeft > 0
		if !reuse && identLeft == 0 {
			break
		}
		res.Attempts = attempt
		if reuse {
			reconnLeft--
			res.Reconnects++
		} else {
			identLeft--
			source, kind, errText := e.obtainIdentity(newCfg, old64)
			if source == "" {
				lastErr, errKind = errText, kind
				if kind == "rate_limited" {
					break
				}
				continue
			}
			res.UsedSpare = res.UsedSpare || source == "spare"
			res.Registered = res.Registered || source == "register"
			new64 := ConfigDevice64(newCfg)
			if new64 != "" && old64 != "" && new64 == old64 && identLeft > 0 {
				lastErr, errKind = fmt.Sprintf("same device /64 (%s); trying another identity", new64), "same_64"
				canReuse = false
				continue
			}
			canReuse = true
		}
		lastTry := identLeft == 0 && (reconnLeft == 0 || !canReuse)
		after := e.startAndWait(35*time.Second, newSlot)
		newCanon := CanonEgress(after.IP)
		targetErr := "tunnel not up"
		if after.OK {
			targetErr = ""
			if err := e.Ops.Target(newPort, 12*time.Second); err != nil {
				targetErr = err.Error()
			}
		}
		burnt := st.IsBurnt(after.IP, now)
		avoided := e.Avoided(after.IP) && !lastTry
		if after.OK && (after.Warp == "on" || after.Warp == "plus") && targetErr == "" &&
			after.IP != "" && (oldCanon == "" || newCanon != oldCanon) && !burnt && !avoided {
			if e.publishHop(st, &res, req, oldSlot, newSlot, oldCanon, old64, after, drain, now, started) {
				return res
			}
			lastErr, errKind = res.Error, "other"
			break
		}
		e.Ops.Stop(newSlot)
		if !after.OK {
			canReuse = false // this identity does not come up: take another
		}
		tunnel := after.Error
		if tunnel == "" {
			tunnel = "ok"
		}
		target := targetErr
		if target == "" {
			target = "ok"
		}
		lastErr = fmt.Sprintf("new egress did not pass verification (warp=%q ip=%q tunnel=%s target=%s burnt=%t avoided=%t)",
			after.Warp, after.IP, tunnel, target, burnt, avoided)
		why := "verify"
		switch {
		case !after.OK || targetErr != "":
			why = "not_up"
		case burnt:
			why = "spent"
		case avoided:
			why = "avoided"
		case after.IP != "" && newCanon == oldCanon:
			why = "same_block"
		}
		logEvent("hop_candidate_rejected", "ip", after.IP, "why", why, "reconnect", reuse, "attempt", attempt)
		errKind = "verify"
	}
	if lastErr == "" {
		lastErr = "MASQUE hop failed"
	}
	if errKind == "" {
		errKind = "other"
	}
	st.LastError = tail(lastErr, 300)
	e.SaveState(st)
	res.Error, res.ErrorKind = lastErr, errKind
	res.RegisterBackoffS = int(e.RegisterBackoffLeft().Seconds())
	return res
}

// publishHop switches traffic to the verified new slot. Caller holds mu.
func (e *Egress) publishHop(st *State, res *HopResult, req HopRequest, oldSlot, newSlot, oldCanon, old64 string,
	t Trace, drain time.Duration, now time.Time, started time.Time) bool {
	if err := e.WriteUpstreams(e.SlotPort(newSlot)); err != nil {
		e.Ops.Stop(newSlot)
		res.Error = "writing upstreams failed: " + err.Error()
		return false
	}
	newCanon := CanonEgress(t.IP)
	if oldCanon != "" {
		st.MarkBurnt(oldCanon, req.BackAt, now)
	}
	st.ActiveSlot, st.ActiveProvider, st.Health = newSlot, "masque", "healthy"
	st.LastIP, st.LastError, st.RepairFailures = t.IP, "", 0
	st.ProviderCanon["masque"] = newCanon
	st.Standby = nil
	drainS := 0
	if drain > 0 && e.Ops.Running(oldSlot) {
		st.Drain = &Drain{Slot: oldSlot, Until: unix(now.Add(drain))}
		drainS = int(drain.Seconds())
	} else {
		e.Ops.Stop(oldSlot)
		st.Drain = nil
	}
	st.bumpEpoch()
	e.SaveState(st)
	res.OK = true
	res.NewIP, res.OldPrefix, res.NewPrefix = t.IP, oldCanon, newCanon
	res.Slot, res.DrainS = newSlot, drainS
	res.SwitchMS = time.Since(started).Milliseconds()
	res.Device64Old, res.Device64New = old64, ConfigDevice64(e.SlotConfig(newSlot))
	res.Error, res.ErrorKind = "", ""
	return true
}

// prepareStandby gets the idle slot ready for the next hop and verifies it,
// so the hop is a switch. It reconnects the idle slot's own identity (or a
// spare, never a new registration) until the address is fresh, not avoided
// and not the active one, up to StandbyTries per call. It runs from Ensure
// under mu and never touches the active slot.
func (e *Egress) prepareStandby(st *State) {
	if !e.Cfg.HotStandby || st.Drain != nil {
		return
	}
	idle := OtherSlot(st.ActiveSlot)
	now := e.Now()
	if sb := st.Standby; sb != nil {
		// Keep a running standby unless its address got spent meanwhile.
		if sb.Slot == idle && e.Ops.Running(idle) && !st.IsBurnt(sb.IP, now) {
			return
		}
		st.Standby = nil
	}
	if e.Ops.Running(idle) {
		e.Ops.Stop(idle)
	}
	active64 := ConfigDevice64(e.SlotConfig(st.ActiveSlot))
	cfg := e.SlotConfig(idle)
	if d := ConfigDevice64(cfg); d == "" || d == active64 {
		if !e.TakeSpare(cfg, active64) {
			return
		}
	}
	activeCanon := CanonEgress(st.LastIP)
	for i := 0; i < max(1, e.Cfg.StandbyTries); i++ {
		t := e.startAndWait(35*time.Second, idle)
		now = e.Now()
		if !t.OK {
			e.Ops.Stop(idle)
			return // broken identity: the next hop replaces it
		}
		if t.IP != "" && !st.IsBurnt(t.IP, now) && CanonEgress(t.IP) != activeCanon && !e.Avoided(t.IP) {
			st.Standby = &Standby{Slot: idle, IP: t.IP, Since: unix(now)}
			logEvent("standby_ready", "slot", idle, "ip", t.IP, "tries", i+1)
			return
		}
		logEvent("standby_candidate_rejected", "ip", t.IP, "try", i+1)
		e.Ops.Stop(idle)
	}
}

// Status is the /status body.
type Status struct {
	OK               bool               `json:"ok"`
	ActiveProvider   string             `json:"active_provider"`
	Health           string             `json:"health"`
	Egress           Trace              `json:"egress"`
	ActiveSlot       string             `json:"active_slot"`
	Draining         *string            `json:"draining"`
	Standby          *string            `json:"standby"`
	Spares           int                `json:"spares"`
	RegisterBackoffS int                `json:"register_backoff_s"`
	Burnt            map[string]float64 `json:"burnt"`
	Epoch            int                `json:"epoch"`
}

// LiveStatus probes the active slot. It never writes state: a probe that
// raced a hop must not roll the epoch or health back.
func (e *Egress) LiveStatus() Status {
	st := e.LoadState()
	slot := st.ActiveSlot
	t := Trace{Error: "usque not running"}
	if e.Ops.Running(slot) {
		t = e.Ops.Trace(e.SlotPort(slot), 10*time.Second)
	}
	health := "degraded"
	if t.OK {
		health = "healthy"
	}
	var draining *string
	if st.Drain != nil {
		d := st.Drain.Slot
		draining = &d
	}
	var standby *string
	if st.Standby != nil {
		sb := st.Standby.Slot
		standby = &sb
	}
	return Status{OK: t.OK, ActiveProvider: "masque", Health: health, Egress: t,
		ActiveSlot: slot, Draining: draining, Standby: standby, Spares: len(e.SpareFiles()),
		RegisterBackoffS: int(e.RegisterBackoffLeft().Seconds()),
		Burnt:            st.Burnt, Epoch: st.Epoch}
}
