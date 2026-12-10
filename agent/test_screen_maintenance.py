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
    def test_ntp_server_saves_only_one_valid_address(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'ntp.conf'
            with patch.object(maintenance, 'NTP_CONFIG', path), patch.object(subprocess, 'run') as run:
                for value in ('https://ntp.example.org', 'ntp.example.org pool.example.org', 'x\nNTP=y'):
                    with self.assertRaises(ValueError):
                        maintenance.set_ntp_server(value)
                run.assert_not_called()
                maintenance.set_ntp_server('172.21.96.8')
                self.assertEqual(path.read_text(), '[Time]\nNTP=\nNTP=172.21.96.8\n')

    def test_ntp_server_restores_previous_configuration_on_restart_failure(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'ntp.conf'
            path.write_text('[Time]\nNTP=previous.example.org\n')
            with patch.object(maintenance, 'NTP_CONFIG', path), patch.object(
                subprocess, 'run', side_effect=[subprocess.CalledProcessError(1, 'systemctl'), None]
            ):
                with self.assertRaisesRegex(RuntimeError, '已恢复原配置'):
                    maintenance.set_ntp_server('new.example.org')
            self.assertEqual(path.read_text(), '[Time]\nNTP=previous.example.org\n')

    def test_interface_arp_policy_is_idempotent_and_preserves_stricter_values(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            values = {
                'enp2s0': {'arp_ignore': '0', 'arp_announce': '0'},
                'wlp1s0': {'arp_ignore': '2', 'arp_announce': '1'},
                'docker0': {'arp_ignore': '0', 'arp_announce': '0'},
            }
            for name, settings in values.items():
                interface = root / name
                interface.mkdir()
                for setting, value in settings.items():
                    (interface / setting).write_text(value)
            writes = []
            original_write = Path.write_text
            def record_write(path, data, *args, **kwargs):
                writes.append(path)
                return original_write(path, data, *args, **kwargs)
            with patch.object(Path, 'write_text', new=record_write):
                maintenance.ensure_interface_arp_policy(['enp2s0', 'wlp1s0'], root)
                maintenance.ensure_interface_arp_policy(['enp2s0', 'wlp1s0'], root)
            self.assertEqual(len(writes), 3)
            self.assertEqual((root / 'enp2s0/arp_ignore').read_text(), '1')
            self.assertEqual((root / 'enp2s0/arp_announce').read_text(), '2')
            self.assertEqual((root / 'wlp1s0/arp_ignore').read_text(), '2')
            self.assertEqual((root / 'wlp1s0/arp_announce').read_text(), '2')
            self.assertEqual((root / 'docker0/arp_ignore').read_text(), '0')
            self.assertEqual((root / 'docker0/arp_announce').read_text(), '0')

    def source_route_fixture(self, ethernet='192.168.1.100', wifi='192.168.1.86', wifi_up=True):
        state = {
            'devices': [
                {'ifname': 'enp2s0', 'ifindex': 2, 'addr_info': [{'local': ethernet, 'prefixlen': 24}]},
                {'ifname': 'wlp1s0', 'ifindex': 3, 'addr_info': ([{'local': wifi, 'prefixlen': 24}] if wifi else [])},
            ],
            'routes': [
                {'dst': '192.168.1.0/24', 'dev': 'enp2s0', 'table': 'main', 'protocol': 'kernel'},
                {'dst': '192.168.1.0/24', 'dev': 'wlp1s0', 'table': 'main', 'protocol': 'kernel'},
                {'dst': 'default', 'dev': 'wlp1s0', 'gateway': '192.168.1.1', 'table': 'main', 'protocol': 'dhcp'},
            ],
            'rules': [],
            'writes': [],
        }
        def nm(*args):
            return 'enp2s0:ethernet\nwlp1s0:wifi' if args[-2:] == ('device', 'status') else ''
        def command(*args, **kwargs):
            args = tuple(str(arg) for arg in args)
            state['writes'].append(args) if args[3:4] and args[3] in ('replace', 'add', 'del') else None
            if args[1:6] == ('-j', '-4', 'address', 'show'):
                return json.dumps(state['devices'])
            if args[1:7] == ('-j', '-4', 'route', 'show', 'table', 'all'):
                return json.dumps(state['routes'])
            if args[1:6] == ('-j', '-4', 'rule', 'show'):
                return json.dumps(state['rules'])
            if args[1:4] == ('-4', 'route', 'replace'):
                values = args[4:]
                route = {'dst': values[0], 'table': values[values.index('table') + 1],
                         'protocol': values[values.index('proto') + 1]}
                if 'dev' in values: route['dev'] = values[values.index('dev') + 1]
                if 'via' in values: route['gateway'] = values[values.index('via') + 1]
                state['routes'] = [r for r in state['routes'] if not (
                    str(r.get('table')) == route['table'] and r.get('dst', 'default') == route['dst']
                    and r.get('dev') == route.get('dev'))]
                state['routes'].append(route)
                return ''
            if args[1:4] == ('-4', 'rule', 'add'):
                values = args[4:]
                state['rules'].append({'priority': int(values[values.index('priority') + 1]),
                    'src': values[values.index('from') + 1].removesuffix('/32'),
                    'table': values[values.index('table') + 1],
                    'protocol': values[values.index('protocol') + 1]})
                return ''
            if args[1:4] == ('-4', 'rule', 'del'):
                values = args[4:]
                target = (int(values[values.index('priority') + 1]),
                          values[values.index('from') + 1].removesuffix('/32'),
                          values[values.index('table') + 1])
                state['rules'] = [r for r in state['rules'] if (int(r['priority']), r['src'], str(r['table'])) != target]
                return ''
            if args[1:4] == ('-4', 'route', 'del'):
                values = args[4:]
                target = (values[0], values[values.index('table') + 1])
                state['routes'] = [r for r in state['routes'] if not (
                    r.get('dst', 'default') == target[0] and str(r.get('table')) == target[1]
                    and r.get('protocol') == values[values.index('proto') + 1])]
                return ''
            raise AssertionError(args)
        return state, nm, command

    def test_overlapping_interfaces_get_independent_source_route_tables(self):
        state, nm, command = self.source_route_fixture()
        with patch.object(maintenance, 'is_physical_nm_device', return_value=True), patch.object(maintenance, 'ensure_interface_arp_policy'), patch.object(maintenance, 'nm', side_effect=nm), patch.object(maintenance, 'command', side_effect=command):
            maintenance.reconcile_source_routes()
        self.assertEqual({(r['dev'], r['table']) for r in state['routes'] if r.get('protocol') == '242'},
                         {('enp2s0', '50002'), ('wlp1s0', '50003'), ('wlp1s0', '50003')})
        self.assertEqual({(r['src'], r['table']) for r in state['rules']},
                         {('192.168.1.100', '50002'), ('192.168.1.86', '50003')})
        self.assertTrue(any(r.get('dst') == 'default' and r.get('gateway') == '192.168.1.1'
                            and r.get('dev') == 'wlp1s0' and r.get('table') == '50003'
                            for r in state['routes']))
        self.assertEqual(len(state['writes']), 5)

    def test_nm_ethernet_without_sysfs_device_is_excluded_as_virtual(self):
        state, _, command = self.source_route_fixture()
        state['devices'].append({'ifname': 'veth1234', 'ifindex': 9,
                                 'addr_info': [{'local': '192.168.1.120', 'prefixlen': 24}]})
        arp_names = []
        def nm(*args):
            return ('enp2s0:ethernet\nwlp1s0:wifi\nveth1234:ethernet'
                    if args[-2:] == ('device', 'status') else '')
        def record_arp_policy(names):
            arp_names.extend(names)
        with tempfile.TemporaryDirectory() as directory:
            sys_class_net = Path(directory)
            for name in ('enp2s0', 'wlp1s0'):
                (sys_class_net / name / 'device').mkdir(parents=True)
            with patch.object(maintenance, 'SYS_CLASS_NET', sys_class_net), \
                    patch.object(maintenance, 'ensure_interface_arp_policy', side_effect=record_arp_policy), \
                    patch.object(maintenance, 'nm', side_effect=nm), \
                    patch.object(maintenance, 'command', side_effect=command):
                maintenance.reconcile_source_routes()
        self.assertEqual(set(arp_names), {'enp2s0', 'wlp1s0'})
        self.assertFalse(any('veth1234' in write for write in state['writes']))
        self.assertFalse(any(r.get('dev') == 'veth1234' or r.get('table') == '50009'
                             for r in state['routes'] if r.get('protocol') == '242'))
        self.assertEqual({(r['src'], r['table']) for r in state['rules']},
                         {('192.168.1.100', '50002'), ('192.168.1.86', '50003')})

    def test_source_tables_preserve_specific_routes_and_retire_removed_routes(self):
        state, nm, command = self.source_route_fixture()
        state['routes'].append({'dst': '10.20.0.0/16', 'dev': 'wlp1s0',
                                'gateway': '192.168.1.254', 'table': 'main', 'protocol': 'dhcp'})
        with patch.object(maintenance, 'is_physical_nm_device', return_value=True), patch.object(maintenance, 'ensure_interface_arp_policy'), patch.object(maintenance, 'nm', side_effect=nm), patch.object(maintenance, 'command', side_effect=command):
            maintenance.reconcile_source_routes()
            self.assertTrue(any(r.get('dst') == '10.20.0.0/16' and r.get('table') == '50003'
                                and r.get('gateway') == '192.168.1.254' for r in state['routes']))
            writes = len(state['writes'])
            maintenance.reconcile_source_routes()
            self.assertEqual(len(state['writes']), writes)
            state['routes'] = [r for r in state['routes'] if not (
                r.get('dst') == '10.20.0.0/16' and r.get('table') == 'main')]
            maintenance.reconcile_source_routes()
            self.assertFalse(any(r.get('dst') == '10.20.0.0/16' for r in state['routes']))

    def test_no_overlap_and_stable_reconcile_do_not_write(self):
        state, nm, command = self.source_route_fixture(ethernet='192.168.2.100')
        with patch.object(maintenance, 'is_physical_nm_device', return_value=True), patch.object(maintenance, 'ensure_interface_arp_policy'), patch.object(maintenance, 'nm', side_effect=nm), patch.object(maintenance, 'command', side_effect=command):
            maintenance.reconcile_source_routes()
            self.assertEqual(state['writes'], [])
            state['devices'] = [dict(state['devices'][0], addr_info=[{'local': '192.168.1.100', 'prefixlen': 24}]),
                                state['devices'][1]]
            maintenance.reconcile_source_routes()
            writes = len(state['writes'])
            maintenance.reconcile_source_routes()
            self.assertEqual(len(state['writes']), writes)

    def test_address_change_and_disconnect_remove_only_stale_owned_state(self):
        state, nm, command = self.source_route_fixture()
        with patch.object(maintenance, 'is_physical_nm_device', return_value=True), patch.object(maintenance, 'ensure_interface_arp_policy'), patch.object(maintenance, 'nm', side_effect=nm), patch.object(maintenance, 'command', side_effect=command):
            maintenance.reconcile_source_routes()
            state['devices'][1]['addr_info'][0]['local'] = '192.168.1.87'
            maintenance.reconcile_source_routes()
            self.assertIn('192.168.1.87', [r.get('src') for r in state['rules']])
            self.assertNotIn('192.168.1.86', [r.get('src') for r in state['rules']])
            state['devices'][1]['addr_info'] = []
            maintenance.reconcile_source_routes()
        self.assertEqual(state['rules'], [])
        self.assertFalse(any(r.get('protocol') == '242' for r in state['routes']))
        self.assertTrue(any(r.get('protocol') == 'kernel' for r in state['routes']))

    def test_default_route_tracks_main_gateway_change_and_removal(self):
        state, nm, command = self.source_route_fixture()
        with patch.object(maintenance, 'is_physical_nm_device', return_value=True), patch.object(maintenance, 'ensure_interface_arp_policy'), patch.object(maintenance, 'nm', side_effect=nm), patch.object(maintenance, 'command', side_effect=command):
            maintenance.reconcile_source_routes()
            state['routes'] = [dict(route, gateway='192.168.1.254') if route.get('dst') == 'default'
                               and route.get('table') == 'main' else route for route in state['routes']]
            maintenance.reconcile_source_routes()
            defaults = [r for r in state['routes'] if r.get('protocol') == '242' and r.get('dst') == 'default']
            self.assertEqual([r['gateway'] for r in defaults], ['192.168.1.254'])
            state['routes'] = [r for r in state['routes'] if not (r.get('table') == 'main' and r.get('dst') == 'default')]
            maintenance.reconcile_source_routes()
        self.assertFalse(any(r.get('protocol') == '242' and r.get('dst') == 'default' for r in state['routes']))

    def test_foreign_reserved_table_or_priority_is_never_overwritten(self):
        for conflict in ('route', 'rule', 'rule_table'):
            state, nm, command = self.source_route_fixture()
            if conflict == 'route':
                state['routes'].append({'dst': '192.168.9.0/24', 'dev': 'other', 'table': 50002, 'protocol': 'static'})
            elif conflict == 'rule':
                state['rules'].append({'priority': 30002, 'src': '0.0.0.0/0', 'table': 'main', 'protocol': 'static'})
            else:
                state['rules'].append({'priority': 100, 'src': '0.0.0.0/0', 'table': '50002', 'protocol': 'static'})
            with self.subTest(conflict=conflict), patch.object(maintenance, 'is_physical_nm_device', return_value=True), patch.object(maintenance, 'ensure_interface_arp_policy'), patch.object(maintenance, 'nm', side_effect=nm), patch.object(maintenance, 'command', side_effect=command):
                with self.assertRaises(RuntimeError):
                    maintenance.reconcile_source_routes()
            self.assertEqual(state['writes'], [])

    def test_expired_or_implausible_checkpoint_does_not_hold_recovery(self):
        import datetime
        with tempfile.TemporaryDirectory() as directory:
            pending = Path(directory) / 'pending.json'
            with patch.object(maintenance, 'NETWORK_PENDING', pending):
                now = datetime.datetime.now(datetime.timezone.utc)
                for seconds, expected in [(120, True), (-1, False), (3600, False)]:
                    pending.write_text(json.dumps({'expiresAt': (now + datetime.timedelta(seconds=seconds)).isoformat()}))
                    self.assertEqual(maintenance.network_change_pending(), expected)

    def test_current_boot_checkpoint_uses_monotonic_deadline(self):
        with tempfile.TemporaryDirectory() as directory:
            pending = Path(directory) / 'pending.json'
            boot = Path(directory) / 'boot_id'
            boot.write_text('current-boot')
            pending.write_text(json.dumps({'bootID': 'current-boot', 'expiresBootMillis': 120000,
                                           'expiresAt': '1900-01-01T00:00:00Z'}))
            with patch.object(maintenance, 'NETWORK_PENDING', pending), patch.object(maintenance, 'BOOT_ID_FILE', boot), \
                    patch.object(maintenance.time, 'clock_gettime', return_value=100) as clock:
                self.assertTrue(maintenance.network_change_pending())
                clock.return_value = 121
                self.assertFalse(maintenance.network_change_pending())
                clock.return_value = 100
                boot.write_text('next-boot')
                self.assertFalse(maintenance.network_change_pending())

    def test_network_gate_serializes_writers_under_service_umask(self):
        import os
        with tempfile.TemporaryDirectory() as directory:
            gate = Path(directory) / 'network-operation.lock'
            with patch.object(maintenance, 'NETWORK_GATE', gate):
                old_umask = os.umask(0o077)
                try:
                    with maintenance.network_gate() as owned:
                        self.assertTrue(owned)
                        self.assertEqual(gate.stat().st_mode & 0o777, 0o640)
                        with maintenance.network_gate() as duplicate:
                            self.assertFalse(duplicate)
                    with maintenance.network_gate() as retried:
                        self.assertTrue(retried)
                finally:
                    os.umask(old_umask)

    def test_no_saved_wifi_does_not_scan_or_attempt_connection(self):
        with patch.object(maintenance, 'WIFI_RETRY_AT', 0), patch.object(maintenance, 'nm', return_value='ap:802-11-wireless:yes\neth:802-3-ethernet:yes') as call:
            self.assertEqual(maintenance.reconnect_saved_wifi({'uuid': 'ap'}), '')
            call.assert_called_once_with('-t', '-f', 'UUID,TYPE,AUTOCONNECT', 'connection', 'show')

    def reconnect_fixture(self, stack, *, scan='Office', active='wlan0', hidden=False, reachable=True, fail=False):
        from unittest.mock import Mock
        values = {'802-11-wireless.mode': 'infrastructure', '802-11-wireless.ssid': 'Office',
                  'connection.autoconnect-priority': '100', '802-11-wireless.hidden': 'yes' if hidden else 'no'}
        def nm(*args, **kwargs):
            if args[:3] == ('-t', '-f', 'UUID,TYPE,AUTOCONNECT'):
                return 'saved:802-11-wireless:yes\nap:802-11-wireless:yes\ndisabled:802-11-wireless:no'
            if 'list' in args:
                if isinstance(scan, Exception):
                    raise scan
                return scan
            if args[:2] == ('connection', 'up') and fail:
                raise RuntimeError('activation failed')
            if '802-11-wireless.ssid' in args:
                return values['802-11-wireless.ssid']
            if args[-1] == 'ap' and args[1] == '802-11-wireless.mode':
                return 'ap'
            return values.get(args[1], '')
        commands = Mock(side_effect=nm)
        fixtures = {'nm': commands, 'WIFI_PROFILE_RETRY': {}, 'WIFI_RETRY_AT': 0, 'WIFI_LAST_CONNECTED': '',
                    'interfaces': Mock(return_value=[{'name': 'wlan0', 'ap': True, 'state': 'connected' if active else 'disconnected'}]),
                    'active_interface': Mock(return_value=active), 'active_wifi': Mock(return_value=('', '')),
                    'network_change_pending': Mock(return_value=False), 'station_ready': Mock(return_value=reachable),
                    'checkpoint_create': Mock(return_value=('path', 'checkpoint')), 'checkpoint_command': Mock(),
                    'checkpoint_rollback': Mock(), 'DEADLINE': maintenance.threading.local()}
        for key, value in fixtures.items():
            stack.enter_context(patch.object(maintenance, key, value))
        return commands

    def test_saved_station_reconnects_from_ap_and_is_throttled(self):
        from contextlib import ExitStack
        with ExitStack() as stack:
            call = self.reconnect_fixture(stack)
            self.assertEqual(maintenance.reconnect_saved_wifi({'uuid': 'ap'}), 'connected')
            call.assert_any_call('connection', 'up', 'uuid', 'saved', 'ifname', 'wlan0', wait=60)
            count = call.call_count
            self.assertEqual(maintenance.reconnect_saved_wifi({'uuid': 'ap'}), '')
            self.assertEqual(call.call_count, count)

    def test_ap_scan_can_omit_saved_ssid_but_still_attempts_and_rolls_back(self):
        from contextlib import ExitStack
        for scan in ['Other', RuntimeError('scan unavailable')]:
            with self.subTest(scan=scan), ExitStack() as stack:
                call = self.reconnect_fixture(stack, scan=scan, fail=True)
                self.assertEqual(maintenance.reconnect_saved_wifi({'uuid': 'ap'}), 'failed')
                call.assert_any_call('connection', 'up', 'uuid', 'saved', 'ifname', 'wlan0', wait=60)
                maintenance.checkpoint_rollback.assert_called_once_with('path', 'checkpoint')
                self.assertGreater(maintenance.WIFI_PROFILE_RETRY['saved'], maintenance.time.monotonic())

    def test_saved_hidden_network_is_probed_without_broadcast_ssid(self):
        from contextlib import ExitStack
        with ExitStack() as stack:
            call = self.reconnect_fixture(stack, scan='Other', active='', hidden=True)
            self.assertEqual(maintenance.reconnect_saved_wifi({'uuid': 'ap'}), 'connected')
            call.assert_any_call('connection', 'up', 'uuid', 'saved', 'ifname', 'wlan0', wait=60)

    def test_manual_hotspot_does_not_release_its_only_radio_for_auto_reconnect(self):
        from contextlib import ExitStack
        with ExitStack() as stack:
            self.reconnect_fixture(stack)
            self.assertEqual(maintenance.reconnect_saved_wifi({'uuid': 'ap', 'manual': True}), '')
            maintenance.checkpoint_create.assert_not_called()

    def test_setup_address_tracks_lan_and_falls_back_to_hotspot(self):
        devices = [
            {'ifname': 'wlan0', 'addr_info': [{'local': '192.168.50.1'}]},
            {'ifname': 'eth0', 'addr_info': [{'local': '192.168.1.85'}]},
            {'ifname': 'wlan1', 'addr_info': [{'local': '192.168.2.85'}]},
            {'ifname': 'docker0', 'addr_info': [{'local': '172.17.0.1'}]},
        ]
        for network, expected in [
            ('wlan0:wifi:connected\neth0:ethernet:connected\nwlan1:wifi:connected', 'http://192.168.1.85/'),
            ('wlan0:wifi:connected\neth0:ethernet:disconnected\nwlan1:wifi:connected', 'http://192.168.2.85/'),
            ('wlan0:wifi:connected\neth0:ethernet:disconnected', ''),
        ]:
            with self.subTest(network=network), patch.object(maintenance, 'load_state', return_value={'ssid': 'test'}), patch.object(maintenance, 'interfaces', return_value=[]), patch.object(maintenance, 'active_interface', return_value='wlan0'), patch.object(maintenance, 'active_wifi', return_value=('station', 'infrastructure')), patch.object(maintenance, 'hotspot_ready', side_effect=bool), patch.object(maintenance, 'nm', return_value=network), patch.object(maintenance, 'command', return_value=json.dumps(devices)):
                value = maintenance.status()
                self.assertEqual(value['lanAddress'], expected)
                self.assertTrue(value['active'])
                self.assertEqual(value['address'], 'http://192.168.50.1/')

    def test_broadcasting_hotspot_can_be_unready_for_client_access(self):
        with patch.object(maintenance, 'load_state', return_value={'ssid': 'test'}), \
             patch.object(maintenance, 'interfaces', return_value=[{'ap': True}]), \
             patch.object(maintenance, 'active_interface', return_value='wlan0'), \
             patch.object(maintenance, 'hotspot_ready', return_value=False), \
             patch.object(maintenance, 'nm', return_value='wlan0:wifi:connected'), \
             patch.object(maintenance, 'command', return_value='[]'), patch.object(maintenance, 'ERROR', ''):
            value = maintenance.status()
        self.assertTrue(value['broadcasting'])
        self.assertFalse(value['active'])
        self.assertEqual(value['interface'], 'wlan0')
        self.assertIn('DHCP', value['error'])
        self.assertEqual(value['setupAddresses'], [])

    def test_setup_links_cover_wired_wireless_and_real_hotspot_addresses(self):
        addresses = [
            {'ifname': 'eth0', 'addr_info': [{'local': '192.168.1.85'}]},
            {'ifname': 'wlan0', 'addr_info': [{'local': '192.168.50.2'}]},
        ]
        cases = [
            ('eth0:ethernet:connected\nwlan0:wifi:connected', '', ['ethernet', 'wifi']),
            ('eth0:ethernet:connected\nwlan0:wifi:connected', 'wlan0', ['ethernet', 'hotspot']),
            ('eth0:ethernet:disconnected\nwlan0:wifi:connected', '', ['wifi']),
            ('eth0:ethernet:disconnected\nwlan0:wifi:connected', 'wlan0', ['hotspot']),
            ('eth0:ethernet:connected\nwlan0:wifi:disconnected', '', ['ethernet']),
            ('eth0:ethernet:disconnected\nwlan0:wifi:disconnected', '', []),
        ]
        for network, active, expected in cases:
            with self.subTest(expected=expected), patch.object(maintenance, 'load_state', return_value={'ssid': 'test'}), patch.object(maintenance, 'interfaces', return_value=[]), patch.object(maintenance, 'active_interface', return_value=active), patch.object(maintenance, 'active_wifi', return_value=('station', 'infrastructure')), patch.object(maintenance, 'hotspot_ready', side_effect=bool), patch.object(maintenance, 'nm', return_value=network), patch.object(maintenance, 'command', return_value=json.dumps(addresses)):
                links = maintenance.status()['setupAddresses']
                self.assertEqual([link['type'] for link in links], expected)
                if 'hotspot' in expected:
                    self.assertEqual(links[-1]['address'], 'http://192.168.50.2/')

    def test_ip_change_only_generates_the_changed_code_even_after_cache_churn(self):
        value = {'active': False, 'setupAddresses': [
            {'id': 'ethernet', 'type': 'ethernet', 'address': 'http://192.168.1.85/'},
            {'id': 'wireless', 'type': 'wifi', 'address': 'http://192.168.1.86/'},
        ]}
        generated = []
        def encode(args, **kwargs):
            generated.append(args[-1])
            return SimpleNamespace(returncode=0, stdout=args[-1].encode())
        with patch.object(maintenance, 'QR_CACHE', {}), patch.object(maintenance, 'status', side_effect=lambda: dict(value)), patch.object(maintenance.subprocess, 'run', side_effect=encode):
            first = maintenance.access_payload()['setupLinks']
            for suffix in range(90, 102):
                value['setupAddresses'][0]['address'] = f'http://192.168.1.{suffix}/'
                current = maintenance.access_payload()['setupLinks']
                self.assertEqual(current[1]['qr'], first[1]['qr'])
            wireless_url = first[1]['url']
            self.assertEqual(generated.count(wireless_url), 1)
            wired_code = current[0]['qr']
            value['setupAddresses'][1]['address'] = 'http://192.168.1.120/'
            current = maintenance.access_payload()['setupLinks']
            self.assertEqual(current[0]['qr'], wired_code)
            self.assertEqual(generated[-1], current[1]['url'])
            count = len(generated)
            maintenance.access_payload()
            self.assertEqual(len(generated), count)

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
        with patch.object(maintenance, 'AUTO', True), patch.object(maintenance, 'load_state', return_value={}), patch.object(maintenance, 'active_interface', return_value=''), patch.object(maintenance, 'stop_dhcp'), patch.object(maintenance, 'remove_rules'), patch.object(maintenance, 'atomic_json'):
            maintenance.AUTO = True
            maintenance.stop_ap()
            self.assertFalse(maintenance.AUTO)

    def check_policy(self, status, active='', pending=False, offline_since=0, was_connected=False, recovery='', automatic=True, manual=False, ready=True):
        from contextlib import ExitStack
        with ExitStack() as stack:
            stack.enter_context(patch.object(maintenance, 'AUTO', automatic))
            stack.enter_context(patch.object(maintenance, 'OFFLINE_SINCE', offline_since))
            stack.enter_context(patch.object(maintenance, 'WIFI_CONNECTING', False))
            stack.enter_context(patch.object(maintenance, 'WIFI_CONNECTED', was_connected))
            stack.enter_context(patch.object(maintenance.time, 'monotonic', return_value=100))
            stack.enter_context(patch.object(maintenance, 'load_state', return_value={'manual': manual}))
            stack.enter_context(patch.object(maintenance, 'station_ready', return_value=ready))
            stack.enter_context(patch.object(maintenance, 'active_interface', return_value=active))
            stack.enter_context(patch.object(maintenance, 'nm', return_value=status))
            stack.enter_context(patch.object(maintenance, 'interfaces', return_value=[{'name': 'wlan0', 'ap': True, 'state': 'disconnected'}]))
            stack.enter_context(patch.object(maintenance, 'network_change_pending', return_value=pending))
            reconnect = stack.enter_context(patch.object(maintenance, 'reconnect_saved_wifi', return_value=recovery))
            mocks = {name: stack.enter_context(patch.object(maintenance, name)) for name in ['start_ap', 'stop_ap', 'ensure_dhcp', 'stop_dhcp', 'remove_rules']}
            mocks['_delay'] = maintenance.monitor_once()
            mocks['reconnect'] = reconnect
            return mocks

    def test_saved_reconnect_is_independent_of_ethernet_and_restores_failed_ap(self):
        for wired in ['connected', 'disconnected']:
            status = f'eth0:ethernet:{wired}\nwlan0:wifi:connected'
            calls = self.check_policy(status, active='wlan0', recovery='connected')
            calls['stop_ap'].assert_called_once_with(automatic=True)
            calls = self.check_policy(status, active='wlan0', recovery='failed')
            calls['start_ap'].assert_called_once_with('wlan0', manual=False)
            calls = self.check_policy(status, active='wlan0', pending=True)
            calls['reconnect'].assert_not_called()

    def test_boot_starts_ap_with_or_without_ethernet(self):
        for status in ['eth0:ethernet:connected\nwlan0:wifi:disconnected', 'eth0:ethernet:disconnected\nwlan0:wifi:disconnected']:
            with self.subTest(status=status):
                calls = self.check_policy(status)
                calls['start_ap'].assert_called_once_with('wlan0')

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

    def test_station_without_ipv4_keeps_hotspot_available(self):
        calls = self.check_policy('wlan0:wifi:connected\nwlan1:wifi:connected', active='wlan0', ready=False)
        calls['stop_ap'].assert_not_called()
        calls['ensure_dhcp'].assert_called_once_with('wlan0')

    def test_manual_hotspot_off_keeps_saved_wifi_retry_enabled(self):
        calls = self.check_policy('wlan0:wifi:disconnected', automatic=False)
        calls['reconnect'].assert_called_once()
        calls['start_ap'].assert_not_called()

    def test_manual_hotspot_stays_up_with_station_on_other_radio(self):
        calls = self.check_policy('wlan0:wifi:connected\nwlan1:wifi:connected', active='wlan0', manual=True)
        calls['stop_ap'].assert_not_called()
        calls['ensure_dhcp'].assert_called_once_with('wlan0')

    def test_failed_hotspot_switch_checks_restored_station_access(self):
        devices = [{'name': 'wlan0', 'ap': True, 'state': 'connected'}]
        with patch.object(maintenance, 'load_state', return_value={'uuid': 'ap'}), \
                patch.object(maintenance, 'active_interface', return_value=''), \
                patch.object(maintenance, 'interfaces', return_value=devices), \
                patch.object(maintenance, 'active_wifi', return_value=('station', 'infrastructure')), \
                patch.object(maintenance, 'checkpoint_create', return_value=('dev', 'checkpoint')) as checkpoint, \
                patch.object(maintenance, 'start_ap', side_effect=RuntimeError('activation failed')), \
                patch.object(maintenance, 'checkpoint_rollback', side_effect=RuntimeError('rollback status 3')) as rollback, \
                patch.object(maintenance, 'restore_access', return_value={'recovery': 'previous'}) as verify, \
                patch.object(maintenance, 'DEADLINE', maintenance.threading.local()), patch.object(maintenance, 'atomic_json'):
            with self.assertRaisesRegex(ValueError, '会断开当前 Wi-Fi'):
                maintenance.start_manual_hotspot('wlan0', allow_disruption=False)
            checkpoint.assert_not_called()
            with self.assertRaisesRegex(RuntimeError, '已恢复原接入'):
                maintenance.start_manual_hotspot('wlan0', allow_disruption=True)
            rollback.assert_called_once_with('dev', 'checkpoint')
            verify.assert_called_once_with({'device': 'wlan0', 'previousProfile': 'station', 'previousHotspot': False})

    def test_ap_rollback_waits_for_dhcp_before_reporting_an_alternate_entry(self):
        operation = {'device': 'wlan0', 'previousProfile': 'ap', 'previousHotspot': True}
        with patch.object(maintenance, 'load_state', return_value={'uuid': 'ap'}), \
                patch.object(maintenance, 'active_interface', side_effect=['', 'wlan0', 'wlan0']), \
                patch.object(maintenance, 'ensure_dhcp') as dhcp, \
                patch.object(maintenance, 'hotspot_ready', side_effect=[False, True]), \
                patch.object(maintenance, 'DEADLINE', maintenance.threading.local()), \
                patch.object(maintenance, 'nm') as nm, patch.object(maintenance.time, 'sleep'):
            self.assertEqual(maintenance.restore_access(operation), {'recovery': 'previous'})
            self.assertEqual(dhcp.call_count, 2)
            nm.assert_not_called()

    def test_wifi_switch_or_pending_checkpoint_does_not_restart_ap(self):
        for status, pending in [('wlan0:wifi:connected', False), ('wlan0:wifi:connecting (prepare)', False), ('wlan0:wifi:disconnected', True)]:
            calls = self.check_policy(status, pending=pending)
            calls['start_ap'].assert_not_called()

    def test_wifi_loss_grace_then_ap_recovers_even_with_ethernet(self):
        status = 'eth0:ethernet:connected\nwlan0:wifi:disconnected'
        self.check_policy(status, offline_since=80)['start_ap'].assert_not_called()
        self.check_policy(status, offline_since=70)['start_ap'].assert_called_once_with('wlan0')

    def test_automatic_shutdown_keeps_fallback_enabled(self):
        with patch.object(maintenance, 'AUTO', True), patch.object(maintenance, 'load_state', return_value={}), patch.object(maintenance, 'active_interface', return_value=''), patch.object(maintenance, 'stop_dhcp'), patch.object(maintenance, 'remove_rules'):
            maintenance.stop_ap(automatic=True)
            self.assertTrue(maintenance.AUTO)

    def test_failed_attempt_restores_ap_without_disconnect_grace(self):
        with tempfile.TemporaryDirectory() as directory:
            marker = Path(directory) / 'wifi-failed'
            marker.write_text(str(maintenance.time.time()))
            with patch.object(maintenance, 'WIFI_FAILURE', marker):
                self.check_policy('wlan0:wifi:disconnected', offline_since=100)['start_ap'].assert_called_once_with('wlan0')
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
        failed_retry = self.check_policy('wlan0:wifi:disconnected', was_connected=True, recovery='failed')
        failed_retry['start_ap'].assert_not_called()
        self.assertEqual(failed_retry['_delay'], 30)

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
        from contextlib import nullcontext
        waits = []
        stop = Event()
        def wait(delay):
            waits.append(delay)
            if len(waits) == 2:
                stop.set()
        with patch.object(maintenance, 'network_gate', return_value=nullcontext(True)), patch.object(maintenance, 'network_change_pending', return_value=False), patch.object(maintenance, 'load_state'), patch.object(maintenance, 'synchronize_ap_password'), patch.object(maintenance, 'status'), patch.object(maintenance, 'STOPPED', stop), patch.object(maintenance, 'NETWORK_EVENT') as event, patch.object(maintenance, 'reconcile_source_routes'), patch.object(maintenance, 'monitor_once', return_value=None) as check, patch.object(maintenance, 'publish_access'):
            event.wait.side_effect = wait
            maintenance.monitor()
            self.assertEqual(waits, [0, 60])
            check.assert_called_once_with()

    def test_pending_confirmation_updates_routes_and_access_without_switching_network(self):
        from threading import Event
        from contextlib import nullcontext
        stop = Event()
        waits = []
        def wait(delay):
            waits.append(delay)
            if len(waits) == 2:
                stop.set()
        with patch.object(maintenance, 'network_gate', return_value=nullcontext(True)), \
             patch.object(maintenance, 'network_change_pending', return_value=True), \
             patch.object(maintenance, 'STOPPED', stop), patch.object(maintenance, 'NETWORK_EVENT') as event, \
             patch.object(maintenance, 'reconcile_source_routes') as reconcile, \
             patch.object(maintenance, 'synchronize_ap_password') as migrate, \
             patch.object(maintenance, 'monitor_once') as policy, \
             patch.object(maintenance, 'publish_access') as publish, \
             patch.object(maintenance, 'status', return_value={'active': False}) as status, \
             patch.object(maintenance, 'LAST_STATUS', None), patch.object(maintenance, 'ERROR', ''):
            event.wait.side_effect = wait
            maintenance.monitor()
            self.assertEqual(waits, [0, 2])
            reconcile.assert_called_once_with()
            publish.assert_called_once_with()
            status.assert_called_once_with()
            self.assertEqual(maintenance.LAST_STATUS, {'active': False})
            migrate.assert_not_called()
            policy.assert_not_called()

    def test_route_reconcile_error_does_not_block_policy_or_access_publish(self):
        from threading import Event
        from contextlib import nullcontext
        stop = Event()
        wait_count = []
        def wait(_delay):
            wait_count.append(1)
            if len(wait_count) == 2:
                stop.set()
        with patch.object(maintenance, 'network_gate', return_value=nullcontext(True)), patch.object(maintenance, 'network_change_pending', return_value=False), patch.object(maintenance, 'load_state'), patch.object(maintenance, 'synchronize_ap_password'), patch.object(maintenance, 'status'), patch.object(maintenance, 'STOPPED', stop), \
                patch.object(maintenance, 'NETWORK_EVENT') as event, \
                patch.object(maintenance, 'reconcile_source_routes', side_effect=RuntimeError('table conflict')) as reconcile, \
                patch.object(maintenance, 'monitor_once', return_value=None) as policy, \
                patch.object(maintenance, 'publish_access') as publish, \
                patch.object(maintenance, 'ERROR', ''):
            event.wait.side_effect = wait
            maintenance.monitor()
            reconcile.assert_called_once_with()
            policy.assert_called_once_with()
            publish.assert_called_once_with()
            self.assertEqual(maintenance.ERROR, 'table conflict')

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
