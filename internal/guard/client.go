package guard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// HTTPFunc performs one request: (status, body, headers). Status 0 means a
// network error. Tests replace it.
type HTTPFunc func(method, url string, headers map[string]string, body []byte, timeout time.Duration) (int, string, http.Header)

// DefaultHTTP sends a request without any environment proxy.
func DefaultHTTP(method, url string, headers map[string]string, body []byte, timeout time.Duration) (int, string, http.Header) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		return 0, "", nil
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := &http.Client{Timeout: timeout, Transport: &http.Transport{Proxy: nil}}
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", nil
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp.StatusCode, string(data), resp.Header
}

// ProbeResult is one probe verdict.
type ProbeResult struct {
	Class      string
	Status     int
	Snippet    string
	RetryAfter int
	BackAt     float64
	Model      string // verdict model ("" when every candidate was unavailable)
	Stream     bool
}

// Guard holds the configuration, state and every side effect.
type Guard struct {
	Cfg Config
	St  *HopState

	HTTP HTTPFunc
	// Probe runs one probe for (model, stream); nil = real 9Router probe.
	Probe func(model string, stream bool) ProbeResult
	// Hop asks the egress for a new address; nil = real control call.
	Hop func(payload map[string]any) (bool, map[string]any)
	// FetchModels lists free model candidates; nil = GET /v1/models.
	FetchModels  func() []string
	CheckHealth  func() bool
	EgressStatus func() map[string]any
	Log          func(level, event string, kv ...any)
	Now          func() float64
	Sleep        func(seconds float64)
	// RealClock: sleeps really happen (production). Tests advance "now".
	RealClock bool
}

// New wires a guard to the real network and clock.
func New(cfg Config) *Guard {
	g := &Guard{Cfg: cfg, HTTP: DefaultHTTP, RealClock: true,
		Now:   func() float64 { return epoch(time.Now()) },
		Sleep: func(s float64) { time.Sleep(time.Duration(s * float64(time.Second))) },
		Log:   LogJSON,
	}
	g.St = LoadState(cfg.StateFile, g.Now())
	return g
}

// LogJSON prints {"ts","level","event",...} to stdout like the Python guard.
func LogJSON(level, event string, kv ...any) {
	rec := map[string]any{"ts": time.Now().UTC().Format("2006-01-02T15:04:05Z"),
		"level": level, "event": event}
	for i := 0; i+1 < len(kv); i += 2 {
		if k, ok := kv[i].(string); ok {
			rec[k] = kv[i+1]
		}
	}
	data, _ := json.Marshal(rec)
	fmt.Fprintln(os.Stdout, string(data))
}

func (g *Guard) log(level, event string, kv ...any) {
	if g.Log != nil {
		g.Log(level, event, kv...)
	}
}

func (g *Guard) save() {
	if err := SaveState(g.Cfg.StateFile, g.St); err != nil {
		g.log("warn", "state_write_failed", "error", err.Error())
	}
}

func (g *Guard) checkHealth() bool {
	if g.CheckHealth != nil {
		return g.CheckHealth()
	}
	status, _, _ := g.HTTP("GET", g.Cfg.RouterBase+"/api/health", nil, nil, 10*time.Second)
	return status == 200
}

func (g *Guard) fetchFreeModels() []string {
	if g.FetchModels != nil {
		return g.FetchModels()
	}
	h := map[string]string{}
	if g.Cfg.RouterAPIKey != "" {
		h["Authorization"] = "Bearer " + g.Cfg.RouterAPIKey
	}
	status, body, _ := g.HTTP("GET", g.Cfg.RouterBase+"/v1/models", h, nil, 30*time.Second)
	if status != 200 {
		return nil
	}
	var doc struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal([]byte(body), &doc) != nil {
		return nil
	}
	ids := make([]string, 0, len(doc.Data))
	for _, m := range doc.Data {
		ids = append(ids, m.ID)
	}
	return ChooseFreeModels(ids)
}

// probeOnce sends one small chat request to OpenCode Free via 9Router.
func (g *Guard) probeOnce(model string, stream bool) ProbeResult {
	if model == "" {
		model = g.Cfg.ProbeModel
	}
	payload, _ := json.Marshal(map[string]any{
		"model":      model,
		"messages":   []map[string]string{{"role": "user", "content": "reply OK"}},
		"stream":     stream,
		"max_tokens": 8,
	})
	// Session hint: without it 9Router's OpenCode executor mints a new
	// session per request. It rotates when the limit is chat-bound.
	h := map[string]string{"Content-Type": "application/json",
		"x-session-id": ProbeSessionName(g.St.ProbeSessionSeq)}
	if g.Cfg.RouterAPIKey != "" {
		h["Authorization"] = "Bearer " + g.Cfg.RouterAPIKey
	}
	status, body, hdrs := g.HTTP("POST", g.Cfg.RouterBase+"/v1/chat/completions", h, payload,
		time.Duration(g.Cfg.ProbeTimeout*float64(time.Second)))
	class := ClassifyResponse(status, body)
	now := g.Now()
	backAt := ParseBackAt(body, hdrs, now)
	// A generic rate whose quota returns more than an hour later is the
	// daily quota, not a per-minute limiter.
	if class == "rate" && backAt != 0 && backAt-now > 3600 {
		class = "limit"
	}
	return ProbeResult{Class: class, Status: status, Snippet: truncate(body, 500),
		RetryAfter: ParseRetryAfter(hdrs, 1800), BackAt: backAt}
}

// ProbeWithFallback probes candidates until a clear verdict. "unavailable"
// (dead model / wrong protocol) tries the stream variant, then the next
// model; a bare 400/404 "unknown" also moves on.
func (g *Guard) ProbeWithFallback(candidates []string) ProbeResult {
	probe := g.Probe
	if probe == nil {
		probe = g.probeOnce
	}
	last := ProbeResult{Class: "unknown", Snippet: "no model candidates"}
	sawUnavailable := false
	for _, model := range candidates {
		for _, stream := range []bool{false, true} {
			r := probe(model, stream)
			if r.BackAt == 0 {
				r.BackAt = ParseBackAt(r.Snippet, nil, g.Now())
			}
			last = r
			if r.Class == "unavailable" {
				sawUnavailable = true
				continue
			}
			if r.Class == "unknown" && (r.Status == 400 || r.Status == 404) {
				continue
			}
			r.Model, r.Stream = model, stream
			return r
		}
	}
	if sawUnavailable {
		last.Class = "unavailable"
	}
	last.Model, last.Stream = "", false
	return last
}

// RequestHop asks the control endpoint for a WARP hop.
func (g *Guard) RequestHop(payload map[string]any) (bool, map[string]any) {
	if g.Hop != nil {
		return g.Hop(payload)
	}
	h := map[string]string{"Content-Type": "application/json"}
	if g.Cfg.HopToken != "" {
		h["Authorization"] = "Bearer " + g.Cfg.HopToken
	}
	body, _ := json.Marshal(payload)
	status, text, _ := g.HTTP("POST", g.Cfg.HopURL, h, body,
		time.Duration(g.Cfg.HopTimeout*float64(time.Second)))
	data := map[string]any{}
	if text != "" && json.Unmarshal([]byte(text), &data) != nil {
		data = map[string]any{"raw": truncate(text, 500)}
	}
	ok, _ := data["ok"].(bool)
	return status == 200 && ok, data
}

func (g *Guard) egressStatus() map[string]any {
	if g.EgressStatus != nil {
		return g.EgressStatus()
	}
	h := map[string]string{}
	if g.Cfg.HopToken != "" {
		h["Authorization"] = "Bearer " + g.Cfg.HopToken
	}
	status, body, _ := g.HTTP("GET", g.Cfg.ControlBase()+"/status", h, nil, 20*time.Second)
	data := map[string]any{}
	if status != 200 || json.Unmarshal([]byte(body), &data) != nil {
		return map[string]any{}
	}
	return data
}

// egressHealthy reads /healthz: true, false, or unknown (nil).
func (g *Guard) egressHealthy() *bool {
	status, _, _ := g.HTTP("GET", g.Cfg.ControlBase()+"/healthz", nil, nil, 5*time.Second)
	var v bool
	switch status {
	case 200:
		v = true
	case 503:
		v = false
	default:
		return nil
	}
	return &v
}

func str(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return strings.TrimSpace(fmt.Sprint(v))
}
