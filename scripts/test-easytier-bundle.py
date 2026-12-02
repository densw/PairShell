"""Fail-closed Windows EasyTier packaging regressions; never installs a client."""
from pathlib import Path
import hashlib
import json
import os
import shutil
import subprocess
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[1]
SCRIPT = ROOT / 'scripts/package-windows-window.ps1'
REQUIRED = ('easytier-core.exe', 'licenses/easytier/LICENSE',
            'licenses/easytier/COPYING.LESSER', 'licenses/easytier/COPYING',
            'licenses/easytier/SOURCE.json', 'licenses/easytier/EasyTier-v2.6.4-source.tar.gz')


@unittest.skipUnless(os.name == 'nt', 'Windows PowerShell packaging regression')
class BundleValidation(unittest.TestCase):
    def setUp(self):
        self.work = tempfile.TemporaryDirectory(prefix='pairshell-bundle-test-')
        self.bundle = Path(self.work.name) / 'bundle'
        self.bundle.mkdir()
        for name in REQUIRED:
            file = self.bundle / name
            file.parent.mkdir(parents=True, exist_ok=True)
            file.write_bytes(b'MZfixture' if name.endswith('.exe') else b'license/source fixture')
        self.manifest = {'core_version': '2.6.4', 'files': {
            name: hashlib.sha256((self.bundle / name).read_bytes()).hexdigest()
            for name in REQUIRED}}

    def tearDown(self):
        self.work.cleanup()

    def invoke(self):
        (self.bundle / 'bundle-manifest.json').write_text(json.dumps(self.manifest), encoding='utf-8')
        shell = shutil.which('pwsh') or shutil.which('powershell')
        self.assertIsNotNone(shell, 'PowerShell is needed for Windows packaging tests')
        return subprocess.run([shell, '-NoProfile', '-NonInteractive', '-File', str(SCRIPT),
                               '-EasyTierBundleDir', str(self.bundle), '-ValidateEasyTierBundleOnly'],
                              capture_output=True, encoding='utf-8', errors='replace', timeout=20)

    def test_rejects_corrupted_binary_before_execution(self):
        self.manifest['files']['easytier-core.exe'] = '0' * 64
        result = self.invoke()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('EasyTier bundle hash mismatch', result.stdout + result.stderr)

    def test_rejects_unlisted_payload(self):
        (self.bundle / 'unexpected.dll').write_bytes(b'extra')
        result = self.invoke()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('EasyTier bundle contains unlisted files', result.stdout + result.stderr)

    def test_rejects_missing_license_and_source_material(self):
        (self.bundle / 'licenses/easytier/COPYING.LESSER').unlink()
        result = self.invoke()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('EasyTier bundle file is missing', result.stdout + result.stderr)

    def test_rejects_manifest_path_traversal(self):
        self.manifest['files']['../outside'] = '0' * 64
        result = self.invoke()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('Unsafe EasyTier bundle filename', result.stdout + result.stderr)

    def test_rejects_eager_driver_dependency_on_developer_machine(self):
        core = ROOT / '.tools/easytier-validation/bin/easytier-windows-x86_64/easytier-core.exe'
        if not core.is_file():
            self.skipTest('Original driver-dependent Core fixture is unavailable')
        shutil.copyfile(core, self.bundle / 'easytier-core.exe')
        self.manifest['files']['easytier-core.exe'] = hashlib.sha256(core.read_bytes()).hexdigest()
        result = self.invoke()
        self.assertNotEqual(result.returncode, 0, 'A local Npcap installation must not hide a required DLL')
        self.assertIn('packet.dll', result.stdout + result.stderr)

    def test_accepts_verified_real_core_without_starting_a_network(self):
        core = Path(os.environ.get('PAIRSHELL_TEST_EASYTIER_CORE',
                    ROOT / '.tools/easytier-validation/bin/easytier-windows-x86_64/easytier-core.exe'))
        if not core.is_file():
            self.skipTest('Real Core fixture is unavailable')
        shutil.copyfile(core, self.bundle / 'easytier-core.exe')
        self.manifest['files']['easytier-core.exe'] = hashlib.sha256(core.read_bytes()).hexdigest()
        result = self.invoke()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn('EASYTIER_BUNDLE_VERIFIED 2.6.4', result.stdout)


if __name__ == '__main__':
    unittest.main()
