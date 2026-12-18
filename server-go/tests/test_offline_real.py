"""Deploy an actual exported bundle into an isolated, disposable Compose project.

Requires Linux Docker, python3, and free host TCP port 18080.
Usage: python3 server-go/tests/test_offline_real.py /absolute/bundle/directory
"""
import json
import os
from pathlib import Path
import base64
import secrets
import socket
import subprocess
import sys
from urllib.request import urlopen
import uuid


def run(*args, **kwargs):
    return subprocess.run(args, check=True, text=True, capture_output=True, timeout=180, **kwargs)


if __name__ == "__main__":
    bundle = Path(sys.argv[1]).resolve(strict=True)
    with socket.socket() as probe:
        probe.bind(("127.0.0.1", 0))
        host_port = probe.getsockname()[1]
    project = "remote-ops-bundle-test-" + uuid.uuid4().hex[:12]
    env = dict(os.environ, COMPOSE_PROJECT_NAME=project,
               REMOTE_OPS_HOST_PORT=str(host_port),
               REMOTE_OPS_HEALTH_URL=f"http://127.0.0.1:{host_port}/healthz",
               SSH_SECRET_KEY=base64.urlsafe_b64encode(secrets.token_bytes(32)).decode().rstrip("="))
    compose = ["docker", "compose", "-p", project, "-f", str(bundle / "docker-compose.offline.yml")]
    try:
        deployment = run("sh", str(bundle / "deploy-offline.sh"), "--setup", env=env)
        print(deployment.stdout)
        with urlopen(env["REMOTE_OPS_HEALTH_URL"], timeout=5) as response:
            assert json.load(response) == {"ok": True, "postgres": True, "redis": True}
        postgres = run(*compose, "ps", "-q", "postgres", env=env).stdout.strip()
        migration = run("docker", "exec", postgres, "psql", "-U", "remote_ops", "-d", "remote_ops", "-Atc",
                        "SELECT version FROM schema_migrations ORDER BY version").stdout.strip()
        assert {"001_session_audit.sql", "002_resource_permissions.sql", "003_web_proxy.sql", "004_device_scan_fingerprints.sql", "005_device_status.sql", "006_device_discovery_events.sql", "010_scan_configuration_summary.sql", "011_remove_ssh_host_key_enrollment.sql", "015_merge_legacy_ip_only_devices.sql", "016_scan_result_history.sql"}.issubset(set(migration.splitlines())), migration
        print("REAL_OFFLINE_BUNDLE=PASS; fresh schema and migrations verified")
    finally:
        # The unique project was created by this invocation; verify its labels
        # before removing any of its containers or test-only database volumes.
        ids = run("docker", "ps", "-aq", "--filter", "label=com.docker.compose.project=" + project).stdout.split()
        if ids:
            for container in json.loads(run("docker", "inspect", *ids).stdout):
                assert container["Config"]["Labels"]["com.docker.compose.project"] == project
            print(run(*compose, "down", "--volumes", env=env).stdout)
