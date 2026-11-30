"""The VM admission fence reports the stale config without modifying it."""
import os
from pathlib import Path
import re
import subprocess
import tempfile
import unittest


SCRIPT = Path(__file__).with_name("windows-vm-smoke.sh")


class AdmissionTest(unittest.TestCase):
    def test_stale_config_path_is_reported_without_starting_or_removing_it(self):
        source = SCRIPT.read_text()
        fn = re.search(r"(?ms)^admit_vm\(\) \{\n.*?^\}", source).group()
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            old = root / "fixture-clawmeter-smoke.conf"
            report = root / "report.txt"
            launches = root / "launches"
            old.write_text("earlier guest's config\n")
            case = """
have() { return 0; }
size_to_mib() { echo 4096; }
vm_paths() { VM_BASE="$ROOT"; VM_NAME=fixture; }
flock() { return 0; }
nc() { return 1; }
record() { printf '%s\\n' "$*" >> "$REPORT"; }
die() { printf '%s\\n' "$*" >&2; exit 1; }
launch() { printf 'unexpected launch\\n' >> "$LAUNCHES"; }
VM_CPU_CORES=2 VM_RAM=4G SSH_PORT=22220
admit_vm && launch
"""
            run = subprocess.run(
                ["bash", "-c", fn + "\n" + case], text=True, capture_output=True, check=False,
                env=dict(os.environ, ROOT=directory, REPORT=str(report), LAUNCHES=str(launches)),
            )
            self.assertNotEqual(run.returncode, 0)
            self.assertIn(str(old), run.stderr)
            self.assertIn(str(old), report.read_text())
            self.assertIn("confirm the earlier guest has stopped", report.read_text())
            self.assertEqual(len(report.read_text().splitlines()), 1)
            self.assertFalse(launches.exists())
            self.assertEqual(old.read_text(), "earlier guest's config\n")


if __name__ == "__main__":
    unittest.main()
