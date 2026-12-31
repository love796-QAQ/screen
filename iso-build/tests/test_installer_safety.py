import importlib.util
from pathlib import Path
import subprocess
import tempfile
import unittest
import os
import shlex
import shutil
from unittest.mock import patch

BASE = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location('output_guard', BASE / 'check-output-path.py')
guard = importlib.util.module_from_spec(spec)
spec.loader.exec_module(guard)


class InstallerSafetyTests(unittest.TestCase):
    def test_manual_package_installs_clock_defaults_or_reports_missing_package(self):
        text = (BASE / 'manual-package.sh').read_text()
        for required in ('rootfs is missing systemd-timesyncd',
                         '/etc/systemd/timesyncd.conf', 'NTP=ntp.aliyun.com',
                         '/usr/share/zoneinfo/Asia/Shanghai', 'localhost.localdomain',
                         'verify-runtime.py'):
            self.assertIn(required, text)
        self.assertLess(text.index('rootfs is missing systemd-timesyncd'),
                        text.index('verify-runtime.py'))

    @unittest.skipUnless(shutil.which('sh'), 'requires POSIX sh')
    def test_installed_hosts_uses_target_hostname_and_keeps_custom_entries(self):
        text = (BASE / 'assets/kiosk-install').read_text()
        start = text.index('target_hostname=$(tr -d')
        block = text[start:text.index('\nroot_uuid=', start)]
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            (root / 'etc').mkdir()
            (root / 'etc/hostname').write_text('screen-floor-2\n')
            (root / 'etc/hosts').write_text(
                '127.0.0.1 localhost loopback-alias\n127.0.1.1 old-name localhost\n'
                '192.0.2.5 service.internal service\n::1 localhost ip6-localhost\n')
            result = subprocess.run(['sh', '-c', block.replace('/mnt', str(root)) + '\n'],
                                    capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            hosts = (root / 'etc/hosts').read_text()
            self.assertIn('127.0.1.1 screen-floor-2 localhost.localdomain localhost', hosts)
            self.assertIn('127.0.0.1 localhost loopback-alias', hosts)
            self.assertIn('192.0.2.5 service.internal service', hosts)
            self.assertIn('::1 localhost ip6-localhost', hosts)
            self.assertNotIn('old-name', hosts)

    def test_existing_system_inspection_errors_never_start_installation(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            mock = root / 'mock'
            mock.mkdir()
            writes = root / 'writes'
            installer = root / 'installer'
            for name, body in {'sleep': 'exit 0', 'locale': 'echo zh_CN.utf8'}.items():
                path = mock / name
                path.write_text('#!/bin/sh\n' + body + '\n')
                path.chmod(0o755)
            cmdline = root / 'cmdline'
            cmdline.write_text('boot=live')
            text = (BASE / 'assets/auto-install').read_text().replace(
                '/usr/local/bin/kiosk-install', str(installer)).replace('/proc/cmdline', str(cmdline))
            for status in (2, 126, 127):
                installer.write_text(f'''#!/bin/sh
if [ "${{1:-}}" = --check-installed ]; then exit {status}; fi
echo WIPED > '{writes}'
''')
                installer.chmod(0o755)
                result = subprocess.run(['sh', '-c', text], env={**os.environ, 'PATH': f'{mock}:/usr/bin:/bin'},
                                        capture_output=True, text=True, timeout=5)
                self.assertEqual(result.returncode, 1, result.stdout)
                self.assertIn('Installation stopped', result.stdout)
                self.assertFalse(writes.exists())

    def test_unmountable_ext4_and_failed_inspection_unmount_are_errors(self):
        text = (BASE / 'assets/kiosk-install').read_text()
        start = text.index('if [ "${1:-}" = --check-installed ]')
        block = text[start:text.index('\n# Keep the installer', start)]
        for filesystem, mount_status, unmount_status, expected in (
                ('ext4', 1, 0, 2), ('ntfs', 1, 0, 1), ('ext4', 0, 1, 2)):
            script = ('''set -e
set -- --check-installed
findmnt() { echo /dev/sr0; }
lsblk() { case "$*" in *PKNAME*) echo '';; *) echo 'vda disk 0';; esac; }
'''
                + f'mount() {{ return {mount_status}; }}\numount() {{ return {unmount_status}; }}\n'
                + f'blkid() {{ echo {filesystem}; }}\n' + block)
            result = subprocess.run(['sh', '-c', script], capture_output=True, text=True)
            self.assertEqual(result.returncode, expected, result.stdout + result.stderr)

    def test_only_exact_force_argument_can_bypass_reinstall_protection(self):
        text = (BASE / 'assets/auto-install').read_text()
        start = text.index('force_install=0')
        block = text[start:text.index('\n# Storage', start)]
        with tempfile.TemporaryDirectory() as temp:
            cmdline = Path(temp) / 'cmdline'
            for value, expected in (('boot=live kiosk.force=1', '1'),
                                    ('kiosk.force=1 boot=live', '1'),
                                    ('boot=live kiosk.force=10', '0'),
                                    ('boot=live other=kiosk.force=1', '0'),
                                    ('boot=live kiosk.force=0', '0')):
                cmdline.write_text(value)
                result = subprocess.run(['sh', '-c', block.replace('/proc/cmdline', str(cmdline))
                                         + '\necho "$force_install"'], capture_output=True, text=True)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(result.stdout.strip(), expected, value)

    def test_flush_or_unmount_failure_cannot_report_installation_complete(self):
        text = (BASE / 'assets/kiosk-install').read_text()
        start = text.index('sync >>')
        block = text[start:text.index("\necho ''", start)]
        for sync_status, mount_status in ((1, 0), (0, 1)):
            script = ('set -e\ninstall_log=/dev/null\nfail() { echo STOPPED; exit 23; }\n'
                      + f'sync() {{ return {sync_status}; }}\numount() {{ return {mount_status}; }}\n'
                      + block + '\necho FALSE_COMPLETE\n')
            result = subprocess.run(['sh', '-c', script], capture_output=True, text=True)
            self.assertEqual(result.returncode, 23)
            self.assertNotIn('FALSE_COMPLETE', result.stdout)

    def test_pxe_grub_url_is_one_literal_argument(self):
        script = (BASE.parent / 'pxe-build/build-pxe.sh').read_text()
        block = script[script.index('grub_url='):script.index('cat > "$out/boot.ipxe"')]
        with tempfile.TemporaryDirectory() as out:
            for url in ('', 'https://example.org/view?a=1&b=2',
                        "https://example.org/chef's-menu?q=%22$name%22&path=a%5Cb%60"):
                with self.subTest(url=url):
                    env = dict(os.environ, url=url, out=out, screen_version='v1.1.9')
                    subprocess.run(['sh', '-ec', block], env=env, check=True)
                    config = (Path(out) / 'grub.cfg').read_text()
                    line = next(s for s in config.splitlines() if s.strip().startswith('linux '))
                    arg = line.split('filesystem.squashfs ', 1)[1]
                    self.assertEqual(arg, '"kiosk.url=' + url.replace('\\', '\\\\')
                                     .replace('"', '\\"').replace('$', '\\$') + '"')
                    self.assertEqual(shlex.split(arg.replace('\\$', '$')), ['kiosk.url=' + url])

    def test_boot_scripts_reject_raw_delimiters_before_staging(self):
        with tempfile.TemporaryDirectory() as temp:
            offline = Path(temp) / 'repack-url.sh'
            shutil.copyfile(BASE.parent / 'offline-kit/repack-url.sh', offline)
            for char in ('"', '\\', '`'):
                url = 'https://example.org/show?a=1&b=' + char
                for args in ([str(offline), url], [str(BASE.parent / 'pxe-build/build-pxe.sh'),
                                                  'missing.iso', url, temp + '/out']):
                    result = subprocess.run(['sh', *args], capture_output=True, text=True)
                    self.assertEqual(result.returncode, 2, result.stderr)
                    self.assertIn('%22', result.stderr)

    def test_invalid_iso_does_not_delete_previous_pxe_output(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            pxe = root / 'repo/pxe-build'
            pxe.mkdir(parents=True)
            tools = root / 'repo/iso-build'
            tools.mkdir()
            (pxe / 'build-pxe.sh').write_text((BASE.parent / 'pxe-build/build-pxe.sh').read_text())
            (tools / 'check-output-path.py').write_text((BASE / 'check-output-path.py').read_text())
            (tools / 'assets').mkdir()
            (tools / 'assets/screen-validate-url').write_text((BASE / 'assets/screen-validate-url').read_text())
            out = root / 'out'
            out.mkdir()
            (out / 'vmlinuz').write_bytes(b'previous validated kernel')
            iso = root / 'bad.iso'
            iso.write_bytes(b'not an ISO')
            result = subprocess.run(['sh', str(pxe / 'build-pxe.sh'), str(iso), '', str(out)],
                                    env={**os.environ, 'TMPDIR': str(root)},
                                    capture_output=True, text=True, timeout=10)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual((out / 'vmlinuz').read_bytes(), b'previous validated kernel')

    def test_kernel_initrd_and_modules_must_have_the_same_version(self):
        text = (BASE / 'manual-package.sh').read_text()
        block = text[text.index('kernel=$(find'):text.index('mksquashfs "$ROOTFS"')]
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            (root / 'boot').mkdir()
            for name in ('vmlinuz-6.12.9', 'vmlinuz-6.12.10', 'initrd.img-6.12.9'):
                (root / 'boot' / name).write_bytes(b'test')
            command = f"set -e\nROOTFS='{root}'\n" + block + '\necho "MATCH=$kernel_version"\n'
            result = subprocess.run(['sh', '-c', command], capture_output=True, text=True)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('missing matching initrd', result.stderr)
            (root / 'boot/initrd.img-6.12.10').write_bytes(b'test')
            result = subprocess.run(['sh', '-c', command], capture_output=True, text=True)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('modules are missing', result.stderr)
            (root / 'usr/lib/modules/6.12.10').mkdir(parents=True)
            result = subprocess.run(['sh', '-c', command], capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertIn('MATCH=6.12.10', result.stdout)

    def test_missing_or_invalid_payload_is_rejected_before_disk_write(self):
        text = (BASE / 'assets/kiosk-install').read_text()
        function = text[text.index('preflight() {'):text.index('\n}\n', text.index('preflight() {')) + 3]
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            image = root / 'image'
            image.write_bytes(b'broken')
            for path, commands in ((root / 'missing', ''), (image, 'command() { return 1; }'),
                                   (image, 'command() { return 0; }\nunsquashfs() { return 1; }')):
                script = ('set -e\ninstall_log=/dev/null\nfail() { echo STOPPED; exit 23; }\n'
                          + commands + '\n' + function
                          + f"\npreflight '{path}' '{root}'\necho DISK_WRITE\n")
                result = subprocess.run(['sh', '-c', script], capture_output=True, text=True)
                self.assertEqual(result.returncode, 23, result.stdout + result.stderr)
                self.assertNotIn('DISK_WRITE', result.stdout)

    def test_publish_copy_failure_preserves_old_release(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            old, new = root / 'out', root / 'new'
            old.mkdir(); new.mkdir()
            (old / 'vmlinuz').write_bytes(b'old')
            (new / 'vmlinuz').write_bytes(b'new')
            with patch.object(guard.shutil, 'copytree', side_effect=OSError('disk full')):
                with self.assertRaises(OSError):
                    guard.publish(new, old, 'pxe', [root / 'input.iso'])
            self.assertEqual((old / 'vmlinuz').read_bytes(), b'old')
            guard.publish(new, old, 'pxe', [root / 'input.iso'])
            self.assertEqual((old / 'vmlinuz').read_bytes(), b'new')

    def test_publish_rename_failure_rolls_back_old_release(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            old, new = root / 'out', root / 'new'
            old.mkdir(); new.mkdir()
            (old / 'vmlinuz').write_bytes(b'old')
            (new / 'vmlinuz').write_bytes(b'new')
            original = Path.rename
            def rename(path, destination):
                if path.name.startswith('.screen-publish-'):
                    raise OSError('injected publish failure')
                return original(path, destination)
            with patch.object(Path, 'rename', rename):
                with self.assertRaises(OSError):
                    guard.publish(new, old, 'pxe', [root / 'input.iso'])
            self.assertEqual((old / 'vmlinuz').read_bytes(), b'old')

    def test_output_guard_rejects_root_ancestors_and_unrelated_files(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            source = root / 'source.iso'
            source.touch()
            for candidate in ('/', root, source):
                with self.assertRaises(ValueError):
                    guard.check(candidate, 'pxe', [source])
            out = root / 'out'
            out.mkdir()
            (out / 'important.txt').touch()
            with self.assertRaisesRegex(ValueError, 'unrelated'):
                guard.check(out, 'pxe', [source])
            (out / 'important.txt').unlink()
            (out / 'vmlinuz').touch()
            self.assertEqual(guard.check(out, 'pxe', [source]), out)
            link = root / 'link'
            link.symlink_to(out)
            with self.assertRaisesRegex(ValueError, 'symlink'):
                guard.check(link, 'pxe', [source])

    def test_critical_cleanup_failure_cannot_report_success(self):
        text = (BASE / 'assets/kiosk-install').read_text()
        for start in ('chroot /mnt env DEBIAN_FRONTEND',
                      'chroot /mnt update-initramfs',
                      'chroot /mnt ssh-keygen'):
            command = next(line for line in text.splitlines() if line.startswith(start))
            result = subprocess.run(['sh', '-c',
                'install_log=/dev/null\nchroot() { return 1; }\n'
                'fail() { echo STOPPED; exit 23; }\n' + command + '\necho FALSE_SUCCESS\n'],
                capture_output=True, text=True)
            self.assertEqual(result.returncode, 23, result.stdout + result.stderr)
            self.assertIn('STOPPED', result.stdout)
            self.assertNotIn('FALSE_SUCCESS', result.stdout)

    def test_late_disk_detection_and_failed_reboot_never_start_install(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            mock = root / 'mock'
            mock.mkdir()
            count, writes = root / 'count', root / 'writes'
            installer = root / 'installer'
            installer.write_text(f'''#!/bin/sh
if [ "${{1:-}}" = --check-installed ]; then
  n=$(cat '{count}' 2>/dev/null || echo 0)
  n=$((n+1)); echo "$n" > '{count}'
  [ "$n" -ge 2 ]; exit $?
fi
echo WIPED > '{writes}'
''')
            installer.chmod(0o755)
            for name, body in {'sleep': 'exit 0', 'systemctl': 'exit 1',
                               'locale': 'echo zh_CN.utf8'}.items():
                path = mock / name
                path.write_text('#!/bin/sh\n' + body + '\n')
                path.chmod(0o755)
            cmdline = root / 'cmdline'
            cmdline.write_text('boot=live')
            text = (BASE / 'assets/auto-install').read_text().replace(
                '/usr/local/bin/kiosk-install', str(installer)).replace('/proc/cmdline', str(cmdline))
            import os
            result = subprocess.run(['sh', '-c', text], env={**os.environ, 'PATH': f'{mock}:/usr/bin:/bin'},
                                    capture_output=True, text=True, timeout=5)
            self.assertEqual(result.returncode, 1)
            self.assertEqual(count.read_text().strip(), '2')
            self.assertFalse(writes.exists())


if __name__ == '__main__':
    unittest.main()
