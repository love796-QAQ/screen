"""Validate the real ELF and image staging on Linux after agent/build.sh."""
import hashlib
from pathlib import Path
import subprocess
import tempfile
import unittest


AGENT = Path(__file__).resolve().parents[1]


class ImageTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.root = Path(self.temp.name)

    def tearDown(self):
        self.temp.cleanup()

    def stage(self):
        return subprocess.run(["sh", str(AGENT / "stage-image.sh"), str(self.root)],
                              text=True, capture_output=True)

    def test_image_has_binary_and_no_identity(self):
        for _ in range(2):
            result = self.stage()
            self.assertEqual(result.returncode, 0, result.stderr)
        source = (AGENT / "dist/canteen-agent-linux-amd64").read_bytes()
        staged = (self.root / "usr/local/bin/canteen-agent").read_bytes()
        self.assertEqual(hashlib.sha256(source).digest(), hashlib.sha256(staged).digest())
        self.assertEqual(staged[:6], b"\x7fELF\x02\x01")
        self.assertFalse((self.root / "var/lib/canteen-agent/agent.key").exists())
        unit = self.root / "etc/systemd/system/multi-user.target.wants/canteen-agent.service"
        self.assertEqual(str(unit.readlink()), "/etc/systemd/system/canteen-agent.service")

    def test_personalized_root_is_rejected_without_changes(self):
        path = self.root / "var/lib/canteen-agent/gateway-id"
        path.parent.mkdir(parents=True)
        path.write_text("gw-existing-test\n")
        self.assertNotEqual(self.stage().returncode, 0)
        self.assertEqual(path.read_text(), "gw-existing-test\n")
        self.assertFalse((self.root / "usr/local/bin/canteen-agent").exists())

    def test_configured_address_is_rejected(self):
        path = self.root / "home/screen/.config/canteen-agent/server-url"
        path.parent.mkdir(parents=True)
        path.write_text("http://test.invalid\n")
        self.assertNotEqual(self.stage().returncode, 0)
        self.assertEqual(path.read_text(), "http://test.invalid\n")


if __name__ == "__main__":
    unittest.main()
