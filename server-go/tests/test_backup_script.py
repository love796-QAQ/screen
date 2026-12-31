"""Portable backup-script checks using a local Docker command adapter."""

from __future__ import annotations

import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest


FAKE_DOCKER = r'''
from pathlib import Path
import sys

args = sys.argv[1:]
if args[:1] == ["compose"] and args[-3:] == ["ps", "-q", "postgres"]:
    print("postgres-test")
elif args[:1] == ["compose"] and args[-3:] == ["ps", "-q", "redis"]:
    print("redis-test")
elif args[:2] == ["exec", "postgres-test"] and "pg_dump" in args:
    sys.stdout.buffer.write(b"portable postgres backup\n")
elif args[:2] == ["exec", "redis-test"] and "redis-cli" in args:
    pass
elif args[:1] == ["cp"] and args[1] == "redis-test:/data/dump.rdb":
    Path(args[2]).write_bytes(b"portable redis backup\n")
else:
    raise SystemExit("unexpected docker command: " + repr(args))
'''


class BackupScriptTests(unittest.TestCase):
    def setUp(self):
        self.source = Path(__file__).resolve().parents[1]
        self.temp = tempfile.TemporaryDirectory(prefix="remote-ops-backup-test-")
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name) / "offline-bundle"
        self.root.mkdir(parents=True)
        for name in ("backup.sh", "docker-compose.offline.yml"):
            shutil.copyfile(self.source / name, self.root / name)
        shutil.copyfile(self.source.parent / "server/db/schema.sql", self.root / "schema.sql")
        self.bin = Path(self.temp.name) / "bin"
        self.bin.mkdir()
        docker = self.bin / "docker"
        docker.write_text(f"#!{sys.executable}\n" + FAKE_DOCKER)
        docker.chmod(0o755)
        self.env = os.environ.copy()
        self.env["PATH"] = str(self.bin) + os.pathsep + self.env["PATH"]

    def test_standalone_bundle_backup_includes_its_schema(self):
        out = self.root / "backup-output"
        result = subprocess.run(["sh", str(self.root / "backup.sh"), str(out)], cwd=self.root,
                                env=self.env, capture_output=True, text=True, timeout=20)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertEqual((out / "schema.sql").read_bytes(), (self.root / "schema.sql").read_bytes())
        self.assertEqual((out / "remote_ops.dump").read_bytes(), b"portable postgres backup\n")
        self.assertEqual((out / "redis.rdb").read_bytes(), b"portable redis backup\n")
        checked = subprocess.run(["sha256sum", "--check", "SHA256SUMS"], cwd=out,
                                 capture_output=True, text=True, timeout=20)
        self.assertEqual(checked.returncode, 0, checked.stdout + checked.stderr)

    def test_backup_checksums_include_private_environment_when_present(self):
        (self.root / ".env").write_text("SSH_SECRET_KEY=test-only\n")
        out = self.root / "backup-output"
        subprocess.run(["sh", str(self.root / "backup.sh"), str(out)], cwd=self.root,
                       env=self.env, capture_output=True, check=True, timeout=20)
        self.assertEqual((out / ".env").stat().st_mode & 0o777, 0o600)
        self.assertEqual((out / ".env").read_bytes(), (self.root / ".env").read_bytes())
        (out / ".env").unlink()
        checked = subprocess.run(["sha256sum", "--check", "SHA256SUMS"], cwd=out,
                                 capture_output=True, text=True, timeout=20)
        self.assertNotEqual(checked.returncode, 0)
        self.assertIn(".env", checked.stdout + checked.stderr)

    def test_backup_fails_explicitly_without_any_schema(self):
        (self.root / "schema.sql").unlink()
        out = self.root / "backup-output"
        result = subprocess.run(["sh", str(self.root / "backup.sh"), str(out)], cwd=self.root,
                                env=self.env, capture_output=True, text=True, timeout=20)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("schema.sql is required", result.stderr)


if __name__ == "__main__":
    unittest.main(verbosity=2)
