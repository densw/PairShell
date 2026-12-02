"""Non-destructive behavioral checks for installer firewall provisioning."""
from pathlib import Path
import os
import ctypes
import re
from build_tools import find_tool
import subprocess
import tempfile

root = Path(__file__).resolve().parents[1]
csc = Path(os.environ['WINDIR']) / 'Microsoft.NET/Framework64/v4.0.30319/csc.exe'
fixture = r'''
using System;
using System.Collections.Generic;
using System.Linq;
class Fixture {
 sealed class Store : InstallNetworkPermissions.IStore {
  public readonly List<InstallNetworkPermissions.Rule> Rules = new List<InstallNetworkPermissions.Rule>();
  public int Adds, FailAt, PolicyState;
  public int ModifyState { get { return PolicyState; } }
  public IEnumerable<InstallNetworkPermissions.Rule> Read() { return Rules.ToArray(); }
  public void Add(InstallNetworkPermissions.Rule rule) { Adds++; if(Adds == FailAt) throw new Exception("injected write failure"); Rules.Add(rule); }
  public void Remove(string name) { Rules.RemoveAll(r => r.Name == name); }
 }
 static void Assert(bool pass, string why) { if(!pass) throw new Exception(why); }
 static int Main(string[] args) { try { return Run(); } catch(Exception e) { Console.WriteLine("FAIL: " + e.Message); return 1; } }
 static int Run() {
  string root = @"C:\Program Files\PairShell";
  var store = new Store();
  InstallNetworkPermissions.Install(store, root);
  Assert(store.Rules.Count == 4, "must provision both protocols for both executable paths");
  foreach(var program in new[]{root+@"\runtime\PairShellBackend.exe",root+@"\runtime\easytier-core.exe"})
   foreach(var proto in new[]{6,17})
    Assert(store.Rules.Count(r=>r.Program==program && r.Protocol==proto && r.Direction==1 && r.Action==1 && r.Profiles==0x7fffffff && r.Enabled)==1,"wrong application, protocol, direction, action or profile");
  var names=store.Rules.Select(r=>r.Name).OrderBy(n=>n).ToArray();
  InstallNetworkPermissions.Install(store, root.ToLowerInvariant());
  Assert(store.Rules.Count==4 && names.SequenceEqual(store.Rules.Select(r=>r.Name).OrderBy(n=>n)), "upgrade must replace same rules without duplicates");
  var foreign = new InstallNetworkPermissions.Rule {Name="User rule",Program=@"C:\Other\app.exe",Enabled=true,Action=1,Direction=1};
  store.Rules.Add(foreign);
  InstallNetworkPermissions.Remove(store, @"C:\Other Install\PairShell");
  Assert(store.Rules.Count==5,"uninstall must not remove another installation's rules");
  InstallNetworkPermissions.Remove(store,root);
  Assert(store.Rules.Count==1 && object.ReferenceEquals(store.Rules[0],foreign),"uninstall must preserve unrelated rules");
  var block = new InstallNetworkPermissions.Rule {Name="Organization block",Program=root+@"\runtime\PairShellBackend.exe",Enabled=true,Action=0,Direction=1,Profiles=4,Protocol=17};
  store.Rules.Add(block);
  bool conflict=false; try {InstallNetworkPermissions.Install(store,root);} catch(InvalidOperationException){conflict=true;}
  Assert(conflict && store.Rules.Count==2,"explicit block must be reported before writes");
  store.Rules.Remove(block);
  store.Adds=0; store.FailAt=2;
  bool failed=false; try{InstallNetworkPermissions.Install(store,root);}catch(Exception){failed=true;}
  Assert(failed && store.Rules.Count==1 && object.ReferenceEquals(store.Rules[0],foreign),"failed install must roll back partial rules");
  store.FailAt=0; InstallNetworkPermissions.Install(store,root);
  var prior=store.Rules.ToArray(); store.FailAt=store.Adds+2;
  try{InstallNetworkPermissions.Install(store,root);}catch(Exception){}
  Assert(prior.Length==store.Rules.Count && prior.All(r=>store.Rules.Contains(r)),"failed upgrade must restore previous rule objects");
  store.PolicyState=1;
  bool policyRejected=false;
  try{InstallNetworkPermissions.Install(store,root);}catch(InvalidOperationException){policyRejected=true;}
  Assert(policyRejected,"install must not claim success when policy disallows exceptions");
  InstallNetworkPermissions.Remove(store,root);
  Assert(store.Rules.Count==1 && object.ReferenceEquals(store.Rules[0],foreign),"cleanup must remain possible under policy that prevents installing exceptions");
  InstallNetworkPermissions.Remove(store,root);
  Assert(store.Rules.Count==1,"incomplete install with no owned rules must remain removable under policy");
  Console.WriteLine("PASS: per-program all-profile rules, idempotence, conflict rejection, scoped cleanup, rollback");
  var actualType=typeof(InstallNetworkPermissions).GetNestedType("WindowsStore",System.Reflection.BindingFlags.NonPublic);
  var actual=(InstallNetworkPermissions.IStore)Activator.CreateInstance(actualType,true);
  int observed=actual.Read().Count();
  Console.WriteLine("PASS: actual Windows firewall COM enumeration (read-only; "+observed+" rules, policy state "+actual.ModifyState+")");
  return 0;
 }
}
'''
with tempfile.TemporaryDirectory(prefix='pairshell-network-permissions-') as tmp:
    stage=Path(tmp)
    (stage/'Fixture.cs').write_text(fixture,encoding='utf-8')
    subprocess.run([str(csc),'/nologo','/target:exe','/reference:Microsoft.CSharp.dll','/main:Fixture','/out:'+str(stage/'test.exe'),str(root/'native/windows/InstallNetworkPermissions.cs'),str(stage/'Fixture.cs')],check=True)
    subprocess.run([str(stage/'test.exe')],check=True,timeout=15)
    helper=stage/'helper.exe'
    subprocess.run([str(csc),'/nologo','/target:winexe','/reference:Microsoft.CSharp.dll','/out:'+str(helper),str(root/'native/windows/InstallNetworkPermissions.cs')],check=True)
    report=stage/'error.txt'
    result=subprocess.run([str(helper),'--unknown',str(stage/'PairShell'),str(report)],timeout=10)
    assert result.returncode == 1 and 'Usage:' in report.read_text(encoding='utf-16'), 'invalid CLI must fail before any firewall access'
    if not ctypes.windll.shell32.IsUserAnAdmin():
        report.unlink()
        result=subprocess.run([str(helper),'--install',str(stage/'PairShell'),str(report)],timeout=10)
        assert result.returncode == 1 and 'Administrator elevation is required' in report.read_text(encoding='utf-16'), 'standard token must be rejected before any firewall access'
        print('PASS: real helper rejects standard token without touching the firewall')
    else:
        print('SKIP: standard-token guard (test process is already elevated; no real firewall calls made)')


# Execute the production upgrade-path selection against sandboxed registry inputs.
# No real HKLM/HKCU read, install, payload extraction, or firewall access occurs.
source=(root/'native/windows/installer.nsi').read_text(encoding='utf-8')
init=source.split('Function .onInit\n',1)[1].split(' StrCpy $InstallBase $INSTDIR',1)[0]
with tempfile.TemporaryDirectory(prefix='pairshell-upgrade-path-') as tmp:
    stage=Path(tmp)
    default=stage/'default'
    machine=stage/'machine-custom'
    legacy=stage/'legacy-user-custom'
    override=stage/'command-line'
    for index,(registered,user,explicit,expected) in enumerate([
        (machine,legacy,None,machine),
        (None,legacy,None,legacy),
        (None,None,None,default),
        (machine,legacy,override,override),
    ]):
        body=re.sub(r'^ ReadRegStr \$0 HKLM .*$', ' StrCpy $0 "'+str(registered or '').replace('\\','\\\\')+'"',init,flags=re.M)
        body=re.sub(r'^ ReadRegStr \$0 HKCU .*$', ' StrCpy $0 "'+str(user or '').replace('\\','\\\\')+'"',body,flags=re.M)
        result=stage/('path-'+str(index)+'.txt')
        exe=stage/('path-'+str(index)+'.exe')
        script='Unicode true\n!include "FileFunc.nsh"\nRequestExecutionLevel user\nSilentInstall silent\nInstallDir "'+str(default)+'"\nOutFile "'+str(exe)+'"\nFunction .onInit\n'+body+' FileOpen $8 "'+str(result)+'" w\n FileWrite $8 "$INSTDIR"\n FileClose $8\nFunctionEnd\nSection\nSectionEnd\n'
        nsi=stage/('path-'+str(index)+'.nsi')
        nsi.write_text(script,encoding='utf-8-sig')
        subprocess.run([find_tool('makensis','nsis/nsis-3.13/makensis.exe'),'/V2',str(nsi)],check=True,stdout=subprocess.DEVNULL)
        subprocess.run([str(exe)]+(['/D='+str(explicit)] if explicit else []),check=True,timeout=10)
        assert result.read_text()==str(expected), 'registered install location or explicit /D was lost: '+result.read_text()
print('PASS: machine upgrade, legacy migration, fresh default, explicit directory override')
