"""Unit checks of the pip package's egress; sdk/egress/conformance runs the
whole artifact against the fakes (AGENT-24)."""
import os
import sys
import unittest
from types import SimpleNamespace

sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", "src"))

import urnetwork_egress as egress  # noqa: E402  (no native SDK is loaded)

KEY = "urn_testkeytestkeytestkeytestkeytestkeytestkeytestkeyAB"


class EgressTest(unittest.TestCase):
    def test_key_never_from_argv(self):
        for args in (["--key", "x"], ["--key=x"], ["-key=x"], [KEY], ["--country", "de", KEY]):
            with self.assertRaises(egress.UsageError, msg=args):
                egress.parse_config(args)
        egress.refuse_key_in_args(["--key-file", "/home/a/urn_key.txt"])

    def test_loopback(self):
        for a in ("127.0.0.1:1", "127.9.9.9:1", "localhost:1", "[::1]:1"):
            self.assertTrue(egress.is_loopback(a), a)
        for a in ("0.0.0.0:1", "[::]:1", "10.0.0.1:1", "example.com:1"):
            self.assertFalse(egress.is_loopback(a), a)

    def test_listen_needs_flag_and_password(self):
        def cfg(**kw):
            base = dict(http="127.0.0.1:8080", socks="127.0.0.1:1080", listen_any=False, password="")
            base.update(kw)
            return SimpleNamespace(**base)

        egress.check_listen(cfg())
        with self.assertRaisesRegex(egress.UsageError, "beyond localhost"):
            egress.check_listen(cfg(http="0.0.0.0:8080"))
        with self.assertRaisesRegex(egress.UsageError, "needs a password"):
            egress.check_listen(cfg(socks="[::]:1080", listen_any=True))
        with self.assertRaisesRegex(egress.UsageError, "--listen-any"):
            egress.check_listen(cfg(http="0.0.0.0:8080", password="pw"))
        egress.check_listen(cfg(http="0.0.0.0:8080", listen_any=True, password="pw"))
        with self.assertRaisesRegex(egress.UsageError, "both proxies are off"):
            egress.check_listen(cfg(http="", socks=""))

    def test_native_sdk_not_loaded(self):
        self.assertNotIn("urnetwork", sys.modules)


if __name__ == "__main__":
    unittest.main()
