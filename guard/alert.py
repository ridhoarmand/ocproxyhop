"""Optional Telegram alerts for the ocproxyhop guard.

Disabled unless TELEGRAM_BOT_TOKEN and TELEGRAM_CHAT_ID are set. Alerts are
edge-triggered per kind: a problem is reported once it has lasted
`after_s`, repeated at most every ALERT_COOLDOWN_S while it persists, and
followed by one recovery message. Sending never raises and never logs the
token.

Standard library only.
"""

from __future__ import annotations

import json
import os
import time
import urllib.parse
import urllib.request
from dataclasses import dataclass, field
from typing import Callable

TELEGRAM_API = "https://api.telegram.org"


def _env_int(name: str, default: int) -> int:
    try:
        return int(os.environ.get(name, "") or default)
    except ValueError:
        return default


def telegram_sender(token: str, chat_id: str, thread_id: str = "",
                    timeout: int = 10) -> Callable[[str], bool]:
    """Return send(text) -> bool posting to one chat (and forum topic)."""

    def send(text: str) -> bool:
        data = {"chat_id": chat_id, "text": text,
                "disable_web_page_preview": "true"}
        if thread_id:
            data["message_thread_id"] = thread_id
        req = urllib.request.Request(
            f"{TELEGRAM_API}/bot{token}/sendMessage",
            data=urllib.parse.urlencode(data).encode(), method="POST")
        try:
            opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
            with opener.open(req, timeout=timeout) as resp:
                body = json.loads(resp.read().decode("utf-8", "replace") or "{}")
                return bool(body.get("ok"))
        except Exception:
            return False

    return send


@dataclass
class _Track:
    since: float = 0.0
    sent_at: float = 0.0
    message: str = ""


@dataclass
class Alerter:
    send: Callable[[str], bool] | None = None
    cooldown_s: int = 1800
    prefix: str = "[ocproxyhop]"
    log: Callable[..., None] | None = None
    tracks: dict = field(default_factory=dict)

    @classmethod
    def from_env(cls, log: Callable[..., None] | None = None) -> "Alerter":
        token = os.environ.get("TELEGRAM_BOT_TOKEN", "").strip()
        chat = os.environ.get("TELEGRAM_CHAT_ID", "").strip()
        thread = os.environ.get("TELEGRAM_THREAD_ID", "").strip()
        send = telegram_sender(token, chat, thread) if token and chat else None
        return cls(send=send, cooldown_s=_env_int("ALERT_COOLDOWN_S", 1800),
                   log=log)

    @property
    def enabled(self) -> bool:
        return self.send is not None

    def _deliver(self, kind: str, text: str) -> bool:
        if not self.send:
            return False
        ok = False
        try:
            ok = bool(self.send(f"{self.prefix} {text}"))
        except Exception:
            ok = False
        if self.log:
            self.log("info" if ok else "warn", "alert_sent" if ok else "alert_failed",
                     kind=kind)
        return ok

    def update(self, kind: str, bad: bool, message: str = "",
               now: float | None = None, after_s: int = 0) -> str:
        """Feed the current condition. Returns "alert", "recovered" or ""."""
        now = time.time() if now is None else now
        track = self.tracks.get(kind)
        if not bad:
            if track is None:
                return ""
            self.tracks.pop(kind, None)
            if track.sent_at:
                lasted = int(now - track.since)
                self._deliver(kind, f"recovered: {kind} (lasted {_dur(lasted)})")
                return "recovered"
            return ""
        if track is None:
            track = _Track(since=now)
            self.tracks[kind] = track
        track.message = message
        if now - track.since < after_s:
            return ""
        if track.sent_at and now - track.sent_at < self.cooldown_s:
            return ""
        if not self.send:
            # Keep the edge so a recovery is not announced for an alert that
            # was never delivered.
            return ""
        lasted = int(now - track.since)
        suffix = f" (for {_dur(lasted)})" if lasted >= 60 else ""
        if self._deliver(kind, f"{message}{suffix}"):
            track.sent_at = now
            return "alert"
        return ""


def _dur(seconds: int) -> str:
    seconds = max(0, int(seconds))
    if seconds < 60:
        return f"{seconds}s"
    if seconds < 3600:
        return f"{seconds // 60}m"
    return f"{seconds // 3600}h{(seconds % 3600) // 60:02d}m"
