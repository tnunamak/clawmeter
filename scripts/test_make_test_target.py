import re
import subprocess
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


class MakeTestTarget(unittest.TestCase):
    def test_make_test_runs_the_full_go_suite(self):
        command = subprocess.run(["make", "-n", "test"], cwd=ROOT,
                                 capture_output=True, text=True, timeout=10)
        self.assertEqual(command.returncode, 0, command.stderr)
        self.assertIn("go test ./...", command.stdout.splitlines())

    def test_test_target_is_phony(self):
        makefile = (ROOT / "Makefile").read_text(encoding="utf-8")
        entries = [name for line in re.findall(r"^\.PHONY:\s*([^\n]*)", makefile, re.M) for name in line.split()]
        self.assertIn("test", entries)
