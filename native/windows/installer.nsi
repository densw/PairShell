Unicode true
!include "MUI2.nsh"
!include "FileFunc.nsh"
!include "nsDialogs.nsh"
Name "PairShell @VERSION@"
OutFile "@OUTPUT@"
InstallDir "$PROGRAMFILES64\PairShell"
InstallDirRegKey HKLM "Software\PairShell" "InstallPath"
RequestExecutionLevel admin
AllowRootDirInstall true
SetCompressor /SOLID lzma
; A later race must not let users silently skip a required program file.
AllowSkipFiles off
Var InstallBase
Var PathError
Var DirectoryInput
Var DirectoryDialog
Var BrowseButton
!define MUI_ICON "@ICON@"
!define MUI_UNICON "@ICON@"
!define MUI_WELCOMEPAGE_TEXT "安装 PairShell。安装和启动程序需要允许 Windows 的管理员授权请求。安装时会配置适用于公用、专用及域网络的应用防火墙规则，无需切换网络类别。$\r$\n$\r$\n可自定义安装位置，应用内可切换发起协助或接受协助。配置和历史记录保持不变。升级前会提示退出正在运行的旧客户端。"
!insertmacro MUI_PAGE_WELCOME
Page custom DirectoryPage ValidateDirectory
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "SimpChinese"

Function .onInit
 SetRegView 64
 ; NSIS removes /D from $CMDLINE; inspect the original command line only to
 ; preserve the directory already parsed by NSIS when an explicit /D was given.
 System::Call 'kernel32::GetCommandLineW() w .r1'
 ClearErrors
 ${GetOptions} "$1" "/D=" $0
 IfErrors init_registered_path init_path_ready
 init_registered_path:
 ; Prefer an existing machine install, then migrate a legacy per-user install.
 ReadRegStr $0 HKLM "Software\PairShell" "InstallPath"
 StrCmp $0 "" 0 init_registered_found
 ReadRegStr $0 HKCU "Software\PairShell" "InstallPath"
 StrCmp $0 "" init_path_ready
 init_registered_found:
 StrCpy $INSTDIR $0
 init_path_ready:
 StrCpy $InstallBase $INSTDIR
 InitPluginsDir
 File /oname=$PLUGINSDIR\PairShellInstallGuard.exe "@PROCESS_GUARD@"
 Call PrepareInstallProcesses
FunctionEnd

; Run before showing the wizard, then recheck the chosen path before writing.
Function PrepareInstallProcesses
 Push $0
 check:
 ClearErrors
 ExecWait '"$PLUGINSDIR\PairShellInstallGuard.exe" --check "$INSTDIR"' $0
 IfErrors failed
 StrCmp $0 0 ready
 StrCmp $0 10 running failed
 running:
 IfSilent cancel
 MessageBox MB_OKCANCEL|MB_ICONQUESTION "检测到 PairShell 正在运行。$\r$\n$\r$\n点击“确定”退出旧客户端，然后继续安装。当前远程协助会结束，请先保存正在进行的工作。$\r$\n$\r$\n安装目录：$INSTDIR$\r$\n选择“取消”将退出安装并保留正在运行的客户端。" /SD IDCANCEL IDCANCEL cancel
 ClearErrors
 ExecWait '"$PLUGINSDIR\PairShellInstallGuard.exe" --close "$INSTDIR"' $0
 IfErrors failed
 StrCmp $0 0 check failed
 failed:
 IfSilent cancel
 MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "未能退出正在运行的 PairShell。$\r$\n$\r$\n请手动关闭此安装目录中的客户端，然后点击“重试”。如果程序没有响应，请先保存工作后再处理。$\r$\n$\r$\n尚未替换程序文件。" /SD IDCANCEL IDRETRY check
 cancel:
 SetErrorLevel 32
 Quit
 ready:
 Pop $0
FunctionEnd

; Normalize a chosen parent immediately, without creating directories.
Function NormalizeDirectory
 StrCpy $PathError ""
 StrCmp $InstallBase "" invalid
 ${GetRoot} "$InstallBase" $0
 StrCmp $0 "" invalid
 StrCmp $InstallBase $0 0 absolute
 StrCpy $InstallBase "$0\"
 absolute:
 ; The NSIS GetFullPathName instruction can reject an absent final directory.
 ; Win32 canonicalization permits new directories and is stable on repeated calls.
 System::Call 'kernel32::GetFullPathNameW(w "$InstallBase", i ${NSIS_MAX_STRLEN}, w .r3, p 0) i .r4'
 IntCmp $4 0 invalid invalid 0
 IntCmp $4 ${NSIS_MAX_STRLEN} invalid canonical invalid
 canonical:
 StrCpy $InstallBase $3
 StrCmp $InstallBase "" invalid
 trim:
 StrCpy $1 $InstallBase 1 -1
 StrCmp $1 "\" 0 suffix
 StrCpy $InstallBase $InstallBase -1
 Goto trim
 suffix:
 ${GetFileName} "$InstallBase" $0
 StrCmp $0 "PairShell" ready
 StrCpy $InstallBase "$InstallBase\PairShell"
 ready:
 StrCpy $INSTDIR $InstallBase
 Return
 invalid:
 StrCpy $PathError "请选择完整安装路径，例如 D:\Tools\PairShell。"
FunctionEnd

Function DirectoryPage
 !insertmacro MUI_HEADER_TEXT "选择安装目录" "选择位置后自动补齐 PairShell 文件夹。"
 nsDialogs::Create 1018
 Pop $DirectoryDialog
 StrCmp $DirectoryDialog error 0 +2
 Abort
 ${NSD_CreateLabel} 0 0 100% 24u "选择存放位置，返回后会自动添加 PairShell。例如选择 D:\Tools，将显示 D:\Tools\PairShell\。"
 Pop $0
 ${NSD_CreateDirRequest} 0 36u 78% 14u "$InstallBase\"
 Pop $DirectoryInput
 ${NSD_CreateBrowseButton} 80% 35u 20% 16u "浏览…"
 Pop $BrowseButton
 ${NSD_OnClick} $BrowseButton BrowseDirectory
 ${NSD_CreateLabel} 0 64u 100% 30u "程序会安装到上面显示的目录，不再增加角色子目录。$\r$\n配置和历史记录保存在当前用户目录，卸载时保留。"
 Pop $0
 nsDialogs::Show
FunctionEnd

Function BrowseDirectory
 Pop $0
 ${NSD_GetText} $DirectoryInput $1
 nsDialogs::SelectFolderDialog "选择 PairShell 的存放位置" "$1"
 Pop $0
 StrCmp $0 error done
 StrCpy $InstallBase $0
 Call NormalizeDirectory
 StrCmp $PathError "" 0 done
 ${NSD_SetText} $DirectoryInput "$InstallBase\"
 done:
FunctionEnd

Function CheckDirectory
 Call NormalizeDirectory
 StrCmp $PathError "" 0 done
 IfFileExists "$INSTDIR" 0 done
 IfFileExists "$INSTDIR\*" 0 invalid
 ClearErrors
 FindFirst $2 $1 "$INSTDIR\*"
 IfErrors invalid
 scan:
 StrCmp $1 "" empty
 StrCmp $1 "." next
 StrCmp $1 ".." next not_empty
 next:
 ClearErrors
 FindNext $2 $1
 IfErrors empty scan
 empty:
 FindClose $2
 Return
 not_empty:
 FindClose $2
 IfFileExists "$INSTDIR\.pairshell-install" 0 occupied
 FileOpen $0 "$INSTDIR\.pairshell-install" r
 IfErrors occupied
 FileRead $0 $1
 FileClose $0
 StrCmp $1 "PairShell" done occupied
 occupied:
 StrCpy $PathError "目标目录已有其他文件。请选择其他位置，或先卸载旧版 PairShell。"
 Return
 invalid:
 StrCpy $PathError "安装目录不可用，请选择其他路径。"
 done:
FunctionEnd

Function ValidateDirectory
 ${NSD_GetText} $DirectoryInput $InstallBase
 Call CheckDirectory
 ${NSD_SetText} $DirectoryInput "$InstallBase\"
 StrCmp $PathError "" valid
 MessageBox MB_ICONEXCLAMATION "$PathError" /SD IDOK
 Abort
 valid:
 Call PrepareInstallProcesses
FunctionEnd

; Check access without truncating files. Running EXEs and open handles must be
; released before *any* installed payload is replaced, including the launcher.
Function CheckInstallFile
 Exch $0
 Push $1
 Push $2
 Push $3
 System::Call 'kernel32::GetFileAttributesW(w r0) i .r3 ?e'
 Pop $1
 StrCmp $3 -1 absent existing
 absent:
 StrCmp $1 2 missing
 StrCmp $1 3 missing blocked
 existing:
 System::Call 'kernel32::CreateFileW(w r0, i 0x40000000, i 7, p 0, i 3, i 0x80, p 0) p .r1'
 StrCmp $1 -1 blocked
 System::Call 'kernel32::CloseHandle(p r1)'
 Goto done
 missing:
 ; Missing descendants are allowed. Probe the nearest existing parent so a
 ; protected directory is rejected before NSIS starts extracting files.
 ${GetParent} "$0" $2
 parent:
 StrCmp $2 "" blocked
 System::Call 'kernel32::GetFileAttributesW(w r2) i .r3 ?e'
 Pop $1
 StrCmp $3 -1 parent_absent
 IntOp $3 $3 & 0x10
 StrCmp $3 0 blocked
 ClearErrors
 GetTempFileName $1 "$2"
 IfErrors blocked
 Delete "$1"
 IfErrors blocked
 Goto done
 parent_absent:
 StrCmp $1 2 up
 StrCmp $1 3 up blocked
 up:
 ${GetParent} "$2" $3
 StrCmp $2 $3 blocked
 StrCpy $2 $3
 Goto parent
 blocked:
 StrCpy $PathError "无法写入：$0$\r$\n$\r$\n请先保存工作、结束远程协助，并关闭此安装目录中的全部 PairShell 窗口，再点击“重试”。$\r$\n如果程序已关闭，请检查目录写入权限和文件只读属性，或选择其他安装位置。$\r$\n$\r$\n尚未替换程序文件；取消会保留旧版本。"
 done:
 Pop $3
 Pop $2
 Pop $1
 Pop $0
FunctionEnd

Function CheckInstallFiles
 StrCpy $PathError ""
 !include "install-check-files.nsh"
FunctionEnd

Function RequireWritableInstall
 retry:
 Call CheckInstallFiles
 StrCmp $PathError "" ready
 IfSilent cancel
 MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "$PathError" /SD IDCANCEL IDRETRY retry
 cancel:
 SetErrorLevel 32
 Quit
 ready:
FunctionEnd

Section "PairShell"
 ; Verify the effective token as well as requesting elevation in the manifest.
 System::Call 'shell32::IsUserAnAdmin() i .r0'
 StrCmp $0 0 0 elevated
 MessageBox MB_ICONSTOP "安装 PairShell 需要管理员权限，请允许 Windows 的管理员授权请求。" /SD IDOK
 SetErrorLevel 740
 Abort
 elevated:
 ; Validate separately so /S and /D do not depend on a visible directory page.
 Call CheckDirectory
 StrCmp $PathError "" valid
 MessageBox MB_ICONSTOP "$PathError" /SD IDOK
 Abort
 valid:
 Call PrepareInstallProcesses
 Call RequireWritableInstall
 SetShellVarContext all
 SetOutPath "$INSTDIR"
 File /r "@PACKAGE@\*"
 WriteUninstaller "$INSTDIR\Uninstall.exe"
 FileOpen $0 "$INSTDIR\.pairshell-install" w
 FileWrite $0 "PairShell"
 FileClose $0
 ; Keep incomplete installs removable if firewall policy prevents completion.
 WriteRegStr HKLM "Software\PairShell" "InstallPath" "$INSTDIR"
 InitPluginsDir
 File /oname=$PLUGINSDIR\PairShellNetworkPermissions.exe "@NETWORK_PERMISSIONS@"
 ClearErrors
 ExecWait '"$PLUGINSDIR\PairShellNetworkPermissions.exe" --install "$INSTDIR" "$PLUGINSDIR\network-result.txt"' $0
 IfErrors network_failed
 StrCmp $0 0 network_ready
 network_failed:
 StrCpy $2 "无法启动网络权限配置程序。"
 FileOpen $1 "$PLUGINSDIR\network-result.txt" r
 IfErrors +3
 FileReadUTF16LE $1 $2
 FileClose $1
 MessageBox MB_ICONSTOP "未能配置 PairShell 网络权限，安装未完成。$\r$\n$\r$\n$2$\r$\n$\r$\n请联系管理员检查防火墙策略，然后重新运行安装程序。" /SD IDOK
 SetErrorLevel 1
 Abort
 network_ready:
 CreateDirectory "$SMPROGRAMS\PairShell"
 CreateShortCut "$SMPROGRAMS\PairShell\PairShell.lnk" "$INSTDIR\PairShell.exe"
 CreateShortCut "$SMPROGRAMS\PairShell\卸载 PairShell.lnk" "$INSTDIR\Uninstall.exe"
 CreateShortCut "$DESKTOP\PairShell.lnk" "$INSTDIR\PairShell.exe"
 WriteRegStr HKLM "Software\PairShell" "InstallPath" "$INSTDIR"
 WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\PairShell" "DisplayName" "PairShell"
 WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\PairShell" "DisplayVersion" "@VERSION@"
 WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\PairShell" "DisplayIcon" "$INSTDIR\PairShell.exe"
 WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\PairShell" "UninstallString" '$\"$INSTDIR\Uninstall.exe$\"'
 WriteRegDWord HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\PairShell" "NoModify" 1
 WriteRegDWord HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\PairShell" "NoRepair" 1
 ReadRegStr $0 HKCU "Software\PairShell" "InstallPath"
 StrCmp $0 $INSTDIR 0 registration_ready
 ; Upgrade replaces only this legacy installation's known per-user shortcuts.
 SetShellVarContext current
 Delete "$DESKTOP\PairShell.lnk"
 Delete "$SMPROGRAMS\PairShell\PairShell.lnk"
 Delete "$SMPROGRAMS\PairShell\卸载 PairShell.lnk"
 RMDir "$SMPROGRAMS\PairShell"
 SetShellVarContext all
 DeleteRegKey HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\PairShell"
 DeleteRegValue HKCU "Software\PairShell" "InstallPath"
 DeleteRegKey /ifempty HKCU "Software\PairShell"
 registration_ready:
SectionEnd

Function un.onInit
 SetRegView 64
 ReadRegStr $0 HKLM "Software\PairShell" "InstallPath"
 StrCmp $0 "" invalid
 StrCmp $0 $INSTDIR 0 invalid
 IfFileExists "$INSTDIR\.pairshell-install" 0 invalid
 FileOpen $0 "$INSTDIR\.pairshell-install" r
 IfErrors invalid
 FileRead $0 $1
 FileClose $0
 StrCmp $1 "PairShell" valid invalid
 invalid:
 MessageBox MB_ICONSTOP "无法确认 PairShell 安装目录，已停止卸载。请从 Windows 应用列表中卸载。" /SD IDOK
 Abort
 valid:
FunctionEnd

Section "Uninstall"
 System::Call 'shell32::IsUserAnAdmin() i .r0'
 StrCmp $0 0 0 un_elevated
 MessageBox MB_ICONSTOP "卸载 PairShell 需要管理员权限。" /SD IDOK
 SetErrorLevel 740
 Abort
 un_elevated:
 InitPluginsDir
 File /oname=$PLUGINSDIR\PairShellNetworkPermissions.exe "@NETWORK_PERMISSIONS@"
 ClearErrors
 ExecWait '"$PLUGINSDIR\PairShellNetworkPermissions.exe" --remove "$INSTDIR" "$PLUGINSDIR\network-result.txt"' $0
 IfErrors un_network_failed
 StrCmp $0 0 un_network_ready
 un_network_failed:
 StrCpy $2 "无法启动网络权限配置程序。"
 FileOpen $1 "$PLUGINSDIR\network-result.txt" r
 IfErrors +3
 FileReadUTF16LE $1 $2
 FileClose $1
 MessageBox MB_ICONSTOP "未能清理 PairShell 网络权限，已停止卸载并保留程序文件。$\r$\n$\r$\n$2" /SD IDOK
 SetErrorLevel 1
 Abort
 un_network_ready:
 SetShellVarContext all
 !include "uninstall-files.nsh"
 Delete "$INSTDIR\Uninstall.exe"
 Delete "$INSTDIR\.pairshell-install"
 RMDir "$INSTDIR"
 Delete "$DESKTOP\PairShell.lnk"
 Delete "$SMPROGRAMS\PairShell\PairShell.lnk"
 Delete "$SMPROGRAMS\PairShell\卸载 PairShell.lnk"
 RMDir "$SMPROGRAMS\PairShell"
 DeleteRegKey HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\PairShell"
 DeleteRegValue HKLM "Software\PairShell" "InstallPath"
 DeleteRegKey /ifempty HKLM "Software\PairShell"
SectionEnd
