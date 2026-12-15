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

## Without the Docker socket

By default ocproxyhop reads the Docker socket to find 9Router and join its
network. To avoid that:

1. Remove the `/var/run/docker.sock` line and `group_add` from the compose file.
2. Put ocproxyhop on the same Docker network as 9Router (`networks:`).
3. Add `DOCKER_DISCOVERY: "false"`.

9Router then reaches the proxy at `ocproxyhop:1080`.

## Rarely needed

`AUTOSETUP_ENABLED`, `NINE_ROUTER_API_KEY`, `PROXY_URL`, `PROXY_HOST`,
`PROXY_USER`, `PROXY_PASS`, `HOP_TOKEN`, `FRONT_GRACE_S`,
`OPENCODE_SYNC_ENABLED`, `OPENCODE_SYNC_INTERVAL_S`, `USER_WALL_DETECTION`,
`USER_WALL_MIN_GAP_S`, `USER_WALL_RECENT_S`, `LOGS_POLL_ENABLED`,
`WATCHDOG_ENABLED`, `MASQUE_INSECURE`. See
[ARCHITECTURE.md](ARCHITECTURE.md) for what they do.
