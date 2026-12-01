"""Check pinned pending versions and snapshot isolation with local fake tools."""
import unittest

from test_pr_ownership_marker import HEAD, PACKAGE, run_fixture


class PendingVersionTest(unittest.TestCase):
    def assert_no_write(self, run, calls, why):
        self.assertNotEqual(run.returncode, 0, run.stdout)
        self.assertIn(why, run.stderr)
        for command in ("git ", "gh repo clone", "gh pr edit", "merge-upstream"):
            self.assertNotIn(command, calls)

    def test_lower_title_does_not_hide_higher_manifest_version(self):
        self.assert_no_write(*run_fixture(
            candidate="1.0.0", pending="2.0.0", title=f"New version: {PACKAGE} version 0.0.1",
            dry_run=False), "newer pending version 2.0.0")

    def test_unrecognizable_title_on_selected_branch_still_checks_manifest(self):
        self.assert_no_write(*run_fixture(
            candidate="1.0.0", pending="2.0.0", title="Review ready", listed=False,
            dry_run=False), "newer pending version 2.0.0")

    def test_newer_version_uses_the_pinned_head_as_the_push_lease(self):
        run, calls = run_fixture(candidate="2.0.0", pending="1.0.0", dry_run=False)
        self.assertEqual(run.returncode, 0, run.stderr)
        self.assertIn(f"tnunamak.Clawmeter.yaml?ref={HEAD}", calls)
        self.assertIn(f"git push --force-with-lease=refs/heads/manual-branch:{HEAD}", calls)

    def test_head_move_before_comparison_refuses(self):
        self.assert_no_write(*run_fixture(changed=True, dry_run=False), "head changed")

    def test_local_symlink_is_refused_before_any_external_read(self):
        run, calls = run_fixture(symlink=True, dry_run=False)
        self.assert_no_write(run, calls, "non-symlink manifest")
        self.assertEqual(calls, "")

    def test_pending_manifest_failure_refuses(self):
        self.assert_no_write(*run_fixture(missing=True, dry_run=False), "pending version manifest")

    def test_source_changes_after_snapshot_its_contents_are_not_copied(self):
        run, calls = run_fixture(mutate=True)
        self.assertEqual(run.returncode, 0, run.stderr)
        self.assertIn("fixture mutated locale", calls)
        self.assertIn("git add ", calls)


if __name__ == "__main__":
    unittest.main()
