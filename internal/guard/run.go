package guard

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// ReadStartupSmoke returns autosetup's state when its smoke says the egress
// was already spent: the guard rerolls before its first probe, even with
// the daily budget exhausted. A hop after that state write supersedes it.
func (g *Guard) ReadStartupSmoke(now float64) map[string]any {
	path := g.Cfg.AutosetupStateFile
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	st := map[string]any{}
	if json.Unmarshal(data, &st) != nil {
		return nil
	}
	if str(st["status"]) != "ready" || str(st["smoke_verdict"]) != "limit" {
		return nil
	}
	updated := toFloat(st["updated_at"])
	if updated == 0 || now-updated > g.Cfg.StartupSmokeMaxAge {
		return nil
	}
	if g.St.LastHopAt != 0 && g.St.LastHopAt >= updated {
		return nil
	}
	return st
}

func (g *Guard) touchHeartbeat() {
	path := filepath.Join(filepath.Dir(g.Cfg.StateFile), "heartbeat")
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	_ = os.WriteFile(path, []byte(strconv.FormatInt(time.Now().Unix(), 10)), 0o600)
}

// Run is the guard main loop.
func Run(ctx context.Context) int {
	cfg := FromEnv()
	g := New(cfg)
	model := cfg.ProbeModel
	if model == "" {
		model = "auto (/v1/models + fallback)"
	}
	g.log("info", "guard_start", "router", cfg.RouterBase, "model", model,
		"probe_enabled", cfg.ProbeEnabled, "probe_interval_s", int(cfg.ProbeInterval))
	if cfg.RouterAPIKey == "" {
		g.log("warn", "no_router_api_key", "note",
			"NINE_ROUTER_API_KEY is empty; probes will fail auth if 9Router REQUIRE_API_KEY=true")
	}
	if cfg.HopToken == "" {
		g.log("warn", "no_hop_token", "note",
			"HOP_TOKEN is empty; the egress control endpoint must reject requests without a token")
	}

	// Probes are recorded per address block; start from the current one.
	if g.St.CurrentCanon == "" {
		if ip := str(asMap(g.egressStatus()["egress"])["ip"]); ip != "" {
			g.St.CurrentCanon = Prefix64(ip)
		}
	}
	var lastHealth *bool
	lastWorkingModel := ""
	var nextProbe, nextWatchdog, nextLogsPoll float64
	startupTrigger := ""
	if smoke := g.ReadStartupSmoke(g.Now()); smoke != nil {
		startupTrigger = "smoke"
		g.log("warn", "startup_smoke_limit", "pool", nilIfEmpty(smoke["pool_id"]),
			"smoke_verdict", smoke["smoke_verdict"], "note",
			"autosetup's smoke already hit the free limit; rerolling before the first probe (budget-exempt)")
	}
	var admin Admin
	if cfg.WatchdogEnabled || cfg.LogsPollEnabled {
		admin = NewRouterAdmin(cfg, g.HTTP, g.Now)
	}
	alerter := AlerterFromEnv(g.Log)
	if alerter.Enabled() {
		g.log("info", "alerts_enabled", "channel", "telegram",
			"blind_after_s", int(cfg.AlertBlindAfter), "cooldown_s", int(alerter.Cooldown))
	}
	authStreak := 0
	huntPending := false
	if cfg.WatchdogEnabled && cfg.RouterPassword == "" {
		g.log("error", "watchdog_no_password", "note",
			"ROUTER_PASSWORD is empty; the pool watchdog cannot log in to the dashboard. "+
				"A deactivated pool will leak directly undetected. Set ROUTER_PASSWORD.")
	}

	for {
		if ctx.Err() != nil {
			return 0
		}
		now := g.Now()
		g.touchHeartbeat()
		healthy := g.checkHealth()
		if lastHealth == nil || *lastHealth != healthy {
			level := "info"
			if !healthy {
				level = "error"
			}
			g.log(level, "router_health", "ok", healthy)
			lastHealth = boolPtr(healthy)
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					g.log("warn", "alert_error", "error", fmt.Sprint(r))
				}
			}()
			g.UpdateAlerts(alerter, admin, healthy, authStreak, now, nil)
		}()
		if !healthy {
			g.Sleep(cfg.HealthInterval)
			continue
		}
		if cfg.WatchdogEnabled && now >= nextWatchdog {
			g.WatchdogCycle(admin)
			nextWatchdog = g.Now() + cfg.WatchdogInterval
		}
		probeNow := cfg.ProbeEnabled && now >= nextProbe
		trigger := "periodic"
		if huntPending {
			trigger = "hunt"
		}
		if startupTrigger != "" {
			probeNow, trigger = cfg.ProbeEnabled, startupTrigger
		}
		if cfg.LogsPollEnabled && cfg.RouterPassword != "" && now >= nextLogsPoll {
			if g.LogsPollCycle(admin) {
				probeNow = cfg.ProbeEnabled
				// The startup smoke is the same wall one step earlier.
				if trigger != "smoke" {
					trigger = "logs"
				}
			}
			nextLogsPoll = g.Now() + cfg.LogsPollInterval
		}
		if probeNow {
			res := g.ProbeCycle(lastWorkingModel, trigger, g.St.LastUserErrorModel, g.Now())
			startupTrigger = ""
			huntPending = res.Followup
			if res.Class == "auth" {
				authStreak++
			} else {
				authStreak = 0
			}
			lastWorkingModel = res.LastWorkingModel
			g.St.LastProbeEndAt = g.Now()
			g.save()
			nextProbe = g.Now() + res.NextDelay
		}
		// Sleep until the nearest scheduled check: the request-details poll
		// is the fast path for a user hitting the wall.
		sleep := math.Max(1, math.Min(cfg.HealthInterval, 30))
		if cfg.LogsPollEnabled && cfg.RouterPassword != "" {
			sleep = math.Min(sleep, math.Max(1, cfg.LogsPollInterval))
		}
		if cfg.ProbeEnabled {
			sleep = math.Min(sleep, math.Max(1, cfg.ProbeInterval))
		}
		g.Sleep(sleep)
	}
}
