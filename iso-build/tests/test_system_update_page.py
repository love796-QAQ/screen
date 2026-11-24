"""Isolated GTK tests for the system update route; never contact the update service."""
import importlib.util
from pathlib import Path
import unittest
from unittest.mock import patch

import gi
gi.require_version("Gtk", "3.0")
from gi.repository import Gtk

spec = importlib.util.spec_from_file_location(
    "screen_settings_update_test", Path(__file__).resolve().parents[1] / "assets/screen-settings-gtk.py")
settings = importlib.util.module_from_spec(spec)
spec.loader.exec_module(settings)


def run_idle(callback, *args):
    callback(*args)
    return 0


class SystemUpdatePageTests(unittest.TestCase):
    def setUp(self):
        self.owner = settings.Settings()
        self.owner.show_all()
        self.owner.activate(None, 'maintenance')
        self.maintenance = self.owner.active_page()
        with patch.object(settings.GLib, 'idle_add'):
            self.page = settings.SystemUpdatePage(self.maintenance)
            self.page.show_all()

    def tearDown(self):
        self.owner.destroy()
        for window in Gtk.Window.list_toplevels():
            window.destroy()

    def test_route_uses_single_window_and_fetches_status(self):
        self.assertIsInstance(self.page, Gtk.Box)
        self.assertNotIsInstance(self.page, Gtk.Window)
        self.assertEqual([w for w in Gtk.Window.list_toplevels() if w.get_visible()], [self.owner])
        def labels(widget):
            if isinstance(widget, Gtk.Label):
                yield widget.get_text()
            if isinstance(widget, Gtk.Container):
                for child in widget.get_children():
                    yield from labels(child)
        self.assertIn('系统更新', list(labels(self.maintenance)))
        with patch.object(settings.threading, 'Thread') as thread, patch.object(settings.GLib, 'idle_add'):
            self.page.request()
            thread.assert_called_once()
            with patch.object(settings, 'terminal_network_request', return_value={
                'status': 'idle', 'currentVersion': '1.0', 'available': False
            }) as request:
                # The worker runs in isolation and schedules its UI callback.
                thread.call_args.kwargs['target']()
                request.assert_called_once_with('updates', None)

    def test_no_update_disables_download_and_install(self):
        self.page.finished(None, {'status': 'idle', 'currentVersion': '1.0', 'available': False}, '')
        self.assertTrue(self.page.buttons['check'].get_sensitive())
        self.assertFalse(self.page.buttons['download'].get_sensitive())
        self.assertFalse(self.page.buttons['install'].get_sensitive())
        self.assertIn('尚未检查', self.page.available.get_text())
        self.assertIn('尚未检查', self.page.status.get_text())

    def test_busy_and_downloaded_states_gate_actions(self):
        self.page.finished('download', {'status': 'downloading', 'available': True, 'availableVersion': '2.0'}, '')
        self.assertFalse(self.page.buttons['check'].get_sensitive())
        self.assertFalse(self.page.buttons['download'].get_sensitive())
        self.assertTrue(self.page.buttons['cancel'].get_sensitive())
        self.page.finished('download', {'status': 'downloaded', 'available': True, 'availableVersion': '2.0', 'downloaded': True}, '')
        self.assertTrue(self.page.buttons['download'].get_sensitive() is False)
        self.assertTrue(self.page.buttons['install'].get_sensitive())
        self.page.confirm_install()
        confirm = self.owner.active_page()
        self.assertIsInstance(confirm, settings.SystemUpdateConfirmPage)
        self.assertNotIsInstance(confirm, Gtk.Window)
        self.page.finished(None, self.page.value, '读取失败')
        self.assertIn('暂无法确认', self.page.available.get_text())
        self.assertFalse(self.page.buttons['install'].get_sensitive())

    def test_failures_are_visible_and_never_start_install_implicitly(self):
        self.page.finished('check', {'status': 'failed', 'available': True, 'availableVersion': '2.0', 'message': '检查失败'}, '管理端暂不可用')
        self.assertIn('管理端暂不可用', self.page.status.get_text())
        self.assertFalse(self.page.buttons['install'].get_sensitive())
        self.page.finished('download', {'status': 'failed', 'available': True, 'availableVersion': '2.0'}, '')
        self.assertFalse(self.page.buttons['install'].get_sensitive())

    def test_local_install_requires_digest_and_binds_confirmation_to_package(self):
        state = {'status': 'downloaded', 'available': True, 'availableVersion': '2.0', 'downloaded': True, 'source': 'local'}
        self.page.finished(None, state, '')
        self.assertFalse(self.page.buttons['install'].get_sensitive())
        state = dict(state, packageSha256='a' * 64)
        self.page.finished(None, state, '')
        self.assertTrue(self.page.buttons['install'].get_sensitive())
        self.page.confirm_install()
        expected = self.owner.active_page().request
        self.page.finished(None, dict(state, packageSha256='b' * 64), '')
        with patch.object(settings.threading, 'Thread') as thread:
            self.page.install_confirmed(expected)
            thread.assert_not_called()
        self.assertIn('重新确认', self.page.status.get_text())
        self.page.finished(None, state, '')
        with patch.object(settings.threading, 'Thread') as thread, patch.object(settings.GLib, 'idle_add'), \
             patch.object(settings, 'terminal_network_request', return_value={}) as api:
            self.page.install_confirmed(expected)
            thread.call_args.kwargs['target']()
        api.assert_called_once_with('updates/install', {'version': '2.0', 'source': 'local', 'packageSha256': 'a' * 64})


if __name__ == '__main__':
    unittest.main()
