import os
from pathlib import Path
import subprocess
import tempfile
import textwrap
import unittest

ASSETS = Path(__file__).resolve().parents[1] / 'assets'

class SettingsScalingTests(unittest.TestCase):
    def test_launcher_uses_shared_rule_and_resets_font_compensation(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            helper = root / 'display-scale'
            helper.write_text('#!/bin/sh\nprintf "%s\\n" "$TEST_SCALE"\n')
            helper.chmod(0o755)
            (root/'python3').write_text('#!/bin/sh\nprintf "%s %s" "$GDK_SCALE" "$GDK_DPI_SCALE" > "$RESULT"\n')
            (root/'python3').chmod(0o755)
            launcher = root/'settings'
            launcher.write_text((ASSETS/'screen-settings').read_text().replace('/usr/local/bin/screen-display-mode', str(helper)))
            env = dict(os.environ, PATH=str(root), GDK_SCALE='3', GDK_DPI_SCALE='.5', RESULT=str(root/'result'))
            for scale, expected in [('2','2 1'), ('1','1 1'), ('bad','1 1')]:
                subprocess.run(['/bin/sh',str(launcher)], env=dict(env, TEST_SCALE=scale),check=True)
                self.assertEqual((root/'result').read_text(), expected)

    def test_4k_scaled_window_shape_and_input_shield_cover_physical_pixels(self):
        script = textwrap.dedent(r"""
            import importlib.util,sys,re,subprocess
            spec=importlib.util.spec_from_file_location('settings',sys.argv[1]);m=importlib.util.module_from_spec(spec);spec.loader.exec_module(m)
            w=m.Settings();w.show_all()
            while m.Gtk.events_pending():m.Gtk.main_iteration()
            try:
                assert w.get_scale_factor()==2
                assert m._INPUT_SHIELD.ensure()
                xid=m.GdkX11.X11Window.get_xid(w.get_window())
                def info(xid):return subprocess.check_output(['xwininfo','-shape','-id',str(xid)],text=True)
                window=info(xid);shield=info(m._INPUT_SHIELD.window)
                def value(text,name):return int(re.search(name+r':\s*(-?\d+)',text).group(1))
                width,height=value(window,'Width'),value(window,'Height')
                x,y=value(window,'Absolute upper-left X'),value(window,'Absolute upper-left Y')
                assert width>1000 and height>800,(width,height)
                assert 0<=x and x+width<=3840 and 0<=y and y+height<=2160,(x,y,width,height)
                assert abs(x+width/2-1920)<8 and abs(y+height/2-1080)<8,(x,y,width,height)
                assert value(shield,'Width')==3840 and value(shield,'Height')==2160,shield
                shape=re.search(r'Window shape extents:\s*(\d+)x(\d+)\+28\+28',window)
                assert shape and tuple(map(int,shape.groups()))==(width-56,height-56),window
            finally:
                m._INPUT_SHIELD.close();w.destroy()
        """)
        env=dict(os.environ,GDK_BACKEND='x11',GDK_SCALE='2',GDK_DPI_SCALE='1')
        result=subprocess.run(['xvfb-run','-a','-s','-screen 0 3840x2160x24','python3','-c',script,str(ASSETS/'screen-settings-gtk.py')],env=env,capture_output=True,text=True,timeout=20)
        self.assertEqual(result.returncode,0,result.stdout+result.stderr)

if __name__=='__main__':unittest.main()
