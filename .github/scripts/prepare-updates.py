"""Prepare signed full terminal and standalone Agent assets locally."""
import base64
import hashlib
import json
from pathlib import Path
import shutil
import sys
import tarfile

from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PublicKey

root = Path(__file__).resolve().parents[2]
key = Ed25519PublicKey.from_public_bytes(base64.b64decode((root / "agent/update-public-key").read_bytes()))
binary = "usr/local/bin/canteen-agent"


def inspect(path, profile, version_file):
    with tarfile.open(path, "r:gz") as tar:
        raw = tar.extractfile("manifest.json").read()
        key.verify(base64.b64decode(tar.extractfile("signature.ed25519").read()), raw)
        m = json.loads(raw)
        version = (root / version_file).read_text().strip().lstrip("v")
        if (m["profile"] != profile or m["version"] != version or m.get("bases")
                or not m.get("minVersion") or m["arch"] not in ("amd64", "arm64")):
            raise SystemExit(f"{path} 版本、架构或包类型不符，需要注明最低版本的完整包")
        files = {f["path"]: f["sha256"] for f in m["files"]}
        for name, digest in files.items():
            if hashlib.sha256(tar.extractfile("payload/" + name).read()).hexdigest() != digest:
                raise SystemExit(f"{path} 文件校验失败 {name}")
        return m, files[binary]


if len(sys.argv) != 4:
    sys.exit("Usage: prepare-updates.py SYSTEM.tar.gz AGENT.tar.gz NEW_DIRECTORY")
system, agent, out = map(Path, sys.argv[1:])
s, digest = inspect(system, "managed", "screen-version.txt")
a, other = inspect(agent, "agent", "agent/cmd/agent/AGENT_VERSION")
if digest != other or s["arch"] != a["arch"]:
    sys.exit("系统包和独立包的 Agent 或架构不一致")
out.mkdir()
guide = ["# 升级说明", "", f"系统包已含 Agent {a['version']}，无需重复安装。按对应组件的当前版本选包，架构须一致。", ""]
checks = []
for path, m, kind, label, entry in [
    (system, s, "system", "系统", "管理端下发或大屏 Web 设置上传"),
    (agent, a, "agent", "Agent", "管理端独立下发或新版大屏 Web 设置上传（旧更新器需先升级系统）"),
]:
    low, high = m["minVersion"], m["version"]
    name = f"screen-{kind}-from-{low}-to-{high}-{m['arch']}.tar.gz"
    shutil.copyfile(path, out / name)
    checks.append(hashlib.sha256((out / name).read_bytes()).hexdigest() + "  " + name)
    guide.append(f"- {label} {low} ≤ 当前版本 < {high}，{entry}。文件 `{name}`")
guide.extend(["", "低于下限请先使用明确支持当前版本的过渡包。没有可用路径时请联系维护人员，勿强制安装。"])
(out / "UPGRADE.md").write_text(chr(10).join(guide) + chr(10), encoding="utf8")
(out / "SHA256SUMS-updates").write_bytes((chr(10).join(checks) + chr(10)).encode())
