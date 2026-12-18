// Package guard watches OpenCode Free limits through 9Router and asks the
// egress for a new WARP address when the current one is spent.
//
// Signals: a new user error in 9Router's request-details (hop first, then
// probe), autosetup's startup smoke verdict, and periodic probes (small
// chat requests through 9Router). It also watches the proxy pool so a
// deactivated pool cannot silently leak OpenCode Free traffic directly.
//
// Times are epoch seconds (float64) throughout, matching the state file the
// Python guard wrote, so an existing volume upgrades in place.
package guard

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config holds every guard setting (environment variables, see docs).
type Config struct {
	RouterBase         string
	RouterAPIKey       string
	ProbeModel         string
	ProbeEnabled       bool
	ProbeInterval      float64
	ProbeTimeout       float64
	HopURL             string
	HopToken           string
	HopTimeout         float64
	Cooldown           float64
	Backoff            float64
	MaxFailedHops      int
	HealthInterval     float64
	ReprobeAfterHop    float64
	WaitForBack        float64
	Rewall             float64
	HuntGap            float64
	MaxHuntHops        int
	HuntSettle         float64
	ProbeIntervalMax   float64
	ProbeDailyBudget   int
	WatchdogEnabled    bool
	WatchdogInterval   float64
	LogsPollEnabled    bool
	LogsPollInterval   float64
	UserWallRecent     float64
	UserWallMinGap     float64
	AutosetupStateFile string
	StartupSmokeMaxAge float64
	RouterPassword     string
	PoolName           string
	ExpectedProxyURL   string
	StateFile          string
	AlertBlindAfter    float64
	// GlobalLimitAfter: this many different addresses limited in a row,
	// all returning later than WaitForBack, means the limit is not per
	// address right now; hops pause until the earliest reset.
	GlobalLimitAfter int
	// During a global-limit pause switching is cheap (a reconnect), so the
	// guard still tries one new address now and then: a user error may hop
	// once per GlobalPauseHopGap, and a trial hop + probe runs every
	// GlobalPauseTrial seconds. 0 turns either off.
	GlobalPauseHopGap float64
	GlobalPauseTrial  float64
	AlertEgressAfter  float64
}

// Defaults returns the built-in configuration.
func Defaults() Config {
	return Config{
		RouterBase: "http://9router:20128", ProbeEnabled: true,
		ProbeInterval: 600, ProbeTimeout: 75,
		HopURL: "http://127.0.0.1:18080/hop", HopTimeout: 480,
		Cooldown: 75, Backoff: 180, MaxFailedHops: 15, HealthInterval: 30,
		ReprobeAfterHop: 15, WaitForBack: 150, Rewall: 180, HuntGap: 5,
		MaxHuntHops: 6, HuntSettle: 1, GlobalLimitAfter: 5, GlobalPauseHopGap: 300, GlobalPauseTrial: 600, ProbeIntervalMax: 1800, ProbeDailyBudget: 40,
		WatchdogEnabled: true, WatchdogInterval: 300,
		LogsPollEnabled: true, LogsPollInterval: 10,
		UserWallRecent: 120, UserWallMinGap: 12,
		StartupSmokeMaxAge: 900, PoolName: "ocproxyhop",
		StateFile:       "/var/lib/ocproxyhop/guard/state.json",
		AlertBlindAfter: 900, AlertEgressAfter: 300,
	}
}

// ControlBase is the egress control URL without /hop.
func (c Config) ControlBase() string {
	if strings.HasSuffix(c.HopURL, "/hop") {
		return strings.TrimSuffix(c.HopURL, "/hop")
	}
	if i := strings.LastIndex(c.HopURL, "/"); i > len("http://") {
		return c.HopURL[:i]
	}
	return c.HopURL
}

func envNum(name string, def float64) float64 {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return float64(n)
}

func envFlag(name string) bool { return strings.ToLower(os.Getenv(name)) != "false" }

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

// FromEnv reads the guard configuration.
func FromEnv() Config {
	d := Defaults()
	stateFile := os.Getenv("GUARD_STATE_FILE")
	if stateFile == "" {
		if base := strings.TrimSpace(os.Getenv("OC_PROXYHOP_STATE_DIR")); base != "" {
			stateFile = filepath.Join(base, "guard", "state.json")
		} else {
			stateFile = d.StateFile
		}
	}
	return Config{
		RouterBase:         strings.TrimRight(envOr("ROUTER_BASE", d.RouterBase), "/"),
		RouterAPIKey:       os.Getenv("NINE_ROUTER_API_KEY"),
		ProbeModel:         os.Getenv("PROBE_MODEL"),
		ProbeEnabled:       envFlag("PROBE_ENABLED"),
		ProbeInterval:      envNum("PROBE_INTERVAL_S", d.ProbeInterval),
		ProbeTimeout:       envNum("PROBE_TIMEOUT_S", d.ProbeTimeout),
		HopURL:             envOr("HOP_URL", d.HopURL),
		HopToken:           os.Getenv("HOP_TOKEN"),
		HopTimeout:         envNum("HOP_TIMEOUT_S", d.HopTimeout),
		Cooldown:           envNum("HOP_COOLDOWN_S", d.Cooldown),
		Backoff:            envNum("HOP_BACKOFF_S", d.Backoff),
		MaxFailedHops:      int(envNum("MAX_FAILED_HOPS", float64(d.MaxFailedHops))),
		HealthInterval:     envNum("HEALTH_INTERVAL_S", d.HealthInterval),
		ReprobeAfterHop:    envNum("REPROBE_AFTER_HOP_S", d.ReprobeAfterHop),
		WaitForBack:        envNum("WAIT_FOR_BACK_S", d.WaitForBack),
		Rewall:             envNum("REWALL_S", d.Rewall),
		HuntGap:            envNum("HUNT_GAP_S", d.HuntGap),
		MaxHuntHops:        int(envNum("MAX_HUNT_HOPS", float64(d.MaxHuntHops))),
		HuntSettle:         envNum("HUNT_SETTLE_S", d.HuntSettle),
		ProbeIntervalMax:   envNum("PROBE_INTERVAL_MAX_S", d.ProbeIntervalMax),
		ProbeDailyBudget:   int(envNum("PROBE_DAILY_BUDGET", float64(d.ProbeDailyBudget))),
		WatchdogEnabled:    envFlag("WATCHDOG_ENABLED"),
		WatchdogInterval:   envNum("WATCHDOG_INTERVAL_S", d.WatchdogInterval),
		LogsPollEnabled:    envFlag("LOGS_POLL_ENABLED"),
		LogsPollInterval:   envNum("LOGS_POLL_INTERVAL_S", d.LogsPollInterval),
		UserWallRecent:     envNum("USER_WALL_RECENT_S", d.UserWallRecent),
		UserWallMinGap:     envNum("USER_WALL_MIN_GAP_S", d.UserWallMinGap),
		AutosetupStateFile: os.Getenv("AUTOSETUP_STATE_FILE"),
		StartupSmokeMaxAge: envNum("STARTUP_SMOKE_MAX_AGE_S", d.StartupSmokeMaxAge),
		RouterPassword:     os.Getenv("ROUTER_PASSWORD"),
		PoolName:           envOr("POOL_NAME", d.PoolName),
		ExpectedProxyURL:   os.Getenv("EXPECTED_PROXY_URL"),
		StateFile:          stateFile,
		AlertBlindAfter:    envNum("ALERT_BLIND_AFTER_S", d.AlertBlindAfter),
		AlertEgressAfter:   envNum("ALERT_EGRESS_AFTER_S", d.AlertEgressAfter),
		GlobalLimitAfter:   int(envNum("GLOBAL_LIMIT_AFTER", float64(d.GlobalLimitAfter))),
		GlobalPauseHopGap:  envNum("GLOBAL_PAUSE_HOP_S", d.GlobalPauseHopGap),
		GlobalPauseTrial:   envNum("GLOBAL_PAUSE_TRIAL_S", d.GlobalPauseTrial),
	}
}

// globalTrialEvery is how often a global-limit pause tries a new address: a
// trial must also be allowed to switch, so it is never shorter than the
// switch gap. 0 = no trials.
func (c Config) globalTrialEvery() float64 {
	if c.GlobalPauseTrial <= 0 || c.GlobalPauseHopGap <= 0 {
		return 0
	}
	return math.Max(c.GlobalPauseTrial, c.GlobalPauseHopGap)
}
