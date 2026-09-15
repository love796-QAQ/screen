"""Current-architecture RBAC regression tests with real Docker services.

Run on Linux after building Agent and the test device fixture:
  ./agent/build.sh
  ./server-go/build-test-fixture.sh
  python3 server-go/tests/test_rbac_docker.py -v

The suite deliberately exercises only the current browser transports: SSH
Terminal, SFTP and one-time Web launch.  The retired browser TCP endpoint is
not a compatibility path and must remain absent.
"""
import json
import time
import unittest
import uuid

import websocket

from test_session_docker import DockerSessionTests


class DockerRBACTests(DockerSessionTests):
    @classmethod
    def management(cls, path, method="GET", body=None):
        status, raw = cls.request(cls.with_login, path, method, body,
                                  cls.admin["accessToken"])
        if status != 200:
            raise AssertionError(f"{method} {path}: expected 200, got {status}: {raw}")
        return json.loads(raw)

    @classmethod
    def create_user(cls, role="operator", password=None):
        username = "rbac-" + uuid.uuid4().hex[:16]
        password = password or ("Rb1!" + uuid.uuid4().hex)
        item = cls.management("/api/v1/users", "POST", {
            "username": username, "password": password, "role": role})
        login = cls.login(cls.with_login, username, password)
        if item["id"] != login["userId"]:
            raise AssertionError("created user and login identity differ")
        return login

    @classmethod
    def grants(cls, account, **resources):
        body = {key: resources.get(key, []) for key in
                ("schools", "canteens", "gateways", "devices")}
        return cls.management(f"/api/v1/users/{account['userId']}/permissions", "PUT", body)

    @classmethod
    def setUpClass(cls):
        super().setUpClass()
        # Device SSH settings are prepared by DockerSessionTests.  Gateway
        # self-SSH uses the same saved identity, never browser-supplied secret.
        cls.management(f"/api/v1/gateways/{cls.gateway}/ssh-settings", "PUT", {
            "port": cls.ssh_port, "identityId": cls.ssh_identity})

        cls.second_school = cls.management("/api/v1/schools", "POST", {
            "name": "RBAC second school"})["id"]
        cls.second_canteen = cls.management("/api/v1/canteens", "POST", {
            "schoolId": cls.second_school, "name": "RBAC second canteen"})["id"]
        cls.second_gateway = "gw-rbac-" + uuid.uuid4().hex[:12]
        cls.second_gateway_pk = str(uuid.uuid4())
        cls.second_device = str(uuid.uuid4())
        # Reuse the first Gateway's IP and ports.  A distinct Gateway identity
        # must still be treated as a distinct device and permission scope.
        cls.sql(f"""INSERT INTO gateways
            (id,gateway_id,canteen_id,status,public_key,last_heartbeat)
            VALUES ('{cls.second_gateway_pk}','{cls.second_gateway}',
                    '{cls.second_canteen}','online','{uuid.uuid4().hex}',now())""")
        cls.sql(f"""INSERT INTO devices(id,gateway_id,current_ip,web_port,ssh_port)
            VALUES ('{cls.second_device}','{cls.second_gateway_pk}',
                    '{cls.lan_ip}',{cls.http_port},{cls.ssh_port})""")

        cls.zone_a = cls.create_user()
        cls.zone_b = cls.create_user()
        cls.grants(cls.zone_a, schools=[cls.school])
        cls.grants(cls.zone_b, schools=[cls.second_school])

    def get_as(self, path, account=None):
        account = account or self.admin
        status, raw = self.request(self.with_login, path, token=account["accessToken"])
        self.assertEqual(status, 200, raw)
        return json.loads(raw)

    def assert_status(self, expected, account, path, method="GET", body=None):
        status, raw = self.request(self.with_login, path, method, body,
                                   account["accessToken"])
        self.assertEqual(status, expected, f"{method} {path}: {raw}")
        return raw

    def session_for(self, account, device=None, typ="ssh"):
        body = {"deviceId": device or self.device, "type": typ}
        session = json.loads(self.assert_status(200, account, "/api/v1/sessions", "POST", body))
        self.addCleanup(self.request, self.with_login, "/api/v1/sessions/" + session["id"],
                        "DELETE", None, self.admin["accessToken"])
        return session

    def open_terminal(self, session, account):
        conn = self.ws(f"/api/v1/sessions/{session['id']}/terminal", account)
        conn.settimeout(6)
        message = conn.recv()
        self.assertIsInstance(message, str)
        self.assertEqual(json.loads(message), {"ready": True})
        return conn

    def assert_terminal_command(self, conn):
        marker = "RBAC_" + uuid.uuid4().hex[:12]
        conn.send(("printf '" + marker + "\\n'\r").encode())
        output = b""
        deadline = time.monotonic() + 8
        while marker.encode() not in output and time.monotonic() < deadline:
            part = conn.recv()
            output += part.encode() if isinstance(part, str) else part
        self.assertIn(marker.encode(), output)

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
        self.fail(f"revoked terminal remained open for {timeout} seconds")

    def test_cross_school_lists_and_same_ip_device_sessions_are_isolated(self):
        self.assertEqual({row["id"] for row in self.get_as("/api/v1/schools", self.zone_a)},
                         {self.school})
        self.assertEqual({row["id"] for row in self.get_as("/api/v1/schools", self.zone_b)},
                         {self.second_school})
        self.assert_status(404, self.zone_a, f"/api/v1/devices/{self.second_device}")
        self.assert_status(404, self.zone_b, f"/api/v1/devices/{self.device}")
        first = json.loads(self.assert_status(200, self.zone_a, "/api/v1/sessions", "POST",
                                              {"deviceId": self.device, "type": "web"}))
        second = json.loads(self.assert_status(200, self.zone_b, "/api/v1/sessions", "POST",
                                               {"deviceId": self.second_device, "type": "web"}))
        self.assertEqual(first["targetHost"], second["targetHost"])
        self.assertEqual(first["targetPort"], second["targetPort"])
        scopes = self.sql("SELECT g.gateway_id FROM remote_sessions s JOIN gateways g ON g.id=s.gateway_id "
                          f"WHERE s.id IN ('{first['id']}','{second['id']}') ORDER BY g.gateway_id")
        self.assertIn(self.gateway, scopes)
        self.assertIn(self.second_gateway, scopes)

    def test_device_detail_returns_each_discovered_service(self):
        for kind, protocol, port, status in (
            ("web", "http", 80, "online"),
            ("web", "https", 443, "online"),
            ("ssh", "ssh", self.ssh_port, "offline"),
        ):
            self.sql(f"""INSERT INTO device_discovered_services
                (device_id,service_kind,protocol,port,status)
                VALUES ('{self.device}','{kind}','{protocol}',{port},'{status}')
                ON CONFLICT(device_id,service_kind,protocol,port)
                DO UPDATE SET status=EXCLUDED.status,last_seen_at=now()""")
        detail = self.get_as(f"/api/v1/devices/{self.device}", self.zone_a)
        services = {(item["kind"], item["protocol"], item["port"], item["status"])
                    for item in detail["discoveredServices"]}
        self.assertTrue({("web", "http", 80, "online"), ("web", "https", 443, "online"),
                         ("ssh", "ssh", self.ssh_port, "offline")}.issubset(services))

    def test_device_grant_enables_terminal_sftp_and_web_only_for_grantee(self):
        user = self.create_user()
        self.grants(user, devices=[self.device])
        session = self.session_for(user)
        terminal = self.open_terminal(session, user)
        self.addCleanup(terminal.close)
        self.assert_terminal_command(terminal)
        listing = json.loads(self.assert_status(200, user,
                             f"/api/v1/sessions/{session['id']}/sftp/list", "POST", {"path": "."}))
        self.assertEqual(listing["path"], ".")
        self.assertIsInstance(listing["entries"], list)
        web = self.session_for(user, typ="web")
        self.assert_status(200, user, f"/api/v1/sessions/{web['id']}/web-launch", "POST", {})
        for other in (self.zone_a, self.zone_b):
            self.assert_status(404, other, f"/api/v1/sessions/{session['id']}", "DELETE")
            self.assert_status(404, other, f"/api/v1/sessions/{web['id']}/web-launch", "POST", {})
            with self.assertRaises(websocket.WebSocketBadStatusException):
                self.ws(f"/api/v1/sessions/{session['id']}/terminal", other)

    def test_permission_revocation_closes_active_terminal_and_session(self):
        user = self.create_user()
        self.grants(user, devices=[self.device])
        session = self.session_for(user)
        terminal = self.open_terminal(session, user)
        self.addCleanup(terminal.close)
        self.assert_terminal_command(terminal)
        self.grants(user)
        self.assert_socket_closed(terminal)
        self.assertEqual(self.sql(f"SELECT status FROM remote_sessions WHERE id='{session['id']}'"), "closed")
        self.assert_status(404, user, f"/api/v1/sessions/{session['id']}", "DELETE")

    def test_gateway_self_ssh_uses_saved_identity_and_loopback_only(self):
        user = self.create_user()
        self.grants(user, gateways=[self.gateway])
        session = json.loads(self.assert_status(200, user,
                             f"/api/v1/gateways/{self.gateway}/self-ssh", "POST", {}))
        self.assertEqual((session["targetType"], session["targetHost"], session["targetPort"]),
                         ("gateway_self", "127.0.0.1", 22))
        self.assert_status(404, self.zone_b,
                           f"/api/v1/gateways/{self.gateway}/self-ssh", "POST", {})

    def test_temporary_access_requires_scope_identity_and_safe_target(self):
        user = self.create_user()
        self.grants(user, gateways=[self.gateway])
        path = f"/api/v1/gateways/{self.gateway}/temporary-sessions"
        body = {"host": self.lan_ip, "port": self.ssh_port, "type": "ssh",
                "identityId": self.ssh_identity}
        session = json.loads(self.assert_status(200, user, path, "POST", body))
        self.assertEqual((session["gatewayId"], session["targetHost"], session["targetPort"]),
                         (self.gateway, self.lan_ip, self.ssh_port))
        status, raw = self.request(self.with_login,
                                   f"/api/v1/sessions/{session['id']}/sftp/list",
                                   "POST", {"path": "."}, user["accessToken"])
        self.assertEqual(status, 200, raw)
        self.assertIsInstance(json.loads(raw).get("entries"), list)
        self.assert_status(400, user, path, "POST",
                           {"host": "127.0.0.1", "port": 22, "type": "ssh", "identityId": self.ssh_identity})
        self.assert_status(404, user, path, "POST",
                           {"host": "198.51.100.44", "port": 22, "type": "ssh", "identityId": self.ssh_identity})
        self.assert_status(400, user, path, "POST",
                           {"host": self.lan_ip, "port": self.ssh_port, "type": "ssh"})

    def test_scan_scope_and_network_diagnostic_are_gateway_scoped(self):
        user = self.create_user()
        self.grants(user, gateways=[self.gateway])
        scan = json.loads(self.assert_status(200, user,
                          f"/api/v1/scans?gatewayId={self.gateway}", "POST",
                          {"scope": self.lan_ip + "/32", "ports": [self.http_port, self.ssh_port]}))
        self.wait_for(lambda: self.sql(f"SELECT status FROM network_scan_tasks WHERE id='{scan['id']}'")
                      == "completed", "scoped scan")
        history = self.get_as(f"/api/v1/scans/{scan['id']}/results", user)
        self.assertEqual(history["id"], scan["id"])
        self.assertEqual(history["gatewayId"], self.gateway)
        self.assertTrue(any(host["ip"] == self.lan_ip and host["services"]
                            for host in history["hosts"]), history)
        self.assert_status(404, self.zone_b, f"/api/v1/scans/{scan['id']}/results")
        self.assert_status(404, self.zone_b, f"/api/v1/scans?gatewayId={self.gateway}", "POST",
                           {"scope": self.lan_ip + "/32"})
        result = json.loads(self.assert_status(200, user,
                            f"/api/v1/gateways/{self.gateway}/diagnostics", "POST",
                            {"host": self.lan_ip, "port": self.http_port}))
        self.assertTrue(result["open"], result)
        self.assert_status(400, user, f"/api/v1/gateways/{self.gateway}/diagnostics", "POST",
                           {"host": "127.0.0.1", "port": 22})

    def test_password_policy_has_no_minimum_length_but_requires_all_classes(self):
        valid = self.create_user(password="Aa1!")
        self.assert_status(200, valid, "/api/v1/auth/me")
        for password in ("aaaa", "AAAA", "1111", "!!!!", "Aa1", "Aa!", "A1!"):
            with self.subTest(password=password):
                self.assert_status(400, self.admin, "/api/v1/users", "POST", {
                    "username": "bad-" + uuid.uuid4().hex[:12], "password": password, "role": "operator"})

    def test_only_admin_can_maintain_device_metadata(self):
        body = {"name": "验收晨检仪", "type": "晨检仪", "ipMode": "dhcp",
                "manufacturer": "Example", "model": "M1", "notes": "资产标签 A-01"}
        self.assert_status(200, self.admin, f"/api/v1/devices/{self.device}", "PUT", body)
        item = self.get_as(f"/api/v1/devices/{self.device}")
        for key, value in body.items():
            self.assertEqual(item[key], value)
        self.assert_status(403, self.zone_a, f"/api/v1/devices/{self.device}", "PUT", body)

    def test_retired_browser_tunnel_endpoint_remains_absent(self):
        self.assert_status(404, self.zone_a,
                           f"/api/v1/gateways/{self.gateway}/tunnel?session_id={uuid.uuid4()}")


def load_tests(loader, tests, pattern):
    return unittest.TestSuite(DockerRBACTests(name) for name in
                              sorted(DockerRBACTests.__dict__) if name.startswith("test_"))


if __name__ == "__main__":
    unittest.main()
