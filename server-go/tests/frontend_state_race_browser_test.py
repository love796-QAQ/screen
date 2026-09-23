#!/usr/bin/env python3
"""Chromium regression coverage for delayed platform and directory responses."""
from __future__ import annotations

import json
import threading
import time
import unittest
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import urlparse

from playwright.sync_api import sync_playwright

WEB = Path(__file__).resolve().parents[1] / "web"


class Fixture(BaseHTTPRequestHandler):
    directory_mode = "ok"
    admin_calls = 0

    def log_message(self, *_):
        pass

    def reply(self, value, status=200):
        data = json.dumps(value).encode()
        try:
            self.send_response(status); self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data))); self.end_headers(); self.wfile.write(data)
        except ConnectionAbortedError:
            pass

    def do_GET(self):  # noqa: N802
        path = urlparse(self.path).path
        if path in {"/admin", "/admin.html"}:
            data = (WEB / "admin.html").read_bytes(); self.send_response(200); self.send_header("Content-Type", "text/html")
            self.send_header("Content-Length", str(len(data))); self.end_headers(); return self.wfile.write(data)
        if path in {"/auth.js", "/host-trust.js", "/time.js", "/select-ui.js", "/admin-ui.css", "/scrollbars.css"}:
            data = (WEB / path.lstrip("/")).read_bytes(); self.send_response(200); self.send_header("Content-Type", "text/javascript" if path.endswith(".js") else "text/css")
            self.send_header("Content-Length", str(len(data))); self.end_headers(); return self.wfile.write(data)
        if path == "/api/v1/auth/me": return self.reply({"username":"fixture","role":"admin","platformAdmin":True,"expiresAt":"2099-01-01T00:00:00Z"})
        if path == "/api/v1/organization-directory":
            if self.__class__.directory_mode == "503": return self.reply({"error":"temporarily unavailable"}, 503)
            if self.__class__.directory_mode == "403": return self.reply({"error":"forbidden"}, 403)
            if self.__class__.directory_mode == "401": return self.reply({"error":"unauthorized"}, 401)
            if self.__class__.directory_mode == "empty": return self.reply([])
            return self.reply([{"id":"org-a","name":"组织 A","active":True}])
        if path == "/api/v1/platform-administrators":
            self.__class__.admin_calls += 1; call = self.__class__.admin_calls
            time.sleep(.35 if call % 2 else .04)
            return self.reply([{"id":str(call),"username":"旧数据" if call % 2 else "新数据","state":"active"}])
        if path.startswith("/api/v1/organizations/org-a/"):
            return self.reply([])
        if path in {"/api/v1/trash/organizations", "/api/v1/schools", "/api/v1/canteens", "/api/v1/gateways", "/api/v1/devices", "/api/v1/gateways/pending", "/api/v1/audits", "/api/v1/ssh-identities"}:
            return self.reply([])
        return self.reply([])


class FrontendStateRaceBrowserTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.server = ThreadingHTTPServer(("127.0.0.1", 0), Fixture)
        cls.thread = threading.Thread(target=cls.server.serve_forever, daemon=True); cls.thread.start()
        cls.base = f"http://127.0.0.1:{cls.server.server_port}/admin"

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown(); cls.thread.join()

    def setUp(self):
        Fixture.directory_mode = "ok"; Fixture.admin_calls = 0
        self.playwright = sync_playwright().start(); self.browser = self.playwright.chromium.launch(headless=True)
        self.page = self.browser.new_page(); self.page.goto(self.base, wait_until="domcontentloaded")
        self.page.locator("body.authenticated").wait_for()
        self.page.wait_for_function("() => ManagementSettings.state.organizations.length === 1")

    def tearDown(self):
        self.browser.close(); self.playwright.stop()

    def test_delayed_platform_callback_cannot_hide_overview_selector(self):
        self.page.locator('[data-view="platform"]').click()
        self.page.locator('[data-view="overview"]').click()
        self.page.wait_for_timeout(500)
        self.assertFalse(self.page.locator("#globalOrganizationControl").is_hidden())

    def test_latest_platform_administrators_response_wins(self):
        self.page.locator('[data-view="platform"]').click()
        self.page.locator('[data-settings="platformAdmins"]').click()
        self.page.locator(".management-refactor").get_by_text("旧数据").wait_for()
        Fixture.admin_calls = 0
        self.page.evaluate("() => { window.PlatformSettings.render('platformAdmins'); window.PlatformSettings.render('platformAdmins'); }")
        self.page.locator(".management-refactor").get_by_text("新数据").wait_for()
        self.assertNotIn("旧数据", self.page.locator(".management-refactor").inner_text())

    def test_directory_error_preserves_snapshot_but_forbidden_and_empty_clear_it(self):
        state = "ManagementSettings.state"
        self.page.evaluate(f"() => {state}.organizations.length")
        Fixture.directory_mode = "503"
        self.page.evaluate("() => ManagementSettings.refresh().catch(() => {})")
        self.page.wait_for_timeout(150)
        self.assertEqual(self.page.evaluate(f"() => {state}.organizations[0]?.id"), "org-a")
        self.assertIn("加载失败", self.page.locator("#organizationSection").inner_text())
        Fixture.directory_mode = "403"
        self.page.evaluate("() => ManagementSettings.refresh().catch(() => {})")
        self.page.wait_for_timeout(150)
        self.assertEqual(self.page.evaluate(f"() => {state}.organizations.length"), 0)

    def test_directory_snapshot_is_never_reused_after_account_context_changes(self):
        state = "ManagementSettings.state"
        Fixture.directory_mode = "503"
        self.page.evaluate("""() => {
            identity = {...identity, username: 'another-account'};
            identityToken = RemoteOpsAuth.token();
            return ManagementSettings.refresh().catch(() => {});
        }""")
        self.page.wait_for_timeout(150)
        self.assertEqual(self.page.evaluate("() => ManagementSettings.state.organizations.length"), 0)
        Fixture.directory_mode = "ok"
        self.page.evaluate("() => ManagementSettings.refresh()")
        self.page.wait_for_timeout(150)
        Fixture.directory_mode = "401"
        self.page.evaluate("() => ManagementSettings.refresh().catch(() => {})")
        self.page.wait_for_timeout(150)
        self.assertEqual(self.page.evaluate(f"() => {state}.organizations.length"), 0)
        # Restore the fixture session only for the separate legitimate-empty
        # directory case; a real 401 remains signed out.
        self.page.evaluate("() => RemoteOpsAuth.setToken({username:'fixture',role:'admin',expiresAt:'2099-01-01T00:00:00Z'})")
        Fixture.directory_mode = "empty"
        self.page.evaluate("() => ManagementSettings.refresh()")
        self.page.wait_for_timeout(150)
        self.assertEqual(self.page.evaluate(f"() => {state}.organizations.length"), 0)


if __name__ == "__main__":
    unittest.main()
