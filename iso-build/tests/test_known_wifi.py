"""GTK Wi-Fi behavior against mocked terminal APIs."""
import importlib.util
from pathlib import Path
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

spec = importlib.util.spec_from_file_location(
    'known_wifi_settings', Path(__file__).resolve().parents[1] / 'assets/screen-settings-gtk.py')
settings = importlib.util.module_from_spec(spec)
spec.loader.exec_module(settings)


class KnownWifiTests(unittest.TestCase):
    def test_live_link_distinguishes_wifi_address_and_maintenance_hotspot(self):
        active = 'GENERAL.STATE:100 (connected)\nGENERAL.CON-UUID:profile-id\n'
        cases = [
            (active + 'IP4.ADDRESS[1]:192.168.1.8/24\n', 'infrastructure\n Office:East \n',
             settings.WifiLink('connected', 'profile-id', ' Office:East ')),
            (active, '\nOffice\n', settings.WifiLink('no_ipv4', 'profile-id', 'Office')),
            (active + 'IP4.ADDRESS[1]:169.254.18.42/16\n', '\nOffice\n', settings.WifiLink('no_ipv4', 'profile-id', 'Office')),
            (active + 'IP4.ADDRESS[1]:10.42.0.1/24\n', 'ap\nMaintenance\n', settings.WifiLink('hotspot')),
            ('GENERAL.STATE:30 (disconnected)\nGENERAL.CON-UUID:--\n', None, settings.WifiLink('disconnected')),
            ('GENERAL.STATE:70 (getting IP configuration)\nGENERAL.CON-UUID:profile-id\n', None,
             settings.WifiLink('configuring', 'profile-id')),
        ]
        for device, profile, expected in cases:
            with self.subTest(state=expected.state):
                results = [SimpleNamespace(stdout=device)]
                if profile is not None:
                    results.append(SimpleNamespace(stdout=profile))
                with patch.object(settings.subprocess, 'run', side_effect=results) as run:
                    self.assertEqual(settings.read_wifi_link('wlan0'), expected)
                self.assertEqual(run.call_count, len(results))

    def test_scan_uses_shared_lists_and_preserves_raw_ssid(self):
        saved = [{'uuid': 'home', 'ssid': ' Office:East ', 'active': True, 'autoconnect': True}]
        nearby = [{'ssid': ' Office:East ', 'signal': '82', 'security': 'WPA2', 'inUse': '*'},
                  {'ssid': 'Guest', 'signal': '45', 'security': '', 'inUse': ''}]
        chooser = SimpleNamespace(finish_scan=Mock(), show_saved_networks=Mock())
        with patch.object(settings, 'wifi_device', return_value='wlan0'), \
             patch.object(settings, 'terminal_network_request', side_effect=[{'networks': saved}, {'networks': nearby}, {}]) as api, \
             patch.object(settings.GLib, 'idle_add') as idle:
            settings.WifiChooser.scan_networks(chooser)
        self.assertEqual([call.args[0] for call in api.call_args_list],
                         ['network/known-wifi?device=wlan0', 'network/wifi?device=wlan0', 'network/confirm'])
        self.assertEqual(idle.call_args_list[0].args, (chooser.show_saved_networks, 'wlan0', saved, 'home'))
        args = idle.call_args.args
        self.assertEqual(args[2], [{'ssid': ' Office:East ', 'signal': 82, 'security': 'WPA2', 'active': True},
                                   {'ssid': 'Guest', 'signal': 45, 'security': '', 'active': False}])
        self.assertEqual(args[3:5], (saved, 'home'))

    def test_refresh_after_connect_keeps_cached_networks_without_scanning(self):
        chooser = SimpleNamespace(finish_scan=Mock(), show_saved_networks=Mock())
        cached = [{'ssid': 'Office', 'signal': 82, 'security': 'WPA2', 'active': True}]
        saved = [{'uuid': 'home', 'ssid': 'Office', 'active': True}]
        with patch.object(settings, 'wifi_device', return_value='wlan0'), \
             patch.object(settings, 'terminal_network_request', side_effect=[{'networks': saved}, {}]) as api, \
             patch.object(settings.GLib, 'idle_add') as idle:
            settings.WifiChooser.scan_networks(chooser, cached, 'Connected')
        self.assertEqual([call.args[0] for call in api.call_args_list], ['network/known-wifi?device=wlan0', 'network/confirm'])
        self.assertEqual(idle.call_args.args, (chooser.finish_scan, 'wlan0', cached, saved, 'home', 'Connected', 'Connected'))

    def test_scan_timeout_still_publishes_saved_networks_first(self):
        saved = [{'uuid': 'home', 'ssid': 'Home', 'active': True}]
        chooser = SimpleNamespace(finish_scan=Mock(), show_saved_networks=Mock())
        with patch.object(settings, 'wifi_device', return_value='wlan0'), \
             patch.object(settings, 'terminal_network_request', side_effect=[{'networks': saved}, TimeoutError('超时'), {}]), \
             patch.object(settings.GLib, 'idle_add') as idle:
            settings.WifiChooser.scan_networks(chooser)
        self.assertEqual(idle.call_args_list[0].args, (chooser.show_saved_networks, 'wlan0', saved, 'home'))
        self.assertEqual(idle.call_args.args[1:5], ('wlan0', [], saved, 'home'))
        self.assertIn('超时', idle.call_args.args[-2])
        self.assertEqual(idle.call_args.args[-1], '')

    def test_saved_read_failure_preserves_rows_and_scans_without_replaying_old_result(self):
        with patch.object(settings.GLib, 'idle_add'), patch.object(settings.WifiChooser, 'load_networks'):
            root = settings.Settings()
            root.show_all()
            root.activate(None, 'network')
            root.network_window.open_wifi()
        try:
            chooser = root.network_window.wifi_window
            saved = [{'uuid': 'home', 'ssid': 'Home'}]
            chooser.finish_scan('wlan0', [], saved, '', '')
            row = chooser.saved_window.rows['home']
            chooser.scan_busy = True
            results = [TimeoutError('已保存网络读取超时'), {
                'networks': [{'ssid': 'Office', 'signal': '82', 'security': 'WPA2'}],
                'message': '附近列表已刷新。',
            }, {'result': 'failed', 'message': '上一次连接失败。'}]
            with patch.object(settings, 'wifi_device', return_value='wlan0'), \
                 patch.object(settings, 'terminal_network_request', side_effect=results) as api, \
                 patch.object(settings.GLib, 'idle_add', side_effect=lambda callback, *args: callback(*args)):
                chooser.scan_networks()
            self.assertEqual(api.call_args_list[1].args, ('network/wifi?device=wlan0',))
            self.assertIn('Office', chooser.network_details)
            self.assertEqual(chooser.status.get_text(), '附近列表已刷新。')
            self.assertIs(chooser.saved_window.rows['home'], row)
            self.assertIn('（1）', chooser.saved_button.get_label())
            self.assertIn('读取超时', chooser.saved_window.status.get_text())
            chooser.finish_wifi_status_refresh('wlan0', saved, saved)
            self.assertEqual(chooser.saved_window.status.get_text(), '已保存网络列表已更新。')
        finally:
            root.destroy()

    def test_manual_open_wifi_only_reuses_an_open_profile(self):
        for profiles in ({False: 'secured'}, {False: 'secured', True: 'open'}):
            with self.subTest(profiles=profiles):
                chooser = SimpleNamespace(action_busy=False, saved_ssids={'Office': profiles},
                                          set_action_busy=Mock(), set_wifi_progress=Mock(), queue_wifi_progress=Mock())
                editor = SimpleNamespace(parent_window=chooser, manual=True, secured=False, profile_uuid=None,
                                         replace_password=False, device='wlan0', form=Mock(), _connect_finished=Mock(),
                                         ssid_entry=Mock(get_text=Mock(return_value='Office')))
                with patch.object(settings.threading, 'Thread') as thread, patch.object(settings.GLib, 'idle_add'), \
                     patch.object(settings, 'wait_for_wifi_operation'), \
                     patch.object(settings, 'terminal_network_request', return_value={}) as api:
                    settings.PasswordEditor.connect_wifi(editor, None)
                    thread.call_args.kwargs['target']()
                if True in profiles:
                    api.assert_called_once_with('network/known-wifi', {
                        'action': 'connect', 'uuid': 'open', 'device': 'wlan0', 'password': '',
                    }, timeout=15)
                else:
                    api.assert_called_once_with('network/apply', {
                        'type': 'wifi', 'device': 'wlan0', 'mode': 'dhcp', 'ssid': 'Office', 'password': '',
                        'hidden': True, 'autoConfirm': True,
                    }, timeout=15)

    def test_forget_requires_explicit_confirmation(self):
        with patch.object(settings.GLib, 'idle_add'):
            root = settings.Settings()
            root.show_all()
            root.activate(None, 'network')
            root.network_window.open_wifi()
        try:
            chooser = root.network_window.wifi_window
            chooser.show_saved_networks('wlan0', [
                {'uuid': 'profile-id', 'ssid': 'Office', 'active': True},
                {'uuid': 'other', 'ssid': 'Guest'},
            ], 'profile-id')
            chooser.open_saved_networks()
            manager = chooser.saved_window
            row = manager.rows['profile-id']
            forget = row.get_children()[-1]
            with patch.object(chooser, '_run_profile_action') as run:
                forget.clicked()
                panel = manager.inline_panel
                self.assertIs(root.active_page(), manager)
                self.assertEqual(manager.list_box.get_children()[:2], [row, panel])
                self.assertIn('断开该 Wi-Fi', panel.get_children()[0].get_text())
                run.assert_not_called()
                root.go_back()
                self.assertIs(root.active_page(), manager)
                self.assertIsNone(manager.inline_panel)
                run.assert_not_called()
                forget.clicked()
                manager.inline_panel.get_children()[-1].get_children()[-1].clicked()
                run.assert_called_once_with('forget', 'profile-id', 'Office', confirm_active=True)
                self.assertIsNone(manager.inline_panel)
                self.assertIs(root.active_page(), manager)
        finally:
            root.destroy()

    def test_connection_uses_server_result_after_rollback(self):
        initial = {'pending': True, 'token': 'token', 'expiresInSeconds': 15}
        with patch.object(settings, 'terminal_network_request', return_value={'result': 'failed', 'message': 'Wi-Fi 连接失败。维护热点已恢复。'}) as api, \
             patch.object(settings.time, 'sleep'):
            with self.assertRaisesRegex(RuntimeError, '连接失败'):
                settings.wait_for_wifi_operation(initial, lambda: False)
        api.assert_called_once_with('network/confirm?token=token', timeout=5)

    def test_reconnection_progress_reports_changes_until_verified(self):
        start = {'pending': True, 'operationStatus': 'applying', 'token': 'token'}
        restoring = dict(start, operationStatus='recovering')
        progress = Mock()
        with patch.object(settings, 'terminal_network_request',
                          side_effect=[start, restoring, {'result': 'rolled_back'}]), \
             patch.object(settings.time, 'sleep'):
            result = settings.wait_for_wifi_operation(start, lambda: False, progress)
        self.assertEqual([call.args[0] for call in progress.call_args_list], [start, restoring])
        self.assertEqual(result['result'], 'rolled_back')


if __name__ == '__main__':
    unittest.main()
