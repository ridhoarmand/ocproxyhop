# Architecture

[Bahasa Indonesia](ARCHITECTURE.id.md)

How ocproxyhop works inside. Three rules hold everywhere: only OpenCode Free
traffic is proxied, Cloudflare WARP (MASQUE) is the only way out, and there is
no direct fallback.

## Components

![ocproxyhop architecture](img/architecture.svg)

Everything runs from one Go binary (`ocproxyhop`) with one subcommand per role:

```
container ocproxyhop
  ocproxyhop supervisor   starts and restarts the others, runs autosetup + sync
    ocproxyhop front      :1080   SOCKS5 + HTTP CONNECT, password login
    ocproxyhop egress     control API :18080 (loopback only)
      usque slot a        SOCKS5 127.0.0.1:40000 -> WARP
      usque slot b        SOCKS5 127.0.0.1:40001 -> WARP (next hop / draining)
      spare keeper        keeps spare WARP identities for broken ones
    ocproxyhop guard      limit detection, hops, pool watchdog, Telegram alerts
```

`usque` is a small open-source WARP client, pinned by version and SHA-256.
9Router is not modified: ocproxyhop uses its Proxy Pools and provider overrides.

## Startup

1. The supervisor creates `proxy-pass` and `hop-token` if they do not exist.
2. The egress (`ocproxyhop egress`) moves an identity from the older
   single-slot layout into slot a, writes `upstreams.json`, sets health to
   `degraded`, and serves the control API. With `MASQUE_UPSTREAM_PROXY` it also
   runs the CONNECT-rewrite shim for networks that force an HTTP proxy.
3. The front proxy listens on `:1080`; connections fail until the tunnel is
   healthy.
4. The reconciler checks the usque process and a `warp=on` trace. A missing
   identity is registered (or taken from the spares), a dead tunnel is
   restarted, and repeated failures get a new identity.
5. Once `/healthz` is healthy, autosetup finds 9Router (Docker socket), joins
   its network, creates the `ocproxyhop` pool, binds it to OpenCode Free, and
   provisions a guard API key. A "smoke" request checks the path end to end.
6. The guard starts. Model and header sync runs once, then on its interval.

## Request flow

1. A client calls 9Router and picks the OpenCode Free provider.
2. 9Router connects to the pool at `http://ocproxyhop:<pass>@ocproxyhop:1080`.
3. The front proxy checks the password and opens SOCKS5 to the active usque
   slot (the port named in `upstreams.json`).
4. usque carries the traffic over MASQUE; it leaves from the WARP address.
5. After a hop (the epoch changes) a relay that has been quiet for 2 s is
   closed at once: it is a pooled keep-alive that would otherwise carry the
   next request over the old address. A relay still moving data may finish for
   up to `HOP_DRAIN_S` (default 60). Any relay closes after 10 idle minutes.
6. While health is `degraded` (a repair, not a hop), the front proxy holds new
   connections for up to `FRONT_GRACE_S` (default 45) before failing with 502.

Other providers have no `proxyPoolId`, so they stay direct. `strictProxy` makes
a proxy failure return 502 instead of falling back to the server's own IP.

## Quota detection and hop

Signals:

- **User errors.** The guard polls 9Router's request-details for new OpenCode
  errors. 9Router keeps that log off by default; autosetup turns it on
  (`USER_WALL_DETECTION`), otherwise the guard would only see its own probes.
- **Startup smoke.** If autosetup's smoke request already hit the limit, the
  guard hops before its first probe, even when the daily probe budget is spent.
- **Probes.** Small chat requests to `/v1/chat/completions` with a free model.
  They use quota, so the interval grows while healthy and routine probes are
  capped per UTC day (`PROBE_DAILY_BUDGET`). Probes that look for a new address
  after a limit ("hunt" probes) are never capped.

A user error means the user is already blocked, so the guard hops first and
probes the new address afterwards. Several error rows from one request are
debounced by `USER_WALL_MIN_GAP_S`.

Classifications:

| Class | Meaning | Action |
|---|---|---|
| `ok` | 200 | reset the failure streak |
| `limit` / `quota` | 429, `FreeUsageLimitError`, quota | hop |
| `rate` | generic 429 | wait, probe again |
| `proxy` | Strict Proxy failure | hop, inspect the pool |
| `hang` | no HTTP answer, but 9Router is up | hop |
| `gate` | `FreeTierError` | do not hop |
| `unavailable` | model is down | try another free model |
| `auth` | 401/403 | do not hop |
| `upstream` | 5xx without proxy/limit markers | back off |

A probe with no HTTP answer is a hung egress: 9Router's client can stall for its
full 120 s while the pool test still passes. The guard cuts the probe at
`PROBE_TIMEOUT_S` (75 s) and calls it `hang` only when `/api/health` still
answers; a router that is down stays `upstream` and never causes a hop.

### A hop, step by step

![A hop, step by step](img/hop-sequence.svg)

1. Record the old address. Health stays `healthy`; the active slot keeps serving.
2. Reconnect the idle slot's own WARP identity. WARP hands out a different
   `/64` on almost every connection, so most hops need no new identity (up to
   `RECONNECT_TRIES`, default 6). Only when the slot has no identity, or it
   does not come up, does it take a spare or register a new one (registration
   is skipped while it is backing off); that new identity is then reconnected
   the same way.
3. Start usque on the idle slot and verify through its own SOCKS port: `warp=on`,
   a different `/64`, a bucket not marked spent, an address outside
   `AVOID_PREFIXES` (unless it is the last try), and an HTTP answer from
   `https://opencode.ai/` (any status counts; a connect failure does not).
   A rejected candidate is logged as `hop_candidate_rejected` with the reason.
4. Point `upstreams.json` at the new slot, mark the old bucket spent, raise the
   epoch, and save state. The old slot drains for `HOP_DRAIN_S`, then stops.
5. If verification fails, stop the candidate and try the next identity. The
   serving slot is never touched, so a failed hop costs the user nothing.

A hop waits up to 60 s for a routine health check that holds the egress lock,
instead of failing with "another hop is running".

### Hunting for a working address

If the new address is spent too, the guard keeps looking in the same cycle: a
hunt cooldown that ends within `HUNT_GAP_S` is waited out, and a hop that must
wait longer schedules a follow-up "hunt" probe that does not count against the
daily budget. After `MAX_FAILED_HOPS` spent addresses in a row it pauses for
`HOP_BACKOFF_S`, or until the earliest `back_at` when that is later
(`spent_pause`).

**Global limit.** When `GLOBAL_LIMIT_AFTER` (default 5) different addresses in
a row are limited and each returns later than `WAIT_FOR_BACK_S`, the limit is
not tied to an address: every WARP block is used up, or OpenCode caps free use
for everyone. The guard logs `free_limit_global` and pauses hops until the
earliest `back_at` (at most an hour). Since a switch is only a reconnect, the
pause is not complete: every `GLOBAL_PAUSE_TRIAL_S` (default 600) the guard
switches to one new address and tests it (`global_trial_reroll`), and a user
error switches once per `GLOBAL_PAUSE_HOP_S` (default 300) before its test. The
first address that works ends the pause.

### Hot standby

After a hop the old slot drains, then becomes the **hot standby**: its own
identity (or a spare) is reconnected there until it lands on a `/64` that is
not spent, not in `AVOID_PREFIXES` and not the active one (up to
`STANDBY_TRIES` per check, default 4), then verified in advance
(`standby_ready`; passed-over addresses are logged as
`standby_candidate_rejected`). A standby whose address gets spent meanwhile is
replaced at the next check. The next hop re-checks it (`warp=on`, not spent,
opencode.ai answers) and switches in well under a second, instead of starting
usque from scratch (about 6 s). The standby never registers on its own.
`HOT_STANDBY=false` turns it off (saves about 15 MB of memory).

**The WARP address pool** (measured in Singapore, December 2026): addresses
come from two families. `2a09:bac1:34x0:18::` is only four `/64` blocks shared
by everyone, almost always limited; `2a09:bac5:3a2X:YYYY::` is a large set
where nearly every connection gets a different block. That is why
`AVOID_PREFIXES` defaults to `2a09:bac1:`. Another WARP endpoint, port or
HTTP/2 does not change the colo or the pool; WARP IPv4 is a single shared
address.

If a limit comes back with the same reset time on a different `/64`, the probe
chat itself is limited (OpenCode can tie a limit to a chat). The guard then
rotates its probe session instead of burning more addresses.

### Identities and registration

- Each slot keeps its own identity; hops reconnect it instead of registering,
  so spares are only needed when an identity breaks.
- `masque/spare/` keeps `SPARE_IDENTITIES` registered identities (default 2).
  A background loop refills it, at most once per `SPARE_REFILL_MIN_S`, outside
  the hop lock so it never delays a hop.
- When usque cannot parse Cloudflare's reply (`invalid character 'e'`, the
  plain-text `error code: 1015` rate-limit page), registration pauses for 10,
  then 20, then 30 minutes. The hop result says `error_kind=rate_limited`; the
  guard waits instead of counting failed hops.

Free quota is counted per address block: IPv6 per `/64`, IPv4 per address. A
limited address reports when its quota returns (`back_at`), usually about an
hour later. WARP hands out IPv6 addresses from a small set of `/64` blocks, and
its IPv4 exit is one address shared by everyone in the region, so rotation
cannot help when they are all used up, or when OpenCode limits free use
globally.

## Model and header sync

The free model list is read from `https://opencode.ai/zen/v1/models` with
`x-opencode-client: desktop` and the OpenCode User-Agent. This request is
direct and carries only metadata.

Filtering follows 9Router: ids ending in `-free`, or `big-pickle`. An empty
list is treated as an error, never as "delete every model".

Writes to 9Router:

- models through `POST /api/models/custom`; only rows this program added are
  removed;
- headers through `PUT /api/providers/opencode/overrides`, keeping other
  overrides.

Ownership is stored in `<state>/opencode-sync.json`.

## Dashboard login

The request-details poll and the watchdog share one dashboard session. A failed
login backs off (30 s, 60 s, 2 min, 5 min, or the server's `Retry-After` when
longer): 9Router locks an address after five failed logins and extends the lock
on every retry. The status code and server message are logged; skipped
attempts are not.

## Alerts

With `TELEGRAM_BOT_TOKEN` and `TELEGRAM_CHAT_ID` (and `TELEGRAM_THREAD_ID` for a
topic) the guard sends one message when a problem has lasted past its
threshold, repeats it at most every `ALERT_COOLDOWN_S`, and sends a recovery
message when it clears:

| Alert | When |
|---|---|
| `guard_blind` | cannot log in to the dashboard or verify the pool for `ALERT_BLIND_AFTER_S` |
| `router_down` | 9Router `/api/health` fails for `ALERT_BLIND_AFTER_S` |
| `egress_down` | WARP egress degraded for `ALERT_EGRESS_AFTER_S` |
| `hop_gave_up` | `MAX_FAILED_HOPS` failed hops in a row |
| `register_rate_limited` | Cloudflare limits registration and no spare is left |
| `probe_auth` | probes rejected with 401/403 twice in a row |

## Pool watchdog

Every `WATCHDOG_INTERVAL_S` the guard checks that:

- the pool exists and is Active,
- `strictProxy` is on,
- the pool URL matches,
- `noProxy` does not exclude `opencode.ai`,
- OpenCode Free is bound to this pool, with no `rotateStrategy` that would make
  9Router ignore the binding.

Problems are repaired. The pool is tested only after a repair, because a failed
test deactivates a pool on the 9Router side. If the test still fails after a
hop, the pool is left Active + Strict so requests fail with 502 rather than
leaving directly.

## Runtime state

Everything lives in the `/var/lib/ocproxyhop` volume:

| Path | Contents |
|---|---|
| `proxy-pass`, `hop-token` | front proxy password, control API token |
| `warp/masque/slot-a/`, `slot-b/` | `config.json` (WARP identity), `usque.log`, `usque.pid` |
| `warp/masque/spare/` | spare identities for the next hop |
| `warp/masque/register-state.json` | registration backoff |
| `warp/masque/last-register.json` | last registration error |
| `warp/upstreams.json` | which slot port the front proxy uses |
| `warp/egress-state.json` | active slot, health, address, epoch, spent buckets, drain |
| `guard/state.json` | probe and hop state |
| `guard/heartbeat` | last guard loop time |
| `guard/history.jsonl` | research log for `ocproxyhop report` |
| `autosetup-state.json`, `guard-api-key.json` | 9Router setup result |
| `opencode-sync.json` | managed models and headers |
| `supervisor-heartbeat` | container healthcheck |

The identity files are credentials for WARP: never print or share them.

## Limits

- WARP is a Cloudflare service; availability and policy are outside this
  project's control. Addresses come from a small shared pool of `/64` blocks.
- The 9Router dashboard API can change between versions. A change makes
  autosetup, sync, or the watchdog fail loudly; chat stays fail-closed.
- `usque` updates arrive as pull requests from the `usque-bump` workflow; a
  person reviews and merges them. See [OPERATIONS.md](OPERATIONS.md).
- A network that blocks both UDP and TCP 443 cannot be used.
