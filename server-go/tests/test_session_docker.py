"""Current transport regression tests using Docker, Agent and temporary OpenSSH.

Run as root on Linux with python3-websocket and openssh-server installed:
  python3 server-go/tests/test_session_docker.py -v

This fixture deliberately contains no retired browser-TCP, ``sshPath`` or
legacy Web proxy API. Browser access is one-time ``web-launch`` only; SSH
uses the terminal WebSocket and SFTP uses its session endpoints.
"""
import json
import os
from pathlib import Path
import socket
import subprocess
import tempfile
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlparse
import uuid

import websocket

import test_auth_docker as auth


class DeviceHTTP(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *_):
        pass

    def do_GET(self):
        body = json.dumps({"path": self.path}).encode()
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


class DockerSessionTests(auth.DockerAuthTests):
    """Reusable current-architecture fixture, also inherited by RBAC tests."""

    @classmethod
    def sql(cls, statement):
        return cls.docker("exec", cls.postgres, "psql", "-v", "ON_ERROR_STOP=1",
                          "-U", "test", "-d", "test", "-Atc", statement)

    def setUp(self):
        super().setUp()
        # Tests intentionally exercise login rotation.  Always retain the
        # current administrator cookie rather than reusing a rotated class.
        self.__class__.admin = self.login_as("integration-admin")

    @classmethod
    def login_as(cls, username):
        return cls.login(cls.with_login, username, cls.password)

    @classmethod
    def setUpClass(cls):
        if os.geteuid() != 0:
            raise RuntimeError("OpenSSH fixture requires root to create its temporary test account")
        super().setUpClass()
        cls.temp = tempfile.TemporaryDirectory(prefix="remote-ops-session-")
        cls.addClassCleanup(cls.temp.cleanup)
        cls.root = Path(cls.temp.name)
        cls.root.chmod(0o755)
        addresses = json.loads(subprocess.check_output(
            ["ip", "-j", "-4", "addr", "show"], text=True))
        cls.lan_ip = next(item["local"] for iface in addresses for item in iface["addr_info"]
                          if item["scope"] == "global" and iface["ifname"] != "lo")
        cls.http = ThreadingHTTPServer((cls.lan_ip, 0), DeviceHTTP)
        cls.addClassCleanup(cls.http.server_close)
        cls.addClassCleanup(cls.http.shutdown)
        threading.Thread(target=cls.http.serve_forever, daemon=True).start()
        cls.http_port = cls.http.server_port
        cls.setup_openssh()

        cls.admin = cls.login_as("integration-admin")
        cls.owner_name = "session-owner-" + uuid.uuid4().hex[:8]
        cls.other_name = "session-other-" + uuid.uuid4().hex[:8]
        for username in (cls.owner_name, cls.other_name):
            cls.sql("INSERT INTO users(username,password_hash,role) VALUES "
                    f"('{username}',crypt('{cls.password}',gen_salt('bf')),'operator')")
        cls.owner = cls.login_as(cls.owner_name)
        cls.other = cls.login_as(cls.other_name)

        cls.real_agent, state = cls.start_agent(cls.with_login, cls.root / "agent")
        cls.agent_state = state
        cls.wait_for(lambda: (state / "connected").is_file(), "session Agent ACK")
        cls.gateway = (state / "gateway-id").read_text().strip()
        status, body = cls.request(cls.with_login, "/api/v1/schools", "POST",
                                   {"name": "Session school"}, cls.admin["accessToken"])
        if status != 200:
            raise RuntimeError(body)
        cls.school = json.loads(body)["id"]
        # The isolated bootstrap endpoint intentionally does not seed tenant
        # roles in this image variant.  Create the minimal non-admin operator
        # role explicitly so the test exercises the real tenant gate.
        cls.sql(f"INSERT INTO organization_roles(school_id,name,system_key) VALUES "
                f"('{cls.school}','fixture operator','operator') ON CONFLICT DO NOTHING")
        cls.sql(f"INSERT INTO organization_role_permissions(role_id,action,scope) "
                "SELECT r.id,a.action,'organization' FROM organization_roles r "
                "CROSS JOIN (VALUES ('ssh_terminal'),('sftp_list')) AS a(action) "
                f"WHERE r.school_id='{cls.school}' AND r.system_key='operator' ON CONFLICT DO NOTHING")
        # The current tenant gate is membership/role based. Give the isolated
        # fixture accounts only the roles required by these transport tests.
        for account, system_key in ((cls.admin, "org_admin"), (cls.owner, "operator"),
                                (cls.other, "operator")):
            cls.sql(f"""WITH membership AS (
                INSERT INTO organization_memberships(user_id,school_id,state)
                VALUES ('{account['userId']}','{cls.school}','active') RETURNING id
            ) INSERT INTO organization_membership_roles(membership_id,role_id)
            SELECT membership.id,role.id FROM membership JOIN organization_roles role
            ON role.school_id='{cls.school}' AND role.system_key='{system_key}'""")
        for account in (cls.owner, cls.other):
            status, body = cls.request(
                cls.with_login, f"/api/v1/users/{account['userId']}/permissions", "PUT",
                {"schools": [cls.school], "canteens": [], "gateways": [], "devices": []},
                cls.admin["accessToken"])
            if status != 200:
                raise RuntimeError(body)
        status, body = cls.request(cls.with_login, "/api/v1/canteens", "POST",
                                   {"schoolId": cls.school, "name": "Session canteen"},
                                   cls.admin["accessToken"])
        if status != 200:
            raise RuntimeError(body)
        cls.canteen = json.loads(body)["id"]
        # Operator's built-in session permissions are self_department scoped.
        # The fixture intentionally gives it the bound canteen instead of
        # weakening production authorization for the host-trust preflight.
        for account in (cls.owner, cls.other):
            cls.sql("UPDATE organization_memberships SET department_id="
                    f"'{cls.canteen}' WHERE user_id='{account['userId']}' "
                    f"AND school_id='{cls.school}'")
            cls.sql("INSERT INTO organization_membership_roles(membership_id,role_id) "
                    "SELECT m.id,r.id FROM organization_memberships m JOIN organization_roles r "
                    f"ON r.school_id='{cls.school}' AND r.system_key='operator' "
                    f"WHERE m.user_id='{account['userId']}' AND m.school_id='{cls.school}' "
                    "ON CONFLICT DO NOTHING")
        # This isolated role is scoped to its new organization.  It keeps the
        # account non-admin while granting the ordinary session/read actions
        # needed to verify that users can preflight but cannot confirm a key.
        cls.sql(f"UPDATE organization_role_permissions SET scope='organization' "
                f"WHERE role_id=(SELECT id FROM organization_roles WHERE school_id='{cls.school}' "
                "AND system_key='operator')")
        status, body = cls.request(
            cls.with_login, f"/api/v1/gateways/{cls.gateway}/bind", "POST",
            {"canteenId": cls.canteen, "allowedNetworks": [cls.lan_ip + "/32"]},
            cls.admin["accessToken"])
        if status != 200:
            raise RuntimeError(body)
        cls.wait_for(lambda: (state / "bound").is_file(), "bound Agent")
        # The test Agent has completed its bind handshake.  Mark its fixture
        # row online exactly as the production heartbeat does; session creation
        # must retain (and therefore exercises) the online-gateway gate.
        cls.sql(f"UPDATE gateways SET status='online' WHERE gateway_id='{cls.gateway}'")
        # Binding synchronizes tenant membership state; attach the fixture
        # operator role afterwards, mirroring a role assignment made once the
        # gateway belongs to this organization.
        for account in (cls.owner, cls.other):
            cls.sql("INSERT INTO organization_membership_roles(membership_id,role_id) "
                    "SELECT m.id,r.id FROM organization_memberships m JOIN organization_roles r "
                    f"ON r.school_id='{cls.school}' AND r.system_key='operator' "
                    f"WHERE m.user_id='{account['userId']}' AND m.school_id='{cls.school}' "
                    "ON CONFLICT DO NOTHING")
        # Membership/role mutations deliberately revoke affected login
        # classes. Refresh the fixture administrator cookie before later
        # authenticated setup and transport assertions.
        cls.admin = cls.login_as("integration-admin")
        cls.device = str(uuid.uuid4())
        cls.sql("INSERT INTO devices(id,gateway_id,current_ip,web_port,ssh_port) "
                f"SELECT '{cls.device}',id,'{cls.lan_ip}',{cls.http_port},{cls.ssh_port} "
                f"FROM gateways WHERE gateway_id='{cls.gateway}'")
        status, body = cls.request(cls.with_login, "/api/v1/ssh-identities", "POST", {
            "organizationId": cls.school,
            "name": "integration-ssh-" + uuid.uuid4().hex[:8],
            "username": cls.ssh_user,
            "authType": "password",
            "password": cls.password,
        }, cls.admin["accessToken"])
        if status != 200:
            raise RuntimeError(body)
        cls.ssh_identity = json.loads(body)["id"]
        status, body = cls.request(
            cls.with_login, f"/api/v1/devices/{cls.device}/ssh-settings", "PUT",
            {"port": cls.ssh_port, "identityId": cls.ssh_identity}, cls.admin["accessToken"])
        if status != 200:
            raise RuntimeError(body)

    @classmethod
    def setup_openssh(cls):
        cls.ssh_user = "rops" + uuid.uuid4().hex[:10]
        user_home = cls.root / "ssh-home"
        user_home.mkdir()
        subprocess.run(["useradd", "--no-create-home", "--home-dir", str(user_home),
                        "--shell", "/bin/sh", cls.ssh_user], check=True, capture_output=True)
        cls.addClassCleanup(cls.remove_test_user)
        subprocess.run(["chpasswd"], input=f"{cls.ssh_user}:{cls.password}\n", text=True,
                       check=True, capture_output=True)
        subprocess.run(["chown", cls.ssh_user + ":" + cls.ssh_user, str(user_home)],
                       check=True)
        host_key = cls.root / "host-key"
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", str(host_key)],
                       check=True)
        user_key = cls.root / "user-key"
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", str(user_key)],
                       check=True)
        ssh_dir = user_home / ".ssh"
        ssh_dir.mkdir(mode=0o700)
        (ssh_dir / "authorized_keys").write_text((user_key.with_suffix(".pub")).read_text())
        subprocess.run(["chown", "-R", cls.ssh_user + ":" + cls.ssh_user, str(ssh_dir)],
                       check=True, capture_output=True)
        cls.ssh_private_key = user_key.read_text()
        cls.ssh_port = 22
        config = cls.root / "sshd_config"
        config.write_text(f"""Port {cls.ssh_port}
ListenAddress {cls.lan_ip}
ListenAddress 127.0.0.1
HostKey {host_key}
PidFile {cls.root / 'sshd.pid'}
PasswordAuthentication yes
PubkeyAuthentication yes
KbdInteractiveAuthentication no
UsePAM no
PermitRootLogin no
AllowUsers {cls.ssh_user}
PerSourcePenalties no
MaxStartups 100
AllowTcpForwarding no
X11Forwarding no
PrintMotd no
Subsystem sftp internal-sftp
""")
        Path("/run/sshd").mkdir(mode=0o755, exist_ok=True)
        cls.sshd = subprocess.Popen(["/usr/sbin/sshd", "-D", "-e", "-f", str(config)],
                                    stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        cls.addClassCleanup(cls.stop_process, cls.sshd)

        def ready():
            try:
                with socket.create_connection((cls.lan_ip, cls.ssh_port), timeout=1) as conn:
                    return conn.recv(256).startswith(b"SSH-2.0-OpenSSH")
            except OSError:
                return False
        cls.wait_for(ready, "OpenSSH fixture")

    @classmethod
    def remove_test_user(cls):
        subprocess.run(["pkill", "-TERM", "-u", cls.ssh_user], capture_output=True)
        for _ in range(20):
            if subprocess.run(["pgrep", "-u", cls.ssh_user], capture_output=True).returncode != 0:
                break
            time.sleep(0.1)
        subprocess.run(["userdel", cls.ssh_user], check=True, capture_output=True)

    def new_session(self, typ="ssh", account=None, purpose=None):
        account = account or self.owner
        payload = {"deviceId": self.device, "type": typ}
        if purpose:
            payload["purpose"] = purpose
        status, body = self.request(self.with_login, "/api/v1/sessions", "POST",
                                    payload, account["accessToken"])
        if status != 200:
            debug = self.sql(f"SELECT coalesce(m.state,''),coalesce(m.department_id::text,''),"
                             f"coalesce(r.system_key,''),coalesce(p.action,''),coalesce(p.scope,''),"
                             "g.status,coalesce(g.canteen_id::text,''),"
                             "(g.deleted_at IS NULL)::text,(c.deleted_at IS NULL)::text,c.state "
                             "FROM devices d JOIN gateways g ON g.id=d.gateway_id JOIN canteens c ON c.id=g.canteen_id "
                             f"LEFT JOIN organization_memberships m ON m.user_id='{account['userId']}' AND m.school_id=c.school_id "
                             "LEFT JOIN organization_membership_roles mr ON mr.membership_id=m.id "
                             "LEFT JOIN organization_roles r ON r.id=mr.role_id "
                             "LEFT JOIN organization_role_permissions p ON p.role_id=r.id AND p.action='ssh_terminal' "
                             f"WHERE d.id='{self.device}'")
            roles = self.sql(f"SELECT system_key FROM organization_roles WHERE school_id='{self.school}' ORDER BY system_key")
            body += " debug=" + debug + " roles=" + roles
        self.assertEqual(status, 200, body)
        return json.loads(body)

    def ws(self, path, account=None):
        account = account or self.owner
        conn = websocket.create_connection(self.with_login.replace("http://", "ws://") + path,
                                            cookie="remote_ops_session=" + account["accessToken"],
                                            timeout=6)
        self.addCleanup(conn.close)
        return conn

    def terminal(self, session, account=None):
        # SSH host identity is deliberately confirmed before opening the
        # authenticated terminal transport. Existing credential tests remain
        # focused on credentials; the dedicated test below covers unknown/roles.
        account = account or self.owner
        self.ensure_host_trust(session, account)
        conn = self.ws(f"/api/v1/sessions/{session['id']}/terminal", account)
        self.assertEqual(json.loads(conn.recv()), {"ready": True})
        return conn

    def ensure_host_trust(self, session, account):
        status, body = self.request(self.with_login,
            f"/api/v1/ssh-host-trust/sessions/{session['id']}", token=account["accessToken"])
        self.assertEqual(status, 200, body)
        preview = json.loads(body)
        if preview["state"] != "trusted":
            if not preview.get("canConfirm"):
                admin_session = self.new_session(account=self.admin)
                status, body = self.request(self.with_login,
                    f"/api/v1/ssh-host-trust/sessions/{admin_session['id']}", token=self.admin["accessToken"])
                self.assertEqual(status, 200, body)
                admin_preview = json.loads(body)
                status, body = self.request(self.with_login, "/api/v1/ssh-host-trust/confirm", "POST",
                    {"sessionId": admin_session["id"], "publicKey": admin_preview["publicKey"]}, self.admin["accessToken"])
                self.assertEqual(status, 200, body)
                return
            status, body = self.request(self.with_login, "/api/v1/ssh-host-trust/confirm", "POST",
                {"sessionId": session["id"], "publicKey": preview["publicKey"]}, account["accessToken"])
            self.assertEqual(status, 200, body)

    def test_unknown_host_requires_admin_confirmation_then_allows_real_terminal_and_sftp(self):
        # Other transport tests share this fixture device, so make this case
        # order-independent while retaining the same real Agent/OpenSSH path.
        self.sql(f"DELETE FROM ssh_host_trusts WHERE target_ref='{self.device}'")
        session = self.new_session(account=self.owner)
        status, body = self.request(self.with_login,
            f"/api/v1/ssh-host-trust/sessions/{session['id']}", token=self.owner["accessToken"])
        self.assertEqual(status, 200, body)
        preview = json.loads(body)
        self.assertEqual(preview["state"], "untrusted")
        self.assertFalse(preview["canConfirm"])
        status, _ = self.request(self.with_login, "/api/v1/ssh-host-trust/confirm", "POST",
            {"sessionId": session["id"], "publicKey": preview["publicKey"]}, self.owner["accessToken"])
        self.assertEqual(status, 403)
        status, body = self.request(self.with_login, "/api/v1/ssh-host-trust/confirm", "POST",
            {"sessionId": session["id"], "publicKey": preview["publicKey"]}, self.admin["accessToken"])
        self.assertEqual(status, 403, body)
        admin_session = self.new_session(account=self.admin)
        status, body = self.request(self.with_login, f"/api/v1/ssh-host-trust/sessions/{admin_session['id']}", token=self.admin["accessToken"])
        self.assertEqual(status, 200, body)
        status, body = self.request(self.with_login, "/api/v1/ssh-host-trust/confirm", "POST",
            {"sessionId": admin_session["id"], "publicKey": json.loads(body)["publicKey"]}, self.admin["accessToken"])
        self.assertEqual(status, 200, body)
        self.terminal(session, self.owner)
        sftp_session = self.new_session(account=self.owner, purpose="sftp_list")
        status, body = self.request(self.with_login, f"/api/v1/sessions/{sftp_session['id']}/sftp/list",
                                    "POST", {"path": "."}, self.owner["accessToken"])
        self.assertEqual(status, 200, body)

    def test_host_trust_confirmation_uses_postgres_compare_and_swap(self):
        # This is deliberately a real PostgreSQL check, not a mocked affected
        # row count: a displayed pin must not overwrite a newer decision.
        session = self.new_session(account=self.admin)
        status, body = self.request(self.with_login,
            f"/api/v1/ssh-host-trust/sessions/{session['id']}", token=self.admin["accessToken"])
        self.assertEqual(status, 200, body)
        preview = json.loads(body)
        if preview["state"] == "untrusted":
            status, body = self.request(self.with_login, "/api/v1/ssh-host-trust/confirm", "POST", {
                "sessionId": session["id"], "publicKey": preview["publicKey"],
                "expectedFingerprint": "",
            }, self.admin["accessToken"])
            self.assertEqual(status, 200, body)
            status, body = self.request(self.with_login,
                f"/api/v1/ssh-host-trust/sessions/{session['id']}", token=self.admin["accessToken"])
            self.assertEqual(status, 200, body)
            preview = json.loads(body)
        self.assertEqual(preview["state"], "trusted")
        displayed = preview["fingerprint"]
        self.sql(f"UPDATE ssh_host_trusts SET fingerprint='SHA256:concurrent-change' "
                 f"WHERE target_ref='{self.device}'")
        self.addCleanup(self.sql, f"UPDATE ssh_host_trusts SET fingerprint='{displayed}' "
                                  f"WHERE target_ref='{self.device}'")
        status, _ = self.request(self.with_login, "/api/v1/ssh-host-trust/confirm", "POST", {
            "sessionId": session["id"], "publicKey": preview["publicKey"],
            "expectedFingerprint": displayed,
        }, self.admin["accessToken"])
        self.assertEqual(status, 409)
        status, body = self.request(self.with_login,
            f"/api/v1/ssh-host-trust/sessions/{session['id']}", token=self.admin["accessToken"])
        self.assertEqual(status, 200, body)
        self.assertEqual(json.loads(body)["oldFingerprint"], "SHA256:concurrent-change")

    def test_terminal_sftp_and_web_launch_are_current_transports(self):
        # Platform-admin fixture account is deliberately used here: this is a
        # transport/credential test, not a department-scope test.
        ssh = self.new_session(account=self.admin)
        terminal = self.terminal(ssh, self.admin)
        marker = "SESSION_" + uuid.uuid4().hex[:12]
        terminal.send(("printf '" + marker + "\\n'\r").encode())
        output = b""
        deadline = time.monotonic() + 8
        while marker.encode() not in output and time.monotonic() < deadline:
            part = terminal.recv()
            output += part.encode() if isinstance(part, str) else part
        self.assertIn(marker.encode(), output)
        sftp = self.new_session(account=self.admin, purpose="sftp_list")
        status, body = self.request(self.with_login, f"/api/v1/sessions/{sftp['id']}/sftp/list",
                                    "POST", {"path": "."}, self.admin["accessToken"])
        self.assertEqual(status, 200, body)
        self.assertIsInstance(json.loads(body)["entries"], list)

        web = self.new_session("web", self.admin)
        status, body = self.request(self.with_login, f"/api/v1/sessions/{web['id']}/web-launch",
                                    "POST", {}, self.admin["accessToken"])
        self.assertEqual(status, 200, body)
        launch = json.loads(body)
        parsed = urlparse(launch["url"])
        self.assertIn(f"/__remote_ops/web/{web['id']}/", parsed.path)
        self.assertTrue(launch["expiresAt"])

    def test_direct_device_and_gateway_credentials_round_trip_to_local_sshd(self):
        """Exercise encrypted direct settings through real Agent/SSH transport.

        The fixture credential is created for this run only; assertions inspect
        metadata and transport readiness, never echo the secret.
        """
        direct = {"port": self.ssh_port, "username": self.ssh_user,
                  "authType": "password", "password": self.password}
        device_path = f"/api/v1/devices/{self.device}/ssh-settings"
        status, body = self.request(self.with_login, device_path, "PUT", direct,
                                    self.admin["accessToken"])
        self.assertEqual(status, 200, body)
        view = json.loads(body)
        self.assertEqual((view["mode"], view["username"], view["authType"]),
                         ("direct", self.ssh_user, "password"))
        self.assertNotIn("password", view)
        self.assertNotIn("privateKey", view)
        status, body = self.request(self.with_login, device_path, token=self.admin["accessToken"])
        self.assertEqual(status, 200, body)
        self.assertEqual(json.loads(body)["mode"], "direct")
        self.terminal(self.new_session(account=self.admin), self.admin)

        # An empty same-type update retains the encrypted direct credential.
        status, body = self.request(self.with_login, device_path, "PUT", {
            "port": self.ssh_port, "username": self.ssh_user, "authType": "password"},
            self.admin["accessToken"])
        self.assertEqual(status, 200, body)
        self.terminal(self.new_session(account=self.admin), self.admin)
        status, body = self.request(self.with_login, device_path, "PUT", {
            "port": self.ssh_port, "username": self.ssh_user, "authType": "private_key"},
            self.admin["accessToken"])
        self.assertEqual(status, 400, body)
        self.assertIn("重新填写", body)

        gateway_path = f"/api/v1/gateways/{self.gateway}/ssh-settings"
        status, body = self.request(self.with_login, gateway_path, "PUT", direct,
                                    self.admin["accessToken"])
        self.assertEqual(status, 200, body)
        gateway_view = json.loads(body)
        self.assertEqual((gateway_view["mode"], gateway_view["authType"]), ("direct", "password"))
        self.assertNotIn("password", gateway_view)
        self.assertNotIn("privateKey", gateway_view)
        status, body = self.request(self.with_login, f"/api/v1/gateways/{self.gateway}/self-ssh",
                                    "POST", {}, self.admin["accessToken"])
        self.assertEqual(status, 200, body)
        self.terminal(json.loads(body), self.admin)

    def test_saved_private_key_identity_reaches_local_sshd(self):
        """The private key is a per-run OpenSSH fixture and is never logged."""
        status, body = self.request(self.with_login, "/api/v1/ssh-identities", "POST", {
            "organizationId": self.school,
            "name": "integration-key-" + uuid.uuid4().hex[:8],
            "username": self.ssh_user,
            "authType": "private_key",
            "privateKey": self.ssh_private_key,
        }, self.admin["accessToken"])
        self.assertEqual(status, 200, body)
        identity = json.loads(body)
        self.assertEqual(identity["authType"], "private_key")
        self.assertNotIn("privateKey", identity)
        status, body = self.request(self.with_login,
            f"/api/v1/devices/{self.device}/ssh-settings", "PUT",
            {"port": self.ssh_port, "identityId": identity["id"]}, self.admin["accessToken"])
        self.assertEqual(status, 200, body)
        self.terminal(self.new_session(account=self.admin), self.admin)

    def test_session_owner_isolation_and_close(self):
        session = self.new_session()
        sid = session["id"]
        self.assertEqual(self.request(self.with_login, f"/api/v1/sessions/{sid}", "DELETE",
                                      token=self.other["accessToken"])[0], 404)
        terminal = self.terminal(session)
        # Platform administration does not implicitly transfer ownership of a
        # short-lived connection or its credentials.
        self.assertEqual(self.request(self.with_login, f"/api/v1/sessions/{sid}", "DELETE",
                                      token=self.admin["accessToken"])[0], 404)
        self.assertEqual(self.request(self.with_login, f"/api/v1/sessions/{sid}", "DELETE",
                                      token=self.owner["accessToken"])[0], 200)
        deadline = time.monotonic() + 5
        while time.monotonic() < deadline:
            try:
                if terminal.recv() in ("", b""):
                    break
            except websocket.WebSocketConnectionClosedException:
                break
        else:
            self.fail("closed session left terminal transport open")
        self.assertEqual(self.sql(f"SELECT status FROM remote_sessions WHERE id='{sid}'"), "closed")

    def test_platform_admin_without_membership_can_close_only_own_session(self):
        name = "platform-owner-" + uuid.uuid4().hex[:8]
        self.sql("INSERT INTO users(username,password_hash,role,platform_admin) VALUES "
                 f"('{name}',crypt('{self.password}',gen_salt('bf')),'admin',true)")
        admin = self.login_as(name)
        own = self.new_session(account=admin)
        other = self.new_session(account=self.owner)
        self.assertEqual(self.request(self.with_login, f"/api/v1/sessions/{own['id']}", "DELETE",
                                      token=admin["accessToken"])[0], 200)
        self.assertEqual(self.request(self.with_login, f"/api/v1/sessions/{other['id']}", "DELETE",
                                      token=admin["accessToken"])[0], 404)


if __name__ == "__main__":
    unittest.main()
