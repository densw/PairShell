"""Collect and verify existing build artifacts; never installs an application."""
from pathlib import Path
import argparse
import io
import json
import plistlib
import re
import shutil
import struct
import tarfile
import zipfile
from release_signing import MANIFEST, sha256_file as sha, sign_release

def main():
    p = argparse.ArgumentParser()
    p.add_argument('--version', default='1.1.15')
    p.add_argument('--output', type=Path, help='Flat release directory (default: dist)')
    p.add_argument('--signing-key', type=Path)
    p.add_argument('--signing-public-key', type=Path)
    args = p.parse_args()
    if (args.signing_key is None) != (args.signing_public_key is None):
        p.error('provide both --signing-key and --signing-public-key')
    assert re.fullmatch(r'\d+\.\d+\.\d+',args.version)
    root=Path(__file__).resolve().parents[1];binary=root/'bin';v=args.version
    release=(args.output if args.output is not None else root/'dist').resolve()
    assert not release.exists(), 'Release output already exists'
    windows=binary/f'PairShell-{v}-Windows-x64'
    assert {f.name for f in windows.iterdir()}=={'PairShell.Customer.exe','PairShell.Merchant.exe','Uninstall.exe','使用说明.txt','runtime'}
    assert sha(windows/'runtime/PairShellBackend.exe')==sha(binary/'pairshell-windows-amd64.exe')
    bundled=json.loads((windows/'runtime/easytier-bundle.json').read_text(encoding='utf-8-sig'))
    assert bundled['core_version']=='2.6.4'
    for name,digest in bundled['files'].items():
        assert name=='easytier-core.exe' or name.startswith('licenses/easytier/')
        assert '..' not in Path(name).parts and not Path(name).is_absolute()
        assert sha(windows/'runtime'/name)==digest
    for role in ['Customer','Merchant']:
        installer=binary/f'PairShell-{v}-Windows-x64-{role}-Setup.exe'
        assert installer.read_bytes()[:2]==b'MZ'
    for suffix in ['Windows-x64.zip','macOS-universal.zip']:
        with zipfile.ZipFile(binary/f'PairShell-{v}-{suffix}') as z:
            assert z.testzip() is None
            assert not any(n.startswith('/') or '..' in Path(n).parts for n in z.namelist())
            if suffix.startswith('macOS'):
                props=plistlib.loads(z.read('PairShell.app/Contents/Info.plist'))
                assert props['CFBundleShortVersionString']==v
                assert props['CFBundleIdentifier']=='org.pairshell.desktop'
                for name in ['Contents/MacOS/PairShellCustomer','Contents/Helpers/PairShellBackend','Contents/Helpers/easytier-core']:
                    path='PairShell.app/'+name;data=z.read(path)
                    assert data[:4]==bytes.fromhex('cafebabe')
                    count=struct.unpack_from('>I',data,4)[0]
                    assert count==2
                    assert {struct.unpack_from('>I',data,8+20*i)[0] for i in range(count)}=={0x01000007,0x0100000c}
                    assert z.getinfo(path).external_attr>>16&0o111==0o111
                core=z.read('PairShell.app/Contents/Helpers/easytier-core')
                core_meta=json.loads(z.read('PairShell.app/Contents/Resources/licenses/easytier/BUNDLED.json'))
                import hashlib
                assert hashlib.sha256(core).hexdigest()==core_meta['signed_core_sha256']
                assert z.getinfo('PairShell.app/Contents/Resources/licenses/easytier/EasyTier-v2.6.4-source.tar.gz').file_size>0
    dmg=binary/f'PairShell-{v}-macOS-universal.dmg'
    with dmg.open('rb') as f:
        f.seek(-512,2)
        assert f.read(4)==b'koly', 'Mac distribution must be a real UDIF DMG'
    release.mkdir()
    for suffix in ['Windows-x64.zip','Windows-x64-Customer-Setup.exe','Windows-x64-Merchant-Setup.exe','macOS-universal.dmg']:
        shutil.copyfile(binary/f'PairShell-{v}-{suffix}',release/f'PairShell-{v}-{suffix}')
    for arch in ['amd64','arm64']:
        output=release/f'PairShell-{v}-Linux-{arch}.tar.gz'
        core_bundle=root/'.tools/easytier-bundle'/f'linux-{arch}'
        core_manifest=json.loads((core_bundle/'bundle-manifest.json').read_text(encoding='utf-8'))
        assert core_manifest['core_version']=='2.6.4'
        files={'pairshell':(binary/f'pairshell-linux-{arch}').read_bytes(),'pairshelld':(binary/f'pairshelld-linux-{arch}').read_bytes(),'THIRD_PARTY_NOTICES.md':(root/'docs/THIRD_PARTY_NOTICES.md').read_bytes()}
        for name,digest in core_manifest['files'].items():
            assert name=='easytier-core' or name.startswith('licenses/easytier/')
            assert '..' not in Path(name).parts and not Path(name).is_absolute()
            assert sha(core_bundle/name)==digest
            files[name]=(core_bundle/name).read_bytes()
        files['easytier-bundle.json']=(core_bundle/'bundle-manifest.json').read_bytes()
        with tarfile.open(output,'w:gz') as tar:
            for name,data in files.items():
                info=tarfile.TarInfo(name);info.size=len(data);info.mode=0o755 if name in ['pairshell','pairshelld','easytier-core'] else 0o644;tar.addfile(info,io.BytesIO(data))
        with tarfile.open(output) as tar:
            assert tar.extractfile('pairshell').read()==files['pairshell']
            assert tar.extractfile('pairshelld').read()==files['pairshelld']
    report={'version':v,'checks':{'zip_crc':True,'windows_shared_backend_matches_build':True,'windows_root_files':4,'mac_app_count':1,'mac_distribution':'UDIF DMG','mac_architectures':['x86_64','arm64'],'mac_executable_bits':True,'linux_archive_contents':True,'bundled_easytier_core':'2.6.4','bundled_easytier_source_and_licenses':True},'not_verified':['Windows install/uninstall execution','macOS native startup, DMG mounting, Gatekeeper and migration to a second Mac','Apple Developer ID notarization','Live remote session end-to-end acceptance for this release']}
    (release/'verification.json').write_text(json.dumps(report,ensure_ascii=False,indent=2)+'\n',encoding='utf-8')
    (release/MANIFEST).write_text(''.join(sha(f)+'  '+f.name+'\n' for f in sorted(release.iterdir()) if f.is_file()),encoding='utf-8')
    if args.signing_key is not None:
        try:
            sign_release(release, args.signing_key, args.signing_public_key)
        except (OSError, ValueError) as error:
            p.exit(1, f'Release signing failed: {error}\n')
    print('RELEASE_READY',release)

if __name__=='__main__':main()
