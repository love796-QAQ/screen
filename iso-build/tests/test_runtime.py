import importlib.util
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('runtime', Path(__file__).parents[1] / 'verify-runtime.py')
runtime = importlib.util.module_from_spec(spec)
spec.loader.exec_module(runtime)


class RuntimeTests(unittest.TestCase):
    def fixture(self, root):
        (root / 'var/lib/dpkg').mkdir(parents=True)
        (root / 'var/lib/dpkg/status').write_text(
            'Package: systemd-timesyncd\nStatus: install ok installed\n\n')
        enabled = root / 'etc/systemd/system/sysinit.target.wants'
        enabled.mkdir(parents=True)
        (enabled / 'systemd-timesyncd.service').write_text('enabled')
        (root / 'etc/systemd').mkdir(parents=True, exist_ok=True)
        (root / 'etc/systemd/timesyncd.conf').write_text('[Time]\nNTP=ntp.aliyun.com\n')
        (root / 'usr/share/zoneinfo').mkdir(parents=True)
        (root / 'usr/share/zoneinfo/Asia').mkdir()
        (root / 'usr/share/zoneinfo/Asia/Shanghai').write_bytes(b'TZif')
        (root / 'etc/localtime').write_text('timezone link')
        (root / 'etc/timezone').write_text('Asia/Shanghai\n')
        (root / 'etc/adjtime').write_text('0.0 0 0\n0\nUTC\n')
        (root / 'etc').mkdir(exist_ok=True)
        (root / 'etc/hostname').write_text('kiosk\n')
        (root / 'etc/hosts').write_text(
            '127.0.0.1 localhost\n127.0.1.1 kiosk localhost.localdomain localhost\n'
            '::1 localhost ip6-localhost\n')
        policy = root / 'etc/polkit-1/rules.d'
        policy.mkdir(parents=True)
        (policy / '49-screen-time.rules').write_text(
            (Path(__file__).parents[2] / 'agent/49-screen-time.rules').read_text())
        (root / 'usr/local/bin').mkdir(parents=True)
        (root / 'usr/local/lib').mkdir(parents=True)
        helper = root / 'usr/local/lib/screen-maintenance.py'
        helper.write_text('#!/usr/bin/python3\npass\n')
        helper.chmod(0o755)
        (root / 'usr/bin').mkdir(parents=True)
        for name in ('sh', 'python3', 'env'):
            (root / 'usr/bin' / name).touch()
        (root / 'etc/systemd/system').mkdir(parents=True, exist_ok=True)
        for name in runtime.REQUIRED_UNITS:
            (root / 'etc/systemd/system' / name).write_text('[Service]\nExecStart=' + runtime.UNIT_COMMANDS[name] + '\n')
        for name in runtime.REQUIRED_SCRIPTS:
            path = root / 'usr/local/bin' / name
            path.write_bytes(b'#!/bin/sh\necho installer\n')
            path.chmod(0o755)
        for name in ('canteen-agent', 'screen-terminal-control', 'screen-update'):
            path = root / 'usr/local/bin' / name
            path.write_bytes(b'\x7fELF\x02\x01' + bytes(12) + b'\x3e\x00')
            path.chmod(0o755)

        (root / 'etc/screen-kiosk').mkdir(parents=True)
        (root / 'etc/screen-kiosk/update-public-key').write_text('QttereC7zKSgb78/9wC4iltPOzWmUVXHLo5+Ii/9I3w=\n')
        (root / 'usr/local/share/screen-kiosk').mkdir(parents=True)
        (root / 'usr/local/share/screen-kiosk/version').write_text('1.1.1\n')
        (root / 'etc/systemd/system/screen-update-check.timer').write_text('[Timer]\nOnCalendar=daily\n')
        (policy / '49-screen-update.rules').write_text('polkit.addRule(function(a,s) {});\n')

    def verify(self, root, normalize=False):
        original_is_symlink = Path.is_symlink
        original_readlink = Path.readlink

        def is_symlink(path):
            return ((path.name in ('systemd-timesyncd.service', 'localtime') and path.exists())
                    or original_is_symlink(path))

        def readlink(path):
            if path.name == 'systemd-timesyncd.service':
                return Path('/lib/systemd/system/systemd-timesyncd.service')
            if path.name == 'localtime':
                return Path('/usr/share/zoneinfo/Asia/Shanghai')
            return original_readlink(path)

        with patch.object(Path, 'is_symlink', is_symlink), patch.object(Path, 'readlink', readlink):
            runtime.verify(root, normalize)

    def verify_defaults(self, root):
        original_is_symlink = Path.is_symlink
        original_readlink = Path.readlink

        def is_symlink(path):
            return ((path.name in ('systemd-timesyncd.service', 'localtime') and path.exists())
                    or original_is_symlink(path))

        def readlink(path):
            if path.name == 'systemd-timesyncd.service':
                return Path('/lib/systemd/system/systemd-timesyncd.service')
            if path.name == 'localtime':
                return Path('/usr/share/zoneinfo/Asia/Shanghai')
            return original_readlink(path)

        with patch.object(Path, 'is_symlink', is_symlink), patch.object(Path, 'readlink', readlink):
            runtime.verify_image_defaults(root)

    def test_missing_required_script_service_and_env_interpreter_are_rejected(self):
        for missing in ('usr/local/bin/screen-kiosk-session',
                        'etc/systemd/system/screen-kiosk.service', 'usr/bin/python3'):
            with tempfile.TemporaryDirectory() as temp:
                root = Path(temp)
                self.fixture(root)
                (root / 'usr/local/bin/screen-settings-gtk.py').write_text('#!/usr/bin/env python3\npass\n')
                (root / missing).unlink()
                with self.assertRaises(ValueError):
                    self.verify(root)

    def test_empty_or_wrong_service_command_is_rejected(self):
        for name in runtime.REQUIRED_UNITS:
            for content in ('', '[Service]\nExecStart=/wrong/command\n'):
                with tempfile.TemporaryDirectory() as temp:
                    root = Path(temp)
                    self.fixture(root)
                    (root / 'etc/systemd/system' / name).write_text(content)
                    with self.assertRaisesRegex(ValueError, 'service command'):
                        self.verify(root)

    def test_repeated_environment_is_valid_but_duplicate_execstart_is_not(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            self.fixture(root)
            path = root / 'etc/systemd/system/screen-kiosk.service'
            path.write_text(path.read_text() + 'Environment=DISPLAY=:0\nEnvironment=LANG=C.UTF-8\n')
            self.verify(root)
            path.write_text(path.read_text() + 'ExecStart=' + runtime.UNIT_COMMANDS[path.name] + '\n')
            with self.assertRaisesRegex(ValueError, 'service command'):
                self.verify(root)

    def test_windows_script_cannot_be_released_until_normalized(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            self.fixture(root)
            for name in ('auto-install', 'kiosk-install'):
                path = root / 'usr/local/bin' / name
                path.write_bytes(b'#!/bin/sh\r\necho installer\r\n')
                path.chmod(0o755)
            with self.assertRaisesRegex(ValueError, 'CR in executable shebang'):
                self.verify(root)
            self.verify(root, normalize=True)
            self.verify(root)
            path.chmod(0o644)
            with self.assertRaisesRegex(ValueError, 'not executable'):
                self.verify(root)

    def test_image_defaults_require_enabled_china_time_sync_and_hosts(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            self.fixture(root)
            self.verify_defaults(root)
        corruptions = (
            ('var/lib/dpkg/status', 'Package: unrelated\nStatus: install ok installed\n\n'),
            ('etc/systemd/timesyncd.conf', '[Time]\nNTP=pool.ntp.org\n'),
            ('etc/timezone', 'UTC\n'),
            ('etc/adjtime', '0.0 0 0\n0\nLOCAL\n'),
            ('etc/hosts', '127.0.0.1 localhost\n'),
            ('etc/hostname', 'screen-2\n'),
        )
        for path, content in corruptions:
            with self.subTest(path=path), tempfile.TemporaryDirectory() as temp:
                root = Path(temp)
                self.fixture(root)
                (root / path).write_text(content)
                with self.assertRaises(ValueError):
                    self.verify_defaults(root)
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            self.fixture(root)
            (root / 'etc/systemd/system/sysinit.target.wants/systemd-timesyncd.service').unlink()
            with self.assertRaisesRegex(ValueError, 'not enabled'):
                self.verify_defaults(root)


if __name__ == '__main__':
    unittest.main()
