# ocproxyhop

An egress proxy for the **OpenCode Free** provider in **9Router**. 9Router stays
unmodified: this container uses its built-in **Proxy Pools** and **provider
overrides** to route only OpenCode Free traffic through **WARP MASQUE**.

Image: `ghcr.io/ridhoarmand/ocproxyhop-proxy:latest` (`linux/amd64`,
`linux/arm64`). Every `main` build is also tagged with its short commit SHA,
for pinning and rollback.

> This tool rotates egress IPs to work around OpenCode's free-tier quota. That
> can violate OpenCode's Terms of Service and get your access restricted. Use it
> at your own risk, and not for work that must stay available.

## How it works

```
OpenCode / client
  -> 9Router :20128
       OpenCode Free provider -> Proxy Pool "ocproxyhop" (strict)
  -> container ocproxyhop
       front proxy :1080 (SOCKS5 + HTTP CONNECT, auth)
       WARP MASQUE through usque
  -> opencode.ai
```

Other 9Router providers do not use this pool and stay direct. There is no
direct fallback: if the WARP tunnel is unhealthy, OpenCode Free requests fail
with 502.

- **Autosetup.** Finds 9Router through the Docker socket, creates the
  `ocproxyhop` pool (Active + Strict), binds it to the OpenCode Free provider,
  and provisions a guard API key.
- **Egress.** `usque` exposes a local SOCKS5 endpoint to WARP. A reconcile loop
  keeps the process alive and registers a new identity after tunnel failures.
- **Rotation.** A user `429 FreeUsageLimitError` triggers an immediate hop, then
  the guard probes the new egress. Periodic probes catch limits before a user
  request. A hop replaces the WARP identity and verifies `warp=on` with a
  different IPv6 `/64`.
- **Smooth hops.** A hop is make-before-break: the new identity starts on a
  second usque slot and is verified while the old one keeps serving. New
  requests switch at once; responses already streaming finish on the old
  egress (`HOP_DRAIN_S`). Spare identities are pre-registered so a hop rarely
  waits on WARP registration, which Cloudflare rate-limits.
- **Catalog sync.** Free model IDs and the `x-opencode-client` header are kept
  in sync with the upstream OpenCode catalog.
- **Watchdog.** Pool state, Strict Proxy, and the provider binding are checked
  periodically so a proxy failure cannot silently become a direct path.
- **Alerts (optional).** With a Telegram bot token, the guard reports when it
  cannot log in to 9Router, the egress stays down, hops keep failing, or WARP
  registration is rate limited, and again when each problem clears.

## Quick start

Requirements:

- 9Router runs in Docker with container name `9router` on port `20128`.
- The 9Router dashboard password is no longer the default.
- 9Router can reach this container: either both share a Docker network
  (autosetup finds 9Router through the Docker socket), or 9Router reaches the
  published port `1080`. The port is bound to `127.0.0.1` by default; set
  `PROXY_PUBLISH_ADDR=0.0.0.0` (and firewall it) only when 9Router runs on
  another host.

```bash
cp .env.example .env
# set ROUTER_PASSWORD; uncomment anything else you change
# On Linux, match the Docker socket group:
# DOCKER_GID=$(stat -c '%g' /var/run/docker.sock)
docker login ghcr.io   # only if the package is private: PAT with read:packages
docker compose pull
docker compose up -d
docker compose logs -f
```

Once egress is healthy, open the 9Router dashboard and connect the
**OpenCode Free** provider once. The pool and binding are created automatically.

Portainer: if the package is private, add the `ghcr.io` registry with a
`read:packages` PAT first. Then **Stacks -> Add stack**, paste `docker-compose.yml`, add `ROUTER_PASSWORD` (and
only the other variables you change) under **Environment variables**, and
deploy. Portainer writes them to `stack.env`, which the compose file passes to
the container. If 9Router is on a named external network, add that network to
the service.

Local build:

```bash
docker build -f proxy-image/Dockerfile \
  -t ghcr.io/ridhoarmand/ocproxyhop-proxy:local .
OC_IMAGE_TAG=local docker compose up -d
```

## Configuration

Every variable is listed in `.env.example` with its default. The compose file
does not repeat them: set only what you change. The ones changed most often:

| Variable | Default | Description |
|---|---|---|
| `ROUTER_BASE` | `http://9router:20128` | 9Router dashboard address |
| `ROUTER_PASSWORD` | empty | Dashboard password; required for auto mode |
| `AUTOSETUP_ENABLED` | `true` | `false` = configure the pool manually |
| `NINE_ROUTER_API_KEY` | empty | 9Router API key for the guard in manual mode |
| `DOCKER_GID` | `999` | Docker socket group; Docker Desktop uses `0`, also added as a fallback |
| `PROXY_PASS` | generated | Front proxy password, stored in the state volume |
| `HOP_TOKEN` | generated | Bearer token for the control `/hop` endpoint |
| `PROXY_URL` | empty | Full pool URL when auto-discovery picks the wrong host |
| `PROXY_PUBLISH_ADDR` / `PROXY_PUBLISH_PORT` | `127.0.0.1` / `1080` | Host fallback for the front proxy; `0.0.0.0` only when 9Router is on another host |
| `FRONT_GRACE_S` | `45` | Hold new CONNECTs during a repair; `0` = disabled |
| `HOP_DRAIN_S` | `60` | After a hop, streaming responses finish on the old egress for up to this long; idle keep-alives close at once; `0` = cut at once |
| `SPARE_IDENTITIES` / `SPARE_REFILL_MIN_S` | `2` / `300` | Pre-registered WARP identities and the minimum gap between registrations |
| `MASQUE_HTTP2` | empty | `1` = MASQUE over TCP/443 |
| `TARGET_URL` | `https://opencode.ai/` | A hop must get an HTTP response from this URL through the new egress |
| `MASQUE_UPSTREAM_PROXY` | empty | `http://host:port` for networks with a forced HTTP proxy |
| `MASQUE_INSECURE` | empty | `1` = disable TLS pinning; trusted networks only |
| `OPENCODE_SYNC_ENABLED` | `true` | Sync free models and header |
| `OPENCODE_SYNC_INTERVAL_S` | `21600` | Sync interval; minimum effective 5 minutes |
| `PROBE_INTERVAL_S` / `PROBE_DAILY_BUDGET` | `600` / `40` | Guard probe interval and UTC daily budget |
| `PROBE_TIMEOUT_S` | `75` | A probe with no answer in this many seconds is a hung egress and hops |
| `USER_WALL_DETECTION` | `true` | Autosetup enables 9Router request-details observability so user `429`s are visible |
| `USER_WALL_MIN_GAP_S` / `USER_WALL_RECENT_S` | `12` / `120` | Reroll debounce and how recent a user error must be |
| `LOGS_POLL_INTERVAL_S` | `10` | Request-details poll interval |
| `WATCHDOG_INTERVAL_S` | `300` | Pool and binding verification interval |
| `OC_IMAGE_TAG` | `latest` | Image tag; use a previous SHA to roll back |
| `TELEGRAM_BOT_TOKEN` / `TELEGRAM_CHAT_ID` / `TELEGRAM_THREAD_ID` | empty | Optional alerts; off while the token is empty. The thread id targets a forum topic |
| `ALERT_BLIND_AFTER_S` / `ALERT_EGRESS_AFTER_S` / `ALERT_COOLDOWN_S` | `900` / `300` / `1800` | Alert thresholds and repeat gap |

Manual mode: set `AUTOSETUP_ENABLED=false` and `NINE_ROUTER_API_KEY`, then
create the pool in 9Router with URL
`http://ocproxyhop:<PROXY_PASS>@ocproxyhop:1080`, No Proxy
`localhost,127.0.0.1,.internal`, Active ON, Strict Proxy ON. Bind the pool only
to OpenCode Free. Read the generated password from the container:

```bash
docker exec ocproxyhop cat /var/lib/ocproxyhop/proxy-pass
```

## Operations

```bash
# egress status
docker exec ocproxyhop sh -c \
  'curl -s -H "Authorization: Bearer $(cat /var/lib/ocproxyhop/hop-token)" \
   http://127.0.0.1:18080/status'

# manual hop
docker exec ocproxyhop sh -c \
  'curl -s -X POST http://127.0.0.1:18080/hop \
   -H "Authorization: Bearer $(cat /var/lib/ocproxyhop/hop-token)" \
   -H "Content-Type: application/json" -d "{\"reason\":\"manual\"}"'

# verify WARP egress
docker exec ocproxyhop sh -c \
  'curl -s -x http://127.0.0.1:1080 \
   -U "ocproxyhop:$(cat /var/lib/ocproxyhop/proxy-pass)" \
   https://www.cloudflare.com/cdn-cgi/trace' | grep -E 'warp=|ip='

# diagnostics
./scripts/diagnose-egress.sh
./scripts/diagnose-egress.sh docker
```

`/status` also shows the active slot, the slot still draining, the number of
spare identities, and any WARP registration backoff.

Update the image:

```bash
docker compose pull
docker compose up -d
```

Roll back by setting `OC_IMAGE_TAG` to a previous SHA and deploying again.

The pinned `usque` version is updated by a pull request: the `usque-bump`
workflow checks for a new release daily, pins its amd64/arm64 SHA-256 from the
release's `checksums.txt`, and runs the test and smoke jobs on the branch. A new
major version is marked `[MAJOR]`. Nothing is merged automatically.

## Troubleshooting

- **502 or a failed pool test.** Egress is not healthy yet, or
  `ROUTER_PASSWORD` is wrong. A 502 with Strict Proxy is correct behavior. Check
  `docker logs ocproxyhop` and run the diagnostics.
- **Tunnel does not come up, or `warp=off`.** The network blocks UDP. Set
  `MASQUE_HTTP2=1`. If the network forces an HTTP proxy, set
  `MASQUE_UPSTREAM_PROXY`.
- **`probe_hang` repeats while the trace URL is healthy.** The UDP path to
  WARP is up but the target tunnel stalls. Set `MASQUE_HTTP2=1` (TCP/443) and
  redeploy. The diagnostics print the trace and an `opencode.ai` request
  through the same front proxy so the two paths can be compared.
- **429 returns after a hop.** A user `429` rerolls first and then probes the new
  egress, so a successful probe means the new address works. Retry the request;
  if the same chat stays limited, start a new chat or switch free model. If the
  reset time is the same on the new egress, the probe chat itself is limited and
  the guard rotates its probe session. If the reset time differs, the new bucket
  is already spent: the guard marks the old bucket, looks for another egress,
  and pauses after repeated failures. The quota usually resets around 01:05 UTC.
- **Free models are missing.** Sync needs `ROUTER_PASSWORD` and outbound access
  to `opencode.ai`. Check the `[opencode-sync]` logs.
- **`hop_result` with `error_kind=rate_limited`.** Cloudflare is
  rate-limiting WARP registration from this host. Registration pauses for 10,
  20, then 30 minutes; hops use spare identities in the meantime and the guard
  does not count these as failed hops. Lower hop pressure or raise
  `SPARE_IDENTITIES` if it repeats.
- **`logs_poll_login_failed` / `watchdog_degraded` with `http_status=429`.**
  9Router locked the guard out after failed logins (wrong `ROUTER_PASSWORD`, or
  a password change). The guard backs off and logs the server message; fix the
  password and the lock clears by itself.
- **Container restarts repeatedly.** Usually 9Router is not healthy yet or the
  Docker GID is wrong. With the published-port fallback, make sure port `1080`
  is reachable from 9Router.
- **Pool test fails / 9Router cannot reach the proxy.** Check the
  `[autosetup] discovery` lines. If the Docker socket is denied, the log prints
  the socket GID and the container GID; set `DOCKER_GID` to the socket's group
  and recreate the container. On Linux:
  `DOCKER_GID=$(stat -c '%g' /var/run/docker.sock)`. If discovery is disabled,
  set `PROXY_HOST` to an address 9Router can reach (the host LAN IP, or
  `host.docker.internal` on Docker Desktop) and keep port `1080` published.
  Autosetup tests the URL already stored in the pool first, so a transient
  discovery failure does not replace a working pool with a guess.

## Development

```bash
gofmt -l cmd internal
go vet ./...
go test ./...
python -m unittest discover -s tests
python -m py_compile warp-proxy/egress.py warp-proxy/control.py \
  warp-proxy/masque_shim.py guard/guard.py guard/alert.py
sh -n warp-proxy/entrypoint.sh scripts/diagnose-egress.sh
```

The unit tests need neither Docker nor network access. The image build and the
live 9Router -> WARP -> opencode.ai path must be verified in an environment with
WARP access.

Layout:

```
cmd/ocproxyhop/        supervisor, front proxy, autosetup
internal/              config, discovery, router, proxy, state
warp-proxy/            MASQUE egress, control hop, shim
guard/                 probe, limit classification, hop, watchdog, alerts
proxy-image/           Dockerfile
scripts/               diagnostics
examples/              sample OpenCode config
tests/                 Python unit tests
```

## Security and limits

- Mounting the Docker socket gives the container access to the host Docker API.
  If that is not acceptable, set `DOCKER_DISCOVERY=false`, remove the mount, and
  use the published-port fallback.
- Port `1080` is published on `127.0.0.1` by default. Publish it on `0.0.0.0`
  only when 9Router runs on another host, and firewall it.
- IP rotation is not a guarantee. If every bucket is already spent, or the limit
  is tied to a session or fingerprint, a hop will not help.
- This proxy only controls the egress. Unlike openhop, it cannot type
  "continue" in the OpenCode client and it has no Tor fallback. After a reroll,
  retry the request or start a new chat.

## License

MIT. See [LICENSE](LICENSE).

## Credits

The rotation approach is adapted from [openhop](https://openhop.cfd) (MIT).
9Router is [decolua/9router](https://github.com/decolua/9router) (MIT). The
[usque](https://github.com/Diniboy1123/usque) binary is pinned by version and
SHA-256. This project is not affiliated with OpenCode, Cloudflare, or 9Router.
