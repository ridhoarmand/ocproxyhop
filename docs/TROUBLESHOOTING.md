# Troubleshooting

[Bahasa Indonesia](TROUBLESHOOTING.id.md)

Start with the log and the built-in check:

```bash
docker logs --tail 100 ocproxyhop
./scripts/diagnose-egress.sh          # run from a clone of this repository
```

What the log events mean: [OPERATIONS.md](OPERATIONS.md#reading-the-log).

## Startup and setup

- **Startup takes minutes; autosetup tries many `172.x.0.1` addresses.** The
  container cannot read the Docker socket (`discovery: ... permission denied`),
  so autosetup guesses addresses. Put the socket's group under `group_add`
  (`stat -c '%g' /var/run/docker.sock`) and recreate the container. Until
  autosetup finishes the guard is not running, so a user 429 in that window is
  not handled.
- **Pool test fails / 9Router cannot reach the proxy.** Read the
  `[autosetup] discovery` lines. If discovery is off, set `PROXY_HOST` to an
  address 9Router can reach and publish port 1080 (`ports: ["1080:1080"]`), or
  put both containers on one Docker network (see
  [CONFIGURATION.md](CONFIGURATION.md#without-the-docker-socket)). Autosetup
  tests the URL already stored in the pool first, so a short discovery failure
  does not replace a working pool with a guess.
- **Container restarts again and again.** Usually 9Router is not healthy yet,
  or the `group_add` number is wrong.
- **Free models are missing in 9Router.** The model sync needs
  `ROUTER_PASSWORD` and outbound access to `opencode.ai`. Look for
  `[opencode-sync]` lines.

## Connection

- **502 from OpenCode Free, or a failed pool test.** WARP is not healthy yet,
  or `ROUTER_PASSWORD` is wrong. A 502 while WARP is down is intended: traffic
  never falls back to the server's own address.
- **Tunnel does not come up, or `warp=off`.** The network blocks UDP. Set
  `MASQUE_HTTP2: "1"`. If the network forces an HTTP proxy, set
  `MASQUE_UPSTREAM_PROXY`.
- **`probe_hang` repeats while the trace is healthy.** The UDP path to WARP is
  up but the tunnel stalls on real traffic. Set `MASQUE_HTTP2: "1"` (TCP 443)
  and redeploy. The diagnostics print the trace and an `opencode.ai` request
  through the same front proxy so the two can be compared.

## Limits and hops

- **Still 429 right after a hop.** After a user 429 the guard switches first
  and then tests the new address; `probe_ok` means it works. Send the message
  again. If the same chat stays limited, start a new chat or pick another free
  model: OpenCode can tie a limit to a chat.
- **`free_limit_global` or many `spent_pause` lines.** Not a bug. Every new
  address was limited too: either all shared WARP addresses are used up, or
  OpenCode is limiting free use for everyone. The guard pauses until the
  earliest `back_at` (usually within an hour) instead of switching in vain,
  but still tries one new address every 10 minutes and when you send a
  message, so service resumes as soon as the limit lifts. See [FAQ.md](FAQ.md).
- **The `back_at` time has passed but it is still limited.** During a global
  limit OpenCode keeps moving `back_at` forward. Nothing to fix; the guard
  keeps testing. See [FAQ.md](FAQ.md) (*When does the limit lift?*).
- **A hop happens only after you retry a request in 9Router.** Fixed in
  current images: a short hunt cooldown is waited out in the cycle, and
  follow-up probes do not count against `PROBE_DAILY_BUDGET`. If it still
  happens, look for `hop_skipped` reasons in the log.
- **`hop_result` with `error_kind=rate_limited`.** Cloudflare is limiting WARP
  registration from this host. Registration pauses for 10, then 20, then 30
  minutes; hops use spare identities meanwhile and the guard does not count
  these as failed hops. Raise `SPARE_IDENTITIES` if it keeps happening.
- **`hop` answered 409 / `error_kind=busy`.** Another hop or repair held the
  egress lock for more than 60 s. Rare; the guard tries again on its next
  cycle and does not count it as a failed hop.

## 9Router dashboard

- **`logs_poll_login_failed` / `watchdog_degraded` with `http_status=429`.**
  9Router locked the guard out after failed logins (wrong `ROUTER_PASSWORD`, or
  the password was changed). The guard backs off and logs the server message;
  fix the password and the lock clears by itself.
- **`watchdog_pool_inactive_leak`.** The pool was deactivated (usually by a
  failed pool test). The watchdog reactivates it at once; while it was inactive
  OpenCode Free could have gone direct. Check what failed just before.

## Repository and updates

- **The `usque-bump` workflow fails with "GitHub Actions is not permitted to
  create or approve pull requests".** In the repository settings, Actions,
  General, enable *Allow GitHub Actions to create and approve pull requests*.
  New and transferred repositories start with it off.
- **A bot pull request shows "no checks" or `action_required`.** The repository
  asks for approval before running workflows from first-time contributors, and
  the bot counts as one. The `usque-bump` workflow also runs the same checks
  itself (`workflow_dispatch`) on the bot branch: look under Actions, or
  approve the waiting run on the pull request. See
  [OPERATIONS.md](OPERATIONS.md#usque-update-pull-requests).
