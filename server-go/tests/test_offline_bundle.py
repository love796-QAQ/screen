"""Offline bundle filesystem/CLI orchestration tests; no containers are changed.

Uses real temporary bundle directories, shell scripts, Compose configuration
rendering and HTTP health responses. Only Docker build/save/load/up are stubbed.
Run on Linux with Docker Compose installed: python3 server-go/tests/test_offline_bundle.py -v
"""

from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import base64
import json
import os
import secrets
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import threading
import unittest


FAKE_DOCKER = """
import base64
import json
import os
import secrets
from pathlib import Path
import sys

args = sys.argv[1:]
with open(os.environ["TEST_DOCKER_LOG"], "a") as log:
    log.write(json.dumps({"args": args, "schema": os.environ.get("REMOTE_OPS_SCHEMA_FILE"),
                          "cwd": os.getcwd()}) + "\\n")
if args[:2] == ["compose", "version"]:
    print("Docker Compose test adapter")
elif args[0] in ("build", "pull", "tag"):
    pass
elif args[0] == "save":
    Path(args[args.index("-o") + 1]).write_bytes(b"offline-archive-test-fixture")
    if os.environ.get("TEST_SAVE_FAILURE") == "1":
        sys.exit(1)
elif args[0] == "load":
    assert Path(args[args.index("-i") + 1]).is_file()
    Path(os.environ["TEST_IMAGE_STORE"]).touch()
elif args[:2] == ["image", "inspect"]:
    if os.environ.get("TEST_NO_IMAGES") == "1" and not Path(os.environ["TEST_IMAGE_STORE"]).exists():
        sys.exit(1)
elif args[0] == "compose" and "config" in args:
    assert Path(os.environ["REMOTE_OPS_SCHEMA_FILE"]).is_file()
elif args[0] == "compose" and "run" in args:
    assert args[-2:] == ["server", "--check-headscale"]
    assert any(arg.endswith("docker-compose.tailnet.yml") for arg in args)
elif args[0] == "compose" and ("up" in args or "ps" in args):
    pass
else:
    sys.exit("unexpected Docker command in test")
"""


@contextmanager
def health_responses(responses):
    requests = []

    class HealthHandler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def do_GET(self):
            index = min(len(requests), len(responses) - 1)
            status, payload = responses[index]
            requests.append(self.path)
            body = payload if isinstance(payload, bytes) else json.dumps(payload).encode()
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

    server = ThreadingHTTPServer(("127.0.0.1", 0), HealthHandler)
    thread = threading.Thread(target=server.serve_forever, kwargs={"poll_interval": 0.02})
    thread.start()
    try:
        yield f"http://127.0.0.1:{server.server_port}/healthz", requests
    finally:
        server.shutdown()
        server.server_close()
        thread.join()


class OfflineBundleTests(unittest.TestCase):
    healthy = (200, {"ok": True, "postgres": True, "redis": True})

    def setUp(self):
        self.source = Path(__file__).resolve().parents[1]
        self.temp = tempfile.TemporaryDirectory(prefix="remote-ops-offline-test-")
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.project = self.root / "source checkout" / "server-go"
        self.project.mkdir(parents=True)
        self.schema = self.project.parent / "server/db/schema.sql"
        self.schema.parent.mkdir(parents=True)
        shutil.copyfile(self.source.parent / "server/db/schema.sql", self.schema)
        self.agent = self.project.parent / "agent"
        shutil.copytree(self.source.parent / "agent", self.agent,
                        ignore=shutil.ignore_patterns(".gocache", "__pycache__", "*.tar"))
        for name in ("build-offline-bundle.sh", "deploy-offline.sh", "docker-compose.offline.yml", "docker-compose.tailnet.yml", "docker-compose.tls.yml",
                     "backup.sh", "README.md", "BACKUP-RESTORE.md", ".env.example", "Dockerfile"):
            shutil.copyfile(self.source / name, self.project / name)
        (self.project / "docs").mkdir()
        shutil.copyfile(self.source / "docs/headscale.md", self.project / "docs/headscale.md")
        shutil.copytree(self.source / "web", self.project / "web")
        self.bundle = self.root / "isolated export" / "offline bundle"
        self.bin = self.root / "bin"
        self.bin.mkdir()
        self.log = self.root / "docker-calls.jsonl"
        self.real_docker = shutil.which("docker")
        fake_docker = self.bin / "docker"
        fake_docker.write_text(f"#!{sys.executable}\n" + FAKE_DOCKER)
        fake_docker.chmod(0o755)
        self.env = os.environ.copy()
        for key in ("REMOTE_OPS_SCHEMA_FILE", "REMOTE_OPS_HEALTH_URL", "REMOTE_OPS_HEALTH_TIMEOUT",
                    "COMPOSE_PROJECT_NAME", "COMPOSE_FILE", "COMPOSE_ENV_FILES",
                    "SSH_SECRET_KEY", "INITIAL_ADMIN_USERNAME", "INITIAL_ADMIN_PASSWORD"):
            self.env.pop(key, None)
        self.env.update(PATH=str(self.bin) + os.pathsep + self.env["PATH"],
                        SSH_SECRET_KEY=base64.urlsafe_b64encode(secrets.token_bytes(32)).decode().rstrip("="),
                        TEST_DOCKER_LOG=str(self.log), TEST_IMAGE_STORE=str(self.root / "images-loaded"))

    def call(self, script, *args, env=None, check=True):
        result = subprocess.run(["sh", str(script), *map(str, args)], cwd=self.root,
                                env=dict(self.env, **(env or {})), capture_output=True, text=True, timeout=20)
        if check:
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        return result

    def build(self, env=None):
        return self.call(self.project / "build-offline-bundle.sh", self.bundle, env=env)

    def calls(self):
        if not self.log.exists():
            return []
        return [json.loads(line) for line in self.log.read_text().splitlines()]

    def compose_config(self, directory, schema=None):
        self.assertIsNotNone(self.real_docker, "Docker CLI and Compose are required for configuration validation")
        env = dict(self.env, PATH=os.environ["PATH"])
        if schema is not None:
            env["REMOTE_OPS_SCHEMA_FILE"] = str(schema)
        result = subprocess.run([self.real_docker, "compose", "-p", "remote-ops", "-f",
                                 str(directory / "docker-compose.offline.yml"), "config", "--format", "json"],
                                cwd=directory, env=env, capture_output=True, text=True, timeout=20)
        self.assertEqual(result.returncode, 0, result.stderr)
        return json.loads(result.stdout)

    def test_shell_syntax(self):
        for script in ("build-offline-bundle.sh", "deploy-offline.sh"):
            for shell in ("sh", "bash"):
                result = subprocess.run([shell, "-n", str(self.source / script)], capture_output=True, text=True)
                self.assertEqual(result.returncode, 0, result.stderr)

    def test_bundle_relocation_import_and_complete_checksums(self):
        self.build()
        self.assertFalse((self.bundle.parent / "server/db/schema.sql").exists())
        self.assertEqual((self.bundle / "schema.sql").read_bytes(), self.schema.read_bytes())
        self.assertTrue(os.access(self.bundle / "deploy-offline.sh", os.X_OK))
        expected = {"./docs/headscale.md", "./remote-ops-images.tar", "./docker-compose.offline.yml",
                    "./docker-compose.tailnet.yml", "./docker-compose.tls.yml", "./deploy-offline.sh", "./backup.sh",
                    "./README.md", "./BACKUP-RESTORE.md", "./.env.example", "./schema.sql"}
        expected.update({"./agent/install-agent.sh", "./agent/canteen-agent.service",
                         "./agent/49-screen-agent.rules", "./agent/config.default.json",
                         "./agent/README.md", "./agent/dist/canteen-agent-linux-amd64"})
        expected.update("./web/" + str(file.relative_to(self.project / "web"))
                        for file in (self.project / "web").rglob("*") if file.is_file())
        manifest = {line.split("  ", 1)[1] for line in (self.bundle / "SHA256SUMS").read_text().splitlines()}
        self.assertEqual(manifest, expected)
        self.assertTrue(os.access(self.bundle / "agent/install-agent.sh", os.X_OK))
        self.assertEqual((self.bundle / "agent/dist/canteen-agent-linux-amd64").read_bytes(),
                         (self.agent / "dist/canteen-agent-linux-amd64").read_bytes())
        checked = subprocess.run(["sha256sum", "--check", "SHA256SUMS"], cwd=self.bundle, capture_output=True, text=True)
        self.assertEqual(checked.returncode, 0, checked.stderr)
        with health_responses([self.healthy]) as (url, requests):
            result = self.call(self.bundle / "deploy-offline.sh",
                               env={"TEST_NO_IMAGES": "1", "REMOTE_OPS_HEALTH_URL": url, "REMOTE_OPS_HEALTH_TIMEOUT": "3"})
        self.assertEqual(json.loads(result.stdout.splitlines()[-1]), self.healthy[1])
        self.assertEqual(requests, ["/healthz"])
        calls = self.calls()
        loaded = next(i for i, item in enumerate(calls) if item["args"][0] == "load")
        inspected = next(i for i, item in enumerate(calls) if i > loaded and item["args"][:2] == ["image", "inspect"])
        self.assertLess(loaded, inspected)
        up = next(item for item in calls if item["args"][0] == "compose" and "up" in item["args"])
        self.assertIn("--no-build", up["args"])
        self.assertEqual(up["args"][-2:], ["--pull", "never"])
        self.assertEqual(up["schema"], str(self.bundle / "schema.sql"))
        self.assertEqual(up["cwd"], str(self.bundle))

    def test_prebuilt_server_image_skips_rebuild(self):
        self.build({"REMOTE_OPS_SERVER_IMAGE": "validated/server:20260908"})
        calls = self.calls()
        self.assertFalse(any(item["args"][0] == "build" for item in calls))
        self.assertTrue(any(item["args"] == ["tag", "validated/server:20260908", "remote-ops-server:updated"]
                            for item in calls))
    def test_real_compose_schema_paths_and_persistent_settings(self):
        self.build()
        for directory, schema, expected_schema in ((self.project, self.schema, self.schema),
                                                   (self.bundle, None, self.bundle / "schema.sql")):
            config = self.compose_config(directory, schema)
            postgres = config["services"]["postgres"]
            mount = next(item for item in postgres["volumes"] if item["type"] == "bind")
            self.assertEqual(mount["source"], str(expected_schema))
            self.assertEqual(mount["target"], "/docker-entrypoint-initdb.d/001-schema.sql")
            self.assertTrue(mount["read_only"])
            self.assertFalse(mount.get("bind", {}).get("create_host_path", False))
            self.assertEqual(postgres["environment"]["POSTGRES_PASSWORD"], "remote_ops")
            self.assertEqual(config["services"]["server"]["environment"]["DATABASE_URL"],
                             "postgres://remote_ops:remote_ops@postgres:5432/remote_ops?sslmode=disable")
            self.assertEqual(config["volumes"]["pgdata"]["name"], "remote-ops_pgdata")
            self.assertEqual(config["volumes"]["redisdata"]["name"], "remote-ops_redisdata")

    def test_repository_and_explicit_schema_with_preloaded_images(self):
        for explicit in (False, True):
            with self.subTest(explicit=explicit):
                expected = self.schema
                options = {}
                if explicit:
                    expected = self.root / "custom schema.sql"
                    shutil.copyfile(self.schema, expected)
                    options["REMOTE_OPS_SCHEMA_FILE"] = "custom schema.sql"
                with health_responses([self.healthy]) as (url, _):
                    self.call(self.project / "deploy-offline.sh",
                              env=dict(options, REMOTE_OPS_HEALTH_URL=url, REMOTE_OPS_HEALTH_TIMEOUT="3"))
                up = [item for item in self.calls() if item["args"][0] == "compose" and "up" in item["args"]][-1]
                self.assertEqual(up["schema"], str(expected))
        self.assertFalse(any(item["args"][0] == "load" for item in self.calls()))

    def test_health_waits_until_every_field_is_true(self):
        responses = [(503, {"ok": False, "postgres": False, "redis": True}),
                     (200, {"ok": True, "postgres": True, "redis": False}),
                     (200, {"ok": 1, "postgres": True, "redis": True}),
                     self.healthy]
        with health_responses(responses) as (url, requests):
            self.call(self.project / "deploy-offline.sh",
                      env={"REMOTE_OPS_HEALTH_URL": url, "REMOTE_OPS_HEALTH_TIMEOUT": "6"})
        self.assertEqual(len(requests), len(responses))

    def test_bad_health_responses_fail_after_timeout(self):
        for payload in ({"ok": True, "postgres": False, "redis": True},
                        {"ok": True, "postgres": True}, {"ok": "true", "postgres": True, "redis": True},
                        b"not-json"):
            with self.subTest(payload=payload):
                with health_responses([(200, payload)]) as (url, requests):
                    result = self.call(self.project / "deploy-offline.sh", check=False,
                                       env={"REMOTE_OPS_HEALTH_URL": url, "REMOTE_OPS_HEALTH_TIMEOUT": "1"})
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("did not become healthy within 1s", result.stderr)
                self.assertGreater(len(requests), 0)

    def test_tampered_bundle_stops_before_image_load(self):
        self.build()
        with (self.bundle / "web/admin.html").open("ab") as file:
            file.write(b"tampered")
        result = self.call(self.bundle / "deploy-offline.sh", check=False)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("FAILED", result.stdout + result.stderr)
        self.assertFalse(any(item["args"][0] == "load" for item in self.calls()))
        self.assertFalse(any(item["args"][0] == "compose" and "up" in item["args"] for item in self.calls()))

    def test_archive_without_manifest_is_not_imported(self):
        self.build()
        (self.bundle / "SHA256SUMS").unlink()
        result = self.call(self.bundle / "deploy-offline.sh", check=False)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("no SHA256SUMS manifest", result.stderr)
        self.assertFalse(any(item["args"][0] == "load" for item in self.calls()))

    def test_missing_schema_fails_without_creating_bind_directory(self):
        self.bundle.mkdir(parents=True)
        for name in ("deploy-offline.sh", "docker-compose.offline.yml"):
            shutil.copyfile(self.project / name, self.bundle / name)
        result = self.call(self.bundle / "deploy-offline.sh", check=False)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("schema file not readable", result.stderr)
        self.assertFalse((self.bundle / "schema.sql").exists())
        self.assertFalse(any(item["args"][0] == "compose" and "up" in item["args"] for item in self.calls()))

    def test_existing_output_is_preserved(self):
        self.bundle.mkdir(parents=True)
        marker = self.bundle / "keep.txt"
        marker.write_text("existing bundle")
        result = self.call(self.project / "build-offline-bundle.sh", self.bundle, check=False)
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(marker.read_text(), "existing bundle")
        self.assertFalse(self.calls())

    def test_failed_export_does_not_publish_final_archive(self):
        result = self.call(self.project / "build-offline-bundle.sh", self.bundle, check=False,
                           env={"TEST_SAVE_FAILURE": "1"})
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse((self.bundle / "remote-ops-images.tar").exists())
        self.assertTrue((self.bundle / "remote-ops-images.tar.partial").is_file())

    def test_invalid_timeout_rejected_before_docker_changes(self):
        for value in ("0", "00", "-1", "abc"):
            result = self.call(self.project / "deploy-offline.sh", check=False,
                               env={"REMOTE_OPS_HEALTH_TIMEOUT": value})
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("positive number of seconds", result.stderr)
        self.assertFalse(self.calls())


if __name__ == "__main__":
    unittest.main()
