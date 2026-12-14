"""Unit tests for the WARP MASQUE-only egress core.

No Docker, no network: usque/curl are replaced with deterministic fakes.
"""

import json
import os
import sys
import tempfile
import time
import unittest

sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", "warp-proxy"))
import egress  # noqa: E402


def write_config(path, ipv6):
    os.makedirs(os.path.dirname(path) or ".", exist_ok=True)
    with open(path, "w", encoding="utf-8") as f:
        json.dump({"ipv6": ipv6, "ipv4": "172.16.0.2"}, f)


class MasqueBase(unittest.TestCase):
    """Fake usque: per-slot running flags, scripted start results."""

    OLD_64 = "2606:4700:110:82ea::"

    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        names = ("MASQUE_DIR", "EGRESS_STATE_FILE", "UPSTREAMS_FILE",
                 "HOP_LOCK", "register_masque", "stop_masque", "start_masque",
                 "_start_and_wait", "verify_egress_curl", "verify_target_curl",
                 "masque_running", "HOP_DRAIN_S", "SPARE_IDENTITIES")
        self.old = {n: getattr(egress, n) for n in names}
        egress.MASQUE_DIR = os.path.join(self.tmp, "masque")
        egress.EGRESS_STATE_FILE = os.path.join(self.tmp, "egress-state.json")
        egress.UPSTREAMS_FILE = os.path.join(self.tmp, "upstreams.json")
        egress.HOP_LOCK = os.path.join(self.tmp, "masque.lock")
        egress.HOP_DRAIN_S = 60
        write_config(egress.slot_config("a"), "2606:4700:110:82ea::1")
        egress.write_upstreams(egress.slot_port("a"))
        self.restarts = 0
        self.running = {"a": True, "b": False}
        self.stops = []

        def stop(slot=None):
            slot = slot or egress.active_slot()
            self.stops.append((slot, egress._read_json(
                egress.EGRESS_STATE_FILE).get("health")))
            self.running[slot] = False

        egress.stop_masque = stop
        egress.start_masque = lambda slot=None: True
        egress.masque_running = lambda slot=None: self.running[
            slot or egress.active_slot()]
        egress.verify_egress_curl = lambda *a, **kw: {
            "ok": True, "ip": "2606:4700:110:82ea::9", "warp": "on"}
        egress.verify_target_curl = lambda *a, **kw: {
            "ok": True, "error": ""}
        self.state = egress.load_state(now=time.time())

    def tearDown(self):
        for key, value in self.old.items():
            setattr(egress, key, value)

    def fake_register(self, ipv6):
        def register(path):
            write_config(path, ipv6)
            return True
        return register

    def fake_start(self, *results):
        queue = list(results)

        def start(timeout_s=30, slot=None):
            self.restarts += 1
            if queue:
                res = queue.pop(0)
                if res.get("ok"):
                    self.running[slot or egress.active_slot()] = True
                return res
            return {"ok": False, "ip": "", "warp": "", "error": "no result"}
        egress._start_and_wait = start
        return start

    def stops_of(self, slot):
        return [h for s, h in self.stops if s == slot]


class TestBuckets(unittest.TestCase):
    def test_ipv6_bucket_is_64(self):
        self.assertEqual(egress.canon_egress("2606:4700:110:1234:5678::1"),
                         "2606:4700:110:1234::")
        self.assertEqual(egress.canon_egress("2606:4700:110:1234::1"),
                         "2606:4700:110:1234::")
        self.assertEqual(egress.canon_egress("2606:4700::1"), "2606:4700::")

    def test_ipv4_bucket_is_exact(self):
        self.assertEqual(egress.canon_egress("104.28.1.2"), "104.28.1.2")
        self.assertEqual(egress.canon_egress(""), "")

    def test_next_reset_same_day_before_0105(self):
        # 2026-12-02T00:30:00Z -> 01:05Z the same day.
        now = 1796171400.0
        reset = egress.next_free_reset(now)
        self.assertEqual(reset - now, 2100)
        self.assertEqual(time.strftime("%Y-%m-%dT%H:%M:%SZ",
                                       time.gmtime(reset)),
                         "2026-12-02T01:05:00Z")

    def test_next_reset_after_0105_is_tomorrow(self):
        now = 1796178000.0  # 2026-12-02T03:00:00Z
        reset = egress.next_free_reset(now)
        self.assertEqual(time.strftime("%Y-%m-%dT%H:%M:%SZ",
                                       time.gmtime(reset)),
                         "2026-12-03T01:05:00Z")

    def test_burnt_ttl_is_clamped(self):
        now = 1796148000.0
        state = {"burnt": {}}
        key = egress.mark_burnt(state, "2606:4700:110:1234::9", now=now)
        self.assertEqual(key, "2606:4700:110:1234::")
        self.assertEqual(state["burnt"][key], egress.next_free_reset(now))
        # A bogus far-future back_at cannot pin the bucket for days.
        egress.mark_burnt(state, "198.51.100.7", until=now + 10 * 86400,
                          now=now)
        self.assertEqual(state["burnt"]["198.51.100.7"],
                         egress.next_free_reset(now))


class TestConfigAndArgs(unittest.TestCase):
    def test_masque_config_64(self):
        tmp = tempfile.mkdtemp()
        path = os.path.join(tmp, "config.json")
        write_config(path, "2606:4700:110:82ea::1")
        self.assertEqual(egress.masque_config_64(path),
                         "2606:4700:110:82ea::")
        self.assertEqual(egress.masque_config_64(
            os.path.join(tmp, "missing.json")), "")

    def test_upstream_proxy_forces_http2_and_shim(self):
        old = dict(os.environ)
        try:
            os.environ["MASQUE_UPSTREAM_PROXY"] = "http://proxy:3128"
            os.environ.pop("MASQUE_HTTP2", None)
            self.assertIn("--http2", egress.masque_args("a"))
            self.assertEqual(egress.masque_env()["HTTPS_PROXY"],
                             "http://127.0.0.1:18081")
        finally:
            os.environ.clear()
            os.environ.update(old)

    def test_no_upstream_clears_proxy_env(self):
        old = dict(os.environ)
        try:
            os.environ.pop("MASQUE_UPSTREAM_PROXY", None)
            os.environ.pop("MASQUE_HTTP2", None)
            os.environ["HTTPS_PROXY"] = "http://proxy:3128"
            self.assertNotIn("--http2", egress.masque_args("a"))
            self.assertNotIn("HTTPS_PROXY", egress.masque_env())
        finally:
            os.environ.clear()
            os.environ.update(old)

    def test_register_clears_existing_config_first(self):
        # usque register asks "overwrite? y/n" when the config exists. A
        # retry must start clean instead of failing on that prompt.
        path = os.path.join(tempfile.mkdtemp(), "staging.json")
        write_config(path, "2606:4700:110:1111::1")
        seen = {}
        old_run = egress.subprocess.run

        class Result:
            returncode = 0
            stderr = ""
            stdout = ""

        def fake_run(args, **_kwargs):
            seen["existed"] = os.path.isfile(path)
            write_config(path, "2606:4700:110:2222::1")
            return Result()

        egress.subprocess.run = fake_run
        old_dir = egress.MASQUE_DIR
        egress.MASQUE_DIR = os.path.dirname(path)
        try:
            self.assertTrue(egress.register_masque(path))
        finally:
            egress.subprocess.run = old_run
            egress.MASQUE_DIR = old_dir
        self.assertFalse(seen["existed"])
        self.assertEqual(egress.masque_config_64(path),
                         "2606:4700:110:2222::")

    def test_write_upstreams_has_one_masque_socks(self):
        old_path = egress.UPSTREAMS_FILE
        egress.UPSTREAMS_FILE = os.path.join(tempfile.mkdtemp(),
                                             "upstreams.json")
        try:
            egress.write_upstreams(40000)
            with open(egress.UPSTREAMS_FILE, encoding="utf-8") as f:
                doc = json.load(f)
        finally:
            egress.UPSTREAMS_FILE = old_path
        self.assertEqual(doc["mode"], "masque")
        ups = doc["providers"]["masque"]["upstreams"]
        self.assertEqual(len(ups), 1)
        self.assertEqual((ups[0]["kind"], ups[0]["host"], ups[0]["port"],
                          ups[0]["label"]),
                         ("socks5", "127.0.0.1", 40000, "masque-1"))


class TestMasqueHop(MasqueBase):
    NEW = {"ok": True, "ip": "2606:4700:110:8173::9", "warp": "on"}

    def test_hop_is_make_before_break(self):
        egress.init_state("healthy")
        egress.register_masque = self.fake_register("2606:4700:110:8173::1")
        self.fake_start(dict(self.NEW))
        res = egress.masque_hop(self.state, now=1796148000.0)
        self.assertTrue(res["ok"], res)
        self.assertEqual(res["slot"], "b")
        self.assertEqual(res["new_prefix"], "2606:4700:110:8173::")
        # The serving slot is never stopped during the hop; it drains.
        self.assertEqual(self.stops_of("a"), [])
        st = egress.load_state()
        self.assertEqual(st["active_slot"], "b")
        self.assertEqual(st["health"], "healthy")
        self.assertEqual(st["drain"]["slot"], "a")
        self.assertEqual(egress._upstreams_port(), egress.slot_port("b"))
        self.assertEqual(egress.masque_config_64(), "2606:4700:110:8173::")
        self.assertTrue(egress.is_burnt(self.state, "2606:4700:110:82ea::1",
                                        now=1796148000.0))

    def test_hop_without_drain_stops_old_slot(self):
        egress.register_masque = self.fake_register("2606:4700:110:8173::1")
        self.fake_start(dict(self.NEW))
        res = egress.masque_hop(self.state, drain_s=0)
        self.assertTrue(res["ok"], res)
        self.assertEqual(len(self.stops_of("a")), 1)
        self.assertNotIn("drain", egress.load_state())

    def test_hop_prefers_spare_identity(self):
        os.makedirs(egress._spare_dir(), exist_ok=True)
        write_config(os.path.join(egress._spare_dir(), "spare-1.json"),
                     "2606:4700:110:8173::1")
        egress.register_masque = lambda _p: self.fail("must not register")
        self.fake_start(dict(self.NEW))
        res = egress.masque_hop(self.state)
        self.assertTrue(res["ok"], res)
        self.assertTrue(res["used_spare"])
        self.assertEqual(egress.spare_count(), 0)

    def test_failed_hop_never_touches_serving_slot(self):
        egress.init_state("healthy")
        self.state = egress.load_state()
        egress.register_masque = self.fake_register("2606:4700:110:8173::1")
        egress.verify_target_curl = lambda *a, **kw: {
            "ok": False, "error": "CONNECT failed"}
        self.fake_start(*[dict(self.NEW)] * 4)
        res = egress.masque_hop(self.state, now=1796148000.0)
        self.assertFalse(res["ok"])
        self.assertEqual(res["error_kind"], "verify")
        self.assertIn("CONNECT failed", res.get("error", ""))
        self.assertEqual(self.stops_of("a"), [])
        st = egress.load_state()
        self.assertEqual((st["active_slot"], st["health"]), ("a", "healthy"))
        self.assertEqual(egress._upstreams_port(), egress.slot_port("a"))
        self.assertFalse(egress.is_burnt(
            st, "2606:4700:110:82ea::1", now=1796148000.0))

    def test_hop_same_64_tries_another_identity(self):
        calls = []

        def register(path):
            calls.append(1)
            write_config(path, "2606:4700:110:82ea::5" if len(calls) == 1
                         else "2606:4700:110:9000::5")
            return True
        egress.register_masque = register
        self.fake_start({"ok": True, "ip": "2606:4700:110:9000::9",
                         "warp": "on"})
        res = egress.masque_hop(self.state)
        self.assertTrue(res["ok"], res)
        self.assertEqual(len(calls), 2)

    def test_hop_rejects_burnt_candidate(self):
        now = time.time()
        egress.mark_burnt(self.state, "2606:4700:110:8173::9", now=now)
        egress.register_masque = self.fake_register("2606:4700:110:8173::1")
        self.fake_start(*[dict(self.NEW)] * 4)
        res = egress.masque_hop(self.state, now=now)
        self.assertFalse(res["ok"])
        self.assertEqual(egress.active_slot(), "a")
        self.assertEqual(egress.masque_config_64(), self.OLD_64)

    def test_rate_limited_registration_stops_and_backs_off(self):
        old_run = egress.subprocess.run

        class Result:
            returncode = 1
            stdout = ""
            stderr = ("Failed to register: failed to parse error response: "
                      "invalid character 'e' looking for beginning of value")

        calls = []
        egress.register_masque = self.old["register_masque"]
        egress.subprocess.run = lambda *a, **kw: calls.append(1) or Result()
        try:
            res = egress.masque_hop(self.state)
        finally:
            egress.subprocess.run = old_run
        self.assertFalse(res["ok"])
        self.assertEqual(res["error_kind"], "rate_limited")
        self.assertEqual(len(calls), 1)  # no burst of registrations
        self.assertGreater(res["register_backoff_s"], 0)
        # While backing off, a hop does not call the API at all.
        egress.subprocess.run = lambda *a, **kw: self.fail("registered")
        try:
            res2 = egress.masque_hop(self.state)
        finally:
            egress.subprocess.run = old_run
        self.assertEqual(res2["error_kind"], "rate_limited")
        self.assertEqual(egress.active_slot(), "a")

    def test_backoff_escalates_and_resets(self):
        now = 1796148000.0
        st = egress.note_register_result(False, "rate_limited", "x", now=now)
        self.assertEqual(st["backoff_until"], now + 600)
        st = egress.note_register_result(False, "rate_limited", "x", now=now)
        self.assertEqual(st["backoff_until"], now + 1200)
        st = egress.note_register_result(True, "", "", now=now)
        self.assertEqual((st["level"], st["backoff_until"]), (0, 0.0))

    def test_classify_register_error(self):
        self.assertEqual(egress.classify_register_error(
            "invalid character 'e' looking for beginning"), "rate_limited")
        self.assertEqual(egress.classify_register_error(
            "dial tcp: i/o timeout"), "network")
        self.assertEqual(egress.classify_register_error("boom"), "other")

    def test_finish_drain_stops_old_slot_after_window(self):
        egress.register_masque = self.fake_register("2606:4700:110:8173::1")
        self.fake_start(dict(self.NEW))
        now = time.time()
        egress.masque_hop(self.state, now=now, drain_s=30)
        st = egress.load_state()
        self.assertFalse(egress.finish_drain(st, now=now + 10))
        self.assertTrue(egress.finish_drain(st, now=now + 31))
        self.assertEqual(len(self.stops_of("a")), 1)
        self.assertNotIn("drain", st)


class TestSpares(MasqueBase):
    def test_refill_respects_interval_and_cap(self):
        egress.SPARE_IDENTITIES = 2
        egress.register_masque = self.fake_register("2606:4700:110:7000::1")
        now = 1796148000.0
        self.assertEqual(egress.refill_spare(now=now)["action"], "added")
        self.assertEqual(egress.refill_spare(now=now + 10)["action"], "wait")
        self.assertEqual(egress.refill_spare(
            now=now + egress.SPARE_REFILL_MIN_S + 1)["action"], "added")
        self.assertEqual(egress.refill_spare(now=now + 9999)["action"], "none")
        self.assertEqual(egress.spare_count(), 2)

    def test_refill_waits_out_backoff(self):
        egress.SPARE_IDENTITIES = 1
        now = time.time()
        egress.note_register_result(False, "rate_limited", "x", now=now)
        egress.register_masque = lambda _p: self.fail("registered")
        self.assertEqual(egress.refill_spare(now=now + 5)["action"], "backoff")

    def test_stale_spare_is_discarded(self):
        os.makedirs(egress._spare_dir(), exist_ok=True)
        path = os.path.join(egress._spare_dir(), "spare-1.json")
        write_config(path, "2606:4700:110:7000::1")
        dest = os.path.join(self.tmp, "dest.json")
        self.assertFalse(egress.take_spare(
            dest, now=time.time() + egress.SPARE_MAX_AGE_S + 60))
        self.assertFalse(os.path.exists(path))


class TestLayout(MasqueBase):
    def test_legacy_config_moves_to_slot_a(self):
        import shutil
        shutil.rmtree(egress.slot_dir("a"))
        write_config(os.path.join(egress.MASQUE_DIR, "config.json"),
                     "2606:4700:110:5555::1")
        res = egress.init_state("degraded")
        self.assertTrue(res["migrated"])
        self.assertEqual(egress.masque_config_64(egress.slot_config("a")),
                         "2606:4700:110:5555::")

    def test_init_state_clears_stale_drain(self):
        self.state["drain"] = {"slot": "b", "until": time.time() + 99}
        egress.save_state(self.state)
        egress.init_state("degraded")
        self.assertNotIn("drain", egress.load_state())


class TestEnsure(MasqueBase):
    def test_status_probe_does_not_persist(self):
        # /status is read-only: a probe racing a hop must not roll state back.
        egress.init_state("healthy")
        egress.verify_egress_curl = lambda *a, **kw: {
            "ok": False, "warp": "", "ip": "", "error": "down"}
        res = egress.status()
        self.assertEqual(res["health"], "degraded")
        self.assertEqual(egress.load_state()["health"], "healthy")

    def test_healthy_tunnel_is_noop(self):
        res = egress.ensure()
        self.assertTrue(res["ok"])
        self.assertEqual(res["action"], "none")
        self.assertEqual(self.restarts, 0)

    def test_repair_publishes_degraded_before_stopping_usque(self):
        egress.init_state("healthy")
        self.fake_start({"ok": True, "ip": "2606:4700:110:82ea::9",
                         "warp": "on"})
        res = egress.ensure(force=True)
        self.assertTrue(res["ok"], res)
        self.assertEqual(self.stops_of("a"), ["degraded"])
        self.assertEqual(egress.load_state()["health"], "healthy")

    def test_dead_process_restarts_same_identity(self):
        self.running["a"] = False
        self.fake_start({"ok": True, "ip": "2606:4700:110:82ea::9",
                         "warp": "on"})
        res = egress.ensure()
        self.assertTrue(res["ok"], res)
        self.assertEqual(res["action"], "restart")
        self.assertEqual(self.restarts, 1)

    def test_second_failure_registers_new_identity(self):
        self.running["a"] = False
        self.state["repair_failures"] = 1
        egress.save_state(self.state)
        egress.register_masque = self.fake_register("2606:4700:110:9000::1")
        self.fake_start({"ok": False, "ip": "", "warp": "", "error": "down"},
                        {"ok": True, "ip": "2606:4700:110:9000::9",
                         "warp": "on"})
        res = egress.ensure()
        self.assertTrue(res["ok"], res)
        self.assertEqual(res["action"], "register")
        self.assertEqual(egress.masque_config_64(), "2606:4700:110:9000::")

    def test_failed_repair_reports_error(self):
        self.running["a"] = False
        self.fake_start({"ok": False, "ip": "", "warp": "",
                         "error": "usque exited during startup"})
        res = egress.ensure()
        self.assertFalse(res["ok"])
        self.assertEqual(res["error"], "usque exited during startup")

    def test_stray_idle_slot_is_stopped(self):
        self.running["b"] = True
        egress.ensure()
        self.assertEqual(len(self.stops_of("b")), 1)

    def test_upstreams_follow_active_slot(self):
        self.state["active_slot"] = "b"
        self.running["b"] = True
        egress.save_state(self.state)
        egress.ensure()
        self.assertEqual(egress._upstreams_port(), egress.slot_port("b"))


if __name__ == "__main__":
    unittest.main()
