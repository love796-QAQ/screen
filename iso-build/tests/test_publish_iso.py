import hashlib
import importlib.util
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('publish_iso', Path(__file__).parents[1] / 'publish-iso.py')
publisher = importlib.util.module_from_spec(spec)
spec.loader.exec_module(publisher)


class PublishISOTests(unittest.TestCase):
    def test_existing_directory_cannot_be_replaced_by_iso(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            source, target = self.fixture(root)
            target.unlink()
            target.mkdir()
            (target / 'important').write_text('keep')
            with self.assertRaisesRegex(ValueError, 'regular file'):
                publisher.publish(source, target)
            self.assertEqual((target / 'important').read_text(), 'keep')

    def fixture(self, root):
        staging = root / 'staging'
        staging.mkdir()
        source, target = staging / 'image.iso', root / 'release.iso'
        source.write_bytes(b'new verified image')
        Path(str(source) + '.sha256').write_text(hashlib.sha256(source.read_bytes()).hexdigest() + '  image.iso\n')
        target.write_bytes(b'previous image')
        Path(str(target) + '.sha256').write_text('previous checksum\n')
        return source, target

    def test_published_checksum_uses_final_filename(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            source, target = self.fixture(root)
            publisher.publish(source, target)
            self.assertEqual(target.read_bytes(), b'new verified image')
            result = subprocess.run(['sha256sum', '-c', target.name + '.sha256'], cwd=root,
                                    capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_checksum_publication_failure_restores_both_previous_files(self):
        with tempfile.TemporaryDirectory() as temp:
            source, target = self.fixture(Path(temp))
            original = Path.rename
            def rename(path, destination):
                if path.name == 'publish.sha256':
                    raise OSError('injected checksum publication failure')
                return original(path, destination)
            with patch.object(Path, 'rename', rename):
                with self.assertRaises(OSError):
                    publisher.publish(source, target)
            self.assertEqual(target.read_bytes(), b'previous image')
            self.assertEqual(Path(str(target) + '.sha256').read_text(), 'previous checksum\n')


if __name__ == '__main__':
    unittest.main()
