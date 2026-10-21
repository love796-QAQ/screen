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
    'screen-update.service': '/usr/local/bin/screen-update',
    'screen-update-recover.service': '/usr/local/bin/screen-update --recover',
    'screen-update-check.service': '/usr/local/bin/screen-update --check',
    'screen-maintenance.service': '/usr/bin/python3 /usr/local/lib/screen-maintenance.py',
}
REQUIRED_UNITS = tuple(UNIT_COMMANDS)


def verify(root, normalize=False):
    verify_image_defaults(root)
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
    for name in ('canteen-agent', 'screen-terminal-control', 'screen-update'):
        path = root / 'usr/local/bin' / name
        data = path.read_bytes()
        if data[:6] != b'\x7fELF\x02\x01' or data[18:20] != b'\x3e\x00' or not path.stat().st_mode & 0o111:
            raise ValueError(f'invalid Linux amd64 executable: {name}')
    import base64
    key = root / 'etc/screen-kiosk/update-public-key'
    try:
        if len(base64.b64decode(key.read_text().strip(), validate=True)) != 32:
            raise ValueError('invalid update trust root')
    except (OSError, ValueError) as exc:
        raise ValueError('missing or invalid update trust root') from exc
    version = root / 'usr/local/share/screen-kiosk/version'
    if not version.is_file() or not re.fullmatch(r'\d+\.\d+\.\d+', version.read_text().strip()):
        raise ValueError('missing application version')
    for relative in ('etc/systemd/system/screen-update-check.timer', 'etc/polkit-1/rules.d/49-screen-update.rules'):
        path = root / relative
        if not path.is_file() or b'\r' in path.read_bytes() or path.read_bytes().startswith(b'\xef\xbb\xbf'):
            raise ValueError('missing or non-LF update asset: ' + relative)
    for name in ('screen-update.service', 'screen-update-recover.service', 'screen-update-check.service'):
        data = (root / 'etc/systemd/system' / name).read_bytes()
        if b'\r' in data or data.startswith(b'\xef\xbb\xbf'):
            raise ValueError('non-LF update unit: ' + name)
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


def verify_image_defaults(root):
    status = root / 'var/lib/dpkg/status'
    if not status.is_file() or not re.search(
            r'(?ms)^Package: systemd-timesyncd\n(?:(?!\n\n).)*^Status: install ok installed$',
            status.read_text(errors='replace')):
        raise ValueError('systemd-timesyncd package is not installed')
    enabled = root / 'etc/systemd/system/sysinit.target.wants/systemd-timesyncd.service'
    if not enabled.is_symlink() or str(enabled.readlink()).replace('\\', '/') not in (
            '/lib/systemd/system/systemd-timesyncd.service',
            '/usr/lib/systemd/system/systemd-timesyncd.service'):
        raise ValueError('systemd-timesyncd is not enabled')
    timesyncd = root / 'etc/systemd/timesyncd.conf'
    if not timesyncd.is_file() or not re.search(
            r'(?ms)^\[Time\]\s*\n(?:[^\[]*\n)*NTP=ntp\.aliyun\.com\s*$',
            timesyncd.read_text()):
        raise ValueError('timesyncd NTP server is not configured')
    timezone = root / 'etc/localtime'
    if not (root / 'usr/share/zoneinfo/Asia/Shanghai').is_file():
        raise ValueError('Asia/Shanghai timezone data is missing')
    if (not timezone.is_symlink() or
            str(timezone.readlink()).replace('\\', '/') != '/usr/share/zoneinfo/Asia/Shanghai'):
        raise ValueError('timezone is not Asia/Shanghai')
    if (root / 'etc/timezone').read_text().strip() != 'Asia/Shanghai':
        raise ValueError('timezone name is not Asia/Shanghai')
    if (root / 'etc/adjtime').read_text().splitlines()[-1:] != ['UTC']:
        raise ValueError('RTC is not configured for UTC')
    hosts = root / 'etc/hosts'
    if not hosts.is_file():
        raise ValueError('missing /etc/hosts')
    hostname_file = root / 'etc/hostname'
    if not hostname_file.is_file() or not hostname_file.read_text().strip():
        raise ValueError('missing target hostname')
    hostname = hostname_file.read_text().strip()
    lines = hosts.read_text().splitlines()
    loopback = [line.split('#', 1)[0].split() for line in lines if line.strip()]
    if not any(fields[:2] == ['127.0.0.1', 'localhost'] for fields in loopback) or not any(
            fields[0] == '127.0.1.1' and hostname in fields[1:] for fields in loopback if fields):
        raise ValueError('/etc/hosts is missing localhost mappings')
    if not any(line.startswith('::1 ') and 'localhost' in line for line in lines):
        raise ValueError('/etc/hosts is missing IPv6 localhost mapping')
    time_rule = root / 'etc/polkit-1/rules.d/49-screen-time.rules'
    if not time_rule.is_file():
        raise ValueError('missing screen time Polkit rule')
    expected_rule = (
        'polkit.addRule(function(action, subject) {\n'
        '    if (subject.user == "screen" && (\n'
        '        action.id == "org.freedesktop.timedate1.set-time" ||\n'
        '        action.id == "org.freedesktop.timedate1.set-ntp"\n'
        '    )) {\n'
        '        return polkit.Result.YES;\n'
        '    }\n'
        '});\n')
    if time_rule.read_text().replace('\r\n', '\n') != expected_rule:
        raise ValueError('screen time Polkit rule does not match the approved policy')


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('root', type=Path)
    parser.add_argument('--normalize', action='store_true')
    args = parser.parse_args()
    verify(args.root, args.normalize)
