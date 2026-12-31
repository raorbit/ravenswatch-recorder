; How the installer was started, read from its command line. The app's updater passes `/S /UPDATE`
; (internal/shell/updates.go); NSIS reads /S itself.
;
;   $StartedAsUpdate  1 when a running app started the installer to replace itself.
;   $StartAppAfter    1 when the installer should start the app once the files are in place. Only in a
;                     silent run: with the pages showing, the finish page offers that instead.
;
; This lives apart from installer.nsi so that installer_windows_test.go can compile it into a probe and
; run that with each command line. Include LogicLib.nsh and FileFunc.nsh first.

Var StartedAsUpdate
Var StartAppAfter

!macro ReadUpdateArgs
  StrCpy $StartedAsUpdate 0
  StrCpy $StartAppAfter 0
  ${GetParameters} $R0

  ClearErrors
  ${GetOptions} $R0 "/UPDATE" $R1
  ${IfNot} ${Errors}
    StrCpy $StartedAsUpdate 1
    ${If} ${Silent}
      StrCpy $StartAppAfter 1
    ${EndIf}
  ${EndIf}
  ClearErrors
!macroend
