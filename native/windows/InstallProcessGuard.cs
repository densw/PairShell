using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Runtime.InteropServices;
using System.Text;
using System.Threading;

// Installer-only helper. It never terminates a process; WM_CLOSE lets the
// native window revoke the session and drain its backend before exiting.
internal static class InstallProcessGuard {
 const int Failure = 32;
 const uint QueryLimitedInformation = 0x1000;
 const uint StillActive = 259;
 const uint WmClose = 0x0010;
 delegate bool WindowVisitor(IntPtr window, IntPtr parameter);
 [DllImport("kernel32.dll", SetLastError = true)] static extern IntPtr OpenProcess(uint access, bool inherit, int processId);
 [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)] static extern bool QueryFullProcessImageName(IntPtr process, uint flags, StringBuilder path, ref int length);
 [DllImport("kernel32.dll")] static extern bool CloseHandle(IntPtr handle);
 [DllImport("kernel32.dll")] static extern bool GetExitCodeProcess(IntPtr process, out uint exitCode);
 [DllImport("user32.dll")] static extern bool EnumWindows(WindowVisitor visitor, IntPtr parameter);
 [DllImport("user32.dll")] static extern uint GetWindowThreadProcessId(IntPtr window, out int processId);
 [DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr window);
 [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern int GetWindowTextLength(IntPtr window);
 [DllImport("user32.dll", SetLastError = true)] static extern bool PostMessage(IntPtr window, uint message, IntPtr wparam, IntPtr lparam);

 sealed class Target : IDisposable {
  internal readonly int Id;
  internal readonly IntPtr Handle;
  internal readonly string Path;
  internal Target(int id, IntPtr handle, string path) { Id = id; Handle = handle; Path = path; }
  internal bool Running {
   get { uint code; return GetExitCodeProcess(Handle, out code) && code == StillActive; }
  }
  internal bool SameImage {
   get { string current; return Running && ImagePath(Handle, out current) && string.Equals(current, Path, StringComparison.OrdinalIgnoreCase); }
  }
  public void Dispose() { CloseHandle(Handle); }
 }
 static bool ImagePath(IntPtr process, out string path) {
  StringBuilder buffer = new StringBuilder(32768);
  int length = buffer.Capacity;
  if (!QueryFullProcessImageName(process, 0, buffer, ref length)) { path = null; return false; }
  path = System.IO.Path.GetFullPath(buffer.ToString());
  return true;
 }
 static List<Target> FindTargets(HashSet<string> paths) {
  List<Target> result = new List<Target>();
  int self = Process.GetCurrentProcess().Id;
  try {
   foreach (Process process in Process.GetProcesses()) {
    using (process) {
     string name;
     try { name = process.ProcessName; } catch (InvalidOperationException) { continue; }
     if (process.Id == self || (!string.Equals(name, "PairShell", StringComparison.OrdinalIgnoreCase) && !string.Equals(name, "PairShellBackend", StringComparison.OrdinalIgnoreCase))) continue;
     IntPtr handle = OpenProcess(QueryLimitedInformation, false, process.Id);
     if (handle == IntPtr.Zero) {
      try { if (process.HasExited) continue; } catch (InvalidOperationException) { continue; }
      // An inaccessible candidate cannot safely be identified or closed.
      throw new InvalidOperationException("Cannot identify a running PairShell process");
     }
     bool retained = false;
     try {
      uint code;
      if (!GetExitCodeProcess(handle, out code) || code != StillActive) continue;
      string path;
      if (!ImagePath(handle, out path)) throw new InvalidOperationException("Cannot identify process image");
      if (paths.Contains(path)) { result.Add(new Target(process.Id, handle, path)); retained = true; }
     } finally { if (!retained) CloseHandle(handle); }
    }
   }
   return result;
  } catch { foreach (Target target in result) target.Dispose(); throw; }
 }
 static bool RequestClose(List<Target> targets) {
  bool success = true;
  if (!EnumWindows(delegate(IntPtr window, IntPtr parameter) {
   // A hidden main form can still own the backend and lock its executable.
   // Ignore untitled hidden utility windows, but allow a titled main form.
   if (!IsWindowVisible(window) && GetWindowTextLength(window) == 0) return true;
   int id; GetWindowThreadProcessId(window, out id);
   foreach (Target target in targets) {
    if (target.Id != id || !target.SameImage) continue;
    if (!PostMessage(window, WmClose, IntPtr.Zero, IntPtr.Zero)) {
     int error = Marshal.GetLastWin32Error();
     // Closing the main form can destroy another enumerated window before
     // its turn. Rescan until exit rather than reporting that normal race.
     if (error != 1400 && target.Running) success = false;
    }
    break;
   }
   return true;
  }, IntPtr.Zero)) return false;
  return success;
 }
 [STAThread] static int Main(string[] args) {
  try {
   if (args.Length != 2 || (args[0] != "--check" && args[0] != "--close") || string.IsNullOrWhiteSpace(args[1]) || !System.IO.Path.IsPathRooted(args[1])) return Failure;
   string root = System.IO.Path.GetFullPath(args[1]);
   HashSet<string> paths = new HashSet<string>(StringComparer.OrdinalIgnoreCase);
   foreach (string relative in new string[] { "PairShell.exe", "runtime/PairShell.exe", "runtime/PairShellBackend.exe", "PairShellBackend.exe" }) paths.Add(System.IO.Path.GetFullPath(System.IO.Path.Combine(root, relative)));
   Stopwatch deadline = Stopwatch.StartNew();
   while (true) {
    List<Target> targets = FindTargets(paths);
    try {
     if (targets.Count == 0) return 0;
     if (args[0] == "--check") return 10;
     if (deadline.ElapsedMilliseconds >= 20000 || !RequestClose(targets)) return Failure;
    } finally { foreach (Target target in targets) target.Dispose(); }
    Thread.Sleep(100);
   }
  } catch { return Failure; }
 }
}
