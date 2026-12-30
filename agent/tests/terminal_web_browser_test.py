"""Real browser UI checks against a loopback API fixture; never contacts devices."""
import datetime
import base64
import hashlib
import socket
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
from pathlib import Path
import re
import threading
import struct
import time
import unittest
import zlib
from playwright.sync_api import sync_playwright

WEB = Path(__file__).resolve().parents[1] / 'cmd/terminal-control/web'
POSTS = []
DISCONNECTS = []
CAPS = {'read': True, 'manage': True, 'input': True}
EXPIRY = (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(seconds=90)).isoformat()


def screen_fixture():
    def chunk(kind, payload):
        return struct.pack('!I', len(payload)) + kind + payload + struct.pack('!I', zlib.crc32(kind + payload))
    pixels = (b'\x00' + b'\x30\x60\x90' * 320) * 180
    return b'\x89PNG\r\n\x1a\n' + chunk(b'IHDR', struct.pack('!IIBBBBB', 320, 180, 8, 2, 0, 0, 0)) + chunk(b'IDAT', zlib.compress(pixels)) + chunk(b'IEND', b'')


class Handler(BaseHTTPRequestHandler):
    input_delay = 0
    network_pending = False
    network_auto = False
    network_result = 'connected'
    device_time_offset = 7 * 60 * 60 * 1000
    device_ntp_synchronized = False
    known_networks = []
    def log_message(self, *_args):
        pass

    def reply(self, value, content_type='application/json', headers=None):
        body = value if isinstance(value, bytes) else json.dumps(value).encode()
        self.send_response(200)
        self.send_header('Content-Type', content_type)
        for key, val in (headers or {}).items():
            self.send_header(key, val)
        self.send_header('Content-Length', str(len(body)))
        self.end_headers()
        try:
            self.wfile.write(body)
        except (BrokenPipeError, ConnectionAbortedError, ConnectionResetError):
            pass  # A browser context may close while its background read finishes.

    def do_GET(self):
        path = self.path.split('?', 1)[0]
        endpoint = path.split('/api/v1/terminal/')[-1]
        fixtures = {
            'updates': type(self).update_state,
            'capabilities': CAPS,
            'info': {'hostname': 'test-kiosk', 'terminalVersion': 'v1.1.0', 'agentVersion': '1.1.0', 'addresses': ['eth0: 192.168.1.90']},
            'kiosk': {'url': 'https://example.org'},
            'agent': {'url': 'https://ops.example.org', 'connectionStatus': 'connected', 'bindingStatus': 'bound'},
            'time': {'unixMillis': int(time.time() * 1000) + type(self).device_time_offset, 'timezone': 'Asia/Shanghai', 'ntpEnabled': True, 'ntpSynchronized': type(self).device_ntp_synchronized, 'ntpServer': 'ntp.aliyun.com'},
            'network': {
                'devices': [{'device': 'eth0', 'type': 'ethernet', 'state': 'connected', 'connection': 'Wired', 'ipv4': '192.168.1.90/24', 'gateway': '192.168.1.1', 'dns': ['1.1.1.1'], 'mode': 'dhcp'}, {'device': 'wlan0', 'type': 'wifi', 'state': 'connected', 'connection': 'Office', 'ssid': 'Office', 'wifiMode': 'infrastructure', 'ipv4': '192.168.1.91/24', 'dns': [], 'mode': 'dhcp'}],
                'activeInterfaces': [{'device': 'eth0', 'wifi': False, 'addresses': ['192.168.1.90/24'], 'masks': ['255.255.255.0'], 'gateways': ['192.168.1.1'], 'dns': ['1.1.1.1']}],
            },
            'network/wifi': {'networks': [{'ssid': 'Office <safe>', 'signal': '85', 'security': 'WPA2', 'inUse': ''}]},
            'network/known-wifi': {'networks': type(self).known_networks},
            'network/hotspot': {'supported': True, 'interfaces': [{'name': 'wlan0', 'ap': True}], 'active': getattr(type(self), 'hotspot_active', False), 'ssid': 'Screen-test', 'address': 'http://192.168.50.1/'},
            'network/confirm': {'pending': (type(self).network_pending or 'token=' in self.path) and not type(self).network_auto, 'applying': False, 'confirmationRequired': not type(self).network_auto, 'result': type(self).network_result if type(self).network_auto else '', 'token': 'a' * 32, 'expiresAt': EXPIRY},
        }
        if endpoint == 'remote/input-stream':
            self.input_stream()
        elif endpoint == 'remote/screen':
            image = screen_fixture()
            self.reply(image, 'image/png', {'X-Screen-Width': '1920', 'X-Screen-Height': '1080'})
        elif endpoint in fixtures:
            self.reply(fixtures[endpoint])
        else:
            name = path.rsplit('/', 1)[-1] or 'index.html'
            if name not in ('index.html', 'app.js', 'style.css'):
                self.send_error(404)
                return
            self.reply((WEB / name).read_bytes(), {'index.html': 'text/html; charset=utf-8', 'app.js': 'text/javascript', 'style.css': 'text/css'}[name])

    def input_stream(self):
        # Loopback-only fixture: keep reading ordered frames while an independent
        # writer delays execution acknowledgments to model WAN latency.
        accept = base64.b64encode(hashlib.sha1((self.headers['Sec-WebSocket-Key'] + '258EAFA5-E914-47DA-95CA-C5AB0DC85B11').encode()).digest()).decode()
        self.send_response(101)
        self.send_header('Upgrade', 'websocket')
        self.send_header('Connection', 'Upgrade')
        self.send_header('Sec-WebSocket-Accept', accept)
        self.end_headers()
        import queue
        acknowledgments = queue.Queue()
        def writer():
            try:
                while True:
                    item = acknowledgments.get()
                    if item is None:
                        return
                    if self.input_delay:
                        time.sleep(self.input_delay)
                    payload = json.dumps({'sequence': item['sequence'], 'sent': True}).encode()
                    self.wfile.write(bytes([0x81, len(payload)]) + payload)
                    self.wfile.flush()
            except (OSError, ValueError):
                pass
        threading.Thread(target=writer, daemon=True).start()
        try:
            while True:
                header = self.rfile.read(2)
                if len(header) < 2 or header[0] & 15 == 8:
                    return
                length = header[1] & 127
                if length == 126:
                    length = struct.unpack('!H', self.rfile.read(2))[0]
                if length == 127:
                    length = struct.unpack('!Q', self.rfile.read(8))[0]
                mask = self.rfile.read(4)
                data = self.rfile.read(length)
                if len(data) != length or len(mask) != 4:
                    return
                item = json.loads(bytes(val ^ mask[i % 4] for i, val in enumerate(data)))
                if item.get('action') != 'heartbeat':
                    POSTS.append(('remote/input', item))
                acknowledgments.put(item)
        except (ConnectionResetError, OSError):
            pass
        finally:
            acknowledgments.put(None)
            DISCONNECTS.append(time.monotonic())

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers.get('Content-Length', 0))))
        endpoint = self.path.split('/api/v1/terminal/')[-1]
        POSTS.append((endpoint, body))
        if endpoint == 'remote/input' and self.input_delay:
            time.sleep(self.input_delay)
        if endpoint.startswith('updates/'):
            action = endpoint.split('/')[-1]
            state = type(self).update_state
            if action == 'check':
                state.update(status='available', available=True, availableVersion='1.2.0', notes='Signed application update', totalBytes=1048576)
            elif action == 'download':
                state.update(status='downloaded', downloaded=True, progress=100)
            elif action == 'install':
                state.update(status='succeeded', currentVersion='1.2.0', available=False, downloaded=False)
            self.reply({'accepted': True})
        elif endpoint == 'time':
            ntp = body.get('source') == 'ntp'
            now = int(time.time() * 1000)
            value = now if ntp else body['unixMillis']
            type(self).device_time_offset = value - now
            type(self).device_ntp_synchronized = ntp
            self.reply({'unixMillis': value, 'timezone': 'Asia/Shanghai', 'ntpEnabled': True, 'ntpSynchronized': ntp, 'ntpServer': 'ntp.aliyun.com'})
        elif endpoint == 'network/apply' or endpoint == 'network/known-wifi' and body.get('action') == 'connect':
            type(self).network_auto = bool(body.get('autoConfirm')) or endpoint == 'network/known-wifi'
            type(self).network_pending = True
            self.reply({'pending': True, 'confirmationRequired': not type(self).network_auto, 'token': 'a' * 32, 'expiresAt': EXPIRY})
        elif endpoint == 'network/known-wifi':
            type(self).known_networks = [item for item in type(self).known_networks if item['uuid'] != body.get('uuid')]
            self.reply({'forgotten': True})
        elif endpoint == 'network/confirm':
            type(self).network_pending = False
            self.reply({'confirmed': body.get('confirmed', False)})
        elif endpoint == 'network/hotspot':
            if body.get('action') in ('start', 'stop'):
                type(self).hotspot_active = body['action'] == 'start'
            self.reply({'supported': True, 'interfaces': [{'name': 'wlan0', 'ap': True}], 'active': getattr(type(self), 'hotspot_active', False), 'ssid': 'Screen-test', 'password': 'test-password'})
        else:
            self.reply({'sent': True, 'confirmed': body.get('confirmed', False)})


class TerminalBrowserTest(unittest.TestCase):
    def test_agent_save_preserves_new_draft(self):
        pending = []
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page()
            page.route('**/api/v1/terminal/agent', lambda route: pending.append(route)
                       if route.request.method == 'PUT' else route.continue_())
            page.route('**/api/v1/terminal/jobs/*', lambda route: route.fulfill(
                json={'status': 'completed', 'message': '地址已保存'}))
            page.goto(self.url + '#page=maintenance')
            field = page.locator('#agentUrl')
            page.wait_for_function("document.getElementById('agentUrl').value === 'https://ops.example.org'")
            field.fill('192.0.2.10:18080')
            with page.expect_request(lambda request: request.method == 'PUT' and request.url.endswith('/agent')):
                page.locator('#saveAgent').click()
            field.fill('https://next.example.org')
            submitted = pending.pop()
            self.assertEqual(submitted.request.post_data_json['url'], '192.0.2.10:18080')
            submitted.fulfill(status=202, json={'id': 'agent-job', 'url': 'http://192.0.2.10:18080', 'message': '地址已保存'})
            page.locator('#agentStatus').filter(has_text='地址已保存').wait_for()
            self.assertEqual(field.input_value(), 'https://next.example.org')
            browser.close()

    def test_agent_address_can_be_cleared_and_set_again(self):
        address = 'https://ops.example.org'
        submitted = []
        job_message = ''

        def agent(route):
            nonlocal address, job_message
            if route.request.method == 'PUT':
                submitted.append(route.request.post_data_json['url'])
                address = submitted[-1]
                if address and '://' not in address:
                    address = 'http://' + address
                job_message = '运维平台地址已清空' if not address else '地址已保存'
                route.fulfill(status=202, json={'id': str(len(submitted)), 'url': address, 'message': job_message})
            else:
                connection = 'connected' if address else 'disconnected'
                binding = 'bound' if address else 'unknown'
                route.fulfill(json={'url': address, 'connectionStatus': connection, 'bindingStatus': binding})

        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page()
            page.route('**/api/v1/terminal/agent', agent)
            page.route('**/api/v1/terminal/jobs/*', lambda route: route.fulfill(json={
                'status': 'completed', 'message': job_message + '，Agent 重启请求已发送',
            }))
            page.goto(self.url + '#page=maintenance')
            field = page.locator('#agentUrl')
            status = page.locator('#agentStatus')
            page.wait_for_function("document.getElementById('agentUrl').value === 'https://ops.example.org'")
            field.fill('')
            page.locator('#saveAgent').click()
            status.filter(has_text='运维平台地址已清空，Agent 重启请求已发送').wait_for()
            page.locator('#agentConnectionState').filter(has_text='未连接').wait_for()
            self.assertEqual(field.input_value(), '')

            field.fill('192.168.1.85:18080')
            page.locator('#saveAgent').click()
            status.filter(has_text='地址已保存，Agent 重启请求已发送').wait_for()
            self.assertEqual(field.input_value(), 'http://192.168.1.85:18080')
            self.assertEqual(submitted, ['', '192.168.1.85:18080'])
            browser.close()

    def test_desktop_columns_expand_independently_without_arrow_controls(self):
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page(viewport={'width': 1440, 'height': 1000})
            page.goto(self.url + '#page=network')
            page.locator('#currentWifiStatus').filter(has_text='Office').wait_for()
            hotspot_top = page.locator('#hotspotCard').bounding_box()['y']
            page.locator('#netMode').select_option('static')
            page.locator('#netAddress').wait_for(state='visible')
            self.assertAlmostEqual(page.locator('#hotspotCard').bounding_box()['y'], hotspot_top, delta=1)
            wired_top = page.locator('#ethernetConfig').bounding_box()['y']
            page.locator('.parameter-details > summary').click()
            self.assertAlmostEqual(page.locator('#ethernetConfig').bounding_box()['y'], wired_top, delta=1)
            self.assertIn('收起详情', page.locator('.parameter-details > summary').evaluate("el => getComputedStyle(el, '::after').content"))
            browser.close()

    def test_application_update_requires_available_download_and_confirmation(self):
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page(viewport={'width': 390, 'height': 900})
            page.goto(self.url + '#page=maintenance')
            page.locator('#updateCurrent').filter(has_text='1.1.1').wait_for()
            self.assertTrue(page.locator('#downloadUpdate').is_disabled())
            self.assertTrue(page.locator('#installUpdate').is_disabled())
            page.locator('#checkUpdate').click()
            page.locator('#updateAvailable').filter(has_text='1.2.0').wait_for()
            self.assertTrue(page.locator('#installUpdate').is_disabled())
            page.locator('#downloadUpdate').click()
            page.wait_for_function("!document.getElementById('installUpdate').disabled")
            page.locator('#installUpdate').click()
            self.assertFalse(any(endpoint == 'updates/install' for endpoint, _ in POSTS))
            page.locator('#dismissInstallUpdate').click()
            page.locator('#installUpdate').click()
            page.locator('#confirmInstallUpdate').click()
            page.locator('#updateCurrent').filter(has_text='1.2.0').wait_for()
            self.assertTrue(any(endpoint == 'updates/install' and body['version'] == '1.2.0' for endpoint, body in POSTS))
            self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'), 390)
            browser.close()

    def select_network_view(self, page, name):
        targets = {'status': '#networkStatusCard', 'wifi': '#wifiConnectConfig', 'wireless': '#wifiConfig', 'wired': '#ethernetConfig', 'hotspot': '#hotspotCard'}
        if name == 'wireless' and not page.locator('#wifiParameters').evaluate('(node) => node.open'):
            page.locator('#wifiParameters > summary').click()
        page.locator(targets[name]).wait_for(state='visible')
        page.locator(targets[name]).scroll_into_view_if_needed()

    def select_maintenance_view(self, page, name):
        targets = {'platform': '#agentSection', 'updates': '#updatesSection', 'system': '#clockSection', 'browser': '#cacheSection'}
        page.locator(targets[name]).wait_for(state='visible')
        page.locator(targets[name]).scroll_into_view_if_needed()

    def setUp(self):
        global EXPIRY
        Handler.update_state = {'status': 'idle', 'currentVersion': '1.1.1', 'available': False, 'downloaded': False}
        EXPIRY = (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(seconds=60)).isoformat()
        Handler.hotspot_active = False
        Handler.network_pending = False
        Handler.network_auto = False
        Handler.network_result = 'connected'
        Handler.device_time_offset = 7 * 60 * 60 * 1000
        Handler.device_ntp_synchronized = False
        Handler.known_networks = [
            {'uuid': '11111111-1111-4111-8111-111111111111', 'ssid': 'Office', 'active': True, 'autoconnect': True},
            {'uuid': '22222222-2222-4222-8222-222222222222', 'ssid': 'Lab <safe>', 'active': False, 'autoconnect': True},
        ]

    @classmethod
    def setUpClass(cls):
        cls.server = ThreadingHTTPServer(('127.0.0.1', 0), Handler)
        threading.Thread(target=cls.server.serve_forever, daemon=True).start()
        cls.url = 'http://127.0.0.1:%d/api/v1/terminal-config/test/' % cls.server.server_port

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()
        cls.server.server_close()

    def test_network_status_shows_active_interfaces_and_keeps_wired_config(self):
        status = {
            'devices': [
                {'device': 'wlp1s0', 'type': 'wifi', 'state': 'connected', 'connection': 'screen-terminal-internal', 'ssid': 'Office', 'wifiMode': 'infrastructure'},
                {'device': 'enp2s0', 'type': 'ethernet', 'state': 'unavailable', 'ipv4Method': 'auto'},
            ],
            'activeInterfaces': [{'device': 'wlp1s0', 'wifi': True, 'addresses': ['192.168.1.85/24'], 'masks': ['255.255.255.0'], 'gateways': ['192.168.1.1']}],
            'systemDNS': ['192.168.1.1'],
        }
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page(viewport={'width': 390, 'height': 844})
            page.route('**/api/v1/terminal/network', lambda route: route.fulfill(json=status))
            page.goto(self.url + '#page=network')
            page.get_by_text('检测到 1 个活动网卡').wait_for()
            page.locator('#interfaceDetails > summary').click()
            details = page.locator('#networkDevices').inner_text()
            for value in ('wlp1s0', '已连接 Wi‑Fi', '192.168.1.85/24', '子网掩码', '255.255.255.0', '默认网关', '未获取到：DNS', '系统 DNS'):
                self.assertIn(value, details)
            for value in ('enp2s0', 'unavailable', 'screen-terminal-internal'):
                self.assertNotIn(value, details)
            self.assertEqual(page.locator('#currentWifiStatus').inner_text(), '已连接：Office')
            self.assertEqual(page.locator('#topIp').inner_text(), '192.168.1.85')
            self.assertIn('连接：未连接', page.locator('#connectionSummary').inner_text())
            self.assertEqual(page.locator('#netDevice').input_value(), 'enp2s0')
            self.assertEqual(page.locator('#netMode').input_value(), 'dhcp')
            browser.close()

    def test_wifi_status_updates_all_views_even_when_saved_list_cannot_refresh(self):
        profile = Handler.known_networks[0]['uuid']
        status = {
            'devices': [{'device': 'wlan0', 'type': 'wifi', 'state': 'connected', 'deviceState': '100 (connected)',
                         'activeProfile': profile, 'ssid': 'Office', 'wifiMode': 'infrastructure'}],
            'activeInterfaces': [{'device': 'wlan0', 'wifi': True, 'addresses': ['192.168.1.85/24']}],
        }
        fail_network = False
        fail_saved = False
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page()
            page.route('**/api/v1/terminal/network', lambda route: route.fulfill(status=503, body='network unavailable')
                       if fail_network else route.fulfill(json=status))
            page.route('**/api/v1/terminal/network/known-wifi*', lambda route: route.fulfill(status=503, body='saved list unavailable')
                       if fail_saved else route.continue_())
            page.route('**/api/v1/terminal/network/wifi*', lambda route: route.fulfill(json={'networks': [
                {'ssid': 'Office', 'signal': '80', 'security': 'WPA2'}]}))
            page.goto(self.url + '#page=network')
            page.locator('#wifiChoices').filter(has_text='当前连接').wait_for()
            page.locator('#openKnownWifi').click()
            row = page.locator('#knownWifiList .known-wifi-row').filter(has_text='Office')
            row.filter(has_text='已连接').wait_for()
            status['activeInterfaces'][0]['addresses'] = ['169.254.18.42/16']
            row.filter(has_text='暂无可用 IPv4').wait_for(timeout=9000)
            self.assertIn('暂无可用 IPv4', page.locator('#currentWifiStatus').text_content())
            fail_saved = True
            status['devices'][0].update(deviceState='30 (disconnected)', activeProfile='', ssid='')
            status['activeInterfaces'] = [{'device': 'eth0', 'wifi': False, 'addresses': ['192.168.1.86/24']}]
            row.filter(has_text='已保存').wait_for(timeout=9000)
            self.assertIn('尚未连接', page.locator('#currentWifiStatus').text_content())
            self.assertNotIn('当前连接', page.locator('#wifiChoices').text_content())
            self.assertEqual(page.locator('#topIp').text_content(), '192.168.1.86')
            page.locator('#closeKnownWifi').click()
            fail_network = True
            page.locator('#refreshNetwork').click()
            page.locator('#currentWifiStatus').filter(has_text='暂无法读取').wait_for()
            self.assertEqual(page.locator('#networkDevices').text_content(), '')
            self.assertEqual(page.locator('#topIp').text_content(), '暂无法读取')
            browser.close()

    def test_current_kiosk_url_uses_saved_response_without_overwriting_new_draft(self):
        pending = []
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page()
            page.route('**/api/v1/terminal/kiosk', lambda route: pending.append(route)
                       if route.request.method == 'PUT' else route.continue_())
            page.goto(self.url)
            page.locator('#currentUrl').filter(has_text='https://example.org').wait_for()
            field = page.locator('#kioskUrl')
            field.fill('https://submitted.example.org')
            with page.expect_request(lambda request: request.method == 'PUT' and request.url.endswith('/kiosk')):
                page.locator('#saveKiosk').click()
            field.fill('https://draft.example.org')
            submitted = pending.pop()
            self.assertEqual(submitted.request.post_data_json['url'], 'https://submitted.example.org')
            submitted.fulfill(json={'saved': True, 'url': 'https://submitted.example.org/'})
            page.locator('#currentUrl').filter(has_text='https://submitted.example.org/').wait_for()
            self.assertEqual(field.input_value(), 'https://draft.example.org')
            browser.close()

    def test_maintenance_read_failure_clears_previous_confirmed_status(self):
        Handler.update_state.update(status='downloaded', available=True, downloaded=True, availableVersion='1.2.0')
        Handler.device_ntp_synchronized = True
        fail = False
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page()
            for endpoint in ('updates', 'time'):
                page.route('**/api/v1/terminal/' + endpoint, lambda route: route.fulfill(status=503, body='unavailable')
                           if fail else route.continue_())
            page.goto(self.url + '#page=maintenance')
            page.locator('#updateAvailable').filter(has_text='1.2.0').wait_for()
            page.locator('#clockNtpState').filter(has_text='系统时钟已同步').wait_for()
            self.assertTrue(page.locator('#installUpdate').is_enabled())
            fail = True
            page.locator('#updateBadge').filter(has_text='状态未知').wait_for(timeout=9000)
            page.locator('#clockNtpState').filter(has_text='暂不可用').wait_for()
            self.assertTrue(page.locator('#installUpdate').is_disabled())
            browser.close()

    def test_network_refresh_updates_clean_fields_and_preserves_conflicting_drafts(self):
        values = {'wired': '192.0.2.30', 'wifi': '192.0.2.50', 'error': ''}
        scans = []

        def network(route):
            address = values['wired'] + '/24'
            devices = [{'device': 'eth0', 'type': 'ethernet', 'ipv4Method': 'manual', 'configuredIPv4': address},
                       {'device': 'wlan0', 'type': 'wifi', 'state': 'connected', 'ssid': 'Office'}]
            route.fulfill(json={'activeInterfaces': [{'device': 'eth0', 'addresses': [address]}],
                                'devices': [] if values['error'] else devices, 'configurationError': values['error']})

        def known(route):
            route.fulfill(json={'networks': [{'uuid': 'office', 'ssid': 'Office', 'active': True, 'ipv4Method': 'manual',
                                              'configuredIPv4': values['wifi'] + '/24'}]})

        def scan(route):
            scans.append(route.request.url)
            route.fulfill(json={'networks': []})

        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page(viewport={'width': 1440, 'height': 900})
            page.route('**/api/v1/terminal/network', network)
            page.route('**/api/v1/terminal/network/known-wifi*', known)
            page.route('**/api/v1/terminal/network/wifi*', scan)
            page.route('**/api/v1/terminal/network/hotspot', lambda route: route.fulfill(json={'supported': True, 'error': '热点错误'}))
            page.goto(self.url + '#page=network')
            page.locator('#wifiParameters > summary').click()
            page.wait_for_function("document.getElementById('wifiNetAddress').value === '192.0.2.50'")

            values.update(wired='192.0.2.31', wifi='192.0.2.51')
            page.locator('#refreshNetwork').click()
            page.wait_for_function("document.getElementById('wifiNetAddress').value === '192.0.2.51'")
            self.assertEqual(page.locator('#netAddress').input_value(), '192.0.2.31')
            page.locator('#netAddress').fill('192.0.2.39')
            page.locator('#wifiNetAddress').fill('192.0.2.59')

            values.update(wired='192.0.2.32', wifi='192.0.2.52')
            page.locator('#refreshNetwork').click()
            page.locator('#ethernetConfigConflict').wait_for()
            page.locator('#wifiConfigConflict').wait_for()
            self.assertEqual(page.locator('#netAddress').input_value(), '192.0.2.39')
            self.assertEqual(page.locator('#wifiNetAddress').input_value(), '192.0.2.59')
            page.locator('#ethernetReloadConfig').click()
            page.locator('#wifiReloadConfig').click()
            self.assertEqual(page.locator('#netAddress').input_value(), '192.0.2.32')
            self.assertEqual(page.locator('#wifiNetAddress').input_value(), '192.0.2.52')

            values.update(error='NetworkManager 暂时不可用')
            page.locator('#refreshNetwork').click()
            page.locator('#networkConfigurationError').wait_for()
            page.locator('#interfaceDetails > summary').click()
            self.assertIn('192.0.2.32/24', page.locator('#networkDevices').inner_text())
            self.assertTrue(page.locator('#applyNetwork').is_disabled())
            self.assertTrue(page.locator('#wifiApplyNetwork').is_disabled())
            self.assertIn('状态暂未确认', page.locator('#hotspotStatus').inner_text())
            self.assertIn('热点错误', page.locator('#hotspotNotice').inner_text())
            self.assertEqual(len(scans), 1)
            browser.close()

    def test_mobile_network_and_remote(self):
        POSTS.clear()
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page(viewport={'width': 390, 'height': 844})
            errors = []
            page.on('pageerror', lambda error: errors.append(str(error)))
            page.goto(self.url)
            page.wait_for_function("document.getElementById('topHostname').textContent === 'test-kiosk'")
            page.locator('[data-page="network"]').click()
            page.locator('#interfaceDetails > summary').click()
            page.locator('#networkDevices').filter(has_text='eth0').wait_for()
            self.select_network_view(page, 'wired')
            self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'), 390)
            page.locator('#netMode').select_option('static')
            page.locator('#netAddress').fill('192.168.1.91')
            page.locator('#netPrefix').fill('24')
            page.locator('#netGateway').fill('192.168.1.1')
            page.locator('#netDns').fill('1.1.1.1')
            page.locator('#applyNetwork').click()
            page.locator('#networkCheckpoint').wait_for(state='visible')
            self.assertFalse(any(endpoint == 'network/confirm' for endpoint, _ in POSTS))
            page.locator('#confirmNetwork').click()
            page.locator('#networkCheckpoint').wait_for(state='hidden')
            self.assertTrue(any(endpoint == 'network/confirm' and body['confirmed'] for endpoint, body in POSTS))
            self.select_network_view(page, 'hotspot')
            self.assertTrue(page.locator('#revealHotspot').is_disabled())
            page.locator('#startHotspot').click()
            page.wait_for_function("document.getElementById('hotspotMessage').textContent.includes('已开启')")
            start = next(body for endpoint, body in POSTS if endpoint == 'network/hotspot' and body.get('action') == 'start')
            self.assertEqual(start['interface'], 'wlan0')
            page.locator('#revealHotspot').click()
            page.locator('#hotspotCredentials').filter(has_text='test-password').wait_for()
            page.locator('#stopHotspot').click()
            page.locator('#hotspotCredentials').wait_for(state='hidden')
            page.wait_for_function("document.getElementById('revealHotspot').disabled")
            page.locator('[data-page="remote"]').click()
            if page.locator('#remoteMode').text_content() == '切换截图模式':
                page.locator('#remoteMode').click()
            page.locator('#remoteImage').wait_for(state='visible')
            page.locator('#remoteImage').click(position={'x': 60, 'y': 20})
            page.wait_for_timeout(650)
            click = next(body for endpoint, body in POSTS if endpoint == 'remote/input' and body.get('phase') == 'down')
            self.assertGreater(click['x'], 100)
            self.assertLess(click['x'], 1920)
            page.locator('[data-key="Tab"]').click()
            page.wait_for_timeout(100)
            self.assertTrue(any(endpoint == 'remote/input' and body.get('key') == 'Tab' for endpoint, body in POSTS))
            self.assertFalse(errors, errors)
            browser.close()

    def test_delayed_inactive_hotspot_read_cannot_hide_revealed_credentials(self):
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page(viewport={'width': 390, 'height': 844})
            delayed = []
            hold_next = [False]
            def hotspot_route(route):
                if route.request.method == 'GET' and hold_next[0]:
                    hold_next[0] = False
                    delayed.append(route)
                else:
                    route.continue_()
            page.route('**/api/v1/terminal/network/hotspot', hotspot_route)
            page.goto(self.url + '#page=network')
            page.locator('#startHotspot').wait_for()
            page.wait_for_function("!document.getElementById('startHotspot').disabled")
            hold_next[0] = True
            page.locator('#interfaceDetails > summary').click()
            page.locator('#refreshNetwork').click()
            page.wait_for_timeout(100)
            self.assertEqual(len(delayed), 1)
            page.locator('#startHotspot').click()
            page.wait_for_function("!document.getElementById('revealHotspot').disabled")
            page.locator('#revealHotspot').click()
            page.locator('#hotspotCredentials').filter(has_text='test-password').wait_for()
            delayed.pop().fulfill(status=200, content_type='application/json', body=json.dumps({'supported': True, 'interfaces': [{'name': 'wlan0', 'ap': True}], 'active': False, 'ssid': 'Screen-test'}))
            page.wait_for_timeout(200)
            self.assertTrue(page.locator('#hotspotCredentials').is_visible())
            self.assertIn('test-password', page.locator('#hotspotCredentials').inner_text())
            self.assertIn('已开启', page.locator('#hotspotStatus').inner_text())
            browser.close()

    def test_hotspot_can_be_stopped_while_client_access_recovers(self):
        status = {'supported': True, 'active': False, 'broadcasting': True, 'ssid': 'Screen-test',
                  'interface': 'wlan0', 'interfaces': [{'name': 'wlan0', 'ap': True, 'state': 'connected'}]}
        actions = []
        def hotspot_route(route):
            if route.request.method == 'POST':
                actions.append(route.request.post_data_json['action'])
                status['broadcasting'] = False
            route.fulfill(json=status)
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page()
            page.route('**/api/v1/terminal/network/hotspot', hotspot_route)
            page.goto(self.url + '#page=network')
            page.locator('#hotspotStatus').filter(has_text='接入恢复中').wait_for()
            self.assertTrue(page.locator('#startHotspot').is_disabled())
            self.assertTrue(page.locator('#revealHotspot').is_disabled())
            page.locator('#stopHotspot').click()
            page.locator('#hotspotStatus').filter(has_text='已关闭').wait_for()
            self.assertEqual(actions, ['stop'])
            browser.close()

    def test_direct_ip_confirmation_fragment_recovery_without_link_button(self):
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page(viewport={'width': 390, 'height': 844})
            origin = self.url.split('/api/v1/terminal-config/')[0]
            page.goto(origin + '/#network-token=' + 'a' * 32)
            page.locator('#networkCheckpoint').wait_for(state='visible')
            self.assertTrue(page.locator('#page-network').is_visible())
            self.assertEqual(page.evaluate('location.hash'), '')
            self.assertEqual(page.locator('#newAddressLink, #checkpointLink').count(), 0)
            page.reload()
            page.locator('#confirmNetwork').wait_for(state='visible')
            browser.close()

    def test_readonly_permissions_and_desktop(self):
        CAPS.update(manage=False, input=False)
        try:
            with sync_playwright() as p:
                browser = p.chromium.launch()
                page = browser.new_page(viewport={'width': 1366, 'height': 900})
                page.goto(self.url)
                page.locator('#readonlyNotice').wait_for(state='visible')
                self.assertTrue(page.locator('[data-page="remote"]').is_hidden())
                page.locator('[data-page="network"]').click()
                page.locator('#interfaceDetails > summary').click()
                page.locator('#networkDevices').filter(has_text='eth0').wait_for()
                self.assertTrue(page.locator('#applyNetwork').is_hidden() or page.locator('#applyNetwork').is_disabled())
                # This read-only capability set hides the whole maintenance
                # primary tab; the clock controls must not leak into network.
                self.assertTrue(page.locator('[data-page="maintenance"]').is_hidden())
                self.assertTrue(page.locator('#syncClock').is_hidden())
                self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'), 1366)
                browser.close()
        finally:
            CAPS.update(manage=True, input=True)

    def test_cards_details_preserve_drafts_and_compact_mobile_header(self):
        artifacts = Path(__file__).parent / 'artifacts-terminal-cards-20261021'
        artifacts.mkdir(exist_ok=True)
        with sync_playwright() as p:
            browser = p.chromium.launch()
            for width in [1440, 390, 360]:
                page = browser.new_page(viewport={'width': width, 'height': 900})
                errors = []
                page.on('pageerror', lambda error: errors.append(str(error)))
                page.goto(self.url + '#page=network')
                page.locator('#currentWifiStatus').filter(has_text='Office').wait_for()
                self.assertEqual(page.locator('.section-nav, [data-network-view], [data-maintenance-view]').count(), 0)
                self.assertFalse(page.locator('#interfaceDetails').evaluate('(node) => node.open'))
                self.assertFalse(page.locator('#wifiParameters').evaluate('(node) => node.open'))
                self.assertTrue(page.locator('#wifiNetMode').is_hidden())
                self.assertTrue(page.locator('#ethernetConfig').is_visible())
                self.assertTrue(page.locator('#hotspotCard').is_visible())
                if width < 701:
                    self.assertTrue(page.locator('#mobileHostname').is_hidden())
                    self.assertLess(page.locator('#networkStatusCard').bounding_box()['y'], 125)
                    brand = page.locator('.brand').bounding_box()
                    self.assertLess(brand['height'], 45)
                page.screenshot(path=str(artifacts / f'network-{width}.png'), full_page=True)
                page.locator('#interfaceDetails > summary').click()
                self.assertTrue(page.locator('#networkDevices').is_visible())
                self.select_network_view(page, 'wireless')
                page.locator('#wifiNetMode').select_option('static')
                page.locator('#wifiNetAddress').fill('192.168.4.32')
                page.locator('#wifiParameters > summary').click()
                self.assertTrue(page.locator('#wifiNetAddress').is_hidden())
                self.select_network_view(page, 'wired')
                page.locator('#netMode').select_option('static')
                page.locator('#netAddress').fill('192.168.4.31')
                page.locator('[data-page="maintenance"]').click()
                for target in ['#updatesSection', '#agentSection', '#clockSection', '#cacheSection']:
                    self.assertTrue(page.locator(target).is_visible())
                page.screenshot(path=str(artifacts / f'maintenance-{width}.png'), full_page=True)
                page.locator('[data-page="network"]').click()
                self.select_network_view(page, 'wireless')
                self.assertEqual(page.locator('#wifiNetAddress').input_value(), '192.168.4.32')
                self.assertEqual(page.locator('#netAddress').input_value(), '192.168.4.31')
                self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'), width)
                self.assertFalse(errors, errors)
                page.close()
            browser.close()

    def test_separate_wired_and_wifi_forms(self):
        with sync_playwright() as p:
            browser = p.chromium.launch()
            for width in [1366, 390]:
                POSTS.clear()
                Handler.hotspot_active = False
                Handler.network_pending = False
                page = browser.new_page(viewport={'width': width, 'height': 900})
                errors = []
                page.on('pageerror', lambda error: errors.append(str(error)))
                def network(route):
                    wired = {'device': 'eth0', 'type': 'ethernet', 'state': 'connected', 'ipv4Method': 'auto'}
                    if any(endpoint == 'network/confirm' and body.get('confirmed') for endpoint, body in POSTS):
                        params = next(body for endpoint, body in POSTS if endpoint == 'network/apply' and body['type'] == 'ethernet')
                        wired.update(ipv4Method='manual', configuredIPv4=f"{params['address']}/{params['prefix']}")
                    route.fulfill(json={'devices': [wired, {'device': 'wlan0', 'type': 'wifi', 'state': 'connected', 'ssid': 'Office'}],
                                        'activeInterfaces': [{'device': 'eth0', 'addresses': ['192.168.1.90/24']}]})
                page.route('**/api/v1/terminal/network', network)
                page.goto(self.url)
                page.locator('[data-page="network"]').click()
                page.wait_for_function("document.getElementById('wifiNetDevice').value === 'wlan0'")
                self.assertEqual(page.locator('#netType').count(), 0)
                self.select_network_view(page, 'wired')
                self.assertTrue(page.locator('#ethernetConfig').is_visible())
                self.assertTrue(page.locator('#wifiConnectConfig').is_visible())
                page.locator('#netMode').select_option('static')
                page.locator('#netAddress').fill('192.168.1.91')
                self.select_network_view(page, 'wifi')
                self.assertTrue(page.locator('#ethernetConfig').is_visible())
                self.assertTrue(page.locator('#wifiConnectConfig').is_visible())
                page.locator('#scanWifi').click()
                page.locator('#wifiChoices button.wifi-row').filter(has_text='Office <safe>').click()
                page.locator('#wifiPassword').fill('test-password')
                self.select_network_view(page, 'wireless')
                self.assertTrue(page.locator('#wifiConfig').is_visible())
                self.assertEqual(page.locator('#wifiNetMode').input_value(), 'dhcp')
                self.select_network_view(page, 'wired')
                page.locator('#applyNetwork').click()
                page.locator('#networkCheckpoint').wait_for(state='visible')
                wired = [body for endpoint, body in POSTS if endpoint == 'network/apply'][-1]
                self.assertEqual((wired['type'], wired['device'], wired['address']), ('ethernet', 'eth0', '192.168.1.91'))
                self.assertNotIn('ssid', wired)
                self.assertNotIn('password', wired)
                self.select_network_view(page, 'wifi')
                self.assertEqual(page.locator('#wifiPassword').input_value(), 'test-password')
                page.locator('#confirmNetwork').click()
                page.locator('#networkCheckpoint').wait_for(state='hidden')
                self.select_network_view(page, 'wifi')
                page.locator('#connectWifi').click()
                page.wait_for_function("document.getElementById('checkpointMessage').textContent.includes('已连接')")
                wifi = [body for endpoint, body in POSTS if endpoint == 'network/apply'][-1]
                self.assertEqual((wifi['type'], wifi['device'], wifi['mode'], wifi['ssid']), ('wifi', 'wlan0', 'dhcp', 'Office <safe>'))
                self.assertEqual(wifi.get('address', ''), '')
                self.assertTrue(wifi.get('autoConfirm'))
                self.assertEqual(page.locator('#wifiPassword').input_value(), '')
                self.assertEqual(page.locator('#netAddress').input_value(), '192.168.1.91')
                self.assertEqual(page.locator('label[for="netDevice"], label[for="wifiNetDevice"], label[for="hotspotInterface"]').count(), 0)
                self.assertTrue(page.locator('#netDevice').is_hidden())
                self.assertTrue(page.locator('#wifiNetDevice').is_hidden())
                self.assertTrue(page.locator('#confirmNetwork').is_hidden())
                self.select_network_view(page, 'wireless')
                page.locator('#wifiNetMode').select_option('static')
                page.locator('#wifiNetAddress').fill('192.168.2.25')
                page.locator('#wifiNetPrefix').fill('255.255.255.0')
                with page.expect_response(lambda response: response.request.method == 'POST' and response.url.endswith('/network/apply')) as applied:
                    page.locator('#wifiApplyNetwork').click()
                page.locator('#networkCheckpoint').wait_for(state='visible')
                params = applied.value.request.post_data_json
                self.assertEqual((params['profile'], params['address'], params['prefix']), ('11111111-1111-4111-8111-111111111111', '192.168.2.25', 24))
                self.assertNotIn('password', params)

                self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'), width)
                self.assertFalse(errors, errors)
                page.screenshot(path=str(Path(__file__).parent / 'artifacts-terminal-ui-20261019' / f'network-separated-{width}.png'), full_page=True)
                page.close()
            Handler.hotspot_active = False
            Handler.network_pending = False
            page = browser.new_page()
            page.route('**/api/v1/terminal/network', lambda route: route.fulfill(status=200, content_type='application/json', body=json.dumps({'devices': [{'device': 'eth0', 'type': 'ethernet', 'state': 'connected'}]})))
            page.goto(self.url)
            page.locator('[data-page="network"]').click()
            self.select_network_view(page, 'wireless')
            page.locator('#wifiUnavailable').wait_for(state='visible')
            self.assertTrue(page.locator('#wifiApplyNetwork').is_disabled())
            self.assertTrue(page.locator('#scanWifi').is_disabled())
            self.assertTrue(page.locator('#applyNetwork').is_enabled())
            browser.close()

    def test_wifi_profiles_can_be_saved_while_maintenance_hotspot_is_active(self):
        profile = {'uuid': '22222222-2222-4222-8222-222222222222', 'ssid': 'Lab',
                   'active': False, 'autoconnect': False, 'ipv4Method': 'manual', 'configuredIPv4': '192.0.2.20/24'}
        Handler.known_networks = [profile]
        requests = []
        draft = None

        def save_profile(route):
            nonlocal draft
            body = route.request.post_data_json
            requests.append(body)
            if body.get('saveOnly'):
                draft = {key: body[key] for key in ('address', 'prefix', 'gateway', 'dns')}
            if body.get('ssid'):
                route.fulfill(json={'pending': True, 'confirmationRequired': True,
                                    'token': 'a' * 32, 'expiresInSeconds': 90})
                return
            route.fulfill(json={'saved': True, 'pending': False})

        def list_profiles(route):
            route.fulfill(json={'networks': Handler.known_networks, 'ipDraft': draft})

        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page(viewport={'width': 390, 'height': 900})
            page.route('**/api/v1/terminal/network', lambda route: route.fulfill(json={'devices': [
                {'device': 'wlan0', 'type': 'wifi', 'state': 'connected', 'wifiMode': 'ap',
                 'connection': 'screen-maintenance', 'ipv4': '192.168.50.1/24'},
            ]}))
            page.route('**/api/v1/terminal/network/apply', save_profile)
            page.route(re.compile(r'/network/known-wifi(?:\?.*)?$'), list_profiles)
            page.goto(self.url)
            page.locator('[data-page="network"]').click()
            self.select_network_view(page, 'wireless')
            page.wait_for_function("document.getElementById('wifiNetAddress').value === '192.0.2.20'")
            self.assertNotIn('192.168.50.1', page.locator('#networkStatusCard').inner_text())
            page.locator('#wifiNetAddress').fill('192.0.2.21')
            page.locator('#wifiApplyNetwork').click()
            page.get_by_text('Wi-Fi 配置已保存，下次连接该网络时生效。', exact=True).wait_for()
            self.assertEqual(requests[-1]['profile'], profile['uuid'])
            self.assertEqual(requests[-1]['address'], '192.0.2.21')
            self.assertTrue(page.locator('#networkCheckpoint').is_hidden())
            self.assertEqual(page.locator('#wifiProfile option').count(), 1)

            Handler.known_networks = []
            page.goto(self.url + '#page=network')
            page.reload()
            self.select_network_view(page, 'wireless')
            page.wait_for_function("document.getElementById('wifiProfile').value === 'draft'")
            self.assertTrue(page.locator('#wifiProfile').is_hidden())
            self.assertEqual(page.locator('#wifiConfig input[type=password]').count(), 0)
            page.locator('#wifiNetMode').select_option('static')
            page.locator('#wifiNetAddress').fill('198.51.100.21')
            page.locator('#wifiApplyNetwork').click()
            page.get_by_text('无线 IP 参数已保存，下次连接新的 Wi-Fi 时应用。', exact=True).wait_for()
            self.assertTrue(requests[-1]['saveOnly'])
            self.assertEqual(requests[-1]['address'], '198.51.100.21')
            self.assertNotIn('ssid', requests[-1])
            self.assertNotIn('password', requests[-1])
            self.assertTrue(page.locator('#networkCheckpoint').is_hidden())
            page.reload()
            self.select_network_view(page, 'wireless')
            page.wait_for_function("document.getElementById('wifiNetAddress').value === '198.51.100.21'")
            self.assertEqual(page.locator('#wifiNetMode').input_value(), 'static')
            page.locator('#scanWifi').click()
            page.locator('#wifiChoices button.wifi-row').filter(has_text='Office <safe>').click()
            page.locator('#wifiPassword').fill('test-password')
            page.locator('#connectWifi').click()
            page.locator('#confirmNetwork').wait_for(state='visible')
            self.assertTrue(requests[-1]['autoConfirm'])
            self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'), 390)
            browser.close()

    def test_network_qr_link_opens_network_instead_of_saved_section(self):
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page()
            page.goto(self.url)
            page.locator('[data-page="maintenance"]').click()
            page.goto(self.url + '#page=network')
            page.reload()
            page.wait_for_function("document.getElementById('topHostname').textContent === 'test-kiosk'")
            self.assertTrue(page.locator('#page-network').is_visible())
            browser.close()

    def test_known_wifi_actions_and_discovery_without_browser_storage(self):
        POSTS.clear()
        with sync_playwright() as p:
            browser = p.chromium.launch()
            for width in [1366, 390]:
                Handler.hotspot_active = False
                Handler.network_pending = False
                context = browser.new_context(viewport={'width': width, 'height': 900})
                page = context.new_page()
                errors = []
                page.on('pageerror', lambda error: errors.append(str(error)))
                page.goto(self.url + '#page=network')
                self.select_network_view(page, 'wifi')
                page.locator('#openKnownWifi').click()
                saved = page.locator('#knownWifiList .known-wifi-row').filter(has_text='Lab <safe>')
                saved.get_by_role('button', name='连接', exact=True).click()
                page.wait_for_function("document.getElementById('checkpointMessage').textContent.includes('已连接')")
                self.assertTrue(any(endpoint == 'network/known-wifi' and body == {'action': 'connect', 'uuid': '22222222-2222-4222-8222-222222222222', 'device': 'wlan0', 'password': ''} for endpoint, body in POSTS))
                self.assertTrue(page.locator('#confirmNetwork').is_hidden())
                self.assertFalse(any(endpoint == 'network/confirm' for endpoint, _ in POSTS))
                self.assertEqual(page.locator('#newAddressLink').count(), 0)
                # Explicit IP changes retain their separate confirmation protection.
                self.select_network_view(page, 'wired')
                page.locator('#applyNetwork').click()
                page.locator('#confirmNetwork').wait_for(state='visible')
                page.reload()
                page.locator('#networkCheckpoint').wait_for(state='visible')
                # A new browser context has no token or page memory, as with a new IP.
                fresh = browser.new_context(viewport={'width': width, 'height': 900})
                reconnect = fresh.new_page()
                reconnect.goto(self.url)
                reconnect.locator('#networkCheckpoint').wait_for(state='visible')
                self.assertTrue(reconnect.locator('#page-network').is_visible())
                reconnect.locator('#confirmNetwork').click()
                reconnect.locator('#networkCheckpoint').wait_for(state='hidden')
                self.select_network_view(reconnect, 'wifi')
                reconnect.locator('#openKnownWifi').click()
                row = reconnect.locator('#knownWifiList .known-wifi-row').filter(has_text='Lab <safe>')
                row.get_by_role('button', name='忘记', exact=True).click()
                reconnect.locator('#confirmWifiDialog button[value="cancel"]').click()
                self.assertFalse(any(endpoint == 'network/known-wifi' and body.get('action') == 'forget' for endpoint, body in POSTS))
                row.get_by_role('button', name='忘记', exact=True).click()
                reconnect.locator('#confirmWifiDialog button[value="forget"]').click()
                row.wait_for(state='hidden')
                self.assertLessEqual(reconnect.evaluate('document.documentElement.scrollWidth'), width)
                self.assertFalse(errors, errors)
                # Reset the fixture for the next viewport.
                Handler.known_networks.append({'uuid': '22222222-2222-4222-8222-222222222222', 'ssid': 'Lab <safe>', 'active': False, 'autoconnect': True})
                POSTS.clear()
                fresh.close()
                context.close()
            browser.close()

    def test_wifi_saved_credentials_manual_entry_and_clock_skew(self):
        POSTS.clear()
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page(viewport={'width': 390, 'height': 844})
            # The device clock may differ; the server's remaining time is authoritative.
            future = (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(hours=7)).isoformat()
            page.route('**/api/v1/terminal/network/confirm*', lambda route: route.fulfill(status=200, content_type='application/json', body=json.dumps({'pending': True, 'token': 'a' * 32, 'expiresAt': future, 'expiresInSeconds': 60})))
            page.goto(self.url)
            page.locator('#networkCheckpoint').wait_for(state='visible')
            remaining = int(''.join(ch for ch in page.locator('#checkpointClock').text_content() if ch.isdigit()))
            self.assertGreater(remaining, 45)
            self.assertLessEqual(remaining, 60)
            page.unroute('**/api/v1/terminal/network/confirm*')
            page.locator('#confirmNetwork').click()
            page.locator('#networkCheckpoint').wait_for(state='hidden')
            page.locator('#knownWifiList .known-wifi-row').filter(has_text='Office').wait_for(state='attached')
            self.select_network_view(page, 'wifi')
            page.locator('#showManualWifi').click()
            page.locator('#manualWifiSSID').fill('Office')
            page.locator('#useManualWifi').click()
            self.assertTrue(page.locator('#wifiPassword').is_visible())
            self.assertTrue(page.locator('#wifiSavedNotice').is_hidden())
            page.locator('#wifiPassword').fill('new-office-password')
            page.locator('#connectWifi').click()
            page.wait_for_function("document.getElementById('checkpointMessage').textContent.includes('已连接')")
            self.assertTrue(any(endpoint == 'network/known-wifi' and body.get('uuid') == '11111111-1111-4111-8111-111111111111' and body.get('password') == 'new-office-password' for endpoint, body in POSTS))
            self.assertTrue(page.locator('#confirmNetwork').is_hidden())
            page.locator('#showManualWifi').click()
            page.locator('#manualWifiSSID').fill('Office')
            page.locator('#manualWifiSecurity').select_option('open')
            page.locator('#useManualWifi').click()
            self.assertTrue(page.locator('#wifiPassword').is_hidden())
            with page.expect_request(lambda req: req.method == 'POST' and '/network/' in req.url) as sent:
                page.locator('#connectWifi').click()
            request = sent.value
            self.assertTrue(request.url.endswith('/network/apply'))
            body = request.post_data_json
            self.assertEqual((body['ssid'], body['password'], body['hidden']), ('Office', '', True))
            self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'), 390)
            browser.close()

    def test_wifi_background_connection_discovery_never_requests_confirmation(self):
        POSTS.clear()
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page(viewport={'width': 390, 'height': 844})
            state = {'pending': True, 'applying': True, 'confirmationRequired': False, 'token': 'b' * 32, 'expiresInSeconds': 90, 'expiresAt': EXPIRY}
            page.route('**/api/v1/terminal/network/confirm*', lambda route: route.fulfill(status=200, content_type='application/json', body=json.dumps(state)))
            page.goto(self.url)
            page.locator('#networkCheckpoint').wait_for(state='visible')
            self.assertTrue(page.locator('#confirmNetwork').is_hidden())
            self.assertTrue(page.locator('#restoreNetwork').is_visible())
            self.assertTrue(page.locator('#page-network').is_visible())
            page.reload()
            page.locator('#networkCheckpoint').wait_for(state='visible')
            self.assertTrue(page.locator('#confirmNetwork').is_hidden())
            state.update(pending=False, applying=False, result='failed')
            page.wait_for_function("document.getElementById('checkpointMessage').textContent.includes('失败')")
            self.assertTrue(page.locator('#confirmNetwork').is_hidden())
            self.assertFalse(any(endpoint == 'network/confirm' for endpoint, _ in POSTS))
            self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'), 390)
            browser.close()

    def test_cancel_wifi_waits_for_verified_hotspot_recovery(self):
        token = 'b' * 32
        state = {'pending': True, 'applying': True, 'confirmationRequired': False,
                 'token': token, 'expiresInSeconds': 90}
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page()
            def operation(route):
                if route.request.method == 'POST':
                    self.assertEqual(route.request.post_data_json, {'token': token, 'confirmed': False})
                    state.update(operationStatus='recovering', applying=False)
                route.fulfill(json=state)
            page.route('**/api/v1/terminal/network/confirm*', operation)
            page.goto(self.url + '#page=network')
            page.locator('#restoreNetwork').click()
            page.locator('#checkpointTitle').filter(has_text='正在恢复网络接入').wait_for()
            self.assertTrue(page.locator('#restoreNetwork').is_hidden())
            state.update(pending=False, result='rolled_back', message='已取消连接。维护热点已恢复，可重新接入。')
            page.locator('#checkpointMessage').filter(has_text='维护热点已恢复').wait_for()
            browser.close()

    def test_network_choices_keyboard_mobile_and_confirmation_style(self):
        with sync_playwright() as p:
            browser = p.chromium.launch()
            for width in [1366, 390]:
                page = browser.new_page(viewport={'width': width, 'height': 900})
                page.goto(self.url + '#page=network')
                self.select_network_view(page, 'wireless')
                group = page.locator('#wifiConfig [role="radiogroup"]')
                auto = group.get_by_role('radio').first
                static = group.get_by_role('radio').last
                auto.wait_for()
                static.click()
                self.assertEqual(page.locator('#wifiNetMode').input_value(), 'static')
                self.assertEqual(static.get_attribute('aria-checked'), 'true')
                self.assertTrue(page.locator('#wifiStaticFields').is_visible())
                static.press('ArrowLeft')
                self.assertEqual(auto.get_attribute('aria-checked'), 'true')
                self.assertTrue(page.locator('#wifiStaticFields').is_hidden())
                self.select_network_view(page, 'wifi')
                page.locator('#showManualWifi').click()
                page.locator('#manualWifiForm [role="radio"]').last.click()
                self.assertEqual(page.locator('#manualWifiSecurity').input_value(), 'open')
                self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'), width)
                page.close()
            browser.close()

    def test_wifi_password_follows_selected_row_and_survives_rescan(self):
        first = {'ssid': 'Test Office', 'signal': '90', 'security': 'WPA2'}
        middle = {'ssid': 'Test Lab', 'signal': '60', 'security': 'WPA2'}
        last = {'ssid': 'Test Guest', 'signal': '40', 'security': ''}
        with sync_playwright() as p:
            browser = p.chromium.launch()
            for width in (1366, 390):
                rows = [first, middle, last]
                page = browser.new_page(viewport={'width': width, 'height': 844})
                page.route('**/api/v1/terminal/network/wifi*', lambda route: route.fulfill(json={'networks': rows}))
                page.goto(self.url + '#page=network')
                self.select_network_view(page, 'wifi')
                page.locator('#scanWifi').click()
                choices = page.locator('#wifiChoices button.wifi-row')
                lab = choices.filter(has_text='Test Lab')
                guest = choices.filter(has_text='Test Guest')
                password = page.locator('#wifiPassword')
                panel = page.locator('#wifiSelection')
                lab.press('Enter')
                self.assertTrue(page.locator('#wifiChoices button[aria-expanded="true"] + #wifiSelection').is_visible())
                box = panel.bounding_box()
                self.assertLess(box['y'] + box['height'], guest.bounding_box()['y'])
                lab.press('Tab')
                self.assertTrue(password.evaluate('(input) => document.activeElement === input'))
                password.fill('test-draft')
                password.evaluate('(input) => input.setSelectionRange(2, 5)')

                rows[:] = [middle, last, first]
                page.locator('#scanWifi').evaluate('(button) => button.click()')
                choices.first.filter(has_text='Test Lab').wait_for()
                self.assertEqual(password.input_value(), 'test-draft')
                self.assertEqual(password.evaluate('(input) => [document.activeElement === input, input.selectionStart, input.selectionEnd]'), [True, 2, 5])

                office = choices.filter(has_text='Test Office')
                office.click()
                self.assertEqual(office.get_attribute('aria-expanded'), 'true')
                self.assertEqual(lab.get_attribute('aria-expanded'), 'false')
                self.assertEqual(password.input_value(), '')
                guest.click()
                self.assertTrue(password.is_hidden())
                self.assertTrue(page.locator('#connectWifi').is_visible())

                rows[:] = [first, middle]
                page.locator('#scanWifi').click()
                guest.wait_for(state='detached')
                self.assertTrue(panel.is_hidden())
                page.locator('#showManualWifi').click()
                page.locator('#manualWifiSSID').fill('Other Network')
                page.locator('#useManualWifi').click()
                self.assertTrue(page.locator('#manualWifiForm + #wifiSelection').is_visible())
                self.assertTrue(password.is_visible())
                self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'), width)
                page.close()
            browser.close()

    def test_failed_wifi_scan_clears_nearby_rows_and_preserves_manual_entry(self):
        fail = False
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page()
            page.route('**/api/v1/terminal/network/wifi*', lambda route: route.fulfill(status=503, body='scan failed')
                       if fail else route.continue_())
            page.goto(self.url + '#page=network')
            self.select_network_view(page, 'wifi')
            nearby = page.locator('#wifiChoices .wifi-row')
            nearby.click()
            page.locator('#wifiPassword').fill('old-scan-password')
            fail = True
            page.locator('#scanWifi').click()
            page.locator('#wifiStatus').filter(has_text='scan failed').wait_for()
            self.assertEqual(nearby.count(), 0)
            self.assertTrue(page.locator('#wifiSelection').is_hidden())
            page.locator('#showManualWifi').click()
            page.locator('#manualWifiSSID').fill('Hidden')
            page.locator('#useManualWifi').click()
            page.locator('#wifiPassword').fill('manual-password')
            with page.expect_response(lambda response: '/network/wifi?' in response.url and response.status == 503):
                page.locator('#scanWifi').click()
            self.assertTrue(page.locator('#wifiSelection').is_visible())
            self.assertEqual(page.locator('#wifiPassword').input_value(), 'manual-password')
            fail = False
            page.locator('#scanWifi').click()
            nearby.wait_for()
            browser.close()

    def test_wifi_active_marker_is_not_whitespace_and_manual_network_is_hidden(self):
        POSTS.clear()
        with sync_playwright() as p:
            browser = p.chromium.launch(); page = browser.new_page()
            rows = [{'ssid': 'Office', 'signal': '98', 'security': 'WPA2', 'inUse': ' '}, {'ssid': 'Office', 'signal': '35', 'security': 'WPA2', 'inUse': '*'}, {'ssid': 'Guest', 'signal': '80', 'security': '', 'inUse': ' '}]
            page.route('**/api/v1/terminal/network/wifi*', lambda route: route.fulfill(status=200, content_type='application/json', body=json.dumps({'networks': rows})))
            page.goto(self.url + '#page=network'); self.select_network_view(page, 'wifi'); page.locator('#scanWifi').click()
            page.locator('#wifiChoices button.wifi-row').filter(has_text='Guest').wait_for()
            self.assertEqual(page.locator('#wifiChoices button.wifi-row').count(), 2)
            self.assertEqual(page.locator('#wifiChoices button.wifi-row').filter(has_text='当前连接').count(), 1)
            office = page.locator('#wifiChoices button.wifi-row').filter(has_text='Office')
            self.assertIn('信号 98%', office.inner_text())
            office.click()
            self.assertTrue(page.locator('#connectWifi').is_enabled())
            page.locator('#showManualWifi').click(); page.locator('#manualWifiSSID').fill('Hidden Guest')
            page.locator('#manualWifiForm [role=radio]').last.click(); page.locator('#useManualWifi').click()
            with page.expect_response(lambda response: response.request.method == 'POST' and response.url.endswith('/network/apply')) as applied:
                page.locator('#connectWifi').click()
            self.assertTrue(applied.value.request.post_data_json['hidden'])
            browser.close()

    def test_saved_wifi_connect_during_refresh_and_errors_remain_visible(self):
        POSTS.clear()
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page()
            page.goto(self.url + '#page=network')
            self.select_network_view(page, 'wifi')
            page.wait_for_function("document.querySelectorAll('#knownWifiList .known-wifi-row').length===2")
            page.locator('#openKnownWifi').click()
            held = []
            def handle(route):
                if route.request.method == 'GET':
                    held.append(route)
                else:
                    route.fulfill(status=503, content_type='text/plain', body='fixture-connect-failed')
            known_wifi_url = re.compile(r'/network/known-wifi(?:\?.*)?$')
            page.route(known_wifi_url, handle)
            with page.expect_request(lambda request: request.method == 'GET' and known_wifi_url.search(request.url)):
                page.locator('#refreshKnownWifi').click()
            row = page.locator('#knownWifiList .known-wifi-row').filter(has_text='Lab <safe>')
            row.get_by_role('button', name='连接', exact=True).click()
            page.locator('#knownWifiStatus').filter(has_text='fixture-connect-failed').wait_for()
            for route in held:
                route.fulfill(status=200, content_type='application/json', body=json.dumps({'networks': Handler.known_networks}))
            page.unroute(known_wifi_url, handle)
            page.locator('#closeKnownWifi').click()
            page.locator('#showManualWifi').click()
            page.locator('#manualWifiSSID').fill('Lab <safe>')
            page.locator('#useManualWifi').click()
            page.locator('#wifiPassword').fill('new-test-password')
            page.route('**/api/v1/terminal/network/known-wifi', lambda route: route.fulfill(status=503, content_type='text/plain', body='fixture-connect-failed') if route.request.method == 'POST' else route.continue_())
            page.locator('#connectWifi').click()
            page.locator('#wifiConnectStatus').filter(has_text='fixture-connect-failed').wait_for()
            self.assertTrue(page.locator('#knownWifiDialog').is_hidden())
            browser.close()

    def test_native_cursor_keeps_size_and_touch_has_no_overlay(self):
        with sync_playwright() as p:
            browser = p.chromium.launch()
            for touch in (False, True):
                page = browser.new_page(viewport={'width': 390, 'height': 844}, is_mobile=touch, has_touch=touch)
                def module(route):
                    name = route.request.url.split('/novnc/', 1)[1].split('?', 1)[0]
                    route.fulfill(path=str(WEB / 'novnc' / name), content_type='text/javascript')
                page.route('**/novnc/**', module)
                origin = self.url.split('/api/v1/terminal-config/')[0]
                page.route('**/cursor-fixture', lambda route: route.fulfill(content_type='text/html', body='<!doctype html><canvas id="target"></canvas>'))
                page.goto(origin + '/cursor-fixture')
                actual = page.evaluate("""async () => {
                    const {default: Cursor} = await import('/novnc/core/util/cursor.js');
                    const target=document.querySelector('#target'), cursor=new Cursor({nativeCursor:true});
                    cursor.attach(target);
                    const states=[getComputedStyle(target).cursor];
                    for(const size of [9,24,48]) {
                        cursor.change(new Uint8ClampedArray(size*size*4).fill(255),0,0,size,size);
                        cursor.move(30,30); states.push(getComputedStyle(target).cursor);
                    }
                    cursor.clear(); states.push(getComputedStyle(target).cursor);
                    const overlay=document.contains(cursor._canvas);
                    cursor.detach();
                    return {states,overlay,detached:cursor._target===null};
                }""")
                self.assertEqual(actual['states'], ['none' if touch else 'default'] * 5)
                self.assertFalse(actual['overlay'])
                self.assertTrue(actual['detached'])
                page.close()
            browser.close()

    def test_touch_cursor_hides_when_page_or_viewport_moves(self):
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page(viewport={'width': 390, 'height': 844}, is_mobile=True, has_touch=True)
            def module(route):
                name = route.request.url.split('/novnc/', 1)[1].split('?', 1)[0]
                route.fulfill(path=str(WEB / 'novnc' / name), content_type='text/javascript')
            page.route('**/novnc/**', module)
            # Isolate the cursor from the application's asynchronous navigation
            # and scroll restoration, which can hide it after move() returns.
            origin = self.url.split('/api/v1/terminal-config/')[0]
            page.route('**/cursor-fixture', lambda route: route.fulfill(
                content_type='text/html', body='<!doctype html><style>body{margin:0;height:2400px}</style>'))
            page.goto(origin + '/cursor-fixture')
            page.evaluate("""async () => {
                const {default: Cursor} = await import('/novnc/core/util/cursor.js');
                document.body.replaceChildren(); document.body.style.height='2400px';
                const target=document.createElement('canvas'); target.style.cssText='display:block;width:200px;height:120px'; document.body.append(target);
                const cursor=new Cursor(); cursor.attach(target); cursor.change(new Uint8ClampedArray(16).fill(255),0,0,2,2);
                window.testCursor=cursor;
                await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
                cursor.move(30,30);
            }""")
            self.assertEqual(page.evaluate('testCursor._canvas.style.visibility'), '')
            page.evaluate('window.scrollTo(0,200)')
            page.wait_for_function("testCursor._canvas.style.visibility === 'hidden'")
            page.evaluate('window.scrollTo(0,0)')
            page.wait_for_function('window.scrollY === 0')
            page.evaluate('async () => { await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))); testCursor.move(30,30); }')
            self.assertEqual(page.evaluate('testCursor._canvas.style.visibility'), '')
            page.evaluate("window.visualViewport.dispatchEvent(new Event('resize'))")
            self.assertEqual(page.evaluate('testCursor._canvas.style.visibility'), 'hidden')
            page.evaluate('testCursor.move(30,30)')
            page.evaluate("window.dispatchEvent(new Event('resize'))")
            self.assertEqual(page.evaluate('testCursor._canvas.style.visibility'), 'hidden')
            page.evaluate('testCursor.detach()')
            self.assertFalse(page.evaluate('document.contains(testCursor._canvas)'))
            browser.close()

    def test_web_clock_sync_is_explicit_and_reports_ntp_separately(self):
        POSTS.clear()
        with sync_playwright() as p:
            browser = p.chromium.launch()
            for width in [1366, 390]:
                Handler.device_time_offset = 7 * 60 * 60 * 1000
                Handler.device_ntp_synchronized = False
                page = browser.new_page(viewport={'width': width, 'height': 900})
                page.goto(self.url + '#page=network')
                page.locator('[data-page="maintenance"]').click()
                self.select_maintenance_view(page, 'system')
                page.locator('.clock-extra summary').click()
                page.locator('#clockNtpSync').filter(has_text='尚未').wait_for()
                self.assertNotEqual(page.locator('#deviceClock').text_content(), page.locator('#browserClock').text_content())
                self.assertFalse(any(endpoint == 'time' for endpoint, _ in POSTS))
                before = int(time.time() * 1000)
                page.locator('#syncClock').click()
                page.locator('#clockStatus').filter(has_text='已按当前手机/电脑时间设置').wait_for()
                sent = [body for endpoint, body in POSTS if endpoint == 'time'][-1]['unixMillis']
                self.assertLess(abs(sent - before), 5000)
                self.assertIn('已启用', page.locator('#clockNtpEnabled').text_content())
                self.assertIn('尚未', page.locator('#clockNtpSync').text_content())
                self.assertTrue(page.locator('#syncClock').is_enabled())
                if width == 1366:
                    Handler.device_ntp_synchronized = True
                    page.locator('#clockNtpState').filter(has_text='系统时钟已同步').wait_for(timeout=8000)
                page.locator('#syncNtp').click()
                page.locator('#clockStatus').filter(has_text='已通过 NTP 校准').wait_for()
                self.assertEqual([body for endpoint, body in POSTS if endpoint == 'time'][-1], {'source': 'ntp'})
                self.assertIn('系统时钟：已同步', page.locator('#clockNtpSync').text_content())
                self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'), width)
                page.route('**/api/v1/terminal/time', lambda route: route.fulfill(status=503, content_type='text/plain; charset=utf-8', body='校时服务不可用') if route.request.method == 'POST' else route.continue_())
                page.locator('#syncNtp').click()
                page.locator('#clockStatus').filter(has_text='校时服务不可用').wait_for()
                self.assertTrue(page.locator('#syncClock').is_enabled())
                self.assertTrue(page.locator('#syncNtp').is_enabled())
                page.close()
                POSTS.clear()
            browser.close()

    def test_action_screenshot_after_half_second_resets_polling(self):
        import time
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page()
            captures = []
            page.on('request', lambda request: captures.append(time.monotonic()) if '/remote/screen' in request.url else None)
            page.goto(self.url)
            page.locator('[data-page="remote"]').click()
            if page.locator('#remoteMode').text_content() == '切换截图模式':
                page.locator('#remoteMode').click()
            page.locator('#remoteImage').wait_for(state='visible')
            for key in ['ctrl+alt+s', 'Tab']:
                captures.clear()
                clicked = time.monotonic()
                page.locator(f'[data-key="{key}"]').click()
                page.wait_for_timeout(300)
                self.assertEqual(captures, [])
                page.wait_for_timeout(450)
                self.assertEqual(len(captures), 1)
                self.assertGreaterEqual(captures[0] - clicked, 0.45)
                self.assertLess(captures[0] - clicked, 1.0)
            first = captures[0]
            page.wait_for_timeout(4200)
            self.assertEqual(len(captures), 1)
            # Polling starts after the previous response is processed, not at
            # its request timestamp. Wait for the event rather than assuming
            # response processing and browser scheduling take under 300 ms.
            with page.expect_request(lambda request: '/remote/screen' in request.url, timeout=5000):
                pass
            self.assertEqual(len(captures), 2)
            self.assertGreaterEqual(captures[1] - first, 5.0)
            browser.close()

    def test_remote_pointer_edges_hover_drag_and_keyboard(self):
        with sync_playwright() as p:
            browser = p.chromium.launch()
            for viewport in [{'width': 1440, 'height': 1100}, {'width': 390, 'height': 844}]:
                mobile = viewport['width'] < 600
                page = browser.new_page(viewport=viewport, has_touch=mobile, is_mobile=mobile)
                page.goto(self.url)
                page.locator('[data-page="remote"]').click()
                if page.locator('#remoteMode').text_content() == '切换截图模式':
                    page.locator('#remoteMode').click()
                page.locator('#remoteImage').wait_for(state='visible')
                POSTS.clear()
                if mobile:
                    page.locator('#remoteImage').scroll_into_view_if_needed()
                    rect = page.locator('#remoteImage').bounding_box()
                    page.touchscreen.tap(rect['x'] + 70, rect['y'] + 30)
                    page.wait_for_timeout(400)
                    page.touchscreen.tap(rect['x'] + 70, rect['y'] + 30)
                else:
                    page.locator('#remoteImage').dblclick(position={'x': 70, 'y': 30}, delay=200)
                page.wait_for_timeout(450)
                inputs = [body for endpoint, body in POSTS if endpoint == 'remote/input' and body.get('action') == 'pointer']
                self.assertEqual([b['phase'] for b in inputs if b.get('phase') in ('down', 'up')], ['down', 'up', 'down', 'up'])
                self.assertTrue(all(b['action'] == 'pointer' for b in inputs), inputs)
                POSTS.clear()
                page.locator('#remoteImage').click(position={'x': 70, 'y': 30})
                page.wait_for_timeout(100)
                self.assertEqual([b['phase'] for endpoint, b in POSTS if endpoint == 'remote/input' and b.get('phase') in ('down', 'up')], ['down', 'up'])
                POSTS.clear()
                image = page.locator('#remoteImage')
                rect = image.bounding_box()
                page.mouse.move(rect['x'] + 40, rect['y'] + 20)
                page.mouse.down()
                page.mouse.move(rect['x'] + 110, rect['y'] + 60, steps=5)
                page.mouse.up()
                page.wait_for_timeout(200)
                inputs = [b for endpoint, b in POSTS if endpoint == 'remote/input']
                phases = [b['phase'] for b in inputs]
                self.assertIn('move', phases[phases.index('down') + 1:phases.index('up')])
                self.assertNotEqual(next(b['x'] for b in inputs if b['phase'] == 'down'), next(b['x'] for b in inputs if b['phase'] == 'up'))
                POSTS.clear()
                image.click(button='right', position={'x': 70, 'y': 30})
                page.wait_for_timeout(100)
                self.assertEqual([b['button'] for endpoint, b in POSTS if endpoint == 'remote/input' and b.get('phase') in ('down', 'up')], [3, 3])
                POSTS.clear()
                image.click(modifiers=['Control'], position={'x': 70, 'y': 30})
                page.wait_for_timeout(100)
                self.assertEqual(next(b['modifiers'] for endpoint, b in POSTS if endpoint == 'remote/input' and b.get('action') == 'pointer' and b.get('phase') == 'down'), ['ctrl'])
                POSTS.clear()
                page.mouse.wheel(0, 200)
                page.wait_for_timeout(100)
                self.assertTrue(any(endpoint == 'remote/input' and b.get('action') == 'scroll' and b.get('direction') == 'down' for endpoint, b in POSTS))
                POSTS.clear()
                page.keyboard.press('Control+a')
                page.wait_for_timeout(100)
                self.assertEqual([(b['phase'], b['key']) for endpoint, b in POSTS if endpoint == 'remote/input' and b.get('action') == 'keyboard'], [('down', 'ctrl'), ('down', 'a'), ('up', 'a'), ('up', 'ctrl')])
                POSTS.clear()
                page.mouse.move(rect['x'] + 40, rect['y'] + 20)
                page.mouse.down()
                closed_before = len(DISCONNECTS)
                page.locator('[data-page="network"]').evaluate('(button) => button.click()')
                page.wait_for_timeout(200)
                self.assertGreater(len(DISCONNECTS), closed_before)
                page.mouse.up()
                page.close()
            browser.close()

    def test_remote_edges_are_not_dropped_when_requests_are_slow(self):
        Handler.input_delay = 0.12
        try:
            with sync_playwright() as p:
                browser = p.chromium.launch()
                page = browser.new_page(viewport={'width': 1440, 'height': 1100})
                page.goto(self.url)
                page.locator('[data-page="remote"]').click()
                if page.locator('#remoteMode').text_content() == '切换截图模式':
                    page.locator('#remoteMode').click()
                page.locator('#remoteImage').wait_for(state='visible')
                POSTS.clear()
                page.locator('#remoteImage').dblclick(position={'x': 70, 'y': 30}, delay=40)
                page.wait_for_timeout(800)
                self.assertEqual([b['phase'] for endpoint, b in POSTS if endpoint == 'remote/input' and b.get('phase') in ('down', 'up')], ['down', 'up', 'down', 'up'])
                self.assertEqual(page.locator('#remoteStatus').text_content(), '操作已发送。')
                browser.close()
        finally:
            Handler.input_delay = 0

    def test_stream_pipeline_keyboard_edges_and_ack_driven_capture(self):
        Handler.input_delay = 0.18
        try:
            with sync_playwright() as p:
                browser = p.chromium.launch()
                page = browser.new_page(viewport={'width': 1440, 'height': 1100})
                captures, sent = [], []
                page.on('request', lambda request: captures.append(time.monotonic()) if '/remote/screen' in request.url else None)
                page.on('websocket', lambda ws: ws.on('framesent', lambda payload: sent.append((time.monotonic(), json.loads(payload)))))
                page.goto(self.url)
                page.locator('[data-page="remote"]').click()
                if page.locator('#remoteMode').text_content() == '切换截图模式':
                    page.locator('#remoteMode').click()
                page.locator('#remoteImage').wait_for(state='visible')
                page.locator('#remoteFrame').focus()
                captures.clear(); sent.clear(); POSTS.clear()
                started = time.monotonic()
                page.keyboard.down('Shift')
                page.keyboard.down('a')
                page.keyboard.down('a')  # browser repeat must not add another down
                page.keyboard.up('Shift')
                page.keyboard.up('a')
                page.wait_for_timeout(300)
                keys = [(body['phase'], body['key']) for _, body in sent if body.get('action') == 'keyboard']
                self.assertEqual(keys, [('down', 'shift'), ('down', 'a'), ('up', 'shift'), ('up', 'a')])
                edges = [at for at, body in sent if body.get('action') == 'keyboard']
                self.assertLess(edges[-1] - edges[0], 0.18, 'edges waited for WAN acknowledgments')
                self.assertEqual(captures, [])
                page.wait_for_timeout(700)
                self.assertEqual(captures, [])  # final execution ack + 500 ms
                page.wait_for_timeout(500)
                self.assertEqual(len(captures), 1)
                self.assertGreater(captures[0] - started, 1.15)
                # Closing the page must not open a replacement input connection.
                closed_before = len(DISCONNECTS)
                page.locator('[data-page="network"]').click()
                page.wait_for_timeout(200)
                self.assertEqual(len(DISCONNECTS), closed_before + 1)
                page.wait_for_timeout(1700)
                self.assertEqual(len(DISCONNECTS), closed_before + 1)
                browser.close()
        finally:
            Handler.input_delay = 0

    def test_screenshot_lock_keypad_and_function_keys(self):
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page()
            page.goto(self.url + '#page=remote')
            page.locator('#remoteMode').filter(has_text='切换截图模式').click()
            page.locator('#remoteImage').wait_for(state='visible')
            frame = page.locator('#remoteFrame')
            frame.focus()
            keys = [
                ('CapsLock', 'CapsLock', 'Caps_Lock'),
                ('KeyA', 'A', 'a'),
                ('NumLock', 'NumLock', 'Num_Lock'),
                ('Numpad1', '1', 'KP_End'),
                ('Numpad1', 'End', 'KP_End'),
                ('NumpadAdd', '+', 'KP_Add'),
                ('NumpadEnter', 'Enter', 'KP_Enter'),
                ('PrintScreen', 'PrintScreen', 'Print'),
                ('ScrollLock', 'ScrollLock', 'Scroll_Lock'),
                ('Pause', 'Pause', 'Pause'),
                ('ContextMenu', 'ContextMenu', 'Menu'),
                ('F5', 'F5', 'F5'),
                ('ArrowLeft', 'ArrowLeft', 'Left'),
            ]
            POSTS.clear()
            frame.evaluate('''(frame, keys) => {
                for (const [code, key] of keys) {
                    const types = code === 'PrintScreen' ? ['keyup'] : ['keydown', 'keyup'];
                    for (const type of types) frame.dispatchEvent(new KeyboardEvent(type, {
                        code, key, bubbles: true, cancelable: true, modifierCapsLock: true,
                    }));
                }
            }''', keys)
            page.wait_for_timeout(600)
            edges = [(body['phase'], body['key']) for endpoint, body in POSTS
                     if endpoint == 'remote/input' and body.get('action') == 'keyboard']
            self.assertEqual(edges, [(phase, key) for _, _, key in keys for phase in ('down', 'up')])
            browser.close()

    def test_screenshot_fullscreen_excludes_letterbox_and_hover_keeps_editor_focus(self):
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page(viewport={'width': 900, 'height': 1050})
            page.goto(self.url + '#page=remote')
            page.locator('#remoteMode').filter(has_text='切换截图模式').click()
            image = page.locator('#remoteImage')
            image.wait_for(state='visible')
            page.locator('#inputText').fill('keep this focus')
            bounds = image.bounding_box()
            page.mouse.move(bounds['x'] + 30, bounds['y'] + 30)
            self.assertEqual(page.evaluate('document.activeElement.id'), 'inputText')
            page.locator('#fullscreenRemote').click()
            page.wait_for_function('document.fullscreenElement?.id === "remoteViewCard"')
            box = image.evaluate('''image => {
                const r = image.getBoundingClientRect();
                return {x: r.x, y: r.y, width: r.width, height: r.height,
                        drawnHeight: image.naturalHeight * Math.min(r.width / image.naturalWidth, r.height / image.naturalHeight)};
            }''')
            POSTS.clear()
            center_x = box['x'] + box['width'] / 2
            first_pixel = box['y'] + (box['height'] - box['drawnHeight']) / 2
            page.mouse.click(center_x, first_pixel + box['drawnHeight'] / 4)
            page.mouse.click(center_x, box['y'] + 100)
            page.wait_for_timeout(500)
            downs = [body for route, body in POSTS if route == 'remote/input' and body.get('phase') == 'down']
            self.assertEqual(len(downs), 1)
            self.assertEqual(downs[0]['y'], 270)
            browser.close()

    def test_screenshot_input_recovers_without_replaying_clicks_or_hiding_failure(self):
        original = Handler.input_stream
        Handler.input_stream = lambda self: self.send_error(503)
        try:
            with sync_playwright() as p:
                browser = p.chromium.launch()
                page = browser.new_page()
                page.goto(self.url + '#page=remote')
                page.locator('#remoteMode').filter(has_text='切换截图模式').click()
                image = page.locator('#remoteImage')
                image.wait_for(state='visible')
                status = page.locator('#remoteStatus')
                status.filter(has_text='无法连接截图键鼠').wait_for()
                POSTS.clear()
                image.click()
                with page.expect_response(lambda response: '/remote/screen' in response.url):
                    page.locator('#refreshScreen').click()
                self.assertIn('无法连接截图键鼠', status.inner_text())
                self.assertFalse(any(body.get('phase') == 'down' for _, body in POSTS))
                Handler.input_stream = original
                status.filter(has_text='截图键鼠已重新连接').wait_for()
                self.assertFalse(any(body.get('phase') == 'down' for _, body in POSTS))
                image.click()
                status.filter(has_text='操作已发送').wait_for()
                self.assertEqual(sum(body.get('phase') == 'down' for _, body in POSTS), 1)
                browser.close()
        finally:
            Handler.input_stream = original

    def test_screenshot_status_tracks_only_the_displayed_frame(self):
        result = 'server-error'
        pending = []

        def capture(route):
            if result == 'timeout':
                pending.append(route)
                return
            if result == 'server-error':
                route.fulfill(status=503, body='capture unavailable')
                return
            image = b'invalid image' if result == 'invalid' else screen_fixture()
            route.fulfill(body=image, content_type='image/png')

        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page()
            page.clock.install()
            page.route('**/api/v1/terminal/remote/screen', capture)
            page.goto(self.url + '#page=remote')
            page.locator('#remoteMode').filter(has_text='切换截图模式').click()
            status = page.locator('#screenshotStatus')
            image = page.locator('#remoteImage')
            refresh = page.locator('#refreshScreen')
            status.filter(has_text='截图读取失败（HTTP 503），尚未收到画面').wait_for()
            self.assertTrue(image.is_hidden())
            self.assertEqual(page.locator('#remotePlaceholder').inner_text(), '暂无可显示的截图')

            result = 'ok'
            refresh.click()
            status.filter(has_text='当前画面接收于').wait_for()
            self.assertGreater(image.evaluate('img => img.naturalWidth'), 0)
            previous_frame = image.get_attribute('src')
            page.locator('#fullscreenRemote').click()
            page.wait_for_function('document.fullscreenElement?.id === "remoteViewCard"')

            result = 'timeout'
            refresh.click()
            status.filter(has_text='正在刷新，当前显示上一帧').wait_for()
            page.clock.fast_forward(10_100)
            status.filter(has_text='截图刷新超时，当前显示上一帧').wait_for()
            pending.pop().abort()
            self.assertEqual(image.get_attribute('src'), previous_frame)
            self.assertTrue(image.is_visible())

            result = 'invalid'
            refresh.click()
            status.filter(has_text='截图无法解码，当前显示上一帧').wait_for()
            self.assertEqual(image.get_attribute('src'), previous_frame)
            self.assertGreater(image.evaluate('img => img.naturalWidth'), 0)

            result = 'ok'
            refresh.click()
            status.filter(has_text='当前画面接收于').wait_for()
            self.assertNotEqual(image.get_attribute('src'), previous_frame)
            self.assertGreater(image.evaluate('img => img.naturalWidth'), 0)
            page.locator('#remoteMode').click()
            self.assertTrue(status.is_hidden())
            browser.close()

    def test_unified_remote_workflow_desktop_and_mobile(self):
        artifacts = Path(__file__).parent / 'artifacts-terminal-ui-20261019'
        artifacts.mkdir(exist_ok=True)
        with sync_playwright() as p:
            browser = p.chromium.launch()
            for width, height, name in [(1366, 900, 'desktop'), (390, 844, 'mobile'), (360, 800, 'small-mobile')]:
                POSTS.clear()
                page = browser.new_page(viewport={'width': width, 'height': height})
                errors = []
                page.on('pageerror', lambda error: errors.append(str(error)))
                page.goto(self.url)
                page.wait_for_function("document.getElementById('topHostname').textContent === 'test-kiosk'")
                self.assertEqual(page.locator('.primary-nav button').count(), 4)
                self.assertTrue(page.locator('#page-screen .current-card').is_visible())
                self.assertEqual(page.locator('#currentUrl').text_content(), 'https://example.org')
                self.assertEqual([label.strip() for label in page.locator('.primary-nav button').all_text_contents()], ['大屏设置', '网络设置', '设备维护', '远程大屏'])
                if width <= 700:
                    nav = page.locator('.primary-nav').bounding_box()
                    self.assertGreater(nav['y'], height - 120)
                    self.assertLessEqual(nav['y'] + nav['height'], height)
                self.assertEqual(page.locator('#page-input').count(), 0)
                self.assertEqual(page.locator('#inputText').count(), 1)
                self.assertEqual(page.locator('#sideIp, #sideHostname, #deviceDetails, #versionDetails').count(), 0)
                self.assertEqual(page.locator('#sideVersion').count(), 1)
                self.assertEqual(page.locator('[data-key="Return"]').count(), 1)
                self.assertEqual(page.locator('#sendEnter').count(), 0)
                page.locator('[data-page="remote"]').click()
                if page.locator('#remoteMode').text_content() == '切换截图模式':
                    page.locator('#remoteMode').click()
                page.locator('#remoteImage').wait_for(state='visible')
                page.locator('#inputText').fill('保留的输入草稿')
                for target in ['screen', 'maintenance', 'network']:
                    page.locator(f'[data-page="{target}"]').click()
                    self.assertTrue(page.locator(f'#page-{target}').is_visible())
                    self.assertTrue(page.locator('#inputText').is_hidden())
                    self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'), width)
                page.locator('[data-page="remote"]').click()
                if page.locator('#remoteMode').text_content() == '切换截图模式':
                    page.locator('#remoteMode').click()
                self.assertEqual(page.locator('#inputText').input_value(), '保留的输入草稿')
                page.locator('#sendText').click()
                page.wait_for_function("document.getElementById('inputText').value === ''")
                sent_text = [body for endpoint, body in POSTS if endpoint == 'input' and 'text' in body]
                self.assertEqual([body['text'] for body in sent_text], ['保留的输入草稿'])
                page.locator('[data-key="ctrl+alt+s"]').click()
                page.wait_for_function("!document.getElementById('clearInput').disabled")
                shortcuts = [body for endpoint, body in POSTS if endpoint == 'remote/input' and body.get('key') == 'ctrl+alt+s']
                self.assertEqual([(body['action'], body['key']) for body in shortcuts], [('key', 'ctrl+alt+s')])
                self.assertTrue(shortcuts[0]['session'])
                self.assertEqual(sent_text[0]['session'], shortcuts[0]['session'])
                page.locator('[data-key="Return"]').click()
                page.wait_for_function("!document.getElementById('clearInput').disabled")
                page.locator('#clearInput').click()
                page.wait_for_function("document.getElementById('inputStatus').textContent.includes('已清空')")
                self.assertEqual(len([body for endpoint, body in POSTS if endpoint == 'remote/input' and body.get('key') == 'Return']), 1)
                clear_sessions = [body['session'] for endpoint, body in POSTS if endpoint == 'input' and body.get('action') == 'clear']
                self.assertEqual(clear_sessions, [sent_text[0]['session']])
                self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'), width)
                page.locator('#remoteImage').wait_for(state='visible')
                if width > 700:
                    left = page.locator('.remote-grid > .primary-column > .card').bounding_box()
                    right = page.locator('#inputSection').bounding_box()
                    self.assertLessEqual(abs(left['y'] + left['height'] - right['y'] - right['height']), 1)
                for target in ['screen', 'maintenance', 'network', 'remote']:
                    page.locator(f'[data-page="{target}"]').click()
                    page.reload()
                    page.wait_for_function("document.getElementById('topHostname').textContent === 'test-kiosk'")
                    self.assertTrue(page.locator(f'#page-{target}').is_visible())
                page.locator('#remoteImage').wait_for(state='visible')
                page.evaluate('window.scrollTo(0,0)')
                page.screenshot(path=str(artifacts / f'{name}.png'), full_page=True)
                self.assertFalse(errors, errors)
                page.close()
            browser.close()


if __name__ == '__main__':
    unittest.main(verbosity=2)
