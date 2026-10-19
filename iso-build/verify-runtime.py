#!/usr/bin/env python3
"""Check executable scripts in the final rootfs, after every source injection."""
import argparse
import ast
from pathlib import Path
import subprocess
import shlex
import configparser
import re

REQUIRED_SCRIPTS = ('auto-install', 'kiosk-install', 'screen-kiosk-session',
                    'screen-settings', 'screen-settings-gtk.py', 'screen-type',
                    'screen-kiosk-clear-cache', 'open-network-settings',
                    'configure-display-url', 'close-config-on-browser-focus', 'screen-validate-url', 'screen-display-mode')
UNIT_COMMANDS = {
    'screen-installer-live.service': '/usr/local/bin/auto-install',
    'screen-kiosk.service': '/usr/bin/startx /usr/local/bin/screen-kiosk-session -- :0 vt1 -keeptty -nolisten tcp',
    'canteen-agent.service': '/usr/local/bin/canteen-agent --config /etc/canteen-agent/config.json',
    'screen-terminal-control.service': '/usr/local/bin/screen-terminal-control',
    'screen-maintenance.service': '/usr/bin/python3 /usr/local/lib/screen-maintenance.py',
}
REQUIRED_UNITS = tuple(UNIT_COMMANDS)


def verify(root, normalize=False):
    if not (root / 'usr/local/lib/screen-maintenance.py').is_file():
        raise ValueError('missing maintenance helper')
    for name in REQUIRED_SCRIPTS:
        path = root / 'usr/local/bin' / name
        if not path.is_file() or not path.read_bytes().startswith(b'#!'):
            raise ValueError(f'missing executable script or shebang: {name}')
    for name in REQUIRED_UNITS:
        unit = root / 'etc/systemd/system' / name
        if not unit.is_file():
            raise ValueError(f'missing service: {name}')
        # systemd legitimately repeats Environment= and similar directives.
        # These services must still have exactly one ExecStart= command.
        parser = configparser.ConfigParser(interpolation=None, strict=False)
        unit_text = unit.read_text()
        try:
            parser.read_string(unit_text)
        except configparser.Error as exc:
            raise ValueError(f'invalid service: {name}') from exc
        if (len(re.findall(r'^\s*ExecStart\s*=', unit_text, re.MULTILINE)) != 1
                or shlex.split(parser.get('Service', 'ExecStart', fallback='')) != shlex.split(UNIT_COMMANDS[name])):
            raise ValueError(f'unexpected service command: {name}')
    for name in ('canteen-agent', 'screen-terminal-control'):
        path = root / 'usr/local/bin' / name
        data = path.read_bytes()
        if data[:6] != b'\x7fELF\x02\x01' or data[18:20] != b'\x3e\x00' or not path.stat().st_mode & 0o111:
            raise ValueError(f'invalid Linux amd64 executable: {name}')
    checked = 0
    for directory in ('usr/local/bin', 'usr/local/lib'):
        for path in sorted((root / directory).rglob('*')):
            if not path.is_file() or path.is_symlink():
                continue
            data = path.read_bytes()
            if not data.startswith(b'#!'):
                continue
            if normalize and b'\r\n' in data:
                data = data.replace(b'\r\n', b'\n')
                path.write_bytes(data)
            if normalize:
                path.chmod(path.stat().st_mode | 0o111)
            first = data.split(b'\n', 1)[0]
            if b'\r' in first:
                raise ValueError(f'{path}: CR in executable shebang')
            if not path.stat().st_mode & 0o111:
                raise ValueError(f'{path}: script is not executable')
            interpreter = first[2:].split()[0].decode()
            # Debian merged-/usr links may be absolute; check the real location.
            target = root / interpreter.lstrip('/')
            if interpreter.startswith('/bin/'):
                target = root / 'usr/bin' / Path(interpreter).name
            if not target.exists():
                raise ValueError(f'{path}: missing interpreter {interpreter}')
            if interpreter == '/usr/bin/env':
                arguments = shlex.split(first[2:].decode())[1:]
                if arguments and arguments[0] == '-S':
                    arguments = arguments[1:]
                if not arguments or not (root / 'usr/bin' / arguments[0]).exists():
                    raise ValueError(f'{path}: missing env interpreter {arguments}')
            if interpreter in ('/bin/sh', '/bin/bash'):
                subprocess.run([interpreter, '-n', str(path)], check=True)
            elif 'python' in first.decode():
                ast.parse(data.decode(), filename=str(path))
            checked += 1
    unit = root / 'etc/systemd/system/screen-installer-live.service'
    if 'ExecStart=/usr/local/bin/auto-install' not in unit.read_text():
        raise ValueError('installer service has unexpected ExecStart')
    print(f'RUNTIME_SCRIPT_CHECK=PASS scripts={checked}')


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('root', type=Path)
    parser.add_argument('--normalize', action='store_true')
    args = parser.parse_args()
    verify(args.root, args.normalize)
