package guard

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// SessionBoundLimit is true when the same reset time follows a different
// egress: OpenCode bound the limit to the probe chat, not the IP.
func SessionBoundLimit(st *HopState, backAt float64, currentCanon string) bool {
	return backAt != 0 && st.LastLimitBackAt != 0 &&
		math.Abs(backAt-st.LastLimitBackAt) <= 5 &&
		currentCanon != "" && st.LastLimitCanon != "" && currentCanon != st.LastLimitCanon
}

func (c Config) hunting(st *HopState, now float64) bool {
	return st.LastOKHopAt != 0 && now-st.LastOKHopAt <= c.Rewall
}

// DecideHop decides whether a hop may run now: (allowed, reason).
//
// A limit within REWALL of a successful hop means the new egress is spent
// ("hunting"); the cooldown shortens to HUNT_GAP. Pauses, the failed-hop
// cap and a registration rate limit block hops.
func DecideHop(classification string, st *HopState, c Config, now float64) (bool, string) {
	if classification == "quota" {
		classification = "limit"
	}
	switch classification {
	case "limit", "proxy", "blocked", "hang":
	default:
		return false, fmt.Sprintf("classification=%s, not limit/proxy/blocked/hang", classification)
	}
	// An expired pause clears the latch and allows a trial hop.
	if st.PauseUntil != 0 && now >= st.PauseUntil {
		st.FailedHops, st.SpentStreak, st.PauseUntil, st.StreakMinBackAt, st.GlobalPause = 0, 0, 0, 0, false
	}
	if st.PauseUntil != 0 && now < st.PauseUntil {
		return false, fmt.Sprintf("paused after spent streak (%ds left)", int(st.PauseUntil-now))
	}
	if st.FailedHops >= c.MaxFailedHops {
		return false, fmt.Sprintf("%d consecutive failed hops (cap %d)", st.FailedHops, c.MaxFailedHops)
	}
	if st.HopBlockedUntil != 0 && now < st.HopBlockedUntil {
		return false, fmt.Sprintf("WARP registration rate limited, no spare identity (%ds left)",
			int(st.HopBlockedUntil-now))
	}
	cooldown := c.Cooldown
	hunting := c.hunting(st, now)
	if hunting {
		cooldown = c.HuntGap
	}
	if since := now - st.LastHopAt; st.LastHopAt != 0 && since < cooldown {
		return false, fmt.Sprintf("cooldown (%ds left)", int(cooldown-since))
	}
	if since := now - st.LastFailureAt; st.LastFailureAt != 0 && since < c.Backoff && !hunting {
		return false, fmt.Sprintf("backoff after failure (%ds left)", int(c.Backoff-since))
	}
	return true, "limit detected, cooldown/backoff passed"
}

// ShortCooldownLeft is the hunt cooldown left when it is short enough to
// wait out inside the cycle (0 otherwise). Ending the cycle on "cooldown
// (0s left)" once stalled the hunt behind the daily probe budget.
func ShortCooldownLeft(st *HopState, c Config, now float64) float64 {
	if st.PauseUntil != 0 && now < st.PauseUntil {
		return 0
	}
	if st.HopBlockedUntil != 0 && now < st.HopBlockedUntil {
		return 0
	}
	if st.FailedHops >= c.MaxFailedHops || st.LastHopAt == 0 {
		return 0
	}
	cooldown := c.Cooldown
	if c.hunting(st, now) {
		cooldown = c.HuntGap
	}
	left := cooldown - (now - st.LastHopAt)
	if left > 0 && left <= c.HuntGap+1 {
		return left
	}
	return 0
}

// RecordHopResult books a hop outcome. A hop refused for a registration
// rate limit or a busy lock is not a failed egress: it does not count
// toward the cap, and a rate limit blocks hops until the backoff ends.
func RecordHopResult(st *HopState, ok bool, now float64, oldPrefix string, backAt float64, res map[string]any) {
	kind, _ := res["error_kind"].(string)
	st.LastHopAt = now
	st.TotalHops++
	if !ok && (kind == "rate_limited" || kind == "busy") {
		if kind == "rate_limited" {
			wait := toFloat(res["register_backoff_s"])
			st.HopBlockedUntil = now + math.Max(60, wait)
		}
		return
	}
	if ok {
		st.HopBlockedUntil = 0
		st.FailedHops = 0
		st.LastOKHopAt = now
		st.HopSinceLimit = true
		if oldPrefix != "" {
			st.MarkBurnt(oldPrefix, backAt, now)
		}
		return
	}
	st.FailedHops++
	st.LastFailureAt = now
}

// AdaptiveProbeInterval grows while healthy (600 -> 900 -> ... cap).
func AdaptiveProbeInterval(c Config, okStreak int) float64 {
	capS := math.Max(c.ProbeInterval, c.ProbeIntervalMax)
	return math.Floor(math.Min(capS, c.ProbeInterval*(1+0.5*float64(max(0, okStreak)))))
}

// ProbeBudgetOK applies PROBE_DAILY_BUDGET to idle periodic probes only;
// user walls, the startup smoke and hunt follow-ups are exempt.
func ProbeBudgetOK(c Config, st *HopState, now float64, kind string) (bool, string) {
	today := time.Unix(int64(now), 0).UTC().Format("2006-01-02")
	if st.ProbeDay != today {
		st.ProbeDay, st.ProbesToday = today, 0
	}
	if kind != "periodic" {
		return true, ""
	}
	if c.ProbeDailyBudget > 0 && st.ProbesToday >= c.ProbeDailyBudget {
		return false, fmt.Sprintf("daily probe budget exhausted (%d/%d); probing resumes after the 00:00 UTC reset",
			st.ProbesToday, c.ProbeDailyBudget)
	}
	return true, ""
}

// HopResultDetails picks the /hop fields worth logging in hop_result.
func HopResultDetails(res map[string]any) []any {
	var out []any
	for _, k := range []string{"error", "error_kind", "attempts", "used_spare", "reconnects", "registered", "standby", "slot",
		"switch_ms", "register_backoff_s"} {
		v, ok := res[k]
		if !ok || v == nil || v == "" {
			continue
		}
		if k == "error" {
			v = truncate(fmt.Sprint(v), 300)
		}
		out = append(out, k, v)
	}
	if raw, ok := res["raw"]; ok {
		if _, has := res["error"]; !has || res["error"] == "" {
			out = append(out, "error", truncate(fmt.Sprint(raw), 300))
		}
	}
	return out
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func toFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case string:
		var f float64
		_, _ = fmt.Sscan(strings.TrimSpace(x), &f)
		return f
	}
	return 0
}
