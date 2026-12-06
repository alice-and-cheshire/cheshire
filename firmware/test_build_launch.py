# Tests of build_launch.py: python3 -m unittest firmware/test_build_launch.py
import json
import os
import sys
import tempfile
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import build_launch  # noqa: E402

STOCK = {"nodes": [{"name": "main", "root": ".", "tasks": [
    {"name": "access", "path": "/x"}, {"name": "maind", "path": "/y"}]}]}


class BuildLaunchTest(unittest.TestCase):
    def setUp(self):
        fd, self.stock = tempfile.mkstemp(suffix=".json")
        with os.fdopen(fd, "w") as f:
            json.dump(STOCK, f)

    def tearDown(self):
        os.remove(self.stock)

    def tasks(self, text):
        return json.loads(text)["nodes"][0]["tasks"]

    def test_legacy_two_args_use_default_stock(self):
        # HUB TOKEN used to fail with IndexError, and HUB TOKEN STOCK opened the token as the stock file
        orig = build_launch.STOCK
        build_launch.STOCK = self.stock
        try:
            out = build_launch.build("https://hub", token="tok", device="STATION-1", keep_names=("access",))
        finally:
            build_launch.STOCK = orig
        t = self.tasks(out)
        self.assertEqual([x["name"] for x in t], ["access", "cheshired"])
        self.assertIn("tok", t[1]["arg"])

    def test_main_legacy_with_stock(self):
        self.assertEqual(build_launch.main(["--device", "STATION-1", "--keep", "access", "https://hub", "tok", self.stock]), 0)

    def test_token_file_keeps_token_out(self):
        out = build_launch.build("https://hub", self.stock, token_file="/data/cheshire/identity/token", device="STATION-1",
                                 keep_names=("access",))
        c = self.tasks(out)[1]
        self.assertIn("-token-file", c["arg"])
        self.assertNotIn("-token", c["arg"])
        self.assertIn("CHESHIRE_TOKEN_FILE=/data/cheshire/identity/token", c["envs"])

    def test_needs_exactly_one_token_source(self):
        with self.assertRaises(ValueError):
            build_launch.build("https://hub", self.stock, device="STATION-1", keep_names=("access",))
        with self.assertRaises(ValueError):
            build_launch.build("https://hub", self.stock, token="a", token_file="/b", device="STATION-1", keep_names=("access",))

    def test_needs_device(self):
        with self.assertRaises(ValueError):
            build_launch.build("https://hub", self.stock, token="tok", keep_names=("access",))
        with self.assertRaises(SystemExit):
            build_launch.main(["--keep", "access", "https://hub", "tok", self.stock])

    def test_needs_keep(self):
        # without an access task the station is a brick after a reboot: there is no default
        with self.assertRaises(ValueError):
            build_launch.build("https://hub", self.stock, token="tok", device="STATION-1")
        with self.assertRaises(SystemExit):
            build_launch.main(["--device", "STATION-1", "https://hub", "tok", self.stock])

    def test_keep_other_task(self):
        out = build_launch.build("https://hub", self.stock, token="tok", device="STATION-1", keep_names=("maind",))
        self.assertEqual([x["name"] for x in self.tasks(out)], ["maind", "cheshired"])
        with self.assertRaises(AssertionError):
            build_launch.build("https://hub", self.stock, token="tok", device="STATION-1", keep_names=("sshd",))

    def test_check(self):
        self.assertIn("access", build_launch.check(self.stock))
        self.assertEqual(build_launch.main(["check", "--keep", "access", self.stock]), 0)
        with self.assertRaises(AssertionError):
            build_launch.main(["check", "--keep", "sshd", self.stock])


if __name__ == "__main__":
    unittest.main()
