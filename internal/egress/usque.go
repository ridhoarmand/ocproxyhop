package egress

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"ocproxyhop/internal/proxy"
)

// UsqueOps runs real usque processes and verifies them over SOCKS5.
type UsqueOps struct {
	E *Egress

	mu    sync.Mutex
	procs map[string]*exec.Cmd
	done  map[string]chan struct{}
}

// NewUsqueOps binds process management to an egress (paths, flags).
func NewUsqueOps(e *Egress) *UsqueOps {
	return &UsqueOps{E: e, procs: map[string]*exec.Cmd{}, done: map[string]chan struct{}{}}
}

func (u *UsqueOps) pidFile(slot string) string { return filepath.Join(u.E.SlotDir(slot), "usque.pid") }

func (u *UsqueOps) args(slot string) []string {
	cfg := u.E.Cfg
	args := []string{"-c", u.E.SlotConfig(slot), "socks", "-b", "127.0.0.1",
		"-p", strconv.Itoa(u.E.SlotPort(slot))}
	if cfg.HTTP2 || cfg.UpstreamProxy != "" {
		args = append(args, "--http2")
	}
	if cfg.Insecure {
		args = append(args, "--insecure")
	}
	return args
}

// env drops inherited proxies; with MASQUE_UPSTREAM_PROXY usque goes
// through the local CONNECT-rewrite shim instead.
func (u *UsqueOps) env() []string {
	var env []string
	for _, kv := range os.Environ() {
		k := strings.ToUpper(strings.SplitN(kv, "=", 2)[0])
		if k == "HTTPS_PROXY" || k == "HTTP_PROXY" || k == "ALL_PROXY" {
			continue
		}
		env = append(env, kv)
	}
	if u.E.Cfg.UpstreamProxy != "" {
		p := fmt.Sprintf("http://127.0.0.1:%d", u.E.Cfg.ShimPort)
		env = append(env, "HTTPS_PROXY="+p, "https_proxy="+p, "HTTP_PROXY="+p, "http_proxy="+p)
	}
	return env
}

// Start launches usque for slot unless it already runs.
func (u *UsqueOps) Start(slot string) error {
	if u.Running(slot) {
		return nil
	}
	if err := os.MkdirAll(u.E.SlotDir(slot), 0o700); err != nil {
		return err
	}
	logf, err := os.OpenFile(filepath.Join(u.E.SlotDir(slot), "usque.log"),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	cmd := exec.Command(u.E.Cfg.UsqueBin, u.args(slot)...)
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.Env = u.env()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		logf.Close()
		return err
	}
	done := make(chan struct{})
	u.mu.Lock()
	u.procs[slot], u.done[slot] = cmd, done
	u.mu.Unlock()
	_ = os.WriteFile(u.pidFile(slot), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
	go func() {
		_ = cmd.Wait()
		logf.Close()
		close(done)
	}()
	return nil
}

// Running reports whether slot's usque is alive.
func (u *UsqueOps) Running(slot string) bool {
	u.mu.Lock()
	done := u.done[slot]
	u.mu.Unlock()
	if done != nil {
		select {
		case <-done:
			return false
		default:
			return true
		}
	}
	// A usque from an earlier control process (pid file only).
	pid := u.filePid(slot)
	return pid > 0 && syscall.Kill(pid, 0) == nil
}

func (u *UsqueOps) filePid(slot string) int {
	data, err := os.ReadFile(u.pidFile(slot))
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	return pid
}

// Stop terminates slot's usque (TERM, then KILL after 2 s).
func (u *UsqueOps) Stop(slot string) {
	u.mu.Lock()
	cmd, done := u.procs[slot], u.done[slot]
	delete(u.procs, slot)
	delete(u.done, slot)
	u.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	} else if pid := u.filePid(slot); pid > 0 {
		_ = syscall.Kill(pid, syscall.SIGTERM)
		for i := 0; i < 20 && syscall.Kill(pid, 0) == nil; i++ {
			time.Sleep(100 * time.Millisecond)
		}
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	_ = os.Remove(u.pidFile(slot))
}

// StopAll stops both slots.
func (u *UsqueOps) StopAll() {
	for _, s := range Slots {
		u.Stop(s)
	}
}

// Register runs `usque register` into configPath (non-interactive).
func (u *UsqueOps) Register(configPath string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, u.E.Cfg.UsqueBin, "-c", configPath,
		"register", "-a", "-n", "ocproxyhop-masque")
	cmd.Env = u.env()
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return string(out), errors.New("register timed out")
	}
	return string(out), err
}

// socksClient is an HTTP client whose every connection goes through the
// slot's SOCKS5 port, with hostnames resolved by the tunnel.
func socksClient(port int, timeout time.Duration) *http.Client {
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, ps, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		p, _ := strconv.Atoi(ps)
		d := net.Dialer{Timeout: timeout}
		conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			return nil, err
		}
		_ = conn.SetDeadline(time.Now().Add(timeout))
		if err := proxy.SOCKS5Connect(conn, host, p, "", ""); err != nil {
			conn.Close()
			return nil, err
		}
		_ = conn.SetDeadline(time.Time{})
		return conn, nil
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:             nil,
			DialContext:       dial,
			TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12},
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Trace fetches the Cloudflare trace through the slot (warp=on, ip=...).
func (u *UsqueOps) Trace(port int, timeout time.Duration) Trace {
	resp, err := socksClient(port, timeout).Get(u.E.Cfg.TraceURL)
	if err != nil {
		return Trace{Error: tail(err.Error(), 200)}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Trace{Error: fmt.Sprintf("trace http %d", resp.StatusCode)}
	}
	var t Trace
	sc := bufio.NewScanner(io.LimitReader(resp.Body, 64<<10))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		switch k {
		case "ip":
			t.IP = v
		case "warp":
			t.Warp = v
		}
	}
	t.OK = t.IP != "" && (t.Warp == "on" || t.Warp == "plus")
	if t.IP == "" {
		t.Error = "no ip"
	}
	return t
}

// Target checks that the slot reaches the origin the proxy exists for.
// Any HTTP response counts (403/429 still prove the tunnel got there).
func (u *UsqueOps) Target(port int, timeout time.Duration) error {
	req, err := http.NewRequest(http.MethodHead, u.E.Cfg.TargetURL, nil)
	if err != nil {
		return err
	}
	resp, err := socksClient(port, timeout).Do(req)
	if err != nil {
		return errors.New(tail(err.Error(), 200))
	}
	resp.Body.Close()
	return nil
}
