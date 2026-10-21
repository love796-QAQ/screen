"""Validate the real ELF and image staging on Linux after agent/build.sh."""
import hashlib
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


AGENT = Path(__file__).resolve().parents[1]


class ImageTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.root = Path(self.temp.name)
        (self.root / "etc").mkdir()
        (self.root / "etc/passwd").write_text("screen:x:1000:1000::/home/screen:/bin/sh\n")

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
        self.assertEqual((self.root / 'usr/local/bin/screen-update').read_bytes(), (AGENT / 'dist/screen-update-linux-amd64').read_bytes())
        self.assertEqual((self.root / 'etc/screen-kiosk/update-public-key').read_bytes(), (AGENT / 'update-public-key').read_bytes())
        for name in ('screen-update.service', 'screen-update-recover.service', 'screen-update-check.service', 'screen-update-check.timer'):
            data = (self.root / 'etc/systemd/system' / name).read_bytes()
            self.assertNotIn(b'\r', data)
            self.assertFalse(data.startswith(b'\xef\xbb\xbf'))
        self.assertFalse((self.root / 'etc/systemd/system/multi-user.target.wants/screen-update.service').exists())

        unit = self.root / "etc/systemd/system/multi-user.target.wants/canteen-agent.service"
        self.assertEqual(str(unit.readlink()), "/etc/systemd/system/canteen-agent.service")
        rule = (self.root / 'etc/polkit-1/rules.d/49-screen-time.rules').read_text()
        self.assertEqual(rule, (AGENT / '49-screen-time.rules').read_text())
        self.assertIn('subject.user == "screen"', rule)
        self.assertNotIn('org.freedesktop.systemd1.manage-units', rule)

    def test_online_installer_includes_clock_permission(self):
        script = (AGENT / 'install-agent.sh').read_text()
        self.assertIn('install -m 0644 "$source_dir/49-screen-time.rules" /etc/polkit-1/rules.d/49-screen-time.rules', script)
        self.assertIn("sed -i 's/\\r$//' /etc/polkit-1/rules.d/49-screen-time.rules", script)

    def test_live_build_includes_do_not_require_a_created_user(self):
        (self.root / 'etc/passwd').unlink()
        result = subprocess.run(['sh', str(AGENT / 'stage-image.sh'), str(self.root), 'includes'], text=True, capture_output=True)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue((self.root / 'usr/local/lib/screen-maintenance.py').exists())

    def test_real_rootfs_still_requires_the_screen_user(self):
        (self.root / 'etc/passwd').unlink()
        self.assertNotEqual(self.stage().returncode, 0)

    def test_wrong_terminal_binary_is_rejected_before_staging(self):
        bad = self.root / 'terminal.exe'
        bad.write_bytes(b'MZ' + bytes(40))
        result = subprocess.run(['sh', str(AGENT / 'stage-image.sh'), str(self.root)],
                                env={**os.environ, 'SCREEN_TERMINAL_CONTROL_BINARY': str(bad)},
                                capture_output=True, text=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('Linux amd64 ELF', result.stderr)
        self.assertFalse((self.root / 'usr/local/bin/canteen-agent').exists())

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
