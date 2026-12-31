; NSIS installer for Ravenswatch Recorder. `task package` builds it with VERSION defined on the makensis
; command line, after building ..\..\bin\ravenrec.exe and fetching OBS and ffmpeg.

Unicode true
SetCompressor /SOLID lzma

!include "MUI2.nsh"
!include "LogicLib.nsh"
!include "FileFunc.nsh"
; $StartedAsUpdate and $StartAppAfter, from the command line.
!include "update-args.nsh"

!define PRODUCT_NAME "Ravenswatch Recorder"
!define PRODUCT_EXE "ravenrec.exe"
!define PUBLISHER "raorbit"
; This product's key in Add/Remove Programs. It must never change: an update finds the install by it.
!define PRODUCT_GUID "4308cc6a-47e5-470a-bb29-7777de4126fa"
!define UNINSTALL_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\${PRODUCT_GUID}"
; Where Wails' notifications service registers the app's toasts. It uses the product name as the id.
!define TOAST_KEY "Software\Classes\AppUserModelId\${PRODUCT_NAME}"
; obs-websocket's port (ManagedOBSPort in internal/settings/settings.go).
!define OBS_WS_PORT 4486
!define FIREWALL_RULE "${PRODUCT_NAME} OBS WebSocket"
; Where the app registers itself to start at sign-in (internal/shell/loginitem.go), and where Windows
; keeps Task Manager's on/off switch for that entry.
!define RUN_KEY "Software\Microsoft\Windows\CurrentVersion\Run"
!define RUN_APPROVED_KEY "Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run"
; The app's folder under %APPDATA% and %LOCALAPPDATA% (dataDirName in internal/appinfo/appinfo.go).
!define DATA_DIR "ravenswatch-recorder"
; The WebView2 runtime's entry in Edge Update's client list.
!define WEBVIEW2_CLIENT "{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"
; Where a first install goes, unless the user picks another folder. scripts/install.ps1 uses the same
; one, so the installer takes over a copy that script put there.
!define DEFAULT_INSTALL_DIR "$LOCALAPPDATA\Programs\${PRODUCT_NAME}"

; What `task fetch` downloads. They can be pointed elsewhere on the makensis command line; a build
; without them stops here rather than shipping an app that can't record or cut a clip.
!ifndef OBS_SOURCE
  !define OBS_SOURCE "..\obs\obs-portable"
!endif
!ifndef FFMPEG_SOURCE
  !define FFMPEG_SOURCE "..\ffmpeg"
!endif

; FindRunningApp and EndRunningApp: the app as this user runs it.
!include "running-app.nsh"
; CheckInstallDir: whether the chosen folder is one the installer may clear folders in.
!include "install-dir.nsh"

Name "${PRODUCT_NAME}"
OutFile "..\..\bin\Ravenswatch-Recorder-Setup-${VERSION}.exe"
RequestExecutionLevel user
InstallDir "${DEFAULT_INSTALL_DIR}"
InstallDirRegKey HKCU "${UNINSTALL_KEY}" "InstallLocation"
ShowInstDetails show
ManifestDPIAware true

VIProductVersion "${VERSION}.0"
VIFileVersion "${VERSION}.0"
VIAddVersionKey "ProductName" "${PRODUCT_NAME}"
VIAddVersionKey "FileDescription" "${PRODUCT_NAME} Setup"
VIAddVersionKey "ProductVersion" "${VERSION}"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "CompanyName" "${PUBLISHER}"
VIAddVersionKey "LegalCopyright" "Copyright 2026 ${PUBLISHER}"

!define MUI_ICON "..\icon.ico"
!define MUI_UNICON "..\icon.ico"
!define MUI_ABORTWARNING

!define MUI_PAGE_CUSTOMFUNCTION_LEAVE LeaveInstallDirPage
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!define MUI_FINISHPAGE_RUN "$INSTDIR\${PRODUCT_EXE}"
!insertmacro MUI_PAGE_FINISH

!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

!insertmacro MUI_LANGUAGE "English"

!define INSTALL_DIR_TAKEN "$INSTDIR already holds other files.$\n$\nChoose an empty folder, or the one ${PRODUCT_NAME} is installed in. Installing replaces the obs folder in it, and uninstalling removes the obs and ffmpeg folders."

; Keeps the user on the directory page until the folder is one install-dir.nsh allows.
Function LeaveInstallDirPage
  !insertmacro CheckInstallDir
  ${If} $InstallDirUsable != 1
    MessageBox MB_OK|MB_ICONEXCLAMATION "${INSTALL_DIR_TAKEN}"
    Abort
  ${EndIf}
FunctionEnd

; Scopes the managed OBS control port to loopback. obs-websocket binds every interface and has no
; bind-address option; Windows never filters loopback traffic, so an inbound block rule on the port
; shuts out the LAN while the app's own 127.0.0.1 client keeps working.
;
; Firewall edits need admin, so this goes through one elevated cmd (delete any stale rule, then
; add). It is non-fatal: if the user declines the prompt the install still completes, and
; obs-websocket's own password still protects the port. An update skips it: the rule is keyed to the
; port, so it still holds, and the "runas" verb would raise a UAC prompt even under /S.
;
; Every program the installer starts is named by its full path, here and in running-app.nsh. Windows
; looks for a bare name in the installer's own folder first, and a downloaded installer sits in
; Downloads, where any web page can leave a cmd.exe or a taskkill.exe. After /c, cmd drops the first
; and last quote of the line it is given, so the line is wrapped in one more pair. /d skips the AutoRun
; commands anything the user runs can set in the registry, which would otherwise run elevated here.
!macro AddFirewallRule
  DetailPrint "Scoping the OBS control port (${OBS_WS_PORT}) to loopback (may prompt for administrator)..."
  ExecShellWait "runas" "$SYSDIR\cmd.exe" '/d /c ""$SYSDIR\netsh.exe" advfirewall firewall delete rule name="${FIREWALL_RULE}" protocol=TCP localport=${OBS_WS_PORT} & "$SYSDIR\netsh.exe" advfirewall firewall add rule name="${FIREWALL_RULE}" dir=in action=block protocol=TCP localport=${OBS_WS_PORT}"' SW_HIDE
!macroend

!macro RemoveFirewallRule
  DetailPrint "Removing the OBS control port firewall rule..."
  ExecShellWait "runas" "$SYSDIR\cmd.exe" '/d /c ""$SYSDIR\netsh.exe" advfirewall firewall delete rule name="${FIREWALL_RULE}" protocol=TCP localport=${OBS_WS_PORT}"' SW_HIDE
!macroend

; Windows 11 ships the WebView2 runtime. An older Windows 10 may not have it, and without it the
; window never opens, so the installer carries Microsoft's small bootstrapper for that case
; (`wails3 generate webview2bootstrapper` writes it beside this script).
!macro EnsureWebView2
  ReadRegStr $0 HKLM "SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\${WEBVIEW2_CLIENT}" "pv"
  ${If} $0 == ""
    ReadRegStr $0 HKCU "Software\Microsoft\EdgeUpdate\Clients\${WEBVIEW2_CLIENT}" "pv"
  ${EndIf}
  ${If} $0 == ""
  ${OrIf} $0 == "0.0.0.0"
    DetailPrint "Installing the WebView2 runtime..."
    InitPluginsDir
    SetOutPath "$PLUGINSDIR"
    File "MicrosoftEdgeWebview2Setup.exe"
    ExecWait '"$PLUGINSDIR\MicrosoftEdgeWebview2Setup.exe" /silent /install'
  ${EndIf}
!macroend

; The exe can't be replaced or removed while it runs. Closing it ends a recording in progress, so with
; the pages showing the user is asked first, and Cancel leaves everything as it was. A silent run
; doesn't ask: it is an update the app has already quit for, or a script that wants no questions. The
; app is asked to quit and given about 15 seconds before it is forced. The kill takes the app alone,
; not its process tree: during an update this installer is the app's child, and OBS and ffmpeg sit in
; the app's Job Object, which ends them when the app goes.
!macro StopRunningApp
  !insertmacro FindRunningApp
  ${If} $0 == 0
    ${If} ${Cmd} `MessageBox MB_OKCANCEL|MB_ICONEXCLAMATION "${PRODUCT_NAME} is running and has to close first. A recording in progress will stop.$\n$\nClose it and continue?" /SD IDOK IDCANCEL`
      Quit
    ${EndIf}
    DetailPrint "Closing ${PRODUCT_NAME}..."
    !insertmacro EndRunningApp ""
    StrCpy $1 0
    ${Do}
      Sleep 500
      !insertmacro FindRunningApp
      ${If} $0 != 0
        ${ExitDo}
      ${EndIf}
      IntOp $1 $1 + 1
    ${LoopUntil} $1 >= 30
    ${If} $0 == 0
      DetailPrint "${PRODUCT_NAME} didn't close in time, so it is being ended."
      !insertmacro EndRunningApp "/F"
      Sleep 500
    ${EndIf}
  ${EndIf}
!macroend

Section "Install"
  !insertmacro ReadUpdateArgs

  ; The directory page has checked the folder already. A silent run shows no pages, so this turns
  ; away its /D= before anything is closed or changed, exiting with 2. The app has quit for an update,
  ; so the copy that is still installed is started again.
  !insertmacro CheckInstallDir
  ${If} $InstallDirUsable != 1
    MessageBox MB_OK|MB_ICONSTOP "${INSTALL_DIR_TAKEN}" /SD IDOK
    ${If} $StartAppAfter == 1
    ${AndIf} ${FileExists} "$INSTDIR\${PRODUCT_EXE}"
      Exec '"$INSTDIR\${PRODUCT_EXE}"'
    ${EndIf}
    SetErrorLevel 2
    Abort "$INSTDIR already holds other files."
  ${EndIf}

  !insertmacro StopRunningApp

  SetOutPath "$INSTDIR"
  File "..\..\bin\${PRODUCT_EXE}"
  File "..\..\LICENSE"

  ; The read-only OBS. The app copies it to a folder it can write to on first run, and again when
  ; the bundled version changes. Cleared first so an update can't leave an older OBS's files mixed in.
  RMDir /r "$INSTDIR\obs"
  SetOutPath "$INSTDIR\obs"
  File /r "${OBS_SOURCE}\*.*"

  SetOutPath "$INSTDIR\ffmpeg"
  File "${FFMPEG_SOURCE}\ffmpeg.exe"
  File "${FFMPEG_SOURCE}\LICENSE"

  !insertmacro EnsureWebView2

  SetOutPath "$INSTDIR"
  ; The app takes this file as the sign that it is an installed copy and may update itself.
  WriteUninstaller "$INSTDIR\uninstall.exe"

  CreateShortcut "$SMPROGRAMS\${PRODUCT_NAME}.lnk" "$INSTDIR\${PRODUCT_EXE}"

  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayName" "${PRODUCT_NAME}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "Publisher" "${PUBLISHER}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayIcon" "$INSTDIR\${PRODUCT_EXE}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKCU "${UNINSTALL_KEY}" "QuietUninstallString" '"$INSTDIR\uninstall.exe" /S'
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoRepair" 1
  ${GetSize} "$INSTDIR" "/S=0K" $0 $1 $2
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "EstimatedSize" $0

  ${If} $StartedAsUpdate != 1
    !insertmacro AddFirewallRule
  ${EndIf}
  ${If} $StartAppAfter == 1
    ; A running app started this to replace itself and has quit. Bring the new version back. Whether
    ; it opens its window or stays in the tray is the app's call (internal/update/relaunch.go).
    Exec '"$INSTDIR\${PRODUCT_EXE}"'
  ${EndIf}
SectionEnd

Section "Uninstall"
  !insertmacro StopRunningApp

  Delete "$SMPROGRAMS\${PRODUCT_NAME}.lnk"
  Delete "$INSTDIR\${PRODUCT_EXE}"
  Delete "$INSTDIR\LICENSE"
  Delete "$INSTDIR\uninstall.exe"
  RMDir /r "$INSTDIR\obs"
  RMDir /r "$INSTDIR\ffmpeg"
  RMDir "$INSTDIR"

  ; Otherwise Windows would keep trying to start an exe that is gone at every sign-in. Task Manager's
  ; switch for the entry goes with it: left behind and off, it would keep a later install from
  ; starting at sign-in with nothing to show why.
  DeleteRegValue HKCU "${RUN_KEY}" "${PRODUCT_NAME}"
  DeleteRegValue HKCU "${RUN_APPROVED_KEY}" "${PRODUCT_NAME}"

  !insertmacro RemoveFirewallRule

  ; The toast registration names a COM activator pointing at the exe that was just removed. The app is
  ; 64-bit and this uninstaller 32-bit, and Windows keeps a CLSID list for each, hence the switch of view.
  ReadRegStr $0 HKCU "${TOAST_KEY}" "CustomActivator"
  ${If} $0 != ""
    SetRegView 64
    DeleteRegKey HKCU "Software\Classes\CLSID\$0"
    SetRegView 32
  ${EndIf}
  DeleteRegKey HKCU "${TOAST_KEY}"
  ; Wails' notifications service saves its (empty) category list here on every clean quit.
  DeleteRegKey HKCU "Software\${PRODUCT_NAME}"

  ; The WebView2 profile, the app's working copy of OBS and a downloaded update are regenerable. The
  ; library, settings and recordings stay: an uninstall must never cost anyone their runs.
  RMDir /r "$APPDATA\${DATA_DIR}\webview2"
  RMDir /r "$APPDATA\${DATA_DIR}\updates"
  RMDir /r "$LOCALAPPDATA\${DATA_DIR}\obs"
  RMDir "$LOCALAPPDATA\${DATA_DIR}"

  DeleteRegKey HKCU "${UNINSTALL_KEY}"
SectionEnd
