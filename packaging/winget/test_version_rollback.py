import os
from pathlib import Path
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).with_name('submit-pr.sh')

class VersionRollbackTest(unittest.TestCase):
    def test_older_submission_cannot_replace_newer_pending_version(self):
        self.refuses_older(title_edited=False)

    def test_older_submission_cannot_replace_a_newer_pr_whose_title_was_edited(self):
        self.refuses_older(title_edited=True)

    def refuses_older(self, title_edited):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            (root / 'manifest').mkdir()
            (root / 'manifest' / "tnunamak.Clawmeter.yaml").write_text("version\n")
            (root / 'manifest' / "tnunamak.Clawmeter.locale.en-US.yaml").write_text("locale\n")
            (root / 'manifest' / 'tnunamak.Clawmeter.installer.yaml').write_text(
                'PackageIdentifier: tnunamak.Clawmeter\nPackageVersion: 1.2.9\n'
                'Installers:\n- Architecture: x64\n  InstallerUrl: https://github.com/tnunamak/clawmeter/releases/download/v1.2.9/ClawmeterSetup.exe\n'
                'ManifestType: installer\nManifestVersion: 1.6.0\n')
            gh = root / 'gh'
            gh.write_text('''#!/bin/bash
printf '%s\n' "$*" >> "$GH_CALL_LOG"
sha=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
path=manifests/t/tnunamak/Clawmeter/1.2.10/tnunamak.Clawmeter.installer.yaml
if [[ "$*" == *'.body'* ]]; then echo '<!-- clawmeter-winget-submit:v1 -->'; exit 0; fi
if [[ "$*" == *pulls/1/files* ]]; then echo "$path"; exit 0; fi
if [[ "$*" == *"contents/$path"* ]]; then printf 'PackageIdentifier: tnunamak.Clawmeter\\nPackageVersion: 1.2.10\\nManifestType: installer\\n'; exit 0; fi
if [[ "$*" == *contents/* ]]; then exit 0; fi
if [[ "$*" == *'.head.sha'* && "$*" != *'select('* ]]; then echo "$sha"; exit 0; fi
if [[ "$*" == *'.[0].number'* ]]; then echo 1; exit 0; fi
if [[ "$*" == *pulls* ]]; then
 [[ -n "$TITLE_EDITED" ]] && exit 0
 printf '1\\tNew version: tnunamak.Clawmeter version 1.2.10\\thttps://example.invalid/1\\tbranch-newer\\t%s\\n' "$sha"; exit 0
fi
exit 99
''')

            gh.chmod(0o755)
            git = root / 'git'
            git.write_text('#!/bin/bash\necho unsafe-git-called >&2; exit 99\n')
            git.chmod(0o755)
            env = {**os.environ, 'PATH': str(root) + ':' + os.environ['PATH'], 'WINGET_DRY_RUN': '1', 'WINGET_WORK_ROOT': str(root), 'GH_CALL_LOG': str(root / 'gh-calls.log'), 'TITLE_EDITED': '1' if title_edited else ''}
            env.pop('GH_TOKEN', None)
            r = subprocess.run(['bash', str(SCRIPT), 'v1.2.9', 'manifest'], cwd=root, env=env, capture_output=True, text=True, timeout=10)
            self.assertEqual(r.returncode, 1, r.stdout + r.stderr)
            self.assertIn('newer pending version', r.stderr)
            self.assertNotIn('unsafe-git-called', r.stderr)
            calls = (root / 'gh-calls.log').read_text().splitlines()
            self.assertTrue(any('pulls' in call for call in calls), calls)
            for call in calls:
                self.assertFalse(any(op in call for op in ['repo clone', 'pr edit', 'pr create', 'merge-upstream']), calls)


class PushLeaseTest(unittest.TestCase):
    """With no pull request visible, the push replaces the fork branch only as it was read: a branch made by someone else in between survives."""
    SHA = 'b' * 40

    def pushed(self, ref_stdout, ref_status):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            (root / 'manifest').mkdir()
            (root / 'manifest' / 'tnunamak.Clawmeter.yaml').write_text(
                'PackageIdentifier: tnunamak.Clawmeter\nPackageVersion: 1.2.9\n'
                'DefaultLocale: en-US\nManifestType: version\nManifestVersion: 1.6.0\n')
            (root / 'manifest' / 'tnunamak.Clawmeter.locale.en-US.yaml').write_text(
                'PackageIdentifier: tnunamak.Clawmeter\nPackageVersion: 1.2.9\n'
                'PackageLocale: en-US\nPublisher: Fixture Publisher\nPackageName: Clawmeter\n'
                'License: MIT\nShortDescription: Fixture for branch lease tests.\n'
                'ManifestType: defaultLocale\nManifestVersion: 1.6.0\n')
            (root / 'manifest' / 'tnunamak.Clawmeter.installer.yaml').write_text(
                'PackageIdentifier: tnunamak.Clawmeter\nPackageVersion: 1.2.9\n'
                'Installers:\n- Architecture: x64\n  InstallerUrl: https://github.com/tnunamak/clawmeter/releases/download/v1.2.9/ClawmeterSetup.exe\n'
                'ManifestType: installer\nManifestVersion: 1.6.0\n')
            gh = root / 'gh'
            gh.write_text('''#!/bin/bash
if [[ "$*" == *git/ref/heads/* ]]; then printf '%s\\n' "$REF_STDOUT"; exit "$REF_STATUS"; fi
exit 0
''')
            gh.chmod(0o755)
            git = root / 'git'
            git.write_text('''#!/bin/bash
printf '%s\\n' "$*" >> "$GIT_CALL_LOG"
[[ "$1 $2" == "diff --cached" ]] && exit 1
exit 0
''')
            git.chmod(0o755)
            env = {**os.environ, 'PATH': str(root) + ':' + os.environ['PATH'], 'WINGET_WORK_ROOT': str(root), 'WINGET_BRANCH': 'add-clawmeter-1.2.9',
                   'GIT_CALL_LOG': str(root / 'git-calls.log'), 'REF_STDOUT': ref_stdout, 'REF_STATUS': str(ref_status)}
            env['GH_TOKEN'] = 'stub'
            r = subprocess.run(['bash', str(SCRIPT), 'v1.2.9', 'manifest'], cwd=root, env=env, capture_output=True, text=True, timeout=10)
            log = root / 'git-calls.log'
            return r, [c for c in (log.read_text().splitlines() if log.exists() else []) if c.startswith('push ')]

    def test_a_branch_that_exists_is_pushed_over_only_as_it_was_read(self):
        r, pushes = self.pushed(self.SHA, 0)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertEqual(pushes, [f'push --force-with-lease=refs/heads/add-clawmeter-1.2.9:{self.SHA} origin add-clawmeter-1.2.9'])

    def test_a_branch_that_does_not_exist_is_created_only_if_it_still_does_not_exist(self):
        r, pushes = self.pushed('gh: Not Found (HTTP 404)', 1)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertEqual(pushes, ['push --force-with-lease=refs/heads/add-clawmeter-1.2.9: origin add-clawmeter-1.2.9'])

    def test_a_branch_lookup_that_failed_for_another_reason_stops_before_any_push(self):
        r, pushes = self.pushed('gh: HTTP 502', 1)
        self.assertEqual(r.returncode, 1, r.stdout + r.stderr)
        self.assertIn('could not read the fork branch head', r.stderr)
        self.assertEqual(pushes, [])


if __name__ == '__main__': unittest.main()
