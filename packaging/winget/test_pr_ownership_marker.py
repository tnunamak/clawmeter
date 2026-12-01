"""Exercise WinGet ownership checks with local command spies only."""
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


SCRIPT = Path(__file__).with_name("submit-pr.sh")
MARKER = "<!-- clawmeter-winget-submit:v1 -->"


class OwnershipMarkerTest(unittest.TestCase):
    def run_fixture(self, body, listed=True):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            manifest = root / "input"
            manifest.mkdir()
            (manifest / "tnunamak.Clawmeter.yaml").write_text("version\n")
            (manifest / "tnunamak.Clawmeter.locale.en-US.yaml").write_text("locale\n")
            (manifest / "tnunamak.Clawmeter.installer.yaml").write_text(
                "Installers:\n"
                "- Architecture: x64\n"
                "  InstallerUrl: https://github.com/tnunamak/clawmeter/releases/download/v1.2.3/clawmeter-windows-amd64.exe\n"
            )
            tools = root / "bin"
            tools.mkdir()
            (tools / "gh").write_text("""#!/bin/bash
printf 'gh %s\\n' "$*" >> "$CALLS"
case "$2" in
  */pulls/42/files) echo manifests/t/tnunamak/Clawmeter/1.2.2/tnunamak.Clawmeter.installer.yaml ;;
  */contents/manifests/t/tnunamak/Clawmeter/1.2.2/*) printf 'PackageIdentifier: tnunamak.Clawmeter\\nPackageVersion: 1.2.2\\nManifestType: installer\\n' ;;
  */pulls/42)
    if [[ "$*" == *.head.sha* ]]; then echo aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa; else printf '%s\\n' "$PR_BODY"; fi ;;
  */pulls)
    if [[ "$*" == *--paginate* ]]; then
      if [[ "$LISTED" == 1 ]]; then
        printf '42\\tNew version: tnunamak.Clawmeter version 1.2.2\\thttps://example.invalid/pr/42\\tmanual-branch\\taaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\\n'
      fi
    else
      printf '42\\n'
    fi ;;
esac
exit 0
""")
            (tools / "git").write_text(
                '#!/bin/bash\nprintf "git %s\\n" "$*" >> "$CALLS"\n[[ $1 != diff ]]\n'
            )
            for tool in tools.iterdir():
                tool.chmod(0o700)
            trace = root / "calls"
            env = dict(
                os.environ, PATH=f"{tools}:/usr/bin:/bin", CALLS=str(trace),
                PR_BODY=body, LISTED="1" if listed else "0", WINGET_BRANCH="manual-branch",
                WINGET_DRY_RUN="1", WINGET_WORK_ROOT=str(root / "work"),
            )
            run = subprocess.run(
                ["bash", str(SCRIPT), "v1.2.3", str(manifest)],
                env=env, text=True, capture_output=True, check=False,
            )
            return run, trace.read_text()

    def assert_refused_before_writes(self, run, calls):
        self.assertNotEqual(run.returncode, 0)
        self.assertIn("pull request not created by this script", run.stderr)
        for forbidden in ("git ", "gh repo clone", "gh pr ", "merge-upstream"):
            self.assertNotIn(forbidden, calls)

    def test_unmarked_matching_package_pr_is_not_adopted(self):
        self.assert_refused_before_writes(*self.run_fixture("Manually prepared"))

    def test_unmarked_pr_on_selected_head_is_not_updated(self):
        self.assert_refused_before_writes(*self.run_fixture("Other title", listed=False))

    def test_marked_pr_is_adopted_and_marker_is_preserved(self):
        run, calls = self.run_fixture("First paragraph\n" + MARKER + "\nOther details")
        self.assertEqual(run.returncode, 0, run.stderr)
        self.assertIn("Reusing open WinGet PR #42", run.stdout)
        self.assertIn("git checkout -B manual-branch", calls)
        self.assertIn(MARKER, run.stdout)
        self.assertNotIn("git push", calls)


if __name__ == "__main__":
    unittest.main()
