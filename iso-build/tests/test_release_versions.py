import unittest
from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]


class ReleaseVersionTests(unittest.TestCase):
    def read(self, path):
        return (ROOT / path).read_text(encoding="utf-8")

    def test_component_version_sources(self):
        self.assertRegex(self.read("screen-version.txt").splitlines()[0], r"^v\d+\.\d+\.\d+$")
        self.assertEqual(self.read("agent/VERSION").strip(), self.read("screen-version.txt").splitlines()[0].removeprefix("v"))
        self.assertRegex(self.read("agent/cmd/agent/AGENT_VERSION").strip(), r"^\d+\.\d+\.\d+$")
        self.assertIn("//go:embed AGENT_VERSION", self.read("agent/cmd/agent/main.go"))
        self.assertRegex(self.read("server-go/cmd/server/version.go"), r'(?m)^const serverVersion = "\d+\.\d+\.\d+"$')

    def test_online_and_iso_installers_write_the_selected_versions(self):
        online = self.read("install-screen.sh")
        self.assertIn('SCREEN_VERSION_FILE=', online)
        self.assertIn('"$SCREEN_VERSION" "$AGENT_VERSION" > /var/lib/screen-kiosk/version', online)
        iso_build = self.read("iso-build/build.sh")
        self.assertIn('../screen-version.txt', iso_build)
        self.assertIn('"$agent_binary" --version', iso_build)
        self.assertIn('config/includes.chroot/etc/screen-kiosk-version', iso_build)
        kiosk_install = self.read("iso-build/assets/kiosk-install")
        self.assertIn('version_metadata=/etc/screen-kiosk-version', kiosk_install)
        self.assertIn('"$screen_version" "$agent_version" > /mnt/var/lib/screen-kiosk/version', kiosk_install)

    def test_iso_and_pxe_publish_the_same_version_metadata(self):
        manual = self.read("iso-build/manual-package.sh")
        self.assertIn('config/includes.chroot/etc/screen-kiosk-version" "$STAGE/screen-kiosk-version.txt"', manual)
        verify = self.read("iso-build/verify-iso.sh")
        self.assertIn('/screen-kiosk-version.txt', verify)
        pxe = self.read("pxe-build/build-pxe.sh")
        self.assertIn('"$tmp/rootfs/usr/local/bin/canteen-agent" --version', pxe)
        self.assertIn('screen-kiosk-version.txt > SHA256SUMS', pxe)

    def test_settings_reader_keeps_existing_state_file_contract(self):
        gtk = self.read("iso-build/assets/screen-settings-gtk.py")
        self.assertIn('/var/lib/screen-kiosk/version', gtk)


if __name__ == "__main__":
    unittest.main()
