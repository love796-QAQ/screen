import importlib.util
from pathlib import Path
import tempfile
import unittest

spec = importlib.util.spec_from_file_location('runtime', Path(__file__).parents[1] / 'verify-runtime.py')
runtime = importlib.util.module_from_spec(spec)
spec.loader.exec_module(runtime)


class RuntimeTests(unittest.TestCase):
    def fixture(self, root):
        (root / 'usr/local/bin').mkdir(parents=True)
        (root / 'usr/local/lib').mkdir(parents=True)
        helper = root / 'usr/local/lib/screen-maintenance.py'
        helper.write_text('#!/usr/bin/python3\npass\n')
        helper.chmod(0o755)
        (root / 'usr/bin').mkdir(parents=True)
        for name in ('sh', 'python3', 'env'):
            (root / 'usr/bin' / name).touch()
        (root / 'etc/systemd/system').mkdir(parents=True)
        for name in runtime.REQUIRED_UNITS:
            (root / 'etc/systemd/system' / name).write_text('[Service]\nExecStart=' + runtime.UNIT_COMMANDS[name] + '\n')
        for name in runtime.REQUIRED_SCRIPTS:
            path = root / 'usr/local/bin' / name
            path.write_bytes(b'#!/bin/sh\necho installer\n')
            path.chmod(0o755)
        for name in ('canteen-agent', 'screen-terminal-control'):
            path = root / 'usr/local/bin' / name
            path.write_bytes(b'\x7fELF\x02\x01' + bytes(12) + b'\x3e\x00')
            path.chmod(0o755)

    def test_missing_required_script_service_and_env_interpreter_are_rejected(self):
        for missing in ('usr/local/bin/screen-kiosk-session',
                        'etc/systemd/system/screen-kiosk.service', 'usr/bin/python3'):
            with tempfile.TemporaryDirectory() as temp:
                root = Path(temp)
                self.fixture(root)
                (root / 'usr/local/bin/screen-settings-gtk.py').write_text('#!/usr/bin/env python3\npass\n')
                (root / missing).unlink()
                with self.assertRaises(ValueError):
                    runtime.verify(root)

    def test_empty_or_wrong_service_command_is_rejected(self):
        for name in runtime.REQUIRED_UNITS:
            for content in ('', '[Service]\nExecStart=/wrong/command\n'):
                with tempfile.TemporaryDirectory() as temp:
                    root = Path(temp)
                    self.fixture(root)
                    (root / 'etc/systemd/system' / name).write_text(content)
                    with self.assertRaisesRegex(ValueError, 'service command'):
                        runtime.verify(root)

    def test_repeated_environment_is_valid_but_duplicate_execstart_is_not(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            self.fixture(root)
            path = root / 'etc/systemd/system/screen-kiosk.service'
            path.write_text(path.read_text() + 'Environment=DISPLAY=:0\nEnvironment=LANG=C.UTF-8\n')
            runtime.verify(root)
            path.write_text(path.read_text() + 'ExecStart=' + runtime.UNIT_COMMANDS[path.name] + '\n')
            with self.assertRaisesRegex(ValueError, 'service command'):
                runtime.verify(root)

    def test_windows_script_cannot_be_released_until_normalized(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            self.fixture(root)
            for name in ('auto-install', 'kiosk-install'):
                path = root / 'usr/local/bin' / name
                path.write_bytes(b'#!/bin/sh\r\necho installer\r\n')
                path.chmod(0o755)
            with self.assertRaisesRegex(ValueError, 'CR in executable shebang'):
                runtime.verify(root)
            runtime.verify(root, normalize=True)
            runtime.verify(root)
            path.chmod(0o644)
            with self.assertRaisesRegex(ValueError, 'not executable'):
                runtime.verify(root)


if __name__ == '__main__':
    unittest.main()
