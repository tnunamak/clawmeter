"""Ordinary harness reporting and evidence-cache tests; no live journeys."""
import contextlib
import io
import pathlib
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import loopback
import verify


class ReportTests(unittest.TestCase):
    def test_unexpected_exception_marks_every_missing_claim(self):
        name = "forecast"
        claims = loopback.CLAIMS[name]
        def fake_run(_):
            loopback.claim(claims[0], True)
            raise RuntimeError("invented journey error")
        stdout, stderr = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
            code = loopback.report_journey(name, None, fake_run)
        self.assertEqual(code, 1)
        self.assertIn(f"PASS {claims[0]}", stdout.getvalue())
        for claim in claims[1:]:
            self.assertIn(f"FAIL {claim}: not reached", stdout.getvalue())
        self.assertIn("invented journey error", stderr.getvalue())

    def test_blocked_and_failure_after_last_claim_are_not_green(self):
        name = "forecast"
        claims = loopback.CLAIMS[name]
        def blocked(_):
            raise loopback.Blocked("fixture unavailable")
        stdout = io.StringIO()
        with contextlib.redirect_stdout(stdout):
            code = loopback.report_journey(name, None, blocked)
        self.assertEqual(code, 2)
        self.assertTrue(all(f"BLOCKED {claim}: not reached" in stdout.getvalue() for claim in claims))
        def failed_after_passes(_):
            for claim in claims:
                loopback.claim(claim, True)
            raise RuntimeError("invented final error")
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
            self.assertEqual(loopback.report_journey(name, None, failed_after_passes), 1)

    def test_outer_report_completes_a_crashed_or_partly_reported_child(self):
        name = "forecast"
        claims = loopback.CLAIMS[name]
        lines = verify.complete_loopback_report(name, claims, "EVIDENCE forecast x\n", 1)
        self.assertTrue(all(f"FAIL {claim}: not reached" in lines for claim in claims))
        lines = verify.complete_loopback_report(name, claims, f"PASS {claims[0]}\n", 0)
        self.assertIn(f"PASS {claims[0]}", lines)
        self.assertTrue(all(f"FAIL {claim}: not reached" in lines for claim in claims[1:]))
        lines = verify.complete_loopback_report(name, claims, "BLOCKED forecast: stand-in absent\n", 2)
        self.assertFalse(any(line.startswith("FAIL ") for line in lines))
        self.assertTrue(all(f"BLOCKED {claim}: not reached" in lines for claim in claims))

    def test_missing_prerequisite_has_own_evidence_and_all_claims(self):
        # Only the non-launch branch is exercised. No sandbox or provider is started.
        with tempfile.TemporaryDirectory() as folder, patch.object(verify.shutil, "which", return_value=None):
            root = pathlib.Path(folder)
            for name in ("forecast", "comes-back-later"):
                lines = verify.loopback(name, root)
                self.assertTrue(all(f"BLOCKED {claim}: not reached" in lines for claim in loopback.CLAIMS[name]))
            logs = sorted(root.glob("opencode-*/journey.txt"))
            self.assertEqual(len(logs), 2)
            self.assertTrue(all("exit=2" in p.read_text() and "BLOCKED" in p.read_text() for p in logs))

    def test_incomplete_old_cache_accepts_a_finished_build_without_deleting_evidence(self):
        with tempfile.TemporaryDirectory() as folder:
            evidence = pathlib.Path(folder)
            old = evidence / f"older-{verify.OLDER}"
            old.mkdir()
            marker = old / "keep.txt"
            marker.write_text("invented old evidence")
            def fake_run(argv, **kwargs):
                if argv[0] == "go":
                    (kwargs["cwd"] / "clawmeter").write_bytes(b"invented executable bytes; not executable")
                return subprocess.CompletedProcess(argv, 0, stdout=b"")
            with patch.object(verify.shutil, "which", return_value="invented-go"), patch.object(verify.subprocess, "run", side_effect=fake_run) as acquisition:
                got = verify.older_version(evidence)
                self.assertEqual(got, old / "clawmeter")
                self.assertEqual(got.read_bytes(), b"invented executable bytes; not executable")
                self.assertEqual(marker.read_text(), "invented old evidence")
                self.assertEqual(verify.older_version(evidence), got)
                self.assertEqual(acquisition.call_count, 3)

    def test_damaged_old_cache_is_not_reused_or_overwritten(self):
        for damaged in (b"", b"cut off"):
            with self.subTest(damaged=damaged), tempfile.TemporaryDirectory() as folder:
                evidence = pathlib.Path(folder)
                old = evidence / f"older-{verify.OLDER}"
                old.mkdir()
                cached = old / "clawmeter"
                cached.write_bytes(damaged)
                (old / "clawmeter.sha256").write_text("not a matching digest")
                def fake_run(argv, **kwargs):
                    if argv[0] == "go":
                        (kwargs["cwd"] / "clawmeter").write_bytes(b"invented complete build")
                    return subprocess.CompletedProcess(argv, 0, stdout=b"")
                with patch.object(verify.shutil, "which", return_value="invented-go"), patch.object(verify.subprocess, "run", side_effect=fake_run):
                    got = verify.older_version(evidence)
                    self.assertNotEqual(got, cached)
                    self.assertEqual(got.read_bytes(), b"invented complete build")
                    self.assertEqual(cached.read_bytes(), damaged)
                    self.assertEqual((old / "clawmeter.sha256").read_text(), "not a matching digest")

    def test_old_build_runs_when_cache_cannot_be_published(self):
        for operation in ("mkdir", "link"):
            with self.subTest(operation=operation), tempfile.TemporaryDirectory() as folder:
                evidence = pathlib.Path(folder)
                old = evidence / f"older-{verify.OLDER}"
                def fake_run(argv, **kwargs):
                    if argv[0] == "go":
                        (kwargs["cwd"] / "clawmeter").write_bytes(b"invented complete build")
                    return subprocess.CompletedProcess(argv, 0, stdout=b"")
                mkdir = pathlib.Path.mkdir
                def fail_cache_mkdir(path, *args, **kwargs):
                    if path == old:
                        raise OSError("invented unavailable cache")
                    return mkdir(path, *args, **kwargs)
                publisher = (patch.object(pathlib.Path, "mkdir", fail_cache_mkdir) if operation == "mkdir"
                             else patch.object(verify.os, "link", side_effect=OSError("invented link failure")))
                with patch.object(verify.shutil, "which", return_value="invented-go"), patch.object(verify.subprocess, "run", side_effect=fake_run), publisher:
                    got = verify.older_version(evidence)
                    self.assertNotEqual(got, old / "clawmeter")
                    self.assertEqual(got.read_bytes(), b"invented complete build")
                    self.assertFalse((old / "clawmeter").exists())


    def test_failed_old_build_does_not_publish_partial_program(self):
        with tempfile.TemporaryDirectory() as folder:
            evidence = pathlib.Path(folder)
            def fake_run(argv, **kwargs):
                if argv[0] == "go":
                    (kwargs["cwd"] / "clawmeter").write_bytes(b"partial bytes")
                    return subprocess.CompletedProcess(argv, 1, stdout=b"")
                return subprocess.CompletedProcess(argv, 0, stdout=b"")
            with patch.object(verify.shutil, "which", return_value="invented-go"), patch.object(verify.subprocess, "run", side_effect=fake_run):
                self.assertIsNone(verify.older_version(evidence))
                self.assertFalse((evidence / f"older-{verify.OLDER}" / "clawmeter").exists())


if __name__ == "__main__":
    unittest.main()
