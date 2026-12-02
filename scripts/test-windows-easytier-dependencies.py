"""Reject eager packet-capture/driver dependencies in the Windows No TUN helper."""
from pathlib import Path
import argparse
from pe_imports import imported_dlls


def check_core(path):
    imports = imported_dlls(path)
    forbidden = {'packet.dll', 'wpcap.dll', 'wintun.dll', 'windivert.dll'}
    found = sorted(name for name in imports if name.lower() in forbidden)
    if found:
        raise ValueError('No TUN Core eagerly requires external driver DLLs: ' + ', '.join(found))
    return imports


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('core', type=Path)
    args = parser.parse_args()
    imports = check_core(args.core)
    print('Windows No TUN Core: no eager packet-capture/driver DLL dependencies PASS')
    print('DLL imports: ' + ', '.join(imports))
