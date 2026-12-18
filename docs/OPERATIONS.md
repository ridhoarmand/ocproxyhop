# Operations

[Bahasa Indonesia](OPERATIONS.id.md)

Day-to-day tasks: checking status, reading the log, updating, and moving to
another server.

## Check the status

```bash
docker exec ocproxyhop sh -c 'curl -s -H "Authorization: Bearer $(cat /var/lib/ocproxyhop/hop-token)" http://127.0.0.1:18080/status'
```

| Field | Meaning |
|---|---|
| `health` | `healthy` when the current WARP address answers, else `degraded` |
| `egress.ip`, `egress.warp` | current address and `warp=on` |
| `active_slot` | which usque slot serves traffic (`a` or `b`) |
| `draining` | the previous slot still finishing old connections, or `null` |
| `standby` | the idle slot already running the next identity (hot standby), or `null` |
| `spares` | WARP identities ready for the next switch |
| `register_backoff_s` | seconds left on a Cloudflare registration pause (0 = none) |
| `burnt` | address blocks known to be spent today, with their reset time |
| `epoch` | number of address changes so far |

The container healthcheck (`docker ps` shows `healthy`) covers the supervisor
and the egress.

## Switch address now

```bash
docker exec ocproxyhop sh -c 'curl -s -X POST -H "Authorization: Bearer $(cat /var/lib/ocproxyhop/hop-token)" http://127.0.0.1:18080/hop'
```

The answer shows `ok`, the new IP, the slot, `switch_ms`, whether a spare was
used, and `standby: true` when the hot standby was ready (switch in well under
a second). Traffic keeps flowing during the switch.

## Reading the log

`docker logs ocproxyhop` prints one JSON line per event. Each line starts
with the time, then the level and the event name:

```text
{"ts":"2026-12-17 23:11:03 WIB","level":"warn","event":"free_limit_global","resume_at":"2026-12-18 00:00:05 WIB",...}
```

Times are in the `TZ` you set (UTC if you set none; see
[CONFIGURATION.md](CONFIGURATION.md#time-zone)). Fields that end in `_at`,
such as `back_at` (when OpenCode says this address gets its quota back) and
`resume_at` (when a pause ends), are written the same way. Lines starting with
`[front]`, `[autosetup]` or `[supervisor]` are plain text from the other parts.

To see only the important lines:

```bash
docker logs --since 1h ocproxyhop 2>&1 | grep -vE 'watchdog_ok|spare_added|\[front\]'
```

The events worth knowing:

| Event | Meaning |
|---|---|
| `guard_start`, `control_start` | the guard / egress started |
| `autosetup ready` | 9Router pool and binding are set up |
| `probe_ok` | a test request worked; this address is fine |
| `probe` with `classification` | a test request did not work; the class says why |
| `limit_detected` | the current address hit the free limit |
| `logs_user_error_detected`, `user_wall_reroll` | a user got an error in 9Router; switching first |
| `startup_smoke_limit`, `startup_smoke_reroll` | the address was already spent at startup; switching |
| `hop`, `hop_result` | an address switch and its outcome (`ok`, `error_kind`, `switch_ms`, `standby`, `reconnects`, `registered`) |
| `hop_wait_cooldown` | the new address is spent too; waiting a few seconds, then trying again |
| `hop_skipped` | a switch was not allowed right now; `reason` says why |
| `spent_pause` | many spent addresses in a row; pausing before trying more |
| `free_limit_global` | every new address is limited too; the hunt pauses until `resume_at`, with a trial every `next_trial_s` |
| `global_trial_reroll` | during a global-limit pause: trying one new address in case the limit lifted |
| `user_wall_hop_skipped` | a user error came in right after a switch or during a pause; only the current address is tested |
| `standby_ready` | the next identity is running and verified; the next switch is instant |
| `hop_candidate_rejected`, `standby_candidate_rejected` | a new address was passed over (`why`: `spent`, `avoided`, `same_block`, `not_up`); the next try follows |
| `wait_for_back` | this address's quota returns in a moment; waiting instead of switching |
| `probe_session_bound` | the test chat itself is limited; using a new test chat |
| `probe_budget_exhausted` | today's routine test requests are used up (switching still works) |
| `spare_added`, `spare_failed`, `spare_backoff` | spare WARP identities being prepared |
| `egress_health`, `egress_repaired` | WARP tunnel became healthy/degraded, or was repaired |
| `watchdog_ok` | the 9Router pool is set up correctly |
| `watchdog_repaired`, `watchdog_pool_*`, `watchdog_binding_fixed` | the pool was wrong and has been fixed |
| `watchdog_degraded` | the pool could not be checked (often a login problem) |
| `logs_poll_login_failed` | login to the 9Router dashboard failed; it will retry later |
| `alert_sent`, `alert_failed` | a Telegram alert was sent / could not be sent |

Problems and fixes: [TROUBLESHOOTING.md](TROUBLESHOOTING.md).

## Research report

The guard keeps its own log of what happened on which address block
(`guard/history.jsonl` in the volume: every test request, address switch, and
global-limit pause). Nothing is sent anywhere. To see a summary:

```bash
docker exec ocproxyhop ocproxyhop report            # last 7 days, UTC and WIB
docker exec ocproxyhop ocproxyhop report 2 UTC      # last 2 days, UTC only
```

Example, during an evening when OpenCode limited everyone:

```text
Right now
  last test request 2026-12-17 16:11 UTC (23:11 WIB): limit
  last working address seen 2026-12-17 13:03 UTC (20:03 WIB)
  global limit: hunt paused until about 2026-12-17 17:00 UTC (00:00 WIB) (one new address is still tried every few minutes)

Test requests (probes)
  total 21   ok   5%   limited  95%
  quota back after a limit: median 70 min, 90% within 74 min

Address blocks (/64 or IPv4)
  seen 15   worked at least once 1   only ever limited 14
  2a09:bac5:3a23:2723::        probes   3  ok   0%
  ...
  by pool:  2a09:bac1:* 9 probes ok 0%  2a09:bac5:* 56 probes ok 29%

Address switches (hops)
  total 16   ok 100%   via hot standby 3   reconnects 9   new WARP sign-ups 1
  switch time: median 13.1 s   standby 2.3 s   cold start 14.4 s
  global limit pauses: 4, 140 min paused in total

By hour (UTC / Asia/Jakarta): probes, ok, limited
  13 / 20     8  ok  12%  limited  88%  #
  14 / 21     6  ok   0%  limited 100%
```

How to read it:

- **Right now**: the result of the last test, when an address last worked,
  and whether switching is paused because of a global limit.
- **Test requests**: how often a test worked or hit the limit. *Quota back
  after a limit* is the wait OpenCode announced (`back_at`). During a global
  limit this is only a promise: when the time comes, the address is often
  limited again and gets a new `back_at`.
- **Address blocks**: how many different blocks WARP handed out, and how many
  ever worked. Many blocks that were *only ever limited* means the WARP pool is
  used up or OpenCode is limiting everyone.
- **Address switches**: a switch is `ok` when the new address is up and
  reaches opencode.ai; that does not mean it has quota. *standby* is a switch to
  the hot standby (a few seconds), *cold start* starts a new tunnel first.
  *Global limit pauses* counts the pauses and the real time spent paused.
- **By hour**: each line is one hour of the day, in UTC and your time zone;
  the `#` bar is the share of tests that worked. After a few days this shows
  the hours when free use works best.

The log rotates at about 8 MB (two files are kept).

## Update

Images are published to `ghcr.io/ridhoarmand/ocproxyhop-proxy` for every
change on `main`, tagged `latest` and `sha-<commit>`.

Docker Compose:

```bash
docker compose pull && docker compose up -d
```

Portainer: open the stack, click **Update the stack**, and turn on
**Re-pull image**.

The WARP identities, the spent-address list and all state are in the
`ocproxyhop-state` volume and survive updates.

## Roll back

Pin the image to the previous build and deploy again:

```yaml
    image: ghcr.io/ridhoarmand/ocproxyhop-proxy:sha-757bdc8
```

The commit list on GitHub shows which `sha-` tag belongs to which change.
Switch back to `:latest` when the problem is fixed.

## usque update pull requests

`usque` (the WARP client inside the image) is pinned to one version and
checksum. The `usque-bump` workflow checks for a new release every day. When
there is one it:

1. writes the new version and the amd64/arm64 SHA-256 from the release's
   `checksums.txt` into `proxy-image/Dockerfile`,
2. opens a pull request on branch `bot/usque-<version>` (title starts with
   `[MAJOR]` for a new major version),
3. runs the tests and the smoke check on that branch.

Nothing is merged by itself. To review one:

1. Open the pull request and the release notes it links to.
2. If the pull request shows `action_required`, approve the waiting workflow
   run (the bot counts as a first-time contributor), or check the
   `workflow_dispatch` run of the same commit under **Actions**.
3. The **smoke** job must pass: it checks that the `usque` flags ocproxyhop
   uses still exist and, informationally, that a live WARP connection works.
4. For a `[MAJOR]` update, also check that existing identities still load: a
   config registered with the old version must still connect with the new one.
5. Merge. The image is built and published; then update the stack.

## Back up or move to another server

Back up the volume (WARP identities and state):

```bash
docker run --rm -v ocproxyhop_ocproxyhop-state:/data -v "$PWD":/backup alpine \
  tar czf /backup/ocproxyhop-state.tgz -C /data .
```

The volume name is `<project>_ocproxyhop-state`; `docker volume ls` shows it.
On the new server, create the stack once, stop it, restore, and start it:

```bash
docker run --rm -v ocproxyhop_ocproxyhop-state:/data -v "$PWD":/backup alpine \
  sh -c 'tar xzf /backup/ocproxyhop-state.tgz -C /data && chown -R 10001:10001 /data'
```

The backup contains credentials (WARP identities, the proxy password): keep it
private. Moving is optional; a fresh volume simply registers new identities.
The image also runs on ARM servers (`linux/arm64`).

## Moving from the old image name

The project used to publish `ghcr.io/armandho-dev/ocproxyhop-proxy`. Change
the `image:` line to `ghcr.io/ridhoarmand/ocproxyhop-proxy:latest` and update
the stack. Keep the same volume: the new version reads the old state and moves
the old single identity into slot a by itself.
