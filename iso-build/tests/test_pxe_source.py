import importlib.util
from pathlib import Path
import tempfile
import unittest

spec = importlib.util.spec_from_file_location('pxe_source', Path(__file__).parents[1] / 'verify-pxe-source.py')
check = importlib.util.module_from_spec(spec)
spec.loader.exec_module(check)


class PXESourceTests(unittest.TestCase):
    def test_old_iso_cannot_be_mixed_with_new_source(self):
        with tempfile.TemporaryDirectory() as temp:
            source, image = Path(temp) / 'source', Path(temp) / 'image'
            source.mkdir(); (image / 'etc').mkdir(parents=True)
            (source / 'screen-version.txt').write_text('v1.0.0\n')
            (image / 'etc/screen-kiosk-version').write_text('v1.0.0\nagent=1.0.0\n')
            for local, installed in check.PAIRS:
                src, dst = source / local, image / installed
                src.parent.mkdir(parents=True, exist_ok=True)
                dst.parent.mkdir(parents=True, exist_ok=True)
                src.write_bytes(b'current\r\n')
                dst.write_bytes(b'current\r\n' if '/dist/' in local else b'current\n')
            check.verify(source, image)
            (image / 'usr/local/bin/auto-install').write_bytes(b'old')
            with self.assertRaisesRegex(ValueError, 'ISO/source mismatch'):
                check.verify(source, image)

    def test_version_bump_requires_a_matching_iso(self):
        with tempfile.TemporaryDirectory() as temp:
            source, image = Path(temp) / 'source', Path(temp) / 'image'
            source.mkdir(); (image / 'etc').mkdir(parents=True)
            (source / 'screen-version.txt').write_text('v1.0.1\n')
            (image / 'etc/screen-kiosk-version').write_text('v1.0.0\n')
            with self.assertRaisesRegex(ValueError, 'screen version'):
                check.verify(source, image)


if __name__ == '__main__':
    unittest.main()
