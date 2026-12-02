"""Verify the manifest Windows actually consumes, without running/elevating an EXE."""
import argparse
import ctypes
from ctypes import wintypes
from pathlib import Path
import xml.etree.ElementTree as ET


def execution_level(path):
    kernel = ctypes.WinDLL('kernel32', use_last_error=True)
    kernel.LoadLibraryExW.argtypes = [wintypes.LPCWSTR, wintypes.HANDLE, wintypes.DWORD]
    kernel.LoadLibraryExW.restype = wintypes.HMODULE
    kernel.FindResourceW.argtypes = [wintypes.HMODULE, ctypes.c_void_p, ctypes.c_void_p]
    kernel.FindResourceW.restype = wintypes.HANDLE
    kernel.SizeofResource.argtypes = [wintypes.HMODULE, wintypes.HANDLE]
    kernel.SizeofResource.restype = wintypes.DWORD
    kernel.LoadResource.argtypes = [wintypes.HMODULE, wintypes.HANDLE]
    kernel.LoadResource.restype = wintypes.HANDLE
    kernel.LockResource.argtypes = [wintypes.HANDLE]
    kernel.LockResource.restype = ctypes.c_void_p
    kernel.FreeLibrary.argtypes = [wintypes.HMODULE]
    module = kernel.LoadLibraryExW(str(Path(path).resolve()), None, 0x02 | 0x20)
    if not module:
        raise ctypes.WinError(ctypes.get_last_error())
    try:
        resource = kernel.FindResourceW(module, 1, 24)  # CREATEPROCESS_MANIFEST_RESOURCE_ID, RT_MANIFEST
        if not resource:
            raise AssertionError(f'{path}: embedded application manifest missing')
        size = kernel.SizeofResource(module, resource)
        loaded = kernel.LoadResource(module, resource)
        data = kernel.LockResource(loaded)
        if not size or not data:
            raise ctypes.WinError(ctypes.get_last_error())
        manifest = ET.fromstring(ctypes.string_at(data, size).rstrip(b'\0'))
        level = manifest.find('.//{urn:schemas-microsoft-com:asm.v3}requestedExecutionLevel')
        assert level is not None, f'{path}: UAC execution level missing'
        assert level.get('uiAccess') == 'false', f'{path}: unexpected uiAccess privilege'
        return level.get('level')
    finally:
        kernel.FreeLibrary(module)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('executables', nargs='+', type=Path)
    args = parser.parse_args()
    for executable in args.executables:
        actual = execution_level(executable)
        assert actual == 'requireAdministrator', f'{executable}: expected requireAdministrator, got {actual}'
        print(f'{executable.name}: embedded administrator manifest PASS')
