"""Run only installer dry runs with synthetic HOME and uid/platform commands."""
import os
import pathlib
import subprocess
import tempfile
import unittest

INSTALLER = pathlib.Path(__file__).resolve().parents[1] / "install.sh"


class InstallerRootWords(unittest.TestCase):
    def check(self, *args):
        with tempfile.TemporaryDirectory() as tmp:
            root = pathlib.Path(tmp)
            bin_dir = root / "bin"
            bin_dir.mkdir()
            for name, text in [("id", "0"), ("uname", "Linux")]:
                path = bin_dir / name
                path.write_text(f"#!/bin/sh\nprintf '%s\\n' '{text}'\n")
                path.chmod(0o755)
            # uname -m must remain a supported architecture.
            (bin_dir / "uname").write_text("#!/bin/sh\ncase \"$1\" in -m) echo x86_64;; *) echo Linux;; esac\n")
            entry = root / ".config/autostart/clawmeter.desktop"
            entry.parent.mkdir(parents=True)
            entry.write_text("fixture")
            env = {**os.environ, "PATH": str(bin_dir) + ":" + os.environ["PATH"], "HOME": str(root), "INSTALL_DIR": str(root / "install")}
            result = subprocess.run(["sh", str(INSTALLER), "--dry-run", *args], text=True, capture_output=True, env=env)
            self.assertEqual(entry.read_text(), "fixture")
            return result, str(entry)

    def test_root_uninstall_names_only_home_and_check_entry(self):
        result, entry = self.check("--uninstall")
        self.assertEqual(result.returncode, 0)
        self.assertIn("Running as root", result.stdout)
        self.assertIn(entry, result.stdout)
        self.assertIn("another desktop user's login entry", result.stdout)
        self.assertIn("without sudo", result.stdout)
