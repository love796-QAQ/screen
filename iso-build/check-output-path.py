#!/usr/bin/env python3
"""Refuse destructive build cleanup outside a recognizable output directory."""
import argparse
from pathlib import Path
import shutil
import tempfile


def check(candidate, kind, protected):
    raw = Path(candidate)
    if raw.is_symlink():
        raise ValueError('output directory must not be a symlink')
    target = raw.resolve()
    if target == Path(target.anchor):
        raise ValueError('output directory must not be filesystem root')
    for item in protected:
        item = Path(item).resolve()
        if item == Path(item.anchor):
            raise ValueError('build input/rootfs must not be filesystem root')
        if target == item or target in item.parents:
            raise ValueError(f'output would contain protected input: {item}')
    allowed = {
        'pxe': {'vmlinuz', 'initrd', 'filesystem.squashfs', 'boot.ipxe', 'grub.cfg',
                'screen-kiosk-url.txt', 'screen-kiosk-version.txt', 'SHA256SUMS'},
        'iso': {'live', 'boot', 'EFI', 'screen-kiosk-url.txt', 'screen-kiosk-version.txt'},
    }[kind]
    if target.exists():
        if not target.is_dir():
            raise ValueError('output is not a directory')
        unknown = {p.name for p in target.iterdir()} - allowed
        if unknown:
            raise ValueError(f'refusing to delete unrelated output contents: {sorted(unknown)}')
    return target


def publish(source, candidate, kind, protected):
    source = Path(source).resolve()
    target = check(candidate, kind, [*protected, source])
    target.parent.mkdir(parents=True, exist_ok=True)
    staging = Path(tempfile.mkdtemp(prefix='.screen-publish-', dir=target.parent))
    backup = None
    try:
        # Complete any cross-filesystem copy before changing the old release.
        shutil.copytree(source, staging, dirs_exist_ok=True)
        if target.exists():
            backup = Path(tempfile.mkdtemp(prefix='.screen-previous-', dir=target.parent))
            backup.rmdir()
            target.rename(backup)
        try:
            staging.rename(target)
        except BaseException:
            if backup is not None:
                backup.rename(target)
            raise
        if backup is not None:
            shutil.rmtree(backup)
    finally:
        if staging.exists():
            shutil.rmtree(staging)


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('kind', choices=('pxe', 'iso'))
    parser.add_argument('candidate')
    parser.add_argument('protected', nargs='+')
    parser.add_argument('--publish', type=Path)
    args = parser.parse_args()
    if args.publish:
        publish(args.publish, args.candidate, args.kind, args.protected)
    else:
        check(args.candidate, args.kind, args.protected)
