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
            wifi_choice=SimpleNamespace(get_active_id=lambda: 'office-uuid'),
            _is_wifi=lambda: wifi, method=SimpleNamespace(get_active_id=lambda:'auto'),
            fields={}, error=Mock(), destroy=Mock(),
            get_visible=lambda:True, set_sensitive=Mock(), parent_window=Mock())
        window.applied=lambda result,error:settings.NetworkConfigWindow.applied(window,result,error)
        return window

    def submit(self, window, result=None, error=None):
        with patch.object(settings, 'terminal_network_request', return_value=result, side_effect=error) as api, \
             patch.object(settings.threading, 'Thread') as thread, \
             patch.object(settings.GLib, 'idle_add', side_effect=lambda fn, *args: fn(*args)):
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
            if wifi:
                self.assertEqual(body['profile'], 'office-uuid')
                self.assertNotIn('password', body)
            window.destroy.assert_not_called()
            confirm.assert_called_once_with(window,operation)
            confirm.return_value.show_all.assert_called_once()

    def test_inactive_wireless_editor_saves_selected_profile_without_confirmation(self):
        window = self.window(True)
        with patch.object(settings, 'NetworkConfirmationWindow') as confirm, patch.object(settings, 'InfoWindow') as info:
            api = self.submit(window, result={'saved': True, 'pending': False})
        self.assertEqual(api.call_args.args[1]['profile'], 'office-uuid')
        confirm.assert_not_called()
        window.destroy.assert_called_once()
        info.assert_called_once_with(window.parent_window, 'Wi‑Fi 配置已保存', '下次连接所选网络时生效。')
        info.return_value.show_all.assert_called_once()

    def test_wireless_editor_without_saved_network_presaves_only_the_address(self):
        window = self.window(True)
        window.wifi_choice.get_active_id = lambda: 'draft'
        window.method.get_active_id = lambda: 'manual'
        window.fields = {name: SimpleNamespace(get_text=lambda text=text: text)
                         for name, text in {'address': '192.0.2.25', 'prefix': '24',
                                            'gateway': '192.0.2.1', 'dns': '1.1.1.1'}.items()}
        with patch.object(settings, 'NetworkConfirmationWindow') as confirm, patch.object(settings, 'InfoWindow') as info:
            api = self.submit(window, result={'saved': True, 'pending': False})
        self.assertEqual(api.call_args.args[1], {
            'device': 'wlan0', 'type': 'wifi', 'mode': 'static', 'saveOnly': True,
            'address': '192.0.2.25', 'prefix': 24, 'gateway': '192.0.2.1', 'dns': ['1.1.1.1'],
        })
        confirm.assert_not_called()
        info.assert_called_once_with(window.parent_window, 'Wi‑Fi 配置已保存', '下次连接新的 Wi‑Fi 时应用。')

    def test_native_wifi_connection_uses_presaved_static_address_confirmation(self):
        editor = SimpleNamespace(manual=False, secured=False, replace_password=False, ssid='Office', device='wlan0',
                                 profile_uuid=None, _closed=False, form=Mock(), show_status=Mock(), _connect_finished=Mock(),
                                 parent_window=SimpleNamespace(action_busy=False, set_action_busy=Mock(),
                                                               set_wifi_progress=Mock(), queue_wifi_progress=Mock()))
        operation = {'pending': True, 'confirmationRequired': True, 'token': 'token'}
        with patch.object(settings, 'terminal_network_request', return_value=operation) as api, \
             patch.object(settings.subprocess, 'run') as nmcli, \
             patch.object(settings.threading, 'Thread') as thread, \
             patch.object(settings.GLib, 'idle_add', side_effect=lambda fn, *args: fn(*args)):
            settings.PasswordEditor.connect_wifi(editor, None)
            thread.call_args.kwargs['target']()
        self.assertEqual(api.call_args.args[1]['ssid'], 'Office')
        editor.parent_window.set_wifi_progress.assert_called_once_with('正在连接…', None)
        nmcli.assert_not_called()
        editor._connect_finished.assert_called_once_with('', operation)

    def test_confirmation_failure_preserves_editor_and_success_closes(self):
        window=self.window(False)
        page=SimpleNamespace(_closed=False,busy=True,owner=window,status=Mock(),buttons=[],on_done=None)
        settings.NetworkConfirmationWindow.finished(page,'新网络尚未激活')
        window.destroy.assert_not_called()
        page.status.set_text.assert_called_once_with('新网络尚未激活')
        settings.NetworkConfirmationWindow.finished(page,'')
        window.destroy.assert_called_once()

if __name__=='__main__':unittest.main()
