; Whether the installer may install into $INSTDIR.
;
; An install clears $INSTDIR\obs before it copies OBS in, and an uninstall removes $INSTDIR\obs and
; $INSTDIR\ffmpeg whole. That is safe only in a folder this app owns, and the directory page and /D=
; take any folder, so a typed D:\Tools holding the user's own portable OBS would lose it. So the
; installer goes on only into:
;   - a folder that doesn't exist yet, or is empty;
;   - one that holds ${PRODUCT_EXE}, an earlier install of this app;
;   - the folder this app's uninstall key names, even once ${PRODUCT_EXE} has gone from it (antivirus
;     can take an unsigned exe). Otherwise an update there would stop with nothing to start again;
;   - the default folder, which is named after this app.
; An uninstall.exe doesn't count: other installers name theirs the same (OBS Studio's has one).
;
; This lives apart from installer.nsi so that installer_windows_test.go can compile it into a probe
; and run it against real folders. Include LogicLib.nsh first, and define PRODUCT_EXE,
; DEFAULT_INSTALL_DIR and UNINSTALL_KEY (under HKCU).

Var InstallDirUsable

; Sets $InstallDirUsable to 1 when the installer may install into $INSTDIR, and to 0 when it may not.
; Uses $R7 to $R9.
!macro CheckInstallDir
  StrCpy $InstallDirUsable 1
  ReadRegStr $R7 HKCU "${UNINSTALL_KEY}" "InstallLocation"
  ; == ignores letter case, as Windows does. An empty $R7 never equals $INSTDIR.
  ${If} $INSTDIR != "${DEFAULT_INSTALL_DIR}"
  ${AndIf} $INSTDIR != $R7
  ${AndIfNot} ${FileExists} "$INSTDIR\${PRODUCT_EXE}"
    ; A folder that doesn't exist has no . and .., so FindFirst finds nothing in it at all.
    ClearErrors
    FindFirst $R8 $R9 "$INSTDIR\*"
    ${DoUntil} ${Errors}
      ${If} $R9 != "."
      ${AndIf} $R9 != ".."
        StrCpy $InstallDirUsable 0
        ${ExitDo}
      ${EndIf}
      FindNext $R8 $R9
    ${Loop}
    FindClose $R8
  ${EndIf}
  ClearErrors
!macroend
