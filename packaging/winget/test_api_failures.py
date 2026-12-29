import os
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parent

class ApiFailureTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.cwd = Path(self.temp.name)
        (self.cwd / "manifest").mkdir()
        for name in ("", ".installer", ".locale.en-US"):
            (self.cwd / "manifest" / f"tnunamak.Clawmeter{name}.yaml").write_text("fixture\n")
        gh = self.cwd / "gh"
        gh.write_text("""#!/bin/bash
if [[ "$*" == *contents/* ]]; then
  if [[ "${LOOKUP_CODE:-200}" != 200 ]]; then
    echo "HTTP/2.0 $LOOKUP_CODE"; exit 1
  fi
  echo 'HTTP/2.0 200'; exit 0
fi
if [[ "$*" == 'pr list'* ]]; then exit 7; fi
if [[ "$*" == *pulls* ]]; then
  if [[ "${SUBMIT_FIXTURE:-}" == 1 ]]; then exit 0; fi
  exit 7
fi
if [[ "$*" == "repo clone "* && "${SUBMIT_FIXTURE:-}" == 1 ]]; then exit 0; fi
exit 99
""")
        gh.chmod(0o755)
        self.env = {**os.environ, "PATH": str(self.cwd) + ":" + os.environ["PATH"], "WINGET_DRY_RUN": "1"}
        self.env.pop("GH_TOKEN", None)

    def run_script(self, name, *args, code="200"):
        return subprocess.run(["bash", str(ROOT / name), *args], cwd=self.cwd,
                              env={**self.env, "LOOKUP_CODE": code}, text=True, capture_output=True, timeout=10)

    def test_cleanup_pr_list_failure_is_not_empty_success(self):
        r = self.run_script("close-superseded-first-package-prs.sh", "--dry-run")
        self.assertNotEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertNotIn("No open superseded", r.stdout)

    def test_cleanup_requires_exact_head_repository(self):
        gh = self.cwd / "gh"
        gh.write_text("""#!/bin/bash
case "$1 $2" in
  'api --include') echo 'HTTP/2.0 200' ;;
  'pr list')
    printf '%s\\t%s\\t%s\\t%s\\n' 12 'New package: tnunamak.Clawmeter version foreign' 'https://example.test/12' fixture
    printf '%s\\t%s\\t%s\\t%s\\n' 13 'New package: tnunamak.Clawmeter version match' 'https://example.test/13' fixture
    printf '%s\\t%s\\t%s\\t%s\\n' 14 'New package: tnunamak.Clawmeter version unknown' 'https://example.test/14' fixture ;;
  'api repos/example/upstream/pulls/12') echo 'other/fork' ;;
  'api repos/example/upstream/pulls/13') echo 'fixture/fork' ;;
  'api repos/example/upstream/pulls/14') : ;; # null head repo, jq emits nothing
  *) exit 99 ;;
esac
""")
        self.env.update(WINGET_FORK_REPO="fixture/fork", WINGET_UPSTREAM_REPO="example/upstream")
        r = self.run_script("close-superseded-first-package-prs.sh", "--dry-run")
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertEqual([line for line in r.stdout.splitlines() if line.startswith("Dry run: would close ")],
                         ["Dry run: would close https://example.test/13"])

    def test_cleanup_head_lookup_failure_is_nonzero_and_does_not_close_that_pr(self):
        gh = self.cwd / "gh"
        gh.write_text("""#!/bin/bash
case "$1 $2" in
  'api --include') echo 'HTTP/2.0 200' ;;
  'pr list')
    printf '%s\\t%s\\t%s\\t%s\\n' 12 'New package: tnunamak.Clawmeter version unknown' 'https://example.test/12' fixture
    printf '%s\\t%s\\t%s\\t%s\\n' 13 'New package: tnunamak.Clawmeter version match' 'https://example.test/13' fixture ;;
  'api repos/example/upstream/pulls/12') exit 7 ;;
  'api repos/example/upstream/pulls/13') echo 'fixture/fork' ;;
  'pr close') echo 'unexpected close'; exit 99 ;;
  *) exit 99 ;;
esac
""")
        self.env.update(WINGET_FORK_REPO="fixture/fork", WINGET_UPSTREAM_REPO="example/upstream")
        r = self.run_script("close-superseded-first-package-prs.sh", "--dry-run")
        self.assertNotEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertIn("Skipping PR #12", r.stderr)
        self.assertNotIn("would close https://example.test/12", r.stdout)
        self.assertIn("would close https://example.test/13", r.stdout)
        self.assertNotIn("unexpected close", r.stdout)

    def test_cleanup_lookup_failure_is_not_absence(self):
        for code in ["401", "429", "503"]:
            with self.subTest(code=code):
                r = self.run_script("close-superseded-first-package-prs.sh", "--dry-run", code=code)
                self.assertNotEqual(r.returncode, 0, r.stdout + r.stderr)
                self.assertNotIn("not accepted", r.stdout)

    def test_confirmed_missing_package_still_skips_cleanup(self):
        r = self.run_script("close-superseded-first-package-prs.sh", "--dry-run", code="404")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("not accepted", r.stdout)

    def test_submit_lookup_failure_aborts_before_pr_lookup(self):
        r = self.run_script("submit-pr.sh", "v1.2.3", "manifest", code="503")
        self.assertEqual(r.returncode, 2, r.stdout + r.stderr)
        self.assertIn("upstream package lookup failed", r.stderr)

    def test_submit_rejects_nonrelease_tags_before_checking_manifests(self):
        for tag in ("1.2.3", "v1.2", "v1.2.3-preview"):
            with self.subTest(tag=tag):
                r = self.run_script("submit-pr.sh", tag, "missing")
                self.assertEqual(r.returncode, 2)
                self.assertIn("tag must look like", r.stderr)

    def test_submit_rejects_ambiguous_dry_run_values(self):
        for value in ("01", "1.0", " 1"):
            with self.subTest(value=value):
                self.env["WINGET_DRY_RUN"] = value
                r = self.run_script("submit-pr.sh", "v1.2.3", "manifest")
                self.assertEqual(r.returncode, 2)
                self.assertIn("WINGET_DRY_RUN must be 0 or 1", r.stderr)

    def test_submit_requires_clawmeter_name_and_release_asset(self):
        package = "tnunamak.Clawmeter"
        release = "https://github.com/tnunamak/clawmeter/releases/download/v1.2.3/ClawmeterSetup.exe"
        manifest = self.cwd / "manifest"
        identity = f"PackageIdentifier: {package}\nPackageVersion: 1.2.3\n"
        (manifest / f"{package}.yaml").write_text(identity)
        for name, url, error in (
            ("Fixture App", release, "manifest package"),
            ("Clawmeter", release.replace("/v1.2.3/", "/v1.2.2/"), "release asset"),
            ("Clawmeter", release.replace("github.com", "example.invalid"), "release asset"),
            ("Clawmeter", release.replace("ClawmeterSetup.exe", "other.exe"), "release asset"),
        ):
            with self.subTest(name=name, url=url):
                (manifest / f"{package}.locale.en-US.yaml").write_text(identity + f"PackageName: {name}\n")
                (manifest / f"{package}.installer.yaml").write_text(
                    identity + f"Installers:\n- Architecture: x64\n  InstallerUrl: {url}\nManifestType: installer\n"
                )
                r = self.run_script("submit-pr.sh", "v1.2.3", "manifest")
                self.assertEqual(r.returncode, 1)
                self.assertIn(error, r.stderr)

    def test_submit_dry_run_uses_installer_from_manifest(self):
        self.env.update(SUBMIT_FIXTURE="1", WINGET_WORK_ROOT=str(self.cwd / "work"))
        installer = "https://github.com/tnunamak/clawmeter/releases/download/v1.2.3/clawmeter-windows-amd64.exe"
        (self.cwd / "manifest" / "tnunamak.Clawmeter.yaml").write_text("version\n")
        (self.cwd / "manifest" / "tnunamak.Clawmeter.locale.en-US.yaml").write_text("locale\n")
        (self.cwd / "manifest" / "tnunamak.Clawmeter.installer.yaml").write_text(
            "Installers:\n  - Architecture: x64\n    InstallerUrl: " + installer + "\n"
        )
        git = self.cwd / "git"
        git.write_text('#!/bin/bash\nif [[ "$*" == "diff --cached --quiet" ]]; then exit 1; fi\nexit 0\n')
        git.chmod(0o755)
        r = self.run_script("submit-pr.sh", "v1.2.3", "manifest")
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertIn(f"- Installer: {installer}", r.stdout)
        self.assertNotIn("ClawmeterSetup.exe", r.stdout)


    def test_submit_refuses_ambiguous_inspected_installer_url_instead_of_printing_a_pr_body(self):
        self.env.update(SUBMIT_FIXTURE="1", WINGET_WORK_ROOT=str(self.cwd / "work"))
        installer = self.cwd / "manifest" / "tnunamak.Clawmeter.installer.yaml"
        installer.write_text(
            "PackageIdentifier: tnunamak.Clawmeter\nPackageVersion: 1.2.3\n"
            "Installers:\n- Architecture: x64\n"
            "  InstallerUrl: https://github.com/tnunamak/clawmeter/releases/download/v1.2.3/ClawmeterSetup.exe\n"
            "- Architecture: arm64\n"
            "  InstallerUrl: https://github.com/tnunamak/clawmeter/releases/download/v1.2.3/clawmeter-windows-amd64.exe\n"
            "ManifestType: installer\n"
        )
        git = self.cwd / "git"
        git.write_text('#!/bin/bash\nif [[ "$*" == "diff --cached --quiet" ]]; then exit 1; fi\nexit 0\n')
        git.chmod(0o755)
        r = self.run_script("submit-pr.sh", "v1.2.3", "manifest")
        self.assertEqual(r.returncode, 1, r.stdout + r.stderr)
        self.assertIn("invalid or ambiguous", r.stderr)
        self.assertNotIn("PR body:", r.stdout)

    def test_submit_accepts_the_generated_manifest_layout(self):
        self.env.update(SUBMIT_FIXTURE="1", WINGET_WORK_ROOT=str(self.cwd / "work"))
        installer = "https://github.com/tnunamak/clawmeter/releases/download/v1.2.3/clawmeter-windows-amd64.exe"
        (self.cwd / "manifest" / "tnunamak.Clawmeter.yaml").write_text("version\n")
        (self.cwd / "manifest" / "tnunamak.Clawmeter.locale.en-US.yaml").write_text("locale\n")
        (self.cwd / "manifest" / "tnunamak.Clawmeter.installer.yaml").write_text(
            "PackageIdentifier: tnunamak.Clawmeter\nPackageVersion: 1.2.3\n"
            "Installers:\n- Architecture: x64\n  InstallerUrl: " + installer + "\n"
            "ManifestType: installer\nManifestVersion: 1.6.0\n"
        )
        git = self.cwd / "git"
        git.write_text('#!/bin/bash\nif [[ "$*" == "diff --cached --quiet" ]]; then exit 1; fi\nexit 0\n')
        git.chmod(0o755)
        r = self.run_script("submit-pr.sh", "v1.2.3", "manifest")
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertIn(f"- Installer: {installer}", r.stdout)
        self.assertNotIn("ClawmeterSetup.exe", r.stdout)


if __name__ == "__main__":
    unittest.main()
