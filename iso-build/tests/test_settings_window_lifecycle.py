"""GTK/Xvfb lifecycle coverage; it never calls NetworkManager."""
import importlib.util
import builtins
import os
from pathlib import Path
import stat
import subprocess
import tempfile
import textwrap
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

    def test_empty_url_save_clears_config_and_requests_restart(self):
        app = settings.SettingsApplication(); app.open("url")
        root, child = app.window, app.window.url_window
        original_open = builtins.open
        with tempfile.NamedTemporaryFile() as target, patch("builtins.open", lambda *args, **kwargs: original_open(target.name, *args[1:], **kwargs)), patch.object(root, "get_application", return_value=app):
            child.entry.set_text("   ")
            child.save(None)
            self.assertEqual(Path(target.name).read_text(), "\n")
        self.assertTrue(app.restart_browser)
        self.assertIsNone(app.window)
        self.assertFalse(child.get_visible())

    def test_url_editor_has_browser_maintenance_area_without_changing_home_menu(self):
        parent = settings.Settings(); parent.show_all(); parent.activate(None, "url")
        child = parent.url_window
        self.assertEqual(child.get_title(), "大屏设置")
        self.assertEqual(child.clear_cache_button.get_label(), "清理网页缓存并重新加载")
        def labels(widget):
            values = [widget.get_text()] if isinstance(widget, Gtk.Label) else []
            if isinstance(widget, Gtk.Container):
                for nested in widget.get_children(): values.extend(labels(nested))
            return values
        self.assertTrue(any("保留登录状态和网站本地配置" in text for text in labels(child)))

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

            command("python3", "#!/bin/sh\nif [ \"$1\" = /usr/local/bin/screen-settings-gtk.py ]; then printf 'gtk-exited\\n' >> \"$EVENT_LOG\"; exit 75; fi\nprintf 'pid-not-found\\n'\n")
            command("id", "#!/bin/sh\nprintf '1000\\n'\n")
            command("cache-helper", "#!/bin/sh\nprintf 'stop-browser\\n' >> \"$EVENT_LOG\"\n")
            launcher_copy = temporary_path / "screen-settings"
            launcher_copy.write_text(launcher.read_text(encoding="utf-8").replace(
                "/usr/local/bin/screen-kiosk-clear-cache", str(temporary_path / "cache-helper")), encoding="utf-8")
            launcher_copy.chmod(launcher_copy.stat().st_mode | stat.S_IXUSR)
            environment = os.environ.copy()
            environment.update({"PATH": str(temporary_path), "EVENT_LOG": str(log)})
            result = subprocess.run(["/bin/sh", str(launcher_copy)], env=environment, capture_output=True, text=True)
            events = log.read_text(encoding="utf-8").splitlines()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(events, ["gtk-exited", "stop-browser"])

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

    def test_production_main_exit_codes_and_wrapper_restart_order(self):
        """Run __main__ under real GTK; no network file or real pkill is used."""
        assets = Path(__file__).resolve().parents[1] / "assets"
        source = assets / "screen-settings-gtk.py"
        launcher_source = (assets / "screen-settings").read_text(encoding="utf-8")
        with tempfile.TemporaryDirectory() as temporary:
            temporary_path = Path(temporary)
            target, result, events = (temporary_path / name for name in ("kiosk-url", "result", "events"))
            runner = temporary_path / "real-main.py"
            runner.write_text(textwrap.dedent("""
                import atexit, builtins, os, runpy, sys
                from gi.repository import GLib, Gtk
                source, target, result, mode = sys.argv[1:]
                original_open = builtins.open
                def redirected(path, *args, **kwargs):
                    if path == '/var/lib/screen-kiosk/kiosk-url':
                        if mode == 'failure': raise OSError('test write failure')
                        return original_open(target, *args, **kwargs)
                    return original_open(path, *args, **kwargs)
                builtins.open = redirected
                def widgets(widget):
                    yield widget
                    if isinstance(widget, Gtk.Container):
                        for child in widget.get_children(): yield from widgets(child)
                def act():
                    windows = Gtk.Window.list_toplevels()
                    if mode in ('success', 'failure'):
                        for window in windows:
                            entries = [x for x in widgets(window) if isinstance(x, Gtk.Entry)]
                            saves = [x for x in widgets(window) if isinstance(x, Gtk.Button) and x.get_label() == '保存']
                            if entries and saves:
                                entries[0].set_text('https://example.test/screen')
                                saves[0].emit('clicked')
                                if mode == 'failure':
                                    GLib.timeout_add(150, lambda: (original_open(result, 'w').write(str(window.get_visible())), window.get_transient_for().destroy(), False)[-1])
                                return False
                    for window in windows: window.destroy()
                    return False
                GLib.timeout_add(1500 if mode == 'remote-primary' else 250, act)
                sys.argv = [source, 'url'] if mode != 'normal' else [source]
                runpy.run_path(source, run_name='__main__')
            """), encoding="utf-8")
            environment = os.environ.copy()
            environment["EVENT_LOG"] = str(events)
            for mode, expected in (("success", 75), ("normal", 0), ("failure", 0)):
                run = subprocess.run(["xvfb-run", "-a", "dbus-run-session", "--", "python3", str(runner), str(source), str(target), str(result), mode], env=environment, capture_output=True, text=True, timeout=12)
                self.assertEqual(run.returncode, expected, run.stderr)
            self.assertEqual(result.read_text(encoding="utf-8"), "True")
            remote_script = " ".join([
                "set -eu; Xvfb :97 -screen 0 1024x768x24 >/dev/null 2>&1 & x=$!;",
                "trap 'kill $p $x 2>/dev/null || true; wait $p 2>/dev/null || true; wait $x 2>/dev/null || true' EXIT;",
                "DISPLAY=:97 python3 " + str(runner) + " " + str(source) + " " + str(target) + " " + str(result) + " remote-primary & p=$!;",
                "sleep .5; DISPLAY=:97 python3 " + str(source) + " network; wait $p",
            ])
            run = subprocess.run(["dbus-run-session", "--", "bash", "-c", remote_script], env=environment, capture_output=True, text=True, timeout=12)
            self.assertEqual(run.returncode, 0, run.stderr)
            launcher = temporary_path / "screen-settings"
            fake_helper = temporary_path / "cache-helper"
            fake_helper.write_text("#!/bin/sh\nprintf 'stop-browser\\n' >> \"$EVENT_LOG\"\n", encoding="utf-8")
            fake_helper.chmod(fake_helper.stat().st_mode | stat.S_IXUSR)
            launcher.write_text(launcher_source.replace("/usr/local/bin/screen-settings-gtk.py", str(runner)).replace(
                "/usr/local/bin/screen-kiosk-clear-cache", str(fake_helper)), encoding="utf-8")
            launcher.chmod(launcher.stat().st_mode | stat.S_IXUSR)
            environment["PATH"] = str(temporary_path) + os.pathsep + environment["PATH"]
            run = subprocess.run(["xvfb-run", "-a", "dbus-run-session", "--", "/bin/sh", str(launcher), str(source), str(target), str(result), "success"], env=environment, capture_output=True, text=True, timeout=12)
            self.assertEqual(run.returncode, 0, run.stderr)
            self.assertEqual(events.read_text(encoding="utf-8").splitlines(), ["stop-browser"])


if __name__ == "__main__":
    unittest.main()
