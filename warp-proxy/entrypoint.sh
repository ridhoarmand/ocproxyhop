#!/bin/sh
# Egress entrypoint: write the upstream document, then run the MASQUE control loop.
# If usque is not healthy, the front proxy fails closed.
set -eu

WARP_STATE_DIR="${WARP_STATE_DIR:-${OC_PROXYHOP_STATE_DIR:+$OC_PROXYHOP_STATE_DIR/warp}}"
WARP_STATE_DIR="${WARP_STATE_DIR:-/var/lib/ocproxyhop/warp}"
OC_PROXYHOP_HOME="${OC_PROXYHOP_HOME:-/opt/ocproxyhop}"
USQUE_BIN="${USQUE_BIN:-usque}"
MASQUE_SOCKS_PORT="${MASQUE_SOCKS_PORT:-40000}"
MASQUE_SOCKS_PORT_ALT="${MASQUE_SOCKS_PORT_ALT:-$((MASQUE_SOCKS_PORT + 1))}"
CONTROL_HOST="${CONTROL_HOST:-127.0.0.1}"
CONTROL_PORT="${CONTROL_PORT:-18080}"

export WARP_STATE_DIR OC_PROXYHOP_HOME USQUE_BIN MASQUE_SOCKS_PORT MASQUE_SOCKS_PORT_ALT
export CONTROL_HOST CONTROL_PORT

log() { echo "[egress] $*"; }
fail() { echo "[egress] ERROR: $*" >&2; exit 1; }

if [ -z "${HOP_TOKEN:-}" ] && [ "${ALLOW_NO_HOP_TOKEN:-}" != "1" ]; then
  fail "HOP_TOKEN is empty. Set HOP_TOKEN (openssl rand -hex 32), or ALLOW_NO_HOP_TOKEN=1 for local development."
fi

mkdir -p "$WARP_STATE_DIR" || fail "cannot create $WARP_STATE_DIR"
if ! (umask 077; touch "$WARP_STATE_DIR/.writable-test" 2>/dev/null); then
  fail "$WARP_STATE_DIR is not writable by $(id -un) (uid $(id -u)); the volume must be owned by the runtime user"
fi
rm -f "$WARP_STATE_DIR/.writable-test"
umask 077

if ! command -v "$USQUE_BIN" >/dev/null 2>&1; then
  log "WARNING: $USQUE_BIN not found; egress stays degraded until the image is fixed"
fi
if [ -n "${MASQUE_UPSTREAM_PROXY:-}" ]; then
  log "MASQUE_UPSTREAM_PROXY=$MASQUE_UPSTREAM_PROXY (HTTP/2 with upstream proxy)"
  python3 "$OC_PROXYHOP_HOME/masque_shim.py" &
  SHIM_PID=$!
  # Wait for the listen socket instead of racing usque with a refused connection.
  i=0
  shim_ready=0
  while [ "$i" -lt 50 ]; do
    if python3 -c "import socket,sys; s=socket.socket(); s.settimeout(0.2); sys.exit(0 if s.connect_ex(('127.0.0.1', ${MASQUE_SHIM_PORT:-18081})) == 0 else 1)"; then
      shim_ready=1
      break
    fi
    if ! kill -0 "$SHIM_PID" 2>/dev/null; then
      fail "masque_shim exited during startup"
    fi
    i=$((i + 1))
    sleep 0.1
  done
  [ "$shim_ready" = "1" ] || fail "masque_shim is not listening on 127.0.0.1:${MASQUE_SHIM_PORT:-18081}"
fi

# A lock directory survives a container restart. The process that owned it
# is gone, so the new control would refuse to repair for up to 30 minutes
# while the tunnel is down. Only one container may use this state volume.
if [ -d "$WARP_STATE_DIR/masque.lock" ]; then
  rm -rf "$WARP_STATE_DIR/masque.lock" \
    || log "WARNING: cannot clear stale masque.lock"
fi

# Keep the burnt registry, epoch and active slot across restarts; only
# health (and a stale drain) is reset. This also moves a pre-slot identity
# into slot a so an upgrade does not need a new registration.
python3 "$OC_PROXYHOP_HOME/egress.py" init-state degraded >/dev/null \
  || fail "failed to write egress-state.json"
# The front proxy reads this on every connection; write it before control
# starts. Without a port argument it points at the active slot.
python3 "$OC_PROXYHOP_HOME/egress.py" write-upstreams >/dev/null \
  || fail "failed to write upstreams.json"

log "WARP MASQUE only: SOCKS slots 127.0.0.1:$MASQUE_SOCKS_PORT/$MASQUE_SOCKS_PORT_ALT, control $CONTROL_HOST:$CONTROL_PORT"
exec python3 "$OC_PROXYHOP_HOME/control.py"
