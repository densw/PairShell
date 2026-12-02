using System;
using System.Collections.Generic;
using System.IO;
using System.Linq;
using System.Security.Cryptography;
using System.Security.Principal;
using System.Text;

// Invoked only by the elevated installer/uninstaller; never changes profiles or
// disables the firewall. Each installation owns exactly four application rules.
internal static class InstallNetworkPermissions {
 internal const string Group = "PairShell managed network permissions";
 internal sealed class Rule {
  internal string Name, Program, Group;
  internal int Protocol, Direction, Action, Profiles;
  internal bool Enabled;
  internal object Native;
 }
 internal interface IStore { int ModifyState { get; } IEnumerable<Rule> Read(); void Add(Rule rule); void Remove(string name); }
 static string CanonicalRoot(string root) {
  if(!Path.IsPathRooted(root)) throw new ArgumentException("Installation path must be absolute.");
  string full=Path.GetFullPath(root).TrimEnd(Path.DirectorySeparatorChar,Path.AltDirectorySeparatorChar);
  if(full.Length <= Path.GetPathRoot(full).TrimEnd('\\').Length) throw new ArgumentException("Cannot provision a drive root.");
  return full;
 }
 static string Prefix(string root) {
  using(var sha=SHA256.Create()) {
   byte[] hash=sha.ComputeHash(Encoding.UTF8.GetBytes(root.ToUpperInvariant()));
   return "PairShell.Managed."+BitConverter.ToString(hash).Replace("-","").Substring(0,24)+".";
  }
 }
 static List<Rule> Desired(string root) {
  root=CanonicalRoot(root);
  var rules=new List<Rule>(); string prefix=Prefix(root);
  foreach(string executable in new[]{"PairShellBackend.exe","easytier-core.exe"})
   foreach(int protocol in new[]{6,17})
    rules.Add(new Rule{Name=prefix+executable+"."+(protocol==6?"TCP":"UDP"),Group=Group,Program=Path.Combine(root,"runtime",executable),Protocol=protocol,Direction=1,Action=1,Profiles=int.MaxValue,Enabled=true});
  return rules;
 }
 static bool Owned(Rule found, IEnumerable<Rule> desired) {
  return found.Group==Group && desired.Any(r=>r.Name==found.Name && string.Equals(r.Program,found.Program,StringComparison.OrdinalIgnoreCase));
 }
 internal static void Install(IStore store,string root) {
  if(store.ModifyState!=0) throw new InvalidOperationException("Windows policy prevents local firewall exceptions. Contact the administrator.");
  var desired=Desired(root); var prior=store.Read().ToArray();
  foreach(var found in prior) {
   bool sameProgram=desired.Any(r=>string.Equals(r.Program,found.Program,StringComparison.OrdinalIgnoreCase));
   if(found.Enabled && found.Direction==1 && found.Action==0 && sameProgram && (found.Profiles&7)!=0 && (found.Protocol==6||found.Protocol==17||found.Protocol==256))
    throw new InvalidOperationException("An existing inbound blocking rule prevents PairShell connectivity: "+found.Name+". Contact the administrator; this installer does not override blocking policy.");
   if(desired.Any(r=>r.Name==found.Name) && !Owned(found,desired))
    throw new InvalidOperationException("An unrelated firewall rule uses a reserved PairShell rule name: "+found.Name);
  }
  var previous=prior.Where(r=>Owned(r,desired)).ToArray();
  try {
   foreach(var old in previous) store.Remove(old.Name);
   foreach(var rule in desired) store.Add(rule);
   var actual=store.Read().ToArray();
   foreach(var wanted in desired)
    if(!actual.Any(r=>Owned(r,desired)&&r.Name==wanted.Name&&r.Protocol==wanted.Protocol&&r.Direction==1&&r.Action==1&&r.Enabled&&r.Profiles==int.MaxValue))
     throw new InvalidOperationException("Firewall rule verification failed: "+wanted.Name);
  } catch(Exception error) {
   try {
    foreach(var rule in desired) store.Remove(rule.Name);
    foreach(var old in previous) store.Add(old);
   } catch(Exception rollback) { throw new InvalidOperationException("Firewall provisioning failed and previous rules could not be restored: "+error.Message+"; "+rollback.Message,error); }
   throw;
  }
 }
 internal static void Remove(IStore store,string root) {
  var desired=Desired(root);
  foreach(var rule in store.Read().Where(r=>Owned(r,desired)).ToArray()) store.Remove(rule.Name);
  if(store.Read().Any(r=>Owned(r,desired))) throw new InvalidOperationException("PairShell firewall rules could not be removed.");
 }
 sealed class WindowsStore : IStore {
  readonly dynamic policy;
  internal WindowsStore() {
   policy=Activator.CreateInstance(Type.GetTypeFromProgID("HNetCfg.FwPolicy2",true));
  }
  public int ModifyState { get { return (int)policy.LocalPolicyModifyState; } }
  public IEnumerable<Rule> Read() {
   var rules=new List<Rule>();
   foreach(dynamic rule in policy.Rules) rules.Add(new Rule{Name=(string)rule.Name,Group=(string)rule.Grouping,Program=(string)rule.ApplicationName,Protocol=(int)rule.Protocol,Direction=(int)rule.Direction,Action=(int)rule.Action,Profiles=(int)rule.Profiles,Enabled=(bool)rule.Enabled,Native=rule});
   return rules;
  }
  public void Add(Rule spec) {
   dynamic rule=spec.Native??Activator.CreateInstance(Type.GetTypeFromProgID("HNetCfg.FWRule",true));
   if(spec.Native==null) {
    rule.Name=spec.Name; rule.Description="PairShell authenticated remote assistance and connection diagnostics";
    rule.ApplicationName=spec.Program; rule.Protocol=spec.Protocol; rule.Direction=spec.Direction;
    rule.Profiles=spec.Profiles; rule.Grouping=spec.Group; rule.Action=spec.Action; rule.Enabled=spec.Enabled;
   }
   policy.Rules.Add(rule);
  }
  public void Remove(string name) { policy.Rules.Remove(name); }
 }
 [STAThread] static int Main(string[] args) {
  string report=args.Length==3?args[2]:null;
  try {
   if(args.Length!=3 || (args[0]!="--install"&&args[0]!="--remove")) throw new ArgumentException("Usage: --install|--remove <installation path> <report file>");
   using(var identity=WindowsIdentity.GetCurrent())
    if(!new WindowsPrincipal(identity).IsInRole(WindowsBuiltInRole.Administrator)) throw new UnauthorizedAccessException("Administrator elevation is required to configure PairShell network permissions.");
   string root=CanonicalRoot(args[1]);
   if(args[0]=="--install") foreach(var rule in Desired(root)) if(!File.Exists(rule.Program)) throw new FileNotFoundException("Installed program is missing.",rule.Program);
   var store=new WindowsStore();
   if(args[0]=="--install") Install(store,root); else Remove(store,root);
   File.WriteAllText(report,"PairShell network permissions verified.",Encoding.Unicode);
   return 0;
  } catch(Exception error) {
   if(report!=null) try{File.WriteAllText(report,error.Message,Encoding.Unicode);}catch{}
   return 1;
  }
 }
}
