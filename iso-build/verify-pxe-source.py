#!/usr/bin/env python3
"""Require PXE injection sources to match the selected final ISO."""
from pathlib import Path
import argparse
import os

ASSETS = ('auto-install', 'kiosk-install', 'screen-kiosk-session', 'screen-settings',
          'screen-settings-gtk.py', 'screen-kiosk-clear-cache',
          'close-config-on-browser-focus', 'open-network-settings',
          'configure-display-url', 'screen-type', 'screen-validate-url', 'screen-display-mode')
PAIRS = [(f'iso-build/assets/{name}', f'usr/local/bin/{name}') for name in ASSETS]
PAIRS += [(f'iso-build/assets/{name}', f'etc/systemd/system/{name}') for name in
          ('screen-kiosk.service', 'screen-installer-live.service')]
PAIRS += [
    ('iso-build/assets/unconfigured.html', 'usr/local/share/screen-kiosk/unconfigured.html'),
    ('iso-build/assets/chromium-kiosk-policy.json', 'etc/chromium/policies/managed/screen-kiosk.json'),
    ('iso-build/assets/openbox-rc.xml', 'etc/skel/.config/openbox/rc.xml'),
    ('iso-build/assets/gtk.css', 'etc/skel/.config/gtk-3.0/gtk.css'),
    ('agent/dist/canteen-agent-linux-amd64', 'usr/local/bin/canteen-agent'),
    ('agent/dist/screen-terminal-control-linux-amd64', 'usr/local/bin/screen-terminal-control'),
    ('agent/screen-maintenance.py', 'usr/local/lib/screen-maintenance.py'),
    ('agent/config.default.json', 'etc/canteen-agent/config.json'),
    ('agent/canteen-agent.service', 'etc/systemd/system/canteen-agent.service'),
    ('agent/screen-terminal-control.service', 'etc/systemd/system/screen-terminal-control.service'),
    ('agent/screen-maintenance.service', 'etc/systemd/system/screen-maintenance.service'),
    ('agent/49-screen-agent.rules', 'etc/polkit-1/rules.d/49-screen-agent.rules'),
    ('agent/49-screen-network.rules', 'etc/polkit-1/rules.d/49-screen-network.rules'),
    ('agent/49-screen-time.rules', 'etc/polkit-1/rules.d/49-screen-time.rules'),
]
PAIRS += [('agent/' + name, 'etc/systemd/system/' + name) for name in
          ('screen-update.service', 'screen-update-recover.service', 'screen-update-check.service', 'screen-update-check.timer')]
PAIRS += [('agent/dist/screen-update-linux-amd64', 'usr/local/bin/screen-update'),
          ('agent/update-public-key', 'etc/screen-kiosk/update-public-key'),
          ('agent/VERSION', 'usr/local/share/screen-kiosk/version'),
          ('agent/49-screen-update.rules', 'etc/polkit-1/rules.d/49-screen-update.rules')]


def verify(source, root):
    version = (source / 'screen-version.txt').read_text().splitlines()[0]
    if (root / 'etc/screen-kiosk-version').read_text().splitlines()[0] != version:
        raise ValueError('ISO/source mismatch: screen version; rebuild final ISO before PXE')
    for local, installed in PAIRS:
        override = {'agent/dist/canteen-agent-linux-amd64': 'CANTEEN_AGENT_BINARY',
                    'agent/dist/screen-terminal-control-linux-amd64': 'SCREEN_TERMINAL_CONTROL_BINARY',
                    'agent/dist/screen-update-linux-amd64': 'SCREEN_UPDATE_BINARY'}.get(local)
        expected_path = Path(os.environ[override]) if override and os.environ.get(override) else source / local
        expected = expected_path.read_bytes()
        actual = (root / installed).read_bytes()
        if '/dist/' not in local:
            expected = expected.replace(b'\r\n', b'\n')
            actual = actual.replace(b'\r\n', b'\n')
        if actual != expected:
            raise ValueError(f'ISO/source mismatch: {installed}; rebuild final ISO before PXE')
    print(f'PXE_SOURCE_CHECK=PASS files={len(PAIRS)}')


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('source', type=Path)
    parser.add_argument('root', type=Path)
    args = parser.parse_args()
    verify(args.source, args.root)
