"""Real integration test: python3 server-go/tests/test_auth_docker.py -v.

Requires locally built remote-ops-server:updated and the
postgres:16-alpine / redis:7-alpine images. No persistent volumes are used.
"""
import json
from http.cookies import SimpleCookie
from http.client import HTTPException
import os
from pathlib import Path
import socket
import subprocess
import tempfile
import time
import unittest
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen
import uuid


class DockerAuthTests(unittest.TestCase):
    @classmethod
    def login(cls, base, username, password):
        """Log in like a browser, but expose the HttpOnly cookie only to tests.

        Production browser code never reads this value. The integration
        harness carries it only as the HttpOnly cookie value, matching browser
        authentication rather than reviving the retired Bearer-token path.
        """
        request = Request(base + "/api/v1/auth/login", method="POST",
                          headers={"Content-Type": "application/json"},
                          data=json.dumps({"username": username, "password": password}).encode())
        with urlopen(request, timeout=5) as response:
            data = json.loads(response.read().decode())
            cookie = SimpleCookie()
            cookie.load(response.headers.get("Set-Cookie", ""))
        token = cookie.get("remote_ops_session")
        if token is None or not token.value:
            raise RuntimeError("login response did not set an operator session cookie")
        data["accessToken"] = token.value
        return data

    @classmethod
    def docker(cls, *args):
        result = subprocess.run(["docker", *args], text=True, capture_output=True,
                                timeout=60)
        if result.returncode:
            raise RuntimeError(f"docker {args[0]} failed: {result.stderr.strip()}")
        return result.stdout.strip()

    @classmethod
    def container(cls, suffix, image, options=(), command=()):
        name = cls.network + "-" + suffix
        cls.docker("run", "--detach", "--pull=never", "--name", name,
                   "--network", cls.network, "--network-alias", suffix,
                   "--label", "remote-ops.test=" + cls.network,
                   *options, image, *command)
        # Only containers successfully created by this run may be removed.
        cls.addClassCleanup(cls.docker, "rm", "-f", name)
        return name

    @classmethod
    def request(cls, base, path, method="GET", body=None, token=None):
        headers = {}
        if body is not None:
            headers["Content-Type"] = "application/json"
        if token is not None:
            headers["Cookie"] = "remote_ops_session=" + token
        request = Request(base + path, method=method, headers=headers,
                          data=None if body is None else json.dumps(body).encode())
        try:
            response = urlopen(request, timeout=5)
        except HTTPError as error:
            response = error
        with response:
            return response.status, response.read().decode()
    @classmethod
    def wait_for(cls, check, label):
        deadline = time.monotonic() + 45
        while time.monotonic() < deadline:
            try:
                if check():
                    return
            except (RuntimeError, OSError, HTTPException):
                pass
            time.sleep(0.25)
        raise RuntimeError(label + " did not become ready")

    @classmethod
    def stop_process(cls, process):
        if process.poll() is not None:
            return
        process.terminate()
        try:
            process.wait(timeout=5)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait(timeout=5)

    @classmethod
    def start_agent(cls, base, root):
        state = root / "state"
        state.mkdir(parents=True)
        config = root / "config.json"
        config.write_text(json.dumps({
            "server": {"url": base},
            "gateway": {"id": "auto", "identity_file": str(state / "agent.key")},
        }), encoding="utf-8")
        missing_url_file = root / "server-url-not-created"
        process = subprocess.Popen([
            str(cls.agent), "--config", str(config), "--state-dir", str(state),
            "--server-url-file", str(missing_url_file),
        ], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        cls.addClassCleanup(cls.stop_process, process)
        return process, state

    @classmethod
    def server(cls, suffix, *environment):
        # Docker reallocates an implicit host port on restart. Pin a free
        # loopback port so Agent reconnection tests exercise the same address.
        with socket.socket() as probe:
            probe.bind(("127.0.0.1", 0))
            port = probe.getsockname()[1]
        options = ["-p", f"127.0.0.1:{port}:18080", "-e", "LISTEN_ADDR=:18080",
                   "-e", f"DATABASE_URL=postgres://test:{cls.password}@postgres/test?sslmode=disable",
                   "-e", "REDIS_URL=redis://redis:6379/0",
                   # Test-only 32-byte base64url key. Production deployment
                   # must supply its own secret through the environment.
                   "-e", "SSH_SECRET_KEY=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"]
        if getattr(cls, "proxy_domain", None):
            options.extend(["-e", "WEB_PROXY_DOMAIN=" + cls.proxy_domain,
                            "-e", "WEB_PROXY_SCHEME=http", "-e", f"WEB_PROXY_PORT={port}",
                            "-e", f"MANAGEMENT_HOSTS=127.0.0.1:{port}"])
        for value in environment:
            options.extend(["-e", value])
        name = cls.container(suffix, cls.image, options)
        info = json.loads(cls.docker("inspect", name))[0]
        port = info["NetworkSettings"]["Ports"]["18080/tcp"][0]["HostPort"]
        base = "http://127.0.0.1:" + port

        def healthy():
            status, body = cls.request(base, "/healthz")
            data = json.loads(body)
            return status == 200 and all(data.get(k) is True for k in ("ok", "postgres", "redis"))

        cls.wait_for(healthy, suffix)
        return base

    @classmethod
    def setUpClass(cls):
        # Default to the current release image.  Older validation tags can be
        # selected explicitly with AUTH_TEST_IMAGE when reproducing history.
        cls.image = os.environ.get("AUTH_TEST_IMAGE", "remote-ops-server:updated")
        cls.agent = Path(__file__).resolve().parents[2] / "agent/dist/canteen-agent-linux-amd64"
        if not cls.agent.is_file():
            raise RuntimeError("build agent/dist/canteen-agent-linux-amd64 before integration testing")
        for image in (cls.image, "postgres:16-alpine", "redis:7-alpine"):
            cls.docker("image", "inspect", image)
        cls.network = "remote-ops-auth-test-" + uuid.uuid4().hex[:12]
        cls.password = "A!" + uuid.uuid4().hex
        cls.docker("network", "create", "--label", "remote-ops.test=" + cls.network, cls.network)
        cls.addClassCleanup(cls.docker, "network", "rm", cls.network)
        schema = Path(__file__).resolve().parents[2] / "server/db/schema.sql"
        cls.postgres = cls.container("postgres", "postgres:16-alpine", [
            "--tmpfs", "/var/lib/postgresql/data",
            "--mount", f"type=bind,src={schema},dst=/docker-entrypoint-initdb.d/001-schema.sql,readonly",
            "-e", "POSTGRES_USER=test", "-e", "POSTGRES_DB=test",
            "-e", "POSTGRES_PASSWORD=" + cls.password])
        cls.container("redis", "redis:7-alpine", command=["redis-server", "--save", "", "--appendonly", "no"])
        cls.wait_for(lambda: cls.docker("exec", cls.postgres, "pg_isready", "-h", "127.0.0.1",
                                      "-U", "test", "-d", "test"), "postgres")
        cls.closed = cls.server("closed")
        cls.with_login = cls.server("login", "INITIAL_ADMIN_USERNAME=integration-admin",
                                   "INITIAL_ADMIN_PASSWORD=" + cls.password)

    def test_anonymous_access_fails_closed(self):
        for base in (self.closed, self.with_login):
            for path, method, body in (
                    ("/api/v1/gateways", "GET", None),
                    ("/api/v1/schools", "POST", {"name": "must-not-exist"})):
                with self.subTest(base=base, path=path):
                    self.assertEqual(self.request(base, path, method, body)[0], 401)
            # The retired browser-managed TCP endpoint is deliberately absent,
            # even before authentication is considered.
            self.assertEqual(self.request(base, "/api/v1/gateways/unknown/tunnel")[0], 404)

    def test_database_login_and_admin_write(self):
        login = self.login(self.with_login, "integration-admin", self.password)
        self.assertEqual(login["role"], "admin")
        token = login["accessToken"]
        self.assertEqual(self.request(self.with_login, "/api/v1/gateways", token=token)[0], 200)
        name = "auth-integration-" + uuid.uuid4().hex
        status, _ = self.request(self.with_login, "/api/v1/schools", "POST", {"name": name}, token)
        self.assertEqual(status, 200)
        persisted = self.docker("exec", self.postgres, "psql", "-U", "test", "-d", "test", "-Atc",
                                "SELECT count(*) FROM schools WHERE name='" + name + "'")
        self.assertEqual(persisted, "1")
        self.assertEqual(self.request(self.with_login, "/api/v1/gateways", token="invalid")[0], 401)
    def test_wrong_password_is_rejected(self):
        status, _ = self.request(self.with_login, "/api/v1/auth/login", "POST",
                                 {"username": "integration-admin", "password": "wrong"})
        self.assertEqual(status, 401)

    def test_real_agent_enrollment_and_key_pinning(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            original, state = self.start_agent(self.closed, root / "original")
            self.wait_for(lambda: (state / "connected").is_file(), "real Agent ACK")
            self.assertIsNone(original.poll())
            gateway_id = (state / "gateway-id").read_text(encoding="utf-8").strip()
            original_key = self.docker("exec", self.postgres, "psql", "-U", "test", "-d", "test", "-Atc",
                                       "SELECT public_key FROM gateways WHERE gateway_id='" + gateway_id + "'")
            self.assertTrue(original_key)
            self.assertEqual(self.docker("exec", self.postgres, "psql", "-U", "test", "-d", "test", "-Atc",
                                         "SELECT status FROM gateways WHERE gateway_id='" + gateway_id + "'"), "pending")
            admin = self.login(self.with_login, "integration-admin", self.password)
            status, body = self.request(self.with_login, "/api/v1/schools", "POST", {"name": "enrollment-bind-" + uuid.uuid4().hex}, admin["accessToken"])
            self.assertEqual(status, 200, body)
            status, body = self.request(self.with_login, "/api/v1/canteens", "POST", {"schoolId": json.loads(body)["id"], "name": "enrollment"}, admin["accessToken"])
            self.assertEqual(status, 200, body)
            status, body = self.request(self.with_login, f"/api/v1/gateways/{gateway_id}/bind", "POST", {"canteenId": json.loads(body)["id"], "allowedNetworks": []}, admin["accessToken"])
            self.assertEqual(status, 200, body)
            self.wait_for(lambda: self.docker("exec", self.postgres, "psql", "-U", "test", "-d", "test", "-Atc", "SELECT status FROM gateways WHERE gateway_id='" + gateway_id + "'") == "online", "bound gateway online")

            impostor_root = root / "impostor"
            impostor_root.mkdir()
            impostor_state = impostor_root / "state"
            impostor_state.mkdir()
            (impostor_state / "gateway-id").write_text(gateway_id + "\n", encoding="utf-8")
            config = impostor_root / "config.json"
            config.write_text(json.dumps({
                "server": {"url": self.closed},
                "gateway": {"id": "auto", "identity_file": str(impostor_state / "agent.key")},
            }), encoding="utf-8")
            impostor = subprocess.Popen([
                str(self.agent), "--config", str(config), "--state-dir", str(impostor_state),
                "--server-url-file", str(impostor_root / "server-url-not-created"),
            ], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            self.addClassCleanup(self.stop_process, impostor)
            self.wait_for(lambda: (impostor_state / "agent.key").is_file(), "impostor key generation")
            time.sleep(1.5)
            self.assertFalse((impostor_state / "connected").exists())
            self.assertIsNone(original.poll())
            self.assertEqual(self.docker("exec", self.postgres, "psql", "-U", "test", "-d", "test", "-Atc",
                                         "SELECT public_key FROM gateways WHERE gateway_id='" + gateway_id + "'"), original_key)


if __name__ == "__main__":
    unittest.main()
