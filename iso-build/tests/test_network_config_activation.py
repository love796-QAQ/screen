"""Mocked NetworkManager activation coverage; does not touch host networking."""
import importlib.util
from pathlib import Path
import unittest
from types import SimpleNamespace
from unittest.mock import Mock, patch


spec = importlib.util.spec_from_file_location(
    "screen_settings", Path(__file__).resolve().parents[1] / "assets/screen-settings-gtk.py")
settings = importlib.util.module_from_spec(spec)
spec.loader.exec_module(settings)


class NetworkConfigActivationTests(unittest.TestCase):
    def window(self, connection):
        return SimpleNamespace(
            connection=connection,
            method=SimpleNamespace(get_active_id=lambda: "auto"),
            fields={}, error=SimpleNamespace(set_text=Mock()), destroy=Mock())

    def result(self, code=0):
        return SimpleNamespace(returncode=code, stdout="", stderr="")

    def test_modify_failure_keeps_both_network_editors_open(self):
        for connection in ("wired-profile", "wifi-profile"):
            with self.subTest(connection=connection), patch.object(settings.subprocess, "run", return_value=self.result(1)) as run:
                window = self.window(connection)
                settings.NetworkConfigWindow.save(window, None)
                window.destroy.assert_not_called()
                window.error.set_text.assert_called_once_with("保存失败，请检查 IP、掩码、网关和 DNS 格式")
                self.assertEqual(run.call_count, 1)

    def test_activation_failure_keeps_both_network_editors_open(self):
        for connection in ("wired-profile", "wifi-profile"):
            with self.subTest(connection=connection), patch.object(settings.subprocess, "run", side_effect=[self.result(), self.result(1)]) as run:
                window = self.window(connection)
                settings.NetworkConfigWindow.save(window, None)
                window.destroy.assert_not_called()
                window.error.set_text.assert_called_once_with("网络参数已保存，但连接未能启用；请检查网络设置后重试")
                self.assertEqual(run.call_args_list[-1].args[0], ["nmcli", "connection", "up", connection])

    def test_successful_activation_closes_both_network_editors(self):
        for connection in ("wired-profile", "wifi-profile"):
            with self.subTest(connection=connection), patch.object(settings.subprocess, "run", side_effect=[self.result(), self.result()]):
                window = self.window(connection)
                settings.NetworkConfigWindow.save(window, None)
                window.destroy.assert_called_once_with()
                window.error.set_text.assert_not_called()


if __name__ == "__main__":
    unittest.main()
