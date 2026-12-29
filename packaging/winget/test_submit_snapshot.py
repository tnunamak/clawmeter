"""Run the submitter with fake git and gh, without network or publishing."""
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


SCRIPT = Path(__file__).with_name("submit-pr.sh")
PACKAGE = "tnunamak.Clawmeter"


class SnapshotTest(unittest.TestCase):
    def run_submit(self, complete, mismatch=None):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            manifest = root / "input"
            manifest.mkdir()
            (manifest / f"{PACKAGE}.yaml").write_text("version snapshot\n")
            (manifest / f"{PACKAGE}.installer.yaml").write_text(
                "Installers:\n"
                "- Architecture: x64\n"
                "  InstallerUrl: https://github.com/tnunamak/clawmeter/releases/download/v1.2.3/clawmeter-windows-amd64.exe\n"
            )
            if complete:
                (manifest / f"{PACKAGE}.locale.en-US.yaml").write_text("locale snapshot\n")
            if mismatch:
                path, identifier, version = mismatch
                (manifest / f"{PACKAGE}{path}.yaml").write_text(
                    f"PackageIdentifier: {identifier}\nPackageVersion: {version}\n"
                )
            bin_dir = root / "bin"
            bin_dir.mkdir()
            gh = bin_dir / "gh"
            gh.write_text('#!/bin/bash\nprintf "gh %s\\n" "$*" >> "$CALLS"\n')
            git = bin_dir / "git"
            git.write_text(
                '#!/bin/bash\nprintf "git %s\\n" "$*" >> "$CALLS"\n'
                '[[ $1 != checkout ]] || printf "changed after snapshot\\n" > "$SOURCE"\n'
                'if [[ $1 == add ]]; then head -n 1 "$2/tnunamak.Clawmeter.yaml" > "$OBSERVED"; fi\n'
                '[[ $1 != diff ]]\n'
            )
            for tool in (gh, git):
                tool.chmod(0o700)
            calls = root / "calls"
            observed = root / "observed"
            env = dict(
                os.environ,
                PATH=f"{bin_dir}:/usr/bin:/bin",
                CALLS=str(calls),
                SOURCE=str(manifest / f"{PACKAGE}.yaml"),
                OBSERVED=str(observed),
                WINGET_DRY_RUN="1",
                WINGET_WORK_ROOT=str(root / "work"),
                WINGET_KEEP_WORKTREE="0",
            )
            result = subprocess.run(
                ["bash", str(SCRIPT), "v1.2.3", str(manifest)],
                env=env, text=True, capture_output=True, check=False,
            )
            return result, calls.read_text() if calls.exists() else "", (
                observed.read_text() if observed.exists() else ""
            )

    def test_missing_locale_is_rejected_before_any_branch_work(self):
        result, calls, _ = self.run_submit(False)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("incomplete manifest set", result.stderr)
        self.assertNotIn("git checkout", calls)
        self.assertNotIn("git push", calls)
        self.assertNotIn("gh pr ", calls)

    def test_wrong_identity_in_other_manifests_is_rejected_before_any_calls(self):
        for path in ("", ".locale.en-US"):
            for identifier, version in ((PACKAGE, "0.1.0"), ("wrong.Name", "1.2.3")):
                with self.subTest(path=path, identifier=identifier, version=version):
                    result, calls, _ = self.run_submit(True, (path, identifier, version))
                    self.assertNotEqual(result.returncode, 0)
                    self.assertIn("manifest", result.stderr)
                    self.assertEqual(calls, "")

    def test_complete_set_uses_snapshot_even_if_original_changes(self):
        result, calls, observed = self.run_submit(True)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("git checkout", calls)
        self.assertIn("Dry run:", result.stdout)
        self.assertEqual(observed, "version snapshot\n")


if __name__ == "__main__":
    unittest.main()
