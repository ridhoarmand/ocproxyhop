# ocproxyhop

[Bahasa Indonesia](README.id.md)

**Keeps OpenCode Free working in 9Router when you hit the free limit.**

OpenCode's free tier allows a certain amount of use per internet address.
When you run out, ocproxyhop gives OpenCode a new address (through Cloudflare
WARP) within seconds, so you can keep going. Your other AI providers in
9Router are not touched.

![How ocproxyhop works](docs/img/how-it-works.svg)

> Changing addresses to get around the free limit may break OpenCode's
> Terms of Service. Use it at your own risk.

## What you need

- A server with **Docker**.
- **9Router** running in Docker, with a container named `9router`.

## Setup (3 steps)

**1. Find your Docker group number.** On the server, run:

```bash
stat -c '%g' /var/run/docker.sock
```

It prints a number, for example `988`.

**2. Copy this into a file named `docker-compose.yml`** and fill in the two
values marked ⬅:

```yaml
services:
  ocproxyhop:
    image: ghcr.io/ridhoarmand/ocproxyhop-proxy:latest
    container_name: ocproxyhop
    restart: unless-stopped
    environment:
      ROUTER_PASSWORD: "change-me"     # ⬅ your 9Router dashboard password
    group_add:
      - "999"                          # ⬅ the number from step 1
    volumes:
      - ocproxyhop-state:/var/lib/ocproxyhop
      - /var/run/docker.sock:/var/run/docker.sock:ro
    mem_limit: 512m
    cap_drop: [ALL]
    security_opt: [no-new-privileges:true]

volumes:
  ocproxyhop-state:
```

**3. Start it:**

```bash
docker compose up -d
```

Using **Portainer**? Go to **Stacks → Add stack**, paste the same text, fill
in the two values, and click **Deploy**.

Finally, open the 9Router dashboard and connect the **OpenCode Free**
provider once. That's it: ocproxyhop sets up the rest by itself.

## Is it working?

```bash
docker logs ocproxyhop
```

Good signs: `autosetup ready`, `guard_start`, and later `hop_result ... "ok": true`
when it switched to a new address.

## Telegram notifications (optional)

Add these under `environment:` to get a message when something stays broken,
and another when it is fixed:

```yaml
      TELEGRAM_BOT_TOKEN: "123456:ABC..."   # from @BotFather
      TELEGRAM_CHAT_ID: "-1001234567890"
      TELEGRAM_THREAD_ID: "42"              # only for groups with topics
```

All other options: [docs/CONFIGURATION.md](docs/CONFIGURATION.md).

## Common problems

| Problem | Fix |
|---|---|
| Takes minutes to start; log mentions `permission denied` on `docker.sock` | The number in `group_add` is wrong. Redo step 1 |
| OpenCode Free answers with error 502 | Wait a minute after starting. If it stays, check `ROUTER_PASSWORD` |
| Still "free usage limit" right after a switch | Send the message again. If that chat stays stuck, start a new chat or pick another free model |
| Log says `warp=off` | Add `MASQUE_HTTP2: "1"` under `environment:` |

More help: [docs/TROUBLESHOOTING.md](docs/TROUBLESHOOTING.md) and [docs/FAQ.md](docs/FAQ.md).

## Update

```bash
docker compose pull && docker compose up -d
```

In Portainer: open the stack, click **Update the stack**, and turn on
**Re-pull image**.

## Good to know

- If WARP is down, OpenCode Free stops instead of using your server's own
  address. Your real address is never used for OpenCode Free.
- A new address does not help when every address Cloudflare gives out is
  already limited, or when OpenCode limits free use for everyone at once. An
  address usually gets its quota back about an hour after hitting the limit;
  ocproxyhop then pauses instead of switching in vain (`free_limit_global`).
- It only changes the address. After a switch, send your message again.

## Documentation

| Document | What is in it |
|---|---|
| [Configuration](docs/CONFIGURATION.md) | every setting, in plain words |
| [Operations](docs/OPERATIONS.md) | status, reading the log, updates, rollback, backups |
| [Troubleshooting](docs/TROUBLESHOOTING.md) | log lines and what to do about them |
| [FAQ](docs/FAQ.md) | common questions, including "why still limited in the evening?" |
| [Architecture](docs/ARCHITECTURE.md) | how it works inside, with diagrams |

Every document is also available in Indonesian (`*.id.md`).

## For developers

```bash
go vet ./... && go test ./...
```

## License

MIT, see [LICENSE](LICENSE). Idea from [openhop](https://openhop.cfd). Built
on [9Router](https://github.com/decolua/9router) and
[usque](https://github.com/Diniboy1123/usque). Not affiliated with OpenCode,
Cloudflare, or 9Router.
