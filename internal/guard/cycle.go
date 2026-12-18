package guard

import (
	"math"
	"strings"
)

// CycleResult is one probe cycle outcome.
type CycleResult struct {
	Class            string
	HTTPStatus       int
	ModelUsed        string
	UsedStream       bool
	Hopped           bool
	HopOK            *bool
	NextDelay        float64
	LastWorkingModel string
	BackAt           float64
	SpentStreak      int
	HuntHops         int
	BudgetExhausted  bool
	// Followup: the egress is spent/hung and a hop is still pending; the
	// next probe is a budget-exempt "hunt" probe.
	Followup bool
}

func boolPtr(b bool) *bool { return &b }

// globalPauseHopAllowed: during a global-limit pause a switch costs only a
// reconnect, so one is allowed per GlobalPauseHopGap.
func (g *Guard) globalPauseHopAllowed(now float64) bool {
	st, c := g.St, g.Cfg
	if !st.GlobalPause || c.GlobalPauseHopGap <= 0 {
		return false
	}
	return st.LastHopAt == 0 || now-st.LastHopAt >= c.GlobalPauseHopGap
}

// Reroll hops before probing when a request already hit the free limit
// (source "user") or autosetup's smoke did ("smoke", no debounce).
// It returns nil when the reroll is skipped.
func (g *Guard) Reroll(now float64, source string, enforceGap bool) *bool {
	st, c := g.St, g.Cfg
	prefix, reason := "user_wall", "user_wall"
	switch source {
	case "smoke":
		prefix, reason = "startup_smoke", "startup_smoke"
	case "global":
		prefix, reason = "global_trial", "limit"
	}
	var userModel any
	if st.LastUserErrorModel != "" {
		userModel = st.LastUserErrorModel
	}
	skip := func(why string, kv ...any) *bool {
		g.log("warn", prefix+"_hop_skipped", append([]any{"reason", why, "user_model", userModel}, kv...)...)
		return nil
	}
	if enforceGap && st.LastHopAt != 0 && now-st.LastHopAt < c.UserWallMinGap {
		return skip("recent_hop", "since_hop_s", int(now-st.LastHopAt),
			"note", "a hop just ran; probing the current egress instead of burning another identity")
	}
	if st.LastFailureAt != 0 && now-st.LastFailureAt < c.Backoff {
		return skip("hop_backoff", "backoff_left_s", int(c.Backoff-(now-st.LastFailureAt)),
			"note", "the last hop failed; probing the current egress while the hop endpoint backs off")
	}
	if st.PauseUntil != 0 && now < st.PauseUntil && !g.globalPauseHopAllowed(now) {
		return skip("pause", "pause_left_s", int(st.PauseUntil-now), "resume_at", st.PauseUntil,
			"note", "the egress hunt is paused after repeated spent addresses; probing the current egress")
	}
	if st.HopBlockedUntil != 0 && now < st.HopBlockedUntil {
		return skip("register_rate_limited", "blocked_left_s", int(st.HopBlockedUntil-now),
			"note", "WARP registration is rate limited and no spare identity is left; probing the current egress")
	}
	if st.FailedHops >= c.MaxFailedHops {
		return skip("failed_hop_cap", "failed_hops", st.FailedHops,
			"note", "the failed-hop cap is reached; probing the current egress")
	}
	note := "a user request failed; getting a new egress before probing"
	why := "user_error"
	switch source {
	case "smoke":
		note, why = "the startup smoke hit the free limit; getting a new egress before probing", "smoke_limit"
	case "global":
		note, why = "global-limit pause: trying one new address in case the limit lifted", "global_trial"
	}
	if st.GlobalPause && st.PauseUntil != 0 && now < st.PauseUntil && source != "global" {
		note += " (global-limit pause: one try per GLOBAL_PAUSE_HOP_S)"
	}
	g.log("warn", prefix+"_reroll", "reason", why, "user_model", userModel, "note", note)
	ok, res := g.RequestHop(map[string]any{"reason": reason, "spent_streak": st.SpentStreak})
	oldPrefix := Prefix64(str(res["old_ip"]))
	RecordHopResult(st, ok, now, oldPrefix, 0, res)
	if ok && str(res["new_ip"]) != "" {
		st.CurrentCanon = Prefix64(str(res["new_ip"]))
	}
	g.save()
	level := "info"
	if !ok {
		level = "error"
	}
	g.recordHop(ok, oldPrefix, res, reason)
	g.log(level, "hop_result", append([]any{"ok", ok, "provider", res["provider"],
		"old_ip", res["old_ip"], "new_ip", res["new_ip"], "failed_hops", st.FailedHops,
		"hunt_hops", 1, "reason", reason}, HopResultDetails(res)...)...)
	return boolPtr(ok)
}

func (g *Guard) settle(now *float64, extra float64) {
	if g.RealClock {
		g.Sleep(g.Cfg.HuntSettle)
		*now = g.Now()
	} else {
		*now += g.Cfg.HuntSettle + extra
	}
}

// ProbeCycle probes OpenCode Free and hunts for a working egress.
//
// trigger "logs" (a user wall) and "smoke" (autosetup's smoke hit the limit)
// reroll first and probe the new egress; both are budget-exempt. "hunt" is
// a follow-up for a pending hop, also exempt. "periodic" counts against
// PROBE_DAILY_BUDGET.
func (g *Guard) ProbeCycle(lastWorkingModel, trigger, userModel string, now float64) CycleResult {
	st, c := g.St, g.Cfg
	var candidates []string
	add := func(m string) {
		if m == "" {
			return
		}
		for _, x := range candidates {
			if x == m {
				return
			}
		}
		candidates = append(candidates, m)
	}
	if userModel == "" {
		userModel = st.LastUserErrorModel
	}
	add(userModel)
	add(c.ProbeModel)
	add(lastWorkingModel)
	for _, m := range g.fetchFreeModels() {
		add(m)
	}
	reroll := trigger == "logs" || trigger == "smoke"
	source := "user"
	if trigger == "smoke" {
		source = "smoke"
	}
	// A scheduled check during a global-limit pause tries one new address.
	if !reroll && st.GlobalPause && st.PauseUntil != 0 && now < st.PauseUntil &&
		c.GlobalPauseTrial > 0 && g.globalPauseHopAllowed(now) {
		reroll, source = true, "global"
	}
	if len(candidates) == 0 {
		g.log("warn", "probe_model_missing", "note",
			"PROBE_MODEL is empty and /v1/models returned no oc/* model; probe skipped")
		res := CycleResult{Class: "unknown", NextDelay: c.ProbeInterval, LastWorkingModel: lastWorkingModel}
		if reroll {
			// Still actionable without a model: reroll now, verify later.
			if ok := g.Reroll(now, source, source == "user"); ok != nil {
				res.Hopped, res.HopOK, res.NextDelay = true, ok, c.ReprobeAfterHop
			}
		}
		return res
	}
	if ok, why := ProbeBudgetOK(c, st, now, trigger); !ok {
		g.log("warn", "probe_budget_exhausted", "note", why, "probes_today", st.ProbesToday)
		g.save()
		return CycleResult{Class: "unknown", LastWorkingModel: lastWorkingModel,
			NextDelay: math.Max(60, math.Floor(NextFreeReset(now)-now)), BudgetExhausted: true}
	}
	if trigger == "periodic" {
		st.ProbesToday++
	}
	if st.PauseUntil != 0 && now >= st.PauseUntil {
		st.FailedHops, st.SpentStreak, st.PauseUntil, st.StreakMinBackAt, st.GlobalPause = 0, 0, 0, 0, false
	}

	res := CycleResult{NextDelay: c.ProbeInterval}
	userWallHopped := false
	rateRetried := false
	followup := false
	var p ProbeResult

	// A user error means this egress already failed the user: reroll first,
	// then verify (openhop-style). The smoke is the same signal earlier.
	if reroll {
		if ok := g.Reroll(now, source, source == "user"); ok != nil {
			res.Hopped, res.HopOK, res.HuntHops = true, ok, 1
			userWallHopped = *ok
			if *ok {
				g.settle(&now, 0)
			}
		}
	}

	for {
		p = g.ProbeWithFallback(candidates)
		if p.Class == "upstream" && p.Status == 0 && strings.TrimSpace(p.Snippet) == "" {
			// No HTTP answer from a reachable 9Router: a hung egress, and a
			// hop is the only recovery.
			if g.checkHealth() {
				p.Class = "hang"
			}
		}
		if p.Class == "quota" {
			p.Class = "limit"
		}
		if p.Class == "hang" && p.Model != "" {
			// 9Router keeps the request alive until its own timeout and
			// writes the error row late; do not mistake it for a user wall.
			st.ProbeLateErrorUntil = now + math.Max(0, RouterUpstreamTimeout-c.ProbeTimeout) + 15
			st.ProbeLateErrorModel = p.Model
		}
		if (p.Class == "ok" || p.Class == "limit") && p.Model != "" {
			lastWorkingModel = p.Model
		}
		if p.Class == "ok" {
			st.SpentStreak, st.FailedHops, st.PauseUntil, st.StreakMinBackAt, st.GlobalPause = 0, 0, 0, 0, false
			st.OKStreak++
			g.save()
			res.NextDelay = math.Max(AdaptiveProbeInterval(c, st.OKStreak), float64(p.RetryAfter))
			var um any
			if st.LastUserErrorModel != "" {
				um = st.LastUserErrorModel
			}
			g.record(Record{Kind: "probe", Egress: st.CurrentCanon, Class: "ok", HTTP: p.Status,
				Model: p.Model, Trigger: trigger})
			g.log("info", "probe_ok", "http_status", p.Status, "model", p.Model, "stream", p.Stream,
				"ok_streak", st.OKStreak, "next_delay_s", int(res.NextDelay), "trigger", trigger, "user_model", um)
			switch trigger {
			case "logs":
				note := "the user request failed and the guard rerolled; this new egress answered the probe. " +
					"Retry the request. If this chat stays limited, start a new chat or switch free model."
				if !userWallHopped {
					note = "the user request failed but the reroll was debounced; this egress answered the probe. " +
						"Retry, or start a new chat if the same chat stays limited."
				}
				g.log("warn", "user_wall_egress_ok", "rerolled", userWallHopped, "user_model", um,
					"probe_model", p.Model, "note", note)
			case "smoke":
				g.log("warn", "startup_smoke_egress_ok", "rerolled", userWallHopped, "probe_model", p.Model,
					"note", "the autosetup smoke hit the free limit and the guard rerolled; this egress answered the probe. Retry the request.")
			}
			break
		}
		st.OKStreak = 0
		// Generic per-minute rate: wait and probe once more; hopping for
		// RPM only burns identities.
		if p.Class == "rate" && !rateRetried {
			rateRetried = true
			wait := 45.0
			if p.RetryAfter >= 30 && p.RetryAfter <= 60 {
				wait = float64(p.RetryAfter)
			}
			if p.BackAt != 0 && p.BackAt-now > 0 && p.BackAt-now <= c.WaitForBack {
				wait = math.Floor(p.BackAt-now) + 5
			}
			g.log("info", "rate_wait_reprobe", "wait_s", int(wait),
				"note", "generic per-minute rate: wait and probe once more; hop only if it persists or becomes quota")
			if g.RealClock {
				g.Sleep(wait)
				now = g.Now()
			} else {
				now += wait
			}
			continue
		}
		if p.Class == "rate" {
			g.log("warn", "rate_persisted", "note", "rate persisted after wait+reprobe; treated as a limit (hop allowed)")
			p.Class = "limit"
		}
		if p.Class == "limit" || p.Class == "blocked" || p.Class == "hang" {
			canonNow := st.CurrentCanon
			if canonNow == "" {
				canonNow = st.StreakCanon
			}
			// Same reset time on a new egress: the probe chat is limited,
			// not the IP. Rotate the session hint, no hop.
			if p.Class == "limit" && SessionBoundLimit(st, p.BackAt, canonNow) {
				st.ProbeSessionSeq++
				st.LastLimitBackAt, st.LastLimitCanon = 0, ""
				var ba any
				if p.BackAt != 0 {
					ba = p.BackAt
				}
				g.log("warn", "probe_session_bound", "note",
					"same reset time on a new egress: probe chat is limited; rotating probe session and re-probing without a hop",
					"back_at", ba, "probe_session_seq", st.ProbeSessionSeq)
				g.save()
				continue
			}
			st.LastLimitBackAt = p.BackAt
			st.LastLimitCanon = canonNow
			// The streak grows only after a successful hop or a new egress.
			if st.SpentStreak <= 0 {
				st.SpentStreak = 1
			} else if st.HopSinceLimit || (canonNow != "" && st.StreakCanon != "" && canonNow != st.StreakCanon) {
				st.SpentStreak++
			}
			st.HopSinceLimit = false
			st.LastLimitAt = now
			if p.BackAt > now && (st.StreakMinBackAt == 0 || p.BackAt < st.StreakMinBackAt) {
				st.StreakMinBackAt = p.BackAt
			}
			if canonNow != "" {
				st.StreakCanon = canonNow
			}
		}
		var ba any
		if p.BackAt != 0 {
			ba = p.BackAt
		}
		g.record(Record{Kind: "probe", Egress: st.CurrentCanon, Class: p.Class, HTTP: p.Status,
			BackAt: p.BackAt, Model: p.Model, Trigger: trigger})
		g.log("info", "probe", "classification", p.Class, "http_status", p.Status,
			"retry_after_s", p.RetryAfter, "back_at", ba, "spent_streak", st.SpentStreak,
			"model", p.Model, "stream", p.Stream, "candidates", candidates, "hunt_hops", res.HuntHops)
		res.NextDelay = math.Max(c.ProbeInterval, float64(p.RetryAfter))
		if p.Class != "limit" && p.Class != "proxy" && p.Class != "blocked" && p.Class != "hang" {
			break
		}
		// Quota returning shortly is waited for, not abandoned.
		if p.Class == "limit" && p.BackAt != 0 && p.BackAt-now > 0 && p.BackAt-now <= c.WaitForBack {
			res.NextDelay = math.Floor(p.BackAt-now) + 5
			g.log("info", "wait_for_back", "wait_s", int(res.NextDelay),
				"note", "egress quota returns soon; wait and probe again without hopping")
			g.save()
			break
		}
		// Several different addresses all limited, each returning long after
		// WaitForBack: the limit is not tied to one address right now (OpenCode
		// can cap free use globally). More hops would only burn identities, so
		// pause until the earliest reset; a user wall then is skipped too.
		if p.Class == "limit" && c.GlobalLimitAfter > 0 && st.SpentStreak >= c.GlobalLimitAfter &&
			st.StreakMinBackAt-now > c.WaitForBack {
			until := math.Min(st.StreakMinBackAt, now+3600) + 5
			st.PauseUntil = math.Max(st.PauseUntil, until)
			st.GlobalPause = true
			res.NextDelay = math.Ceil(st.PauseUntil - now)
			followup = true
			g.record(Record{Kind: "global_pause", Egress: st.CurrentCanon, PauseS: res.NextDelay})
			if t := c.globalTrialEvery(); t > 0 && t < res.NextDelay {
				res.NextDelay = t // a trial on a new address before the pause ends
			}
			g.log("warn", "free_limit_global", "spent_streak", st.SpentStreak,
				"resume_in_s", int(res.NextDelay), "resume_at", st.PauseUntil, "note",
				"every new address is limited too, so the limit is not per address right now; "+
					"pausing the hunt until the earliest reset, with a trial on a new address every GLOBAL_PAUSE_TRIAL_S",
				"next_trial_s", int(res.NextDelay))
			g.save()
			break
		}
		if (p.Class == "limit" || p.Class == "hang") && st.SpentStreak >= c.MaxFailedHops {
			pause := c.Backoff
			if st.StreakMinBackAt > now {
				pause = math.Max(pause, math.Min(st.StreakMinBackAt-now, 3600))
			}
			st.PauseUntil = now + pause
			g.log("error", "spent_pause", "note", "spent/hung egresses in a row; pausing before the next hunt",
				"spent_streak", st.SpentStreak, "pause_s", int(pause), "resume_at", st.PauseUntil)
		}
		allowed, reason := DecideHop(p.Class, st, c, now)
		if !allowed && strings.HasPrefix(reason, "cooldown") {
			if wait := ShortCooldownLeft(st, c, now); wait > 0 {
				g.log("info", "hop_wait_cooldown", "wait_s", math.Round(wait*10)/10,
					"note", "the egress is spent and the hunt cooldown ends in seconds; waiting instead of ending the cycle")
				if g.RealClock {
					g.Sleep(wait + 0.5)
					now = g.Now()
				} else {
					now += wait + 0.5
				}
				allowed, reason = DecideHop(p.Class, st, c, now)
			}
		}
		if !allowed {
			// Follow up only on blockers that end by themselves soon; a
			// pause or the failed-hop cap must not become a probe loop.
			followup = strings.HasPrefix(reason, "cooldown") || strings.HasPrefix(reason, "backoff") ||
				strings.HasPrefix(reason, "WARP registration")
			g.log("warn", "hop_skipped", "reason", reason, "body", truncate(p.Snippet, 200))
			hunting := c.hunting(st, now)
			backoffLeft := 0.0
			if st.LastFailureAt != 0 {
				backoffLeft = c.Backoff - (now - st.LastFailureAt)
			}
			blockedLeft := 0.0
			if st.HopBlockedUntil != 0 {
				blockedLeft = st.HopBlockedUntil - now
			}
			pauseLeft := 0.0
			if st.PauseUntil != 0 && now < st.PauseUntil {
				pauseLeft = st.PauseUntil - now
			}
			switch {
			case pauseLeft > 0:
				// Wait for the pause (or the next global-limit trial); probing
				// the same spent address every few seconds only burns the
				// daily probe budget.
				res.NextDelay = math.Floor(pauseLeft) + 1
				if t := c.globalTrialEvery(); st.GlobalPause && t > 0 && t < res.NextDelay {
					res.NextDelay = t
				}
			case blockedLeft > 0:
				res.NextDelay = math.Floor(blockedLeft) + 1
			case backoffLeft > 0 && !hunting:
				res.NextDelay = math.Max(1, math.Floor(backoffLeft))
			default:
				waits := []float64{c.HuntGap}
				if st.PauseUntil != 0 && now < st.PauseUntil {
					waits = append(waits, math.Floor(st.PauseUntil-now))
				}
				if blockedLeft > 0 {
					waits = append(waits, math.Floor(blockedLeft))
				}
				if st.LastHopAt != 0 {
					waits = append(waits, math.Floor(c.Cooldown-(now-st.LastHopAt)))
				}
				best := 0.0
				for _, w := range waits {
					if w > 0 && (best == 0 || w < best) {
						best = w
					}
				}
				if best == 0 {
					best = c.HuntGap
				}
				res.NextDelay = math.Max(1, best)
			}
			g.save()
			break
		}
		g.log("warn", "limit_detected", "body", truncate(p.Snippet, 200))
		reasonOut := p.Class
		if p.Class == "limit" || p.Class == "blocked" {
			reasonOut = "limit"
		}
		ok, hr := g.RequestHop(map[string]any{"reason": reasonOut, "back_at": p.BackAt,
			"spent_streak": st.SpentStreak})
		res.Hopped, res.HopOK = true, boolPtr(ok)
		res.HuntHops++
		oldPrefix := Prefix64(str(hr["old_ip"]))
		RecordHopResult(st, ok, now, oldPrefix, p.BackAt, hr)
		// Backfill the egress canon for the first limit after a start.
		if ok && oldPrefix != "" && st.LastLimitBackAt != 0 && st.LastLimitCanon == "" {
			st.LastLimitCanon = oldPrefix
		}
		if ok && str(hr["new_ip"]) != "" {
			st.CurrentCanon = Prefix64(str(hr["new_ip"]))
		}
		g.save()
		level := "info"
		if !ok {
			level = "error"
		}
		g.recordHop(ok, oldPrefix, hr, reasonOut)
		g.log(level, "hop_result", append([]any{"ok", ok, "provider", hr["provider"],
			"old_ip", hr["old_ip"], "new_ip", hr["new_ip"], "failed_hops", st.FailedHops,
			"hunt_hops", res.HuntHops}, HopResultDetails(hr)...)...)
		if !ok {
			if st.FailedHops >= c.MaxFailedHops {
				g.log("error", "hop_gave_up", "note", "failed-hop cap reached; guard stops hopping, probing continues")
			}
			res.NextDelay = c.Backoff
			break
		}
		rateRetried = false
		if res.HuntHops >= c.MaxHuntHops {
			res.NextDelay = c.ReprobeAfterHop
			break
		}
		g.settle(&now, c.HuntGap)
	}

	switch p.Class {
	case "auth":
		g.log("error", "probe_auth_failed", "note", "check NINE_ROUTER_API_KEY / REQUIRE_API_KEY; no hop performed")
	case "gate":
		g.log("error", "probe_gate_rejected", "note",
			"FreeTierError/OpenCode gate rejected the request shape; IP rotation cannot fix this - check the 9Router/executor version",
			"body", truncate(p.Snippet, 200))
	case "hang":
		trace := map[string]any{}
		if g.RealClock {
			trace = asMap(g.egressStatus()["egress"])
		}
		g.log("warn", "probe_hang", "http_status", p.Status, "trace_ok", trace["ok"],
			"trace_ip", nilIfEmpty(trace["ip"]), "trace_error", nilIfEmpty(trace["error"]),
			"note", "the probe got no HTTP response from a reachable 9Router; the egress tunnel is hung. "+
				"The next allowed hop rerolls it. If this repeats while the trace URL stays healthy, set MASQUE_HTTP2=1.")
	case "upstream":
		g.log("warn", "probe_upstream_error", "http_status", p.Status)
	case "unavailable":
		g.log("error", "probe_models_unavailable", "note",
			"all free model candidates returned unavailable; no hop performed - check the OpenCode Free lineup in the 9Router dashboard",
			"body", truncate(p.Snippet, 200))
	}
	res.Class, res.HTTPStatus, res.ModelUsed, res.UsedStream = p.Class, p.Status, p.Model, p.Stream
	res.LastWorkingModel, res.BackAt, res.SpentStreak = lastWorkingModel, p.BackAt, st.SpentStreak
	res.Followup = followup || (res.Hopped && (p.Class == "limit" || p.Class == "hang" ||
		p.Class == "proxy" || p.Class == "blocked"))
	return res
}

func nilIfEmpty(v any) any {
	if v == nil || str(v) == "" {
		return nil
	}
	return v
}

func (g *Guard) recordHop(ok bool, oldPrefix string, res map[string]any, reason string) {
	standby, _ := res["standby"].(bool)
	spare, _ := res["used_spare"].(bool)
	registered, _ := res["registered"].(bool)
	g.record(Record{Kind: "hop", Egress: oldPrefix, NewEgr: Prefix64(str(res["new_ip"])), OK: boolPtr(ok),
		SwitchMS: toFloat(res["switch_ms"]), Standby: standby, Spare: spare,
		Reconnects: int(toFloat(res["reconnects"])), Registered: registered,
		ErrKind: str(res["error_kind"]), Reason: reason})
}
