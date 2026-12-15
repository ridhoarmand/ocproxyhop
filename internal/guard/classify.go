package guard

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"ocproxyhop/internal/egress"
)

// Quota class (daily free quota spent -> hop). "limit" is the class name;
// "quota" is accepted as an alias.
var quotaPatterns = []string{
	"freeusagelimiterror", "free usage limit", "free usage exceeded", "free limit",
	"free-limit", "provider.free-limit", "insufficient_quota", "quota exceeded",
	"quota_exceeded", "exceeded your current quota", "credits exhausted",
	"resource_exhausted", "free-tier usage limit", "usage limit reached",
	"used today's free messages",
}

// Rate class (generic per-minute limiter -> wait and probe again).
var ratePatterns = []string{"rate limit", "rate_limit", "ratelimit", "too many requests", "limit reached"}

// OpenCode request-shape gate: rotation cannot fix it.
var gatePatterns = []string{"freetiererror", "can only be used from within opencode"}

// WARP proxy failed on the 9Router side (strictProxy).
var proxyPatterns = []string{"proxy required but failed", "proxy required but none resolved"}

// The free model is unusable right now: try the next one, do not hop.
var unavailablePatterns = []string{
	"model is unavailable", "model is not available", "modelprotocolunsupported",
	"does not support this protocol", "model_not_found", "model not found",
	"no such model", "unknown model",
}

// Specific enough to trust inside a 200 body (an SSE stream can be 200 and
// still carry a limit event).
var strongLimitPatterns = []string{
	"freeusagelimiterror", "free usage limit", "free usage exceeded",
	"provider.free-limit", "insufficient_quota", "quota exceeded", "quota_exceeded",
	"exceeded your current quota", "credits exhausted", "resource_exhausted",
	"free-tier usage limit", "usage limit reached",
}

func containsAny(text string, patterns []string) bool {
	for _, p := range patterns {
		if strings.Contains(text, p) {
			return true
		}
	}
	return false
}

// ClassifyResponse maps a 9Router probe response to ok, limit, rate, proxy,
// gate, unavailable, auth, blocked, upstream or unknown.
func ClassifyResponse(status int, body string) string {
	text := strings.ToLower(body)
	if containsAny(text, gatePatterns) {
		return "gate"
	}
	if containsAny(text, proxyPatterns) {
		return "proxy"
	}
	if status == 401 {
		return "auth"
	}
	if status == 200 {
		if strings.Contains(text, "error") && containsAny(text, strongLimitPatterns) {
			return "limit"
		}
		return "ok"
	}
	if containsAny(text, quotaPatterns) {
		return "limit"
	}
	if status == 429 || strings.Contains(text, "status=429") {
		if containsAny(text, ratePatterns) {
			return "rate"
		}
		return "limit"
	}
	if containsAny(text, ratePatterns) {
		return "rate"
	}
	if (status == 400 || status == 404) && containsAny(text, unavailablePatterns) {
		return "unavailable"
	}
	if status == 403 {
		if containsAny(text, []string{"just a moment", "attention required", "cf-chl",
			"challenge-platform", "cloudflare"}) {
			return "blocked"
		}
		return "auth"
	}
	if status >= 500 || status == 0 {
		return "upstream"
	}
	return "unknown"
}

// ParseRetryAfter reads a seconds-form Retry-After header, capped.
func ParseRetryAfter(h http.Header, capS int) int {
	if h == nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After")))
	if err != nil || n < 0 {
		return 0
	}
	return min(n, capS)
}

// saneBackAt accepts now-3600 < v <= now+26h; anything else is unknown (0).
func saneBackAt(v, now float64) float64 {
	if now-3600 < v && v <= now+26*3600 {
		return v
	}
	return 0
}

func parseISO(text string) float64 {
	text = strings.TrimSpace(text)
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, text); err == nil {
			return epoch(t)
		}
	}
	return 0
}

var (
	reRetryAfterMs  = regexp.MustCompile(`"retryAfterMs"\s*:\s*(\d+)`)
	reRetryAfterMs2 = regexp.MustCompile(`"retry_after_ms"\s*:\s*(\d+)`)
	reBackAtStr     = regexp.MustCompile(`"(?:back_at|backAt|retry_at|reset_at)"\s*:\s*"([^"]+)"`)
	reBackAtNum     = regexp.MustCompile(`"(?:back_at|backAt|retry_at|reset_at)"\s*:\s*([\d.]+)`)
	reRetryAfter    = regexp.MustCompile(`"retryAfter"\s*:\s*(\d+)`)
)

func msOrSec(v float64) float64 {
	if v > 1e12 {
		return v / 1000
	}
	return v
}

// ParseBackAt returns when the egress quota returns (epoch), 0 = unknown.
func ParseBackAt(body string, h http.Header, now float64) float64 {
	if m := reRetryAfterMs.FindStringSubmatch(body); m != nil {
		ms, _ := strconv.ParseFloat(m[1], 64)
		return saneBackAt(now+ms/1000, now)
	}
	if m := reRetryAfterMs2.FindStringSubmatch(body); m != nil {
		ms, _ := strconv.ParseFloat(m[1], 64)
		return saneBackAt(now+ms/1000, now)
	}
	if m := reBackAtStr.FindStringSubmatch(body); m != nil {
		raw := strings.TrimSpace(m[1])
		if iso := parseISO(raw); iso != 0 {
			return saneBackAt(iso, now)
		}
		if v, err := strconv.ParseFloat(raw, 64); err == nil && v != 0 {
			return saneBackAt(msOrSec(v), now)
		}
	}
	if m := reBackAtNum.FindStringSubmatch(body); m != nil {
		v, _ := strconv.ParseFloat(m[1], 64)
		return saneBackAt(msOrSec(v), now)
	}
	if m := reRetryAfter.FindStringSubmatch(body); m != nil {
		v, _ := strconv.ParseFloat(m[1], 64)
		if v > 100000 {
			v /= 1000
		}
		return saneBackAt(now+v, now)
	}
	if h != nil {
		raw := strings.TrimSpace(h.Get("Retry-After"))
		if raw != "" {
			if n, err := strconv.Atoi(raw); err == nil {
				return saneBackAt(now+float64(n), now)
			}
			if t, err := http.ParseTime(raw); err == nil {
				return saneBackAt(epoch(t), now)
			}
		}
	}
	return 0
}

// Prefix64 is the quota bucket key, identical to the egress canon.
func Prefix64(ip string) string { return egress.CanonEgress(ip) }

var deadFreeModels = map[string]bool{"deepseek-v4-flash-free": true}

// ChooseFreeModels orders /v1/models ids: oc/*-free (and big-pickle) first
// in upstream order, then every other oc/ model (a dead free model is
// demoted there, as in the Python guard).
func ChooseFreeModels(ids []string) []string {
	var free, rest []string
	for _, m := range ids {
		if !strings.HasPrefix(m, "oc/") {
			continue
		}
		short := strings.SplitN(m, "/", 2)[1]
		if strings.HasSuffix(m, "-free") || m == "oc/big-pickle" {
			if !deadFreeModels[short] {
				free = append(free, m)
				continue
			}
		}
		rest = append(rest, m)
	}
	return append(free, rest...)
}

// ProbeSessionName is the x-session-id hint; a new seq means a fresh chat.
func ProbeSessionName(seq int) string {
	if seq <= 0 {
		return "ocproxyhop-probe"
	}
	return "ocproxyhop-probe-" + strconv.Itoa(seq)
}
