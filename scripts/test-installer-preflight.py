"""Exercise real NSIS upgrade preflight without touching an installed app."""
from pathlib import Path
import ctypes
from ctypes import wintypes
import os
import re
import shutil
import stat
import subprocess
import tempfile
import time
from build_tools import find_tool

root = Path(__file__).resolve().parents[1]
source = (root / 'native/windows/installer.nsi').read_text(encoding='utf-8')
functions = '\n'.join(
    re.search(r'^Function ' + name + r'\r?\n.*?^FunctionEnd', source, re.M | re.S).group()
    for name in ['CheckInstallFile', 'CheckInstallFiles', 'RequireWritableInstall']
)
stage = Path(tempfile.mkdtemp(prefix='pairshell-preflight-'))
target = stage / 'PairShell'
runtime = target / 'runtime'
runtime.mkdir(parents=True)
first = target / 'PairShell.exe'
locked = runtime / 'PairShell.exe'
first.write_bytes(b'old launcher')
locked.write_bytes(b'old runtime')
paths = ['PairShell.exe', 'runtime\\PairShell.exe', 'new\\nested\\payload.txt', 'Uninstall.exe', '.pairshell-install']
checks = ''.join('Push "$INSTDIR\\' + name + '"\nCall CheckInstallFile\nStrCmp $PathError "" +2\nReturn\n' for name in paths)
(stage / 'install-check-files.nsh').write_text(checks, encoding='utf-8-sig')
script = '''Unicode true
!include "FileFunc.nsh"
RequestExecutionLevel user
SilentInstall silent
Var PathError
OutFile "''' + str(stage / 'probe.exe') + '''"
''' + functions + '''
Section
StrCpy $INSTDIR "''' + str(target) + '''"
Call RequireWritableInstall
FileOpen $8 "$INSTDIR\\PairShell.exe" w
FileWrite $8 "new launcher"
FileClose $8
SetOutPath "$INSTDIR\\new\\nested"
FileOpen $8 "$INSTDIR\\new\\nested\\payload.txt" w
FileWrite $8 "new payload"
FileClose $8
SectionEnd
'''
(stage / 'probe.nsi').write_text(script, encoding='utf-8-sig')
subprocess.run([find_tool('makensis', 'nsis/nsis-3.13/makensis.exe'), '/V2', str(stage / 'probe.nsi')], check=True)
kernel = ctypes.WinDLL('kernel32', use_last_error=True)
kernel.CreateFileW.argtypes = [wintypes.LPCWSTR, wintypes.DWORD, wintypes.DWORD, ctypes.c_void_p, wintypes.DWORD, wintypes.DWORD, wintypes.HANDLE]
kernel.CreateFileW.restype = wintypes.HANDLE
kernel.CloseHandle.argtypes = [wintypes.HANDLE]
handle = kernel.CreateFileW(str(locked), 0x80000000, 0, None, 3, 0x80, None)
assert handle != wintypes.HANDLE(-1).value, ctypes.get_last_error()
try:
    result = subprocess.run([str(stage / 'probe.exe')], timeout=30)
    assert result.returncode != 0, 'locked runtime must stop silent upgrade'
    assert first.read_bytes() == b'old launcher', 'must not partially overwrite earlier payload files'
    assert not (target / 'new').exists(), 'must not start creating payload directories'
finally:
    kernel.CloseHandle(handle)
assert locked.read_bytes() == b'old runtime'

locked.chmod(stat.S_IREAD)
try:
    result = subprocess.run([str(stage / 'probe.exe')], timeout=30)
    assert result.returncode != 0, 'read-only payload must stop upgrade'
    assert first.read_bytes() == b'old launcher'
finally:
    locked.chmod(stat.S_IREAD | stat.S_IWRITE)

# A writable existing EXE is insufficient if another target directory is denied.
guard = target / 'new'
guard.mkdir()
sid = re.search(rb'S-\d-\d+(?:-\d+)+', subprocess.check_output(['whoami', '/user', '/fo', 'csv', '/nh'])).group().decode('ascii')
subprocess.run(['icacls', str(guard), '/deny', '*' + sid + ':(W)'], check=True, stdout=subprocess.DEVNULL)
try:
    result = subprocess.run([str(stage / 'probe.exe')], timeout=30)
    assert result.returncode == 32, 'unwritable payload parent must stop upgrade'
    assert first.read_bytes() == b'old launcher'
    assert not (guard / 'nested').exists()
finally:
    subprocess.run(['icacls', str(guard), '/remove:d', '*' + sid], check=True, stdout=subprocess.DEVNULL)

# Also reproduce the exact screenshot condition: an executable image is live.
helper = stage / 'running.cs'
ready = stage / 'running.ready'
helper.write_text('using System; using System.IO; using System.Threading; class Probe { static void Main(string[] a) { File.WriteAllText(a[0], "ready"); Thread.Sleep(30000); } }', encoding='utf-8')
csc = Path(os.environ['WINDIR']) / 'Microsoft.NET/Framework64/v4.0.30319/csc.exe'
subprocess.run([str(csc), '/nologo', '/target:exe', '/out:' + str(locked), str(helper)], check=True)
image = locked.read_bytes()
running = subprocess.Popen([str(locked), str(ready)], creationflags=subprocess.CREATE_NO_WINDOW)
try:
    deadline = time.monotonic() + 10
    while not ready.exists() and time.monotonic() < deadline:
        time.sleep(0.02)
    assert ready.exists(), 'fixture executable did not start'
    result = subprocess.run([str(stage / 'probe.exe')], timeout=30)
    assert result.returncode == 32, 'running image must block upgrade before extraction'
    assert first.read_bytes() == b'old launcher'
    assert locked.read_bytes() == image
finally:
    running.terminate()
    running.wait(timeout=10)

result = subprocess.run([str(stage / 'probe.exe')], timeout=30)
assert result.returncode == 0, 'retry after unlocking must succeed'
assert first.read_bytes() == b'new launcher'
assert (target / 'new/nested/payload.txt').read_bytes() == b'new payload'
assert locked.read_bytes() == image, 'checking access must not truncate a file'
assert 'Call RequireWritableInstall' in source.split('Section "PairShell"', 1)[1].split('File /r', 1)[0]
assert 'AllowSkipFiles off' in source, 'an extraction race must not offer Ignore'

# Compile the complete installer as well, using only fixture payloads/outputs.
package = stage / 'payload'
package.mkdir()
(package / 'fixture.txt').write_text('fixture', encoding='utf-8')
(stage / 'uninstall-files.nsh').write_text('Delete "$INSTDIR\\fixture.txt"\n', encoding='utf-8-sig')
full = source.replace('@VERSION@', '1.1.3').replace('@OUTPUT@', str(stage / 'full-setup.exe')).replace('@ICON@', str(root / 'assets/brand/pairshell.ico')).replace('@PACKAGE@', str(package)).replace('@ROLE@', 'Customer').replace('@LABEL@', '客户端').replace('@PROCESS_GUARD@', str(stage / 'probe.exe')).replace('@NETWORK_PERMISSIONS@', str(stage / 'probe.exe'))
(stage / 'full.nsi').write_text(full, encoding='utf-8-sig')
subprocess.run([find_tool('makensis', 'nsis/nsis-3.13/makensis.exe'), '/V2', str(stage / 'full.nsi')], check=True)
assert (stage / 'full-setup.exe').read_bytes().startswith(b'MZ')
shutil.rmtree(stage)
print('Installer preflight: PASS (sharing lock, running EXE, read-only file, denied directory, zero partial payload writes, retry, nested paths, full NSIS compile)')
