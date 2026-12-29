"""Test host guards without starting a VM or opening a connection."""
from pathlib import Path
import os
import re
import subprocess
import tempfile
import unittest


SOURCE = Path(__file__).with_name("windows-vm-smoke.sh").read_text()


def shell_function(name):
    return re.search(rf"(?ms)^{name}\(\) \{{\n.*?^\}}", SOURCE).group()


def run(script, *args, env=None):
    return subprocess.run(
        ["bash", "-c", script, "fixture", *args],
        env=env, text=True, capture_output=True, check=False, timeout=10,
    )


class SmokeGuardsTest(unittest.TestCase):
    def test_low_memory_returns_to_caller(self):
        result = run(shell_function("vm_memory_preflight") + """
log() { :; }
record() { :; }
warn() { printf '%s\\n' "$*" >&2; }
die() { warn "$*"; exit 1; }
size_to_mib() { echo 4096; }
mem_available_mib() { echo 1024; }
swap_used_mib() { echo 0; }
VM_RAM=4G MIN_AVAILABLE_GIB=2 UNSAFE_VM_MEMORY=0
vm_memory_preflight || { echo 'returned to caller'; exit 19; }
""")
        self.assertEqual(result.returncode, 19)
        self.assertEqual(result.stdout.splitlines(), ["returned to caller"])
        self.assertIn("refusing to boot VM", result.stderr)

    def run_tcg(self, generated, check_log=False):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            (root / "launch.sh").write_text(generated)
            spy = root / "setsid"
            spy.write_text("#!/bin/bash\nprintf 'launched\\n' >> \"$TRACE\"\n")
            spy.chmod(0o700)
            trace = root / "trace"
            stubs = """
log() { :; }
record() { :; }
warn() { printf '%s\\n' "$*" >&2; }
vm_paths() { VM_DIR="$ROOT"; VM_BASE="$ROOT"; VM_NAME=launch; }
stop_launcher() { :; }
kill_vm_processes() { :; }
cleanup_vm_runtime_files() { :; }
defer_signals() { :; }
release_signals() { :; }
probe_ssh_ready() { echo probe; return 2; }
capture_screen() { :; }
unset SECONDS
SECONDS=0
sleep() { SECONDS=$((SECONDS + $1)); }
BOOT_WAIT=5 PROBE_INTERVAL=1 TCG_FALLBACK=1 OUT_DIR="$ROOT" SSH_USER=fixture
start_tcg_fallback
rc=$?
wait
exit "$rc"
"""
            result = run(shell_function("start_tcg_fallback") + "\n" + stubs,
                         env=dict(os.environ, ROOT=d, TRACE=str(trace), PATH=f"{d}:/usr/bin:/bin"))
            if check_log:
                script = (root / "tcg-launch.sh").read_text()
                self.assertIn(f"2>{root}/tcg.err", script)
                self.assertNotIn("windows-11/tcg.err", script)
            return result, trace.read_text() if trace.exists() else ""

    def test_auth_refusal_is_not_retried(self):
        result, _ = self.run_tcg("fake-qemu -machine q35,accel=kvm\n")
        self.assertEqual(result.returncode, 3, result.stderr)
        self.assertEqual(result.stdout.splitlines(), ["probe"])
        self.assertIn("auth failed", result.stderr)
        self.assertNotIn("did not become usable", result.stderr)

    def test_tcg_log_belongs_to_the_selected_vm(self):
        self.run_tcg("fake-qemu -machine q35,accel=kvm 2>/dev/null\n", check_log=True)

    def test_unsupported_accelerator_is_never_launched(self):
        result, trace = self.run_tcg("fake-qemu -accel kvm\n")
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertIn("unsupported launch script", result.stderr)
        self.assertEqual(trace, "")

    def test_nonpositive_or_nonnumeric_times_are_rejected_before_setup(self):
        # Stop immediately before repo lookup and runtime initialization.
        options = SOURCE.split('\nREPO="$(repo_root)"', 1)[0]
        for option, value in [("--probe-interval", "0"), ("--boot-wait", "fast")]:
            with self.subTest(option=option):
                result = run(options, "--boot-wait", "5", option, value)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(f"{option[2:]} must be a positive integer", result.stderr)

    def test_a_headroom_that_is_no_whole_number_is_rejected_before_setup(self):
        options = SOURCE.split('\nREPO="$(repo_root)"', 1)[0]
        for value in ("24G", "-1", "1.5", "99999999999999999999"):
            with self.subTest(value=value):
                result = run(options, "--min-available-gib", value)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("min-available-gib must be a whole number", result.stderr)
        self.assertEqual(run(options, "--min-available-gib", "0").returncode, 0)


if __name__ == "__main__":
    unittest.main()
