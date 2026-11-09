"""Browser-only onboarding checks with a local network-state fixture."""
import base64
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import hashlib
import os
from pathlib import Path
import struct
import subprocess
import threading
import unittest
import zlib
from playwright.sync_api import sync_playwright

ROOT = Path(__file__).resolve().parents[2]
STATE = {}


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_GET(self):
        if self.path.startswith('/maintenance-access.js'):
            data = 'window.screenMaintenanceAccess=' + json.dumps(STATE) + ';'
            content_type = 'text/javascript'
        else:
            data = (ROOT / 'iso-build/assets/unconfigured.html').read_text(encoding='utf8').replace(
                'file:///var/lib/screen-kiosk/maintenance-access.js', '/maintenance-access.js')
            content_type = 'text/html; charset=utf-8'
        body = data.encode('utf8')
        self.send_response(200)
        self.send_header('Content-Type', content_type)
        self.send_header('Content-Length', str(len(body)))
        self.end_headers()
        self.wfile.write(body)


def qr_data(url):
    chroot = os.environ.get('SCREEN_QR_TEST_CHROOT')
    if chroot:
        # Optional real codes for visual review using an existing image build.
        png = subprocess.check_output(['wsl', '-d', 'Debian', '-u', 'root', '--', 'chroot', chroot, '/usr/bin/qrencode', '-t', 'PNG', '-o', '-'], input=url.encode())
    else:
        # Distinct PNG fixtures suffice for DOM/layout tests, without qrencode.
        def chunk(kind, data):
            return struct.pack('!I', len(data)) + kind + data + struct.pack('!I', zlib.crc32(kind + data))
        png = b'\x89PNG\r\n\x1a\n' + chunk(b'IHDR', struct.pack('!IIBBBBB', 1, 1, 8, 2, 0, 0, 0)) + chunk(b'IDAT', zlib.compress(b'\x00' + hashlib.sha256(url.encode()).digest()[:3])) + chunk(b'IEND', b'')
    return 'data:image/png;base64,' + base64.b64encode(png).decode()


def link(kind, address):
    url = address + '/#page=network'
    return {'id': 'ethernet' if kind == 'ethernet' else 'wireless', 'type': kind,
            'url': url, 'qr': qr_data(url)}


class UnconfiguredQRBrowserTests(unittest.TestCase):
    def assert_layout(self, page, width, height):
        panel = page.locator('#phoneSetup')
        last_card = panel if panel.is_visible() else page.locator('.setup-intro .guide')
        card = last_card.bounding_box()
        gap = page.locator('footer').bounding_box()['y'] - (card['y'] + card['height'])
        self.assertGreaterEqual(gap, 8)
        self.assertLessEqual(gap, 24)
        for code in panel.locator('img:visible').all():
            box = code.bounding_box()
            self.assertAlmostEqual(box['width'], box['height'], delta=1)
        self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'), width)
        if width >= 1280:
            self.assertLessEqual(page.evaluate('document.documentElement.scrollHeight'), height)

    def test_two_codes_update_independently_and_disappeared_interfaces_are_removed(self):
        server = ThreadingHTTPServer(('127.0.0.1', 0), Handler)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        ethernet = link('ethernet', 'http://192.168.1.85')
        hotspot = link('hotspot', 'http://192.168.50.1')
        changed = link('ethernet', 'http://192.168.1.90')
        wifi = link('wifi', 'http://192.168.1.86')
        join_qr = qr_data('WIFI:T:WPA;S:Screen-test;P:test-password;;')
        try:
            with sync_playwright() as p:
                browser = p.chromium.launch()
                for width, height in [(1920, 1080), (1280, 720), (390, 844)]:
                    STATE.clear()
                    STATE.update(setupLinks=[ethernet, hotspot], active=True, ssid='Screen-test', password='test-password', qr=join_qr)
                    page = browser.new_page(viewport={'width': width, 'height': height})
                    errors = []
                    page.on('pageerror', lambda error: errors.append(str(error)))
                    # Exercise the exact periodic refresh handler without a 10-second wait.
                    page.add_init_script('window.setInterval=(fn)=>{window.refreshAccess=fn;return 1;}')
                    page.goto(f'http://127.0.0.1:{server.server_port}/')
                    page.wait_for_function("document.querySelectorAll('.setup-code').length===2")
                    self.assertEqual(page.locator('#setupCodes img').count(), 2)
                    self.assertTrue(page.locator('#wifiQR').is_visible())
                    self.assertEqual(page.locator('#wifiQR').get_attribute('src'), join_qr)
                    self.assertNotIn('test-password', page.locator('body').inner_text())
                    self.assertIn('维护热点', page.locator('[data-connection="wireless"]').inner_text())
                    self.assert_layout(page, width, height)
                    page.evaluate("window.wirelessCard=document.querySelector('[data-connection=wireless]');window.wirelessMutations=0;new MutationObserver(m=>window.wirelessMutations+=m.length).observe(window.wirelessCard.querySelector('img'),{attributes:true,attributeFilter:['src']})")
                    STATE['setupLinks'] = [changed, hotspot]
                    page.evaluate('refreshAccess()')
                    page.wait_for_function("document.querySelector('[data-connection=ethernet] .setup-url').textContent.includes('.90/')")
                    self.assertTrue(page.evaluate("window.wirelessCard===document.querySelector('[data-connection=wireless]')"))
                    self.assertEqual(page.evaluate('wirelessMutations'), 0)
                    output = ROOT / 'deploy-artifacts/qr-preview'
                    output.mkdir(parents=True, exist_ok=True)
                    page.screenshot(path=str(output / f'dual-{width}.png'), full_page=True)
                    STATE['setupLinks'] = [hotspot]
                    page.evaluate('refreshAccess()')
                    page.locator('[data-connection="ethernet"]').wait_for(state='detached')
                    self.assertTrue(page.locator('#wifiQR').is_visible())
                    self.assert_layout(page, width, height)
                    STATE.update(setupLinks=[ethernet, wifi], active=False)
                    page.evaluate('refreshAccess()')
                    page.locator('[data-connection="ethernet"]').wait_for(state='visible')
                    self.assertTrue(page.locator('#wifiQR').is_hidden())
                    self.assert_layout(page, width, height)
                    STATE.update(setupLinks=[wifi], active=False)
                    page.evaluate('refreshAccess()')
                    page.wait_for_function("document.querySelectorAll('.setup-code').length===1 && document.querySelector('.setup-url').textContent.includes('.86/')")
                    self.assertIn('Wi-Fi 网络', page.locator('#setupCodes').inner_text())
                    self.assertTrue(page.locator('#wifiAccess').is_hidden())
                    self.assertIsNone(page.locator('#wifiQR').get_attribute('src'))
                    self.assert_layout(page, width, height)
                    STATE.update(setupLinks=[])
                    page.evaluate('refreshAccess()')
                    page.locator('#phoneSetup').wait_for(state='hidden')
                    self.assert_layout(page, width, height)
                    self.assertFalse(errors, errors)
                    page.close()
                browser.close()
        finally:
            server.shutdown()
            server.server_close()


if __name__ == '__main__':
    unittest.main()
