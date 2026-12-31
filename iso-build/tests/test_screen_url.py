from importlib.machinery import SourceFileLoader
import importlib.util
from pathlib import Path
import unittest

path = Path(__file__).parents[1] / 'assets/screen-validate-url'
loader = SourceFileLoader('screen_url', str(path))
spec = importlib.util.spec_from_loader(loader.name, loader)
validator = importlib.util.module_from_spec(spec)
loader.exec_module(validator)


class ScreenURLTests(unittest.TestCase):
    def test_boot_encoding_does_not_change_existing_kiosk_settings(self):
        for char, encoded in (('"', '%22'), ('\\', '%5C'), ('`', '%60')):
            url = 'https://example.org/show?a=1&b=' + char
            self.assertTrue(validator.valid_url(url))
            self.assertFalse(validator.valid_url(url, boot=True))
            self.assertTrue(validator.valid_url(url.replace(char, encoded), boot=True))
        self.assertTrue(validator.valid_url('', boot=True))

    def test_empty_first_run_and_valid_addresses(self):
        for value in ('', 'http://192.168.1.90/', 'https://example.org/a?x=1&y=2',
                      'http://localhost:8080/', 'http://[::1]:80/'):
            self.assertTrue(validator.valid_url(value), value)

    def test_invalid_host_port_and_control_characters(self):
        for value in ('http://', 'https://', 'http:///path', 'http://host:bad/',
                      'http://host:99999/', 'http://host/a\nboot', 'https://a b/',
                      'file:///tmp/file', 'http://[broken/'):
            self.assertFalse(validator.valid_url(value), value)


if __name__ == '__main__':
    unittest.main()
