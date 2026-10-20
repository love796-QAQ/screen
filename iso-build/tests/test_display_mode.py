import importlib.machinery
import importlib.util
from pathlib import Path
import subprocess
import unittest
from unittest.mock import patch

loader = importlib.machinery.SourceFileLoader('display_mode', str(Path(__file__).parents[1] / 'assets/screen-display-mode'))
spec = importlib.util.spec_from_loader(loader.name, loader)
display = importlib.util.module_from_spec(spec)
loader.exec_module(display)


class DisplayModeTests(unittest.TestCase):
    def test_scale_only_uses_current_active_resolution(self):
        for resolution, expected in [('3840x2160', '2'), ('1920x1080', '1'), ('2560x1440', '1'), ('1280x720', '1')]:
            self.assertEqual(display.display_scale('HDMI-1 connected '+resolution+'+0+0\n   3840x2160 30.00\n'), expected)
        self.assertEqual(display.display_scale('DP-1 connected\n   3840x2160 60.00\n'), '1')
        self.assertEqual(display.display_scale('HDMI-1 connected 3840x2160+0+0\nDP-1 connected primary 1920x1080-1920+0\n'), '1')

    @patch.object(display.subprocess, 'run')
    def test_scale_query_never_changes_output_mode(self, run):
        from io import StringIO
        run.return_value = subprocess.CompletedProcess([], 0, 'HDMI-1 connected 3840x2160+0+0\n')
        with patch('sys.stdout', new_callable=StringIO) as output:
            self.assertEqual(display.main(scale_only=True), 0)
            self.assertEqual(output.getvalue(), '2\n')
        self.assertEqual(run.call_count, 1)

    def test_resolution_before_preferred_and_rate(self):
        modes = '''HDMI-1 connected primary 1920x1080+0+0
   4096x2160 60.00
   3840x2160 23.98 30.00
   2560x1440 144.00
   1920x1080 60.00*+ 120.00
   1280x720 240.00
'''
        self.assertEqual(display.select_modes(modes), [('HDMI-1', '3840x2160', '30.00')])

    def test_highest_rate_within_resolution_and_multiple_outputs(self):
        modes = '''DP-1 connected
   2560x1440 60.00*+ 144.00 119.88
HDMI-1 connected
   1920x1080 59.94* 60.00+
DP-2 disconnected
   3840x2160 120.00
'''
        self.assertEqual(display.select_modes(modes), [('DP-1', '2560x1440', '144.00'), ('HDMI-1', '1920x1080', '60.00')])

    def test_exclude_nonstandard_interlaced_and_missing_modes(self):
        self.assertEqual(display.select_modes('HDMI-1 connected\n   4096x2160 60.00\n   1920x1080i 60.00\n   1280x720 50.00+ 60.00*\n'), [('HDMI-1', '1280x720', '60.00')])
        self.assertEqual(display.select_modes('DP-1 connected\n   1024x768 60.00\n'), [])

    @patch.object(display.subprocess, 'run')
    def test_apply_exact_mode_and_rate(self, run):
        run.return_value = subprocess.CompletedProcess([], 0, 'DP-1 connected\n   3840x2160 30.00 60.00+\n')
        self.assertEqual(display.main(), 0)
        self.assertEqual(run.call_args_list[1].args[0], ['xrandr', '--output', 'DP-1', '--mode', '3840x2160', '--rate', '60.00'])

    @patch.object(display.subprocess, 'run', side_effect=subprocess.TimeoutExpired('xrandr', 10))
    def test_query_failure_is_bounded(self, run):
        self.assertEqual(display.main(), 1)


if __name__ == '__main__':
    unittest.main()
