package guard

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// fakeAdmin scripts the 9Router dashboard API.
type fakeAdmin struct {
	pool        map[string]any
	boundID     any
	rotate      string
	testResults []bool
	calls       []string
	loginOK     bool
	details     []any
}

func healthyPool() map[string]any {
	return map[string]any{"id": "pool-1", "name": "ocproxyhop", "type": "http",
		"proxyUrl": "http://opencode:secret@warp-proxy:1080", "isActive": true, "strictProxy": true}
}

func (f *fakeAdmin) HasCookie() bool    { return f.loginOK }
func (f *fakeAdmin) Login() bool        { return f.loginOK }
func (f *fakeAdmin) LoginSkipped() bool { return false }
func (f *fakeAdmin) LoginDetail() []any {
	return []any{"http_status", 429, "error", "locked", "failures", 5, "retry_in_s", 30}
}
func (f *fakeAdmin) FailingSince() float64 { return 0 }

func clone(m map[string]any) map[string]any {
	data, _ := json.Marshal(m)
	out := map[string]any{}
	_ = json.Unmarshal(data, &out)
	return out
}

func (f *fakeAdmin) Call(method, path string, body any, _ time.Duration) (int, map[string]any) {
	f.calls = append(f.calls, method+" "+path)
	b, _ := body.(map[string]any)
	switch {
	case method == "GET" && path == "/api/proxy-pools":
		list := []any{}
		if f.pool != nil {
			list = append(list, clone(f.pool))
		}
		return 200, map[string]any{"proxyPools": list}
	case method == "POST" && path == "/api/proxy-pools":
		f.pool = clone(b)
		f.pool["id"] = "pool-1"
		return 201, map[string]any{"proxyPool": clone(f.pool)}
	case method == "PUT" && strings.HasPrefix(path, "/api/proxy-pools/"):
		f.pool = clone(b)
		f.pool["id"] = path[strings.LastIndex(path, "/")+1:]
		return 200, map[string]any{"proxyPool": clone(f.pool)}
	case method == "POST" && strings.HasSuffix(path, "/test"):
		ok := true
		if len(f.testResults) > 0 {
			ok, f.testResults = f.testResults[0], f.testResults[1:]
		}
		if !ok && f.pool != nil {
			f.pool["isActive"] = false // 9Router deactivates on a failed test
		}
		return 200, map[string]any{"ok": ok, "status": 502, "error": "proxy connect failed"}
	case method == "GET" && path == "/api/settings":
		strat := map[string]any{}
		if f.boundID != nil {
			oc := map[string]any{"proxyPoolId": f.boundID}
			if f.rotate != "" {
				oc["rotateStrategy"] = f.rotate
			}
			strat["opencode"] = oc
		}
		return 200, map[string]any{"providerStrategies": strat}
	case method == "PATCH" && path == "/api/settings":
		oc := b["providerStrategies"].(map[string]any)["opencode"].(map[string]any)
		f.boundID = oc["proxyPoolId"]
		f.rotate = str(oc["rotateStrategy"])
		return 200, map[string]any{}
	case method == "GET" && strings.HasPrefix(path, "/api/usage/request-details"):
		return 200, map[string]any{"details": f.details}
	}
	return 404, map[string]any{}
}

func wdHarness(t *testing.T) *harness {
	h := newHarness(t)
	h.g.Cfg.RouterPassword = "pw"
	return h
}

func TestEvaluatePool(t *testing.T) {
	c := Defaults()
	settings := map[string]any{"providerStrategies": map[string]any{"opencode": map[string]any{"proxyPoolId": "pool-1"}}}
	if p := EvaluatePool(healthyPool(), settings, c); len(p) != 0 {
		t.Fatalf("healthy: %v", p)
	}
	if p := EvaluatePool(nil, settings, c); p[0] != "pool_missing" {
		t.Fatal("missing")
	}
	bad := healthyPool()
	bad["isActive"], bad["strictProxy"] = false, false
	c.ExpectedProxyURL = "http://opencode:secret@other:1080"
	p := EvaluatePool(bad, map[string]any{}, c)
	for _, want := range []string{"pool_inactive", "strict_proxy_off", "proxy_url_mismatch", "binding_wrong"} {
		if !contains(p, want) {
			t.Fatalf("missing %s in %v", want, p)
		}
	}
	c.ExpectedProxyURL = "http://opencode:secret@warp-proxy:1080"
	sock := healthyPool()
	sock["proxyUrl"] = "socks5://opencode:secret@warp-proxy:1080"
	if p := EvaluatePool(sock, settings, c); len(p) != 0 {
		t.Fatalf("socks5 fallback: %v", p)
	}
	np := healthyPool()
	np["noProxy"] = "localhost,.opencode.ai"
	if p := EvaluatePool(np, settings, c); !contains(p, "noproxy_blocks_opencode") {
		t.Fatal("noProxy covering opencode.ai")
	}
}

func TestWatchdogHealthyNoRepairNoTest(t *testing.T) {
	h := wdHarness(t)
	a := &fakeAdmin{pool: healthyPool(), boundID: "pool-1", loginOK: true, testResults: []bool{false}}
	r := h.g.WatchdogCycle(a)
	if !r.OK || len(r.Repaired) != 0 || h.g.St.WatchdogDegraded || len(h.hops) != 0 {
		t.Fatalf("%+v", r)
	}
	for _, c := range a.calls {
		if strings.HasSuffix(c, "/test") {
			t.Fatal("a healthy pool must not be tested routinely")
		}
	}
}

func TestWatchdogRepairs(t *testing.T) {
	h := wdHarness(t)
	inactive := healthyPool()
	inactive["isActive"] = false
	a := &fakeAdmin{pool: inactive, boundID: "pool-1", loginOK: true}
	if r := h.g.WatchdogCycle(a); !r.OK || !contains(r.Repaired, "pool_config_fixed") || a.pool["isActive"] != true {
		t.Fatalf("reactivate %+v", r)
	}
	a = &fakeAdmin{pool: healthyPool(), boundID: "other", loginOK: true}
	if r := h.g.WatchdogCycle(a); !contains(r.Repaired, "binding_fixed") || a.boundID != "pool-1" {
		t.Fatalf("binding %+v", r)
	}
	a = &fakeAdmin{loginOK: true}
	if r := h.g.WatchdogCycle(a); !contains(r.Repaired, "pool_created") || !contains(r.Repaired, "binding_fixed") {
		t.Fatalf("create %+v", r)
	}
	a = &fakeAdmin{pool: healthyPool(), boundID: "pool-1", rotate: "round-robin", loginOK: true}
	if r := h.g.WatchdogCycle(a); !contains(r.Problems, "rotate_strategy_set") || a.rotate != "" {
		t.Fatalf("rotate %+v rotate=%q", r, a.rotate)
	}
}

func TestWatchdogTestFailHopsAndRecovers(t *testing.T) {
	h := wdHarness(t)
	inactive := healthyPool()
	inactive["isActive"] = false
	a := &fakeAdmin{pool: inactive, boundID: "pool-1", loginOK: true, testResults: []bool{false, true}}
	r := h.g.WatchdogCycle(a)
	if !r.OK || !contains(r.Repaired, "pool_reactivated_after_test") || !contains(r.Repaired, "pool_test_ok_after_hop") ||
		len(h.hops) != 1 || a.pool["isActive"] != true {
		t.Fatalf("%+v", r)
	}
}

func TestWatchdogPersistentFailureStaysFailClosed(t *testing.T) {
	h := wdHarness(t)
	inactive := healthyPool()
	inactive["isActive"] = false
	a := &fakeAdmin{pool: inactive, boundID: "pool-1", loginOK: true, testResults: []bool{false, false}}
	r := h.g.WatchdogCycle(a)
	if r.OK || !r.Degraded || !h.g.St.WatchdogDegraded || a.pool["isActive"] != true || a.pool["strictProxy"] != true {
		t.Fatalf("%+v pool=%v", r, a.pool)
	}
}

func TestWatchdogNoPasswordAndLoginFailure(t *testing.T) {
	h := newHarness(t)
	if r := h.g.WatchdogCycle(&fakeAdmin{loginOK: true}); !r.Degraded || !h.g.St.WatchdogDegraded {
		t.Fatal("no password must be degraded")
	}
	h = wdHarness(t)
	if r := h.g.WatchdogCycle(&fakeAdmin{loginOK: false}); !r.Degraded {
		t.Fatal("login failure must be degraded")
	}
	if !strings.Contains(fmt.Sprint(h.first("watchdog_degraded")["error"]), "http=429") {
		t.Fatal("login detail must be in the error")
	}
}

func detail(id string, ts float64, model string) map[string]any {
	return map[string]any{"id": id, "timestamp": time.Unix(int64(ts), 0).UTC().Format(time.RFC3339), "model": model}
}

func TestLogsPoll(t *testing.T) {
	h := wdHarness(t)
	a := &fakeAdmin{loginOK: true, details: []any{detail("e1", t0-5, "deepseek-v4.1-flash-free")}}
	if !h.g.LogsPollCycle(a) || h.g.St.LastUserErrorModel != "deepseek-v4.1-flash-free" {
		t.Fatal("new user error must trigger")
	}
	if h.g.LogsPollCycle(a) {
		t.Fatal("a seen id must not trigger again")
	}
	h = wdHarness(t)
	a.details = []any{detail("old", t0-500, "m")}
	if h.g.LogsPollCycle(a) {
		t.Fatal("stale error must not trigger")
	}
	h = wdHarness(t)
	h.g.St.LastProbeEndAt = t0 - 3
	a.details = []any{detail("own", t0-4, "m")}
	if h.g.LogsPollCycle(a) {
		t.Fatal("own probe error must not trigger")
	}
	h = wdHarness(t)
	h.g.St.ProbeLateErrorUntil, h.g.St.ProbeLateErrorModel = t0+30, "oc/x-free"
	a.details = []any{detail("late", t0-2, "oc/x-free")}
	if h.g.LogsPollCycle(a) || !h.has("logs_probe_late_error_ignored") {
		t.Fatal("late hung-probe row must be ignored")
	}
	h.now = t0 + 31
	a.details = nil
	h.g.LogsPollCycle(a)
	if h.g.St.ProbeLateErrorUntil != 0 {
		t.Fatal("late window must expire")
	}
}

// ------------------------------------------------------------ login backoff

func TestLoginBackoff(t *testing.T) {
	clock := t0
	var replies []struct {
		status int
		body   string
		h      http.Header
	}
	calls := 0
	hf := func(string, string, map[string]string, []byte, time.Duration) (int, string, http.Header) {
		calls++
		r := replies[0]
		replies = replies[1:]
		return r.status, r.body, r.h
	}
	add := func(s int, b string, h http.Header) {
		replies = append(replies, struct {
			status int
			body   string
			h      http.Header
		}{s, b, h})
	}
	cfg := Defaults()
	cfg.RouterPassword = "pw"
	a := NewRouterAdmin(cfg, hf, func() float64 { return clock })
	add(401, `{"error":"Invalid password"}`, nil)
	if a.Login() || a.loginWait() != 31 || a.lastLoginError != "Invalid password" {
		t.Fatalf("first failure: wait=%d err=%q", a.loginWait(), a.lastLoginError)
	}
	clock += 10
	if a.Login() || !a.LoginSkipped() || calls != 1 {
		t.Fatal("inside the backoff no request may be sent")
	}
	clock += 21
	add(429, `{"retryAfter": 600}`, nil)
	a.Login()
	if a.loginWait() != 601 {
		t.Fatalf("Retry-After must win: %d", a.loginWait())
	}
	clock += 601
	hdr := http.Header{}
	hdr.Set("Set-Cookie", "auth_token=x; Path=/")
	add(200, `{"success": true}`, hdr)
	if !a.Login() || a.loginFailures != 0 || a.FailingSince() != 0 || a.cookie != "auth_token=x" {
		t.Fatal("success must reset")
	}
	add(0, "", nil)
	a.cookie = ""
	a.Login()
	if a.lastLoginError != "network error" || strings.Contains(fmt.Sprint(a.LoginDetail()), "pw") {
		t.Fatal("password must never appear")
	}
}

// ------------------------------------------------------------------ alerts

func TestAlerter(t *testing.T) {
	var sent []string
	a := &Alerter{Send: func(s string) bool { sent = append(sent, s); return true }, Cooldown: 1800}
	if a.Update("blind", true, "blind", 0, 900) != "" || a.Update("blind", true, "blind", 899, 900) != "" {
		t.Fatal("before threshold")
	}
	if a.Update("blind", true, "blind", 900, 900) != "alert" || !strings.Contains(sent[0], "(for 15m)") {
		t.Fatalf("threshold %v", sent)
	}
	if a.Update("blind", true, "blind", 1000, 900) != "" || a.Update("blind", true, "blind", 2700, 900) != "alert" {
		t.Fatal("cooldown")
	}
	if a.Update("blind", false, "", 3000, 0) != "recovered" || len(sent) != 3 {
		t.Fatal("recovery")
	}
	a.Update("egress", true, "down", 0, 300)
	if a.Update("egress", false, "", 100, 0) != "" || len(sent) != 3 {
		t.Fatal("short glitch must be silent")
	}
	fail := &Alerter{Send: func(string) bool { return false }, Cooldown: 1800}
	fail.Update("x", true, "m", 0, 0)
	fail.Send = func(string) bool { return true }
	if fail.Update("x", true, "m", 1, 0) != "alert" {
		t.Fatal("a failed send is retried")
	}
}

func TestUpdateAlertsMapsConditions(t *testing.T) {
	h := newHarness(t)
	h.g.Cfg.AlertBlindAfter, h.g.Cfg.AlertEgressAfter = 0, 0
	var sent []string
	a := &Alerter{Send: func(s string) bool { sent = append(sent, s); return true }, Cooldown: 1800}
	adm := NewRouterAdmin(h.g.Cfg, nil, func() float64 { return t0 })
	adm.failingSince, adm.lastLoginStatus, adm.lastLoginError = 1, 429, "Too many failed attempts"
	h.g.St.FailedHops, h.g.St.HopBlockedUntil = h.g.Cfg.MaxFailedHops, 2e9
	down := false
	h.g.UpdateAlerts(a, adm, true, 2, 1e9, &down)
	got := strings.Join(a.Active(), ",")
	for _, k := range []string{"guard_blind", "egress_down", "hop_gave_up", "register_rate_limited", "probe_auth"} {
		if !strings.Contains(got, k) {
			t.Fatalf("missing %s in %s", k, got)
		}
	}
	if !strings.Contains(strings.Join(sent, "\n"), "http=429") {
		t.Fatal("login detail in alert")
	}
}
