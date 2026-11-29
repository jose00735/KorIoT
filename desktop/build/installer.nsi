; KorIoT installer (per-user, no admin rights needed)
!include "MUI2.nsh"
!ifndef VERSION
  !define VERSION "0.6.0"
!endif
Name "KorIoT"
OutFile "..\dist\KorIoT-Setup-${VERSION}.exe"
Unicode True
RequestExecutionLevel user
InstallDir "$LOCALAPPDATA\Programs\KorIoT"
SetCompressor /SOLID lzma
!define MUI_ICON "koriot-lab.ico"
!define MUI_UNICON "koriot-lab.ico"
!define MUI_FINISHPAGE_RUN "$INSTDIR\KorIoT.exe"
!define MUI_FINISHPAGE_RUN_TEXT "Open KorIoT"
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "Spanish"

!define UNINST "Software\Microsoft\Windows\CurrentVersion\Uninstall\KorIoT"
!define OLDUNINST "Software\Microsoft\Windows\CurrentVersion\Uninstall\KorIoTLab"

Section "KorIoT"
  ; KorIoT Lab (0.5.x and earlier) becomes KorIoT: remove the old program and shortcuts.
  ; Its data (%LOCALAPPDATA%\KorIoT\lab, Documents\KorIoT\captures) is shared and kept.
  Delete "$LOCALAPPDATA\Programs\KorIoT Lab\KorIoT Lab.exe"
  Delete "$LOCALAPPDATA\Programs\KorIoT Lab\koriot-lab.ico"
  Delete "$LOCALAPPDATA\Programs\KorIoT Lab\Uninstall.exe"
  RMDir "$LOCALAPPDATA\Programs\KorIoT Lab"
  Delete "$SMPROGRAMS\KorIoT\KorIoT Lab.lnk"
  Delete "$SMPROGRAMS\KorIoT\KorIoT Lab (Windows frame).lnk"
  Delete "$DESKTOP\KorIoT Lab.lnk"
  DeleteRegKey HKCU "${OLDUNINST}"

  SetOutPath "$INSTDIR"
  File "/oname=KorIoT.exe" "..\dist\koriot.exe"
  File "koriot-lab.ico"
  WriteUninstaller "$INSTDIR\Uninstall.exe"
  CreateDirectory "$SMPROGRAMS\KorIoT"
  CreateShortcut "$SMPROGRAMS\KorIoT\KorIoT.lnk" "$INSTDIR\KorIoT.exe" "" "$INSTDIR\koriot-lab.ico"
  CreateShortcut "$SMPROGRAMS\KorIoT\KorIoT (Windows frame).lnk" "$INSTDIR\KorIoT.exe" "--native-frame" "$INSTDIR\koriot-lab.ico"
  CreateShortcut "$DESKTOP\KorIoT.lnk" "$INSTDIR\KorIoT.exe" "" "$INSTDIR\koriot-lab.ico"
  WriteRegStr HKCU "${UNINST}" "DisplayName" "KorIoT"
  WriteRegStr HKCU "${UNINST}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINST}" "Publisher" "KorIoT"
  WriteRegStr HKCU "${UNINST}" "DisplayIcon" "$INSTDIR\koriot-lab.ico"
  WriteRegStr HKCU "${UNINST}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegDWORD HKCU "${UNINST}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINST}" "NoRepair" 1
SectionEnd

Section "Uninstall"
  Delete "$INSTDIR\KorIoT.exe"
  Delete "$INSTDIR\koriot-lab.ico"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"
  Delete "$SMPROGRAMS\KorIoT\KorIoT.lnk"
  Delete "$SMPROGRAMS\KorIoT\KorIoT (Windows frame).lnk"
  RMDir "$SMPROGRAMS\KorIoT"
  Delete "$DESKTOP\KorIoT.lnk"
  DeleteRegKey HKCU "${UNINST}"
  ; Your home (%LOCALAPPDATA%\KorIoT\home), the lab (%LOCALAPPDATA%\KorIoT\lab) and your
  ; captures (Documents\KorIoT\captures) are kept; delete those folders to remove them.
SectionEnd
