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
Two reasons, and a switch helps with neither:

1. **All WARP addresses are used up.** OpenCode counts free use per address
   block (an IPv6 `/64`). Cloudflare WARP hands out addresses from a small set
   of blocks that many people share, so at busy times every new address is
   already limited.
2. **OpenCode limits free use for everyone.** At times every address gets the
   limit, even one that never used OpenCode before (tested on 17 Dec 2026:
   WARP IPv6, WARP IPv4, Tor exits in several countries and a fresh server IP
   were all refused, for every free model).

Each limited address gets its quota back about an hour later (the `back_at`
time in the log). When several new addresses in a row are limited with a long
wait, ocproxyhop logs `free_limit_global` and stops hunting until the earliest
one comes back. It still tries one new address every 10 minutes, and when you
send a message (at most once per 5 minutes), so it notices at once when the
limit lifts. Nothing is broken; it tries again by itself.

**When does the limit lift?**
For one address: at its `back_at` time in the log, usually about an hour
later. During a global limit nobody knows; OpenCode does not announce it. The
`back_at` it gives is only a promise: on 17 Dec 2026 addresses promised back at
21:55 WIB were still refused at 23:11 WIB, and each new test got a new promise
about 70 minutes ahead. ocproxyhop tests again when the pause ends
(`resume_at`), and at once when you send a message, so free use comes back by
itself as soon as OpenCode allows it. `ocproxyhop report` shows the current
state under *Right now*.

**So does WARP help at all? Is this different from openhop?**
Yes, as long as the limit is per address: switching to a WARP address with
quota left gets you going again within seconds (the normal case). During a
global limit no address helps, not WARP, not Tor, not the server's own IP.
openhop works the same way (WARP and Tor addresses), so it hits the same wall;
its shared "Turbo" list only helps to find a fresh address faster in the
normal case. ocproxyhop never sends OpenCode traffic from the server's own IP.

**Why do I have to send my message again after a switch?**
ocproxyhop only changes the address. The request that hit the limit has
already failed; your app does not resend it by itself.

**One chat stays limited, but a new chat works. Why?**
OpenCode can tie a limit to a chat. Start a new chat or pick another free
model.

**How much memory does it use?**
About 35 MB for the whole container, with the hot standby tunnel running
(about 20 MB with `HOT_STANDBY=false`). The compose file caps it at 512 MB.

**Does it run on ARM, for example an Oracle Cloud Ampere server?**
Yes. The image is published for `linux/amd64` and `linux/arm64`.

**Does it need the Docker socket?**
Only to find 9Router and join its network automatically. You can run without
it; see [CONFIGURATION.md](CONFIGURATION.md#without-the-docker-socket).

**Does it register many WARP accounts?**
No. Each of its two tunnels keeps one WARP identity (a free, anonymous
device), and a switch simply reconnects it: WARP gives a different address
block on almost every connection. A new identity is only registered when one
breaks, and two spares are kept for that. Cloudflare limits how fast a server
may register; when that happens ocproxyhop pauses registration and uses its
spares.

**How do updates to the WARP client arrive?**
As pull requests from a bot that a person reviews and merges. See
[OPERATIONS.md](OPERATIONS.md#usque-update-pull-requests).

**Is this allowed by OpenCode?**
Changing addresses to get around the free limit may break OpenCode's Terms of
Service. Use it at your own risk, and not for work that must stay available.
