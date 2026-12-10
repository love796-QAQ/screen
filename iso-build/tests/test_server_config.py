"""Run on Linux: xvfb-run -a python3 -m unittest discover -s iso-build/tests."""
import importlib.util
import os
from pathlib import Path
import tempfile
import time
import unittest
from unittest.mock import patch


spec = importlib.util.spec_from_file_location(
    "screen_settings", Path(__file__).resolve().parents[1] / "assets/screen-settings-gtk.py")
settings = importlib.util.module_from_spec(spec)
spec.loader.exec_module(settings)


class ServerConfigTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.root = Path(self.temp.name)
        self.paths = patch.multiple(
            settings.ServerConfigWindow,
            CONFIG_DIR=str(self.root / "config"),
            CONFIG_FILE=str(self.root / "config/server-url"),
            AGENT_CONFIG_FILE=str(self.root / "config.json"),
            STATE_DIR=str(self.root))
        self.paths.start()
        self.window = settings.ServerConfigWindow()
        self.closed = False
        self.window.connect("destroy", lambda *_: setattr(self, "closed", True))

    def tearDown(self):
        if not self.closed:
            self.window.destroy()
        self.paths.stop()
        self.temp.cleanup()

    def ack(self, bound=False):
        (self.root / "connected").write_text("connected\n")
        if bound:
            (self.root / "bound").write_text("bound\n")

    def test_save_ip_port_waits_for_new_bound_ack(self):
        self.ack(bound=True)
        old_time = time.time() - 5
        os.utime(self.root / "connected", (old_time, old_time))
        self.window.entry.set_text("192.168.1.218:18080")
        with patch.object(settings.subprocess, "Popen") as start, \
             patch.object(settings, 'terminal_network_request', return_value={'url': 'http://192.168.1.218:18080'}) as api:
            start.return_value.poll.return_value = 0
            self.window.save(None)
        api.assert_called_once_with('address/validate', {'kind': 'server', 'url': '192.168.1.218:18080'}, timeout=3)
        self.assertEqual((self.root / "config/server-url").read_text(),
                         "http://192.168.1.218:18080\n")
        self.assertEqual(start.call_args.args[0],
                         ["systemctl", "--no-block", "restart", "canteen-agent.service"])
        self.assertTrue(self.window.check_save_result())
        self.assertFalse(self.closed)
        (self.root / "bound").unlink()
        self.ack()
        self.assertTrue(self.window.check_save_result())
        self.assertIn("未绑定", self.window.status.get_text())
        self.ack(bound=True)
        self.assertFalse(self.window.check_save_result())
        self.assertTrue(self.closed)

    def test_stale_ack_is_offline(self):
        self.ack(bound=True)
        stale = time.time() - 70
        os.utime(self.root / "connected", (stale, stale))
        self.assertEqual(self.window.connection_state(), (False, False))

    def test_polling_does_not_close_without_save(self):
        self.ack(bound=True)
        self.assertTrue(self.window.check_save_result())
        self.assertFalse(self.closed)
        self.assertIn("已绑定", self.window.status.get_text())

    def test_invalid_address_does_not_start_service(self):
        for url in ("http://user:password@host", "http://host:70000", "ftp://host", "http://host/?token=x",
                    "http://host:", "192.168.1.218:", "http://[::1]:"):
            with self.subTest(url=url), patch.object(settings.subprocess, "Popen") as start, \
                 patch.object(settings, 'terminal_network_request', side_effect=RuntimeError('地址无效')):
                self.window.entry.set_text(url)
                self.window.save(None)
                start.assert_not_called()
                self.assertFalse((self.root / "config/server-url").exists())

    def test_clear_address_keeps_an_empty_override_and_stays_open(self):
        (self.root / "config.json").write_text('{"server":{"url":"https://ops.example.org"}}')
        self.ack(bound=True)
        old_time = time.time() - 5
        os.utime(self.root / "connected", (old_time, old_time))
        self.window.entry.set_text("  ")
        with patch.object(settings.subprocess, "Popen") as start, \
             patch.object(settings, "terminal_network_request", return_value={"url": ""}) as api:
            start.return_value.poll.return_value = 0
            self.window.save(None)
        api.assert_called_once_with("address/validate", {"kind": "server", "url": "  "}, timeout=3)
        start.assert_called_once()
        self.assertEqual((self.root / "config/server-url").read_text(), "\n")
        self.assertEqual(self.window.connection_state(), (False, False))
        self.assertTrue(self.window.check_save_result())
        self.assertFalse(self.closed)
        self.assertIn("未配置", self.window.status.get_text())
        reopened = settings.ServerConfigWindow()
        try:
            self.assertEqual(reopened.entry.get_text(), "")
            self.assertEqual(reopened.connection_state(), (False, False))
        finally:
            reopened.destroy()

    def test_clear_shows_failed_restart(self):
        with patch.object(settings.subprocess, "Popen") as start, \
             patch.object(settings, "terminal_network_request", return_value={"url": ""}):
            start.return_value.poll.return_value = 1
            self.window.save(None)
        self.assertTrue(self.window.check_save_result())
        self.assertIn("重启失败", self.window.action_status.get_text())
        self.assertIn("未配置", self.window.status.get_text())
        self.ack(bound=True)
        self.assertTrue(self.window.check_save_result())
        self.assertIn("已绑定", self.window.status.get_text())
        self.assertIn("重启失败", self.window.action_status.get_text())

    def test_cursor_goes_to_end_without_selection(self):
        address = "http://192.168.1.218:18080"
        with patch.object(settings.ServerConfigWindow, 'saved_address', return_value=address):
            reopened = settings.ServerConfigWindow()
        try:
            self.assertEqual(reopened.entry.get_position(), len(address))
            self.assertFalse(reopened.entry.get_selection_bounds())
        finally:
            reopened.destroy()


if __name__ == "__main__":
    unittest.main()
