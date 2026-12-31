from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

import preview_alertmanager as lab


class FixtureTests(unittest.TestCase):
    def test_lab_target(self):
        raw = lab.original_config()
        self.assertEqual(raw.count("url:"), 1)
        self.assertEqual(raw.count("http://127.0.0.1:19187/alertmanager"), 1)
        self.assertEqual(raw.count("max_alerts: 0"), 1)
        self.assertNotIn("spt", raw.lower())

    def test_changed_receiver_does_not_start(self):
        raw = lab.original_config()
        with TemporaryDirectory() as tmp, patch.object(lab, "HERE", Path(tmp)), \
                patch.object(lab.subprocess, "Popen") as spawn:
            path = Path(tmp) / "alertmanager-preview.yml"
            for edited in (raw.replace("19187", "20000"),
                           raw.replace("127.0.0.1", "example.invalid"),
                           raw + "  - name: extra\n", ""):
                path.write_text(edited, encoding="utf-8")
                with self.assertRaises(SystemExit):
                    lab.demo(Path("unused"), Path("unused"), False)
            spawn.assert_not_called()
            path.write_bytes(raw.replace("\n", "\r\n").encode())
            self.assertEqual(lab.original_config(), raw)
