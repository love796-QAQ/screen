"""GTK/Xvfb lifecycle coverage; it never calls NetworkManager."""
import importlib.util
import io
import builtins
import os
from pathlib import Path
import stat
import subprocess
import tempfile
import textwrap
import time
import unittest
from unittest.mock import patch

from gi.repository import Gtk

spec = importlib.util.spec_from_file_location(
    "screen_settings", Path(__file__).resolve().parents[1] / "assets/screen-settings-gtk.py")
settings = importlib.util.module_from_spec(spec)
spec.loader.exec_module(settings)


class SettingsWindowLifecycleTests(unittest.TestCase):
    def test_settings_icons_render_without_text_fallback(self):
        for name in settings.CARD_ICON_SVGS:
            with self.subTest(name=name):
                icon = settings.make_icon_widget(name, '#0066cc', '?')
                self.assertIsInstance(icon, Gtk.Image)
        fallback = settings.make_icon_widget('missing', '#0066cc', '?')
        self.assertEqual(fallback.get_text(), '?')

    def test_network_menu_refreshes_on_return_and_ignores_older_results(self):
        owner = settings.Settings()
        try:
            owner.activate(None, "network")
            menu = owner.active_page()
            first = menu._status_generation
            with patch.object(settings, "collect_network_status", return_value=({}, [])), \
                    patch.object(settings, "wifi_device", return_value=""), \
                    patch.object(settings, "terminal_network_request", return_value={}):
                results, address = menu.read_status()
            menu._apply_card_status(first, results, address)
            pill = menu._status_pills["wifi"]
            self.assertEqual(pill.get_text(), "未检测到网卡")
            child = settings.InfoWindow(menu, "测试", "test")
            child.show_all()
            owner.go_back()
            self.assertGreater(menu._status_generation, first)
            menu._apply_card_status(menu._status_generation, [("wifi", "已连接", "ok")], "192.0.2.7")
            menu._apply_card_status(first, results, address)
            self.assertEqual(pill.get_text(), "已连接")
            self.assertEqual(owner.header_ip_label.get_text(), "192.0.2.7")
        finally:
            owner.destroy()

    def test_network_status_excludes_tailscale_interface(self):
        commands = {
            ("ip", "-o", "-4", "addr", "show", "scope", "global"): (
                "2: eth0 inet 192.168.1.20/24 scope global eth0\n"
                "3: tailscale0 inet 100.64.0.2/32 scope global tailscale0\n"
            ),
            ("ip", "-4", "route", "show", "default"): (
                "default via 192.168.1.1 dev eth0\n"
                "default dev tailscale0\n"
            ),
            ("nmcli", "-g", "IP4.DNS", "device", "show", "eth0"): "192.168.1.1\n",
        }
        with patch.object(settings, "_command_text", side_effect=lambda args, **kwargs: commands[tuple(args)]), \
             patch.object(settings, "active_wifi_profile", return_value=None), \
             patch.object(builtins, "open", return_value=io.StringIO("nameserver 192.168.1.1\n")):
            interfaces, dns = settings.collect_network_status()
        self.assertEqual(list(interfaces), ["eth0"])
        self.assertEqual(interfaces["eth0"]["addresses"], ["192.168.1.20/24"])
        self.assertEqual(interfaces["eth0"]["gateways"], ["192.168.1.1"])
        self.assertEqual(dns, ["192.168.1.1"])

    def test_single_real_window_across_nested_routes_and_confirmation(self):
        with patch.object(settings.GLib, 'idle_add'):
            owner = settings.Settings(); owner.show_all()
            def one_window(page):
                while Gtk.events_pending():
                    Gtk.main_iteration()
                self.assertEqual([route for route in owner.pages if route.get_mapped()], [page])
                self.assertIsInstance(page, Gtk.Box)
                self.assertNotIsInstance(page, Gtk.Window)
                self.assertIs(owner.active_page(), page)
                self.assertEqual([w for w in Gtk.Window.list_toplevels() if w.get_visible()], [owner])
            one_window(owner.url_window)
            owner.activate(None, 'network')
            menu = owner.network_window; one_window(menu)
            menu.open_wifi(); chooser = menu.wifi_window; one_window(chooser)
            chooser.show_saved_networks('wlan0', [{'uuid': 'uuid', 'ssid': 'Home'}], '')
            chooser.open_saved_networks(); one_window(chooser.saved_window)
            chooser.saved_window.rows['uuid'].get_children()[-1].clicked()
            one_window(chooser.saved_window)
            self.assertIsNotNone(chooser.saved_window.inline_panel)
            owner.go_back(); one_window(chooser.saved_window)
            self.assertIsNone(chooser.saved_window.inline_panel)
            owner.go_back(); one_window(chooser)
            chooser.select_network(None, '', 'wlan0', manual=True)
            self.assertIs(chooser.password_editor.get_parent(), chooser.nearby_box)
            one_window(chooser)
            owner.go_back(); one_window(chooser)
            self.assertIsNone(chooser.password_editor)
            owner.go_back(); one_window(menu)
            with patch.object(settings.NetworkConfigWindow, '_connection_name', return_value='Wired'), patch.object(settings.NetworkConfigWindow, '_is_wifi', return_value=False), patch.object(settings.NetworkConfigWindow, '_load_values'):
                menu._open_config('eth0'); config = menu.config_window; one_window(config)
                config.applied({'token': 'a' * 32, 'expiresInSeconds': 60}, '')
                one_window(config.confirm_window)
                owner.activate(None, 'maintenance')
                self.assertIs(owner.active_page(), config.confirm_window)
                owner.go_back(); one_window(config)
            owner.activate(None, 'maintenance'); one_window(owner.active_page())
            owner.destroy()
            self.assertFalse(any(w.get_visible() for w in Gtk.Window.list_toplevels()))

    def test_maintenance_cache_request_reaches_owner_application(self):
        app = settings.SettingsApplication(); app.open('maintenance')
        root = app.window
        maintenance = root.active_page()
        page = settings.BrowserMaintenancePage(maintenance); page.show_all()
        self.assertIs(page.get_application(), root.get_application())
        with patch.object(app, 'request_cache_clear') as request:
            # Unit-created Gtk.Application has not registered the window yet.
            with patch.object(root, 'get_application', return_value=app):
                page._restart_for_cache_request('a-request')
            request.assert_called_once_with('a-request')
        self.assertIsNone(app.window)
        self.assertFalse(page.get_visible())

    def test_hidden_async_page_does_not_take_over_navigation(self):
        with patch.object(settings.GLib, 'idle_add'):
            owner = settings.Settings(); owner.show_all(); owner.activate(None, 'network')
            menu = owner.network_window
            with patch.object(settings.NetworkConfigWindow, '_connection_name', return_value='Wired'), patch.object(settings.NetworkConfigWindow, '_is_wifi', return_value=False), patch.object(settings.NetworkConfigWindow, '_load_values'):
                menu._open_config('eth0'); config = menu.config_window
                other = settings.InfoWindow(menu, '其他页面', 'test'); other.show_all()
                self.assertFalse(config.get_visible())
                config.applied({'token': 'a' * 32, 'expiresInSeconds': 60}, '')
                self.assertIs(owner.active_page(), other)
            owner.destroy()

    def test_wifi_host_buttons_stay_mapped_with_twelve_networks(self):
        with patch.object(settings.GLib, 'idle_add'):
            owner = settings.Settings(); owner.show_all(); owner.activate(None, 'network')
            owner.network_window.open_wifi(); chooser = owner.network_window.wifi_window
            networks = [{'ssid': 'Network-%02d' % i, 'signal': 95 - i * 5, 'security': 'WPA2', 'active': i == 1} for i in range(12)]
            profiles = [{'uuid': 'home', 'ssid': 'Network-00'}, {'uuid': 'current', 'ssid': 'Network-01', 'active': True}]
            chooser.finish_scan('wlan0', networks, profiles, 'current', '')
            rows = chooser.nearby_box.get_children()
            for button in (chooser.parameters_button, chooser.saved_button, chooser.manual_button, chooser.scan_button):
                self.assertTrue(button.get_mapped(), button.get_label())
            self.assertEqual(len(rows), 12)
            with patch.object(chooser, 'load_networks') as scan, patch.object(settings.threading, 'Thread') as thread:
                rows[5].clicked()
                editor = chooser.password_editor
                self.assertIs(owner.active_page(), chooser)
                self.assertIs(chooser.nearby_box.get_children()[6], editor)
                self.assertTrue(editor.entry.get_mapped())
                editor.entry.set_text('test-password')
                rows[7].clicked()
                self.assertIs(chooser.nearby_box.get_children()[8], chooser.password_editor)
                self.assertEqual(chooser.password_editor.entry.get_text(), '')
                owner.go_back()
                self.assertIs(owner.active_page(), chooser)
                self.assertEqual(chooser.nearby_box.get_children(), rows)
                rows[1].clicked()
                self.assertIsNotNone(chooser.password_editor)
                rows[1].clicked()
                self.assertIsNone(chooser.password_editor)
                rows[0].clicked()
                self.assertFalse(chooser.password_editor.entry.get_visible())
                self.assertEqual(chooser.password_editor.profile_uuid, 'home')
                rows[0].clicked()
                self.assertEqual(chooser.nearby_box.get_children(), rows)
                scan.assert_not_called()
                thread.assert_not_called()
            with patch.object(settings, '_load_x11') as load:
                settings.apply_rounded_shape(chooser, 20, 0)
                load.assert_not_called()
            owner.destroy()

    def test_wireless_parameters_open_from_wifi_and_return_to_the_same_list(self):
        with patch.object(settings.GLib, 'idle_add') as idle, patch.object(settings.threading, 'Thread') as thread:
            owner = settings.Settings()
            try:
                owner.activate(None, 'network')
                menu = owner.network_window
                grid = menu.get_children()[0].get_children()[-1]
                titles = [grid.get_child_at(column, row).get_child().get_children()[-1].get_children()[0].get_text()
                          for row in range(2) for column in range(2)]
                self.assertEqual(titles, ['当前网络状态', '连接 Wi‑Fi', '有线网络参数', '维护热点'])
                self.assertEqual(len(grid.get_children()), 4)
                grid.get_child_at(1, 0).clicked()
                chooser = menu.wifi_window
                profile = {'uuid': 'home', 'ssid': 'Home', 'active': True}
                chooser.finish_scan('wlan0', ['Near'], [profile], 'home', '')
                row = chooser.nearby_box.get_children()[0]
                row.clicked()
                editor = chooser.password_editor
                editor.entry.set_text('unsaved-password')

                chooser.set_action_busy(True)
                self.assertFalse(chooser.parameters_button.get_sensitive())
                chooser.set_action_busy(False)

                def open_parameters():
                    chooser.parameters_button.clicked()
                    self.assertFalse(chooser.parameters_button.get_sensitive())
                    with patch.object(settings, 'wifi_device', return_value='wlan0'), \
                         patch.object(settings, 'active_wifi_profile', return_value=settings.ActiveWifiProfile('home', 'infrastructure')), \
                         patch.object(settings, 'terminal_network_request', return_value={'networks': [profile]}) as request:
                        thread.call_args.kwargs['target']()
                        request.assert_called_once_with('network/known-wifi?device=wlan0', timeout=6)
                    callback, *args = idle.call_args.args
                    callback(*args)
                    parameters = owner.active_page()
                    self.assertIsInstance(parameters, settings.NetworkConfigWindow)
                    self.assertIs(parameters.route_parent, chooser)
                    self.assertEqual(parameters.wifi_choice.get_active_id(), 'home')
                    self.assertEqual(parameters.method.get_active_id(), 'auto')
                    return parameters

                open_parameters()
                owner.go_back()
                self.assertIs(owner.active_page(), chooser)
                self.assertIs(chooser.nearby_box.get_children()[0], row)
                self.assertEqual(editor.entry.get_text(), 'unsaved-password')
                open_parameters().applied({'saved': True}, '')
                self.assertEqual(owner.active_page().get_title(), 'Wi‑Fi 配置已保存')
                owner.go_back()
                self.assertIs(owner.active_page(), chooser)
            finally:
                owner.destroy()

    def test_manual_wifi_security_and_nearby_metadata(self):
        parent = Gtk.Window(); parent.show_all()
        with patch.object(settings.GLib, 'idle_add'):
            chooser = settings.WifiChooser(parent)
        chooser.show_all()
        chooser.load_networks = lambda: False
        with patch.object(settings.GdkPixbuf.PixbufLoader, 'new_with_type', side_effect=RuntimeError('SVG loader unavailable')):
            chooser.finish_scan('wlan0', [{'ssid': 'Guest', 'signal': 78, 'security': 'WPA2', 'active': False}], [], '', '')
        content = chooser.nearby_box.get_children()[0].get_child().get_children()[0]
        self.assertIsInstance(content.get_children()[1].get_children()[0], Gtk.Image)
        self.assertIn('信号 78%', content.get_children()[1].get_children()[-1].get_text())
        self.assertIn('WPA2', content.get_children()[1].get_children()[-1].get_text())
        self.assertNotIn('当前连接', content.get_children()[1].get_children()[-1].get_text())
        chooser.manual_button.clicked()
        editor = chooser.password_editor
        self.assertTrue(editor.ssid_entry.get_visible())
        self.assertTrue(editor.entry.get_visible())
        editor.open_button.set_active(True)
        editor.show_all()
        self.assertFalse(editor.entry.get_visible())
        editor.ssid_entry.set_text('Hidden Guest')
        with patch.object(settings.threading, 'Thread') as thread, patch.object(settings.GLib, 'idle_add'), \
             patch.object(settings, 'terminal_network_request', return_value={'token': 'token', 'result': 'connected'}) as api:
            editor.connect_wifi(None)
            thread.call_args.kwargs['target']()
        api.assert_called_once_with('network/apply', {
            'device': 'wlan0', 'type': 'wifi', 'mode': 'dhcp', 'ssid': 'Hidden Guest',
            'password': '', 'hidden': True, 'autoConfirm': True,
        }, timeout=15)
        editor.destroy(); chooser.destroy(); parent.destroy()

    def test_wifi_static_confirmation_stays_in_the_selected_row(self):
        with patch.object(settings.GLib, 'idle_add'):
            owner = settings.Settings(); owner.show_all(); owner.activate(None, 'network')
            owner.network_window.open_wifi(); chooser = owner.network_window.wifi_window
            chooser.finish_scan('wlan0', ['Office'], [], '', '')
            row = chooser.nearby_box.get_children()[0]
            row.clicked()
            editor = chooser.password_editor
            chooser.set_action_busy(True)
            editor._connect_finished('', {'token': 'a' * 32, 'expiresInSeconds': 90})
            confirmation = editor.confirmation
            self.assertIs(owner.active_page(), chooser)
            self.assertIs(confirmation.get_parent(), editor)
            self.assertFalse(editor.form.get_visible())
            with patch.object(chooser, 'refresh_wifi_status'):
                confirmation.finished('', False)
            self.assertIs(owner.active_page(), chooser)
            self.assertTrue(editor.form.get_visible())
            self.assertTrue(row.get_sensitive())
            with patch.object(chooser, 'load_networks') as scan:
                owner.go_back()
                self.assertEqual(chooser.nearby_box.get_children(), [row])
                scan.assert_not_called()
            owner.destroy()

    def test_hotspot_credentials_only_appear_after_explicit_request(self):
        parent = Gtk.Window(); parent.show_all()
        with patch.object(settings.GLib, 'idle_add'):
            window = settings.HotspotWindow(parent)
        window.show_all()
        value = {'supported': True, 'active': True, 'ssid': 'Screen-test', 'password': 'secret', 'address': 'http://192.168.50.1/'}
        window.finished(None, value, '')
        self.assertFalse(window.credentials.get_visible())
        self.assertFalse(window.buttons['start'].get_sensitive())
        self.assertTrue(window.buttons['stop'].get_sensitive())
        self.assertNotIn('192.168.50.1', window.status.get_text())
        with patch.object(settings.threading, 'Thread'):
            window.request('credentials')
        self.assertIn('已开启', window.status.get_text())
        self.assertIn('正在读取热点凭据', window.action_status.get_text())
        window.finished('credentials', value, '')
        self.assertTrue(window.credentials.get_visible())
        window.finished(None, {**value, 'changing': True}, '')
        self.assertIn('状态暂未确认', window.status.get_text())
        self.assertIn('网络正在切换', window.notice.get_text())
        window.finished(None, {**value, 'active': False, 'broadcasting': True, 'error': '正在恢复 DHCP'}, '')
        self.assertIn('接入恢复中', window.status.get_text())
        self.assertFalse(window.credentials.get_visible())
        self.assertFalse(window.buttons['start'].get_sensitive())
        self.assertTrue(window.buttons['stop'].get_sensitive())
        self.assertFalse(window.buttons['credentials'].get_sensitive())
        window.finished(None, {'supported': True, 'active': False}, '')
        self.assertTrue(window.buttons['start'].get_sensitive())
        self.assertFalse(window.buttons['stop'].get_sensitive())
        self.assertFalse(window.buttons['credentials'].get_sensitive())
        window.destroy(); parent.destroy()

    def test_current_network_status_refreshes_until_closed(self):
        parent = Gtk.Window()
        window = settings.NetworkStatusWindow(parent)
        window.show_all()
        address = {'addresses': ['192.168.1.85/24'], 'masks': ['255.255.255.0'], 'gateways': [], 'dns': []}
        snapshots = [({'eth0': address}, []), ({}, []), OSError('network unavailable')]
        try:
            with patch.object(settings.threading, 'Thread') as thread, patch.object(settings.GLib, 'idle_add') as idle, \
                 patch.object(settings, 'collect_network_status', side_effect=snapshots) as read:
                for expected in ('检测到 1 个活动网卡', '暂未检测到活动的 IPv4 网卡', '暂无法读取当前网络状态'):
                    self.assertTrue(window.poll_status())
                    thread.call_args.kwargs['target']()
                    callback, snapshot = idle.call_args.args
                    callback(snapshot)
                    self.assertEqual(window.summary.get_text(), expected)
                self.assertFalse(window.content.get_children())
                self.assertEqual(read.call_count, 3)
        finally:
            window.destroy()
            parent.destroy()

    def test_network_confirmation_uses_shared_rollback_api(self):
        parent = Gtk.Window(); parent.show_all()
        window = settings.NetworkConfirmationWindow(parent, {'token': 'a' * 32, 'expiresInSeconds': 60})
        window.show_all()
        with patch.object(settings.threading, 'Thread') as thread, patch.object(settings.GLib, 'idle_add'), patch.object(settings, 'terminal_network_request') as request:
            window.submit(False)
            thread.call_args.kwargs['target']()
            request.assert_called_once_with('network/confirm', {'token': 'a' * 32, 'confirmed': False})
        window.destroy(); parent.destroy()

    def test_local_ip_parameters_apply_through_checkpoint_api(self):
        parent = Gtk.Window(); parent.show_all()
        with patch.object(settings.NetworkConfigWindow, '_connection_name', return_value='Wired'), patch.object(settings.NetworkConfigWindow, '_is_wifi', return_value=False), patch.object(settings.NetworkConfigWindow, '_load_values'):
            window = settings.NetworkConfigWindow(parent, 'eth0'); window.show_all()
            window.method.set_active_id('manual')
            for key, value in {'address': '192.168.1.20', 'prefix': '255.255.255.0', 'gateway': '192.168.1.1', 'dns': '223.5.5.5,1.1.1.1'}.items():
                window.fields[key].set_text(value)
            with patch.object(settings.threading, 'Thread') as thread, patch.object(settings.GLib, 'idle_add'), patch.object(settings, 'terminal_network_request') as request, patch.object(settings.subprocess, 'run') as run:
                window.save(None)
                thread.call_args.kwargs['target']()
                request.assert_called_once_with('network/apply', {'device': 'eth0', 'type': 'ethernet', 'mode': 'static', 'address': '192.168.1.20', 'prefix': 24, 'gateway': '192.168.1.1', 'dns': ['223.5.5.5', '1.1.1.1']})
                run.assert_not_called()
            window.destroy(); parent.destroy()

    def test_local_system_information_uses_shared_ntp_settings(self):
        owner = settings.Settings()
        value = {'ntpEnabled': True, 'ntpSynchronized': True, 'ntpServer': 'ntp.example.org',
                 'ntpServerName': 'ntp.example.org', 'ntpServerAddress': '192.0.2.1'}
        with patch.object(builtins, 'open', return_value=io.StringIO('v1.1.6\nagent=1.1.6\n')), \
                patch.object(settings.threading, 'Thread') as thread, patch.object(settings.GLib, 'idle_add') as idle, \
                patch.object(settings, 'terminal_network_request', return_value=value) as request:
            page = owner.show_info('version')
            self.assertEqual(page.get_title(), '系统信息')
            self.assertIs(owner.get_focus(), owner.close_button)
            self.assertEqual(page.get_children()[0].get_children()[1].get_text(), '系统版本：v1.1.6')
            thread.call_args.kwargs['target']()
            request.assert_called_with('time', None, timeout=6)
            callback, *args = idle.call_args.args
            callback(*args)
            self.assertEqual(page.configured.get_text(), '配置的 NTP 服务器：ntp.example.org')
            self.assertEqual(page.current.get_text(), '当前校时目标：ntp.example.org · 192.0.2.1')
            self.assertIs(owner.get_focus(), owner.close_button)
            page.server.set_text('172.21.96.8')
            page.save()
            thread.call_args.kwargs['target']()
            request.assert_called_with('time', {'source': 'ntp-server', 'ntpServer': '172.21.96.8'}, timeout=23)
            self.assertFalse(page.save_button.get_sensitive())
        owner.destroy()

    def test_platform_address_does_not_grab_initial_focus(self):
        owner = settings.Settings()
        owner.show_all()
        owner.activate(None, 'maintenance')
        page = settings.ServerConfigWindow(owner.active_page())
        page.show_all()
        self.assertIs(owner.get_focus(), owner.back_button)
        page.entry.grab_focus()
        self.assertIs(owner.get_focus(), page.entry)
        owner.destroy()

    def tearDown(self):
        for window in Gtk.Window.list_toplevels():
            window.destroy()

    def test_network_parameters_collapse_for_dhcp_and_preserve_static_draft(self):
        for wifi in (False, True):
            with self.subTest(wifi=wifi), patch.object(settings.NetworkConfigWindow, '_connection_name', return_value='Test'), patch.object(settings.NetworkConfigWindow, '_is_wifi', return_value=wifi), patch.object(settings.NetworkConfigWindow, '_load_values'):
                parent = Gtk.Window()
                window = settings.NetworkConfigWindow(parent, 'wlan0' if wifi else 'eth0')
                window.show_all()
                self.assertFalse(window.static_fields.get_visible())
                window.fields['address'].set_text('192.168.1.20')
                window.method.set_active_id('manual')
                self.assertTrue(window.static_fields.get_visible())
                self.assertTrue(window.fields['address'].get_sensitive())
                window.method.set_active_id('auto')
                window.show_all()
                self.assertFalse(window.static_fields.get_visible())
                window.method.set_active_id('manual')
                self.assertEqual(window.fields['address'].get_text(), '192.168.1.20')
                window.destroy()
                parent.destroy()

    def test_repeated_network_card_reuses_one_child(self):
        parent = settings.Settings(); parent.show_all()
        parent.activate(None, "network")
        child = parent.network_window
        parent.activate(None, "network")
        self.assertIs(parent.network_window, child)
        self.assertTrue(parent.get_sensitive())
        self.assertIs(parent.active_page(), child)
        child.destroy()
        self.assertTrue(parent.get_sensitive())

    def test_parent_destroy_closes_child_and_reopen_creates_fresh_child(self):
        parent = settings.Settings(); parent.show_all(); parent.activate(None, "network")
        child = parent.network_window
        parent.destroy()
        self.assertFalse(child.get_visible())
        replacement = settings.Settings(); replacement.show_all(); replacement.activate(None, "network")
        self.assertIsNot(replacement.network_window, child)

    def test_wifi_saved_manager_is_separate_reusable_and_refresh_replaces_rows(self):
        parent = Gtk.Window(); parent.show_all()
        with patch.object(settings.GLib, 'idle_add'):
            chooser = settings.WifiChooser(parent)
        chooser.show_all()
        profiles = [{'uuid': 'home', 'ssid': 'Home', 'autoconnect': True}]
        chooser.show_saved_networks('wlan0', profiles, 'home')
        chooser.finish_live_wifi_status('wlan0', settings.WifiLink('connected', 'home', 'Home'))
        manager = chooser.saved_window
        self.assertEqual(chooser.get_title(), 'Wi-Fi')
        self.assertEqual(chooser.saved_button.get_label(), '已保存网络（1）')
        self.assertEqual(chooser.current_connection_label.get_text(), '已连接：Home')
        self.assertIsInstance(manager, Gtk.Box)
        self.assertNotIsInstance(manager, Gtk.Window)
        self.assertNotIn(manager.list_box, chooser.get_children())
        self.assertEqual(len(manager.list_box.get_children()), 1)
        self.assertIn('自动连接', manager.list_box.get_children()[0].get_children()[0].get_text())

        chooser.open_saved_networks()
        self.assertTrue(manager.get_visible())
        self.assertFalse(isinstance(manager, Gtk.Window))
        manager.hide_manager()
        self.assertFalse(manager.get_visible())
        self.assertFalse(isinstance(manager, Gtk.Window))
        chooser.open_saved_networks()
        self.assertIs(chooser.saved_window, manager)
        self.assertTrue(manager.get_visible())

        chooser.load_networks = lambda: False
        profiles.append({'uuid': 'work', 'ssid': 'Work'})
        chooser.finish_scan('wlan0', ['Guest'], profiles, 'home', '')
        self.assertEqual(len(manager.list_box.get_children()), 2)
        chooser.show_saved_networks('wlan0', profiles, 'home')
        self.assertEqual(len(manager.list_box.get_children()), 2)
        self.assertEqual(chooser.saved_button.get_label(), '已保存网络（2）')
        chooser.destroy()
        self.assertTrue(manager._closed)
        parent.destroy()

    def test_wifi_saved_action_busy_protects_rows_and_parent_close_is_safe(self):
        parent = Gtk.Window(); parent.show_all()
        with patch.object(settings.GLib, 'idle_add'):
            chooser = settings.WifiChooser(parent)
        chooser.show_all()
        chooser.show_saved_networks('wlan0', [{'uuid': 'home', 'ssid': 'Home'}], 'home')
        chooser.open_saved_networks()
        row = chooser.saved_window.list_box.get_children()[0]
        self.assertTrue(row.get_children()[1].get_sensitive())
        with patch.object(settings.threading, 'Thread') as thread:
            chooser._run_profile_action('forget', 'home', 'Home')
            self.assertTrue(chooser.action_busy)
            self.assertFalse(row.get_children()[1].get_sensitive())
            self.assertFalse(row.get_children()[2].get_sensitive())
            self.assertFalse(chooser.saved_window.refresh_button.get_sensitive())
            chooser._run_profile_action('forget', 'home', 'Home')
            self.assertEqual(thread.call_count, 1)
        chooser._profile_action_done('forget', '移除失败')
        self.assertFalse(chooser.action_busy)
        self.assertTrue(row.get_children()[1].get_sensitive())
        self.assertTrue(row.get_children()[2].get_sensitive())
        self.assertTrue(chooser.saved_window.refresh_button.get_sensitive())
        manager = chooser.saved_window
        chooser.destroy()
        self.assertTrue(manager._closed)
        parent.destroy()

    def test_wifi_pages_have_one_scroll_area_and_keep_controls_visible(self):
        def allocate():
            until = time.monotonic() + .1
            while time.monotonic() < until:
                while Gtk.events_pending():
                    Gtk.main_iteration()
                time.sleep(.01)

        with patch.object(settings.GLib, 'idle_add'):
            owner = settings.Settings()
            surface = Gtk.OffscreenWindow()
            surface.set_size_request(*owner.get_default_size())
            panel = owner.get_child()
            owner.remove(panel)
            surface.add(panel)
            surface.show_all()
            owner.activate(None, 'network')
            owner.network_window.open_wifi()
        try:
            chooser = owner.network_window.wifi_window
            home = {'uuid': 'home', 'ssid': 'Office', 'active': True, 'canReplacePassword': True}
            chooser.finish_scan('wlan0', ['Network %s' % i for i in range(12)], [home], 'home', '')

            def list_scroll(list_box):
                scrolls = []
                widget = list_box.get_parent()
                while widget is not None:
                    if isinstance(widget, Gtk.ScrolledWindow):
                        scrolls.append(widget)
                    widget = widget.get_parent()
                self.assertEqual(len(scrolls), 1)
                return scrolls[0].get_vadjustment()

            def check_fixed_buttons(*buttons):
                previous = []
                for button in buttons:
                    self.assertTrue(button.get_mapped())
                    _, top = button.translate_coordinates(surface, 0, 0)
                    self.assertGreaterEqual(top, 0)
                    self.assertLessEqual(top + button.get_allocated_height(), surface.get_allocated_height())
                    previous.append(top)
                return previous

            allocate()
            nearby_adjustment = list_scroll(chooser.nearby_box)
            bottom = nearby_adjustment.get_upper() - nearby_adjustment.get_page_size()
            self.assertGreater(bottom, 0)
            wifi_buttons = chooser.parameters_button, chooser.saved_button, chooser.manual_button, chooser.scan_button, owner.back_button
            before = check_fixed_buttons(*wifi_buttons)
            nearby_adjustment.set_value(bottom)
            allocate()
            self.assertEqual(nearby_adjustment.get_value(), bottom)
            self.assertEqual(check_fixed_buttons(*wifi_buttons), before)

            chooser.open_saved_networks()
            manager = chooser.saved_window
            row = manager.rows['home']
            viewport = manager.list_box.get_parent()
            adjustment = list_scroll(manager.list_box)

            def assert_visible(widget):
                self.assertTrue(widget.get_mapped())
                _, top = widget.translate_coordinates(viewport, 0, 0)
                self.assertGreaterEqual(top, 0)
                self.assertLessEqual(top + widget.get_allocated_height(), viewport.get_allocated_height())

            row.get_children()[2].clicked()
            allocate()
            editor = chooser.password_editor
            for widget in (row, editor.entry, editor.connect_button):
                assert_visible(widget)
            self.assertEqual(adjustment.get_value(), 0)
            self.assertEqual(adjustment.get_upper(), adjustment.get_page_size())

            manager.go_back()
            row.get_children()[-1].clicked()
            allocate()
            for widget in (row, manager.inline_panel, *manager.inline_panel.get_children()[-1].get_children()):
                assert_visible(widget)
            self.assertEqual(adjustment.get_upper(), adjustment.get_page_size())

            manager.go_back()
            chooser.show_saved_networks('wlan0', [home] + [
                {'uuid': str(i), 'ssid': 'Network %s' % i} for i in range(12)
            ], 'home')
            allocate()
            bottom = adjustment.get_upper() - adjustment.get_page_size()
            self.assertGreater(bottom, 0)
            saved_buttons = manager.refresh_button, owner.back_button
            before = check_fixed_buttons(*saved_buttons)
            adjustment.set_value(bottom)
            allocate()
            self.assertEqual(adjustment.get_value(), bottom)
            self.assertEqual(check_fixed_buttons(*saved_buttons), before)
        finally:
            owner.destroy()
            surface.destroy()

    def test_saved_wifi_reconnect_and_password_stay_with_the_selected_row(self):
        with patch.object(settings.GLib, 'idle_add'):
            owner = settings.Settings()
            owner.show_all()
            owner.activate(None, 'network')
            owner.network_window.open_wifi()
            chooser = owner.network_window.wifi_window
            profiles = [
                {'uuid': 'home', 'ssid': 'Home', 'device': 'wlan0', 'active': True, 'canReplacePassword': True},
                {'uuid': 'guest', 'ssid': 'Guest'},
            ]
            chooser.finish_scan('wlan0', ['Near'], profiles, 'home', '')
            chooser.finish_live_wifi_status('wlan0', settings.WifiLink('connected', 'home', 'Home'))
            chooser.open_saved_networks()
            manager = chooser.saved_window
            row = manager.rows['home']
            label, connect, edit, _ = row.get_children()
            with patch.object(settings.threading, 'Thread'), patch.object(chooser, 'load_networks') as refresh:
                connect.clicked()
                self.assertIs(owner.active_page(), manager)
                self.assertEqual(manager.status.get_text(), '正在重新连接…')
                self.assertIn('已连接', label.get_text())
                chooser.finish_live_wifi_status('wlan0', settings.WifiLink('disconnected'))
                self.assertNotIn('已连接', label.get_text())
                chooser.update_wifi_operation_progress({'pending': True, 'operationStatus': 'recovering'})
                self.assertEqual(manager.status.get_text(), '正在恢复网络接入…')
                self.assertNotIn('已连接', label.get_text())
                chooser._profile_action_done('connect', '', 'Home')
                refresh.assert_called_once_with(connected_ssid='Home', rescan=False)
            chooser.show_saved_networks('wlan0', profiles, 'home')
            row = manager.rows['home']
            row.get_children()[2].clicked()
            editor = chooser.password_editor
            editor.entry.set_text('test-password')
            self.assertIs(owner.active_page(), manager)
            self.assertEqual(manager.list_box.get_children(), [row, editor, manager.rows['guest']])
            chooser.show_saved_networks('wlan0', [dict(profiles[0], active=False), profiles[1]], '')
            self.assertEqual(editor.entry.get_text(), 'test-password')
            self.assertNotIn('已连接', row.get_children()[0].get_text())
            owner.go_back()
            self.assertIsNone(chooser.password_editor)
            self.assertIs(owner.active_page(), manager)
            owner.destroy()

    def test_wifi_link_state_follows_live_samples_during_and_outside_operations(self):
        with patch.object(settings.GLib, 'idle_add') as idle, patch.object(settings.threading, 'Thread') as thread:
            owner = settings.Settings()
            owner.show_all()
            owner.activate(None, 'network')
            owner.network_window.open_wifi()
            chooser = owner.network_window.wifi_window
            profiles = [{'uuid': 'home', 'ssid': 'Home', 'active': True, 'device': 'wlan0'}]
            nearby = [{'ssid': 'Home', 'signal': 92, 'security': 'WPA2', 'active': True}]
            chooser.finish_scan('wlan0', nearby, profiles, 'home', '')
            connected = settings.WifiLink('connected', 'home', 'Home')
            disconnected = settings.WifiLink('disconnected')
            chooser.finish_live_wifi_status('wlan0', connected)
            row = chooser.nearby_box.get_children()[0]
            row.clicked()
            editor = chooser.password_editor
            meta = row._wifi_meta[1]
            self.assertIn('当前连接', meta.get_text())
            editor.connect_button.clicked()
            self.assertEqual(chooser.current_connection_label.get_text(), '已连接：Home')
            self.assertEqual(chooser.status.get_text(), '正在重新连接…')
            self.assertIn('当前连接', meta.get_text())

            with patch.object(settings, 'read_wifi_link', return_value=disconnected) as read:
                self.assertTrue(chooser.action_busy)
                self.assertTrue(chooser.refresh_live_wifi_status())
                thread.call_args.kwargs['target']()
                read.assert_called_once_with('wlan0')
                callback, *args = idle.call_args.args
                callback(*args)
            self.assertEqual(chooser.current_connection_label.get_text(), '尚未连接 Wi-Fi')
            self.assertEqual(chooser.status.get_text(), '正在重新连接…')
            self.assertNotIn('当前连接', meta.get_text())
            chooser.finish_live_wifi_status('wlan0', settings.WifiLink('connecting', 'home'))
            self.assertEqual(chooser.current_connection_label.get_text(), '正在接入 Wi-Fi…')
            chooser.update_wifi_operation_progress({'pending': True, 'operationStatus': 'recovering'})
            self.assertEqual(chooser.current_connection_label.get_text(), '正在接入 Wi-Fi…')
            self.assertEqual(chooser.status.get_text(), '正在恢复网络接入…')
            chooser.finish_live_wifi_status('wlan0', connected)
            editor._connect_finished('连接失败，已恢复原 Wi-Fi。')
            self.assertEqual(chooser.current_connection_label.get_text(), '已连接：Home')
            self.assertEqual(editor.error.get_text(), '连接失败，已恢复原 Wi-Fi。')
            self.assertIn('当前连接', meta.get_text())
            self.assertFalse(chooser.action_busy)
            chooser.finish_live_wifi_status('wlan0', disconnected)
            chooser.finish_wifi_status_refresh('wlan0', None, profiles)
            self.assertEqual(chooser.current_connection_label.get_text(), '尚未连接 Wi-Fi')
            self.assertNotIn('当前连接', meta.get_text())
            self.assertIs(owner.active_page(), chooser)
            owner.destroy()

    def test_saved_wifi_static_connection_confirmation_stays_inline(self):
        with patch.object(settings.GLib, 'idle_add'), patch.object(settings.threading, 'Thread'):
            owner = settings.Settings()
            owner.show_all()
            owner.activate(None, 'network')
            owner.network_window.open_wifi()
            chooser = owner.network_window.wifi_window
            chooser.finish_scan('wlan0', [], [{'uuid': 'home', 'ssid': 'Home'}], '', '')
            chooser.open_saved_networks()
            manager = chooser.saved_window
            row = manager.rows['home']
            row.get_children()[1].clicked()
            chooser._profile_action_done('connect', '', 'Home',
                                         {'pending': True, 'token': 'a' * 32, 'expiresInSeconds': 90})
            confirmation = chooser.pending_confirmation
            self.assertIs(owner.active_page(), manager)
            self.assertEqual(manager.list_box.get_children(), [row, confirmation])
            owner.go_back()
            self.assertIs(owner.active_page(), manager)
            self.assertTrue(chooser.action_busy)
            confirmation.finished('', False)
            self.assertIsNone(chooser.pending_confirmation)
            self.assertIsNone(manager.inline_panel)
            self.assertIs(owner.active_page(), manager)
            owner.destroy()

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
        with tempfile.NamedTemporaryFile() as target, patch("builtins.open", lambda *args, **kwargs: original_open(target.name, *args[1:], **kwargs)), patch.object(root, "get_application", return_value=app), patch.object(settings.subprocess, "run") as browser, \
             patch.object(settings, 'terminal_network_request', return_value={'url': 'https://example.test/screen'}) as api:
            child.entry.set_text("https://example.test/screen")
            child.save(None)
        self.assertTrue(app.restart_browser)
        self.assertIsNone(app.window)
        self.assertFalse(root.get_visible())
        self.assertFalse(child.get_visible())
        self.assertFalse(any(window.get_visible() for window in Gtk.Window.list_toplevels()))
        browser.assert_not_called()
        api.assert_called_once_with('address/validate', {'kind': 'kiosk', 'url': 'https://example.test/screen'}, timeout=3)

    def test_empty_url_save_clears_config_and_requests_restart(self):
        app = settings.SettingsApplication(); app.open("url")
        root, child = app.window, app.window.url_window
        original_open = builtins.open
        with tempfile.NamedTemporaryFile() as target, patch("builtins.open", lambda *args, **kwargs: original_open(target.name, *args[1:], **kwargs)), patch.object(root, "get_application", return_value=app), \
             patch.object(settings, 'terminal_network_request', return_value={'url': ''}):
            child.entry.set_text("   ")
            child.save(None)
            self.assertEqual(Path(target.name).read_text(), "\n")
        self.assertTrue(app.restart_browser)
        self.assertIsNone(app.window)
        self.assertFalse(child.get_visible())

    def test_browser_maintenance_is_in_device_maintenance(self):
        parent = settings.Settings(); parent.show_all(); parent.activate(None, "url")
        child = parent.url_window
        self.assertEqual(child.get_title(), "大屏设置")
        self.assertFalse(hasattr(child, 'clear_cache_button'))
        parent.activate(None, 'maintenance')
        child = settings.BrowserMaintenancePage(parent.active_page()); child.show_all()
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
        with patch("builtins.open", side_effect=OSError("disk unavailable")), \
             patch.object(settings, 'terminal_network_request', return_value={'url': 'https://example.test/screen'}):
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
                import atexit, builtins, io, os, runpy, sys, urllib.request
                from gi.repository import GLib, Gtk
                source, target, result, mode = sys.argv[1:]
                original_open = builtins.open
                def redirected(path, *args, **kwargs):
                    if path == '/var/lib/screen-kiosk/kiosk-url':
                        if mode == 'failure': raise OSError('test write failure')
                        return original_open(target, *args, **kwargs)
                    return original_open(path, *args, **kwargs)
                builtins.open = redirected
                original_urlopen = urllib.request.urlopen
                def validate(request, *args, **kwargs):
                    if request.full_url.endswith('/address/validate'):
                        return io.BytesIO(b'{"url":"https://example.test/screen"}')
                    return original_urlopen(request, *args, **kwargs)
                urllib.request.urlopen = validate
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
                                    GLib.timeout_add(150, lambda: (original_open(result, 'w').write(str(window.get_visible())), window.destroy(), False)[-1])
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
