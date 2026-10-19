"""Safety tests for clearing only the Chromium HTTP/code/media cache."""
import importlib.machinery
import importlib.util
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

HELPER = Path(__file__).resolve().parents[1] / "assets" / "screen-kiosk-clear-cache"
loader = importlib.machinery.SourceFileLoader("screen_kiosk_clear_cache", str(HELPER))
spec = importlib.util.spec_from_loader(loader.name, loader)
clearer = importlib.util.module_from_spec(spec)
loader.exec_module(clearer)


class ClearBrowserCacheTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.root = Path(self.temporary.name) / "chromium-profile"
        (self.root / "Default").mkdir(parents=True)

    def tearDown(self):
        self.temporary.cleanup()

    def test_deletes_only_cache_directories_and_preserves_site_data(self):
        for relative in clearer.CACHE_RELATIVE_PATHS:
            directory = self.root / relative
            directory.mkdir(parents=True)
            (directory / "cache.data").write_text("discard", encoding="utf-8")
        preserved = (
            "Default/Cookies",
            "Default/Local Storage/leveldb/site.data",
            "Default/IndexedDB/site.data",
            "Default/Service Worker/CacheStorage/site.data",
        )
        for relative in preserved:
            path = self.root / relative
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text("keep", encoding="utf-8")

        removed = clearer.clear_cache(self.root)

        self.assertEqual(set(removed), {p.as_posix() for p in clearer.CACHE_RELATIVE_PATHS})
        for relative in clearer.CACHE_RELATIVE_PATHS:
            self.assertFalse((self.root / relative).exists())
        for relative in preserved:
            self.assertEqual((self.root / relative).read_text(encoding="utf-8"), "keep")

    def test_missing_cache_directories_are_success(self):
        self.assertEqual(clearer.clear_cache(self.root), [])

    def test_rejects_profile_and_cache_symlinks_without_touching_target(self):
        other = Path(self.temporary.name) / "outside"
        (other / "Cache").mkdir(parents=True)
        (other / "Cache" / "keep").write_text("keep", encoding="utf-8")
        (self.root / "Default").rmdir()
        (self.root / "Default").symlink_to(other, target_is_directory=True)
        with self.assertRaises(RuntimeError):
            clearer.clear_cache(self.root)
        self.assertTrue((other / "Cache" / "keep").exists())

    def test_rejects_profile_owned_by_another_uid(self):
        with patch.object(clearer.os, "getuid", return_value=os.getuid() + 1):
            with self.assertRaisesRegex(RuntimeError, "大屏用户"):
                clearer.clear_cache(self.root)

    def test_detects_only_exact_profile_argument_and_fails_closed_on_proc_error(self):
        proc_root = Path(self.temporary.name) / "proc"
        process = proc_root / "123"
        process.mkdir(parents=True)
        executable = Path(self.temporary.name) / "chromium"
        executable.write_text("", encoding="utf-8")
        (process / "exe").symlink_to(executable)
        (process / "status").write_text(f"Name:\ttest\nUid:\t{os.getuid()}\t{os.getuid()}\t{os.getuid()}\t{os.getuid()}\n")
        profile = str(self.root)
        # Chromium rewrites procfs cmdline to one space-delimited field.
        (process / "cmdline").write_bytes(f"chromium --kiosk --user-data-dir={profile}\0".encode())
        self.assertEqual(clearer.profile_processes(self.root, proc_root), [123])
        (process / "cmdline").write_bytes(f"chromium --kiosk --user-data-dir={profile}-other\0".encode())
        self.assertEqual(clearer.profile_processes(self.root, proc_root), [])
        (process / "cmdline").write_bytes(f"other --user-data-dir={profile}\0".encode())
        executable.write_text("", encoding="utf-8")
        (process / "exe").unlink()
        other_executable = Path(self.temporary.name) / "other"
        other_executable.write_text("", encoding="utf-8")
        (process / "exe").symlink_to(other_executable)
        (process / "cmdline").write_bytes(f"other --user-data-dir={profile}\0".encode())
        self.assertEqual(clearer.profile_processes(self.root, proc_root), [])
        with self.assertRaises(RuntimeError):
            clearer.profile_processes(self.root, proc_root / "missing")


if __name__ == "__main__":
    unittest.main()
