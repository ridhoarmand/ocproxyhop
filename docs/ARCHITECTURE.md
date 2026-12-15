# Architecture

This document summarizes the components and data flow. The rules are simple:
only OpenCode Free traffic is proxied, WARP MASQUE is the only egress, and there
is no direct fallback.

## Components

```
container ocproxyhop
  Go supervisor
    Go front proxy        :1080   SOCKS5 + HTTP CONNECT, auth
    Go egress             control :18080 (loopback)
      usque slot a        SOCKS5 127.0.0.1:40000 -> WARP
      usque slot b        SOCKS5 127.0.0.1:40001 -> WARP (next hop / draining)
      spare keeper        pre-registers WARP identities
    Go autosetup          9Router dashboard API
    Go sync               models + headers in 9Router
    Python guard          probe, hop, watchdog, optional Telegram alerts
```

9Router is not modified. Integration uses Proxy Pools and provider overrides.

## Startup

1. The supervisor creates `proxy-pass` and `hop-token` if they do not exist.
2. The egress child (`ocproxyhop egress`) moves a pre-slot identity into slot a,
   writes `upstreams.json`, sets initial health to `degraded`, and serves the
   control API. With `MASQUE_UPSTREAM_PROXY` it also runs the CONNECT-rewrite
   shim in-process.
3. The front child listens on `:1080`, but connections fail while the tunnel is
   not healthy.
4. The reconciler checks the usque process and a `warp=on` trace. A missing
   config is registered; a dead tunnel is restarted; repeated failures trigger
   registration of a new identity.
5. Once `/healthz` is healthy, autosetup creates the pool, binding, and guard API
   key.
6. The guard starts, then model/header sync runs once and repeats on its
   interval.

## Request flow

1. A client calls 9Router and selects the OpenCode Free provider.
2. 9Router connects to the pool at
   `http://ocproxyhop:<pass>@ocproxyhop:1080`.
3. The front proxy checks auth, opens SOCKS5 to usque, and forwards the target
   hostname.
4. usque carries packets over MASQUE; traffic leaves from the WARP address.
   The front proxy dials the port named in `upstreams.json`, which always
   points at the active slot.
5. When the epoch changes (a hop), a relay that has been quiet for 2 s is
   closed at once: it is a pooled keep-alive that would otherwise carry the
   next request over the old IP. A relay still moving data may finish for up
   to `HOP_DRAIN_S` (default 60). Any relay also closes after 10 idle minutes.
6. While health is `degraded` (a repair, not a hop), the front proxy holds new
   CONNECTs for up to `FRONT_GRACE_S` seconds (default 45). After that the
   request still fails with 502.

Other providers have no `proxyPoolId`, so they stay direct. `strictProxy` makes
a proxy failure return 502 instead of falling back to the real IP.

## Quota detection and hop

Signals:

- Polling the dashboard request-details endpoint for new user errors.
  9Router leaves request-details observability off by default; autosetup
  enables it (`USER_WALL_DETECTION`) because without it the endpoint never
  records a user error and the guard would only see its own probes.
- Autosetup's startup smoke verdict: a `limit` verdict means the egress was
  already spent before the guard started, so the guard rerolls before its
  first probe even when the daily probe budget is exhausted.
- Periodic probes to `/v1/chat/completions` using an available free model.
  Probes consume quota, so the interval is adaptive and capped per UTC day.

A user error is not just an early-warning signal: the user is already blocked.
The guard therefore hops first and probes the new egress afterwards. It does not
probe the old egress first, because a healthy old address would still leave the
user blocked. Multiple error records from the same request are debounced by
`USER_WALL_MIN_GAP_S`. Periodic probes keep the early-warning path and do not
hop while the egress answers.

Main classifications:

| Class | Meaning | Action |
|---|---|---|
| `ok` | 200 | reset the failure streak |
| `limit` / `quota` | 429, `FreeUsageLimitError`, quota | hop |
| `rate` | generic 429 | wait, probe again |
| `proxy` | Strict Proxy failure | hop, inspect the pool |
| `hang` | no HTTP response, but 9Router health is OK | hop |
| `gate` | `FreeTierError` | do not hop |
| `unavailable` | model is down | try another free model |
| `auth` | 401/403 | do not hop |
| `upstream` | 5xx without proxy/limit markers | back off |

A probe with no HTTP response is a hung egress, not a retryable upstream
error: 9Router's impersonating client can stall for its full 120 s timeout while
the pool test still passes. The guard cuts the probe at `PROBE_TIMEOUT_S`
(75 s) and treats it as `hang` only when `/api/health` still answers; a router
that is actually down stays `upstream` and never causes a hop.

Hop sequence (make-before-break):

1. Record the old IP from the active slot. Health stays `healthy` throughout;
   the active slot keeps serving.
2. Put an identity into the idle slot: a pre-registered spare if one is left,
   otherwise a new registration (skipped while registration is backing off).
3. Start usque on the idle slot and verify through its own SOCKS port.
4. Success requires `warp=on`, a different `/64`, a bucket that is not marked
   burnt, and an HTTP response from `https://opencode.ai/` through the same
   SOCKS egress (any status counts; a CONNECT failure does not).
5. Point `upstreams.json` at the new slot, mark the old bucket burnt, increment
   the epoch, and save state. The old slot drains for `HOP_DRAIN_S`, then stops.
6. On failure, stop the candidate and try the next identity. The serving slot
   is never touched, so a failed hop costs nothing.

Identities and registration:

- `masque/spare/` keeps `SPARE_IDENTITIES` registered configs (default 2). A
  background thread refills it, at most one registration per
  `SPARE_REFILL_MIN_S`, outside the hop lock so it never delays a hop.
- When usque cannot parse Cloudflare's reply (`invalid character 'e'`, the
  plain-text `error code: 1015` rate-limit page), registration pauses for 10,
  20, then 30 minutes. The hop result says `error_kind=rate_limited`; the
  guard waits for the pause instead of counting failed hops.

After a user wall, the guard rerolls first and then probes the new egress. A
successful probe means the new address works; retry the request. If the same
chat stays limited, start a new chat or switch free model. On periodic probes,
the guard probes before hopping. If a limit reappears with the same reset time on
a different `/64`, the probe chat itself is treated as limited: the guard rotates
its session hint and probes the same egress again. A different reset time means
the new bucket is spent and the guard looks for another hop. After several
consecutive failures it pauses.

Free quota is counted per egress block: IPv6 per `/64`, IPv4 per address.
OpenCode can also bind a limit to a chat, so a chat that hit the limit may stay
limited on every egress; the guard handles that case with a fresh probe chat.
Rotation does not help when every bucket obtained is already spent.

## Model and header sync

The catalog is read from `https://opencode.ai/zen/v1/models` with
`x-opencode-client: desktop` and the OpenCode client User-Agent. This request is
direct and carries only metadata.

Filtering follows the 9Router resolver: ids ending in `-free` or equal to
`big-pickle`. An empty catalog is an error, not an instruction to delete every
model.

Writes to 9Router:

- Models are written through `POST /api/models/custom`.
- Only rows added by this program are removed.
- Headers are written through `PUT /api/providers/opencode/overrides`, keeping
  other user overrides.

Ownership state is stored in `<state>/opencode-sync.json`.

## Dashboard login

The poll and the watchdog share one dashboard session. A failed login backs off
(30 s, 60 s, 2 min, 5 min, or the server's `Retry-After` when longer): 9Router
locks a source IP after five failed logins and extends the lock on each retry.
The status code and server message are logged; a skipped attempt is not.

## Alerts

With `TELEGRAM_BOT_TOKEN` and `TELEGRAM_CHAT_ID` (and `TELEGRAM_THREAD_ID` for a
forum topic) the guard sends one message when a problem has lasted past its
threshold, repeats at most every `ALERT_COOLDOWN_S`, and sends a recovery
message when it clears: guard blind (login or watchdog failing,
`ALERT_BLIND_AFTER_S`), 9Router down, egress degraded (`ALERT_EGRESS_AFTER_S`),
failed-hop cap reached, registration rate limited, repeated probe auth failures.

## Pool watchdog

On each interval the guard logs in to the dashboard and checks:

- the pool exists and is Active,
- `strictProxy` is ON,
- the pool URL matches,
- the OpenCode provider binding points to this pool.

An inactive pool or disabled Strict Proxy is repaired. If the pool test still
fails after a hop, the pool is left Active + Strict so requests fail with 502
rather than leaving directly.

## Runtime state

Everything lives in the `/var/lib/ocproxyhop` volume:

| Path | Contents |
|---|---|
| `proxy-pass`, `hop-token` | front and control secrets |
| `warp/masque/config.json` | usque registration |
| `warp/masque/usque.log` | tunnel log |
| `warp/upstreams.json` | upstream for the front proxy |
| `warp/egress-state.json` | health, IP, epoch, burnt buckets |
| `guard/state.json` | probe and hop state |
| `autosetup-state.json`, `guard-api-key.json` | 9Router setup result |
| `opencode-sync.json` | managed models and headers |
| `supervisor-heartbeat` | healthcheck heartbeat |

The epoch increases with every new identity; the front proxy uses it to close
old tunnels.

## Limits

- WARP is a Cloudflare service; availability and policy are outside this
  project's control.
- The 9Router dashboard API can change between versions. API changes make
  autosetup, sync, or the watchdog fail hard; chat stays fail-closed.
- `usque` is pinned by version and SHA-256 and is not downloaded automatically.
- A network that blocks both UDP and TCP 443 cannot be used.
