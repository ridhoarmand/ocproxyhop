# Troubleshooting

Log lines and what to do about them. Start with `docker logs ocproxyhop` and
`./scripts/diagnose-egress.sh docker`.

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
  the socket GID and the container GID; set the number under `group_add` to the socket's group
  and recreate the container. On Linux:
  `stat -c '%g' /var/run/docker.sock`. If discovery is disabled,
  set `PROXY_HOST` to an address 9Router can reach (the host LAN IP, or
  `host.docker.internal` on Docker Desktop) and publish port `1080` (`ports: ["1080:1080"]`), or put both containers
  on one Docker network (see CONFIGURATION.md).
  Autosetup tests the URL already stored in the pool first, so a transient
  discovery failure does not replace a working pool with a guess.
- **Startup takes minutes; autosetup tries many `172.x.0.1` addresses.** The
  container cannot read the Docker socket
  (`discovery: ... permission denied`), so autosetup guesses addresses. Set
  the number under `group_add` to the socket's group
  (`stat -c '%g' /var/run/docker.sock`) and recreate. Until autosetup finishes, the guard is not running, so a user 429
  in that window is not handled.
- **A hop happens only after you retry a request in 9Router.** Fixed: a hunt
  that is waiting for a short cooldown waits inside the cycle, and its
  follow-up probes no longer count against `PROBE_DAILY_BUDGET`. If it
  persists, look for `hop_skipped` reasons in the log.
