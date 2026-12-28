from pathlib import Path
import os
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).with_name('generate.sh')

class UpdateDefaultTest(unittest.TestCase):
    def test_generated_silent_installs_select_updates(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            asset = root / 'ClawmeterSetup.exe'
            asset.write_bytes(b'fixture executable')
            subprocess.run(['bash', str(SCRIPT), 'v1.2.3'], cwd=root,
                           env={**os.environ, 'WINGET_ASSET_PATH': str(asset)}, check=True, capture_output=True, timeout=10)
            manifest = (root / 'packaging/winget/out/manifests/t/tnunamak/Clawmeter/1.2.3/tnunamak.Clawmeter.installer.yaml').read_text()
            switches = [line for line in manifest.splitlines() if line.strip().startswith(('Silent:', 'SilentWithProgress:'))]
            self.assertEqual(len(switches), 2)
            for line in switches:
                self.assertIn('/TASKS=addtopath,updates', line)

    def test_a_tag_that_is_no_version_is_refused_before_anything_is_removed(self):
        for tag in ('v../../../../kept', 'foo', 'v1.2', 'v1.2.3/..', '1.2.3'):
            with self.subTest(tag=tag), tempfile.TemporaryDirectory() as d:
                root = Path(d)
                asset = root / 'ClawmeterSetup.exe'
                asset.write_bytes(b'fixture executable')
                kept = root / 'packaging/winget/out/kept/file'
                kept.parent.mkdir(parents=True)
                kept.write_text('stays')
                (root / 'packaging/winget/out/manifests/t/tnunamak/Clawmeter').mkdir(parents=True)
                done = subprocess.run(['bash', str(SCRIPT), tag], cwd=root, text=True,
                                      env={**os.environ, 'WINGET_ASSET_PATH': str(asset)}, capture_output=True, timeout=10)
                self.assertEqual(done.returncode, 2)
                self.assertIn('must look like v1.2.3', done.stderr)
                self.assertTrue(kept.is_file())

if __name__ == '__main__': unittest.main()
