"""Network API and confirmation coverage; never changes host networking."""
import importlib.util
from pathlib import Path
import unittest
from types import SimpleNamespace
from unittest.mock import Mock, patch

spec = importlib.util.spec_from_file_location('screen_settings', Path(__file__).resolve().parents[1] / 'assets/screen-settings-gtk.py')
settings = importlib.util.module_from_spec(spec)
spec.loader.exec_module(settings)

class NetworkConfigActivationTests(unittest.TestCase):
    def window(self, wifi):
        window = SimpleNamespace(connection='profile', device='wlan0' if wifi else 'eth0',
            _is_wifi=lambda: wifi, method=SimpleNamespace(get_active_id=lambda:'auto'),
            fields={}, error=SimpleNamespace(set_text=Mock()), destroy=Mock(),
            get_visible=lambda:True, set_sensitive=Mock())
        window.applied=lambda result,error:settings.NetworkConfigWindow.applied(window,result,error)
        return window

    def submit(self, window, result=None, error=None):
        with patch.object(settings.subprocess,'run',return_value=SimpleNamespace(stdout='Office\n')), patch.object(settings,'terminal_network_request',return_value=result,side_effect=error) as api, patch.object(settings.threading,'Thread') as thread, patch.object(settings.GLib,'idle_add',side_effect=lambda fn,*args:fn(*args)):
            settings.NetworkConfigWindow.save(window,None)
            thread.call_args.kwargs['target']()
        return api

    def test_request_failure_keeps_both_editors_open(self):
        for wifi in (False,True):
            window=self.window(wifi)
            self.submit(window,error=RuntimeError('网络参数无效'))
            window.destroy.assert_not_called()
            window.set_sensitive.assert_called_with(True)
            window.error.set_text.assert_called_with('网络参数无效')

    def test_accepted_request_requires_confirmation_before_closing(self):
        for wifi in (False,True):
            window=self.window(wifi);operation={'token':'token','expiresInSeconds':60}
            with patch.object(settings,'NetworkConfirmationWindow') as confirm:
                api=self.submit(window,result=operation)
            body=api.call_args.args[1]
            self.assertEqual(body['type'],'wifi' if wifi else 'ethernet')
            self.assertEqual(body['mode'],'dhcp')
            self.assertEqual(body['device'],window.device)
            window.destroy.assert_not_called()
            confirm.assert_called_once_with(window,operation)
            confirm.return_value.show_all.assert_called_once()

    def test_confirmation_failure_preserves_editor_and_success_closes(self):
        window=self.window(False)
        page=SimpleNamespace(_closed=False,busy=True,owner=window,status=Mock(),buttons=[])
        settings.NetworkConfirmationWindow.finished(page,'新网络尚未激活')
        window.destroy.assert_not_called()
        page.status.set_text.assert_called_once_with('新网络尚未激活')
        settings.NetworkConfirmationWindow.finished(page,'')
        window.destroy.assert_called_once()

if __name__=='__main__':unittest.main()
