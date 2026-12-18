#!/usr/bin/env python3
"""Validate a trusted screen110 snapshot and optionally unpack to an empty directory."""
import argparse
import hashlib
import pathlib
import tarfile

parser = argparse.ArgumentParser()
parser.add_argument("archive")
parser.add_argument("--extract")
args = parser.parse_args()
archive = pathlib.Path(args.archive).resolve()
expected = archive.with_name(archive.name + ".sha256").read_text().split()[0]
h = hashlib.sha256()
with archive.open("rb") as f:
    for chunk in iter(lambda: f.read(1024 * 1024), b""):
        h.update(chunk)
if h.hexdigest() != expected:
    raise SystemExit("Archive checksum mismatch")
def safe_members(t):
    for m in t.getmembers():
        p = pathlib.PurePosixPath(m.name)
        if p.is_absolute() or ".." in p.parts or not (m.isfile() or m.isdir()):
            raise SystemExit("Unsafe archive member")
        yield m
with tarfile.open(archive, "r:gz") as t:
    members = list(safe_members(t))
    files = {str(pathlib.PurePosixPath(m.name)): m for m in members if m.isfile()}
    manifest = t.extractfile(files["SHA256SUMS"]).read().decode()
    checks = {}
    for line in manifest.splitlines():
        digest, name = line.split("  ", 1)
        name = str(pathlib.PurePosixPath(name))
        if name in checks or name not in files:
            raise SystemExit("Invalid manifest")
        checks[name] = digest
    if set(checks) != set(files) - {"SHA256SUMS"}:
        raise SystemExit("Incomplete manifest")
    for name, member in files.items():
        if name == "SHA256SUMS":
            continue
        h = hashlib.sha256()
        with t.extractfile(member) as f:
            for chunk in iter(lambda: f.read(1024 * 1024), b""):
                h.update(chunk)
        if h.hexdigest() != checks[name]:
            raise SystemExit("File checksum mismatch")
    if args.extract:
        import subprocess
        target = pathlib.Path(args.extract)
        target.mkdir(mode=0o700, parents=False, exist_ok=False)
        subprocess.run(["tar", "-xzf", str(archive), "-C", str(target), "--numeric-owner"], check=True)
print("Snapshot verified")
