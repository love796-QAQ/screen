#!/usr/bin/env python3
"""Seed release defaults in a clean image, never from a deployed device."""
from pathlib import Path
import sys

source = Path(__file__).resolve().parent
target = Path(sys.argv[1]).resolve()
kind = sys.argv[2] if len(sys.argv) > 2 else "rootfs"
if target == Path("/") or kind not in ("rootfs", "includes"):
    raise SystemExit("a clean staging root is required")
assets = source.parent / "iso-build" / "assets"
defaults = {
    "etc/canteen-agent/config.json": source / "config.default.json",
    "etc/X11/xorg.conf.d/10-kiosk.conf": assets / "xorg-kiosk.conf",
    "home/screen/.config/openbox/rc.xml": assets / "openbox-rc.xml",
    "home/screen/.config/gtk-3.0/gtk.css": assets / "gtk.css",
}
for name, asset in defaults.items():
    data = asset.read_bytes().replace(b"\r\n", b"\n")
    active = target / name
    if kind == "rootfs" and (not active.is_file() or active.is_symlink() or active.read_bytes().replace(b"\r\n", b"\n") != data):
        continue
    template = active
    if kind == "includes" and name.startswith("home/screen/"):
        template = target / name.replace("home/screen/", "etc/skel/", 1)
    if template.is_file() and not template.is_symlink():
        staged = template.read_bytes()
        if staged.replace(b"\r\n", b"\n") != data:
            continue
        # The baseline digest refers to staged bytes, including line endings.
        data = staged
    cache = target / "var/lib/screen-update/config-defaults" / name
    # Do not reinterpret a previously staged device customization as a default.
    if cache.exists():
        continue
    cache.parent.mkdir(parents=True, exist_ok=True)
    cache.write_bytes(data)
    cache.chmod(0o600)
