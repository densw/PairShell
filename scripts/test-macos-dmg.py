"""Check DMG independently with 7-Zip and compare the extracted signed bundle."""
from pathlib import Path
import argparse
import hashlib
import json
import plistlib
import struct
import subprocess
import tempfile
import zipfile
import shutil
from verify_macho_signature import verify_binary
from build_tools import find_tool

p=argparse.ArgumentParser();p.add_argument('--version',default='1.1.15');args=p.parse_args()
root=Path(__file__).resolve().parents[1]
seven=find_tool('7z', '7zip/7z.exe')
dmg=root/f'bin/PairShell-{args.version}-macOS-universal.dmg'
with dmg.open('rb') as f:
    f.seek(-512,2);assert f.read(4)==b'koly'
subprocess.run([str(seven),'t',str(dmg)],check=True,stdout=subprocess.DEVNULL)
listing=subprocess.check_output([str(seven),'l','-slt','-sccUTF-8',str(dmg)]).decode('utf-8').replace('\r\n','\n')
assert 'Method = HFS+' in listing
assert any('Path = ' in block and block.split('Path = ',1)[1].splitlines()[0].replace('\\','/').split('/')[-1]=='Applications'
           and 'Mode = lrwxr-xr-x' in block for block in listing.split('\n\n'))
assert listing.count('Mode = -rwxr-xr-x')==3, 'Native shell, backend and bundled EasyTier Core must remain executable'
app_paths=[line.removeprefix('Path = ').replace('\\','/') for line in listing.splitlines()
           if line.startswith('Path = ') and line.removeprefix('Path = ').replace('\\','/').split('/')[-1]=='PairShell.app']
assert len(app_paths)==1, 'DMG must contain exactly one native App'
stage=Path(tempfile.mkdtemp(prefix='pairshell-dmg-test-'))
subprocess.run([str(seven),'x',str(dmg),'-o'+str(stage),app_paths[0]+'/*','-r','-y'],check=True,stdout=subprocess.DEVNULL)
apps=list(stage.rglob('PairShell.app'))
assert len(apps)==1, 'DMG must contain exactly one native App'
app=apps[0]
with zipfile.ZipFile(root/f'bin/PairShell-{args.version}-macOS-universal.zip') as archive:
    for name in archive.namelist():
        if name.startswith('PairShell.app/') and not name.endswith('/'):
            assert hashlib.sha256((app.parent/name).read_bytes()).digest()==hashlib.sha256(archive.read(name)).digest(),name
assert plistlib.loads((app/'Contents/Info.plist').read_bytes())['CFBundleShortVersionString']==args.version
verify_binary(app/'Contents/MacOS/PairShellCustomer',app)
verify_binary(app/'Contents/Helpers/PairShellBackend')
core=app/'Contents/Helpers/easytier-core'
assert core.is_file(), 'No manual installation: EasyTier Core must be inside the App'
verify_binary(core)
data=core.read_bytes()
assert data[:4]==bytes.fromhex('cafebabe'), 'Bundled Core must be a universal Mach-O'
count=struct.unpack_from('>I',data,4)[0]
assert count==2 and {struct.unpack_from('>I',data,8+20*i)[0] for i in range(count)}=={0x01000007,0x0100000c}, 'Bundled Core must support Intel and Apple Silicon'
legal=app/'Contents/Resources/licenses/easytier'
assert legal.is_dir() and any(legal.iterdir()), 'Bundled Core needs its license and source materials'
assert any('license' in file.name.lower() or 'copying' in file.name.lower() for file in legal.iterdir()), 'Missing EasyTier license text'
assert any(file.name.endswith('.tar.gz') for file in legal.iterdir()), 'Missing pinned EasyTier source archive'
assert any(file.suffix=='.json' for file in legal.iterdir()), 'Missing EasyTier source provenance metadata'
metadata=json.loads((legal/'BUNDLED.json').read_text(encoding='utf-8'))
assert metadata['signed_core_sha256']==hashlib.sha256(data).hexdigest(), 'Bundled Core changed after signing'
assert metadata['core_version'].startswith('easytier-core 2.6.4'), 'Unexpected bundled Core release'
shutil.rmtree(stage)
print('DMG: PASS (UDIF CRC, HFS+, Applications link, three executable modes, bundle hashes, signatures and bundled Core source materials)')
