"""Exercise the install process guard using isolated WinForms fixtures."""
from pathlib import Path
import os
import re
import shutil
import subprocess
import tempfile
import time
from build_tools import find_tool

root = Path(__file__).resolve().parents[1]
csc = Path(os.environ['WINDIR']) / 'Microsoft.NET/Framework64/v4.0.30319/csc.exe'
stage = Path(tempfile.mkdtemp(prefix='pairshell-process-guard-'))
processes = []

def compile_cs(source, output):
    subprocess.run([str(csc), '/nologo', '/target:winexe', '/reference:System.Windows.Forms.dll', '/out:' + str(output), str(source)], check=True)

def run_guard(mode, target, timeout=25):
    return subprocess.run([str(stage / 'guard.exe'), mode, str(target)], timeout=timeout).returncode

def start_gui(target, ignore=False, hidden=False):
    runtime = target / 'runtime'
    runtime.mkdir(parents=True)
    executable = runtime / 'PairShell.exe'
    shutil.copyfile(stage / 'fixture.exe', executable)
    ready = target / 'ready'
    mode = 'ignore' if ignore else 'hidden' if hidden else 'close'
    proc = subprocess.Popen([str(executable), str(ready), mode], creationflags=subprocess.CREATE_NO_WINDOW)
    processes.append(proc)
    end = time.monotonic() + 10
    while not ready.exists() and time.monotonic() < end:
        assert proc.poll() is None, 'fixture exited before startup'
        time.sleep(0.02)
    assert ready.exists(), 'fixture window did not start'
    return proc

try:
    compile_cs(root / 'native/windows/InstallProcessGuard.cs', stage / 'guard.exe')
    fixture = stage / 'fixture.cs'
    fixture.write_text('''using System; using System.IO; using System.Threading; using System.Windows.Forms;
class Fixture {
 [STAThread] static void Main(string[] args) {
  if(args[1] == "backend") { File.WriteAllText(args[0], "ready"); while(!File.Exists(args[2])) Thread.Sleep(20); return; }
  Form form = new Form(); form.Text = "PairShell guard fixture"; form.ShowInTaskbar = false;
  form.Shown += delegate { if(args[1] == "hidden") form.Hide(); File.WriteAllText(args[0], "ready"); };
  if(args[1] == "ignore") form.FormClosing += delegate(object sender, FormClosingEventArgs e) { e.Cancel = true; };
  else form.FormClosing += delegate { File.WriteAllText(args[0] + ".closed", "closed"); };
  Application.Run(form);
 }
}''', encoding='utf-8')
    compile_cs(fixture, stage / 'fixture.exe')
    target = stage / 'target'
    other = stage / 'unrelated'
    unrelated = start_gui(other)
    assert run_guard('--check', target) == 0
    # Compile the production startup functions against an isolated target. Only
    # the user choice is simulated; discovery and graceful shutdown stay real.
    source = (root / 'native/windows/installer.nsi').read_text(encoding='utf-8')
    init = re.search(r'^Function \.onInit\r?\n.*?^FunctionEnd', source, re.M | re.S).group()
    # Keep registry-based upgrade discovery away from the real installation.
    # The fixture's explicit InstallDir remains authoritative.
    init = re.sub(r'^ ReadRegStr \$0 HK(?:LM|CU) .*$', ' StrCpy $0 \"\"', init, flags=re.M)
    prepare = re.search(r'^Function PrepareInstallProcesses\r?\n.*?^FunctionEnd', source, re.M | re.S).group()
    nsi_target = stage / 'startup-target'
    startup = start_gui(nsi_target)
    for choice in ['silent', 'cancel', 'confirm']:
        sentinel = stage / (choice + '.done')
        test_init, test_prepare = init, prepare
        if choice != 'silent':
            # Simulate an interactive launch before the wizard is shown, then
            # return the fixture to silent mode after its startup hook finishes.
            test_init = test_init.replace(' Call PrepareInstallProcesses', ' SetSilent normal\n Call PrepareInstallProcesses\n SetSilent silent')
            test_prepare = re.sub(r'^ MessageBox MB_OKCANCEL.*$', ' Goto cancel' if choice == 'cancel' else ' ; user selected OK', test_prepare, flags=re.M)
            test_prepare = re.sub(r'^ MessageBox MB_RETRYCANCEL.*$', ' Goto cancel', test_prepare, flags=re.M)
        script = ('Unicode true\n!include "FileFunc.nsh"\nRequestExecutionLevel user\nSilentInstall silent\nVar InstallBase\nInstallDir "' + str(nsi_target) + '"\nOutFile "' + str(stage / (choice + '.exe')) + '"\n' + test_init + '\n' + test_prepare + '\nSection\nFileOpen $9 "' + str(sentinel) + '" w\nFileWrite $9 "payload reached"\nFileClose $9\nSectionEnd\n')
        script = script.replace('@PROCESS_GUARD@', str(stage / 'guard.exe'))
        nsi = stage / (choice + '.nsi')
        nsi.write_text(script, encoding='utf-8-sig')
        subprocess.run([find_tool('makensis', 'nsis/nsis-3.13/makensis.exe'), '/V2', str(nsi)], check=True)
        result = subprocess.run([str(stage / (choice + '.exe'))], timeout=25)
        if choice == 'confirm':
            assert result.returncode == 0 and sentinel.exists(), 'confirmed shutdown must finish before payload begins'
            startup.wait(timeout=5)
        else:
            assert result.returncode == 32 and not sentinel.exists(), 'silent/cancel must stop before payload begins'
            assert startup.poll() is None, 'silent/cancel must leave the client running'
        assert unrelated.poll() is None
    # With the app now stopped, the unmodified silent startup path can proceed.
    assert subprocess.run([str(stage / 'silent.exe')], timeout=5).returncode == 0
    assert (stage / 'silent.done').exists()
    # Windowless backends must get time to observe the UI's graceful shutdown.
    backend_target = stage / 'with-backend'
    with_backend = start_gui(backend_target)
    backend_exe = backend_target / 'runtime/PairShellBackend.exe'
    shutil.copyfile(stage / 'fixture.exe', backend_exe)
    backend_ready = backend_target / 'backend.ready'
    backend = subprocess.Popen([str(backend_exe), str(backend_ready), 'backend', str(backend_target / 'ready.closed')], creationflags=subprocess.CREATE_NO_WINDOW)
    processes.append(backend)
    deadline = time.monotonic() + 5
    while not backend_ready.exists() and time.monotonic() < deadline:
        time.sleep(0.02)
    assert backend_ready.exists()
    assert run_guard('--check', backend_target) == 10
    assert run_guard('--close', backend_target) == 0
    with_backend.wait(timeout=5)
    backend.wait(timeout=5)
    hidden_target = stage / 'hidden-window'
    hidden = start_gui(hidden_target, hidden=True)
    assert run_guard('--check', hidden_target) == 10
    assert run_guard('--close', hidden_target) == 0, 'hidden titled main window must close gracefully'
    hidden.wait(timeout=5)
    assert run_guard('--close', target) == 0
    assert unrelated.poll() is None, 'same-name process outside target must remain running'
    running = start_gui(target)
    assert run_guard('--check', target) == 10, 'running exact target must be detected'
    assert running.poll() is None, 'check/cancel path must not stop the client'
    assert run_guard('--close', target) == 0, 'normal GUI must close gracefully'
    running.wait(timeout=5)
    assert unrelated.poll() is None
    assert run_guard('--check', target) == 0
    assert run_guard('--invalid', target) == 32
    assert subprocess.run([str(stage / 'guard.exe')], timeout=5).returncode == 32
    blocked_target = stage / 'refuses-close'
    blocked = start_gui(blocked_target, ignore=True)
    started = time.monotonic()
    assert run_guard('--close', blocked_target) == 32, 'uncooperative GUI must stop the upgrade'
    assert 18 <= time.monotonic() - started < 25, 'close wait must be bounded near 20 seconds'
    assert blocked.poll() is None, 'guard must never force-terminate an uncooperative client'
    assert run_guard('--check', blocked_target) == 10
    assert unrelated.poll() is None
    print('Install process guard: PASS (exact paths, check without shutdown, graceful UI/backend close, unrelated process preserved, bounded refusal, invalid arguments, real NSIS startup silent/cancel/confirm paths)')
finally:
    for proc in processes:
        if proc.poll() is None:
            proc.terminate()
        proc.wait(timeout=5)
    shutil.rmtree(stage)
