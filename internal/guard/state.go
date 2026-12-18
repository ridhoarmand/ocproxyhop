package guard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// HopState is guard/state.json. JSON names match the Python guard.
type HopState struct {
	LastHopAt     float64            `json:"last_hop_at"`
	LastFailureAt float64            `json:"last_failure_at"`
	FailedHops    int                `json:"failed_hops"`
	TotalHops     int                `json:"total_hops"`
	BurntUntil    map[string]float64 `json:"burnt_until"`
	// BurntPrefixes mirrors BurntUntil's keys (old list format).
	BurntPrefixes []string `json:"burnt_prefixes"`
	LastOKHopAt   float64  `json:"last_ok_hop_at"`
	SpentStreak   int      `json:"spent_streak"`
	PauseUntil    float64  `json:"pause_until"`
	// GlobalPause marks PauseUntil as a global-limit pause (not a spent streak).
	GlobalPause  bool   `json:"global_pause,omitempty"`
	CurrentCanon string `json:"current_canon"`
	OKStreak     int    `json:"ok_streak"`
	ProbesToday  int    `json:"probes_today"`
	// ProbeDay is the UTC date "YYYY-MM-DD" of the probe budget.
	ProbeDay         string   `json:"probe_day"`
	WatchdogDegraded bool     `json:"watchdog_degraded"`
	LastWatchdogAt   float64  `json:"last_watchdog_at"`
	SeenErrorIDs     []string `json:"seen_error_ids"`
	LastProbeEndAt   float64  `json:"last_probe_end_at"`
	// A probe cut at PROBE_TIMEOUT_S still runs inside 9Router until its
	// 120 s timeout; its late error row must not count as a user wall.
	ProbeLateErrorUntil float64 `json:"probe_late_error_until"`
	ProbeLateErrorModel string  `json:"probe_late_error_model"`
	LogsPollOKAt        float64 `json:"logs_poll_ok_at"`
	HopSinceLimit       bool    `json:"hop_since_limit"`
	LastLimitAt         float64 `json:"last_limit_at"`
	StreakCanon         string  `json:"streak_canon"`
	// The same reset time on a different egress means the probe chat is
	// limited, not the IP; the probe session hint then rotates.
	LastLimitBackAt    float64 `json:"last_limit_back_at"`
	LastLimitCanon     string  `json:"last_limit_canon"`
	ProbeSessionSeq    int     `json:"probe_session_seq"`
	LastUserErrorModel string  `json:"last_user_error_model"`
	// The egress reported WARP registration is rate limited with no spare
	// identity left: hops cannot succeed before this time.
	HopBlockedUntil float64 `json:"hop_blocked_until"`
	// StreakMinBackAt is the earliest quota return seen in the current
	// spent streak.
	StreakMinBackAt float64 `json:"streak_min_back_at"`
}

func epoch(t time.Time) float64 { return float64(t.UnixNano()) / 1e9 }

// NextFreeReset is 01:05 UTC today, or tomorrow when already past.
func NextFreeReset(now float64) float64 {
	t := time.Unix(int64(now), 0).UTC()
	reset := time.Date(t.Year(), t.Month(), t.Day(), 1, 5, 0, 0, time.UTC)
	if epoch(reset) <= now {
		reset = reset.Add(24 * time.Hour)
	}
	return epoch(reset)
}

// PruneBurnt drops expired buckets and mirrors the key list.
func (s *HopState) PruneBurnt(now float64) {
	keep := map[string]float64{}
	for k, v := range s.BurntUntil {
		if v > now {
			keep[k] = v
		}
	}
	s.BurntUntil = keep
	s.BurntPrefixes = sortedKeys(keep, 200)
}

func sortedKeys(m map[string]float64, limit int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return m[keys[i]] < m[keys[j]] })
	if len(keys) > limit {
		keys = keys[len(keys)-limit:]
	}
	return keys
}

// MarkBurnt records a spent prefix until the next reset (or a sane until).
func (s *HopState) MarkBurnt(prefix string, until, now float64) {
	if prefix == "" {
		return
	}
	s.PruneBurnt(now)
	expiry := NextFreeReset(now)
	if until > 0 && now < until && until <= expiry+3600 {
		expiry = until
	}
	if s.BurntUntil == nil {
		s.BurntUntil = map[string]float64{}
	}
	s.BurntUntil[prefix] = expiry
	if len(s.BurntUntil) > 200 {
		keep := map[string]float64{}
		for _, k := range sortedKeys(s.BurntUntil, 200) {
			keep[k] = s.BurntUntil[k]
		}
		s.BurntUntil = keep
	}
	s.BurntPrefixes = sortedKeys(s.BurntUntil, 200)
}

// IsBurnt reports whether prefix is still spent.
func (s *HopState) IsBurnt(prefix string, now float64) bool {
	return s.BurntUntil[prefix] > now
}

// LoadState reads state.json; a missing or corrupt file is a fresh state.
func LoadState(path string, now float64) *HopState {
	st := &HopState{}
	data, err := os.ReadFile(path)
	if err == nil && json.Unmarshal(data, st) != nil {
		st = &HopState{}
	}
	if len(st.BurntUntil) == 0 && len(st.BurntPrefixes) > 0 {
		// Old list format: prefixes without expiry -> next reset.
		st.BurntUntil = map[string]float64{}
		for _, p := range st.BurntPrefixes {
			if p != "" {
				st.BurntUntil[p] = NextFreeReset(now)
			}
		}
	}
	if st.BurntUntil == nil {
		st.BurntUntil = map[string]float64{}
	}
	if len(st.SeenErrorIDs) > 50 {
		st.SeenErrorIDs = st.SeenErrorIDs[len(st.SeenErrorIDs)-50:]
	}
	st.PruneBurnt(now)
	return st
}

// SaveState writes state.json atomically (temp + fsync + rename).
func SaveState(path string, st *HopState) error {
	if len(st.SeenErrorIDs) > 50 {
		st.SeenErrorIDs = st.SeenErrorIDs[len(st.SeenErrorIDs)-50:]
	}
	if st.SeenErrorIDs == nil {
		st.SeenErrorIDs = []string{}
	}
	st.BurntPrefixes = sortedKeys(st.BurntUntil, 200)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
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
