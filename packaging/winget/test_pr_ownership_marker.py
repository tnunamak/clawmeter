"""Exercise WinGet ownership checks with local command spies only."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


SCRIPT = Path(__file__).with_name("submit-pr.sh")
MARKER = "<!-- clawmeter-winget-submit:v1 -->"


class OwnershipMarkerTest(unittest.TestCase):
    def run_fixture(self, body, listed=True, *, title=None, branch="manual-branch", head="manual-branch",
                    fork="tnunamak/winget-pkgs", pending="1.2.2"):
        if title is None:
            title = f"New version: tnunamak.Clawmeter version {pending}"
        listing = [{
            "number": 42, "title": title, "body": body, "html_url": "https://example.invalid/pr/42",
            "head": {"ref": head, "sha": "a" * 40, "repo": {"full_name": fork}},
        }] if listed else []
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            manifest = root / "input"
            manifest.mkdir()
            (manifest / "tnunamak.Clawmeter.yaml").write_text("version\n")
            (manifest / "tnunamak.Clawmeter.locale.en-US.yaml").write_text("locale\n")
            (manifest / "tnunamak.Clawmeter.installer.yaml").write_text(
                "PackageIdentifier: tnunamak.Clawmeter\nPackageVersion: 1.2.3\nManifestType: installer\nInstallers:\n"
                "- Architecture: x64\n"
                "  InstallerUrl: https://github.com/tnunamak/clawmeter/releases/download/v1.2.3/clawmeter-windows-amd64.exe\n"
            )
            tools = root / "bin"
            tools.mkdir()
            (tools / "gh").write_text("""#!/bin/bash
printf 'gh %s\\n' "$*" >> "$CALLS"
case "$2" in
  */pulls/42/files) echo "manifests/t/tnunamak/Clawmeter/${PENDING}/tnunamak.Clawmeter.installer.yaml" ;;
  */contents/manifests/t/tnunamak/Clawmeter/*)
    if [[ "$2" == *'?ref=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa' ]]; then
      printf 'PackageIdentifier: tnunamak.Clawmeter\\nPackageVersion: %s\\nManifestType: installer\\n' "$PENDING"
    fi ;;
  */pulls/42)
    if [[ "$*" == *.head.sha* ]]; then echo aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa; else printf '%s\\n' "$PR_BODY"; fi ;;
  */pulls)
    if [[ "$*" == *--paginate* ]]; then
      while [[ $# -gt 1 && "$1" != --jq ]]; do shift; done
      [[ "$1" == --jq ]] || exit 11
      exec jq -r "$2" <<<"$LIST_JSON"
    elif [[ "$PR_FORK" == tnunamak/winget-pkgs && "$*" == *"head=tnunamak:${PR_HEAD} "* ]]; then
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
                PR_BODY=body, LIST_JSON=json.dumps(listing), PENDING=pending,
                PR_HEAD=head, PR_FORK=fork, WINGET_BRANCH=branch, WINGET_FORK_REPO="tnunamak/winget-pkgs",
                WINGET_UPSTREAM_REPO="microsoft/winget-pkgs",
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

    def test_edited_title_on_another_branch_blocks_older_submission(self):
        run, calls = self.run_fixture(
            f"Updated description\n{MARKER}\nOther details", title="Edited title",
            branch="candidate", head="other-branch", pending="1.2.4",
        )
        self.assertNotEqual(run.returncode, 0)
        self.assertIn("refusing to replace newer pending version 1.2.4 with 1.2.3", run.stderr)
        self.assertIn("?ref=" + "a" * 40, calls)
        for forbidden in ("git ", "gh repo clone", "gh pr ", "merge-upstream"):
            self.assertNotIn(forbidden, calls)

    def test_edited_title_on_selected_branch_fallback_verifies_newer_release(self):
        run, calls = self.run_fixture(MARKER, listed=False, pending="1.2.4")
        self.assertIn("refusing to replace newer pending version 1.2.4 with 1.2.3", run.stderr)
        self.assertIn("?ref=" + "a" * 40, calls)
        self.assertNotIn("git ", calls)

    def test_edited_title_with_older_version_on_other_branch_can_be_reused(self):
        run, calls = self.run_fixture(MARKER, title="Edited title", branch="candidate", head="other-branch")
        self.assertEqual(run.returncode, 0, run.stderr)
        self.assertIn("Reusing open WinGet PR #42", run.stdout)
        self.assertIn("git checkout -B other-branch", calls)

    def test_inline_marker_and_other_forks_do_not_enter_listing(self):
        for body, fork in [
            (f"Quoted: {MARKER}", "tnunamak/winget-pkgs"),
            ("Manually prepared", "elsewhere/winget-pkgs"),
            (MARKER, "elsewhere/winget-pkgs"),
        ]:
            with self.subTest(body=body, fork=fork):
                run, calls = self.run_fixture(
                    body, title="Edited title", branch="candidate", head="other-branch", fork=fork, pending="1.2.4",
                )
                self.assertEqual(run.returncode, 0, run.stderr)
                self.assertNotIn("/pulls/42", calls)
                self.assertNotIn("Reusing open WinGet PR #42", run.stdout)


if __name__ == "__main__":
    unittest.main()
