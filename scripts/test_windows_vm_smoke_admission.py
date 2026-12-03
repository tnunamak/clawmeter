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


    def test_runtime_markers_block_before_rebinding_or_copying(self):
        source = SCRIPT.read_text()
        names = (
            "vm_paths", "admit_vm", "require_no_vm_runtime_marker",
            "prepare_safe_vm_conf", "start_quickemu_vm",
        )
        # Optional on the old source so the new test reaches the old admission flow.
        functions = [
            match.group() for name in names
            if (match := re.search(rf"(?ms)^{name}\(\) \{{\n.*?^\}}", source))
        ]
        case = """
have() { return 0; }
size_to_mib() { echo 4096; }
nc() { return 1; }
record() { :; }
log() { :; }
warn() { :; }
die() { printf '%s\n' "$*" >&2; exit 90; }
vm_memory_preflight() { return 0; }
copy_artifacts_to_vm_share() {
  printf '%s\n%s\n' "$VM_CONF" "$VM_DIR" >> "$COPY_LOG"
  # Stop at the copy boundary in the positive control; no guest launch.
  return 1
}
VM_CONF="$1"
VM_CPU_CORES=2 VM_RAM=4G SSH_PORT=22220
start_quickemu_vm
"""
        for marker in ("fixture/.lock", "fixture/fixture.pid",
                       "fixture-clawmeter-smoke/.lock",
                       "fixture-clawmeter-smoke/fixture-clawmeter-smoke.pid", None):
            with self.subTest(marker=marker), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                config = root / "fixture.conf"
                config.write_text('ram="6G"\ncpu_cores="4"\n')
                temp_config = root / "fixture-clawmeter-smoke.conf"
                copied = root / "copied"
                if marker is not None:
                    path = root / marker
                    path.parent.mkdir()
                    path.write_text("previous run\n")
                run = subprocess.run(
                    ["bash", "-c", "\n".join(functions + [case]), "admission", str(config)],
                    text=True, capture_output=True, check=False, timeout=5,
                    env=dict(os.environ, COPY_LOG=str(copied)),
                )
                if marker is None:
                    self.assertEqual(run.returncode, 1, run.stderr)
                    self.assertEqual(copied.read_text().splitlines(),
                                     [str(temp_config), str(root / "fixture-clawmeter-smoke")])
                    self.assertIn('ram="4G"', temp_config.read_text())
                else:
                    self.assertEqual(run.returncode, 90, run.stderr)
                    self.assertIn(str(path), run.stderr)
                    self.assertFalse(copied.exists())
                    self.assertEqual(path.read_text(), "previous run\n")
                    if marker.startswith("fixture/"):
                        self.assertFalse(temp_config.exists())


if __name__ == "__main__":
    unittest.main()
