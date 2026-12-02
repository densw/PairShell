"""Read-only/extraction integration checks; does not run either installer."""
from pathlib import Path
import argparse
import hashlib
import json
import re
import subprocess
import tempfile
import zipfile
import shutil
import time
from build_tools import find_tool

parser=argparse.ArgumentParser();parser.add_argument('--version',default='1.1.15');parser.add_argument('--easytier-bundle-dir',type=Path);args=parser.parse_args()
root=Path(__file__).resolve().parents[1]
bundle=args.easytier_bundle_dir or root/'.tools/easytier-bundle/windows-x64'
manifest_path=bundle/'bundle-manifest.json'
manifest=json.loads(manifest_path.read_text(encoding='utf-8-sig'))
assert manifest['core_version']=='2.6.4'
required={'easytier-core.exe','licenses/easytier/LICENSE','licenses/easytier/COPYING.LESSER','licenses/easytier/COPYING','licenses/easytier/SOURCE.json','licenses/easytier/EasyTier-v2.6.4-source.tar.gz'}
assert required.issubset(manifest['files']), 'EasyTier source/license material is incomplete'
for name,expected in manifest['files'].items():
    assert not Path(name).is_absolute() and '..' not in Path(name).parts and '\\' not in name, 'Unsafe bundled path'
    assert hashlib.sha256((bundle/name).read_bytes()).hexdigest()==expected, 'Input bundle hash mismatch: '+name
seven=find_tool('7z', '7zip/7z.exe')
backend=root/f'bin/PairShell-{args.version}-Windows-x64/runtime/PairShellBackend.exe'
digest=lambda p:hashlib.sha256(p.read_bytes()).digest()

def remove_fixture(stage):
    # Windows can retain an image-file sharing lock briefly after --version
    # exits (for example during executable scanning). Do not hide a lasting lock.
    deadline=time.monotonic()+3
    while True:
        try:
            shutil.rmtree(stage)
            return
        except PermissionError as error:
            if error.winerror!=32 or time.monotonic()>=deadline:
                raise
            time.sleep(0.1)
with zipfile.ZipFile(root/f'bin/PairShell-{args.version}-Windows-x64.zip') as archive:
    assert archive.read('Uninstall.exe')[:2]==b'MZ', 'Portable package needs a real uninstall EXE'
    assert archive.read('runtime/.pairshell-portable')==b'PairShell portable', 'Portable uninstall must have its own directory marker'
    assert json.loads(archive.read('runtime/easytier-bundle.json'))==manifest, 'Portable EasyTier manifest differs from verified inputs'
    for name,expected in manifest['files'].items():
        assert hashlib.sha256(archive.read('runtime/'+name)).hexdigest()==expected, 'Portable EasyTier payload mismatch: '+name
print('Portable package: uninstall EXE and ownership marker PASS')
print('Portable EasyTier: verified Core, license/source materials and bundle manifest PASS')
for role in ['Customer','Merchant']:
    installer=root/f'bin/PairShell-{args.version}-Windows-x64-{role}-Setup.exe'
    assert installer.is_file(), f'Missing separate {role} installer'
    stage=Path(tempfile.mkdtemp(prefix='pairshell-installer-test-'))
    subprocess.run([str(seven),'x',str(installer),'-o'+str(stage),'-y'],check=True,stdout=subprocess.DEVNULL)
    subprocess.run(['python', str(root/'scripts/test-windows-elevation.py'), str(installer), str(stage/'PairShell.exe'), str(stage/'runtime/PairShell.exe'), str(stage/'Uninstall.exe')], check=True)
    assert (stage/'PairShell.exe').read_bytes()[:2]==b'MZ', 'Both installers must expose the same PairShell.exe name'
    assert not list(stage.glob('PairShell.*.exe')), 'Installed EXE names must not contain role suffixes'
    subprocess.run(['powershell.exe','-NoProfile','-NonInteractive','-File',str(root/'scripts/test-launcher-default.ps1'),'-Executable',str(stage/'PairShell.exe'),'-ExpectedRole',role.lower()],check=True)
    assert (stage/'Uninstall.exe').read_bytes()[:2]==b'MZ', 'Missing uninstall EXE'
    assert not (stage/'runtime/.pairshell-portable').exists(), 'Installed-role payload must not masquerade as portable'
    assert digest(stage/'runtime/PairShellBackend.exe')==digest(backend), 'Wrong shared backend'
    assert digest(stage/'runtime/PairShell.exe')==digest(root/f'bin/PairShell-{args.version}-Windows-x64/runtime/PairShell.exe'), 'Wrong native core'
    assert json.loads((stage/'runtime/easytier-bundle.json').read_text(encoding='utf-8-sig'))==manifest, 'Wrong EasyTier manifest'
    for name,expected in manifest['files'].items():
        assert hashlib.sha256((stage/'runtime'/name).read_bytes()).hexdigest()==expected, 'Installer EasyTier payload mismatch: '+name
    core_version=subprocess.check_output([str(stage/'runtime/easytier-core.exe'),'--version'],text=True,encoding='utf-8').strip()
    assert re.match(r'^easytier-core\s+'+re.escape(manifest['core_version'])+r'(?:-|\s|$)',core_version), 'Wrong bundled Core version'
    remove_fixture(stage)
    print(role+': installer payload PASS')
source=(root/'native/windows/installer.nsi').read_text(encoding='utf-8')
assert 'Function .onVerifyInstDir' not in source, 'Must not reject parent folders during browse'
assert 'nsDialogs::SelectFolderDialog' in source
assert '${NSD_SetText} $DirectoryInput "$InstallBase\\"' in source, 'Browse result must immediately update the path field'
assert 'StrCpy $InstallBase "$InstallBase\\PairShell"' in source
assert 'StrCpy $INSTDIR $InstallBase' in source
assert '$InstallBase\\@ROLE@' not in source, 'No role subdirectory is permitted'
print('Directory selection: shared PairShell target and immediate browse-field update PASS')
