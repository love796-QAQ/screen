"""GTK/Xvfb lifecycle coverage; it never calls NetworkManager."""
import importlib.util
import builtins
import os
from pathlib import Path
import stat
import subprocess
import tempfile
import unittest
from unittest.mock import patch

from gi.repository import Gtk

spec = importlib.util.spec_from_file_location(
    "screen_settings", Path(__file__).resolve().parents[1] / "assets/screen-settings-gtk.py")
settings = importlib.util.module_from_spec(spec)
spec.loader.exec_module(settings)


class SettingsWindowLifecycleTests(unittest.TestCase):
    def tearDown(self):
        for window in Gtk.Window.list_toplevels():
            window.destroy()

    def test_repeated_network_card_reuses_one_child(self):
        parent = settings.Settings(); parent.show_all()
        parent.activate(None, "network")
        child = parent.network_window
        parent.activate(None, "network")
        self.assertIs(parent.network_window, child)
        self.assertFalse(parent.get_sensitive())
        child.destroy()
        self.assertTrue(parent.get_sensitive())

    def test_parent_destroy_closes_child_and_reopen_creates_fresh_child(self):
        parent = settings.Settings(); parent.show_all(); parent.activate(None, "network")
        child = parent.network_window
        parent.destroy()
        self.assertFalse(child.get_visible())
        replacement = settings.Settings(); replacement.show_all(); replacement.activate(None, "network")
        self.assertIsNot(replacement.network_window, child)

    def test_display_specific_application_id(self):
        with patch.dict(settings.os.environ, {"DISPLAY": ":0"}, clear=False):
            first = settings.SettingsApplication().get_application_id()
        with patch.dict(settings.os.environ, {"DISPLAY": ":1"}, clear=False):
            second = settings.SettingsApplication().get_application_id()
        self.assertNotEqual(first, second)

    def test_url_apply_closes_the_tree_and_only_requests_restart(self):
        app = settings.SettingsApplication(); app.open("url")
        root, child = app.window, app.window.url_window
        original_open = builtins.open
        with tempfile.NamedTemporaryFile() as target, patch("builtins.open", lambda *args, **kwargs: original_open(target.name, *args[1:], **kwargs)), patch.object(root, "get_application", return_value=app), patch.object(settings.subprocess, "run") as browser:
            child.entry.set_text("https://example.test/screen")
            child.save(None)
        self.assertTrue(app.restart_browser)
        self.assertIsNone(app.window)
        self.assertFalse(root.get_visible())
        self.assertFalse(child.get_visible())
        self.assertFalse(any(window.get_visible() for window in Gtk.Window.list_toplevels()))
        browser.assert_not_called()

    def test_successful_owner_run_requests_launcher_restart_after_return(self):

        class FakeApplication:
            restart_browser = True
            def run(self, _args):
                return 0

        with patch.object(settings, "SettingsApplication", return_value=FakeApplication()):
            self.assertEqual(settings.run(), 75)

    def test_failed_url_save_keeps_windows_and_does_not_request_restart(self):
        app = settings.SettingsApplication(); app.open("url")
        root, child = app.window, app.window.url_window
        child.entry.set_text("https://example.test/screen")
        with patch("builtins.open", side_effect=OSError("disk unavailable")):
            child.save(None)
        self.assertFalse(app.restart_browser)
        self.assertIs(app.window, root)
        self.assertTrue(root.get_visible())
        self.assertTrue(child.get_visible())
        self.assertIn("保存失败", child.error.get_text())

    def test_remote_application_return_does_not_request_restart(self):
        class FakeRemoteApplication:
            restart_browser = False
            def run(self, _args):
                return 0

        with patch.object(settings, "SettingsApplication", return_value=FakeRemoteApplication()):
            self.assertEqual(settings.run(), 0)

    def test_launcher_waits_for_gui_exit_before_browser_restart(self):
        launcher = Path(__file__).resolve().parents[1] / "assets" / "screen-settings"
        with tempfile.TemporaryDirectory() as temporary:
            temporary_path = Path(temporary)
            log = temporary_path / "events"

            def command(name, contents):
                path = temporary_path / name
                path.write_text(contents, encoding="utf-8")
                path.chmod(path.stat().st_mode | stat.S_IXUSR)

            command("python3", "#!/bin/sh\nprintf 'gtk-exited\\n' >> \"$EVENT_LOG\"\nexit 75\n")
            command("id", "#!/bin/sh\nprintf 'screen\\n'\n")
            command("timeout", "#!/bin/sh\nshift\nexec \"$@\"\n")
            command("pkill", "#!/bin/sh\nprintf 'browser-restarted\\n' >> \"$EVENT_LOG\"\n")
            environment = os.environ.copy()
            environment.update({"PATH": str(temporary_path), "EVENT_LOG": str(log)})
            result = subprocess.run(["/bin/sh", str(launcher)], env=environment, capture_output=True, text=True)
            events = log.read_text(encoding="utf-8").splitlines()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(events, ["gtk-exited", "browser-restarted"])

    def test_launcher_does_not_restart_for_normal_remote_exit(self):
        launcher = Path(__file__).resolve().parents[1] / "assets" / "screen-settings"
        with tempfile.TemporaryDirectory() as temporary:
            temporary_path = Path(temporary)
            log = temporary_path / "events"
            for name, contents in {
                "python3": "#!/bin/sh\nexit 0\n",
                "pkill": "#!/bin/sh\nprintf 'unexpected\\n' >> \"$EVENT_LOG\"\n",
            }.items():
                path = temporary_path / name
                path.write_text(contents, encoding="utf-8")
                path.chmod(path.stat().st_mode | stat.S_IXUSR)
            environment = os.environ.copy()
            environment.update({"PATH": str(temporary_path), "EVENT_LOG": str(log)})
            result = subprocess.run(["/bin/sh", str(launcher)], env=environment, capture_output=True, text=True)
            restarted = log.exists()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertFalse(restarted)

    def test_secondary_launchers_use_common_supervisor(self):
        assets = Path(__file__).resolve().parents[1] / "assets"
        self.assertIn("exec /usr/local/bin/screen-settings network", (assets / "open-network-settings").read_text(encoding="utf-8"))
        self.assertIn("exec /usr/local/bin/screen-settings url", (assets / "configure-display-url").read_text(encoding="utf-8"))


if __name__ == "__main__":
    unittest.main()
