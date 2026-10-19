#!/usr/bin/env python3
"""Publish a verified ISO/checksum pair, preserving the previous pair on error."""
from pathlib import Path
import argparse
import re
import shutil
import tempfile


def publish(source, target):
    source, target = Path(source), Path(target)
    if target.is_symlink() or target.suffix != '.iso':
        raise ValueError('ISO output must be a regular .iso path')
    if target.exists() and not target.is_file():
        raise ValueError('ISO output is not a regular file')
    if source.resolve() == target.resolve():
        raise ValueError('verified staging ISO must differ from final output')
    checksum = Path(str(source) + '.sha256').read_text().split()[0]
    if not re.fullmatch('[0-9a-f]{64}', checksum):
        raise ValueError('invalid ISO checksum')
    final_sha = Path(str(target) + '.sha256')
    if final_sha.is_symlink():
        raise ValueError('ISO checksum output must not be a symlink')
    if final_sha.exists() and not final_sha.is_file():
        raise ValueError('ISO checksum output is not a regular file')
    prepared_sha = source.parent / 'publish.sha256'
    prepared_sha.write_text(checksum + '  ' + target.name + '\n')
    # Rollback files must survive the caller's staging cleanup on an error.
    backup = Path(tempfile.mkdtemp(prefix='.screen-iso-previous-', dir=target.parent))
    moved, installed = [], []
    try:
        for old in (target, final_sha):
            if old.exists():
                saved = backup / old.name
                old.rename(saved)
                moved.append((old, saved))
        source.rename(target)
        installed.append(target)
        prepared_sha.rename(final_sha)
        installed.append(final_sha)
    except BaseException:
        for path in installed:
            path.unlink()
        for old, saved in moved:
            saved.rename(old)
        backup.rmdir()
        raise
    shutil.rmtree(backup)


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('source', type=Path)
    parser.add_argument('target', type=Path)
    args = parser.parse_args()
    publish(args.source, args.target)
