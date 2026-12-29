from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


class ExtensionOutputTest(unittest.TestCase):
    def test_packer_refuses_output_that_overwrites_manifest(self):
        with tempfile.TemporaryDirectory() as path:
            root = Path(path)
            scripts = root / "scripts"
            scripts.mkdir()
            ext = root / "extension"
            ext.mkdir()
            script = scripts / "package-extension.py"
            script.write_bytes(Path(__file__).with_name("package-extension.py").read_bytes())
            original = b'{"version":"0.0.0","icons":{"16":"shared.png"}}'
            manifest = ext / "manifest.json"
            manifest.write_bytes(original)
            for name in (
                "background.js", "console.js", "openai.js", "openai-observer.js",
                "openai-relay.js", "resets.js", "account-warnings.js", "popup.html", "popup.js",
                "icons/icon-16-off.png", "icons/icon-32-off.png", "shared.png",
            ):
                asset = ext / name
                asset.parent.mkdir(parents=True, exist_ok=True)
                asset.write_bytes(b"fixture")
            result = subprocess.run(
                [sys.executable, "-I", "-B", str(script), str(manifest)],
                cwd=root, capture_output=True, text=True, timeout=10,
            )
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("refusing to overwrite an extension input", result.stderr)
            self.assertEqual(manifest.read_bytes(), original)
