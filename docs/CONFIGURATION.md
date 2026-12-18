# Configuration

[Bahasa Indonesia](CONFIGURATION.id.md)

You only need `ROUTER_PASSWORD`. Everything below is optional. To change a
setting, add it under `environment:` in `docker-compose.yml`, for example:

```yaml
    environment:
      ROUTER_PASSWORD: "my-9router-password"
      HOP_DRAIN_S: "30"
```

Then run `docker compose up -d` again (or **Update the stack** in Portainer).

## Alerts (Telegram)

| Setting | Default | Meaning |
|---|---|---|
| `TELEGRAM_BOT_TOKEN` | empty | Bot token from @BotFather. Alerts are off while empty |
| `TELEGRAM_CHAT_ID` | empty | Chat or group id, for example `-1001234567890` |
| `TELEGRAM_THREAD_ID` | empty | Topic id, for groups with topics |
| `ALERT_BLIND_AFTER_S` | `900` | Alert when it cannot talk to 9Router for this many seconds |
| `ALERT_EGRESS_AFTER_S` | `300` | Alert when WARP stays down this long |
| `ALERT_COOLDOWN_S` | `1800` | Do not repeat the same alert more often than this |

## Switching addresses

| Setting | Default | Meaning |
|---|---|---|
| `HOP_DRAIN_S` | `60` | After a switch, answers still streaming may finish on the old address for this long. `0` cuts them at once |
| `SPARE_IDENTITIES` | `2` | WARP identities kept ready for the next switch |
| `SPARE_REFILL_MIN_S` | `300` | Wait at least this long between new WARP sign-ups |
| `TARGET_URL` | `https://opencode.ai/` | A new address must reach this site before it is used |

## Checking for the limit

| Setting | Default | Meaning |
|---|---|---|
| `PROBE_ENABLED` | `true` | Send a small test request now and then |
| `PROBE_INTERVAL_S` | `600` | Base gap between test requests (grows while all is well) |
| `PROBE_INTERVAL_MAX_S` | `1800` | Longest gap |
| `PROBE_DAILY_BUDGET` | `40` | Most routine test requests per day (searching for a new address is not counted) |
| `PROBE_TIMEOUT_S` | `75` | A test with no answer after this long counts as a stuck address |
| `PROBE_MODEL` | empty | Test with this model; empty picks a free model automatically |
| `LOGS_POLL_INTERVAL_S` | `10` | How often 9Router's request log is read for user errors |
| `WATCHDOG_INTERVAL_S` | `300` | How often the proxy pool in 9Router is checked |

## Network

| Setting | Default | Meaning |
|---|---|---|
| `MASQUE_HTTP2` | empty | `1` if your network blocks UDP (WARP then uses TCP 443) |
| `MASQUE_UPSTREAM_PROXY` | empty | `http://host:port` if your network forces an HTTP proxy |
| `ROUTER_BASE` | `http://9router:20128` | 9Router address, if your container has another name |

## Time zone

| Setting | Default | Meaning |
|---|---|---|
| `TZ` | `UTC` | Time zone for the times in the log and in `ocproxyhop report`, for example `Asia/Jakarta` (log lines then end in `WIB`) |

## Without the Docker socket

By default ocproxyhop reads the Docker socket to find 9Router and join its
network. To avoid that:

1. Remove the `/var/run/docker.sock` line and `group_add` from the compose file.
2. Put ocproxyhop on the same Docker network as 9Router (`networks:`).
3. Add `DOCKER_DISCOVERY: "false"`.

9Router then reaches the proxy at `ocproxyhop:1080`.

## Rarely needed

These have sensible defaults; change them only with a reason.

**9Router and setup**

| Setting | Default | Meaning |
|---|---|---|
| `AUTOSETUP_ENABLED` | `true` | `false` = create the pool in 9Router yourself (then set `NINE_ROUTER_API_KEY`) |
| `NINE_ROUTER_API_KEY` | empty | 9Router API key for the guard's test requests in manual mode |
| `ROUTER_CONTAINER` / `ROUTER_PORT` | `9router` / `20128` | where autosetup looks for 9Router |
| `POOL_NAME` | `ocproxyhop` | name of the proxy pool in 9Router |
| `GUARD_KEY_NAME` | `ocproxyhop` | name of the API key autosetup creates |
| `PROXY_URL`, `PROXY_HOST` | empty | pool address when discovery picks a wrong one |
| `PROXY_USER` / `PROXY_PASS` | `ocproxyhop` / generated | front proxy login (the password is stored in the volume) |
| `HOP_TOKEN` | generated | token for the internal control API |
| `PROXY_ALIAS` / `PROXY_PORT` | `ocproxyhop` / `1080` | network alias and port 9Router uses to reach the proxy |
| `HOST_IP` | empty | host address offered to 9Router when discovery cannot find a shared network |
| `AUTOSETUP_HEALTH_TIMEOUT_S` / `AUTOSETUP_SMOKE_TIMEOUT_S` | `120` / `120` | how long autosetup waits for 9Router and for its test request |
| `AUTOSETUP_RETRY_S` | `60` | wait before autosetup tries again |
| `SKIP_SMOKE` | `false` | skip autosetup's end-to-end test request |
| `OPENCODE_SYNC_ENABLED` / `OPENCODE_SYNC_INTERVAL_S` | `true` / `21600` | keep the free model list in 9Router up to date |
| `USER_WALL_DETECTION` | `true` | turn on 9Router's request log so user errors are seen |
| `LOGS_POLL_ENABLED`, `WATCHDOG_ENABLED` | `true` | the request-log reader and the pool watchdog |

**Switching and hunting**

| Setting | Default | Meaning |
|---|---|---|
| `HOP_COOLDOWN_S` | `75` | minimum time between switches (outside a hunt) |
| `HUNT_GAP_S` | `5` | shorter gap while hunting right after a spent new address |
| `GLOBAL_LIMIT_AFTER` | `5` | this many different addresses limited in a row (with a long wait) = pause the hunt until the earliest reset; `0` = off |
| `GLOBAL_PAUSE_TRIAL_S` | `600` | during that pause, switch to one new address and test it this often (never more often than `GLOBAL_PAUSE_HOP_S`); `0` = off |
| `GLOBAL_PAUSE_HOP_S` | `300` | during that pause, a user error may switch at most this often; `0` = never |
| `HOT_STANDBY` | `true` | keep the next WARP identity running and verified, so a switch takes under a second (+15 MB memory) |
| `RECONNECT_TRIES` | `6` | a switch first reconnects the idle identity this many times (each gets a new `/64`, about 6 s) before taking a spare or a new identity; `0` = always a new identity |
| `STANDBY_TRIES` | `4` | reconnects per check while the hot standby looks for a fresh, preferred address |
| `AVOID_PREFIXES` | `2a09:bac1:` | comma-separated address prefixes passed over while another try is left (WARP's small shared pool); empty = none |
| `REWALL_S` | `180` | a limit within this time after a switch counts as hunting |
| `MAX_HUNT_HOPS` | `6` | switches per check before waiting for the next one |
| `MAX_FAILED_HOPS` | `15` | failed or spent switches in a row before pausing |
| `HOP_BACKOFF_S` | `180` | pause after a failed switch, and after `MAX_FAILED_HOPS` spent ones |
| `WAIT_FOR_BACK_S` | `150` | wait instead of switching when the quota returns this soon |
| `REPROBE_AFTER_HOP_S` | `15` | check the new address this soon after a switch |
| `USER_WALL_MIN_GAP_S` / `USER_WALL_RECENT_S` | `12` / `120` | merge repeated user errors / ignore older ones |
| `HOP_TIMEOUT_S` | `480` | how long the guard waits for one switch |
| `SPARE_MAX_AGE_S` | `604800` | throw away spare identities older than this (7 days) |
| `FRONT_GRACE_S` | `45` | hold new connections during a repair before answering 502 |

**Process and network**

| Setting | Default | Meaning |
|---|---|---|
| `MASQUE_INSECURE` | empty | `1` = skip WARP certificate pinning (trusted networks only) |
| `MASQUE_SOCKS_PORT` / `MASQUE_SOCKS_PORT_ALT` | `40000` / `40001` | internal ports of the two WARP slots |
| `TRACE_URL` | `https://cloudflare.com/cdn-cgi/trace` | page used to check `warp=on` |
| `LOG_LEVEL` | `info` | supervisor log detail |
| `RESTART_MAX_FAILURES` / `SHUTDOWN_GRACE_S` | `5` / `15` | restarts before giving up, stop timeout |
| `HEALTH_INTERVAL_S` / `HUNT_SETTLE_S` | `30` / `1` | 9Router health check interval, settle time after a switch |
| `SPARE_CHECK_S` | `30` | how often the spare pool is checked |
| `STARTUP_SMOKE_MAX_AGE_S` | `900` | a startup test result older than this is ignored |
| `CONTROL_ENSURE_OK_S` / `CONTROL_ENSURE_BAD_S` | `60` / `10` | WARP tunnel check interval when healthy / degraded |
| `MASQUE_SHIM_PORT` | `18081` | internal port of the shim used with `MASQUE_UPSTREAM_PROXY` |
| `DOCKER_HOST` | `unix:///var/run/docker.sock` | Docker API used for discovery |
| `INITIAL_PASSWORD`, `WARP_PROXY_USER`, `WARP_PROXY_PASS` | — | older names for `ROUTER_PASSWORD`, `PROXY_USER`, `PROXY_PASS` |
| `ALLOW_NO_HOP_TOKEN` | empty | development only: run the control API without a token |

Paths, internal ports and file names (`OC_*`, `WARP_STATE_DIR`, `*_FILE`,
`CONTROL_*`, `FRONT_PROXY_*`, `HOP_URL`, `EXPECTED_PROXY_URL`, `USQUE_BIN`) are set by the
image and the supervisor; leave them alone. How the pieces fit:
[ARCHITECTURE.md](ARCHITECTURE.md).
