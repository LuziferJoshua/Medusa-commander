; Eigenes Passwort einer Setup-Datei: Das Vorsetup hängt den Prüfwert hinten an (Paket
; frei, 76 Byte). Hier kommt er als freigabe.dat neben das Programm. Fehlt er, bleibt
; alles, wie es ist, auch eine freigabe.dat vom letzten Mal.
!macro EIGENESPW
  ClearErrors
  FileOpen $0 "$EXEPATH" r
  IfErrors nopw
  FileSeek $0 -76 END
  FileRead $0 $1
  FileClose $0
  StrCpy $2 $1 11
  StrCmp $2 "MEDUSA-PW1:" 0 nopw
  FileOpen $0 "$INSTDIR\freigabe.dat" w
  IfErrors nopw
  FileWrite $0 $1
  FileClose $0
  nopw:
  ClearErrors
!macroend
