package guard

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"ocproxyhop/internal/logx"
	"strconv"
	"strings"
	"time"
)

// Admin is the 9Router dashboard API (cookie login). Tests fake it.
type Admin interface {
	HasCookie() bool
	Login() bool
	Call(method, path string, body any, timeout time.Duration) (int, map[string]any)
	// LoginSkipped: the last Login was skipped by the backoff.
	LoginSkipped() bool
	LoginDetail() []any
	// FailingSince: when logins started failing (0 = not failing).
	FailingSince() float64
}

// LoginBackoff is the wait after consecutive failed logins. 9Router locks a
// source IP after 5 failures and extends the lock on every retry.
var LoginBackoff = []float64{30, 60, 120, 300}

// RouterAdmin is the real dashboard client.
type RouterAdmin struct {
	cfg   Config
	http  HTTPFunc
	clock func() float64

	cookie          string
	loginFailures   int
	nextLoginAt     float64
	failingSince    float64
	lastLoginStatus int
	lastLoginError  string
	skipped         bool
}

// NewRouterAdmin returns a dashboard client.
func NewRouterAdmin(cfg Config, h HTTPFunc, clock func() float64) *RouterAdmin {
	return &RouterAdmin{cfg: cfg, http: h, clock: clock}
}

func (a *RouterAdmin) HasCookie() bool       { return a.cookie != "" }
func (a *RouterAdmin) LoginSkipped() bool    { return a.skipped }
func (a *RouterAdmin) FailingSince() float64 { return a.failingSince }
func (a *RouterAdmin) loginWait() int {
	if left := a.nextLoginAt - a.clock(); left > 0 {
		return int(left) + 1
	}
	return 0
}

// LoginDetail is safe to log: no password, no cookie.
func (a *RouterAdmin) LoginDetail() []any {
	var errv any
	if a.lastLoginError != "" {
		errv = a.lastLoginError
	}
	return []any{"http_status", a.lastLoginStatus, "error", errv,
		"failures", a.loginFailures, "retry_in_s", a.loginWait()}
}

// Login posts the password, honoring the failure backoff.
func (a *RouterAdmin) Login() bool {
	now := a.clock()
	if now < a.nextLoginAt {
		a.skipped = true
		return false
	}
	a.skipped = false
	body, _ := json.Marshal(map[string]string{"password": a.cfg.RouterPassword})
	status, text, hdrs := a.http("POST", a.cfg.RouterBase+"/api/auth/login",
		map[string]string{"Content-Type": "application/json"}, body, 15*time.Second)
	a.cookie = ""
	if hdrs != nil {
		if raw := hdrs.Get("Set-Cookie"); raw != "" {
			a.cookie = strings.SplitN(raw, ";", 2)[0]
		}
	}
	data := map[string]any{}
	_ = json.Unmarshal([]byte(text), &data)
	a.lastLoginStatus = status
	if status == 200 && data["success"] == true && a.cookie != "" {
		a.loginFailures, a.nextLoginAt, a.failingSince, a.lastLoginError = 0, 0, 0, ""
		return true
	}
	a.cookie = ""
	a.loginFailures++
	if a.failingSince == 0 {
		a.failingSince = now
	}
	msg := str(data["error"])
	if msg == "" {
		msg = str(data["message"])
	}
	if msg == "" {
		msg = text
	}
	if status == 0 {
		msg = "network error"
	}
	a.lastLoginError = truncate(msg, 200)
	retry := float64(ParseRetryAfter(hdrs, 1800))
	if ra := toFloat(data["retryAfter"]); ra > retry {
		retry = ra
	}
	step := LoginBackoff[min(a.loginFailures, len(LoginBackoff))-1]
	if retry > 1800 {
		retry = 1800
	}
	if retry > step {
		step = retry
	}
	a.nextLoginAt = now + step
	return false
}

// Call sends an authenticated request, logging in again once on 401.
func (a *RouterAdmin) Call(method, path string, body any, timeout time.Duration) (int, map[string]any) {
	var payload []byte
	h := map[string]string{}
	if body != nil {
		payload, _ = json.Marshal(body)
		h["Content-Type"] = "application/json"
	}
	do := func() (int, string) {
		if a.cookie != "" {
			h["Cookie"] = a.cookie
		}
		s, t, _ := a.http(method, a.cfg.RouterBase+path, h, payload, timeout)
		return s, t
	}
	status, text := do()
	if status == 401 && a.Login() {
		status, text = do()
	}
	data := map[string]any{}
	if json.Unmarshal([]byte(text), &data) != nil {
		data = map[string]any{}
	}
	return status, data
}

// ---------------------------------------------------------------------------
// Pool watchdog
// ---------------------------------------------------------------------------

func proxyURLKey(raw string) (scheme, user, host, port string) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", "", ""
	}
	if u.User != nil {
		user = u.User.Username()
	}
	return strings.ToLower(u.Scheme), user, strings.ToLower(u.Hostname()), u.Port()
}

// ProxyURLMatches accepts http/socks5/https on the same user@host:port.
func ProxyURLMatches(actual, expected string) bool {
	if expected == "" {
		return true
	}
	as, au, ah, ap := proxyURLKey(actual)
	_, eu, eh, ep := proxyURLKey(expected)
	if ah == "" || eh == "" {
		return actual == expected
	}
	return au == eu && ah == eh && ap == ep && (as == "http" || as == "socks5" || as == "https")
}

// EvaluatePool lists pool/binding problems; empty means healthy.
func EvaluatePool(pool, settings map[string]any, c Config) []string {
	if pool == nil {
		return []string{"pool_missing"}
	}
	var problems []string
	if pool["isActive"] != true {
		problems = append(problems, "pool_inactive")
	}
	if pool["strictProxy"] != true {
		problems = append(problems, "strict_proxy_off")
	}
	if c.ExpectedProxyURL != "" && !ProxyURLMatches(str(pool["proxyUrl"]), c.ExpectedProxyURL) {
		problems = append(problems, "proxy_url_mismatch")
	}
	// A noProxy entry covering opencode.ai sends OpenCode traffic direct.
	var entries []string
	switch v := pool["noProxy"].(type) {
	case []any:
		for _, e := range v {
			entries = append(entries, str(e))
		}
	case string:
		entries = strings.Split(v, ",")
	}
	for _, e := range entries {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "opencode.ai" || e == "*.opencode.ai" || e == ".opencode.ai" || e == "*" ||
			strings.HasSuffix(e, ".opencode.ai") {
			problems = append(problems, "noproxy_blocks_opencode")
			break
		}
	}
	strat := asMap(asMap(settings["providerStrategies"])["opencode"])
	if str(strat["proxyPoolId"]) != str(pool["id"]) {
		problems = append(problems, "binding_wrong")
	}
	// rotateStrategy other than "none" makes 9Router ignore proxyPoolId.
	if r := str(strat["rotateStrategy"]); r != "" && r != "none" {
		problems = append(problems, "rotate_strategy_set")
	}
	return problems
}

func asMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (g *Guard) poolBody(proxyURL string) map[string]any {
	return map[string]any{"name": g.Cfg.PoolName, "type": "http", "proxyUrl": proxyURL,
		"noProxy": "localhost,127.0.0.1,.internal", "isActive": true, "strictProxy": true}
}

// WatchdogResult is one watchdog cycle.
type WatchdogResult struct {
	OK       bool
	Problems []string
	Repaired []string
	Degraded bool
}

// WatchdogCycle verifies and repairs the pool and the OpenCode binding.
// It never returns an error: a failure becomes degraded + a log line.
func (g *Guard) WatchdogCycle(admin Admin) WatchdogResult {
	st := g.St
	st.LastWatchdogAt = g.Now()
	res := WatchdogResult{}
	if g.Cfg.RouterPassword == "" {
		res.Degraded, st.WatchdogDegraded = true, true
		g.log("error", "watchdog_no_password", "note",
			"ROUTER_PASSWORD is empty; the pool watchdog cannot log in to the dashboard. "+
				"A deactivated pool will leak directly undetected. Set ROUTER_PASSWORD.")
		g.save()
		return res
	}
	err := g.watchdog(admin, &res)
	if err == nil {
		res.OK, st.WatchdogDegraded = true, false
		if len(res.Repaired) > 0 {
			g.log("warn", "watchdog_repaired", "repaired", res.Repaired, "problems", res.Problems)
		} else {
			g.log("info", "watchdog_ok", "pool", g.Cfg.PoolName)
		}
	} else {
		res.Degraded, st.WatchdogDegraded = true, true
		g.log("error", "watchdog_degraded", "error", truncate(err.Error(), 300), "note",
			"watchdog could not verify/repair the pool. Check the pool in the 9Router dashboard; "+
				"an inactive pool means OpenCode Free can leak directly.")
	}
	g.save()
	return res
}

func (g *Guard) watchdog(admin Admin, res *WatchdogResult) error {
	if !admin.HasCookie() && !admin.Login() {
		msg := "9Router dashboard login failed"
		if d := admin.LoginDetail(); len(d) >= 8 {
			msg += fmt.Sprintf(" (http=%v error=%v retry_in=%vs)", d[1], d[3], d[7])
		}
		return errors.New(msg)
	}
	minute := 30 * time.Second
	_, poolsDoc := admin.Call("GET", "/api/proxy-pools", nil, minute)
	var pool map[string]any
	if list, ok := poolsDoc["proxyPools"].([]any); ok {
		for _, p := range list {
			if m, ok := p.(map[string]any); ok && str(m["name"]) == g.Cfg.PoolName {
				pool = m
				break
			}
		}
	}
	_, settings := admin.Call("GET", "/api/settings", nil, minute)
	problems := EvaluatePool(pool, settings, g.Cfg)
	res.Problems = append([]string{}, problems...)
	expected := g.Cfg.ExpectedProxyURL
	if expected == "" && pool != nil {
		expected = str(pool["proxyUrl"])
	}
	if contains(problems, "pool_missing") {
		g.log("error", "watchdog_pool_missing", "note", "pool "+g.Cfg.PoolName+
			" is missing; the OpenCode Free binding without a pool means direct. Recreating the pool.")
		s, created := admin.Call("POST", "/api/proxy-pools", g.poolBody(expected), minute)
		pool = asMap(created["proxyPool"])
		if (s != 200 && s != 201) || str(pool["id"]) == "" {
			return fmt.Errorf("create pool failed http=%d", s)
		}
		res.Repaired = append(res.Repaired, "pool_created")
		problems = EvaluatePool(pool, settings, g.Cfg)
	}
	poolID := str(pool["id"])
	var configProblems []string
	for _, p := range problems {
		if p != "binding_wrong" && p != "rotate_strategy_set" {
			configProblems = append(configProblems, p)
		}
	}
	if len(configProblems) > 0 {
		if contains(configProblems, "pool_inactive") {
			g.log("error", "watchdog_pool_inactive_leak", "note",
				"inactive pool detected; while inactive, the OpenCode Free binding can leak directly. "+
					"Reactivating now (active+strictProxy = fail-closed).")
		}
		if s, _ := admin.Call("PUT", "/api/proxy-pools/"+poolID, g.poolBody(expected), minute); s != 200 && s != 201 {
			return fmt.Errorf("PUT pool failed http=%d", s)
		}
		res.Repaired = append(res.Repaired, "pool_config_fixed")
		if contains(configProblems, "proxy_url_mismatch") {
			g.log("warn", "watchdog_pool_url_changed", "note",
				"pool proxyUrl repaired. If chat returns 502 'proxy authorization required', restart 9Router.")
		}
	}
	if contains(problems, "binding_wrong") || contains(problems, "rotate_strategy_set") {
		strategies := asMap(settings["providerStrategies"])
		oc := asMap(strategies["opencode"])
		oc["proxyPoolId"] = poolID
		delete(oc, "rotateStrategy")
		strategies["opencode"] = oc
		if s, _ := admin.Call("PATCH", "/api/settings", map[string]any{"providerStrategies": strategies}, minute); s != 200 {
			return fmt.Errorf("PATCH settings failed http=%d", s)
		}
		res.Repaired = append(res.Repaired, "binding_fixed")
		g.log("error", "watchdog_binding_fixed", "note",
			"providerStrategies.opencode.proxyPoolId repaired to pool "+g.Cfg.PoolName+
				" (rotateStrategy removed: any value other than 'none' makes 9Router ignore the binding).")
	}
	// Test only as a repair step: a failed test deactivates a healthy pool
	// on the 9Router side, so a routine test would open the leak window.
	if len(res.Repaired) == 0 {
		return nil
	}
	_, test := admin.Call("POST", "/api/proxy-pools/"+poolID+"/test", nil, 60*time.Second)
	if test["ok"] == true {
		return nil
	}
	g.log("error", "watchdog_pool_test_failed", "error", truncate(str(test["error"]), 200),
		"status", test["status"], "note", "pool test failed; reactivating the pool (fail-closed) and triggering a hop.")
	admin.Call("PUT", "/api/proxy-pools/"+poolID, g.poolBody(expected), minute)
	res.Repaired = append(res.Repaired, "pool_reactivated_after_test")
	hopOK, _ := g.RequestHop(map[string]any{"reason": "proxy"})
	if hopOK {
		res.Repaired = append(res.Repaired, "hop_triggered")
	} else {
		res.Repaired = append(res.Repaired, "hop_failed")
	}
	_, test2 := admin.Call("POST", "/api/proxy-pools/"+poolID+"/test", nil, 60*time.Second)
	if test2["ok"] != true {
		admin.Call("PUT", "/api/proxy-pools/"+poolID, g.poolBody(expected), minute)
		return errors.New("pool test still failing after hop; pool kept active+strict (fail-closed 502, not a direct leak)")
	}
	res.Repaired = append(res.Repaired, "pool_test_ok_after_hop")
	return nil
}

// ---------------------------------------------------------------------------
// request-details poll (user walls)
// ---------------------------------------------------------------------------

// RouterUpstreamTimeout: 9Router's client aborts a stalled request here, so
// a probe the guard abandoned can still write its error row this late.
const RouterUpstreamTimeout = 120

func parseDetailTS(v any) float64 {
	switch x := v.(type) {
	case float64:
		return msOrSec(x)
	case string:
		t := strings.TrimSpace(x)
		if t == "" {
			return 0
		}
		if f, err := strconv.ParseFloat(t, 64); err == nil {
			return msOrSec(f)
		}
		return parseISO(t)
	}
	return 0
}

// LogsPollCycle reads request-details for new OpenCode errors. True means a
// fresh user wall: reroll, then probe. Never fails the caller.
func (g *Guard) LogsPollCycle(admin Admin) bool {
	now := g.Now()
	st := g.St
	if !admin.HasCookie() && !admin.Login() {
		// A skipped attempt was logged when it failed; logging every poll
		// is what produced 5k lines a day.
		if !admin.LoginSkipped() {
			g.log("warn", "logs_poll_login_failed", admin.LoginDetail()...)
		}
		return false
	}
	status, data := admin.Call("GET",
		"/api/usage/request-details?provider=opencode&status=error&page=1&pageSize=5", nil, 15*time.Second)
	if status != 200 {
		g.log("warn", "logs_poll_failed", "http_status", status)
		return false
	}
	details, _ := data["details"].([]any)
	if st.LogsPollOKAt == 0 {
		g.log("info", "logs_poll_ready", "details", len(details),
			"note", "request-details is readable; a new user error triggers a reroll")
		st.LogsPollOKAt = now
	}
	seen := map[string]bool{}
	for _, id := range st.SeenErrorIDs {
		seen[id] = true
	}
	trigger := false
	newestModel := ""
	for _, raw := range details {
		rec, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		rid := str(rec["id"])
		if rid == "" || seen[rid] {
			continue
		}
		seen[rid] = true
		st.SeenErrorIDs = append(st.SeenErrorIDs, rid)
		ts := parseDetailTS(rec["timestamp"])
		if ts == 0 || now-ts > g.Cfg.UserWallRecent {
			continue
		}
		// Errors from the guard's own probe window are not user walls.
		if st.LastProbeEndAt != 0 && ts <= st.LastProbeEndAt+5 {
			continue
		}
		model := strings.TrimSpace(str(rec["model"]))
		if st.ProbeLateErrorUntil != 0 && ts <= st.ProbeLateErrorUntil &&
			st.ProbeLateErrorModel != "" && model == st.ProbeLateErrorModel {
			g.log("info", "logs_probe_late_error_ignored", "detail_id", rid,
				"model", st.ProbeLateErrorModel, "error_at", logx.StampUnix(ts))
			continue
		}
		trigger = true
		if newestModel == "" {
			newestModel = model
		}
		g.log("warn", "logs_user_error_detected", "detail_id", rid, "model", model, "error_at", logx.StampUnix(ts),
			"note", "new OpenCode Free error in request-details; rerolling the egress before the probe")
	}
	if newestModel != "" {
		st.LastUserErrorModel = newestModel
	}
	if st.ProbeLateErrorUntil != 0 && now > st.ProbeLateErrorUntil {
		st.ProbeLateErrorUntil, st.ProbeLateErrorModel = 0, ""
	}
	g.save()
	return trigger
}
