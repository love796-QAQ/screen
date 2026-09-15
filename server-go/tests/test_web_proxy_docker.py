"""Isolated-origin HTTP/HTTPS/WebSocket proxy tests with real services and Agent.

Run ``./server-go/build-test-fixture.sh`` before this suite so dist/test-device
matches tests/testdevice/main.go.  The Linux test host itself does not need Go.
"""
import hashlib
from concurrent.futures import ThreadPoolExecutor
import http.client
from http.cookies import SimpleCookie
import json
from pathlib import Path
import subprocess
import time
import unittest
from urllib.parse import urlsplit
import uuid

import websocket

from test_session_docker import DockerSessionTests


class DockerWebProxyTests(DockerSessionTests):
    proxy_domain = "proxy.localhost"

    @classmethod
    def setUpClass(cls):
        super().setUpClass()
        cls.target = subprocess.Popen([str(Path(__file__).resolve().parents[1] / "dist/test-device")],
                                      stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True)
        cls.addClassCleanup(cls.stop_process, cls.target)
        cls.target_info = json.loads(cls.target.stdout.readline())
        cls.web_device = str(uuid.uuid4())
        cls.sql(f"INSERT INTO devices(id,gateway_id,current_ip,web_port,web_protocol) SELECT '{cls.web_device}',id,'{cls.lan_ip}',{cls.target_info['httpPort']},'http' FROM gateways WHERE gateway_id='{cls.gateway}'")
        cls.sql(f"INSERT INTO organization_role_permissions(role_id,action,scope) SELECT id,'web_request','organization' FROM organization_roles WHERE school_id='{cls.school}' AND system_key='operator' ON CONFLICT DO NOTHING")

    def web_session(self, protocol="http", fingerprint=None):
        body = {"deviceId": self.web_device, "type": "web", "protocol": protocol,
                "port": self.target_info["httpsPort" if protocol == "https" else "httpPort"]}
        if fingerprint is not None:
            body["tlsFingerprint"] = fingerprint
        status, raw = self.request(self.with_login, "/api/v1/sessions", "POST", body, self.owner["accessToken"])
        self.assertEqual(status, 200, raw)
        s = json.loads(raw)
        self.assertEqual(s["protocol"], protocol)
        self.addCleanup(self.request, self.with_login, "/api/v1/sessions/" + s["id"], "DELETE", None, self.admin["accessToken"])
        return s

    def launch_url(self, session):
        status, raw = self.request(self.with_login, f"/api/v1/sessions/{session['id']}/web-launch", "POST", token=self.owner["accessToken"])
        self.assertEqual(status, 200, raw)
        result = json.loads(raw)["url"]
        self.assertNotIn(self.owner["accessToken"], result)
        self.assertIn(".proxy.localhost:", result)
        return result

    def proxy_request(self, url, method="GET", cookie=None, headers=None, data=None):
        parsed = urlsplit(url)
        conn = http.client.HTTPConnection("127.0.0.1", parsed.port, timeout=10)
        request_headers = dict(headers or {}, Host=parsed.netloc)
        if cookie:
            request_headers["Cookie"] = cookie
        path = parsed.path + ("?" + parsed.query if parsed.query else "")
        conn.request(method, path, body=data, headers=request_headers)
        response = conn.getresponse()
        output = response.status, response.getheaders(), response.read()
        conn.close()
        return output

    def open_proxy(self, session):
        url = self.launch_url(session)
        status, headers, _ = self.proxy_request(url)
        self.assertEqual(status, 200)
        headers = dict(headers)
        jar = SimpleCookie()
        jar.load(headers["Set-Cookie"])
        auth = jar["RemoteOpsSession"]
        self.assertTrue(auth["httponly"])
        self.assertEqual(auth["domain"], "")
        self.assertEqual(auth["path"], "/")
        return headers["Location"].rstrip("/"), "RemoteOpsSession=" + auth.value, url

    def assert_socket_closed(self, conn, timeout=5):
        deadline = time.monotonic() + timeout
        conn.settimeout(0.5)
        while time.monotonic() < deadline:
            try:
                if conn.recv() in ("", b""):
                    return
            except websocket.WebSocketConnectionClosedException:
                return
            except websocket.WebSocketTimeoutException:
                continue
        self.fail(f"closed WebSocket remained open for {timeout} seconds")

    def test_launch_is_scoped_one_time_and_has_no_management_routes(self):
        first = self.web_session()
        origin, cookie, launch = self.open_proxy(first)
        self.assertEqual(self.proxy_request(launch)[0], 401)
        self.assertEqual(self.proxy_request(origin + "/info")[0], 401)
        _, _, raw = self.proxy_request(origin + "/api/v1/auth/me", cookie=cookie)
        self.assertIn(b"Device fixture", raw)
        self.assertNotIn(self.owner["userId"].encode(), raw)
        second = self.web_session()
        second_origin = self.launch_url(second).split("/__remote_ops/")[0]
        self.assertEqual(self.proxy_request(second_origin + "/info", cookie=cookie)[0], 401)
        self.assertEqual(self.request(self.with_login, f"/api/v1/sessions/{first['id']}/web-launch", "POST", token=self.other["accessToken"])[0], 404)

    def test_concurrent_ticket_exchange_and_credential_replay_denial(self):
        session = self.web_session()
        launch = self.launch_url(session)
        with ThreadPoolExecutor(max_workers=2) as pool:
            results = list(pool.map(self.proxy_request, [launch, launch]))
        self.assertEqual(sorted(result[0] for result in results), [200, 401])
        origin, cookie, _ = self.open_proxy(session)
        self.assertEqual(self.proxy_request(origin + "/info", cookie=cookie + "; " + cookie)[0], 401)
        for site in ("same-site", "cross-site"):
            self.assertEqual(self.proxy_request(origin + "/info", cookie=cookie, headers={"Sec-Fetch-Site": site})[0], 403)
        self.assertEqual(self.proxy_request(origin + "/info", "POST", cookie=cookie,
                                            headers={"Origin": self.with_login})[0], 403)

    def test_logout_invalidates_tickets_and_existing_proxy_cookie(self):
        account = self.login_as(self.owner_name)
        status, raw = self.request(self.with_login, "/api/v1/sessions", "POST",
                                   {"deviceId":self.web_device,"type":"web","purpose":"web_request"}, account["accessToken"])
        self.assertEqual(status, 200)
        session = json.loads(raw)
        path = f"/api/v1/sessions/{session['id']}/web-launch"
        launches = [json.loads(self.request(self.with_login, path, "POST", token=account["accessToken"])[1])["url"] for _ in range(2)]
        status, headers, _ = self.proxy_request(launches[0])
        self.assertEqual(status, 200)
        jar = SimpleCookie(); jar.load(dict(headers)["Set-Cookie"])
        cookie = "RemoteOpsSession=" + jar["RemoteOpsSession"].value
        origin = dict(headers)["Location"].rstrip("/")
        self.request(self.with_login, "/api/v1/auth/logout", "POST", token=account["accessToken"])
        self.assertEqual(self.proxy_request(launches[1])[0], 401)
        self.assertEqual(self.proxy_request(origin + "/info", cookie=cookie)[0], 401)

    def test_malformed_proxy_hosts_never_fall_back_to_management(self):
        session = self.web_session()
        origin, cookie, _ = self.open_proxy(session)
        port = urlsplit(origin).port
        for host in (f"proxy.localhost:{port}", f"not-a-session.proxy.localhost:{port}",
                     f"extra.s-{session['id']}.proxy.localhost:{port}", f"s-{session['id']}.proxy.localhost.evil:{port}"):
            conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
            conn.request("GET", "/admin", headers={"Host":host,"Cookie":cookie})
            response = conn.getresponse()
            self.assertIn(response.status, (404,421))
            response.read(); conn.close()

    def test_device_resources_redirect_cookies_and_credential_isolation(self):
        session = self.web_session()
        origin, cookie, _ = self.open_proxy(session)
        status, headers, html = self.proxy_request(origin + "/", cookie=cookie)
        self.assertEqual(status, 200)
        self.assertIn(b"/__remote_ops/client.js", html)
        self.assertIn((origin + "/device.js").encode(), html)
        self.assertNotIn(self.owner["accessToken"].encode(), html)
        self.assertEqual(self.proxy_request(origin + "/device.css", cookie=cookie)[0], 200)
        status, headers, _ = self.proxy_request(origin + "/redirect", cookie=cookie)
        self.assertEqual(status, 303)
        self.assertEqual(dict(headers)["Location"], origin + "/info?redirected=1")
        self.assertEqual(self.proxy_request(origin + "/external", cookie=cookie)[0], 502)
        status, headers, _ = self.proxy_request(origin + "/set-cookie", cookie=cookie)
        cookies = [value for key, value in headers if key.lower() == "set-cookie"]
        self.assertEqual(len(cookies), 1)
        self.assertNotIn("Domain=", cookies[0])
        self.assertNotIn("RemoteOpsSession", cookies[0])
        status, headers, body = self.proxy_request(origin + "/info", cookie=cookie + "; deviceLogin=device-cookie",
                                                   headers={"Authorization": "Basic ZGV2aWNlOnBhc3M="})
        info = json.loads(body)
        self.assertEqual(info["authorization"], "Basic ZGV2aWNlOnBhc3M=")
        self.assertEqual(info["cookie"], "deviceLogin=device-cookie")
        self.assertEqual(self.proxy_request(origin + "/info", cookie=cookie, headers={"Origin":self.with_login})[0], 403)

    def test_https_requires_ca_or_matching_explicit_pin(self):
        for pin, expected in ((None, 502), ("0" * 64, 502), (self.target_info["fingerprint"], 200)):
            with self.subTest(pin=pin is not None, expected=expected):
                session = self.web_session("https", pin)
                origin, cookie, _ = self.open_proxy(session)
                status, _, body = self.proxy_request(origin + "/info", cookie=cookie)
                self.assertEqual(status, expected, body)

    def test_large_streamed_upload_and_websocket_close(self):
        session = self.web_session()
        origin, cookie, _ = self.open_proxy(session)
        payload = b"web-upload-" * (512 << 10)
        status, _, raw = self.proxy_request(origin + "/echo", "PATCH", cookie, data=payload)
        self.assertEqual(status, 200)
        self.assertEqual(json.loads(raw), {"size":len(payload),"sha256":hashlib.sha256(payload).hexdigest()})

        status, headers, downloaded = self.proxy_request(origin + "/download", cookie=cookie)
        self.assertEqual(status, 200)
        response_headers = {key.lower(): value for key, value in headers}
        self.assertEqual(response_headers["content-type"], "application/octet-stream")
        self.assertIn("attachment", response_headers["content-disposition"].lower())
        self.assertIn("device-export.bin", response_headers["content-disposition"])
        expected_download = b"remote-ops-device-export\n" * (4096 * 96)
        self.assertEqual(len(downloaded), len(expected_download))
        self.assertEqual(hashlib.sha256(downloaded).hexdigest(), hashlib.sha256(expected_download).hexdigest())

        endpoint = urlsplit(origin)
        conn = websocket.create_connection("ws://127.0.0.1:" + str(endpoint.port) + "/ws", host=endpoint.netloc,
                                           origin=origin, cookie=cookie, timeout=6)
        self.addCleanup(conn.close)
        conn.send("through-device-websocket")
        self.assertEqual(conn.recv(), "through-device-websocket")
        self.request(self.with_login, "/api/v1/sessions/" + session["id"], "DELETE", token=self.owner["accessToken"])
        self.assert_socket_closed(conn)
        self.assertEqual(self.proxy_request(origin + "/info", cookie=cookie)[0], 404)

    def test_retired_legacy_endpoint_is_not_routable(self):
        s = self.web_session()
        # Query credentials and the retired Bearer form cannot revive the
        # removed endpoint; it is never routed to the device.
        self.assertEqual(self.request(self.with_login, f"/api/v1/sessions/{s['id']}/web?access_token=" + self.owner["accessToken"])[0], 404)
        self.assertEqual(self.request(self.with_login, f"/api/v1/sessions/{s['id']}/web", token=self.owner["accessToken"])[0], 404)
        parsed = urlsplit(self.with_login)
        conn = http.client.HTTPConnection(parsed.hostname, parsed.port, timeout=10)
        conn.request("GET", f"/api/v1/sessions/{s['id']}/web", headers={"Authorization":"Bearer " + self.owner["accessToken"]})
        response = conn.getresponse()
        self.assertEqual(response.status, 404)
        response.read()
        conn.close()


def load_tests(loader, tests, pattern):
    return unittest.TestSuite(DockerWebProxyTests(name) for name in sorted(DockerWebProxyTests.__dict__) if name.startswith("test_"))


if __name__ == "__main__":
    unittest.main()
