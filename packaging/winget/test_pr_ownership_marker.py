"""Exercise WinGet submission with inert local command spies only."""
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).with_name("submit-pr.sh")
MARKER = "<!-- clawmeter-winget-submit:v1 -->"
PACKAGE = "tnunamak.Clawmeter"
FORK = "tnunamak/winget-pkgs"
HEAD = "a" * 40


def run_fixture(body=MARKER, listed=True, *, pending="1.2.2", candidate="1.2.3",
                title=None, changed=False, missing=False, symlink=False,
                dry_run=True, mutate=False):
    with tempfile.TemporaryDirectory() as directory:
        root = Path(directory)
        manifest = root / "input"
        manifest.mkdir()
        identity = f"PackageIdentifier: {PACKAGE}\nPackageVersion: {candidate}\n"
        (manifest / f"{PACKAGE}.yaml").write_text(identity + "ManifestType: version\n")
        locale = manifest / f"{PACKAGE}.locale.en-US.yaml"
        locale_bytes = identity + "PackageLocale: en-US\nManifestType: defaultLocale\n"
        if symlink:
            scratch = root / "synthetic-locale.yaml"
            scratch.write_text(locale_bytes)
            locale.symlink_to(scratch)
        else:
            locale.write_text(locale_bytes)
        (manifest / f"{PACKAGE}.installer.yaml").write_text(
            identity + "ManifestType: installer\n"
            "Installers:\n"
            "- Architecture: x64\n"
            "  InstallerUrl: https://example.invalid/Clawmeter/install.exe\n"
        )
        tools = root / "bin"
        tools.mkdir()
        (tools / "gh").write_text(r"""#!/bin/bash
printf 'gh %s\n' "$*" >> "$CALLS"
resource="$2"
if [[ "$resource" == --include ]]; then resource="$3"; fi
case "$resource" in
  */contents/manifests/t/tnunamak/Clawmeter)
    if [[ "$MUTATE" == 1 ]]; then
      printf 'do not copy this late edit\n' > "$LOCALE"
      printf 'fixture mutated locale\n' >> "$CALLS"
    fi
    ;;
  */pulls/42/files)
    printf 'manifests/t/tnunamak/Clawmeter/%s/tnunamak.Clawmeter.yaml\n' "$PENDING"
    ;;
  */contents/*"?ref="*)
    [[ "$MISSING" != 1 && "$2" == *"?ref=$HEAD_SHA" ]] || exit 1
    printf 'PackageIdentifier: tnunamak.Clawmeter\nPackageVersion: %s\nManifestType: version\n' "$PENDING"
    ;;
  */pulls/42)
    if [[ "$*" == *'.body // ""'* ]]; then
      printf '%s\n' "$PR_BODY"
    else
      next="$HEAD_SHA"
      if [[ "$CHANGED" == 1 && -f "$HEAD_READ" ]]; then next="$MOVED_SHA"; fi
      touch "$HEAD_READ"
      printf 'open\ttnunamak/winget-pkgs\tmanual-branch\t%s\n' "$next"
    fi
    ;;
  */pulls)
    if [[ "$*" == *--paginate* ]]; then
      if [[ "$LISTED" == 1 ]]; then
        if [[ "$*" == *'[.number, .title,'* ]]; then
          printf '42\t%s\thttps://example.invalid/pr/42\tmanual-branch\n' "$PR_TITLE"
        else
          printf '42\thttps://example.invalid/pr/42\tmanual-branch\n'
        fi
      fi
    else
      printf '42\n'
    fi
    ;;
esac
exit 0
""")
        (tools / "git").write_text(r"""#!/bin/bash
printf 'git %s\n' "$*" >> "$CALLS"
if [[ "$1" == add ]]; then
  grep -q 'PackageLocale: en-US' "$2/tnunamak.Clawmeter.locale.en-US.yaml" || exit 2
fi
[[ "$1" != diff ]]
""")
        for tool in tools.iterdir():
            tool.chmod(0o700)
        trace = root / "calls"
        env = dict(
            os.environ, PATH=f"{tools}:/usr/bin:/bin", CALLS=str(trace),
            GH_TOKEN="fake-only", LOCALE=str(locale), MUTATE=str(int(mutate)),
            PR_BODY=body, PR_TITLE=title or f"New version: {PACKAGE} version {pending}",
            LISTED=str(int(listed)), WINGET_BRANCH="manual-branch",
            PENDING=pending, CHANGED=str(int(changed)), MISSING=str(int(missing)),
            HEAD_SHA=HEAD, MOVED_SHA="b" * 40, HEAD_READ=str(root / "seen-head"),
            WINGET_DRY_RUN=str(int(dry_run)), WINGET_WORK_ROOT=str(root / "work"),
            WINGET_FORK_REPO=FORK, WINGET_UPSTREAM_REPO="microsoft/winget-pkgs",
        )
        run = subprocess.run(
            ["bash", str(SCRIPT), f"v{candidate}", str(manifest)],
            env=env, text=True, capture_output=True, check=False,
        )
        return run, trace.read_text() if trace.exists() else ""


class OwnershipMarkerTest(unittest.TestCase):
    def assert_refused_before_writes(self, run, calls):
        self.assertNotEqual(run.returncode, 0)
        self.assertIn("pull request not created by this script", run.stderr)
        for forbidden in ("git ", "gh repo clone", "gh pr ", "merge-upstream"):
            self.assertNotIn(forbidden, calls)

    def test_unmarked_matching_package_pr_is_not_adopted(self):
        self.assert_refused_before_writes(*run_fixture("Manually prepared"))

    def test_unmarked_pr_on_selected_head_is_not_updated(self):
        self.assert_refused_before_writes(*run_fixture("Other title", listed=False))

    def test_marked_pr_is_adopted_and_marker_is_preserved(self):
        run, calls = run_fixture("First paragraph\n" + MARKER + "\nOther details", dry_run=False)
        self.assertEqual(run.returncode, 0, run.stderr)
        self.assertIn("Reusing open WinGet PR #42", run.stdout)
        self.assertIn("git checkout -B manual-branch", calls)
        self.assertIn("gh pr edit 42", calls)
        self.assertIn(MARKER, calls)

    def test_marked_pr_dry_run_does_not_push_or_edit(self):
        run, calls = run_fixture()
        self.assertEqual(run.returncode, 0, run.stderr)
        self.assertIn("would push", run.stdout)
        self.assertNotIn("git push", calls)
        self.assertNotIn("gh pr edit", calls)


if __name__ == "__main__":
    unittest.main()
