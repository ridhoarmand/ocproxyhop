# ocproxyhop

[Bahasa Indonesia](README.id.md)

ocproxyhop keeps **OpenCode Free** usable in **9Router**. When OpenCode
answers "free usage limit", it moves OpenCode Free traffic to a new
Cloudflare WARP address, usually within seconds. All your other 9Router
providers are left alone.

> Rotating addresses to get around the free quota can break OpenCode's Terms
> of Service and get your access limited. Use it at your own risk, and not
> for work that must stay available.

## How it works

```
OpenCode / your app
  -> 9Router                        only the OpenCode Free provider
  -> ocproxyhop (this container)    uses the "ocproxyhop" proxy pool
  -> Cloudflare WARP                 a fresh address on every hop
  -> opencode.ai
```

- **Sets itself up.** It finds 9Router, creates the `ocproxyhop` proxy pool,
  and attaches it to OpenCode Free. Nothing in 9Router is modified.
- **Watches for the limit.** It notices a user's `429` in 9Router's request
  log and also checks on its own now and then.
- **Hops smoothly.** The new address is started and tested *before* traffic
  moves to it. Requests in progress finish on the old address. Spare WARP
  identities are kept ready so a hop does not wait on registration.
- **Fails closed.** If WARP is down, OpenCode Free requests fail (502). They
  never leave from your server's real IP.
- **Tells you (optional).** Telegram alerts when something stays broken, and
  again when it recovers.

## Install

You need 9Router running in Docker (container `9router`, port `20128`) with
its dashboard password changed from the default.

**Docker Compose**

```bash
git clone https://github.com/ridhoarmand/ocproxyhop && cd ocproxyhop
cp .env.example .env
# edit .env: set ROUTER_PASSWORD
# and DOCKER_GID to the output of: stat -c '%g' /var/run/docker.sock
docker compose up -d
docker compose logs -f
```

**Portainer**

1. **Stacks -> Add stack**, paste `docker-compose.yml`.
2. Under **Environment variables** add `ROUTER_PASSWORD` and `DOCKER_GID`.
   Add other variables only if you change them.
3. Deploy. If 9Router is on a named external network, add that network to the
   service.

Then open the 9Router dashboard and connect the **OpenCode Free** provider
once. You are done when the log shows `autosetup ready` and `guard_start`.

Images: `ghcr.io/ridhoarmand/ocproxyhop-proxy:latest` for `linux/amd64` and
`linux/arm64`. Every build is also tagged with its commit SHA for rollbacks.

## Settings

Everything has a sensible default; [`.env.example`](.env.example) lists all of
them. The ones people actually change:

| Variable | Default | What it does |
|---|---|---|
| `ROUTER_PASSWORD` | — | 9Router dashboard password (required) |
| `DOCKER_GID` | `999` | Group of `/var/run/docker.sock`; wrong value = slow startup |
| `HOP_DRAIN_S` | `60` | How long running responses may finish on the old address |
| `MASQUE_HTTP2` | empty | `1` if your network blocks UDP |
| `PROBE_INTERVAL_S` / `PROBE_DAILY_BUDGET` | `600` / `40` | Own checks: how often, how many per day |
| `TELEGRAM_BOT_TOKEN` / `TELEGRAM_CHAT_ID` / `TELEGRAM_THREAD_ID` | empty | Alerts; off without a token. Thread = forum topic |
| `OC_IMAGE_TAG` | `latest` | Pin or roll back the image |

## Everyday commands

```bash
# status: address, active slot, spares, registration backoff
docker exec ocproxyhop sh -c 'curl -s -H "Authorization: Bearer $(cat /var/lib/ocproxyhop/hop-token)" http://127.0.0.1:18080/status'

# get a new address now
docker exec ocproxyhop sh -c 'curl -s -X POST -H "Authorization: Bearer $(cat /var/lib/ocproxyhop/hop-token)" http://127.0.0.1:18080/hop'

# full diagnostics
./scripts/diagnose-egress.sh docker

# update
docker compose pull && docker compose up -d
```

## Common problems

| You see | Do this |
|---|---|
| Startup takes minutes, many `172.x.0.1` tries | Set `DOCKER_GID` (see Install) |
| 502 from OpenCode Free | WARP is not up yet or `ROUTER_PASSWORD` is wrong; check the log |
| `warp=off` or no tunnel | Set `MASQUE_HTTP2=1` |
| Still 429 right after a hop | Retry; if the same chat stays limited, start a new chat or another free model |
| `error_kind=rate_limited` | Cloudflare limits WARP sign-ups; it pauses and uses spares, nothing to do |

More in [docs/TROUBLESHOOTING.md](docs/TROUBLESHOOTING.md). How it works
inside: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## Limits

- A new address does not help if every address you get is already used up,
  or if OpenCode ties the limit to the chat. Quotas reset around 01:05 UTC.
- It only changes the address. It cannot press "continue" in OpenCode for
  you; retry the request after a hop.
- The container mounts the Docker socket (read-only) to find 9Router. Set
  `DOCKER_DISCOVERY=false` and remove the mount if you do not want that.

## Development

```bash
go vet ./... && go test ./...
python3 -m unittest discover -s tests
```

`usque` (the WARP client) is pinned by version and SHA-256. A daily workflow
opens a pull request when a new release appears; nothing merges by itself.

## License and credits

MIT, see [LICENSE](LICENSE). The rotation idea comes from
[openhop](https://openhop.cfd). Built on
[9Router](https://github.com/decolua/9router) and
[usque](https://github.com/Diniboy1123/usque). Not affiliated with OpenCode,
Cloudflare, or 9Router.
