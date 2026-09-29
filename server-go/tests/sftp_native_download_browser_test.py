#!/usr/bin/env python3
"""Chromium check that the SFTP page starts a native attachment download."""
from __future__ import annotations

import json
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
import threading
import time
import unittest
from urllib.parse import urlparse, parse_qs

from playwright.sync_api import sync_playwright

WEB = Path(__file__).resolve().parents[1] / "web"
PAYLOAD = bytes(range(256)) * 1024


class Handler(BaseHTTPRequestHandler):
    downloads: list[tuple[str, str]] = []
    authenticated_downloads: list[bool] = []
    completed_downloads = 0
    detached = False
    force_closed = False

    def log_message(self, *_):
        pass

    def send_body(self, status: int, kind: str, body: bytes, extra=()):
        self.send_response(status)
        self.send_header("Content-Type", kind)
        self.send_header("Content-Length", str(len(body)))
        for key, value in extra:
            self.send_header(key, value)
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        parsed = urlparse(self.path)
        if parsed.path == "/api/v1/auth/me":
            return self.send_body(200, "application/json", b'{"username":"fixture","role":"admin"}')
        if parsed.path == "/api/v1/ssh-host-trust/sessions/s1":
            return self.send_body(200, "application/json", b'{"state":"trusted"}')
        if parsed.path == "/api/v1/sessions/s1/sftp/download":
            query = parse_qs(parsed.query)
            preflight = query.get("preflight") == ["1"]
            authenticated = self.headers.get("Cookie") == "remote_ops_session=fixture"
            Handler.authenticated_downloads.append(authenticated)
            if not authenticated:
                return self.send_body(401, "text/plain", b"unauthorized")
            if Handler.detached:
                return self.send_body(404, "text/plain", b"detached")
            Handler.downloads.append((query.get("path", [""])[0], "preflight" if preflight else "download"))
            if preflight:
                return self.send_body(200, "application/json", json.dumps({"ok": True, "bytes": len(PAYLOAD)}).encode())
            self.send_response(200)
            self.send_header("Content-Type", "application/octet-stream")
            self.send_header("Content-Length", str(len(PAYLOAD)))
            self.send_header("Content-Disposition", 'attachment; filename="fixture.bin"')
            self.end_headers()
            for offset in range(0, len(PAYLOAD), 4096):
                self.wfile.write(PAYLOAD[offset:offset + 4096])
                self.wfile.flush()
                time.sleep(0.02)
            Handler.completed_downloads += 1
            return
        if parsed.path.startswith("/") and parsed.path[1:] in {"sftp.html", "auth.js", "host-trust.js", "time.js", "scrollbars.css"}:
            file = WEB / parsed.path.lstrip("/")
            kind = "text/html; charset=utf-8" if file.suffix == ".html" else "text/javascript; charset=utf-8" if file.suffix == ".js" else "text/css; charset=utf-8"
            return self.send_body(200, kind, file.read_bytes())
        self.send_body(404, "text/plain", b"not found")

    def do_POST(self):
        if self.path == "/api/v1/sessions/s1/detach":
            Handler.detached = True
            return self.send_body(200, "application/json", b'{"detached":true}')
        if self.path == "/api/v1/sessions/s1/sftp/list":
            body = json.dumps({"path": "/tmp", "entries": [{"name": "fixture.bin", "size": len(PAYLOAD), "mode": "-rw-r--r--", "modTime": "2026-09-29T00:00:00Z", "isDir": False}]}).encode()
            return self.send_body(200, "application/json", body)
        self.send_body(404, "text/plain", b"not found")

    def do_DELETE(self):
        Handler.force_closed = True
        self.send_response(204)
        self.send_header("Content-Length", "0")
        self.end_headers()


class SFTPNativeDownloadBrowserTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        Handler.downloads = []
        Handler.authenticated_downloads = []
        Handler.completed_downloads = 0
        Handler.detached = False
        Handler.force_closed = False
        cls.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        cls.thread = threading.Thread(target=cls.server.serve_forever, daemon=True)
        cls.thread.start()
        cls.base = f"http://127.0.0.1:{cls.server.server_port}"

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()
        cls.thread.join(timeout=5)

    def test_single_file_uses_browser_native_download(self):
        with sync_playwright() as p:
            browser = p.chromium.launch(headless=True)
            context = browser.new_context(accept_downloads=True)
            context.add_cookies([{"name": "remote_ops_session", "value": "fixture", "url": self.base}])
            page = context.new_page()
            page.goto(self.base + "/sftp.html?session=s1", wait_until="domcontentloaded")
            page.get_by_role("button", name="下载", exact=True).wait_for()
            for width, height in ((1280, 720), (360, 800)):
                page.set_viewport_size({"width": width, "height": height})
                layout = page.locator("#msg").evaluate("el => { const text=el.firstChild, lines=new Map(), box=el.getBoundingClientRect(); for(let i=0;i<text.length;i++){const r=document.createRange();r.setStart(text,i);r.setEnd(text,i+1);const rect=r.getBoundingClientRect(),key=Math.round(rect.top);lines.set(key,(lines.get(key)||'')+text.textContent[i]);} return {parts:[...lines.values()], right:box.right, width:box.width, viewport:document.documentElement.clientWidth, scroll:document.documentElement.scrollWidth}; }")
                if width > 760:
                    self.assertEqual(len(layout["parts"]), 1, f"status text wrapped at viewport width {width}: {layout['parts']}")
                else:
                    self.assertLessEqual(len(layout["parts"]), 2, f"status text wrapped excessively at viewport width {width}: {layout['parts']}")
                    self.assertTrue(all(len(part.strip()) >= 3 for part in layout["parts"]), f"status text has an orphan fragment at viewport width {width}: {layout}")
                self.assertLessEqual(layout["right"], layout["viewport"], f"status capsule overflowed at viewport width {width}")
                self.assertLessEqual(layout["scroll"], width, f"page overflowed at viewport width {width}")
            page.set_viewport_size({"width": 1280, "height": 720})
            with page.expect_download(timeout=8000) as download_info:
                page.get_by_role("button", name="下载", exact=True).click()
            download = download_info.value
            page.close()
            self.assertEqual(download.suggested_filename, "fixture.bin")
            self.assertEqual(Path(download.path()).read_bytes(), PAYLOAD)
            self.assertEqual(Handler.downloads, [("/tmp/fixture.bin", "preflight"), ("/tmp/fixture.bin", "download")])
            self.assertEqual(Handler.authenticated_downloads, [True, True])
            self.assertTrue(Handler.detached, "pagehide must use restricted detach rather than force-close")
            self.assertFalse(Handler.force_closed, "pagehide must not issue the force-close DELETE")
            self.assertEqual(Handler.completed_downloads, 1, "closing the page interrupted an already opened download")
            context.close()
            browser.close()


if __name__ == "__main__":
    unittest.main(verbosity=2)
