"""Screen capture timeouts are optional, tested without starting a VM."""
import os
from pathlib import Path
import re
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).with_name("windows-vm-smoke.sh")


class CaptureScreenTests(unittest.TestCase):
    def capture(self, monitor_ok):
        fn = re.search(r"^capture_screen\(\) \{\n.*?^\}", SCRIPT.read_text(), re.M | re.S)
        self.assertIsNotNone(fn)
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            sock = root / "vm-monitor.socket"
            sock.touch()
            def fake(name, body):
                path = root / name
                path.write_text("#!/bin/bash\n" + body + "\n")
                path.chmod(0o755)
            fake("socat", 'echo direct-socat >> "$TRACE"; exit 1')
            fake("convert", 'echo direct-convert >> "$TRACE"; exit 1')
            fake("timeout", '''
printf '%s\\n' "$*" >> "$TRACE"
if [[ "$2" == socat ]]; then
  IFS= read -r command
  if [[ "$MONITOR_OK" == yes ]]; then
    printf fixture > "${command#screendump }"
    exit 0
  fi
fi
exit 124
''')
            cmd = '''
set -euo pipefail
vm_paths() { VM_DIR="$FIX"; VM_NAME=vm; OUT_DIR="$FIX"; }
have() { command -v "$1" >/dev/null; }
warn() { printf '%s\\n' "$*"; }
log() { printf '%s\\n' "$*"; }
''' + fn.group(0).replace('[[ -S ', '[[ -e ', 1) + '\ncapture_screen sample\n'
            run = subprocess.run(
                ["bash", "-c", cmd], text=True, capture_output=True, timeout=5,
                env=dict(os.environ, FIX=temp, MONITOR_OK=monitor_ok,
                         TRACE=str(root / "trace"), PATH=temp + os.pathsep + os.environ["PATH"]),
            )
            trace = root / "trace"
            return run, trace.read_text().splitlines() if trace.exists() else [], (root / "screen-sample.ppm").exists()

    def test_monitor_timeout_is_bounded_and_nonfatal(self):
        run, trace, ppm = self.capture("no")
        self.assertEqual(run.returncode, 0, run.stderr)
        self.assertEqual(len(trace), 1)
        self.assertRegex(trace[0], r"^10 socat - UNIX-CONNECT:")
        self.assertEqual(run.stdout.strip(), "Screenshot monitor failed or timed out (sample)")
        self.assertFalse(ppm)

    def test_convert_timeout_preserves_ppm(self):
        run, trace, ppm = self.capture("yes")
        self.assertEqual(run.returncode, 0, run.stderr)
        self.assertEqual(len(trace), 2)
        self.assertRegex(trace[0], r"^10 socat - UNIX-CONNECT:")
        self.assertRegex(trace[1], r"^-k 2 5 convert ")
        self.assertTrue(ppm)
        self.assertIn("Captured screen:", run.stdout)
        self.assertIn("screen-sample.ppm", run.stdout)


if __name__ == "__main__":
    unittest.main()
