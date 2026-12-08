"""Exercise the shell scope fixture with inert, synthetic definitions."""

import os
from pathlib import Path
import subprocess
import tempfile
import unittest

SCOPE_TEST = Path(__file__).with_name("test-windows-vm-smoke-scope.sh")

SYNTHETIC_SOURCE = """+echo 'the source file must not be executed' >&2; exit 93
have()
{
  command -v "$1" >/dev/null 2>&1
}
kill_vm_processes()
{
  {
    [[ -n "$1" && -f "$VM_CONF" ]] || return 1
  }
  have quickemu || return 1
  ( cd "$1" && quickemu --vm "${VM_CONF##*/}" --kill )
}
"""


class SmokeScopeSourcesTest(unittest.TestCase):
    def test_multiline_definition_and_nested_block(self):
        with tempfile.TemporaryDirectory() as temp:
            source = Path(temp, "mock source.sh")
            source.write_text(SYNTHETIC_SOURCE, encoding="utf-8")
            result = subprocess.run(
                ["bash", str(SCOPE_TEST), str(source)],
                env={"PATH": os.defpath, "TMPDIR": temp},
                capture_output=True,
                text=True,
                timeout=10,
            )
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            self.assertIn("VM cleanup", result.stdout)

    def test_incomplete_definition_reports_missing_function(self):
        with tempfile.TemporaryDirectory() as temp:
            source = Path(temp, "incomplete.sh")
            source.write_text("have() {\n  :\n", encoding="utf-8")
            result = subprocess.run(
                ["bash", str(SCOPE_TEST), str(source)],
                env={"PATH": os.defpath, "TMPDIR": temp},
                capture_output=True,
                text=True,
                timeout=10,
            )
            self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
            self.assertIn("have is missing", result.stderr)


if __name__ == "__main__":
    unittest.main()
