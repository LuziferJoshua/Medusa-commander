Unicode true
!define APP "Medusa Commander"
!define VER "2.0"
!define EXE "MedusaCommander2.exe"
!define PUB "Lucifer Joshua"
!define UNINST "Software\Microsoft\Windows\CurrentVersion\Uninstall\MedusaCommander"
; Baustand (build.sh übergibt ihn in deutscher Zeit, z. B. -DBUILD="25.12.2026 18:54")
; Das Setup ist ein 32-Bit-Programm: „powershell“ wäre die 32-Bit-PowerShell,
; die weder die Pfade von 64-Bit-Prozessen (adb, Medusa) lesen kann noch die
; Defender-Befehle kennt. Darum ausdrücklich die 64-Bit-PowerShell (sysnative).
!define PS '"$WINDIR\sysnative\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -ExecutionPolicy Bypass -Command'
!ifndef BUILD
  !define /date BUILD "%d.%m.%Y %H:%M"
!endif

Name "${APP} ${VER}"
OutFile "MedusaCommander-2.0-Setup.exe"
InstallDir "$PROGRAMFILES64\${APP}"
InstallDirRegKey HKLM "${UNINST}" "InstallLocation"
RequestExecutionLevel admin
SetCompressor /SOLID lzma

!include "MUI2.nsh"
!include "FileFunc.nsh"
!include "LogicLib.nsh"
!include "Sections.nsh"
!include "passwort.nsh"
!define MUI_ICON "assets\medusa.ico"
!define MUI_UNICON "assets\medusa.ico"
!define MUI_ABORTWARNING

!insertmacro MUI_PAGE_WELCOME
!define MUI_PAGE_CUSTOMFUNCTION_LEAVE CheckExisting
!insertmacro MUI_PAGE_DIRECTORY
!define MUI_COMPONENTSPAGE_TEXT_TOP "$(TOP_TEXT)"
!insertmacro MUI_PAGE_COMPONENTS
!insertmacro MUI_PAGE_INSTFILES
!define MUI_FINISHPAGE_RUN "$INSTDIR\${EXE}"
!insertmacro MUI_PAGE_FINISH

!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

!insertmacro MUI_LANGUAGE "German"
!insertmacro MUI_LANGUAGE "English"
LangString TOP_TEXT ${LANG_GERMAN} "Wähle aus, was eingerichtet werden soll. Zeige mit der Maus auf eine Zeile, dann steht daneben, was sie bewirkt."
LangString TOP_TEXT ${LANG_ENGLISH} "Choose what to set up. Point at a line with the mouse to see what it does."

; Angaben unter Eigenschaften › Details der Setup-Datei
VIProductVersion "2.0.0.0"
!macro VI LANG
  VIAddVersionKey /LANG=${LANG} "ProductName" "${APP}"
!ifdef SLOW
  VIAddVersionKey /LANG=${LANG} "FileDescription" "${APP} ${VER} Setup (Slow)"
!else
  VIAddVersionKey /LANG=${LANG} "FileDescription" "${APP} ${VER} Setup"
!endif
  VIAddVersionKey /LANG=${LANG} "CompanyName" "${PUB}"
  VIAddVersionKey /LANG=${LANG} "Comments" "MEDUSA-PW1" ; daran erkennt das Vorsetup ein passendes Setup
  VIAddVersionKey /LANG=${LANG} "LegalCopyright" "© 2026 ${PUB}, MIT-Lizenz"
  VIAddVersionKey /LANG=${LANG} "FileVersion" "2.0.0.0"
  VIAddVersionKey /LANG=${LANG} "ProductVersion" "${VER} (Stand ${BUILD})"
!macroend
!insertmacro VI ${LANG_GERMAN}
!insertmacro VI ${LANG_ENGLISH}

; ------------------------------------------- Vorhandene Installation prüfen
; Läuft nach der Ordnerauswahl:
;  - Programm im Ordner vorhanden -> Version/Stand zeigen und fragen, ob die
;    vorhandene Version überschrieben werden soll (Nein = zurück zur Ordnerwahl).
;  - Nur der Ordner bzw. Reste davon, aber kein Programm -> ohne Rückfrage
;    neu einrichten.
;  - Läuft Medusa gerade (auch im Infobereich), muss es vor dem Überschreiben
;    beendet werden, sonst kann Windows die Programmdatei nicht ersetzen.
Var OldStamp
Function CheckExisting
  IfFileExists "$INSTDIR\${EXE}" 0 fresh

  ; Stand der vorhandenen Version: aus der Registry (ab dieser Version), sonst
  ; das Datum der Programmdatei
  StrCpy $OldStamp ""
  ReadRegStr $0 HKLM "${UNINST}" "InstallLocation"
  StrCmp $0 "$INSTDIR" 0 +2
    ReadRegStr $OldStamp HKLM "${UNINST}" "BuildDate"
  StrCmp $OldStamp "" 0 stamped
    ${GetTime} "$INSTDIR\${EXE}" "M" $1 $2 $3 $4 $5 $6 $7
    StrCpy $OldStamp "$1.$2.$3 $5:$6"
  stamped:

  StrCmp $OldStamp "${BUILD}" same
  MessageBox MB_YESNO|MB_ICONQUESTION "In diesem Ordner ist ${APP} bereits installiert:$\n$\n    $INSTDIR$\n$\n    vorhanden:   Version ${VER}, Stand $OldStamp$\n    neu:            Version ${VER}, Stand ${BUILD}$\n$\nSoll die vorhandene Version überschrieben werden?$\n$\nEinstellungen, Profile, Archive und gemerkte Geräte bleiben erhalten.$\n(Nein = zurück zur Ordnerauswahl)" IDYES running
  Abort
  same:
  MessageBox MB_YESNO|MB_ICONQUESTION "Genau diese Version (${VER}, Stand ${BUILD}) ist in diesem Ordner bereits installiert.$\n$\nTrotzdem neu installieren (z. B. um sie zu reparieren)?$\n$\n(Nein = zurück zur Ordnerauswahl)" IDYES running
  Abort

  running:
  nsExec::ExecToStack '"$SYSDIR\cmd.exe" /c tasklist /NH /FI "IMAGENAME eq ${EXE}" | "$SYSDIR\find.exe" /I "${EXE}"'
  Pop $0
  Pop $1
  StrCmp $0 "0" 0 done
  MessageBox MB_OKCANCEL|MB_ICONEXCLAMATION "${APP} läuft gerade (eventuell nur unten im Infobereich).$\n$\nZum Überschreiben muss es beendet werden. Ein laufender Kopierauftrag würde dabei abgebrochen.$\n$\nOK = Medusa jetzt beenden$\nAbbrechen = zurück (Medusa selbst beenden und dann erneut auf Weiter klicken)" IDOK kill
  Abort
  kill:
  nsExec::Exec '"$SYSDIR\taskkill.exe" /F /IM "${EXE}"'
  Pop $0
  Sleep 1500
  Goto done

  fresh:
  ; kein Programm im Ordner: neu installieren, auch wenn der Ordner (oder Reste
  ; wie platform-tools) schon existiert – keine Rückfrage nötig
  done:
FunctionEnd

; ------------------------------------------- ADB-Dienst & Co. beenden
; adb.exe startet beim ersten Handy-Zugriff einen Hintergrunddienst, der auch
; nach dem Beenden von Medusa weiterläuft und adb.exe/AdbWinApi.dll sperrt.
; Darum vor dem Überschreiben bzw. Löschen: erst sauber „adb kill-server“,
; dann alles hart beenden, was noch AUS DEM MEDUSA-ORDNER läuft (andere
; Programme, auch ein fremdes adb, bleiben unberührt).
!macro STOPPROCS un
Function ${un}StopInstProcs
  DetailPrint "ADB-Dienst und Programme aus $INSTDIR beenden ..."
  IfFileExists "$INSTDIR\adb35\adb.exe" 0 +3
    nsExec::Exec /TIMEOUT=8000 '"$INSTDIR\adb35\adb.exe" kill-server'
    Pop $0
  IfFileExists "$INSTDIR\platform-tools\adb.exe" 0 +3
    nsExec::Exec /TIMEOUT=8000 '"$INSTDIR\platform-tools\adb.exe" kill-server'
    Pop $0
  nsExec::Exec /TIMEOUT=20000 '${PS} "Get-CimInstance Win32_Process | Where-Object { $$_.ExecutablePath -like $\'$INSTDIR\*$\' } | ForEach-Object { Stop-Process -Id $$_.ProcessId -Force -ErrorAction SilentlyContinue }"'
  Pop $0
  Sleep 1000
FunctionEnd
!macroend
!insertmacro STOPPROCS ""
!insertmacro STOPPROCS "un."

; ---------------------------------------------------------------- Installieren
Section "Medusa Commander" SecMain
  SectionIn RO
  SetOutPath "$INSTDIR"
  Call StopInstProcs
!ifdef SLOW
  ; Slow-Version über einer schnellen: deren Defender-Ausnahmen zurücknehmen
  IfFileExists "$INSTDIR\${EXE}" 0 noexcl
  nsExec::Exec '${PS} "Remove-MpPreference -ExclusionPath $\'$INSTDIR$\'; Remove-MpPreference -ExclusionProcess $\'$INSTDIR\${EXE}$\'"'
  Pop $0
  noexcl:
!endif
  File "${EXE}"
  !insertmacro EIGENESPW
  File "LIESMICH.txt"
  File "Medusa-Anleitung.pdf"
  File "Daten-von-defekten-Geraeten-retten.txt"
  File "LICENSE"
  File "LIZENZEN-Bausteine.txt"
  File "assets\medusa.ico"
  ; adb35: bewährte Fassung 35.0.2, immer vollständig neu geschrieben, damit nie
  ; Dateien verschiedener Fassungen gemischt sind. Medusa prüft sie beim Start.
  RMDir /r "$INSTDIR\adb35"
  SetOutPath "$INSTDIR\adb35"
  File "adb35\adb.exe"
  File "adb35\AdbWinApi.dll"
  File "adb35\AdbWinUsbApi.dll"
  File "adb35\NOTICE.txt"
  SetOutPath "$INSTDIR\platform-tools"
  ; Falls eine ADB-Datei trotzdem noch gesperrt ist: still überspringen statt
  ; Fehlermeldung – sie sind nur die Reserve, falls adb35 nicht läuft.
  SetOverwrite try
  File /r "platform-tools\*.*"
  SetOverwrite on
  SetOutPath "$INSTDIR"

  CreateDirectory "$SMPROGRAMS\${APP}"
  CreateShortcut "$SMPROGRAMS\${APP}\${APP}.lnk" "$INSTDIR\${EXE}" "" "$INSTDIR\medusa.ico"
  CreateShortcut "$SMPROGRAMS\${APP}\Bedienungsanleitung.lnk" "$INSTDIR\Medusa-Anleitung.pdf"
  CreateShortcut "$SMPROGRAMS\${APP}\${APP} deinstallieren.lnk" "$INSTDIR\uninstall.exe"

  WriteRegStr HKLM "${UNINST}" "DisplayName" "${APP} ${VER}"
  WriteRegStr HKLM "${UNINST}" "DisplayIcon" "$INSTDIR\${EXE}"
  WriteRegStr HKLM "${UNINST}" "DisplayVersion" "${VER}"
  WriteRegStr HKLM "${UNINST}" "BuildDate" "${BUILD}"
  WriteRegStr HKLM "${UNINST}" "Publisher" "${PUB}"
  WriteRegStr HKLM "${UNINST}" "UninstallString" "$\"$INSTDIR\uninstall.exe$\""
  WriteRegStr HKLM "${UNINST}" "InstallLocation" "$INSTDIR"
  WriteRegDWORD HKLM "${UNINST}" "NoModify" 1
  WriteRegDWORD HKLM "${UNINST}" "NoRepair" 1
  WriteUninstaller "$INSTDIR\uninstall.exe"
SectionEnd

Section "Desktop-Symbol" SecDesk
  CreateShortcut "$DESKTOP\${APP}.lnk" "$INSTDIR\${EXE}" "" "$INSTDIR\medusa.ico"
SectionEnd

Section "Mit Windows starten" SecAuto
  ExecWait '"$INSTDIR\${EXE}" --register-autostart'
SectionEnd

Section "Explorer-Rechtsklick" SecCtx
  ExecWait '"$INSTDIR\${EXE}" --register-explorer'
SectionEnd

!ifndef SLOW
Section /o "Defender-Ausnahme" SecDef
  nsExec::Exec '${PS} "Add-MpPreference -ExclusionPath $\'$INSTDIR$\'"'
  Pop $0
SectionEnd
!endif

!ifndef SLOW
; Wer die Defender-Ausnahme ankreuzt, bekommt einmal die Folgen genau erklärt.
LangString ASK_Def ${LANG_GERMAN} "Defender-Ausnahme wirklich setzen?$\n$\nWas sie tut:$\nWindows-Defender prüft den Ordner, in dem Medusa installiert ist, nicht mehr. Medusa startet dann etwas schneller.$\n$\nWas passieren kann:$\n•  Legt ein Schadprogramm eine Datei genau in diesen Ordner, meldet Defender sie nicht.$\n•  Nichts anderes in diesem Ordner speichern, vor allem keine Downloads.$\n$\nAlle anderen Ordner prüft Defender weiter. Fürs Kopieren gibt es einen eigenen Schalter im Programm (Medusa-Menü, Windows-Defender beschleunigen). Beim Deinstallieren wird die Ausnahme wieder entfernt.$\n$\nNein = Defender prüft alles wie bisher (empfohlen)."
LangString ASK_Def ${LANG_ENGLISH} "Really add the Defender exclusion?$\n$\nWhat it does:$\nWindows Defender no longer scans the folder Medusa is installed in.$\n$\nWhat can happen:$\n•  If malware puts a file into exactly this folder, Defender will not report it.$\n•  Do not save anything else there, especially no downloads.$\n$\nDefender still scans all other folders. Uninstalling removes the exclusion.$\n$\nNo = Defender scans everything as before (recommended)."
Var DefAsked
Function .onSelChange
  ${If} ${SectionIsSelected} ${SecDef}
    ${If} $DefAsked == ""
      StrCpy $DefAsked 1
      MessageBox MB_YESNO|MB_ICONEXCLAMATION|MB_DEFBUTTON2 "$(ASK_Def)" IDYES defyes
        !insertmacro UnselectSection ${SecDef}
        StrCpy $DefAsked ""
      defyes:
    ${EndIf}
  ${Else}
    StrCpy $DefAsked ""
  ${EndIf}
FunctionEnd
!endif

; Beschreibungen der Komponenten
; (der Platz daneben fasst etwa 11 Zeilen mit 24 Zeichen)
LangString DESC_Main ${LANG_GERMAN} "Das Programm, Googles adb für Handys und die Anleitung. Wird immer installiert. Deine Einstellungen bleiben erhalten."
LangString DESC_Desk ${LANG_GERMAN} "Legt ein Symbol auf den Desktop. Ohne findest du Medusa im Startmenü."
LangString DESC_Auto ${LANG_GERMAN} "Medusa wartet unten rechts neben der Uhr und erkennt Handys sofort. Auswirkung: läuft ständig mit Administratorrechten. Abschalten: Rechtsklick auf das Symbol neben der Uhr."
LangString DESC_Ctx  ${LANG_GERMAN} "Rechtsklick auf Ordner und Laufwerke zeigt Medusa zum Kopieren. Abschalten: Rechtsklick auf das Symbol neben der Uhr."
LangString DESC_Def  ${LANG_GERMAN} "Windows-Defender prüft den Programmordner von Medusa nicht mehr. ACHTUNG: Ein Schadprogramm darin fiele nicht auf. Im Zweifel aus lassen."
LangString DESC_Main ${LANG_ENGLISH} "The program, Google's adb for phones and the documentation. Always installed. Your settings are kept."
LangString DESC_Desk ${LANG_ENGLISH} "Puts an icon on the desktop. Without it, Medusa is in the start menu."
LangString DESC_Auto ${LANG_ENGLISH} "Medusa waits next to the clock and detects phones at once. Effect: always runs with administrator rights. Switch off: right-click the icon next to the clock."
LangString DESC_Ctx  ${LANG_ENGLISH} "Right-clicking folders and drives shows Medusa for copying. Switch off: right-click the icon next to the clock."
LangString DESC_Def  ${LANG_ENGLISH} "Windows Defender no longer scans Medusa's program folder. WARNING: malware in it would go unnoticed. If in doubt, leave it off."
!insertmacro MUI_FUNCTION_DESCRIPTION_BEGIN
  !insertmacro MUI_DESCRIPTION_TEXT ${SecMain} $(DESC_Main)
  !insertmacro MUI_DESCRIPTION_TEXT ${SecDesk} $(DESC_Desk)
  !insertmacro MUI_DESCRIPTION_TEXT ${SecAuto} $(DESC_Auto)
  !insertmacro MUI_DESCRIPTION_TEXT ${SecCtx}  $(DESC_Ctx)
!ifndef SLOW
  !insertmacro MUI_DESCRIPTION_TEXT ${SecDef}  $(DESC_Def)
!endif
!insertmacro MUI_FUNCTION_DESCRIPTION_END

; -------------------------------------------------------------- Deinstallieren
Section "Uninstall"
  ; Läuft Medusa noch (z. B. im Infobereich)? Dann erst nach Rückfrage beenden.
  nsExec::ExecToStack '"$SYSDIR\cmd.exe" /c tasklist /NH /FI "IMAGENAME eq ${EXE}" | "$SYSDIR\find.exe" /I "${EXE}"'
  Pop $0
  Pop $1
  StrCmp $0 "0" 0 notrunning
  MessageBox MB_OKCANCEL|MB_ICONEXCLAMATION "${APP} läuft gerade (eventuell nur unten im Infobereich).$\n$\nZum Deinstallieren muss es beendet werden. Ein laufender Kopierauftrag würde dabei abgebrochen.$\n$\nOK = Medusa jetzt beenden und deinstallieren" IDOK notrunning
  Abort
  notrunning:
  Call un.StopInstProcs

  ExecWait '"$INSTDIR\${EXE}" --unregister-autostart'
  ExecWait '"$INSTDIR\${EXE}" --unregister-explorer'
  nsExec::Exec '${PS} "Remove-MpPreference -ExclusionPath $\'$INSTDIR$\'; Remove-MpPreference -ExclusionProcess $\'$INSTDIR\${EXE}$\'"'
  Pop $0

  MessageBox MB_YESNO "Auch die Einstellungsdaten von Medusa entfernen?$\n(Profile, gemerkte Geräte, Verlauf)" IDNO skipdata
  ExecWait '"$INSTDIR\${EXE}" --purge-data'
  skipdata:

  Call un.StopInstProcs ; die eben gestarteten Hilfsaufrufe könnten adb geweckt haben

  ; Was trotzdem noch gesperrt ist, wird beim nächsten Windows-Neustart gelöscht.
  Delete "$DESKTOP\${APP}.lnk"
  RMDir /r "$SMPROGRAMS\${APP}"
  RMDir /r /REBOOTOK "$INSTDIR\adb35"
  RMDir /r /REBOOTOK "$INSTDIR\platform-tools"
  Delete /REBOOTOK "$INSTDIR\${EXE}"
  Delete "$INSTDIR\LIESMICH.txt"
  Delete "$INSTDIR\Medusa-Anleitung.pdf"
  Delete "$INSTDIR\freigabe.dat"
  Delete "$INSTDIR\Daten-von-defekten-Geraeten-retten.txt"
  Delete "$INSTDIR\LICENSE"
  Delete "$INSTDIR\LIZENZEN-Bausteine.txt"
  Delete "$INSTDIR\medusa.ico"
  Delete "$INSTDIR\uninstall.exe"
  RMDir /REBOOTOK "$INSTDIR"
  DeleteRegKey HKLM "${UNINST}"
  IfRebootFlag 0 +2
    MessageBox MB_OK|MB_ICONINFORMATION "Einige Dateien waren noch in Benutzung.$\nSie werden beim nächsten Neustart von Windows automatisch entfernt."
SectionEnd
