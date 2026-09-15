#!/usr/bin/env python3
"""Browser regression coverage for login form Enter handling."""
from __future__ import annotations

import json
import threading
import unittest
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import urlparse

from playwright.sync_api import sync_playwright


WEB = Path(__file__).resolve().parents[1] / "web"


class FixtureHandler(BaseHTTPRequestHandler):
    login_requests: list[dict[str, object]] = []

    def log_message(self, _format: str, *_args: object) -> None:
        pass

    def send_json(self, value: object, status: int = HTTPStatus.OK) -> None:
        data = json.dumps(value).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self) -> None:  # noqa: N802
        path = urlparse(self.path).path
        if path in {"/admin", "/admin.html"}:
            data = (WEB / "admin.html").read_bytes()
            self.send_response(HTTPStatus.OK)
            self.send_header("Content-Type", "text/html; charset=utf-8")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)
            return
        if path in {"/auth.js", "/time.js", "/select-ui.js", "/host-trust.js", "/scrollbars.css", "/select-ui.css", "/admin-ui.css"}:
            data = (WEB / path.lstrip("/")).read_bytes()
            self.send_response(HTTPStatus.OK)
            self.send_header("Content-Type", "text/javascript" if path.endswith(".js") else "text/css")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)
            return
        if path == "/api/v1/auth/me":
            if len(FixtureHandler.login_requests) >= 2:
                return self.send_json({"username": "fixture", "role": "admin", "platformAdmin": True, "expiresAt": "2099-01-01T00:00:00Z"})
            return self.send_json({"error": "not logged in"}, HTTPStatus.UNAUTHORIZED)
        self.send_json([])

    def do_POST(self) -> None:  # noqa: N802
        if self.path != "/api/v1/auth/login":
            return self.send_json({})
        length = int(self.headers.get("Content-Length", "0"))
        FixtureHandler.login_requests.append(json.loads(self.rfile.read(length)))
        if len(FixtureHandler.login_requests) == 1:
            return self.send_json({"error": "invalid"}, HTTPStatus.UNAUTHORIZED)
        self.send_json({"username": "fixture", "role": "admin", "platformAdmin": True, "expiresAt": "2099-01-01T00:00:00Z"})


class LoginSubmitBrowserTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        FixtureHandler.login_requests = []
        cls.server = ThreadingHTTPServer(("127.0.0.1", 0), FixtureHandler)
        cls.thread = threading.Thread(target=cls.server.serve_forever, daemon=True)
        cls.thread.start()
        cls.base_url = f"http://127.0.0.1:{cls.server.server_port}"

    @classmethod
    def tearDownClass(cls) -> None:
        cls.server.shutdown()
        cls.thread.join(timeout=5)

    def test_enter_click_retry_and_native_password_field(self) -> None:
        with sync_playwright() as playwright:
            browser = getattr(playwright, __import__("os").environ.get("PLAYWRIGHT_BROWSER", "chromium")).launch(headless=True)
            page = browser.new_page()
            page.goto(self.base_url + "/admin", wait_until="domcontentloaded")
            page.locator("#username").fill("fixture")
            password = page.locator("#password")
            password.fill("not-a-real-password")
            password.dispatch_event("keydown", {"key": "Enter", "isComposing": True})
            page.wait_for_timeout(100)
            self.assertEqual(len(FixtureHandler.login_requests), 0, "IME composition must not submit")
            self.assertEqual(password.get_attribute("type"), "password")
            self.assertEqual(page.locator("#loginPasswordToggle").count(), 0, "use the browser native password reveal control")
            password.press("Enter")
            page.wait_for_function("document.querySelector('#loginStatus').textContent.includes('登录失败')")
            self.assertEqual(len(FixtureHandler.login_requests), 1, "Enter must create exactly one request")
            password.fill("not-a-real-password")
            page.locator("#loginSubmit").click()
            page.locator("body.authenticated").wait_for()
            self.assertEqual(len(FixtureHandler.login_requests), 2, "a failed request must permit click retry")
            self.assertEqual(FixtureHandler.login_requests[0], {"username": "fixture", "password": "not-a-real-password"})
            browser.close()


if __name__ == "__main__":
    unittest.main(verbosity=2)
