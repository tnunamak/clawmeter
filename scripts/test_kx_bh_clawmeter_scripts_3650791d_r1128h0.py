"""Locale-independent reading of the Chrome extension manifest."""

import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
import zipfile
from pathlib import Path


class ExtensionManifestEncodingTest(unittest.TestCase):
    def test_utf8_manifest_is_packaged_under_an_ascii_process_locale(self):
        with tempfile.TemporaryDirectory() as directory:
            fixture = Path(directory)
            scripts = fixture / "scripts"
            extension = fixture / "extension"
            scripts.mkdir()
            extension.mkdir()
            packager = scripts / "package-extension.py"
            shutil.copyfile(Path(__file__).with_name(packager.name), packager)
            manifest = {
                "manifest_version": 3,
                "name": "Clawmeter Caf\u00e9",
                "version": "1.0.0",
                "icons": {"16": "icon.png"},
            }
            (extension / "manifest.json").write_text(
                json.dumps(manifest, ensure_ascii=False), encoding="utf-8"
            )
            (extension / "icons").mkdir()
            for name in ("background.js", "console.js", "openai.js", "openai-observer.js", "openai-relay.js", "resets.js",
                         "account-warnings.js", "popup.html", "popup.js", "icons/icon-16-off.png", "icons/icon-32-off.png", "icon.png"):
                (extension / name).write_bytes(b"inert fixture")
            out = fixture / "release.zip"
            result = subprocess.run(
                [sys.executable, str(packager), str(out)],
                cwd=fixture,
                env={**os.environ, "LC_ALL": "C", "PYTHONUTF8": "0", "PYTHONCOERCECLOCALE": "0"},
                capture_output=True,
                text=True,
                timeout=10,
            )
            self.assertEqual(result.returncode, 0, result.stderr)
            with zipfile.ZipFile(out) as archive:
                built = json.loads(archive.read("manifest.json"))
            self.assertEqual(built["name"], manifest["name"])


if __name__ == "__main__":
    unittest.main()
