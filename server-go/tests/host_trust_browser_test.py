#!/usr/bin/env python3
"""Real-Chromium checks for the shared SSH host-key confirmation gate."""
from __future__ import annotations

import json
import os
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from playwright.sync_api import sync_playwright

WEB = Path(__file__).resolve().parents[1] / "web"

class Handler(BaseHTTPRequestHandler):
    state = "untrusted"
    can_confirm = True
    confirms: list[dict] = []
    def log_message(self, *_): pass
    def send_json(self, value, code=200):
        body = json.dumps(value).encode(); self.send_response(code); self.send_header("Content-Type", "application/json"); self.send_header("Content-Length", str(len(body))); self.end_headers(); self.wfile.write(body)
    def do_GET(self):
        if self.path == "/auth.js": return self.file("auth.js", "text/javascript")
        if self.path == "/host-trust.js": return self.file("host-trust.js", "text/javascript")
        if self.path == "/":
            body = b'<script src="/auth.js"></script><script src="/host-trust.js"></script><script>RemoteOpsAuth.setToken({username:"fixture"});window.result=RemoteOpsHostTrust.gate("s1")</script>'
            self.send_response(200); self.send_header("Content-Type", "text/html"); self.send_header("Content-Length", str(len(body))); self.end_headers(); return self.wfile.write(body)
        if self.path == "/api/v1/ssh-host-trust/sessions/s1":
            return self.send_json({"state":self.state,"target":"192.168.1.10:22","algorithm":"ssh-ed25519","fingerprint":"SHA256:new","publicKey":"ssh-ed25519 AAAAfixture","oldFingerprint":"SHA256:old" if self.state == "changed" else "","canConfirm":self.can_confirm})
        self.send_json({}, 404)
    def do_POST(self):
        if self.path == "/api/v1/devices/d1/ssh-host-trust":
            n = int(self.headers.get("Content-Length", "0")); body = json.loads(self.rfile.read(n))
            if not body:
                return self.send_json({"state":"probe", "target":"192.168.1.10:22", "algorithm":"ssh-ed25519", "fingerprint":"SHA256:new", "publicKey":"ssh-ed25519 AAAAfixture", "canConfirm":Handler.can_confirm})
            Handler.confirms.append(body); Handler.state = "trusted"; return self.send_json({"state":"trusted", "fingerprint":"SHA256:new", "algorithm":"ssh-ed25519"})
        if self.path == "/api/v1/ssh-host-trust/confirm":
            n = int(self.headers.get("Content-Length", "0")); Handler.confirms.append(json.loads(self.rfile.read(n)))
            if Handler.state == "changed" and len(Handler.confirms) == 1: return self.send_json({"error":"SSH host key changed"}, 409)
            Handler.state = "trusted"; return self.send_json({"state":"trusted"})
        self.send_json({}, 404)
    def file(self, name, kind):
        data = (WEB / name).read_bytes(); self.send_response(200); self.send_header("Content-Type", kind); self.send_header("Content-Length", str(len(data))); self.end_headers(); self.wfile.write(data)

class HostTrustBrowserTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler); cls.thread = threading.Thread(target=cls.server.serve_forever, daemon=True); cls.thread.start(); cls.base = f"http://127.0.0.1:{cls.server.server_port}"
    @classmethod
    def tearDownClass(cls): cls.server.shutdown(); cls.thread.join(timeout=5)
    def run_gate(self, state, can_confirm=True):
        Handler.state, Handler.can_confirm, Handler.confirms = state, can_confirm, []
        playwright = sync_playwright().start(); browser = getattr(playwright, os.environ.get("PLAYWRIGHT_BROWSER", "chromium")).launch(headless=True); page = browser.new_page(); page.goto(self.base, wait_until="domcontentloaded"); return playwright, browser, page
    def test_unknown_confirm_then_trusted_and_terminal_sftp_use_gate(self):
        p,b,page = self.run_gate("untrusted")
        try:
            page.locator("#sshHostTrustDialog").wait_for(state="visible")
            self.assertIn("SHA256:new", page.locator("#sshHostTrustFingerprint").inner_text())
            page.locator("#sshHostTrustConfirm").click(); page.locator("#sshHostTrustDialog").wait_for(state="hidden")
            self.assertEqual(Handler.confirms, [{"sessionId":"s1", "publicKey":"ssh-ed25519 AAAAfixture", "expectedFingerprint":""}])
            self.assertIn('RemoteOpsHostTrust.gate(id)', (WEB / "terminal.html").read_text(encoding="utf-8"))
            self.assertIn('RemoteOpsHostTrust.gate(id)', (WEB / "sftp.html").read_text(encoding="utf-8"))
        finally: b.close(); p.stop()
    def test_changed_blocks_cancel_then_requires_explicit_recheck_and_update(self):
        p,b,page = self.run_gate("changed")
        try:
            page.locator("#sshHostTrustDialog").wait_for(state="visible")
            self.assertIn("SSH", page.locator("#sshHostTrustTitle").inner_text())
            page.locator("#sshHostTrustCancel").click(); page.locator("#sshHostTrustDialog").wait_for(state="hidden")
            self.assertEqual(Handler.confirms, [])
        finally: b.close(); p.stop()
        p,b,page = self.run_gate("changed")
        try:
            page.locator("#sshHostTrustDialog").wait_for(state="visible")
            page.locator("#sshHostTrustConfirm").click()
            self.assertEqual(len(Handler.confirms), 1, "409 must not silently accept the changed key")
            page.locator("#sshHostTrustConfirm").click(); page.locator("#sshHostTrustDialog").wait_for(state="hidden")
            self.assertEqual(len(Handler.confirms), 2)
        finally: b.close(); p.stop()
    def test_normal_user_cannot_confirm_and_trusted_does_not_prompt(self):
        p,b,page = self.run_gate("untrusted", False)
        try:
            page.locator("#sshHostTrustDialog").wait_for(state="visible")
            self.assertTrue(page.locator("#sshHostTrustConfirm").is_hidden())
            self.assertTrue(page.locator("#sshHostTrustError").inner_text())
            page.locator("#sshHostTrustCancel").click()
        finally: b.close(); p.stop()

    def test_settings_probe_requires_explicit_exact_key_confirmation(self):
        p,b,page = self.run_gate("untrusted")
        try:
            page.locator("#sshHostTrustDialog").wait_for(state="visible")
            page.locator("#sshHostTrustCancel").click(); page.locator("#sshHostTrustDialog").wait_for(state="hidden")
            page.evaluate("void RemoteOpsHostTrust.settings('/api/v1/devices/d1/ssh-host-trust','')")
            page.locator("#sshHostTrustDialog").wait_for(state="visible")
            page.locator("#sshHostTrustConfirm").click(); page.locator("#sshHostTrustDialog").wait_for(state="hidden")
            self.assertEqual(Handler.confirms, [{"publicKey":"ssh-ed25519 AAAAfixture", "expectedFingerprint":""}])
        finally: b.close(); p.stop()
        p,b,page = self.run_gate("trusted")
        try:
            page.wait_for_timeout(150); self.assertEqual(page.locator("#sshHostTrustDialog").count(), 0)
        finally: b.close(); p.stop()

if __name__ == "__main__": unittest.main(verbosity=2)
