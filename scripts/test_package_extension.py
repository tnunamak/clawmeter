import json
import os
from pathlib import Path
import runpy
import stat
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch
import zipfile

SOURCE = Path(__file__).with_name("package-extension.py")
MEMBERS = ["background.js", "console.js", "openai.js", "openai-observer.js", "openai-relay.js", "resets.js", "account-warnings.js", "popup.html", "popup.js",
           "icons/icon-16-off.png", "icons/icon-32-off.png", "icon.png"]


class PackageExtensionTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.extension = self.root / "extension"
        self.extension.mkdir()
        self.script = self.root / "scripts" / SOURCE.name
        self.script.parent.mkdir()
        self.script.write_bytes(SOURCE.read_bytes())
        self.output = self.root / "clawmeter-extension-1.2.3.zip"
        self.extension.joinpath("manifest.json").write_text(
            json.dumps({"version": "1.2.3", "icons": {"16": "icon.png"}})
        )
        for name in MEMBERS:
            self.extension.joinpath(name).parent.mkdir(exist_ok=True)
            self.extension.joinpath(name).write_bytes(b"fixture contents " * 32)

    def package(self):
        with patch.object(sys, "argv", [str(self.script), str(self.output)]):
            runpy.run_path(str(self.script), run_name="__main__")

    def test_packaged_zip_gets_the_umask_default_mode_not_the_temp_file_mode(self):
        old = os.umask(0o022)
        try:
            self.package()
        finally:
            os.umask(old)
        self.assertEqual(stat.S_IMODE(self.output.stat().st_mode), 0o644)

    def test_failed_rebuild_keeps_last_good_zip(self):
        with zipfile.ZipFile(self.output, "w") as original:
            original.writestr("manifest.json", '{"version":"1.2.3"}')
        before = self.output.read_bytes()
        real_read = Path.read_bytes

        def fail_on_member(path):
            if path == self.extension / "popup.js":
                raise OSError("fixture read failure")
            return real_read(path)

        with patch.object(Path, "read_bytes", fail_on_member):
            with self.assertRaisesRegex(OSError, "fixture read failure"):
                self.package()
        self.assertEqual(self.output.read_bytes(), before)
        self.assertEqual(sorted(item.name for item in self.root.iterdir()),
                         [self.output.name, "extension", "scripts"])

    def test_same_version_zip_entries_are_deflated_with_deterministic_dates(self):
        self.package()
        before = self.output.read_bytes()
        with zipfile.ZipFile(self.output) as archive:
            entries = archive.infolist()
            self.assertEqual([item.filename for item in entries], ["manifest.json", *MEMBERS])
            self.assertEqual([item.date_time for item in entries], [(2026, 1, 1, 0, 0, 0)] * len(entries))
            self.assertEqual([item.compress_type for item in entries], [zipfile.ZIP_DEFLATED] * len(entries))
        self.package()
        self.assertEqual(self.output.read_bytes(), before)

    def test_a_renamed_service_worker_and_popup_in_the_manifest_ship_in_the_zip(self):
        self.extension.joinpath("manifest.json").write_text(json.dumps({
            "version": "1.2.3", "icons": {"16": "icon.png"},
            "background": {"service_worker": "worker-v2.js"}, "action": {"default_popup": "panel.html"}}))
        self.extension.joinpath("worker-v2.js").write_bytes(b"new worker " * 32)
        self.extension.joinpath("panel.html").write_bytes(b"new panel " * 32)
        self.package()
        with zipfile.ZipFile(self.output) as archive:
            self.assertEqual(archive.read("worker-v2.js"), b"new worker " * 32)
            self.assertEqual(archive.read("panel.html"), b"new panel " * 32)

    def test_refuses_output_that_names_the_same_manifest(self):
        manifest = self.extension / "manifest.json"
        before = manifest.read_bytes()
        self.output = self.extension / "MANIFEST.JSON"
        if not self.output.exists():
            os.link(manifest, self.output)
        with self.assertRaisesRegex(SystemExit, "refusing to overwrite an extension input"):
            self.package()
        self.assertEqual(manifest.read_bytes(), before)
        self.assertTrue(os.path.samefile(manifest, self.output))

    def test_asset_resolving_outside_extension_is_refused(self):
        resolve = Path.resolve

        def resolve_asset(path, *args, **kwargs):
            if path == self.extension / "popup.js":
                return self.root / "unrelated.js"
            return resolve(path, *args, **kwargs)

        with patch.object(Path, "resolve", resolve_asset):
            with self.assertRaisesRegex(SystemExit, "outside extension/"):
                self.package()
        self.assertFalse(self.output.exists())

    def test_a_manifest_path_outside_the_extension_folder_is_refused(self):
        self.extension.joinpath("manifest.json").write_text(json.dumps({
            "version": "1.2.3", "icons": {"16": "icon.png"}, "background": {"service_worker": "../secret.js"}}))
        with self.assertRaises(SystemExit):
            self.package()


class RealExtensionPackageTests(unittest.TestCase):
    def test_store_zip_holds_every_file_the_app_embeds(self):
        """The app embeds the files a browser loads (extension/embed.go); the store zip must hold the same files."""
        repo = SOURCE.parent.parent
        embed = next(line for line in (repo / "extension" / "embed.go").read_text().splitlines() if line.startswith("//go:embed "))
        wanted = set(embed.removeprefix("//go:embed ").split())
        with tempfile.TemporaryDirectory() as temp:
            out = Path(temp) / "store.zip"
            subprocess.run([sys.executable, str(SOURCE), str(out)], check=True, capture_output=True)
            with zipfile.ZipFile(out) as archive:
                self.assertEqual(wanted - set(archive.namelist()), set())


if __name__ == "__main__":
    unittest.main()
