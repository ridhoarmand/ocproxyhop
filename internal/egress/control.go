package egress

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// logEvent prints one JSON log line, same shape as the Python control.
func logEvent(event string, kv ...any) {
	rec := map[string]any{
		"ts":        time.Now().UTC().Format("2006-01-02T15:04:05Z"),
		"component": "control",
		"event":     event,
	}
	for i := 0; i+1 < len(kv); i += 2 {
		if k, ok := kv[i].(string); ok {
			rec[k] = kv[i+1]
		}
	}
	data, _ := json.Marshal(rec)
	fmt.Fprintln(os.Stdout, string(data))
}

// Control serves /healthz, /status and /hop and runs the background loops.
type Control struct {
	E   *Egress
	Ops interface{ StopAll() }

	lastHealth    string
	lastRepairLog time.Time
	stop          chan struct{}
	stopOnce      sync.Once
}

func (c *Control) authorized(r *http.Request) bool {
	tok := c.E.Cfg.HopToken
	if tok == "" {
		return true
	}
	got := r.Header.Get("Authorization")
	return subtle.ConstantTimeCompare([]byte(got), []byte("Bearer "+tok)) == 1
}

func writeJSONResponse(w http.ResponseWriter, status int, v any) {
	data, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

// Handler is the control API.
func (c *Control) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		st := c.E.LoadState()
		healthy := st.Health == "healthy"
		code := http.StatusOK
		if !healthy {
			code = http.StatusServiceUnavailable
		}
		h := "degraded"
		if healthy {
			h = "healthy"
		}
		writeJSONResponse(w, code, map[string]any{"ok": healthy, "health": h,
			"active_provider": "masque", "epoch": st.Epoch})
	})
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		if !c.authorized(r) {
			writeJSONResponse(w, 401, map[string]any{"ok": false, "error": "unauthorized"})
			return
		}
		writeJSONResponse(w, 200, c.E.LiveStatus())
	})
	mux.HandleFunc("/hop", func(w http.ResponseWriter, r *http.Request) {
		if !c.authorized(r) {
			writeJSONResponse(w, 401, map[string]any{"ok": false, "error": "unauthorized"})
			return
		}
		if r.Method != http.MethodPost {
			writeJSONResponse(w, 404, map[string]any{"ok": false, "error": "not found"})
			return
		}
		var req HopRequest
		body, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if len(body) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				writeJSONResponse(w, 400, map[string]any{"ok": false, "error": "invalid JSON body"})
				return
			}
		}
		res := c.E.Hop(req, 4, c.E.Cfg.HopDrain)
		if res.ErrorKind == "busy" {
			writeJSONResponse(w, 409, map[string]any{"ok": false, "error": "another hop is running",
				"error_kind": "busy"})
			return
		}
		if res.OK && res.DrainS > 0 {
			time.AfterFunc(time.Duration(res.DrainS+1)*time.Second, func() { c.E.FinishDrain() })
		}
		logEvent("hop", "ok", res.OK, "reason", req.Reason, "slot", res.Slot,
			"used_spare", res.UsedSpare, "switch_ms", res.SwitchMS, "attempts", res.Attempts,
			"error_kind", res.ErrorKind, "error", tail(res.Error, 200))
		code := http.StatusOK
		if !res.OK {
			code = http.StatusBadGateway
		}
		writeJSONResponse(w, code, res)
	})
	return mux
}

func (c *Control) reconcileOnce() {
	res := c.E.Ensure(false)
	st := c.E.LoadState()
	health := "degraded"
	if st.Health == "healthy" {
		health = "healthy"
	}
	if health != c.lastHealth {
		logEvent("egress_health", "health", health, "ip", st.LastIP, "error", st.LastError)
		c.lastHealth = health
	}
	if res.Action != "" && res.Action != "none" && res.Action != "busy" {
		if time.Since(c.lastRepairLog) >= c.E.Cfg.RepairLogEvery {
			c.lastRepairLog = time.Now()
			errText := res.Error
			if errText == "" {
				errText = res.Egress.Error
			}
			logEvent("egress_repaired", "action", res.Action, "ok", res.OK, "ip", res.Egress.IP,
				"source", res.Source, "error_kind", res.ErrorKind, "error", tail(errText, 200))
		}
	}
}

func (c *Control) wait(d time.Duration) bool {
	select {
	case <-c.stop:
		return false
	case <-time.After(d):
		return true
	}
}

func (c *Control) reconciler() {
	for {
		c.reconcileOnce()
		interval := c.E.Cfg.EnsureBad
		if c.E.LoadState().Health == "healthy" {
			interval = c.E.Cfg.EnsureOK
		}
		if !c.wait(max(2*time.Second, interval)) {
			return
		}
	}
}

func (c *Control) spareKeeper() {
	last := ""
	for {
		res := c.E.RefillSpare()
		if res.Action == "added" || res.Action == "failed" || (res.Action == "backoff" && last != "backoff") {
			logEvent("spare_"+res.Action, "spares", res.Spares, "kind", res.Kind,
				"error", res.Error, "backoff_s", res.Backoff)
		}
		last = res.Action
		if !c.wait(max(5*time.Second, c.E.Cfg.SpareCheck)) {
			return
		}
	}
}

// Stop ends the loops.
func (c *Control) Stop() { c.stopOnce.Do(func() { close(c.stop) }) }

// Run is the egress child: prepare state, start the loops, serve control.
func Run(ctx context.Context) int {
	cfg := ConfigFromEnv()
	if cfg.HopToken == "" && !cfg.AllowNoToken {
		logEvent("missing_token", "error", "HOP_TOKEN is empty. Set HOP_TOKEN, or ALLOW_NO_HOP_TOKEN=1 for local development.")
		return 2
	}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		logEvent("state_dir_error", "error", err.Error())
		return 1
	}
	probe := filepath.Join(cfg.StateDir, ".writable-test")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		logEvent("state_dir_error", "error", fmt.Sprintf("%s is not writable by uid %d", cfg.StateDir, os.Getuid()))
		return 1
	}
	_ = os.Remove(probe)
	// Locks from the Python egress are meaningless now (in-process mutex).
	_ = os.RemoveAll(filepath.Join(cfg.StateDir, "masque.lock"))

	e := New(cfg, nil)
	ops := NewUsqueOps(e)
	e.Ops = ops
	syscall.Umask(0o077)

	if cfg.UpstreamProxy != "" {
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.ShimPort)))
		if err != nil {
			logEvent("shim_error", "error", err.Error())
			return 1
		}
		go ServeShim(ln, cfg.UpstreamProxy, e)
	}

	st, migrated := e.InitState("degraded")
	if err := e.WriteUpstreams(e.SlotPort(st.ActiveSlot)); err != nil {
		logEvent("upstreams_error", "error", err.Error())
		return 1
	}
	if _, err := exec.LookPath(cfg.UsqueBin); err != nil {
		logEvent("usque_missing", "error", cfg.UsqueBin+" not found; egress stays degraded")
	}

	c := &Control{E: e, Ops: ops, stop: make(chan struct{})}
	addr := net.JoinHostPort(cfg.ControlHost, strconv.Itoa(cfg.ControlPort))
	srv := &http.Server{Addr: addr, Handler: c.Handler(), ReadHeaderTimeout: 10 * time.Second}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		logEvent("control_error", "error", err.Error())
		return 1
	}
	go c.reconciler()
	go c.spareKeeper()
	auth := "on"
	if cfg.HopToken == "" {
		auth = "off"
	}
	logEvent("control_start", "listen", addr, "auth", auth, "slots",
		fmt.Sprintf("127.0.0.1:%d/%d", cfg.SocksPort, cfg.SocksPortAlt), "migrated", migrated)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		select {
		case <-sig:
		case <-ctx.Done():
		}
		c.Stop()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	err = srv.Serve(ln)
	c.Stop()
	ops.StopAll()
	if err != nil && err != http.ErrServerClosed {
		logEvent("control_error", "error", err.Error())
		return 1
	}
	return 0
}
