#!/usr/bin/env python3
"""WARP MASQUE egress for ocproxyhop.

Only one path is supported: Cloudflare WARP through `usque` (MASQUE
Connect-IP). It exposes a local SOCKS5 endpoint that the front proxy
forwards 9Router's OpenCode traffic to.

Why one path: OpenCode's free tier is limited per egress IP (IPv6 /64).
The reliable fix is rotating the WARP identity, not stacking fallback
providers. Tor/custom/WireGuard/multi-instance made the old code hard to
reason about and hid failures.

State lives in $WARP_STATE_DIR (default /var/lib/ocproxyhop/warp):
  upstreams.json            read by the Go front proxy (active slot port)
  egress-state.json         active slot, health, burnt /64 blocks, epoch
  masque/slot-{a,b}/        one usque identity + process per slot
      config.json           usque registration (never print its contents)
      usque.pid, usque.log
  masque/spare/             pre-registered identities used by the next hop
  masque/register-state.json  registration backoff (Cloudflare rate limit)

Hops are make-before-break: the new identity starts on the idle slot, is
verified there, and only then does upstreams.json switch to it. The old
slot keeps serving in-flight connections for HOP_DRAIN_S and is stopped
afterwards.

Fail-closed: if usque is not healthy, the front proxy returns an error.
There is no direct egress path.
"""

from __future__ import annotations

import ipaddress
import json
import os
import subprocess
import sys
import tempfile
import time

# ---------------------------------------------------------------------------
# Paths and environment
# ---------------------------------------------------------------------------


def _default_state_dir() -> str:
    base = os.environ.get("OC_PROXYHOP_STATE_DIR", "").strip()
    return os.path.join(base, "warp") if base else "/var/lib/ocproxyhop/warp"


STATE_DIR = os.environ.get("WARP_STATE_DIR") or _default_state_dir()
UPSTREAMS_FILE = os.environ.get(
    "UPSTREAMS_FILE", os.path.join(STATE_DIR, "upstreams.json"))
EGRESS_STATE_FILE = os.environ.get(
    "EGRESS_STATE_FILE", os.path.join(STATE_DIR, "egress-state.json"))

MASQUE_DIR = os.path.join(STATE_DIR, "masque")
HOP_LOCK = os.path.join(STATE_DIR, "masque.lock")

USQUE_BIN = os.environ.get("USQUE_BIN", "usque")
CURL_BIN = os.environ.get("CURL_BIN", "curl")
MASQUE_SOCKS_PORT = int(os.environ.get("MASQUE_SOCKS_PORT", "40000"))
MASQUE_SOCKS_PORT_ALT = int(os.environ.get(
    "MASQUE_SOCKS_PORT_ALT", str(MASQUE_SOCKS_PORT + 1)))
TRACE_URL = os.environ.get(
    "TRACE_URL", "https://cloudflare.com/cdn-cgi/trace")
# The origin the proxy exists for. Used to reject a hop whose tunnel works
# for Cloudflare but cannot carry the user's actual request.
TARGET_URL = os.environ.get("TARGET_URL", "https://opencode.ai/")
RESET_HOUR_UTC = 1
RESET_MINUTE_UTC = 5


def _env_int(name: str, default: int) -> int:
    try:
        return int(os.environ.get(name, "") or default)
    except ValueError:
        return default


# Seconds the previous slot keeps serving in-flight connections after a
# hop. The Go front proxy reads the same variable. 0 = stop it at once.
HOP_DRAIN_S = _env_int("HOP_DRAIN_S", 60)
# Pre-registered identities kept ready so a hop does not have to call the
# WARP registration API (slow, and rate limited by Cloudflare).
SPARE_IDENTITIES = _env_int("SPARE_IDENTITIES", 2)
SPARE_REFILL_MIN_S = _env_int("SPARE_REFILL_MIN_S", 300)
SPARE_MAX_AGE_S = _env_int("SPARE_MAX_AGE_S", 7 * 86400)
# Escalating pause after Cloudflare rate-limits registration.
REGISTER_BACKOFF_S = (600, 1200, 1800)
SLOTS = ("a", "b")


def _env_bool(name: str, default: bool = False) -> bool:
    raw = os.environ.get(name, "")
    if not raw:
        return default
    return raw.strip().lower() in ("1", "true", "yes", "on")


# ---------------------------------------------------------------------------
# Small helpers
# ---------------------------------------------------------------------------


def _read_json(path: str) -> dict:
    try:
        with open(path, encoding="utf-8") as f:
            data = json.load(f)
        return data if isinstance(data, dict) else {}
    except Exception:
        return {}


def _write_json(path: str, data: dict) -> None:
    directory = os.path.dirname(path) or "."
    os.makedirs(directory, exist_ok=True)
    fd, tmp = tempfile.mkstemp(dir=directory, prefix=".state-", suffix=".tmp")
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            json.dump(data, f, indent=2)
            f.flush()
            os.fsync(f.fileno())
        os.replace(tmp, path)
    except BaseException:
        try:
            os.unlink(tmp)
        except OSError:
            pass
        raise


def canon_egress(ip: str) -> str:
    """Quota bucket key: IPv4 as-is, IPv6 as its /64 network."""
    clean = (ip or "").strip().strip("[]").split("%", 1)[0]
    if not clean:
        return ""
    try:
        addr = ipaddress.ip_address(clean)
    except ValueError:
        return clean if ":" not in clean else ":".join(clean.split(":")[:4])
    if addr.version == 6 and addr.ipv4_mapped:
        addr = addr.ipv4_mapped
    if addr.version == 4:
        return str(addr)
    return str(ipaddress.IPv6Network(f"{addr}/64", strict=False).network_address)


def prefix64(ip: str) -> str:
    return canon_egress(ip)


def next_free_reset(now: float | None = None) -> float:
    """Next ~01:05 UTC. OpenCode's per-IP counters reset between 00:00 and 01:00 UTC."""
    now = time.time() if now is None else now
    tm = time.gmtime(now)
    today = time.struct_time((tm.tm_year, tm.tm_mon, tm.tm_mday,
                              RESET_HOUR_UTC, RESET_MINUTE_UTC, 0,
                              tm.tm_wday, tm.tm_yday, tm.tm_isdst))
    import calendar
    ts = calendar.timegm(today)
    return ts if ts > now else ts + 86400


def _sane_until(value: float, now: float) -> float:
    """Keep expiry in a believable window: not already expired, at most 26h out."""
    if not value or value <= now - 60 or value > now + 26 * 3600:
        return next_free_reset(now)
    return value


def prune_burnt(state: dict, now: float | None = None) -> dict:
    now = time.time() if now is None else now
    burnt = {
        str(k): float(v)
        for k, v in (state.get("burnt") or {}).items()
        if str(k) and float(v or 0) > now
    }
    state["burnt"] = dict(sorted(burnt.items(), key=lambda kv: kv[1])[-400:])
    return state


def mark_burnt(state: dict, ip: str, until: float | None = None,
               now: float | None = None) -> str:
    """Record a spent quota bucket; returns the canonical key ('' if none)."""
    now = time.time() if now is None else now
    key = canon_egress(ip)
    if not key:
        return ""
    state.setdefault("burnt", {})[key] = _sane_until(
        float(until or 0), now)
    prune_burnt(state, now)
    return key


def is_burnt(state: dict, ip: str, now: float | None = None) -> bool:
    now = time.time() if now is None else now
    key = canon_egress(ip)
    if not key:
        return False
    return float((state.get("burnt") or {}).get(key, 0) or 0) > now


def bump_epoch(state: dict) -> int:
    state["epoch"] = int(state.get("epoch", 0) or 0) + 1
    return state["epoch"]


def load_state(path: str | None = None, now: float | None = None) -> dict:
    state = _read_json(path or EGRESS_STATE_FILE)
    state.setdefault("active_provider", "masque")
    state.setdefault("health", "degraded")
    state.setdefault("burnt", {})
    state.setdefault("epoch", 0)
    state.setdefault("provider_canon", {})
    state.setdefault("repair_failures", 0)
    state.setdefault("last_repair_at", 0.0)
    state.setdefault("last_ip", "")
    state.setdefault("last_error", "")
    if state.get("active_slot") not in SLOTS:
        state["active_slot"] = "a"
    prune_burnt(state, now)
    return state


def save_state(state: dict, path: str | None = None,
               now: float | None = None) -> None:
    prune_burnt(state, now)
    _write_json(path or EGRESS_STATE_FILE, state)


class _Busy(Exception):
    """Another repair/hop is already running."""


class _Lock:
    """mkdir-based lock with a stale-owner timeout."""

    def __init__(self, path: str, stale_s: int = 1800):
        self.path = path
        self.stale_s = stale_s
        self.held = False

    def __enter__(self):
        os.makedirs(os.path.dirname(self.path) or ".", exist_ok=True)
        try:
            os.mkdir(self.path)
            self.held = True
            with open(os.path.join(self.path, "owner"), "w", encoding="utf-8") as f:
                f.write(str(int(time.time())))
            return self
        except FileExistsError:
            try:
                age = time.time() - os.path.getmtime(
                    os.path.join(self.path, "owner"))
            except OSError:
                age = self.stale_s + 1
            if age > self.stale_s:
                try:
                    for name in os.listdir(self.path):
                        os.unlink(os.path.join(self.path, name))
                    os.rmdir(self.path)
                    os.mkdir(self.path)
                    self.held = True
                    return self
                except OSError:
                    pass
            raise _Busy(f"another repair/hop is running ({self.path})")

    def __exit__(self, *_exc):
        if self.held:
            try:
                os.unlink(os.path.join(self.path, "owner"))
            except OSError:
                pass
            try:
                os.rmdir(self.path)
            except OSError:
                pass


# ---------------------------------------------------------------------------
# usque process
# ---------------------------------------------------------------------------


class Upstream:
    def __init__(self, kind: str, host: str, port: int, user: str = "",
                 password: str = "", label: str = ""):
        self.kind = kind
        self.host = host
        self.port = port
        self.user = user
        self.password = password
        self.label = label

    def to_dict(self) -> dict:
        return {"kind": self.kind, "host": self.host, "port": self.port,
                "user": self.user, "password": self.password,
                "label": self.label}

    @classmethod
    def from_dict(cls, data: dict) -> "Upstream":
        return cls(str(data.get("kind", "socks5")),
                   str(data.get("host", "")), int(data.get("port", 0)),
                   str(data.get("user", "")), str(data.get("password", "")),
                   str(data.get("label", "")))


# ---------------------------------------------------------------------------
# Slots: two usque identities, one serving and one idle (or draining)
# ---------------------------------------------------------------------------


def slot_port(slot: str) -> int:
    return MASQUE_SOCKS_PORT_ALT if slot == "b" else MASQUE_SOCKS_PORT


def other_slot(slot: str) -> str:
    return "a" if slot == "b" else "b"


def slot_dir(slot: str) -> str:
    return os.path.join(MASQUE_DIR, f"slot-{slot}")


def slot_config(slot: str) -> str:
    return os.path.join(slot_dir(slot), "config.json")


def slot_pid_file(slot: str) -> str:
    return os.path.join(slot_dir(slot), "usque.pid")


def slot_log(slot: str) -> str:
    return os.path.join(slot_dir(slot), "usque.log")


def active_slot(state: dict | None = None) -> str:
    slot = (state if state is not None else load_state()).get("active_slot")
    return slot if slot in SLOTS else "a"


def migrate_layout() -> bool:
    """Move a pre-slot identity (masque/config.json) into slot a.

    Older images kept one identity at masque/config.json. Keeping it avoids
    a needless registration (rate limited by Cloudflare) on the first start
    after an upgrade. Returns True when something was moved.
    """
    legacy = os.path.join(MASQUE_DIR, "config.json")
    target = slot_config("a")
    if not os.path.isfile(legacy) or os.path.isfile(target):
        return False
    os.makedirs(slot_dir("a"), exist_ok=True)
    try:
        os.replace(legacy, target)
    except OSError:
        return False
    for name in ("usque.pid", "config.json.bak", "config.json.new"):
        try:
            os.unlink(os.path.join(MASQUE_DIR, name))
        except OSError:
            pass
    return True


def masque_config_64(config_path: str | None = None) -> str:
    """Canonical /64 of the usque device address, or '' if unreadable."""
    doc = _read_json(config_path or slot_config(active_slot()))
    return canon_egress(str(doc.get("ipv6", "")))


def masque_upstream_proxy() -> str:
    return os.environ.get("MASQUE_UPSTREAM_PROXY", "").strip()


def masque_env() -> dict:
    env = dict(os.environ)
    if masque_upstream_proxy():
        shim_port = os.environ.get("MASQUE_SHIM_PORT", "18081")
        proxy = f"http://127.0.0.1:{shim_port}"
        env.update({"HTTPS_PROXY": proxy, "https_proxy": proxy,
                    "HTTP_PROXY": proxy, "http_proxy": proxy})
    else:
        for key in ("HTTPS_PROXY", "https_proxy", "HTTP_PROXY",
                    "http_proxy", "ALL_PROXY", "all_proxy"):
            env.pop(key, None)
    return env


def masque_args(slot: str = "a") -> list[str]:
    args = [USQUE_BIN, "-c", slot_config(slot), "socks",
            "-b", "127.0.0.1", "-p", str(slot_port(slot))]
    if (_env_bool("MASQUE_HTTP2") or masque_upstream_proxy()):
        args.append("--http2")
    if _env_bool("MASQUE_INSECURE"):
        args.append("--insecure")
    return args


def _pid_alive(pid: int) -> bool:
    if pid <= 0:
        return False
    try:
        os.kill(pid, 0)
        return True
    except OSError:
        return False


def masque_pid(slot: str | None = None) -> int:
    slot = slot or active_slot()
    try:
        with open(slot_pid_file(slot), encoding="utf-8") as f:
            return int(f.read().strip() or 0)
    except (OSError, ValueError):
        return 0


def masque_running(slot: str | None = None) -> bool:
    return _pid_alive(masque_pid(slot))


def stop_masque(slot: str | None = None) -> None:
    slot = slot or active_slot()
    pid = masque_pid(slot)
    if not pid:
        return
    for sig in (15, 9):
        try:
            os.kill(pid, sig)
        except OSError:
            break
        for _ in range(20):
            if not _pid_alive(pid):
                break
            time.sleep(0.1)
        if not _pid_alive(pid):
            break
    try:
        os.unlink(slot_pid_file(slot))
    except OSError:
        pass


def stop_all_masque() -> None:
    for slot in SLOTS:
        stop_masque(slot)


def start_masque(slot: str | None = None) -> bool:
    slot = slot or active_slot()
    if masque_running(slot):
        return True
    os.makedirs(slot_dir(slot), exist_ok=True)
    try:
        log = open(slot_log(slot), "ab")
        proc = subprocess.Popen(masque_args(slot), stdout=log, stderr=log,
                                start_new_session=True, env=masque_env())
        with open(slot_pid_file(slot), "w", encoding="utf-8") as f:
            f.write(str(proc.pid))
        return True
    except Exception as exc:
        _write_json(os.path.join(MASQUE_DIR, "last-error.json"),
                    {"error": str(exc)[:300], "ts": int(time.time())})
        return False


# ---------------------------------------------------------------------------
# Registration: classification, backoff, spare identities
# ---------------------------------------------------------------------------

# usque cannot parse Cloudflare's plain-text rate-limit page
# ("error code: 1015"), so the stderr reads "invalid character 'e'".
_RATE_LIMIT_MARKERS = ("invalid character 'e'", "error code: 1015", "1015",
                       "429", "too many requests", "rate limit")
_NETWORK_MARKERS = ("timeout", "timed out", "dial tcp", "no such host",
                    "connection refused", "network is unreachable",
                    "connection reset", "i/o timeout", "tls handshake")

# Result of the last register_masque call: {"ok", "kind", "error"}.
LAST_REGISTER: dict = {"ok": False, "kind": "", "error": ""}


def classify_register_error(text: str) -> str:
    low = (text or "").lower()
    if any(m in low for m in _RATE_LIMIT_MARKERS):
        return "rate_limited"
    if any(m in low for m in _NETWORK_MARKERS):
        return "network"
    return "other"


def _register_state_file() -> str:
    return os.path.join(MASQUE_DIR, "register-state.json")


def load_register_state() -> dict:
    st = _read_json(_register_state_file())
    st.setdefault("backoff_until", 0.0)
    st.setdefault("level", 0)
    st.setdefault("last_kind", "")
    st.setdefault("last_error", "")
    st.setdefault("last_spare_at", 0.0)
    return st


def save_register_state(st: dict) -> None:
    _write_json(_register_state_file(), st)


def register_backoff_left(now: float | None = None) -> int:
    now = time.time() if now is None else now
    left = float(load_register_state().get("backoff_until", 0) or 0) - now
    return int(left) if left > 0 else 0


def note_register_result(ok: bool, kind: str, error: str,
                         now: float | None = None) -> dict:
    now = time.time() if now is None else now
    st = load_register_state()
    if ok:
        st.update({"level": 0, "backoff_until": 0.0, "last_kind": "",
                   "last_error": ""})
    else:
        st["last_kind"] = kind
        st["last_error"] = (error or "")[-300:]
        if kind == "rate_limited":
            level = min(int(st.get("level", 0) or 0), len(REGISTER_BACKOFF_S) - 1)
            st["backoff_until"] = now + REGISTER_BACKOFF_S[level]
            st["level"] = level + 1
    save_register_state(st)
    return st


def register_masque(config_path: str) -> bool:
    os.makedirs(os.path.dirname(config_path) or ".", exist_ok=True)
    # usque's register subcommand prompts interactively when the target config
    # already exists ("overwrite? y/n"). A retry would then fail (or hang on a
    # TTY) instead of registering. Every registration writes a complete new
    # config, so start from a clean target.
    try:
        os.unlink(config_path)
    except OSError:
        pass
    error = ""
    try:
        proc = subprocess.run(
            [USQUE_BIN, "-c", config_path, "register", "-a",
             "-n", "ocproxyhop-masque"],
            capture_output=True, text=True, timeout=120)
        if proc.returncode == 0 and masque_config_64(config_path):
            LAST_REGISTER.update({"ok": True, "kind": "", "error": ""})
            note_register_result(True, "", "")
            return True
        error = (proc.stderr or proc.stdout or "register produced no config")
    except Exception as exc:
        error = str(exc)
    kind = classify_register_error(error)
    LAST_REGISTER.update({"ok": False, "kind": kind, "error": error[-300:]})
    _write_json(os.path.join(MASQUE_DIR, "last-register.json"),
                {"error": error[-500:], "kind": kind, "ts": int(time.time())})
    note_register_result(False, kind, error)
    return False


def _spare_dir() -> str:
    return os.path.join(MASQUE_DIR, "spare")


def spare_files() -> list[str]:
    try:
        names = sorted(n for n in os.listdir(_spare_dir())
                       if n.startswith("spare-") and n.endswith(".json"))
    except OSError:
        return []
    return [os.path.join(_spare_dir(), n) for n in names]


def spare_count() -> int:
    return len(spare_files())


def take_spare(dest: str, avoid_64: str = "",
               now: float | None = None) -> bool:
    """Move the oldest usable spare identity to dest. False if none."""
    now = time.time() if now is None else now
    for path in spare_files():
        try:
            age = now - os.path.getmtime(path)
        except OSError:
            continue
        dev_64 = masque_config_64(path)
        if not dev_64 or age > SPARE_MAX_AGE_S or (avoid_64 and dev_64 == avoid_64):
            try:
                os.unlink(path)
            except OSError:
                pass
            continue
        os.makedirs(os.path.dirname(dest) or ".", exist_ok=True)
        try:
            os.replace(path, dest)
            return True
        except OSError:
            continue
    return False


def refill_spare(now: float | None = None) -> dict:
    """Register one spare identity when the pool is short.

    Runs outside the hop lock: it only writes into masque/spare and the
    registration state, never into a slot, so a user hop is not blocked
    for the ~10-120 s a registration can take.
    """
    now = time.time() if now is None else now
    have = spare_count()
    if SPARE_IDENTITIES <= 0 or have >= SPARE_IDENTITIES:
        return {"action": "none", "spares": have}
    st = load_register_state()
    left = float(st.get("backoff_until", 0) or 0) - now
    if left > 0:
        return {"action": "backoff", "spares": have, "backoff_s": int(left)}
    if now - float(st.get("last_spare_at", 0) or 0) < SPARE_REFILL_MIN_S:
        return {"action": "wait", "spares": have}
    st["last_spare_at"] = now
    save_register_state(st)
    os.makedirs(_spare_dir(), exist_ok=True)
    tmp = os.path.join(_spare_dir(), f".new-{int(now * 1000)}.json")
    if not register_masque(tmp):
        try:
            os.unlink(tmp)
        except OSError:
            pass
        return {"action": "failed", "spares": have,
                "kind": LAST_REGISTER.get("kind", ""),
                "error": LAST_REGISTER.get("error", "")[-200:]}
    os.replace(tmp, os.path.join(_spare_dir(), f"spare-{int(now * 1000)}.json"))
    return {"action": "added", "spares": have + 1}


def obtain_identity(dest: str, avoid_64: str = "",
                    now: float | None = None) -> tuple[str, str, str]:
    """Put a usable identity at dest: a spare first, else a registration.

    Returns (source, error_kind, error). source is "spare", "register", or
    "" on failure.
    """
    if take_spare(dest, avoid_64, now=now):
        return "spare", "", ""
    left = register_backoff_left(now)
    if left > 0:
        return "", "rate_limited", (
            f"WARP registration is rate limited; retry in {left}s")
    if register_masque(dest):
        return "register", "", ""
    return "", str(LAST_REGISTER.get("kind") or "other"), str(
        LAST_REGISTER.get("error") or "registration failed")[-200:]


# ---------------------------------------------------------------------------
# Egress verification
# ---------------------------------------------------------------------------


def verify_target_curl(port: int | None = None,
                       timeout_s: int = 12) -> dict:
    """Check the actual OpenCode origin through a SOCKS egress.

    The trace URL proves WARP is up; it does not prove this egress can reach
    the target the user needs. Any HTTP response counts, including 403/429:
    those still prove the tunnel reached opencode.ai. A CONNECT or TLS
    failure does not.
    """
    port = slot_port(active_slot()) if port is None else port
    try:
        proc = subprocess.run(
            [CURL_BIN, "-sS", "--socks5-hostname",
             f"127.0.0.1:{port}", "--max-time", str(timeout_s),
             "-o", os.devnull, "-I", TARGET_URL],
            capture_output=True, text=True, timeout=timeout_s + 3)
        if proc.returncode != 0:
            return {"ok": False,
                    "error": (proc.stderr or "").strip()[:200]}
        return {"ok": True, "error": ""}
    except Exception as exc:
        return {"ok": False, "error": str(exc)[:200]}


def verify_egress_curl(port: int | None = None,
                       timeout_s: int = 10) -> dict:
    port = slot_port(active_slot()) if port is None else port
    try:
        proc = subprocess.run(
            [CURL_BIN, "-fsS", "--socks5-hostname",
             f"127.0.0.1:{port}", "--max-time", str(timeout_s), TRACE_URL],
            capture_output=True, text=True, timeout=timeout_s + 3)
        if proc.returncode != 0:
            return {"ok": False, "warp": "", "ip": "",
                    "error": (proc.stderr or "").strip()[:200]}
        fields = {}
        for line in proc.stdout.splitlines():
            if "=" in line:
                key, value = line.split("=", 1)
                fields[key] = value
        ip = fields.get("ip", "")
        warp = fields.get("warp", "")
        return {"ok": bool(ip) and warp in ("on", "plus"),
                "warp": warp, "ip": ip, "error": "" if ip else "no ip"}
    except Exception as exc:
        return {"ok": False, "warp": "", "ip": "", "error": str(exc)[:200]}


def status(now: float | None = None) -> dict:
    """Live probe for /status.

    Read-only: it never writes egress-state.json. Persisting a probe result
    here raced with a concurrent hop/repair and could roll the epoch or health
    back to a pre-hop snapshot. The reconciler owns state writes.
    """
    now = time.time() if now is None else now
    state = load_state(now=now)
    slot = active_slot(state)
    egress = verify_egress_curl(port=slot_port(slot)) if masque_running(slot) else {
        "ok": False, "warp": "", "ip": "", "error": "usque not running"}
    health = "healthy" if egress.get("ok") else "degraded"
    return {"ok": bool(egress.get("ok")), "active_provider": "masque",
            "health": health, "egress": egress,
            "active_slot": slot, "draining": (state.get("drain") or {}).get("slot"),
            "spares": spare_count(),
            "register_backoff_s": register_backoff_left(now),
            "burnt": state.get("burnt", {}), "epoch": state.get("epoch", 0)}


def recheck_health(now: float | None = None) -> dict:
    return status(now=now)


def write_upstreams(port: int | None = None) -> dict:
    port = slot_port(active_slot()) if port is None else port
    doc = {
        "mode": "masque",
        "advertise_host": "127.0.0.1",
        "providers": {
            "masque": {"upstreams": [
                Upstream("socks5", "127.0.0.1", port,
                         label="masque-1").to_dict()
            ] if port else []},
        },
    }
    _write_json(UPSTREAMS_FILE, doc)
    return {"ok": True, "masque_port": port}


def init_state(health: str = "degraded",
               now: float | None = None) -> dict:
    migrated = migrate_layout()
    state = load_state(now=now)
    state["active_provider"] = "masque"
    state["health"] = health
    if state.get("active_slot") not in SLOTS:
        state["active_slot"] = "a"
    # No usque survives a container restart, so a recorded drain is stale.
    state.pop("drain", None)
    save_state(state, now=now)
    return {"ok": True, "active_provider": "masque", "health": health,
            "active_slot": state["active_slot"], "migrated": migrated}


# ---------------------------------------------------------------------------
# Repair / hop
# ---------------------------------------------------------------------------


def _start_and_wait(timeout_s: int = 30, slot: str | None = None) -> dict:
    slot = slot or active_slot()
    if not start_masque(slot):
        return {"ok": False, "warp": "", "ip": "", "error": "start usque failed"}
    deadline = time.time() + timeout_s
    last = {"ok": False, "warp": "", "ip": "", "error": "not ready"}
    while time.time() < deadline:
        last = verify_egress_curl(port=slot_port(slot))
        if last.get("ok"):
            return last
        if not masque_running(slot):
            return {"ok": False, "warp": "", "ip": "",
                    "error": "usque exited during startup"}
        time.sleep(2)
    return last


def _upstreams_port() -> int:
    doc = _read_json(UPSTREAMS_FILE)
    try:
        ups = doc["providers"]["masque"]["upstreams"]
        return int(ups[0]["port"]) if ups else 0
    except (KeyError, TypeError, ValueError, IndexError):
        return 0


def _sync_upstreams(slot: str) -> None:
    if _upstreams_port() != slot_port(slot):
        write_upstreams(slot_port(slot))


def finish_drain(state: dict | None = None, now: float | None = None,
                 force: bool = False) -> bool:
    """Stop the previous slot once its drain window has passed.

    Caller must hold the hop lock (ensure() does) or pass a fresh state.
    Returns True when the state changed.
    """
    now = time.time() if now is None else now
    state = state if state is not None else load_state(now=now)
    drain = state.get("drain") or {}
    slot = drain.get("slot")
    if slot not in SLOTS:
        if "drain" in state:
            state.pop("drain", None)
            return True
        return False
    if slot == active_slot(state):
        state.pop("drain", None)
        return True
    if not force and now < float(drain.get("until", 0) or 0):
        return False
    stop_masque(slot)
    state.pop("drain", None)
    return True


def finish_drain_locked(now: float | None = None) -> bool:
    """finish_drain for timers: takes the hop lock, skips when busy."""
    now = time.time() if now is None else now
    try:
        with _Lock(HOP_LOCK):
            state = load_state(now=now)
            if finish_drain(state, now=now):
                save_state(state, now=now)
                return True
    except _Busy:
        pass
    return False


def ensure(force: bool = False, now: float | None = None) -> dict:
    """Keep the active slot alive and healthy; new identity after repeated failures."""
    now = time.time() if now is None else now
    state = load_state(now=now)
    try:
        with _Lock(HOP_LOCK):
            slot = active_slot(state)
            port = slot_port(slot)
            finish_drain(state, now=now)
            # A slot that is neither active nor draining is a leftover
            # (crashed hop, container restart). It holds a port and memory.
            idle = other_slot(slot)
            if (state.get("drain") or {}).get("slot") != idle and masque_running(idle):
                stop_masque(idle)
            _sync_upstreams(slot)
            current = verify_egress_curl(port=port) if masque_running(slot) else {
                "ok": False, "warp": "", "ip": "", "error": "usque not running"}
            if current.get("ok") and not force:
                old = str(state.get("last_ip", ""))
                new = str(current.get("ip", ""))
                if old and new and canon_egress(old) != canon_egress(new):
                    bump_epoch(state)
                state["health"] = "healthy"
                state["last_ip"] = new
                state["repair_failures"] = 0
                state["last_error"] = ""
                state["provider_canon"]["masque"] = canon_egress(new)
                save_state(state, now=now)
                return {"ok": True, "action": "none", "egress": current}

            failures = int(state.get("repair_failures", 0) or 0) + 1
            state["repair_failures"] = failures
            state["last_repair_at"] = now
            # The front proxy holds new CONNECTs while health is degraded.
            # Publish the outage before usque is stopped so a repair is not
            # mistaken for a dead egress.
            state["health"] = "degraded"
            save_state(state, now=now)

            cfg = slot_config(slot)
            after = {"ok": False, "warp": "", "ip": "",
                     "error": current.get("error") or "usque not running"}
            # Step 1: same identity, fresh process.
            if os.path.isfile(cfg):
                stop_masque(slot)
                after = _start_and_wait(25, slot=slot)
                if after.get("ok"):
                    old = str(state.get("last_ip", ""))
                    new = str(after.get("ip", ""))
                    if old and new and canon_egress(old) != canon_egress(new):
                        bump_epoch(state)
                    state.update({"health": "healthy", "last_ip": new,
                                  "repair_failures": 0, "last_error": "",
                                  "active_provider": "masque"})
                    state["provider_canon"]["masque"] = canon_egress(new)
                    save_state(state, now=now)
                    return {"ok": True, "action": "restart", "egress": after}

            # Step 2: the tunnel or its registration is dead. New identity.
            # A missing config (first boot) cannot be fixed by a restart, so
            # get one immediately instead of waiting for a second failure.
            error_kind = ""
            if failures >= 2 or force or not os.path.isfile(cfg):
                staging = cfg + ".new"
                old_64 = masque_config_64(cfg)
                source = ""
                for attempt in range(1, 5):
                    source, error_kind, err = obtain_identity(staging, old_64, now=now)
                    if not source:
                        after = {"ok": False, "warp": "", "ip": "", "error": err}
                        if error_kind == "rate_limited":
                            break
                        continue
                    new_64 = masque_config_64(staging)
                    if new_64 and old_64 and new_64 == old_64 and attempt < 4:
                        source = ""
                        continue
                    try:
                        os.replace(staging, cfg)
                    except OSError as exc:
                        source = ""
                        after = {"ok": False, "warp": "", "ip": "",
                                 "error": f"installing config failed: {exc}"}
                        continue
                    break
                if source:
                    stop_masque(slot)
                    after = _start_and_wait(35, slot=slot)
                    if after.get("ok"):
                        new = str(after.get("ip", ""))
                        bump_epoch(state)
                        state.update({"health": "healthy", "last_ip": new,
                                      "repair_failures": 0, "last_error": "",
                                      "active_provider": "masque"})
                        state["provider_canon"]["masque"] = canon_egress(new)
                        save_state(state, now=now)
                        return {"ok": True, "action": "register",
                                "source": source, "egress": after}

            error = str(after.get("error", ""))[:300]
            state["health"] = "degraded"
            state["last_error"] = error
            save_state(state, now=now)
            return {"ok": False, "action": "failed", "egress": after,
                    "error": error, "error_kind": error_kind,
                    "repair_failures": failures}
    except _Busy as exc:
        # Another repair/hop owns the state file. Do not write a stale copy
        # here; the owner is about to publish the result.
        return {"ok": False, "action": "busy", "error": str(exc)}


def masque_hop(state: dict | None = None, back_at: float = 0.0,
               max_register_tries: int = 4,
               now: float | None = None,
               drain_s: int | None = None) -> dict:
    """Make-before-break hop to a fresh, verified, non-burnt egress.

    The new identity starts on the idle slot while the active slot keeps
    serving. Only a verified candidate is published (upstreams.json +
    epoch). A failed candidate is stopped; the serving slot is never
    touched, so a failed hop costs the user nothing.
    """
    now = time.time() if now is None else now
    drain_s = HOP_DRAIN_S if drain_s is None else max(0, int(drain_s))
    state = state if state is not None else load_state(now=now)
    try:
        lock = _Lock(HOP_LOCK)
        lock.__enter__()
    except _Busy as exc:
        return {"ok": False, "provider": "masque", "error": str(exc),
                "error_kind": "busy"}
    try:
        old_slot = active_slot(state)
        new_slot = other_slot(old_slot)
        old_port, new_port = slot_port(old_slot), slot_port(new_slot)
        old_64 = masque_config_64(slot_config(old_slot))
        before = (verify_egress_curl(port=old_port, timeout_s=8)
                  if masque_running(old_slot) else {})
        old_ip = str(before.get("ip", "")) or str(state.get("last_ip", ""))
        old_canon = canon_egress(old_ip)
        # The idle slot may still be draining the previous hop. A new hop
        # means that egress is gone for good; free its port now.
        stop_masque(new_slot)
        if (state.get("drain") or {}).get("slot") == new_slot:
            state.pop("drain", None)

        started = time.time()
        last_error, error_kind = "", ""
        used_spare = False
        attempts = 0
        for attempt in range(1, max_register_tries + 1):
            attempts = attempt
            new_cfg = slot_config(new_slot)
            source, kind, err = obtain_identity(new_cfg, old_64, now=now)
            if not source:
                last_error, error_kind = err, kind
                if kind == "rate_limited":
                    break
                continue
            used_spare = used_spare or source == "spare"
            new_64 = masque_config_64(new_cfg)
            if new_64 and old_64 and new_64 == old_64 and attempt < max_register_tries:
                last_error, error_kind = (
                    f"same device /64 ({new_64}); trying another identity",
                    "same_64")
                continue
            after = _start_and_wait(35, slot=new_slot)
            new_ip = str(after.get("ip", ""))
            new_canon = canon_egress(new_ip)
            target = (verify_target_curl(port=new_port) if after.get("ok")
                      else {"ok": False, "error": "tunnel not up"})
            if (after.get("ok") and after.get("warp") in ("on", "plus")
                    and target.get("ok")
                    and new_ip and (not old_canon or new_canon != old_canon)
                    and not is_burnt(state, new_ip, now)):
                write_upstreams(new_port)
                if old_canon:
                    mark_burnt(state, old_canon, until=back_at or None, now=now)
                state["active_slot"] = new_slot
                state["active_provider"] = "masque"
                state["health"] = "healthy"
                state["last_ip"] = new_ip
                state["last_error"] = ""
                state["repair_failures"] = 0
                state["provider_canon"]["masque"] = new_canon
                if drain_s > 0 and masque_running(old_slot):
                    state["drain"] = {"slot": old_slot, "until": now + drain_s}
                else:
                    stop_masque(old_slot)
                    state.pop("drain", None)
                    drain_s = 0
                bump_epoch(state)
                save_state(state, now=now)
                return {"ok": True, "provider": "masque",
                        "old_ip": old_ip, "new_ip": new_ip,
                        "old_prefix": old_canon, "new_prefix": new_canon,
                        "error": "", "error_kind": "", "attempts": attempt,
                        "used_spare": used_spare, "slot": new_slot,
                        "drain_s": drain_s,
                        "switch_ms": int((time.time() - started) * 1000),
                        "device_64_old": old_64,
                        "device_64_new": new_64}
            stop_masque(new_slot)
            last_error = (
                f"new egress did not pass verification "
                f"(warp={after.get('warp')!r} ip={new_ip!r} "
                f"tunnel={after.get('error') or 'ok'} "
                f"target={target.get('error') or 'ok'} "
                f"burnt={is_burnt(state, new_ip, now)})")
            error_kind = "verify"
        # The serving slot was never touched; only record why the hop failed.
        state["last_error"] = (last_error or "MASQUE hop failed")[:300]
        save_state(state, now=now)
        return {"ok": False, "provider": "masque", "old_ip": old_ip,
                "new_ip": "", "error": last_error or "MASQUE hop failed",
                "error_kind": error_kind or "other", "attempts": attempts,
                "used_spare": used_spare,
                "register_backoff_s": register_backoff_left(now)}
    finally:
        lock.__exit__(None, None, None)


# ---------------------------------------------------------------------------
# CLI
# ---------------------------------------------------------------------------


def _cli_write_upstreams(args: list[str]) -> int:
    port = int(args[0]) if args and args[0].isdigit() else None
    print(json.dumps(write_upstreams(port)))
    return 0


def _cli_init_state(args: list[str]) -> int:
    health = args[0] if args else "degraded"
    print(json.dumps(init_state(health)))
    return 0


def _cli_recheck(args: list[str]) -> int:
    print(json.dumps(recheck_health()))
    return 0


def _cli_ensure(args: list[str]) -> int:
    force = "--force" in args
    result = ensure(force=force)
    print(json.dumps(result))
    return 0 if result.get("ok") else 1


def _cli_hop(args: list[str]) -> int:
    back_at = 0.0
    burnt: list[str] = []
    i = 0
    while i < len(args):
        if args[i] == "--back-at" and i + 1 < len(args):
            try:
                back_at = float(args[i + 1])
            except ValueError:
                back_at = 0.0
            i += 2
        elif args[i] == "--burnt" and i + 1 < len(args):
            burnt = [p for p in args[i + 1].split(",") if p]
            i += 2
        else:
            i += 1
    state = load_state()
    now = time.time()
    for item in burnt:
        mark_burnt(state, item, until=back_at or None, now=now)
    save_state(state, now=now)
    result = masque_hop(state=state, back_at=back_at, now=now)
    print(json.dumps(result))
    return 0 if result.get("ok") else 1


def _cli_status(args: list[str]) -> int:
    print(json.dumps(status()))
    return 0


def _cli_profile_64(args: list[str]) -> int:
    print(masque_config_64(args[0] if args else None))
    return 0


def main(argv: list[str] | None = None) -> int:
    argv = list(sys.argv[1:] if argv is None else argv)
    if not argv:
        print("pakai: egress.py write-upstreams|init-state|recheck-health|"
              "ensure|hop|status|profile-64 ...", file=sys.stderr)
        return 2
    cmd, args = argv[0], argv[1:]
    if cmd == "write-upstreams":
        return _cli_write_upstreams(args)
    if cmd == "init-state":
        return _cli_init_state(args)
    if cmd == "recheck-health":
        return _cli_recheck(args)
    if cmd == "ensure":
        return _cli_ensure(args)
    if cmd == "hop":
        return _cli_hop(args)
    if cmd == "status":
        return _cli_status(args)
    if cmd == "profile-64":
        return _cli_profile_64(args)
    print(f"unknown command: {cmd}", file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main())
