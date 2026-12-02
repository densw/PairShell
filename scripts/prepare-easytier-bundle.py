"""Prepare pinned upstream Core binaries and source/license materials for packaging.

Downloads only official, immutable inputs; verifies every input before use.
Does not install software or change network configuration.
"""
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
import argparse
import hashlib
import json
import os
import shutil
import urllib.request
import uuid
import zipfile

VERSION = '2.6.4'
COMMIT = '8428a89d2dabc94c97d370ec607c6ca142473626'
ASSETS = {
    'windows-x64': ('windows-x86_64', '27af91e270e554709b048bd32327fefd2dfce5062ae1e8701af7550c6f525f84'),
    'macos-arm64': ('macos-aarch64', '4be1882d1aa36d31c1d6ba0596f2cf8a097e371f8da124212324b2e0f8df7e4b'),
    'macos-x64': ('macos-x86_64', '89fc28a6e6995259d76ce3f11775220e8a21c760e94df91a6a9db30a69b6982e'),
    'linux-amd64': ('linux-x86_64', '61b659eaedba658fa66fe47d17e1426cdd77e5d02fa15fed447bb4357c09dfd6'),
    'linux-arm64': ('linux-aarch64', 'f533ec25a7ea714e09f645615012200278058525795cc3bb690ff011aec1a70f'),
}
SOURCE = f'EasyTier-v{VERSION}-source.tar.gz'
MATERIALS = {
    'LICENSE': (f'https://raw.githubusercontent.com/EasyTier/EasyTier/{COMMIT}/LICENSE', 'e3a994d82e644b03a792a930f574002658412f62407f5fee083f2555c5f23118'),
    'COPYING.LESSER': ('https://www.gnu.org/licenses/lgpl-3.0.txt', 'e3a994d82e644b03a792a930f574002658412f62407f5fee083f2555c5f23118'),
    'COPYING': ('https://www.gnu.org/licenses/gpl-3.0.txt', '3972dc9744f6499f0f9b2dbf76696f2ae7ad8af9b23dde66d6af86c9dfb36986'),
    SOURCE: (f'https://codeload.github.com/EasyTier/EasyTier/tar.gz/{COMMIT}', '37fb83c61d16e5a1a88354eb96d0caf526748ffd92364ac22ffad09316bb337c'),
}


def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def fetch(cache, name, url, digest):
    dest = cache / name
    if dest.is_file():
        if sha(dest) != digest:
            raise ValueError(f'Cached input hash mismatch: {name}')
        return dest
    temp = cache / (name + '.download-' + uuid.uuid4().hex)
    try:
        req = urllib.request.Request(url, headers={'User-Agent': 'PairShell-build'})
        with urllib.request.urlopen(req, timeout=120) as response, temp.open('xb') as out:
            shutil.copyfileobj(response, out)
        if sha(temp) != digest:
            raise ValueError(f'Upstream input hash mismatch: {name}')
        os.replace(temp, dest)
    finally:
        temp.unlink(missing_ok=True)
    return dest


def manifest(folder):
    files = {p.relative_to(folder).as_posix(): sha(p) for p in sorted(folder.rglob('*'))
             if p.is_file() and p.name != 'bundle-manifest.json'}
    (folder / 'bundle-manifest.json').write_text(
        json.dumps({'core_version': VERSION, 'files': files}, indent=2) + '\n', encoding='utf-8')


def prepare(root):
    root = root.resolve()
    cache = root / 'downloads'
    cache.mkdir(parents=True, exist_ok=True)
    tasks = [(name, url, digest) for name, (url, digest) in MATERIALS.items()]
    for _, (target, digest) in ASSETS.items():
        name = f'easytier-{target}-v{VERSION}.zip'
        tasks.append((name, f'https://github.com/EasyTier/EasyTier/releases/download/v{VERSION}/{name}', digest))
    with ThreadPoolExecutor(max_workers=4) as pool:
        list(pool.map(lambda item: fetch(cache, *item), tasks))
    provenance = {'name': 'EasyTier Core', 'version': VERSION, 'commit': COMMIT,
                  'upstream': 'https://github.com/EasyTier/EasyTier',
                  'source_url': MATERIALS[SOURCE][0], 'source_sha256': MATERIALS[SOURCE][1],
                  'license': 'LGPL-3.0', 'modifications': 'Unmodified official binaries; macOS slices are combined and ad-hoc signed during packaging.',
                  'build_instructions': 'See the included exact upstream source README and Cargo.lock; cargo build --release -p easytier.',
                  'assets': {target: {'archive': f'easytier-{value[0]}-v{VERSION}.zip', 'sha256': value[1]} for target, value in ASSETS.items()}}
    for target, (upstream, _) in ASSETS.items():
        folder = root / target
        legal = folder / 'licenses' / 'easytier'
        legal.mkdir(parents=True, exist_ok=True)
        for name in MATERIALS:
            shutil.copyfile(cache / name, legal / name)
        (legal / 'SOURCE.json').write_text(json.dumps(provenance, indent=2) + '\n', encoding='utf-8')
        binary = 'easytier-core.exe' if target.startswith('windows') else 'easytier-core'
        with zipfile.ZipFile(cache / f'easytier-{upstream}-v{VERSION}.zip') as archive:
            entries = [n for n in archive.namelist() if Path(n).name == binary]
            if len(entries) != 1:
                raise ValueError(f'Expected exactly one Core: {target}')
            (folder / binary).write_bytes(archive.read(entries[0]))
        (folder / binary).chmod(0o755)
        manifest(folder)
    combined = root / 'macos-universal'
    combined.mkdir(exist_ok=True)
    shutil.copytree(root / 'macos-arm64' / 'licenses', combined / 'licenses', dirs_exist_ok=True)
    for target, name in [('macos-arm64', 'easytier-core-arm64'), ('macos-x64', 'easytier-core-x86_64')]:
        shutil.copyfile(root / target / 'easytier-core', combined / name)
    manifest(combined)
    print('Prepared pinned Core bundles:', root)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', type=Path, default=Path(__file__).resolve().parents[1] / '.tools' / 'easytier-bundle')
    prepare(parser.parse_args().output)
