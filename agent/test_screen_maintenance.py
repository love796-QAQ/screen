import importlib.util
import json
from pathlib import Path
import tempfile
import unittest
import shutil
import subprocess
from unittest.mock import patch
from types import SimpleNamespace

spec = importlib.util.spec_from_file_location('maintenance', Path(__file__).with_name('screen-maintenance.py'))
maintenance = importlib.util.module_from_spec(spec)
spec.loader.exec_module(maintenance)


class MaintenanceTests(unittest.TestCase):
    def test_fixed_password_preserves_existing_hotspot_identity(self):
        with tempfile.TemporaryDirectory() as directory:
            state_path = Path(directory) / 'state.json'
            with patch.object(maintenance, 'STATE', state_path):
                first = maintenance.load_state()
                self.assertEqual(first['password'], 'zyxkj1688')
                self.assertTrue(first['ssid'].startswith('Screen-'))
                old = dict(first, password='old-random-password', interface='wlan0')
                state_path.write_text(json.dumps(old))
                migrated = maintenance.load_state()
                self.assertEqual(migrated, dict(old, password='zyxkj1688'))
                self.assertEqual(json.loads(state_path.read_text()), migrated)
                with patch.object(maintenance, 'atomic_json') as write:
                    self.assertEqual(maintenance.load_state(), migrated)
                    write.assert_not_called()

    def test_existing_active_hotspot_password_is_applied_without_renaming(self):
        state = {'uuid': 'existing-ap', 'ssid': 'Screen-123abc', 'password': 'zyxkj1688'}
        with patch.object(maintenance, 'nm', side_effect=['existing-ap', 'old-password', '', '']) as nm, patch.object(maintenance, 'active_interface', return_value='wlan0'):
            maintenance.synchronize_ap_password(state)
            self.assertEqual(nm.call_args_list[2].args, ('connection', 'modify', 'uuid', 'existing-ap', 'wifi-sec.psk', 'zyxkj1688'))
            self.assertEqual(nm.call_args_list[3].args, ('connection', 'up', 'uuid', 'existing-ap', 'ifname', 'wlan0'))
        with patch.object(maintenance, 'nm', side_effect=['existing-ap', 'zyxkj1688']) as nm:
            maintenance.synchronize_ap_password(state)
            self.assertEqual(nm.call_count, 2)
        with patch.object(maintenance, 'nm', return_value='') as nm:
            maintenance.synchronize_ap_password(state)
            nm.assert_called_once()

    def test_isolation_rules_pass_real_nft_parser(self):
        nft, unshare = shutil.which('nft'), shutil.which('unshare')
        if not nft or not unshare:
            self.skipTest('nft and unshare required for parser integration test')
        probe = subprocess.run([unshare, '-n', 'true'], capture_output=True)
        if probe.returncode:
            self.skipTest('network namespace permission required')
        calls = []
        with patch.object(maintenance.subprocess, 'run', return_value=SimpleNamespace(returncode=1)), patch.object(maintenance, 'command', side_effect=lambda *a, **kw: calls.append(kw['data'])):
            maintenance.isolated_rules('wlan0')
        parsed = subprocess.run([unshare, '-n', nft, '-c', '-f', '-'], input=calls[0], text=True, capture_output=True)
        self.assertEqual(parsed.returncode, 0, parsed.stderr)

    def test_forward_policy_drops_both_directions_without_nat(self):
        calls = []
        with patch.object(maintenance.subprocess, 'run', return_value=SimpleNamespace(returncode=0)), patch.object(maintenance, 'command', side_effect=lambda *a, **kw: calls.append((a, kw))):
            maintenance.isolated_rules('wlan0')
        rules = calls[0][1]['data']
        self.assertIn('iifname "wlan0" drop', rules)
        self.assertIn('oifname "wlan0" drop', rules)
        self.assertNotIn('masquerade', rules)
        self.assertNotIn('bridge', rules)
        self.assertTrue(rules.startswith('delete table inet screen_maintenance\n'))

    def test_interface_injection_rejected_before_commands(self):
        with patch.object(maintenance, 'command') as command:
            with self.assertRaises(ValueError):
                maintenance.isolated_rules('wlan0"; accept;')
            command.assert_not_called()

    def test_no_ap_hardware_does_not_change_connections(self):
        with patch.object(maintenance, 'load_state', return_value={}), patch.object(maintenance, 'active_interface', return_value=''), patch.object(maintenance, 'interfaces', return_value=[{'name': 'wlan0', 'ap': False}]), patch.object(maintenance, 'nm') as nm:
            with self.assertRaises(ValueError):
                maintenance.start_ap('wlan0')
            nm.assert_not_called()

    def test_subnet_conflict_blocks_ap_before_network_changes(self):
        output = '[{"ifname":"eth0","addr_info":[{"local":"192.168.50.2","prefixlen":24}]}]'
        with patch.object(maintenance, 'load_state', return_value={}), patch.object(maintenance, 'active_interface', return_value=''), patch.object(maintenance, 'interfaces', return_value=[{'name': 'wlan0', 'ap': True}]), patch.object(maintenance, 'command', return_value=output), patch.object(maintenance, 'nm') as nm:
            with self.assertRaises(ValueError):
                maintenance.start_ap('wlan0')
            nm.assert_not_called()

    def test_stop_suppresses_automatic_restart(self):
        with patch.object(maintenance, 'load_state', return_value={}), patch.object(maintenance, 'active_interface', return_value=''), patch.object(maintenance, 'stop_dhcp'), patch.object(maintenance, 'remove_rules'):
            maintenance.AUTO = True
            maintenance.stop_ap()
            self.assertFalse(maintenance.AUTO)

    def check_policy(self, status, active='', pending=False, offline_since=0, was_connected=False):
        from contextlib import ExitStack
        with ExitStack() as stack:
            stack.enter_context(patch.object(maintenance, 'AUTO', True))
            stack.enter_context(patch.object(maintenance, 'OFFLINE_SINCE', offline_since))
            stack.enter_context(patch.object(maintenance, 'WIFI_CONNECTING', False))
            stack.enter_context(patch.object(maintenance, 'WIFI_CONNECTED', was_connected))
            stack.enter_context(patch.object(maintenance.time, 'monotonic', return_value=100))
            stack.enter_context(patch.object(maintenance, 'load_state', return_value={}))
            stack.enter_context(patch.object(maintenance, 'active_interface', return_value=active))
            stack.enter_context(patch.object(maintenance, 'nm', return_value=status))
            stack.enter_context(patch.object(maintenance, 'interfaces', return_value=[{'name': 'wlan0', 'ap': True, 'state': 'disconnected'}]))
            stack.enter_context(patch.object(maintenance, 'network_change_pending', return_value=pending))
            mocks = {name: stack.enter_context(patch.object(maintenance, name)) for name in ['start_ap', 'stop_ap', 'ensure_dhcp', 'stop_dhcp', 'remove_rules']}
            mocks['_delay'] = maintenance.monitor_once()
            return mocks

    def test_boot_starts_ap_with_or_without_ethernet(self):
        for status in ['eth0:ethernet:connected\nwlan0:wifi:disconnected', 'eth0:ethernet:disconnected\nwlan0:wifi:disconnected']:
            with self.subTest(status=status):
                calls = self.check_policy(status)
                calls['start_ap'].assert_called_once_with()

    def test_ethernet_changes_keep_active_hotspot(self):
        for wired in ['connected', 'disconnected']:
            calls = self.check_policy(f'eth0:ethernet:{wired}\nwlan0:wifi:connected', active='wlan0')
            calls['ensure_dhcp'].assert_called_once_with('wlan0')
            calls['stop_ap'].assert_not_called()
            calls['start_ap'].assert_not_called()

    def test_wifi_connected_shuts_down_hotspot_even_on_other_radio(self):
        calls = self.check_policy('wlan0:wifi:connected\nwlan1:wifi:connected', active='wlan0')
        calls['stop_ap'].assert_called_once_with(automatic=True)
        calls['start_ap'].assert_not_called()

    def test_wifi_switch_or_pending_checkpoint_does_not_restart_ap(self):
        for status, pending in [('wlan0:wifi:connected', False), ('wlan0:wifi:connecting (prepare)', False), ('wlan0:wifi:disconnected', True)]:
            calls = self.check_policy(status, pending=pending)
            calls['start_ap'].assert_not_called()

    def test_wifi_loss_grace_then_ap_recovers_even_with_ethernet(self):
        status = 'eth0:ethernet:connected\nwlan0:wifi:disconnected'
        self.check_policy(status, offline_since=80)['start_ap'].assert_not_called()
        self.check_policy(status, offline_since=70)['start_ap'].assert_called_once_with()

    def test_automatic_shutdown_keeps_fallback_enabled(self):
        with patch.object(maintenance, 'AUTO', True), patch.object(maintenance, 'load_state', return_value={}), patch.object(maintenance, 'active_interface', return_value=''), patch.object(maintenance, 'stop_dhcp'), patch.object(maintenance, 'remove_rules'):
            maintenance.stop_ap(automatic=True)
            self.assertTrue(maintenance.AUTO)

    def test_failed_attempt_restores_ap_without_disconnect_grace(self):
        with tempfile.TemporaryDirectory() as directory:
            marker = Path(directory) / 'wifi-failed'
            marker.write_text(str(maintenance.time.time()))
            with patch.object(maintenance, 'WIFI_FAILURE', marker):
                self.check_policy('wlan0:wifi:disconnected', offline_since=100)['start_ap'].assert_called_once_with()
                self.assertFalse(marker.exists())

    def test_failed_attempt_still_respects_active_checkpoint(self):
        with tempfile.TemporaryDirectory() as directory:
            marker = Path(directory) / 'wifi-failed'
            marker.write_text(str(maintenance.time.time()))
            with patch.object(maintenance, 'WIFI_FAILURE', marker):
                self.check_policy('wlan0:wifi:disconnected', pending=True, offline_since=100)['start_ap'].assert_not_called()

    def test_disconnect_event_starts_full_thirty_seconds_after_long_idle(self):
        result = self.check_policy('wlan0:wifi:disconnected', offline_since=0, was_connected=True)
        result['start_ap'].assert_not_called()
        self.assertEqual(result['_delay'], 30)
        self.assertEqual(self.check_policy('wlan0:wifi:disconnected', offline_since=80)['_delay'], 10)

    def test_network_signal_filter_ignores_statistics(self):
        self.assertTrue(maintenance.network_signal_relevant('org.freedesktop.NetworkManager.Device', 'StateChanged', (30, 100, 0)))
        self.assertTrue(maintenance.network_signal_relevant('org.freedesktop.DBus.Properties', 'PropertiesChanged', ('org.freedesktop.NetworkManager.Device', {'State': 30}, [])))
        self.assertFalse(maintenance.network_signal_relevant('org.freedesktop.DBus.Properties', 'PropertiesChanged', ('org.freedesktop.NetworkManager.Device.Statistics', {'TxBytes': 1000}, [])))
        self.assertFalse(maintenance.network_signal_relevant('org.freedesktop.DBus.Properties', 'PropertiesChanged', ('org.freedesktop.NetworkManager.Device.Wireless', {'LastScan': 1000}, [])))

    def test_only_failure_and_checkpoint_files_wake_monitor(self):
        with patch.object(maintenance, 'NETWORK_EVENT') as event:
            maintenance.network_file_changed('/var/lib/screen-kiosk/maintenance-access.js')
            event.set.assert_not_called()
            maintenance.network_file_changed('/var/lib/screen-kiosk/temp', '/var/lib/screen-kiosk/network-pending.json')
            maintenance.network_file_changed('/var/lib/screen-kiosk/wifi-failed')
            self.assertEqual(event.set.call_count, 2)

    def test_recovery_timer_is_not_replaced_by_watchdog_interval(self):
        self.assertEqual(maintenance.monitor_delay(30), 30)
        self.assertEqual(maintenance.monitor_delay(0), 0)
        self.assertEqual(maintenance.monitor_delay(None), 60)
        self.assertEqual(maintenance.monitor_delay(90), 60)

    def test_idle_monitor_does_not_poll_every_five_seconds(self):
        from threading import Event
        waits = []
        stop = Event()
        def wait(delay):
            waits.append(delay)
            if len(waits) == 2:
                stop.set()
        with patch.object(maintenance, 'STOPPED', stop), patch.object(maintenance, 'NETWORK_EVENT') as event, patch.object(maintenance, 'monitor_once', return_value=None) as check, patch.object(maintenance, 'publish_access'):
            event.wait.side_effect = wait
            maintenance.monitor()
            self.assertEqual(waits, [0, 60])
            check.assert_called_once_with()

    def test_setup_qr_encodes_network_url_and_is_cached(self):
        with patch.dict(maintenance.QR_CACHE, {}, clear=True), patch.object(maintenance.subprocess, 'run', return_value=SimpleNamespace(returncode=0, stdout=b'png')) as run:
            url = 'http://192.168.1.75/#page=network'
            first = maintenance.qr_image(url)
            self.assertTrue(first.startswith('data:image/png;base64,'))
            self.assertEqual(maintenance.qr_image(url), first)
            run.assert_called_once()
            self.assertEqual(run.call_args.args[0][-1], url)


if __name__ == '__main__':
    unittest.main()
