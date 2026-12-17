# FAQ

[Bahasa Indonesia](FAQ.id.md)

**Does OpenCode Free ever use my server's real IP?**
No. OpenCode Free goes through the `ocproxyhop` proxy pool with Strict Proxy
on. If WARP is down, requests fail with 502; they are never sent directly. The
pool watchdog also checks that the pool stays active and bound.

**Are my other AI providers in 9Router affected?**
No. Only the OpenCode Free provider is bound to the pool. Everything else
keeps using 9Router's normal connection.

**Why do I still get "free usage limit" in the afternoon or evening even though
it keeps switching?**
OpenCode counts free use per address block (an IPv6 `/64`). Cloudflare WARP
hands out addresses from a small set of blocks that many people share. Late in
the UTC day those blocks are often all used up, so every new address is already
spent. The log then shows many `hop_result` lines followed by `spent_pause`.
Nothing is broken: the quota resets around 01:05 UTC (08:05 WIB). Mornings
(UTC) usually work after one or two switches.

**Why do I have to send my message again after a switch?**
ocproxyhop only changes the address. The request that hit the limit has
already failed; your app does not resend it by itself.

**One chat stays limited, but a new chat works. Why?**
OpenCode can tie a limit to a chat. Start a new chat or pick another free
model.

**How much memory does it use?**
About 25 MB for the whole container, plus about 15 MB per WARP tunnel while two
run briefly during a switch. The compose file caps it at 512 MB.

**Does it run on ARM, for example an Oracle Cloud Ampere server?**
Yes. The image is published for `linux/amd64` and `linux/arm64`.

**Does it need the Docker socket?**
Only to find 9Router and join its network automatically. You can run without
it; see [CONFIGURATION.md](CONFIGURATION.md#without-the-docker-socket).

**Does it register many WARP accounts?**
It registers a new WARP identity (a free, anonymous device) for each switch
and keeps two spares ready. Cloudflare limits how fast a server may register;
when that happens ocproxyhop pauses registration and uses its spares.

**How do updates to the WARP client arrive?**
As pull requests from a bot that a person reviews and merges. See
[OPERATIONS.md](OPERATIONS.md#usque-update-pull-requests).

**Is this allowed by OpenCode?**
Changing addresses to get around the free limit may break OpenCode's Terms of
Service. Use it at your own risk, and not for work that must stay available.
