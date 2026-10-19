import importlib.util
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
from types import SimpleNamespace

spec = importlib.util.spec_from_file_location('maintenance', Path(__file__).with_name('screen-maintenance.py'))
maintenance = importlib.util.module_from_spec(spec)
spec.loader.exec_module(maintenance)


class MaintenanceTests(unittest.TestCase):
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


if __name__ == '__main__':
    unittest.main()
