; KorIoT Lab installer (per-user, no admin rights needed)
!include "MUI2.nsh"
!ifndef VERSION
  !define VERSION "0.2.0"
!endif
Name "KorIoT Lab"
OutFile "..\dist\KorIoT-Lab-Setup-${VERSION}.exe"
Unicode True
RequestExecutionLevel user
InstallDir "$LOCALAPPDATA\Programs\KorIoT Lab"
SetCompressor /SOLID lzma
!define MUI_ICON "koriot-lab.ico"
!define MUI_UNICON "koriot-lab.ico"
!define MUI_FINISHPAGE_RUN "$INSTDIR\KorIoT Lab.exe"
!define MUI_FINISHPAGE_RUN_TEXT "Open KorIoT Lab"
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "Spanish"

!define UNINST "Software\Microsoft\Windows\CurrentVersion\Uninstall\KorIoTLab"

Section "KorIoT Lab"
  SetOutPath "$INSTDIR"
  File "/oname=KorIoT Lab.exe" "..\dist\koriot-lab.exe"
  File "koriot-lab.ico"
  WriteUninstaller "$INSTDIR\Uninstall.exe"
  CreateDirectory "$SMPROGRAMS\KorIoT"
  CreateShortcut "$SMPROGRAMS\KorIoT\KorIoT Lab.lnk" "$INSTDIR\KorIoT Lab.exe" "" "$INSTDIR\koriot-lab.ico"
  CreateShortcut "$SMPROGRAMS\KorIoT\KorIoT Lab (Windows frame).lnk" "$INSTDIR\KorIoT Lab.exe" "--native-frame" "$INSTDIR\koriot-lab.ico"
  CreateShortcut "$DESKTOP\KorIoT Lab.lnk" "$INSTDIR\KorIoT Lab.exe" "" "$INSTDIR\koriot-lab.ico"
  WriteRegStr HKCU "${UNINST}" "DisplayName" "KorIoT Lab"
  WriteRegStr HKCU "${UNINST}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINST}" "Publisher" "KorIoT"
  WriteRegStr HKCU "${UNINST}" "DisplayIcon" "$INSTDIR\koriot-lab.ico"
  WriteRegStr HKCU "${UNINST}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegDWORD HKCU "${UNINST}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINST}" "NoRepair" 1
SectionEnd

Section "Uninstall"
  Delete "$INSTDIR\KorIoT Lab.exe"
  Delete "$INSTDIR\koriot-lab.ico"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"
  Delete "$SMPROGRAMS\KorIoT\KorIoT Lab.lnk"
  Delete "$SMPROGRAMS\KorIoT\KorIoT Lab (Windows frame).lnk"
  Delete "$SMPROGRAMS\KorIoT\KorIoT Lab (Mavericks frame).lnk"
  RMDir "$SMPROGRAMS\KorIoT"
  Delete "$DESKTOP\KorIoT Lab.lnk"
  DeleteRegKey HKCU "${UNINST}"
  ; The lab itself (SDK, emulator, tools) lives in %LOCALAPPDATA%\KorIoT\lab and your
  ; captures in Documents\KorIoT\captures. They are kept; delete those folders to remove them.
SectionEnd
