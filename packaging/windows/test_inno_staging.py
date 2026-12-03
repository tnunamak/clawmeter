from collections import Counter
from pathlib import Path
import os
import subprocess
import tempfile
import time
import unittest

SCRIPT = Path(__file__).with_name('build-inno.ps1')

class InnoStagingTest(unittest.TestCase):
    def test_concurrent_build_keeps_own_executable(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            compiler = root / 'ISCC.exe'
            compiler.write_text('''#!/bin/bash
for arg in "$@"; do
 case "$arg" in /DSourceDir=*) stage="${arg#*=}";; /DOutputDir=*) out="${arg#*=}";; /DAppVersion=*) version="${arg#*=}";; esac
done
printf '%s' "$stage" > "$TEST_ROOT/stage-$version"
if [[ "$version" == A ]]; then
 touch "$TEST_ROOT/A-ready"
 for i in {1..200}; do [[ -f "$TEST_ROOT/B-done" ]] && break; sleep .05; done
 [[ -f "$TEST_ROOT/B-done" ]] || { echo 'second build never finished while the first was compiling' >&2; exit 97; }
fi
cp "$stage/clawmeter.exe" "$out/ClawmeterSetup.exe"
if [[ "$version" == B ]]; then touch "$TEST_ROOT/B-done"; fi
''')
            compiler.chmod(0o755)
            for version in ['A', 'B']:
                (root / f'{version}.exe').write_text(version)
            def command(version):
                return ['pwsh', '-NoProfile', '-File', str(SCRIPT), '-BinaryPath', str(root / f'{version}.exe'),
                        '-Version', version, '-OutputDir', str(root / version), '-CompilerPath', str(compiler)]
            env = {**os.environ, 'TEST_ROOT': str(root)}
            a = subprocess.Popen(command('A'), env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
            try:
                deadline = time.monotonic() + 15
                while not (root / 'A-ready').exists() and a.poll() is None and time.monotonic() < deadline:
                    time.sleep(.05)
                self.assertTrue((root / 'A-ready').exists(), 'first build did not reach compiler')
                b = subprocess.run(command('B'), env=env, capture_output=True, text=True, timeout=20)
                self.assertEqual(b.returncode, 0, b.stdout + b.stderr)
                stdout, stderr = a.communicate(timeout=20)
                self.assertEqual(a.returncode, 0, stdout + stderr)
                self.assertEqual((root / 'A/ClawmeterSetup.exe').read_text(), 'A')
                self.assertEqual((root / 'B/ClawmeterSetup.exe').read_text(), 'B')
                self.assertNotEqual((root / 'stage-A').read_text(), (root / 'stage-B').read_text(), 'builds shared a staging directory')
                self.assertFalse(Path((root / 'stage-A').read_text()).exists(), 'first staging directory leaked')
                self.assertFalse(Path((root / 'stage-B').read_text()).exists(), 'second staging directory leaked')
            finally:
                if a.poll() is None: a.kill()
                a.communicate()

class InnoTemplateTest(unittest.TestCase):
    def section(self, name):
        template = SCRIPT.with_name('clawmeter.iss').read_text(encoding='utf-8')
        start = template.split(f'[{name}]\n', 1)[1]
        return start.split('\n[', 1)[0].splitlines()

    def test_start_menu_shortcut_starts_the_installed_tray(self):
        shortcut = next(line for line in self.section('Icons') if 'Parameters: "tray"' in line)
        self.assertIn(r'Filename: "{app}\clawmeter.exe"', shortcut)
        self.assertIn(r'IconFilename: "{app}\clawmeter.ico"', shortcut)

    def test_every_tray_launch_line_is_exactly_the_intended_three(self):
        # Whole file, exact multiset: a duplicate [Icons]/[Run] section, an
        # extra Registry startup entry, or a changed target/flags/Tasks on
        # any tray launch changes this counter and fails.
        template = SCRIPT.with_name('clawmeter.iss').read_text(encoding='utf-8')
        launches = Counter(
            line for line in template.splitlines()
            if 'tray' in line
        )
        self.assertEqual(launches, Counter([
            r'Name: "{group}\Clawmeter"; Filename: "{app}\clawmeter.exe"; Parameters: "tray"; IconFilename: "{app}\clawmeter.ico"',
            r'Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "Clawmeter"; ValueData: """{app}\clawmeter.exe"" tray"; Flags: uninsdeletevalue; Tasks: startup',
            r'Filename: "{app}\clawmeter.exe"; Parameters: "tray"; Description: "Launch Clawmeter"; Flags: nowait postinstall skipifsilent',
        ]))

    def test_postinstall_tray_launch_is_optional_and_skipped_in_silent_setup(self):
        launch = next(line for line in self.section('Run') if 'Parameters: "tray"' in line)
        flags = launch.split('Flags: ', 1)[1].split()
        self.assertIn('postinstall', flags)
        self.assertIn('skipifsilent', flags)


class InnoArtifactContractTest(unittest.TestCase):
    def test_builder_checks_the_artifact_name_declared_by_inno(self):
        iss = SCRIPT.with_name("clawmeter.iss").read_text(encoding="utf-8")
        output_names = [
            line.split("=", 1)[1].strip()
            for line in iss.splitlines()
            if line.startswith("OutputBaseFilename=")
        ]
        self.assertEqual(len(output_names), 1, "Inno should declare one artifact basename")
        build = SCRIPT.read_text(encoding="utf-8")
        self.assertIn(f'$setup = Join-Path $out.FullName "{output_names[0]}.exe"', build)
        self.assertIn("Test-Path $setup", build)

    def test_install_version_uses_the_builder_argument_and_has_a_dev_fallback(self):
        iss = SCRIPT.with_name("clawmeter.iss").read_text(encoding="utf-8").splitlines()
        fallback = iss.index("#ifndef AppVersion")
        self.assertEqual(iss[fallback + 1:fallback + 3], [
            '#define AppVersion "0.0.0-dev"', "#endif",
        ])
        self.assertIn("AppVersion={#AppVersion}", iss)
        self.assertIn('"/DAppVersion=$versionValue"', SCRIPT.read_text(encoding="utf-8"))


if __name__ == '__main__': unittest.main()
