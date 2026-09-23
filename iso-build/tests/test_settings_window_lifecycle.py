"""GTK/Xvfb lifecycle coverage; it never calls NetworkManager."""
import importlib.util
from pathlib import Path
import unittest
from unittest.mock import patch

from gi.repository import Gtk

spec = importlib.util.spec_from_file_location(
    "screen_settings", Path(__file__).resolve().parents[1] / "assets/screen-settings-gtk.py")
settings = importlib.util.module_from_spec(spec)
spec.loader.exec_module(settings)


class SettingsWindowLifecycleTests(unittest.TestCase):
    def tearDown(self):
        for window in Gtk.Window.list_toplevels():
            window.destroy()

    def test_repeated_network_card_reuses_one_child(self):
        parent = settings.Settings(); parent.show_all()
        parent.activate(None, "network")
        child = parent.network_window
        parent.activate(None, "network")
        self.assertIs(parent.network_window, child)
        self.assertFalse(parent.get_sensitive())
        child.destroy()
        self.assertTrue(parent.get_sensitive())

    def test_parent_destroy_closes_child_and_reopen_creates_fresh_child(self):
        parent = settings.Settings(); parent.show_all(); parent.activate(None, "network")
        child = parent.network_window
        parent.destroy()
        self.assertFalse(child.get_visible())
        replacement = settings.Settings(); replacement.show_all(); replacement.activate(None, "network")
        self.assertIsNot(replacement.network_window, child)

    def test_display_specific_application_id(self):
        with patch.dict(settings.os.environ, {"DISPLAY": ":0"}, clear=False):
            first = settings.SettingsApplication().get_application_id()
        with patch.dict(settings.os.environ, {"DISPLAY": ":1"}, clear=False):
            second = settings.SettingsApplication().get_application_id()
        self.assertNotEqual(first, second)


if __name__ == "__main__":
    unittest.main()
