package guard

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Alerter sends optional Telegram alerts. Per kind it is edge-triggered: a
// problem is reported once it has lasted after_s, repeated at most every
// cooldown while it persists, and followed by one recovery message.
type Alerter struct {
	Send     func(text string) bool // nil = disabled
	Cooldown float64
	Prefix   string
	Log      func(level, event string, kv ...any)
	tracks   map[string]*alertTrack
}

type alertTrack struct {
	since, sentAt float64
}

// TelegramSender posts to one chat (and forum topic). The token is never logged.
func TelegramSender(token, chatID, threadID string) func(string) bool {
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: nil}}
	return func(text string) bool {
		form := url.Values{"chat_id": {chatID}, "text": {text}, "disable_web_page_preview": {"true"}}
		if threadID != "" {
			form.Set("message_thread_id", threadID)
		}
		resp, err := client.PostForm("https://api.telegram.org/bot"+token+"/sendMessage", form)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		var body struct {
			OK bool `json:"ok"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return body.OK
	}
}

// AlerterFromEnv enables alerts when TELEGRAM_BOT_TOKEN and TELEGRAM_CHAT_ID are set.
func AlerterFromEnv(log func(level, event string, kv ...any)) *Alerter {
	a := &Alerter{Cooldown: envNum("ALERT_COOLDOWN_S", 1800), Prefix: "[ocproxyhop]", Log: log}
	token := strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN"))
	chat := strings.TrimSpace(os.Getenv("TELEGRAM_CHAT_ID"))
	if token != "" && chat != "" {
		a.Send = TelegramSender(token, chat, strings.TrimSpace(os.Getenv("TELEGRAM_THREAD_ID")))
	}
	return a
}

// Enabled reports whether a sender is configured.
func (a *Alerter) Enabled() bool { return a.Send != nil }

func (a *Alerter) deliver(kind, text string) bool {
	if a.Send == nil {
		return false
	}
	ok := a.Send(a.Prefix + " " + text)
	if a.Log != nil {
		if ok {
			a.Log("info", "alert_sent", "kind", kind)
		} else {
			a.Log("warn", "alert_failed", "kind", kind)
		}
	}
	return ok
}

// Update feeds one condition. It returns "alert", "recovered" or "".
func (a *Alerter) Update(kind string, bad bool, message string, now, afterS float64) string {
	if a.tracks == nil {
		a.tracks = map[string]*alertTrack{}
	}
	t := a.tracks[kind]
	if !bad {
		if t == nil {
			return ""
		}
		delete(a.tracks, kind)
		if t.sentAt != 0 {
			a.deliver(kind, fmt.Sprintf("recovered: %s (lasted %s)", kind, dur(now-t.since)))
			return "recovered"
		}
		return ""
	}
	if t == nil {
		t = &alertTrack{since: now}
		a.tracks[kind] = t
	}
	if now-t.since < afterS {
		return ""
	}
	if t.sentAt != 0 && now-t.sentAt < a.Cooldown {
		return ""
	}
	if a.Send == nil {
		return ""
	}
	suffix := ""
	if now-t.since >= 60 {
		suffix = fmt.Sprintf(" (for %s)", dur(now-t.since))
	}
	if a.deliver(kind, message+suffix) {
		t.sentAt = now
		return "alert"
	}
	return ""
}

// Active lists the kinds currently tracked (tests).
func (a *Alerter) Active() []string {
	var out []string
	for k := range a.tracks {
		out = append(out, k)
	}
	return out
}

func dur(seconds float64) string {
	s := int(seconds)
	if s < 0 {
		s = 0
	}
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm", s/60)
	}
	return fmt.Sprintf("%dh%02dm", s/3600, (s%3600)/60)
}

// UpdateAlerts feeds every alert condition once per loop.
func (g *Guard) UpdateAlerts(a *Alerter, admin Admin, routerOK bool, authStreak int, now float64, egressOK *bool) {
	if !a.Enabled() {
		return
	}
	st, c := g.St, g.Cfg
	a.Update("router_down", !routerOK,
		"9Router is not answering "+c.RouterBase+"/api/health; OpenCode Free requests are failing.",
		now, c.AlertBlindAfter)
	loginFailing := admin != nil && admin.FailingSince() != 0
	blind := routerOK && (loginFailing || st.WatchdogDegraded)
	detail := ""
	if loginFailing {
		d := admin.LoginDetail()
		if len(d) >= 4 {
			detail = strings.TrimRight(fmt.Sprintf(" Last login: http=%v %v", d[1], nz(d[3])), " ")
		}
	}
	a.Update("guard_blind", blind,
		"guard cannot log in to the 9Router dashboard or verify the pool: user 429s are not detected "+
			"and a deactivated pool is not repaired."+detail, now, c.AlertBlindAfter)
	if egressOK == nil {
		egressOK = g.egressHealthy()
	}
	a.Update("egress_down", egressOK != nil && !*egressOK,
		"WARP egress is degraded; OpenCode Free requests fail closed (502).", now, c.AlertEgressAfter)
	a.Update("hop_gave_up", st.FailedHops >= c.MaxFailedHops,
		fmt.Sprintf("%d hops failed in a row; the guard stopped hopping.", st.FailedHops), now, 0)
	a.Update("register_rate_limited", st.HopBlockedUntil != 0 && now < st.HopBlockedUntil,
		"Cloudflare is rate-limiting WARP registration and no spare identity is left; hops are paused until the backoff ends.",
		now, 0)
	a.Update("probe_auth", authStreak >= 2,
		"probes are rejected with 401/403: check NINE_ROUTER_API_KEY.", now, 0)
}

func nz(v any) any {
	if v == nil {
		return ""
	}
	return v
}
