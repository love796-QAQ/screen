"""Real browser UI checks against a loopback API fixture; never contacts devices."""
import datetime
import base64
import hashlib
import socket
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
from pathlib import Path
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
        self.wfile.write(body)

    def do_GET(self):
        path = self.path.split('?', 1)[0]
        endpoint = path.split('/api/v1/terminal/')[-1]
        fixtures = {
            'capabilities': CAPS,
            'info': {'hostname': 'test-kiosk', 'terminalVersion': 'v1.1.0', 'agentVersion': '1.1.0', 'addresses': ['eth0: 192.168.1.90']},
            'kiosk': {'url': 'https://example.org'},
            'agent': {'url': 'https://ops.example.org', 'connectionStatus': 'connected', 'bindingStatus': 'bound'},
            'network': {'devices': [{'device': 'eth0', 'type': 'ethernet', 'state': 'connected', 'connection': 'Wired', 'ipv4': '192.168.1.90/24', 'gateway': '192.168.1.1', 'dns': ['1.1.1.1'], 'mode': 'dhcp'}, {'device': 'wlan0', 'type': 'wifi', 'state': 'connected', 'connection': 'Office', 'ssid': 'Office', 'wifiMode': 'infrastructure', 'ipv4': '', 'dns': [], 'mode': 'dhcp'}]},
            'network/wifi': {'networks': [{'ssid': 'Office <safe>', 'signal': '85', 'security': 'WPA2', 'inUse': ''}]},
            'network/hotspot': {'supported': True, 'interfaces': [{'name': 'wlan0', 'ap': True}], 'active': False, 'ssid': 'Screen-test', 'address': 'http://192.168.50.1/'},
            'network/confirm': {'pending': True, 'token': 'a' * 32, 'expiresAt': EXPIRY},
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
            except (BrokenPipeError, ConnectionResetError, OSError):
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
        if endpoint == 'network/apply':
            self.reply({'pending': True, 'confirmationRequired': True, 'token': 'a' * 32, 'expiresAt': EXPIRY})
        elif endpoint == 'network/hotspot':
            self.reply({'supported': True, 'interfaces': [{'name': 'wlan0', 'ap': True}], 'active': body.get('action') == 'start', 'ssid': 'Screen-test', 'password': 'test-password'})
        else:
            self.reply({'sent': True, 'confirmed': body.get('confirmed', False)})


class TerminalBrowserTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.server = ThreadingHTTPServer(('127.0.0.1', 0), Handler)
        threading.Thread(target=cls.server.serve_forever, daemon=True).start()
        cls.url = 'http://127.0.0.1:%d/api/v1/terminal-config/test/' % cls.server.server_port

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()
        cls.server.server_close()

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
            page.locator('#networkDevices').filter(has_text='eth0').wait_for()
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
            page.locator('#revealHotspot').click()
            page.locator('#hotspotCredentials').filter(has_text='test-password').wait_for()
            page.locator('#startHotspot').click()
            page.wait_for_function("document.getElementById('hotspotMessage').textContent.includes('已开启')")
            start = next(body for endpoint, body in POSTS if endpoint == 'network/hotspot' and body.get('action') == 'start')
            self.assertEqual(start['interface'], 'wlan0')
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

    def test_direct_ip_confirmation_link_and_fragment_recovery(self):
        with sync_playwright() as p:
            browser = p.chromium.launch()
            page = browser.new_page(viewport={'width': 390, 'height': 844})
            origin = self.url.split('/api/v1/terminal-config/')[0]
            page.goto(origin + '/#network-token=' + 'a' * 32)
            page.locator('#networkCheckpoint').wait_for(state='visible')
            self.assertTrue(page.locator('#page-network').is_visible())
            self.assertEqual(page.evaluate('location.hash'), '')
            page.locator('#netMode').select_option('static')
            page.locator('#netAddress').fill('192.168.1.91')
            page.locator('#newAddressLink').click()
            page.locator('#checkpointLink').wait_for(state='visible')
            link = page.locator('#checkpointLink').get_attribute('href')
            self.assertTrue(link.startswith('http://192.168.1.91:'), link)
            self.assertIn('#network-token=', link)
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
                page.locator('#networkDevices').filter(has_text='eth0').wait_for()
                self.assertTrue(page.locator('#applyNetwork').is_hidden() or page.locator('#applyNetwork').is_disabled())
                self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'), 1366)
                browser.close()
        finally:
            CAPS.update(manage=True, input=True)

    def test_separate_wired_and_wifi_forms(self):
        with sync_playwright() as p:
            browser = p.chromium.launch()
            for width in [1366, 390]:
                POSTS.clear()
                page = browser.new_page(viewport={'width': width, 'height': 900})
                errors = []
                page.on('pageerror', lambda error: errors.append(str(error)))
                page.goto(self.url)
                page.locator('[data-page="network"]').click()
                page.wait_for_function("document.getElementById('wifiNetDevice').value === 'wlan0'")
                self.assertEqual(page.locator('#netType').count(), 0)
                self.assertTrue(page.locator('#ethernetConfig').is_visible())
                self.assertTrue(page.locator('#wifiConfig').is_visible())
                page.locator('#netMode').select_option('static')
                page.locator('#netAddress').fill('192.168.1.91')
                page.locator('#wifiNetwork').fill('Office')
                page.locator('#wifiPassword').fill('test-password')
                self.assertEqual(page.locator('#wifiNetMode').input_value(), 'dhcp')
                page.locator('#applyNetwork').click()
                page.locator('#networkCheckpoint').wait_for(state='visible')
                wired = [body for endpoint, body in POSTS if endpoint == 'network/apply'][-1]
                self.assertEqual((wired['type'], wired['device'], wired['address']), ('ethernet', 'eth0', '192.168.1.91'))
                self.assertNotIn('ssid', wired)
                self.assertNotIn('password', wired)
                self.assertEqual(page.locator('#wifiPassword').input_value(), 'test-password')
                page.locator('#confirmNetwork').click()
                page.locator('#networkCheckpoint').wait_for(state='hidden')
                page.locator('#connectWifi').click()
                page.locator('#networkCheckpoint').wait_for(state='visible')
                wifi = [body for endpoint, body in POSTS if endpoint == 'network/apply'][-1]
                self.assertEqual((wifi['type'], wifi['device'], wifi['mode'], wifi['ssid']), ('wifi', 'wlan0', 'dhcp', 'Office'))
                self.assertEqual(wifi.get('address', ''), '')
                self.assertEqual(page.locator('#wifiPassword').input_value(), '')
                self.assertEqual(page.locator('#netAddress').input_value(), '192.168.1.91')
                self.assertEqual(page.locator('label[for="netDevice"], label[for="wifiNetDevice"], label[for="hotspotInterface"]').count(), 0)
                self.assertTrue(page.locator('#netDevice').is_hidden())
                self.assertTrue(page.locator('#wifiNetDevice').is_hidden())
                page.locator('#confirmNetwork').click()
                page.locator('#networkCheckpoint').wait_for(state='hidden')
                page.locator('#wifiNetMode').select_option('static')
                page.locator('#wifiNetAddress').fill('192.168.2.25')
                page.locator('#wifiNetPrefix').fill('255.255.255.0')
                page.locator('#wifiApplyNetwork').click()
                page.locator('#networkCheckpoint').wait_for(state='visible')
                params = [body for endpoint, body in POSTS if endpoint == 'network/apply'][-1]
                self.assertEqual((params['ssid'], params['address'], params['prefix'], params['password']), ('Office', '192.168.2.25', 24, ''))

                self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'), width)
                self.assertFalse(errors, errors)
                page.screenshot(path=str(Path(__file__).parent / 'artifacts-terminal-ui-20261019' / f'network-separated-{width}.png'), full_page=True)
                page.close()
            page = browser.new_page()
            page.route('**/api/v1/terminal/network', lambda route: route.fulfill(status=200, content_type='application/json', body=json.dumps({'devices': [{'device': 'eth0', 'type': 'ethernet', 'state': 'connected'}]})))
            page.goto(self.url)
            page.locator('[data-page="network"]').click()
            page.locator('#wifiUnavailable').wait_for(state='visible')
            self.assertTrue(page.locator('#wifiApplyNetwork').is_disabled())
            self.assertTrue(page.locator('#scanWifi').is_disabled())
            self.assertTrue(page.locator('#applyNetwork').is_enabled())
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
            page.wait_for_timeout(1100)
            self.assertEqual(len(captures), 2)
            self.assertGreaterEqual(captures[1] - first, 5.0)
            self.assertLess(captures[1] - first, 5.8)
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
                self.assertEqual([label.strip() for label in page.locator('.primary-nav button').all_text_contents()], ['大屏设置', '设备维护', '网络设置', '远程大屏'])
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
                self.assertEqual([body for endpoint, body in POSTS if endpoint == 'input' and 'text' in body], [{'text': '保留的输入草稿'}])
                page.locator('[data-key="ctrl+alt+s"]').click()
                page.wait_for_function("!document.getElementById('clearInput').disabled")
                shortcuts = [body for endpoint, body in POSTS if endpoint == 'remote/input' and body.get('key') == 'ctrl+alt+s']
                self.assertEqual([(body['action'], body['key']) for body in shortcuts], [('key', 'ctrl+alt+s')])
                self.assertTrue(shortcuts[0]['session'])
                page.locator('[data-key="Return"]').click()
                page.wait_for_function("!document.getElementById('clearInput').disabled")
                page.locator('#clearInput').click()
                page.wait_for_function("document.getElementById('inputStatus').textContent.includes('已清空')")
                self.assertEqual(len([body for endpoint, body in POSTS if endpoint == 'remote/input' and body.get('key') == 'Return']), 1)
                self.assertEqual(len([body for endpoint, body in POSTS if endpoint == 'input' and body.get('action') == 'clear']), 1)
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
