"""Saved-network behavior with mocked NMCLI; never changes host networking."""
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
    def test_scan_excludes_hotspot_and_adhoc_and_preserves_raw_ssid(self):
        def run(args, **kwargs):
            if 'UUID,TYPE,NAME' in args:
                value = 'home:802-11-wireless:Home\nap:802-11-wireless:AP\npeer:802-11-wireless:Peer\nwired:802-3-ethernet:Wired'
            elif '802-11-wireless.mode' in args:
                value = {'home': 'infrastructure', 'ap': 'ap', 'peer': 'adhoc'}[args[-1]]
            elif '802-11-wireless.ssid' in args:
                self.assertIn('no', args)
                value = 'Office:East'
            elif 'GENERAL.CON-UUID' in args:
                value = 'home'
            else:
                self.assertIn('IN-USE,SSID,SIGNAL,SECURITY', args)
                self.assertIn('yes', args)
                value = '*:Office\\:East:82:WPA2\n :Guest:45:--'
            return SimpleNamespace(returncode=0, stdout=value)
        chooser = SimpleNamespace(finish_scan=Mock(), show_saved_networks=Mock())
        with patch.object(settings, 'wifi_device', return_value='wlan0'), patch.object(settings.subprocess, 'run', side_effect=run), patch.object(settings.GLib, 'idle_add') as idle:
            settings.WifiChooser.scan_networks(chooser)
        self.assertEqual(idle.call_args_list[0].args, (chooser.show_saved_networks, 'wlan0', [('home', 'Office:East')], 'home'))
        args = idle.call_args.args
        self.assertEqual(args[1], 'wlan0')
        self.assertEqual(args[2], [{'ssid': 'Office:East', 'signal': 82, 'security': 'WPA2', 'active': True}, {'ssid': 'Guest', 'signal': 45, 'security': '', 'active': False}])
        self.assertEqual(args[3:5], ([('home', 'Office:East')], 'home'))

    def test_scan_uses_explicit_active_marker_and_keeps_strongest_duplicate(self):
        rows = settings.parse_wifi_scan(' :Home:99:WPA2\n*:Home:40:WPA2\n :Guest:80:--\n : Office\\:East :20:WPA2')
        self.assertEqual(rows[0], {'ssid': 'Home', 'signal': 99, 'security': 'WPA2', 'active': True})
        self.assertFalse(rows[1]['active'])
        self.assertEqual(rows[-1]['ssid'], ' Office:East ')

    def test_refresh_after_connect_keeps_cached_networks_without_scanning(self):
        chooser = SimpleNamespace(finish_scan=Mock(), show_saved_networks=Mock())
        cached = [{'ssid': 'Office', 'signal': 82, 'security': 'WPA2', 'active': True}]
        with patch.object(settings, 'wifi_device', return_value='wlan0'), \
             patch.object(settings.subprocess, 'run', return_value=SimpleNamespace(returncode=0, stdout='')) as nmcli, \
             patch.object(settings.GLib, 'idle_add') as idle:
            settings.WifiChooser.scan_networks(chooser, cached, 'Connected')
        self.assertTrue(all('--rescan' not in call.args[0] for call in nmcli.call_args_list))
        self.assertEqual(idle.call_args.args, (chooser.finish_scan, 'wlan0', cached, [], '', 'Connected'))

    def test_scan_timeout_still_publishes_saved_networks_first(self):
        def run(args, **kwargs):
            if 'UUID,TYPE,NAME' in args:
                value = 'home:802-11-wireless:Home'
            elif '802-11-wireless.mode' in args:
                value = 'infrastructure'
            elif '802-11-wireless.ssid' in args:
                value = 'Home'
            elif 'GENERAL.CON-UUID' in args:
                value = 'home'
            else:
                raise settings.subprocess.TimeoutExpired(args, 20)
            return SimpleNamespace(returncode=0, stdout=value)
        chooser = SimpleNamespace(finish_scan=Mock(), show_saved_networks=Mock())
        with patch.object(settings, 'wifi_device', return_value='wlan0'), patch.object(settings.subprocess, 'run', side_effect=run), patch.object(settings.GLib, 'idle_add') as idle:
            settings.WifiChooser.scan_networks(chooser)
        self.assertEqual(idle.call_args_list[0].args, (chooser.show_saved_networks, 'wlan0', [('home', 'Home')], 'home'))
        self.assertEqual(idle.call_args.args[1:5], ('wlan0', [], [('home', 'Home')], 'home'))
        self.assertIn('超时', idle.call_args.args[-1])

    def test_forget_requires_explicit_confirmation(self):
        chooser = SimpleNamespace(_run_profile_action=Mock(), saved_window=Mock())
        panel, page, button = Mock(), Mock(), Mock()
        page.get_children.return_value = [panel]
        with patch.object(settings, 'InfoWindow', return_value=page) as info, patch.object(settings.Gtk, 'Button', return_value=button):
            settings.WifiChooser.confirm_forget(chooser, None, 'profile-id', 'Office')
        info.assert_called_once()
        self.assertIs(info.call_args.args[0], chooser.saved_window)
        page.show_all.assert_called_once()
        chooser._run_profile_action.assert_not_called()
        # Leaving the confirmation page never executes the destructive action.
        page.destroy()
        chooser._run_profile_action.assert_not_called()
        # Only activating the explicit confirm button forgets the profile.
        callback = button.connect.call_args.args[1]
        callback()
        chooser._run_profile_action.assert_called_once_with('忘记', ['nmcli', 'connection', 'delete', 'uuid', 'profile-id'])


if __name__ == '__main__':
    unittest.main()
