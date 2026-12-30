#!/usr/bin/env python3
"""Real-Chromium coverage for overview audit refresh on organization changes."""
import json
import threading
import time
import unittest
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlparse

from playwright.sync_api import sync_playwright


WEB = Path(__file__).resolve().parents[1] / 'web'


class Fixture(BaseHTTPRequestHandler):
    b_started = threading.Event()

    def log_message(self, _format, *_args):
        pass

    def reply(self, payload, status=HTTPStatus.OK):
        body = json.dumps(payload).encode()
        self.send_response(status)
        self.send_header('Content-Type', 'application/json; charset=utf-8')
        self.send_header('Content-Length', str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def file(self, path, content_type):
        body = path.read_bytes()
        self.send_response(HTTPStatus.OK)
        self.send_header('Content-Type', content_type)
        self.send_header('Content-Length', str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        parsed = urlparse(self.path)
        path = parsed.path
        if path in ('/admin', '/admin.html'):
            return self.file(WEB / 'admin.html', 'text/html; charset=utf-8')
        if path in ('/headscale.js', '/auth.js', '/time.js', '/select-ui.js', '/host-trust.js', '/scrollbars.css', '/select-ui.css', '/admin-ui.css'):
            return self.file(WEB / path[1:], 'text/javascript' if path.endswith('.js') else 'text/css')
        if path == '/api/v1/auth/me':
            return self.reply({'username': 'fixture', 'role': 'admin', 'platformAdmin': True, 'expiresAt': '2099-01-01T00:00:00Z'})
        if path == '/api/v1/organization-directory':
            return self.reply([
                {'id': 'org-a', 'name': 'A', 'active': True},
                {'id': 'org-b', 'name': 'B', 'active': True},
                {'id': 'org-empty', 'name': 'Empty', 'active': True},
                {'id': 'org-error', 'name': 'Error', 'active': True},
            ])
        if path == '/api/v1/trash/organizations':
            return self.reply([])
        if path in ('/api/v1/schools', '/api/v1/canteens', '/api/v1/gateways', '/api/v1/devices', '/api/v1/gateways/pending'):
            return self.reply([])
        if path == '/api/v1/audits':
            org = parse_qs(parsed.query).get('organizationId', [''])[0]
            if org == 'org-b':
                Fixture.b_started.set()
                time.sleep(0.45)
                return self.reply([{'action': 'audit_b', 'gatewayId': 'audit-b', 'createdAt': '2099-01-01T00:00:00Z'}])
            if org == 'org-a':
                return self.reply([{'action': 'audit_a', 'gatewayId': 'audit-a', 'createdAt': '2099-01-01T00:00:00Z'}])
            if org == 'org-error':
                return self.reply({'error': 'audit unavailable'}, HTTPStatus.SERVICE_UNAVAILABLE)
            return self.reply([])
        if path.startswith('/api/v1/organizations/'):
            if path.endswith('/departments'):
                return self.reply([])
            return self.reply([])
        return self.reply([])


class OverviewOrganizationAuditsBrowserTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        Fixture.b_started.clear()
        cls.server = ThreadingHTTPServer(('127.0.0.1', 0), Fixture)
        cls.thread = threading.Thread(target=cls.server.serve_forever, daemon=True)
        cls.thread.start()
        cls.url = 'http://127.0.0.1:%d' % cls.server.server_port

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()
        cls.thread.join(timeout=5)

    def select_org(self, page, value):
        page.locator('#globalOrganizationControl select').select_option(value)

    def test_ui_switch_refreshes_recent_activity_and_ignores_late_response(self):
        with sync_playwright() as playwright:
            browser = playwright.chromium.launch(headless=True)
            page = browser.new_page()
            page.set_default_timeout(6000)
            page.goto(self.url + '/admin', wait_until='domcontentloaded')
            page.locator('body.authenticated').wait_for()
            page.locator('#globalOrganizationControl select').wait_for()

            self.select_org(page, 'org-b')
            self.assertTrue(Fixture.b_started.wait(2), 'B audit request did not start')
            self.select_org(page, 'org-a')
            page.locator('#recentActivity').filter(has_text='audit-a').wait_for()
            time.sleep(0.6)
            recent = page.locator('#recentActivity').text_content()
            self.assertIn('audit-a', recent)
            self.assertNotIn('audit-b', recent)

            self.select_org(page, 'org-b')
            page.locator('#recentActivity').filter(has_text='audit-b').wait_for()
            self.assertIn('audit-b', page.locator('#recentActivity').text_content())

            self.select_org(page, 'org-empty')
            page.locator('#recentActivity .muted').wait_for()
            self.assertEqual(page.locator('#recentActivity .error').count(), 0)

            self.select_org(page, 'org-error')
            page.locator('#recentActivity .error').wait_for()
            self.assertEqual(page.locator('#recentActivity .muted').count(), 0)
            browser.close()


if __name__ == '__main__':
    unittest.main(verbosity=2)
