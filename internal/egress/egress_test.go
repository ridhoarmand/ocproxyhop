package egress

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeOps scripts usque: per-slot running flags and queued start results.
type fakeOps struct {
	t        *testing.T
	e        *Egress
	running  map[string]bool
	starts   []Trace
	stops    []string
	stopSeen []string // health in egress-state.json at each Stop
	trace    Trace
	byPort   map[int]Trace
	targetOK bool
	register func(path string) (string, error)
	regCalls int
}

func (f *fakeOps) Start(slot string) error { return nil }
func (f *fakeOps) Stop(slot string) {
	f.stops = append(f.stops, slot)
	var st State
	_ = readJSON(f.e.Cfg.StateFile, &st)
	f.stopSeen = append(f.stopSeen, slot+":"+st.Health)
	f.running[slot] = false
}
func (f *fakeOps) Running(slot string) bool { return f.running[slot] }
func (f *fakeOps) Register(path string) (string, error) {
	f.regCalls++
	if f.register == nil {
		return "no register expected", errors.New("unexpected register")
	}
	return f.register(path)
}
func (f *fakeOps) Trace(port int, _ time.Duration) Trace {
	// startAndWait verifies a freshly started slot: consume the script.
	if len(f.starts) > 0 && !f.running[f.slotOf(port)] {
		t := f.starts[0]
		f.starts = f.starts[1:]
		if t.OK {
			f.running[f.slotOf(port)] = true
		} else {
			// usque died: make startAndWait stop waiting.
			f.running[f.slotOf(port)] = false
		}
		return t
	}
	if t, ok := f.byPort[port]; ok {
		return t
	}
	return f.trace
}
func (f *fakeOps) Target(int, time.Duration) error {
	if f.targetOK {
		return nil
	}
	return errors.New("CONNECT failed")
}
func (f *fakeOps) slotOf(port int) string {
	if port == f.e.Cfg.SocksPortAlt {
		return "b"
	}
	return "a"
}

func writeConfig(t *testing.T, path, ipv6 string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(map[string]string{"ipv6": ipv6, "ipv4": "172.16.0.2"})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func registerAs(t *testing.T, ipv6 string) func(string) (string, error) {
	return func(path string) (string, error) {
		writeConfig(t, path, ipv6)
		return "", nil
	}
}

var t0 = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func newTestEgress(t *testing.T) (*Egress, *fakeOps) {
	t.Helper()
	dir := t.TempDir()
	cfg := Config{StateDir: dir, UpstreamsFile: filepath.Join(dir, "upstreams.json"),
		StateFile: filepath.Join(dir, "egress-state.json"), SocksPort: 40000, SocksPortAlt: 40001,
		HopDrain: 60 * time.Second, SpareIdentities: 2, SpareRefillMin: 300 * time.Second,
		SpareMaxAge: 7 * 24 * time.Hour, RepairLogEvery: time.Hour}
	now := t0
	e := &Egress{Cfg: cfg, Now: func() time.Time { return now }}
	e.Sleep = func(d time.Duration) { now = now.Add(d) }
	f := &fakeOps{t: t, e: e, running: map[string]bool{"a": true},
		trace: Trace{OK: true, IP: "2606:4700:110:82ea::9", Warp: "on"}, targetOK: true}
	e.Ops = f
	writeConfig(t, e.SlotConfig("a"), "2606:4700:110:82ea::1")
	_ = e.WriteUpstreams(e.SlotPort("a"))
	return e, f
}

var newEgressTrace = Trace{OK: true, IP: "2606:4700:110:8173::9", Warp: "on"}

func TestCanonEgress(t *testing.T) {
	cases := map[string]string{
		"2606:4700:110:1234:5678::1": "2606:4700:110:1234::",
		"2606:4700::1":               "2606:4700::",
		"104.28.1.2":                 "104.28.1.2",
		"":                           "",
	}
	for in, want := range cases {
		if got := CanonEgress(in); got != want {
			t.Errorf("CanonEgress(%q)=%q want %q", in, got, want)
		}
	}
}

func TestNextFreeReset(t *testing.T) {
	before := time.Date(2026, 12, 2, 0, 30, 0, 0, time.UTC)
	if got := NextFreeReset(before); got != unix(time.Date(2026, 12, 2, 1, 5, 0, 0, time.UTC)) {
		t.Fatalf("same-day reset wrong: %v", got)
	}
	after := time.Date(2026, 12, 2, 3, 0, 0, 0, time.UTC)
	if got := NextFreeReset(after); got != unix(time.Date(2026, 12, 3, 1, 5, 0, 0, time.UTC)) {
		t.Fatalf("next-day reset wrong: %v", got)
	}
}

func TestBurntTTLClamped(t *testing.T) {
	st := &State{}
	st.MarkBurnt("198.51.100.7", unix(t0.Add(10*24*time.Hour)), t0)
	if st.Burnt["198.51.100.7"] != NextFreeReset(t0) {
		t.Fatal("far-future until must be clamped to the next reset")
	}
}

func TestStateFileCompatibleWithPython(t *testing.T) {
	e, _ := newTestEgress(t)
	py := `{"active_provider":"masque","health":"healthy","burnt":{"2a09:bac5:3a23:18be::":` +
		`9999999999},"epoch":402,"provider_canon":{},"repair_failures":0,"last_repair_at":0,` +
		`"last_ip":"2a09::1","last_error":"","active_slot":"b","drain":{"slot":"a","until":1}}`
	if err := os.WriteFile(e.Cfg.StateFile, []byte(py), 0o600); err != nil {
		t.Fatal(err)
	}
	st := e.LoadState()
	if st.Epoch != 402 || st.ActiveSlot != "b" || st.Drain == nil || len(st.Burnt) != 1 {
		t.Fatalf("python state not read: %+v", st)
	}
}

func TestHopIsMakeBeforeBreak(t *testing.T) {
	e, f := newTestEgress(t)
	e.InitState("healthy")
	f.register = registerAs(t, "2606:4700:110:8173::1")
	f.starts = []Trace{newEgressTrace}
	res := e.Hop(HopRequest{}, 4, time.Minute)
	if !res.OK || res.Slot != "b" || res.NewPrefix != "2606:4700:110:8173::" {
		t.Fatalf("hop failed: %+v", res)
	}
	for _, s := range f.stops {
		if s == "a" {
			t.Fatal("serving slot must not stop during a hop")
		}
	}
	st := e.LoadState()
	if st.ActiveSlot != "b" || st.Health != "healthy" || st.Drain == nil || st.Drain.Slot != "a" {
		t.Fatalf("state after hop: %+v", st)
	}
	if e.UpstreamsPort() != 40001 {
		t.Fatal("upstreams must point at the new slot")
	}
	if !st.IsBurnt("2606:4700:110:82ea::1", t0) {
		t.Fatal("old bucket must be burnt")
	}
}

func TestHopWithoutDrainStopsOldSlot(t *testing.T) {
	e, f := newTestEgress(t)
	f.register = registerAs(t, "2606:4700:110:8173::1")
	f.starts = []Trace{newEgressTrace}
	if res := e.Hop(HopRequest{}, 4, 0); !res.OK {
		t.Fatal(res.Error)
	}
	if f.running["a"] || e.LoadState().Drain != nil {
		t.Fatal("drain 0 must stop the old slot at once")
	}
}

func TestHopPrefersSpare(t *testing.T) {
	e, f := newTestEgress(t)
	writeConfig(t, filepath.Join(e.spareDir(), "spare-1.json"), "2606:4700:110:8173::1")
	f.starts = []Trace{newEgressTrace}
	res := e.Hop(HopRequest{}, 4, time.Minute)
	if !res.OK || !res.UsedSpare || f.regCalls != 0 || len(e.SpareFiles()) != 0 {
		t.Fatalf("spare not used: %+v regCalls=%d", res, f.regCalls)
	}
}

func TestFailedHopNeverTouchesServingSlot(t *testing.T) {
	e, f := newTestEgress(t)
	e.InitState("healthy")
	f.register = registerAs(t, "2606:4700:110:8173::1")
	f.targetOK = false
	f.starts = []Trace{newEgressTrace, newEgressTrace, newEgressTrace, newEgressTrace}
	res := e.Hop(HopRequest{}, 4, time.Minute)
	if res.OK || res.ErrorKind != "verify" || !strings.Contains(res.Error, "CONNECT failed") {
		t.Fatalf("expected verify failure: %+v", res)
	}
	for _, s := range f.stops {
		if s == "a" {
			t.Fatal("serving slot stopped")
		}
	}
	st := e.LoadState()
	if st.ActiveSlot != "a" || st.Health != "healthy" || e.UpstreamsPort() != 40000 {
		t.Fatalf("serving slot changed: %+v", st)
	}
}

func TestHopSame64TriesAnotherIdentity(t *testing.T) {
	e, f := newTestEgress(t)
	n := 0
	f.register = func(path string) (string, error) {
		n++
		ip := "2606:4700:110:9000::5"
		if n == 1 {
			ip = "2606:4700:110:82ea::5"
		}
		writeConfig(t, path, ip)
		return "", nil
	}
	f.starts = []Trace{{OK: true, IP: "2606:4700:110:9000::9", Warp: "on"}}
	if res := e.Hop(HopRequest{}, 4, time.Minute); !res.OK || n != 2 {
		t.Fatalf("res=%+v registrations=%d", res, n)
	}
}

func TestHopRejectsBurntCandidate(t *testing.T) {
	e, f := newTestEgress(t)
	st := e.LoadState()
	st.MarkBurnt("2606:4700:110:8173::9", 0, t0)
	e.SaveState(st)
	f.register = registerAs(t, "2606:4700:110:8173::1")
	f.starts = []Trace{newEgressTrace, newEgressTrace, newEgressTrace, newEgressTrace}
	if res := e.Hop(HopRequest{}, 4, time.Minute); res.OK {
		t.Fatal("burnt candidate accepted")
	}
	if e.LoadState().ActiveSlot != "a" {
		t.Fatal("active slot changed")
	}
}

func TestRateLimitedRegistrationBacksOff(t *testing.T) {
	e, f := newTestEgress(t)
	f.register = func(string) (string, error) {
		return "Failed to register: failed to parse error response: invalid character 'e' looking for beginning of value",
			errors.New("exit 1")
	}
	res := e.Hop(HopRequest{}, 4, time.Minute)
	if res.OK || res.ErrorKind != "rate_limited" || f.regCalls != 1 || res.RegisterBackoffS <= 0 {
		t.Fatalf("res=%+v calls=%d", res, f.regCalls)
	}
	res2 := e.Hop(HopRequest{}, 4, time.Minute)
	if res2.ErrorKind != "rate_limited" || f.regCalls != 1 {
		t.Fatalf("registered during backoff: %+v calls=%d", res2, f.regCalls)
	}
}

func TestBackoffEscalatesAndResets(t *testing.T) {
	e, _ := newTestEgress(t)
	st := e.noteRegister(false, "rate_limited", "x")
	if st.BackoffUntil != unix(t0.Add(10*time.Minute)) {
		t.Fatal("first backoff should be 10 min")
	}
	st = e.noteRegister(false, "rate_limited", "x")
	if st.BackoffUntil != unix(t0.Add(20*time.Minute)) {
		t.Fatal("second backoff should be 20 min")
	}
	st = e.noteRegister(true, "", "")
	if st.Level != 0 || st.BackoffUntil != 0 {
		t.Fatal("success must reset")
	}
}

func TestClassifyRegisterError(t *testing.T) {
	if ClassifyRegisterError("invalid character 'e' looking") != "rate_limited" ||
		ClassifyRegisterError("dial tcp: i/o timeout") != "network" ||
		ClassifyRegisterError("boom") != "other" {
		t.Fatal("classification")
	}
}

func TestFinishDrainAfterWindow(t *testing.T) {
	e, f := newTestEgress(t)
	f.register = registerAs(t, "2606:4700:110:8173::1")
	f.starts = []Trace{newEgressTrace}
	e.Hop(HopRequest{}, 4, 30*time.Second)
	if e.FinishDrain() {
		t.Fatal("drain finished early")
	}
	e.Sleep(31 * time.Second)
	if !e.FinishDrain() || f.running["a"] {
		t.Fatal("old slot must stop after the window")
	}
}

func TestRefillSpare(t *testing.T) {
	e, f := newTestEgress(t)
	f.register = registerAs(t, "2606:4700:110:7000::1")
	if r := e.RefillSpare(); r.Action != "added" {
		t.Fatalf("got %+v", r)
	}
	if r := e.RefillSpare(); r.Action != "wait" {
		t.Fatalf("got %+v", r)
	}
	e.Sleep(301 * time.Second)
	if r := e.RefillSpare(); r.Action != "added" {
		t.Fatalf("got %+v", r)
	}
	e.Sleep(time.Hour)
	if r := e.RefillSpare(); r.Action != "none" || len(e.SpareFiles()) != 2 {
		t.Fatalf("got %+v", r)
	}
}

func TestRefillWaitsOutBackoff(t *testing.T) {
	e, f := newTestEgress(t)
	e.noteRegister(false, "rate_limited", "x")
	if r := e.RefillSpare(); r.Action != "backoff" || f.regCalls != 0 {
		t.Fatalf("got %+v", r)
	}
}

func TestStaleSpareDiscarded(t *testing.T) {
	e, _ := newTestEgress(t)
	p := filepath.Join(e.spareDir(), "spare-1.json")
	writeConfig(t, p, "2606:4700:110:7000::1")
	old := t0.Add(-8 * 24 * time.Hour)
	_ = os.Chtimes(p, old, old)
	if e.TakeSpare(filepath.Join(t.TempDir(), "d.json"), "") || fileExists(p) {
		t.Fatal("stale spare must be discarded")
	}
}

func TestLegacyLayoutMigrates(t *testing.T) {
	e, _ := newTestEgress(t)
	_ = os.RemoveAll(e.SlotDir("a"))
	writeConfig(t, filepath.Join(e.masqueDir(), "config.json"), "2606:4700:110:5555::1")
	if _, migrated := e.InitState("degraded"); !migrated {
		t.Fatal("not migrated")
	}
	if ConfigDevice64(e.SlotConfig("a")) != "2606:4700:110:5555::" {
		t.Fatal("identity lost")
	}
}

func TestInitStateClearsDrain(t *testing.T) {
	e, _ := newTestEgress(t)
	st := e.LoadState()
	st.Drain = &Drain{Slot: "b", Until: unix(t0) + 99}
	e.SaveState(st)
	e.InitState("degraded")
	if e.LoadState().Drain != nil {
		t.Fatal("stale drain kept")
	}
}

func TestEnsureHealthyIsNoop(t *testing.T) {
	e, f := newTestEgress(t)
	if r := e.Ensure(false); !r.OK || r.Action != "none" || len(f.stops) != 0 {
		t.Fatalf("got %+v stops=%v", r, f.stops)
	}
}

func TestEnsureRepairPublishesDegradedFirst(t *testing.T) {
	e, f := newTestEgress(t)
	e.InitState("healthy")
	f.starts = []Trace{{OK: true, IP: "2606:4700:110:82ea::9", Warp: "on"}}
	r := e.Ensure(true)
	if !r.OK || len(f.stopSeen) == 0 || f.stopSeen[0] != "a:degraded" {
		t.Fatalf("got %+v seen=%v", r, f.stopSeen)
	}
	if e.LoadState().Health != "healthy" {
		t.Fatal("not healthy after repair")
	}
}

func TestEnsureDeadProcessRestartsSameIdentity(t *testing.T) {
	e, f := newTestEgress(t)
	f.running["a"] = false
	f.starts = []Trace{{OK: true, IP: "2606:4700:110:82ea::9", Warp: "on"}}
	if r := e.Ensure(false); !r.OK || r.Action != "restart" || f.regCalls != 0 {
		t.Fatalf("got %+v", r)
	}
}

func TestEnsureSecondFailureRegisters(t *testing.T) {
	e, f := newTestEgress(t)
	f.running["a"] = false
	st := e.LoadState()
	st.RepairFailures = 1
	e.SaveState(st)
	f.register = registerAs(t, "2606:4700:110:9000::1")
	f.starts = []Trace{{Error: "down"}, {OK: true, IP: "2606:4700:110:9000::9", Warp: "on"}}
	r := e.Ensure(false)
	if !r.OK || r.Action != "register" || ConfigDevice64(e.SlotConfig("a")) != "2606:4700:110:9000::" {
		t.Fatalf("got %+v", r)
	}
}

func TestEnsureFailureReportsError(t *testing.T) {
	e, f := newTestEgress(t)
	f.running["a"] = false
	f.starts = []Trace{{Error: "down"}}
	r := e.Ensure(false)
	if r.OK || r.Error == "" {
		t.Fatalf("got %+v", r)
	}
}

func TestEnsureStopsStrayIdleSlot(t *testing.T) {
	e, f := newTestEgress(t)
	f.running["b"] = true
	e.Ensure(false)
	if f.running["b"] {
		t.Fatal("stray idle slot kept running")
	}
}

func TestEnsureUpstreamsFollowActiveSlot(t *testing.T) {
	e, f := newTestEgress(t)
	st := e.LoadState()
	st.ActiveSlot = "b"
	e.SaveState(st)
	f.running["b"] = true
	e.Ensure(false)
	if e.UpstreamsPort() != 40001 {
		t.Fatal("upstreams not synced to active slot")
	}
}

func TestControlAPI(t *testing.T) {
	e, f := newTestEgress(t)
	e.Cfg.HopToken = "tok"
	e.InitState("healthy")
	f.register = registerAs(t, "2606:4700:110:8173::1")
	f.starts = []Trace{newEgressTrace}
	c := &Control{E: e, stop: make(chan struct{})}
	srv := httptest.NewServer(c.Handler())
	defer srv.Close()

	resp, _ := http.Get(srv.URL + "/healthz")
	if resp.StatusCode != 200 {
		t.Fatalf("healthz %d", resp.StatusCode)
	}
	resp, _ = http.Get(srv.URL + "/status")
	if resp.StatusCode != 401 {
		t.Fatal("status must require the token")
	}
	req, _ := http.NewRequest("POST", srv.URL+"/hop", strings.NewReader(`{"reason":"manual"}`))
	req.Header.Set("Authorization", "Bearer tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("hop: %v %v", err, resp.StatusCode)
	}
	var res HopResult
	_ = json.NewDecoder(resp.Body).Decode(&res)
	if !res.OK || res.Slot != "b" {
		t.Fatalf("hop result %+v", res)
	}
	req, _ = http.NewRequest("POST", srv.URL+"/hop", strings.NewReader(`{`))
	req.Header.Set("Authorization", "Bearer tok")
	resp, _ = http.DefaultClient.Do(req)
	if resp.StatusCode != 400 {
		t.Fatal("bad JSON must be 400")
	}
}

func TestShimRewrite(t *testing.T) {
	if h, p := RewriteTarget("CloudflareAccess.com", 443, "162.159.198.2"); h != "162.159.198.2" || p != 443 {
		t.Fatal("rewrite")
	}
	if h, _ := RewriteTarget("example.com", 443, "1.2.3.4"); h != "example.com" {
		t.Fatal("must not rewrite other hosts")
	}
	if ParseUpstreamProxy("http://user:pw@proxy:8080/") != "proxy:8080" || ParseUpstreamProxy("proxy") != "proxy:3128" {
		t.Fatal("parse upstream")
	}
}

func TestHopWaitsForARunningCheck(t *testing.T) {
	e, f := newTestEgress(t)
	f.register = registerAs(t, "2606:4700:110:8173::1")
	f.starts = []Trace{newEgressTrace}
	e.mu.Lock()
	go func() { time.Sleep(300 * time.Millisecond); e.mu.Unlock() }()
	if res := e.Hop(HopRequest{}, 4, time.Minute); !res.OK {
		t.Fatalf("hop must wait for the lock: %+v", res)
	}
	old := HopLockWait
	HopLockWait = 200 * time.Millisecond
	defer func() { HopLockWait = old }()
	e.mu.Lock()
	defer e.mu.Unlock()
	if res := e.Hop(HopRequest{}, 4, time.Minute); res.ErrorKind != "busy" {
		t.Fatalf("a long-held lock must still report busy: %+v", res)
	}
}

func TestHotStandbyMakesTheNextHopASwitch(t *testing.T) {
	e, f := newTestEgress(t)
	e.Cfg.HotStandby = true
	e.InitState("healthy")
	writeConfig(t, filepath.Join(e.spareDir(), "spare-1.json"), "2606:4700:110:8173::1")
	f.starts = []Trace{newEgressTrace}
	if r := e.Ensure(false); !r.OK {
		t.Fatalf("ensure %+v", r)
	}
	st := e.LoadState()
	if st.Standby == nil || st.Standby.Slot != "b" || !f.running["b"] {
		t.Fatalf("standby not prepared: %+v", st.Standby)
	}
	if e.Ensure(false); !f.running["b"] {
		t.Fatal("ensure must keep the standby running")
	}
	f.byPort = map[int]Trace{40001: newEgressTrace} // the standby still answers
	f.register = func(string) (string, error) { t.Fatal("standby hop must not register"); return "", nil }
	res := e.Hop(HopRequest{}, 4, time.Minute)
	if !res.OK || !res.Standby || res.Slot != "b" {
		t.Fatalf("hop %+v", res)
	}
	if e.LoadState().Standby != nil {
		t.Fatal("standby must be consumed")
	}
}

func TestSpentStandbyFallsBackToColdHop(t *testing.T) {
	e, f := newTestEgress(t)
	e.Cfg.HotStandby = true
	writeConfig(t, filepath.Join(e.spareDir(), "spare-1.json"), "2606:4700:110:8173::1")
	f.starts = []Trace{newEgressTrace}
	e.Ensure(false)
	st := e.LoadState()
	st.MarkBurnt("2606:4700:110:8173::9", 0, t0) // standby address got spent meanwhile
	e.SaveState(st)
	f.byPort = map[int]Trace{40001: newEgressTrace}
	f.register = registerAs(t, "2606:4700:110:9000::1")
	f.starts = []Trace{{OK: true, IP: "2606:4700:110:9000::9", Warp: "on"}}
	res := e.Hop(HopRequest{}, 4, time.Minute)
	if !res.OK || res.Standby || res.NewPrefix != "2606:4700:110:9000::" {
		t.Fatalf("hop %+v", res)
	}
}

func TestNoStandbyWhenDisabledOrNoSpare(t *testing.T) {
	e, f := newTestEgress(t)
	e.Cfg.HotStandby = true
	e.Ensure(false) // no spare: never registers for a standby
	if f.regCalls != 0 || e.LoadState().Standby != nil {
		t.Fatal("standby must only use spares")
	}
	e.Cfg.HotStandby = false
	writeConfig(t, filepath.Join(e.spareDir(), "spare-1.json"), "2606:4700:110:8173::1")
	e.Ensure(false)
	if e.LoadState().Standby != nil || f.running["b"] {
		t.Fatal("disabled standby started")
	}
}

func TestHopReconnectsOwnIdentityFirst(t *testing.T) {
	e, f := newTestEgress(t)
	e.Cfg.ReconnectTries = 6
	e.Cfg.AvoidPrefixes = []string{"2a09:bac1:"}
	e.InitState("healthy")
	writeConfig(t, e.SlotConfig("b"), "2606:4700:110:4444::1") // idle slot keeps its identity
	st := e.LoadState()
	st.MarkBurnt("2a09:bac5:3a22:37f5::1", 0, t0)
	e.SaveState(st)
	f.starts = []Trace{
		{OK: true, IP: "2a09:bac5:3a22:37f5::7", Warp: "on"}, // spent
		{OK: true, IP: "2a09:bac1:34a0:18::3", Warp: "on"},   // shared pool: avoided
		{OK: true, IP: "2a09:bac5:3a25:25af::9", Warp: "on"}, // fresh
	}
	res := e.Hop(HopRequest{}, 4, time.Minute)
	if !res.OK || res.Reconnects != 3 || res.Registered || res.UsedSpare || res.NewPrefix != "2a09:bac5:3a25:25af::" {
		t.Fatalf("hop %+v", res)
	}
	if f.regCalls != 0 {
		t.Fatal("a reconnect hop must not register")
	}
}

func TestBrokenIdentityFallsBackToRegistration(t *testing.T) {
	e, f := newTestEgress(t)
	e.Cfg.ReconnectTries = 6
	e.InitState("healthy")
	writeConfig(t, e.SlotConfig("b"), "2606:4700:110:4444::1")
	f.register = registerAs(t, "2606:4700:110:5555::1")
	f.starts = []Trace{{Error: "tunnel down"}, {OK: true, IP: "2a09:bac5:3a25:25af::9", Warp: "on"}}
	res := e.Hop(HopRequest{}, 4, time.Minute)
	if !res.OK || res.Reconnects != 1 || !res.Registered || f.regCalls != 1 {
		t.Fatalf("hop %+v regs=%d", res, f.regCalls)
	}
}

func TestAvoidedPrefixAcceptedOnLastTry(t *testing.T) {
	e, f := newTestEgress(t)
	e.Cfg.ReconnectTries = 1
	e.Cfg.AvoidPrefixes = []string{"2a09:bac1:"}
	e.InitState("healthy")
	writeConfig(t, e.SlotConfig("b"), "2606:4700:110:4444::1")
	f.register = registerAs(t, "2606:4700:110:5555::1")
	f.starts = []Trace{{OK: true, IP: "2a09:bac1:34a0:18::3", Warp: "on"}, {OK: true, IP: "2a09:bac1:3480:18::4", Warp: "on"}}
	res := e.Hop(HopRequest{}, 1, time.Minute)
	if !res.OK || res.NewPrefix != "2a09:bac1:3480:18::" {
		t.Fatalf("an avoided address is still better than no hop: %+v", res)
	}
}

func TestStandbyRerollsUntilPreferred(t *testing.T) {
	e, f := newTestEgress(t)
	e.Cfg.HotStandby = true
	e.Cfg.StandbyTries = 4
	e.Cfg.AvoidPrefixes = []string{"2a09:bac1:"}
	e.InitState("healthy")
	writeConfig(t, e.SlotConfig("b"), "2606:4700:110:4444::1")
	f.starts = []Trace{
		{OK: true, IP: "2a09:bac1:34c0:18::3", Warp: "on"},
		{OK: true, IP: "2a09:bac5:3a24:1028::5", Warp: "on"},
	}
	if r := e.Ensure(false); !r.OK {
		t.Fatalf("ensure %+v", r)
	}
	st := e.LoadState()
	if st.Standby == nil || st.Standby.IP != "2a09:bac5:3a24:1028::5" || f.regCalls != 0 {
		t.Fatalf("standby %+v regs=%d", st.Standby, f.regCalls)
	}
	// The standby address gets spent: the next check rerolls it.
	st.MarkBurnt("2a09:bac5:3a24:1028::5", 0, t0)
	e.SaveState(st)
	f.starts = []Trace{{OK: true, IP: "2a09:bac5:3a26:30c8::6", Warp: "on"}}
	e.Ensure(false)
	if sb := e.LoadState().Standby; sb == nil || sb.IP != "2a09:bac5:3a26:30c8::6" {
		t.Fatalf("spent standby not rerolled: %+v", sb)
	}
}

func TestNewIdentityIsReconnectedNotReplaced(t *testing.T) {
	e, f := newTestEgress(t)
	e.Cfg.ReconnectTries = 3
	e.Cfg.AvoidPrefixes = []string{"2a09:bac1:"}
	e.InitState("healthy")
	f.register = registerAs(t, "2606:4700:110:5555::1") // slot b has no identity yet
	f.starts = []Trace{{OK: true, IP: "2a09:bac1:34a0:18::3", Warp: "on"}, {OK: true, IP: "2a09:bac5:3a21:18be::4", Warp: "on"}}
	res := e.Hop(HopRequest{}, 4, time.Minute)
	if !res.OK || f.regCalls != 1 || res.Reconnects != 1 || res.NewPrefix != "2a09:bac5:3a21:18be::" {
		t.Fatalf("hop %+v regs=%d", res, f.regCalls)
	}
}
