package guard

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const t0 = 1_764_547_200.0 // 2025-12-01T00:00:00Z

type logged struct {
	event string
	kv    map[string]any
}

type harness struct {
	t      *testing.T
	g      *Guard
	now    float64
	events []logged
	hops   []map[string]any
	probes []ProbeResult
	seqs   []int
	hopOK  bool
	hopRes map[string]any
}

func newHarness(t *testing.T, probes ...ProbeResult) *harness {
	t.Helper()
	h := &harness{t: t, now: t0, probes: probes, hopOK: true}
	cfg := Defaults()
	cfg.ProbeModel = "oc/x-free"
	cfg.StateFile = filepath.Join(t.TempDir(), "state.json")
	h.g = &Guard{Cfg: cfg, St: &HopState{BurntUntil: map[string]float64{}},
		Now:   func() float64 { return h.now },
		Sleep: func(s float64) { h.now += s },
		Log: func(_ string, event string, kv ...any) {
			m := map[string]any{}
			for i := 0; i+1 < len(kv); i += 2 {
				m[fmt.Sprint(kv[i])] = kv[i+1]
			}
			h.events = append(h.events, logged{event, m})
		},
		FetchModels: func() []string { return nil },
		CheckHealth: func() bool { return true },
		HTTP: func(string, string, map[string]string, []byte, time.Duration) (int, string, http.Header) {
			return 0, "", nil
		},
	}
	h.g.Probe = func(model string, stream bool) ProbeResult {
		h.seqs = append(h.seqs, h.g.St.ProbeSessionSeq)
		if len(h.probes) == 0 {
			t.Fatalf("unexpected probe (%s stream=%v)", model, stream)
		}
		p := h.probes[0]
		h.probes = h.probes[1:]
		return p
	}
	h.g.Hop = func(payload map[string]any) (bool, map[string]any) {
		h.hops = append(h.hops, payload)
		if h.hopRes != nil {
			return h.hopOK, h.hopRes
		}
		n := len(h.hops)
		return h.hopOK, map[string]any{"ok": h.hopOK, "old_ip": fmt.Sprintf("2a09:bac5:%d::1", n),
			"new_ip": fmt.Sprintf("2a09:bac5:%d::1", n+1)}
	}
	return h
}

func (h *harness) names() []string {
	var out []string
	for _, e := range h.events {
		out = append(out, e.event)
	}
	return out
}

func (h *harness) has(event string) bool {
	for _, e := range h.events {
		if e.event == event {
			return true
		}
	}
	return false
}

func (h *harness) first(event string) map[string]any {
	for _, e := range h.events {
		if e.event == event {
			return e.kv
		}
	}
	h.t.Fatalf("no %s event in %v", event, h.names())
	return nil
}

var (
	pOK    = ProbeResult{Class: "ok", Status: 200, Snippet: "{}"}
	pLimit = ProbeResult{Class: "limit", Status: 429, Snippet: "FreeUsageLimitError"}
)

// ---------------------------------------------------------------- classify

func TestClassifyResponse(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   string
	}{
		{200, `{"choices":[]}`, "ok"},
		{429, "", "limit"},
		{400, `{"error":{"message":"Free usage limit reached"}}`, "limit"},
		{403, "quota exceeded", "limit"},
		{401, "API key required", "auth"},
		{403, "forbidden", "auth"},
		{502, "bad gateway", "upstream"},
		{0, "", "upstream"},
		{418, "teapot", "unknown"},
		{400, `{"error":"Model is unavailable"}`, "unavailable"},
		{400, "ModelProtocolUnsupported", "unavailable"},
		{404, "model not found", "unavailable"},
		{429, `{"type":"FreeUsageLimitError","message":"Rate limit exceeded"}`, "limit"},
		{502, "Proxy required but failed (strictProxy=true)", "proxy"},
		{401, "FreeTierError: can only be used from within OpenCode", "gate"},
		{200, `data: {"error":{"type":"FreeUsageLimitError"}}`, "limit"},
		{200, `data: {"choices":[{"delta":{"content":"OK"}}]}`, "ok"},
		{429, "Too Many Requests", "rate"},
		{403, "Just a moment... cloudflare", "blocked"},
	}
	for _, c := range cases {
		if got := ClassifyResponse(c.status, c.body); got != c.want {
			t.Errorf("ClassifyResponse(%d, %q) = %s, want %s", c.status, c.body, got, c.want)
		}
	}
}

func TestUnavailableNeverHops(t *testing.T) {
	if ok, _ := DecideHop("unavailable", &HopState{}, Defaults(), t0); ok {
		t.Fatal("unavailable must not hop")
	}
}

func TestChooseFreeModels(t *testing.T) {
	ids := []string{"kr/x", "oc/deepseek-v4-flash-free", "oc/big-pickle", "oc/glm-free", "oc/paid"}
	got := ChooseFreeModels(ids)
	want := []string{"oc/big-pickle", "oc/glm-free", "oc/deepseek-v4-flash-free", "oc/paid"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v want %v", got, want)
	}
	if len(ChooseFreeModels([]string{"kr/x"})) != 0 {
		t.Fatal("non-oc models must be ignored")
	}
}

func TestPrefix64(t *testing.T) {
	for in, want := range map[string]string{
		"2606:4700:4700:1234:5678::1": "2606:4700:4700:1234::",
		"2606:4700::1":                "2606:4700::",
		"104.28.1.2":                  "104.28.1.2",
		"":                            "",
	} {
		if got := Prefix64(in); got != want {
			t.Errorf("Prefix64(%q)=%q want %q", in, got, want)
		}
	}
}

func TestParseRetryAfterAndBackAt(t *testing.T) {
	h := http.Header{}
	h.Set("Retry-After", "120")
	if ParseRetryAfter(h, 1800) != 120 || ParseRetryAfter(nil, 1800) != 0 {
		t.Fatal("retry-after")
	}
	h.Set("Retry-After", "99999")
	if ParseRetryAfter(h, 1800) != 1800 {
		t.Fatal("cap")
	}
	if got := ParseBackAt(`{"retryAfterMs": 60000}`, nil, t0); got != t0+60 {
		t.Fatalf("retryAfterMs: %v", got)
	}
	if got := ParseBackAt(`{"back_at":"2025-12-01T01:05:00Z"}`, nil, t0); got != t0+3900 {
		t.Fatalf("iso back_at: %v", got)
	}
	if got := ParseBackAt(`{"back_at":"2031-01-01T00:00:00Z"}`, nil, t0); got != 0 {
		t.Fatal("insane back_at must be 0")
	}
	if got := ParseBackAt(`{"back_at": 1764547500000}`, nil, t0); got != t0+300 {
		t.Fatalf("ms epoch: %v", got)
	}
}

// ---------------------------------------------------------- probe fallback

func TestProbeFallback(t *testing.T) {
	g := &Guard{Now: func() float64 { return t0 }}
	calls := []string{}
	g.Probe = func(model string, stream bool) ProbeResult {
		calls = append(calls, fmt.Sprintf("%s:%v", model, stream))
		switch {
		case model == "oc/dead-free":
			return ProbeResult{Class: "unavailable", Status: 400}
		case model == "oc/proto-free" && !stream:
			return ProbeResult{Class: "unavailable", Status: 400}
		}
		return pOK
	}
	r := g.ProbeWithFallback([]string{"oc/dead-free", "oc/proto-free", "oc/other"})
	if r.Class != "ok" || r.Model != "oc/proto-free" || !r.Stream {
		t.Fatalf("got %+v calls %v", r, calls)
	}
	g.Probe = func(string, bool) ProbeResult { return ProbeResult{Class: "unavailable", Status: 400} }
	if r := g.ProbeWithFallback([]string{"a", "b"}); r.Class != "unavailable" || r.Model != "" {
		t.Fatalf("all unavailable: %+v", r)
	}
	n := 0
	g.Probe = func(string, bool) ProbeResult { n++; return pLimit }
	if r := g.ProbeWithFallback([]string{"a", "b"}); r.Class != "limit" || n != 1 {
		t.Fatal("a clear verdict must stop the fallback")
	}
}

// -------------------------------------------------------------- decide hop

func TestDecideHop(t *testing.T) {
	c := Defaults()
	if ok, _ := DecideHop("limit", &HopState{}, c, t0); !ok {
		t.Fatal("fresh limit must hop")
	}
	if ok, _ := DecideHop("ok", &HopState{}, c, t0); ok {
		t.Fatal("ok must not hop")
	}
	for _, cl := range []string{"proxy", "hang", "quota"} {
		if ok, _ := DecideHop(cl, &HopState{}, c, t0); !ok {
			t.Fatalf("%s must hop", cl)
		}
	}
	if ok, why := DecideHop("limit", &HopState{LastHopAt: t0 - 10}, c, t0); ok || !strings.HasPrefix(why, "cooldown") {
		t.Fatal("cooldown must block")
	}
	if ok, _ := DecideHop("limit", &HopState{LastHopAt: t0 - c.Cooldown - 1}, c, t0); !ok {
		t.Fatal("cooldown passed")
	}
	if ok, why := DecideHop("limit", &HopState{LastHopAt: t0 - 100, LastFailureAt: t0 - 100}, c, t0); ok ||
		!strings.HasPrefix(why, "backoff") {
		t.Fatal("backoff must block")
	}
	if ok, _ := DecideHop("limit", &HopState{FailedHops: c.MaxFailedHops}, c, t0); ok {
		t.Fatal("failed cap must block")
	}
}

func TestRecordHopResult(t *testing.T) {
	st := &HopState{FailedHops: 3}
	RecordHopResult(st, true, 100, "2606:4700:1:2::", 0, map[string]any{})
	if st.FailedHops != 0 || st.TotalHops != 1 || !st.IsBurnt("2606:4700:1:2::", 100) {
		t.Fatalf("success: %+v", st)
	}
	st = &HopState{}
	RecordHopResult(st, false, 100, "", 0, map[string]any{"error_kind": "verify"})
	if st.FailedHops != 1 || st.LastFailureAt != 100 {
		t.Fatal("failure must count")
	}
	st = &HopState{}
	RecordHopResult(st, false, t0, "", 0, map[string]any{"error_kind": "rate_limited", "register_backoff_s": 900.0})
	if st.FailedHops != 0 || st.HopBlockedUntil != t0+900 {
		t.Fatalf("rate limited: %+v", st)
	}
	if ok, why := DecideHop("limit", st, Defaults(), t0+200); ok || !strings.Contains(why, "rate limited") {
		t.Fatal("block must hold")
	}
	if ok, _ := DecideHop("limit", st, Defaults(), t0+901); !ok {
		t.Fatal("block must end")
	}
	st = &HopState{}
	RecordHopResult(st, false, 1, "", 0, map[string]any{"error_kind": "busy"})
	if st.FailedHops != 0 || st.HopBlockedUntil != 0 {
		t.Fatal("busy is not a failure")
	}
}

func TestHopResultDetails(t *testing.T) {
	d := HopResultDetails(map[string]any{"error": strings.Repeat("x", 400), "error_kind": "verify",
		"attempts": 4.0, "used_spare": false, "new_ip": ""})
	m := map[string]any{}
	for i := 0; i < len(d); i += 2 {
		m[d[i].(string)] = d[i+1]
	}
	if m["error_kind"] != "verify" || len(m["error"].(string)) != 300 || m["attempts"] != 4.0 {
		t.Fatalf("%v", m)
	}
	if _, ok := m["new_ip"]; ok {
		t.Fatal("new_ip not a detail")
	}
}

// ---------------------------------------------------- adaptive and budget

func TestAdaptiveIntervalAndBudget(t *testing.T) {
	c := Defaults()
	if AdaptiveProbeInterval(c, 0) != 600 || AdaptiveProbeInterval(c, 1) != 900 || AdaptiveProbeInterval(c, 99) != 1800 {
		t.Fatal("adaptive interval")
	}
	st := &HopState{}
	c.ProbeDailyBudget = 2
	st.ProbesToday, st.ProbeDay = 2, "2025-12-01"
	if ok, _ := ProbeBudgetOK(c, st, t0+10, "periodic"); ok {
		t.Fatal("budget must block periodic")
	}
	if ok, _ := ProbeBudgetOK(c, st, t0+10, "hunt"); !ok {
		t.Fatal("hunt is exempt")
	}
	if ok, _ := ProbeBudgetOK(c, st, t0+86400, "periodic"); !ok || st.ProbesToday != 0 {
		t.Fatal("new day resets")
	}
	c.ProbeDailyBudget = 0
	st.ProbesToday = 999
	if ok, _ := ProbeBudgetOK(c, st, t0+86400, "periodic"); !ok {
		t.Fatal("0 = unlimited")
	}
}

// ------------------------------------------------------------ probe cycle

func TestOKProbeIsLogged(t *testing.T) {
	h := newHarness(t, pOK)
	r := h.g.ProbeCycle("", "periodic", "", h.now)
	if r.Class != "ok" || !h.has("probe_ok") || r.Followup {
		t.Fatalf("%+v %v", r, h.names())
	}
}

func TestSessionBoundLimitRotatesProbeSession(t *testing.T) {
	st := &HopState{LastLimitBackAt: 5000, LastLimitCanon: "2606:4700:1:2::"}
	if SessionBoundLimit(st, 5002, "2606:4700:1:2::") || !SessionBoundLimit(st, 5002, "2606:4700:1:3::") ||
		SessionBoundLimit(st, 0, "2606:4700:1:3::") || SessionBoundLimit(st, 5002, "") {
		t.Fatal("session-bound rule")
	}
	back := t0 + 4000
	h := newHarness(t, ProbeResult{Class: "limit", Status: 429, BackAt: back},
		ProbeResult{Class: "limit", Status: 429, BackAt: back}, pOK)
	r := h.g.ProbeCycle("", "periodic", "", h.now)
	if r.Class != "ok" || len(h.hops) != 1 || h.g.St.ProbeSessionSeq != 1 {
		t.Fatalf("%+v hops=%d seq=%d", r, len(h.hops), h.g.St.ProbeSessionSeq)
	}
	if fmt.Sprint(h.seqs) != "[0 0 1]" {
		t.Fatalf("sessions %v", h.seqs)
	}
}

func TestProbeTimeoutRerollsHungEgress(t *testing.T) {
	h := newHarness(t, ProbeResult{Class: "upstream", Status: 0}, pOK)
	r := h.g.ProbeCycle("", "periodic", "", h.now)
	if r.Class != "ok" || !r.Hopped || len(h.hops) != 1 || h.hops[0]["reason"] != "hang" {
		t.Fatalf("%+v hops=%v", r, h.hops)
	}
	if h.first("probe")["classification"] != "hang" {
		t.Fatal("verdict must be hang")
	}
	if h.g.St.ProbeLateErrorModel != "oc/x-free" ||
		h.g.St.ProbeLateErrorUntil != t0+(RouterUpstreamTimeout-h.g.Cfg.ProbeTimeout)+15 {
		t.Fatalf("late window: %+v", h.g.St)
	}
}

func TestProbeTimeoutWithRouterDownDoesNotHop(t *testing.T) {
	h := newHarness(t, ProbeResult{Class: "upstream", Status: 0})
	h.g.CheckHealth = func() bool { return false }
	r := h.g.ProbeCycle("", "periodic", "", h.now)
	if r.Class != "upstream" || r.Hopped || !h.has("probe_upstream_error") {
		t.Fatalf("%+v %v", r, h.names())
	}
}

func TestUserWallRerollsBeforeProbing(t *testing.T) {
	h := newHarness(t, pOK)
	h.g.St.LastUserErrorModel = "oc/user-model"
	var firstModel string
	probe := h.g.Probe
	h.g.Probe = func(m string, s bool) ProbeResult {
		if firstModel == "" {
			firstModel = m
		}
		return probe(m, s)
	}
	r := h.g.ProbeCycle("", "logs", "", h.now)
	if r.Class != "ok" || !r.Hopped || len(h.hops) != 1 || h.hops[0]["reason"] != "user_wall" {
		t.Fatalf("%+v hops=%v", r, h.hops)
	}
	if firstModel != "oc/user-model" || h.g.St.LastHopAt != t0 {
		t.Fatalf("model=%s lastHop=%v", firstModel, h.g.St.LastHopAt)
	}
	for _, e := range []string{"user_wall_reroll", "hop_result", "user_wall_egress_ok"} {
		if !h.has(e) {
			t.Fatalf("missing %s in %v", e, h.names())
		}
	}
	if h.first("user_wall_egress_ok")["rerolled"] != true {
		t.Fatal("rerolled flag")
	}
}

func TestUserWallRerollDebouncedAfterRecentHop(t *testing.T) {
	h := newHarness(t, pOK)
	h.g.St.LastHopAt = t0 - 3
	r := h.g.ProbeCycle("", "logs", "", h.now)
	if r.Hopped || len(h.hops) != 0 || !h.has("user_wall_hop_skipped") ||
		h.first("user_wall_egress_ok")["rerolled"] != false {
		t.Fatalf("%+v %v", r, h.names())
	}
}

func TestStartupSmokeRerollsDespiteBudgetAndDebounce(t *testing.T) {
	h := newHarness(t, pOK)
	h.g.Cfg.ProbeDailyBudget = 1
	h.g.St.LastHopAt, h.g.St.ProbesToday = t0-3, 99
	r := h.g.ProbeCycle("", "smoke", "", h.now)
	if r.Class != "ok" || !r.Hopped || len(h.hops) != 1 || h.hops[0]["reason"] != "startup_smoke" {
		t.Fatalf("%+v %v", r, h.hops)
	}
	if !h.has("startup_smoke_reroll") || !h.has("startup_smoke_egress_ok") || h.has("probe_budget_exhausted") {
		t.Fatalf("%v", h.names())
	}
}

func TestUserWallRerollsWithoutProbeModel(t *testing.T) {
	h := newHarness(t)
	h.g.Cfg.ProbeModel = ""
	r := h.g.ProbeCycle("", "logs", "", h.now)
	if !r.Hopped || r.HopOK == nil || !*r.HopOK || len(h.hops) != 1 || r.NextDelay != h.g.Cfg.ReprobeAfterHop {
		t.Fatalf("%+v", r)
	}
}

func TestReadStartupSmoke(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(t.TempDir(), "autosetup.json")
	h.g.Cfg.AutosetupStateFile = path
	write := func(v map[string]any) {
		data, _ := json.Marshal(v)
		_ = os.WriteFile(path, data, 0o600)
	}
	write(map[string]any{"status": "ready", "smoke_verdict": "limit", "updated_at": t0 - 60, "pool_id": "p"})
	if h.g.ReadStartupSmoke(t0) == nil {
		t.Fatal("fresh limit smoke must be read")
	}
	write(map[string]any{"status": "ready", "smoke_verdict": "ok", "updated_at": t0 - 60})
	if h.g.ReadStartupSmoke(t0) != nil {
		t.Fatal("ok smoke ignored")
	}
	write(map[string]any{"status": "ready", "smoke_verdict": "limit", "updated_at": t0 - 2000})
	if h.g.ReadStartupSmoke(t0) != nil {
		t.Fatal("stale smoke ignored")
	}
	write(map[string]any{"status": "ready", "smoke_verdict": "limit", "updated_at": t0 - 60})
	h.g.St.LastHopAt = t0 - 10
	if h.g.ReadStartupSmoke(t0) != nil {
		t.Fatal("a later hop supersedes the smoke")
	}
}

// Regression (2026-12-14): after a startup hop the new egress was spent,
// the next hop hit "cooldown (0s left)" and the follow-up probe waited for
// the daily budget until 00:00 UTC.
func TestShortCooldownIsWaitedOutInCycle(t *testing.T) {
	h := newHarness(t, pLimit, pOK)
	h.g.St.LastHopAt, h.g.St.LastOKHopAt, h.g.St.ProbesToday = t0-4, t0-4, 40
	r := h.g.ProbeCycle("", "hunt", "", h.now)
	if !h.has("hop_wait_cooldown") || h.has("hop_skipped") || h.has("probe_budget_exhausted") ||
		len(h.hops) != 1 || r.Class != "ok" || r.Followup {
		t.Fatalf("%+v %v", r, h.names())
	}
}

func TestDeferredHopAsksForBudgetExemptFollowup(t *testing.T) {
	h := newHarness(t, pLimit)
	h.g.St.LastHopAt, h.g.St.LastFailureAt, h.g.St.FailedHops = t0-10, t0-10, 1
	r := h.g.ProbeCycle("", "periodic", "", h.now)
	if !h.has("hop_skipped") || len(h.hops) != 0 || !r.Followup {
		t.Fatalf("%+v %v", r, h.names())
	}
	h.g.St.ProbesToday = 99
	h.probes = []ProbeResult{pLimit, pOK}
	h.now += r.NextDelay
	h.events = nil
	h.g.ProbeCycle("", "hunt", "", h.now)
	if h.has("probe_budget_exhausted") || len(h.hops) != 1 {
		t.Fatalf("%v hops=%d", h.names(), len(h.hops))
	}
}

func TestFailedHopCapDoesNotLoop(t *testing.T) {
	h := newHarness(t, pLimit)
	h.g.St.FailedHops = h.g.Cfg.MaxFailedHops
	if r := h.g.ProbeCycle("", "periodic", "", h.now); r.Followup {
		t.Fatal("cap must not request a follow-up")
	}
}

func TestRateLimitedBlockSchedulesAfterBlock(t *testing.T) {
	h := newHarness(t, pLimit)
	h.g.St.HopBlockedUntil = t0 + 600
	r := h.g.ProbeCycle("", "periodic", "", h.now)
	if !r.Followup || r.NextDelay < 600 {
		t.Fatalf("%+v", r)
	}
}

// ---------------------------------------------------------------- state

func TestStateCompatibleWithPythonFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	py := `{"last_hop_at": 1.5, "failed_hops": 2, "burnt_until": {}, "burnt_prefixes": ["a:b:c:d"],
	"probe_session_seq": 3, "seen_error_ids": ["x"], "hop_blocked_until": 0.0, "unknown_field": 1}`
	_ = os.WriteFile(path, []byte(py), 0o600)
	st := LoadState(path, t0)
	if st.LastHopAt != 1.5 || st.FailedHops != 2 || st.ProbeSessionSeq != 3 || !st.IsBurnt("a:b:c:d", t0) {
		t.Fatalf("%+v", st)
	}
	if err := SaveState(path, st); err != nil {
		t.Fatal(err)
	}
	if st2 := LoadState(path, t0); st2.FailedHops != 2 || st2.BurntPrefixes[0] != "a:b:c:d" {
		t.Fatalf("roundtrip %+v", st2)
	}
}

// 2026-12-17: every new address (WARP v6/v4, Tor, even a never-used IP) was
// limited with ~1 h to go. The guard must stop hopping instead of burning
// identities every few minutes.
func TestGlobalLimitPausesUntilEarliestReset(t *testing.T) {
	limitAt := func(min float64) ProbeResult {
		return ProbeResult{Class: "limit", Status: 429, BackAt: t0 + min*60}
	}
	h := newHarness(t, limitAt(50), limitAt(45), limitAt(55), limitAt(42), limitAt(48), pOK)
	h.g.Cfg.GlobalLimitAfter = 5
	r := h.g.ProbeCycle("", "periodic", "", h.now)
	if !h.has("free_limit_global") {
		t.Fatalf("no global pause: %v", h.names())
	}
	if len(h.hops) != 4 {
		t.Fatalf("hops before the pause = %d, want 4", len(h.hops))
	}
	wantUntil := t0 + 42*60 + 5
	if h.g.St.PauseUntil < wantUntil-30 || h.g.St.PauseUntil > wantUntil+30 {
		t.Fatalf("pause until %v, want about %v", h.g.St.PauseUntil, wantUntil)
	}
	if !r.Followup || r.NextDelay != 600 || !h.g.St.GlobalPause {
		t.Fatalf("next check should be a trial in GLOBAL_PAUSE_TRIAL_S: %+v", r)
	}
	// A user wall right after the last hop probes but does not hop.
	h.events, h.probes = nil, []ProbeResult{limitAt(60)}
	h.g.ProbeCycle("", "logs", "", h.now+60)
	if len(h.hops) != 4 || !h.has("user_wall_hop_skipped") {
		t.Fatalf("hopped during a global pause: %v", h.names())
	}
	// Later in the pause a user wall may switch once (a reconnect is free).
	h.events, h.probes = nil, []ProbeResult{limitAt(75)}
	h.g.ProbeCycle("", "logs", "", h.now+400)
	if len(h.hops) != 5 || !h.has("user_wall_reroll") || !h.has("free_limit_global") {
		t.Fatalf("user wall in a long pause: %v", h.names())
	}
	// The scheduled trial switches to a new address and probes it; when it
	// works the pause ends.
	h.events, h.probes = nil, []ProbeResult{pOK}
	h.g.ProbeCycle("", "hunt", "", h.now+800)
	if len(h.hops) != 6 || !h.has("global_trial_reroll") || !h.has("probe_ok") {
		t.Fatalf("trial: %v", h.names())
	}
	if h.g.St.PauseUntil != 0 || h.g.St.GlobalPause {
		t.Fatal("a working address must end the global pause")
	}
}

func TestPauseDoesNotBecomeAProbeLoop(t *testing.T) {
	// A limited probe during a spent-streak pause waits for the pause end
	// instead of re-probing the same address every HUNT_GAP_S.
	h := newHarness(t, ProbeResult{Class: "limit", Status: 429})
	h.g.St.PauseUntil = h.now + 900
	h.g.St.SpentStreak = 3
	r := h.g.ProbeCycle("", "periodic", "", h.now)
	if len(h.hops) != 0 || r.NextDelay < 850 {
		t.Fatalf("next probe in %v s (%v)", r.NextDelay, h.names())
	}
}

func TestSpentPauseStillBlocksUserWall(t *testing.T) {
	// Only the global pause allows trial hops; a spent-streak pause does not.
	h := newHarness(t, ProbeResult{Class: "limit", Status: 429})
	h.g.St.PauseUntil = h.now + 3000
	h.g.ProbeCycle("", "logs", "", h.now)
	if len(h.hops) != 0 || !h.has("user_wall_hop_skipped") {
		t.Fatalf("%v", h.names())
	}
}

func TestShortLimitsStillHunt(t *testing.T) {
	// Spent addresses without a known far reset are treated per address:
	// no global pause, keep hunting.
	h := newHarness(t, pLimit, pLimit, pLimit, pLimit, pLimit, pOK)
	h.g.Cfg.GlobalLimitAfter = 5
	h.g.ProbeCycle("", "periodic", "", h.now)
	if h.has("free_limit_global") {
		t.Fatal("limits without a known far reset must not trigger the global pause")
	}
}

func TestHistoryAndReport(t *testing.T) {
	h := newHarness(t, pLimit, pOK)
	h.g.St.CurrentCanon = "2a09:bac5:3a24:25d7::"
	h.g.ProbeCycle("", "periodic", "", h.now)
	recs := ReadHistory(h.g.Cfg.StateFile, 0)
	kinds := []string{}
	for _, r := range recs {
		kinds = append(kinds, r.Kind+":"+r.Class)
	}
	if strings.Join(kinds, ",") != "probe:limit,hop:,probe:ok" {
		t.Fatalf("records %v", kinds)
	}
	if recs[0].Egress != "2a09:bac5:3a24:25d7::" || recs[1].OK == nil || !*recs[1].OK || recs[2].Egress == recs[0].Egress {
		t.Fatalf("egress tracking: %+v", recs)
	}
	var buf strings.Builder
	WriteReport(&buf, recs, time.FixedZone("WIB", 7*3600), h.now)
	out := buf.String()
	for _, want := range []string{"total 2", "Address blocks", "seen 2", "worked at least once 1", "By hour (UTC / WIB)", "by pool:  2a09:bac5:* 2 probes ok 50%", "reconnects 0"} {
		if !strings.Contains(out, want) {
			t.Fatalf("report missing %q:\n%s", want, out)
		}
	}
	var empty strings.Builder
	WriteReport(&empty, nil, nil, 0)
	if !strings.Contains(empty.String(), "No history yet") {
		t.Fatal("empty report")
	}
}

func TestReportPausesMerged(t *testing.T) {
	// Overlapping pauses (a user error re-probes during a pause) count once,
	// and a pause still running counts only up to now.
	recs := []Record{
		{TS: 1000, Kind: "probe", Class: "limit"},
		{TS: 1000, Kind: "global_pause", PauseS: 3600},
		{TS: 2000, Kind: "probe", Class: "limit"},
		{TS: 2000, Kind: "global_pause", PauseS: 3600},
		{TS: 9000, Kind: "probe", Class: "limit"},
		{TS: 9000, Kind: "global_pause", PauseS: 3600},
	}
	if got := pauseMinutes(recs, 9600); got != (4600+600)/60.0 {
		t.Fatalf("pause minutes %v", got)
	}
	var buf strings.Builder
	WriteReport(&buf, recs, nil, 9600)
	out := buf.String()
	for _, want := range []string{"Right now", "no working address", "hunt paused until about", "87 min paused"} {
		if !strings.Contains(out, want) {
			t.Fatalf("report missing %q:\n%s", want, out)
		}
	}
}

func TestHistoryRotates(t *testing.T) {
	h := newHarness(t)
	old := HistoryMaxBytes
	HistoryMaxBytes = 200
	defer func() { HistoryMaxBytes = old }()
	for i := 0; i < 10; i++ {
		h.g.record(Record{Kind: "probe", Class: "ok", Egress: "x"})
	}
	if _, err := os.Stat(HistoryPath(h.g.Cfg.StateFile) + ".1"); err != nil {
		t.Fatal("history must rotate")
	}
	if n := len(ReadHistory(h.g.Cfg.StateFile, 0)); n == 0 || n > 10 {
		t.Fatalf("read %d records", n)
	}
}
