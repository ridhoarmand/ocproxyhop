"""Guard: login backoff, rate-limited hops, hop_result details, alerts.

No Docker, no network: http_request and the Telegram sender are faked.
"""

import os
import sys
import tempfile
import unittest

sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", "guard"))

import guard  # noqa: E402
from alert import Alerter  # noqa: E402


class Clock:
    def __init__(self, now=1796148000.0):
        self.now = now

    def __call__(self):
        return self.now


class TestLoginBackoff(unittest.TestCase):
    def setUp(self):
        self.calls = []
        self.replies = []
        self.old = guard.http_request

        def fake(method, url, **kw):
            self.calls.append(url)
            return self.replies.pop(0) if self.replies else (500, "", {})
        guard.http_request = fake
        self.clock = Clock()
        self.admin = guard.RouterAdmin(
            guard.Config(router_password="pw"), clock=self.clock)

    def tearDown(self):
        guard.http_request = self.old

    def test_failed_login_backs_off_and_records_detail(self):
        self.replies = [(401, '{"error":"Invalid password"}', {})]
        self.assertFalse(self.admin.login())
        d = self.admin.login_detail()
        self.assertEqual((d["http_status"], d["error"]), (401, "Invalid password"))
        self.assertEqual(d["retry_in_s"], 31)
        # Inside the backoff: no request at all.
        self.clock.now += 10
        self.assertFalse(self.admin.login())
        self.assertTrue(self.admin.login_skipped)
        self.assertEqual(len(self.calls), 1)

    def test_backoff_escalates_and_honors_retry_after(self):
        self.replies = [(401, "{}", {}), (429, '{"retryAfter": 600}', {})]
        self.admin.login()
        self.clock.now += 31
        self.admin.login()
        self.assertEqual(self.admin.login_wait_s(), 601)

    def test_success_resets(self):
        self.replies = [(401, "{}", {}),
                        (200, '{"success": true}', {"set-cookie": "auth_token=x; Path=/"})]
        self.admin.login()
        self.clock.now += 31
        self.assertTrue(self.admin.login())
        self.assertEqual((self.admin.login_failures, self.admin.failing_since), (0, 0.0))
        self.assertEqual(self.admin.cookie, "auth_token=x")

    def test_password_never_in_error(self):
        self.replies = [(0, "", {})]
        self.admin.login()
        self.assertEqual(self.admin.last_login_error, "network error")
        self.assertNotIn("pw", str(self.admin.login_detail()))


class TestRateLimitedHop(unittest.TestCase):
    def test_rate_limited_hop_is_not_a_failed_hop(self):
        cfg = guard.Config()
        st = guard.HopState()
        now = 1796148000.0
        guard.record_hop_result(st, False, now, result={
            "error_kind": "rate_limited", "register_backoff_s": 900})
        self.assertEqual(st.failed_hops, 0)
        self.assertEqual(st.hop_blocked_until, now + 900)
        allowed, reason = guard.decide_hop("limit", st, cfg, now + 200)
        self.assertFalse(allowed)
        self.assertIn("rate limited", reason)
        allowed, _ = guard.decide_hop("limit", st, cfg, now + 901)
        self.assertTrue(allowed)

    def test_busy_hop_is_not_a_failure(self):
        st = guard.HopState()
        guard.record_hop_result(st, False, 1.0, result={"error_kind": "busy"})
        self.assertEqual((st.failed_hops, st.hop_blocked_until), (0, 0.0))

    def test_other_failure_still_counts(self):
        st = guard.HopState()
        guard.record_hop_result(st, False, 1.0, result={"error_kind": "verify"})
        self.assertEqual(st.failed_hops, 1)

    def test_success_clears_block(self):
        st = guard.HopState(hop_blocked_until=99.0)
        guard.record_hop_result(st, True, 50.0, result={})
        self.assertEqual(st.hop_blocked_until, 0.0)

    def test_blocked_until_persists(self):
        st = guard.HopState(hop_blocked_until=123.0)
        self.assertEqual(guard.HopState.from_dict(st.to_dict()).hop_blocked_until, 123.0)

    def test_hop_result_details(self):
        d = guard.hop_result_details({
            "ok": False, "error": "x" * 400, "error_kind": "verify",
            "attempts": 4, "used_spare": False, "new_ip": ""})
        self.assertEqual(d["error_kind"], "verify")
        self.assertEqual(len(d["error"]), 300)
        self.assertEqual(d["attempts"], 4)
        self.assertNotIn("new_ip", d)
        self.assertEqual(guard.hop_result_details({"raw": "bad gateway"})["error"],
                         "bad gateway")


class TestAlerter(unittest.TestCase):
    def setUp(self):
        self.sent = []
        self.alerter = Alerter(send=lambda t: self.sent.append(t) or True,
                               cooldown_s=1800)

    def test_threshold_cooldown_and_recovery(self):
        a = self.alerter
        self.assertEqual(a.update("blind", True, "blind", now=0, after_s=900), "")
        self.assertEqual(a.update("blind", True, "blind", now=899, after_s=900), "")
        self.assertEqual(a.update("blind", True, "blind", now=900, after_s=900), "alert")
        self.assertIn("(for 15m)", self.sent[-1])
        self.assertEqual(a.update("blind", True, "blind", now=1000, after_s=900), "")
        self.assertEqual(a.update("blind", True, "blind", now=2700, after_s=900), "alert")
        self.assertEqual(a.update("blind", False, now=3000), "recovered")
        self.assertIn("recovered: blind", self.sent[-1])
        self.assertEqual(len(self.sent), 3)

    def test_short_glitch_is_silent(self):
        a = self.alerter
        a.update("egress", True, "down", now=0, after_s=300)
        self.assertEqual(a.update("egress", False, now=100), "")
        self.assertEqual(self.sent, [])

    def test_disabled_without_token(self):
        old = dict(os.environ)
        try:
            os.environ.pop("TELEGRAM_BOT_TOKEN", None)
            os.environ["TELEGRAM_CHAT_ID"] = "-100"
            self.assertFalse(Alerter.from_env().enabled)
        finally:
            os.environ.clear()
            os.environ.update(old)

    def test_sender_failure_is_retried_next_time(self):
        a = Alerter(send=lambda t: False, cooldown_s=1800)
        self.assertEqual(a.update("x", True, "m", now=0), "")
        a.send = lambda t: self.sent.append(t) or True
        self.assertEqual(a.update("x", True, "m", now=1), "alert")


class TestUpdateAlerts(unittest.TestCase):
    def test_conditions_map_to_kinds(self):
        sent = []
        alerter = Alerter(send=lambda t: sent.append(t) or True)
        cfg = guard.Config(alert_blind_after_s=0, alert_egress_after_s=0,
                           state_file=os.path.join(tempfile.mkdtemp(), "s.json"))
        admin = guard.RouterAdmin(cfg, clock=Clock())
        admin.failing_since = 1.0
        admin.last_login_status = 429
        admin.last_login_error = "Too many failed attempts"
        st = guard.HopState(failed_hops=cfg.max_failed_hops,
                            hop_blocked_until=2e9)
        guard.update_alerts(alerter, cfg, st, admin, router_ok=True,
                            auth_streak=2, now=1e9, egress_ok=False)
        kinds = set(alerter.tracks)
        self.assertEqual(kinds, {"guard_blind", "egress_down", "hop_gave_up",
                                 "register_rate_limited", "probe_auth"})
        self.assertTrue(any("http=429" in t for t in sent))


if __name__ == "__main__":
    unittest.main()


class TestHuntContinuation(unittest.TestCase):
    """Reproduces 2026-12-14: smoke hop, new egress also spent, cooldown
    "0s left", and a spent daily budget stalled the hunt until 00:00 UTC."""

    LIMIT = ("limit", 429, "FreeUsageLimitError", 0, "oc/x-free", False, 0.0)
    OK = ("ok", 200, "{}", 0, "oc/x-free", False, 0.0)

    def run_cycle(self, probes, trigger, state, cfg, now):
        events, hops = [], []
        queue = list(probes)

        def fake_hop(_cfg, payload=None):
            hops.append(payload)
            n = len(hops)
            return True, {"ok": True, "old_ip": f"2a09:bac5:{n}::1",
                          "new_ip": f"2a09:bac5:{n + 1}::1"}

        orig = (guard.probe_with_fallback, guard.request_hop,
                guard.fetch_free_models, guard.log)
        guard.probe_with_fallback = lambda *a, **k: queue.pop(0)
        guard.request_hop = fake_hop
        guard.fetch_free_models = lambda _cfg: []
        guard.log = lambda _l, event, **kw: events.append((event, kw))
        try:
            res = guard.probe_cycle(cfg, state, now=now, trigger=trigger)
        finally:
            (guard.probe_with_fallback, guard.request_hop,
             guard.fetch_free_models, guard.log) = orig
        return res, [e for e, _ in events], hops

    def cfg(self):
        return guard.Config(probe_model="oc/x-free", probe_daily_budget=40,
                            state_file=os.path.join(tempfile.mkdtemp(), "s.json"))

    def test_short_cooldown_is_waited_out_inside_the_cycle(self):
        cfg, now = self.cfg(), 1_764_547_200.0
        # A hop just succeeded 4 s ago (hunting): the hunt gap is 12 s.
        state = guard.HopState(last_hop_at=now - 4, last_ok_hop_at=now - 4,
                               probes_today=40)
        res, names, hops = self.run_cycle([self.LIMIT, self.OK], "hunt", state, cfg, now)
        self.assertIn("hop_wait_cooldown", names)
        self.assertNotIn("hop_skipped", names)
        self.assertNotIn("probe_budget_exhausted", names)
        self.assertEqual(len(hops), 1)
        self.assertEqual(res["classification"], "ok")
        self.assertFalse(res["followup"])

    def test_deferred_hop_asks_for_budget_exempt_followup(self):
        cfg, now = self.cfg(), 1_764_547_200.0
        # A failed hop 10 s ago: backoff (180 s) is too long to wait inline.
        state = guard.HopState(last_hop_at=now - 10, last_failure_at=now - 10,
                               failed_hops=1)
        res, names, hops = self.run_cycle([self.LIMIT], "periodic", state, cfg, now)
        self.assertIn("hop_skipped", names)
        self.assertEqual(hops, [])
        self.assertTrue(res["followup"])
        # The follow-up runs even with the daily budget spent.
        state.probes_today = 99
        later = now + res["next_delay_s"]
        res2, names2, hops2 = self.run_cycle([self.LIMIT, self.OK], "hunt",
                                             state, cfg, later)
        self.assertNotIn("probe_budget_exhausted", names2)
        self.assertEqual(len(hops2), 1)

    def test_failed_hop_cap_does_not_loop(self):
        cfg, now = self.cfg(), 1_764_547_200.0
        state = guard.HopState(failed_hops=cfg.max_failed_hops)
        res, _names, _hops = self.run_cycle([self.LIMIT], "periodic", state, cfg, now)
        self.assertFalse(res["followup"])

    def test_rate_limited_block_schedules_after_block(self):
        cfg, now = self.cfg(), 1_764_547_200.0
        state = guard.HopState(hop_blocked_until=now + 600)
        res, _names, _hops = self.run_cycle([self.LIMIT], "periodic", state, cfg, now)
        self.assertTrue(res["followup"])
        self.assertGreaterEqual(res["next_delay_s"], 600)
