import os
from pathlib import Path
import stat
import tempfile
import unittest
from unittest.mock import patch

import save_secret


@unittest.skipUnless(os.name == "posix", "Linux/macOS only")
class LocalSetupTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name)
        self.directory = self.home / ".grafana-wxpusher"
        home = patch.object(Path, "home", return_value=self.home)
        home.start()
        self.addCleanup(home.stop)
        get = patch("getpass.getpass")
        self.input = get.start()
        self.addCleanup(get.stop)

    def test_exclusive_files(self):
        for name, value in [("bearer", "a" * 48), ("spt", "SPT_" + "dummy")]:
            self.input.return_value = value
            save_secret.create(name)
            file = self.directory / name
            self.assertEqual(stat.S_IMODE(self.directory.stat().st_mode), 0o700)
            self.assertEqual(stat.S_IMODE(file.stat().st_mode), 0o600)
            self.input.return_value += "b"
            with self.assertRaises(FileExistsError):
                save_secret.create(name)
            self.assertEqual(file.read_text(), value)

    def test_source_isolation(self):
        self.input.return_value = "a" * 48
        save_secret.create("bearer", "alertmanager")
        self.assertEqual((self.home / ".alertmanager-wxpusher" / "bearer").read_text(), "a" * 48)
        self.assertFalse(self.directory.exists())
        self.input.return_value = "b" * 48
        save_secret.create("bearer")
        self.assertEqual((self.directory / "bearer").read_text(), "b" * 48)
        self.assertEqual((self.home / ".alertmanager-wxpusher" / "bearer").read_text(), "a" * 48)
        with self.assertRaises(SystemExit):
            save_secret.create("spt", "../other")
        self.assertEqual(self.input.call_count, 2)

    def test_bearer_is_not_spt(self):
        self.input.return_value = "SPT_" + "x" * 48
        with self.assertRaises(SystemExit):
            save_secret.create("bearer")
        self.assertFalse((self.directory / "bearer").exists())

    def test_link_rejected(self):
        self.directory.symlink_to(self.home)
        with self.assertRaises(OSError):
            save_secret.create("spt")
        self.input.assert_not_called()

    def test_permissions(self):
        self.directory.mkdir(mode=0o700)
        self.directory.chmod(0o755)
        with self.assertRaises(SystemExit):
            save_secret.create("spt")
        self.input.assert_not_called()
