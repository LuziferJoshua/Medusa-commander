<p align="center"><img src="assets/medusa.png" width="120" alt="Medusa-Kopf"></p>

# Medusa Commander 2.0 – Beta

**Große Datenmengen kopieren und sortieren: auf mechanischen Festplatten und von Mobilgeräten.**

Medusa ist ein Dateimanager für Windows im Stil des Norton Commander. Gebaut ist er für die Fälle, in denen das normale Kopieren zur Geduldsprobe wird: Terabytes von Platte zu Platte, zehntausende Fotos vom Handy, und danach das Chaos am Ziel.

✦ LUCIFER JOSHUA · I AM! ✦

> ### 🧪 Beta: bitte testen und berichten!
> Medusa ist noch nicht fertig. Jeder Test auf einem anderen PC oder Handy hilft, Fehler zu finden und das Programm besser zu machen.
> **[Fehler melden oder Verbesserung vorschlagen →](../../issues/new/choose)**
> Bitte teste zuerst mit Daten, von denen du eine Kopie hast.

![Hauptfenster](bilder/hauptfenster.png)

## Herunterladen

Das Setup liegt unter **[Releases](../../releases)**: ZIP laden, entpacken, `Medusa-Setup-….exe` starten.

- **Windows-Defender meldet das Setup derzeit** als `Trojan:Win32/Wacatac.C!ml`. Wir halten das für einen Fehlalarm, er ist seit dem 27.12.2026 bei Microsoft gemeldet, die Prüfung läuft noch. Bei VirusTotal schlugen am 27.12.2026 insgesamt 2 von 68 Scannern an (Microsoft und Trapmine), beide über maschinelles Lernen. Eine Testfassung ganz ohne die Defender-Beschleunigung wurde genauso gemeldet, an dieser Funktion liegt es also offenbar nicht. Bitte nicht den Virenschutz abschalten. Wer unsicher ist, wartet lieber ab.
- Das Setup ist nicht signiert. Windows SmartScreen kann deshalb warnen. Die SHA-256-Prüfsumme steht bei jedem Release.
- `adb` für Android-Handys ist enthalten.

## Systemanforderungen

| | Mindestens | Empfohlen |
|---|---|---|
| **Windows** | 10 oder 11, 64 Bit | 10 oder 11, 64 Bit |
| **Prozessor** | 2 Kerne | 4 Kerne oder mehr |
| **Arbeitsspeicher** | 8 GB | 16 GB |
| **Grafik** | DirectX 11, auch im Prozessor eingebaut | GeForce GTX 960 oder besser, falls der animierte Hintergrund gewünscht ist |
| **Speicherplatz** | 100 MB | 100 MB |

Die Mindestwerte sind Richtwerte und noch nicht auf schwachen PCs geprüft. Berichte gern, wie es bei dir läuft. Ist der Hintergrund zu viel für den PC, stelle ihn im Medusa-Menü (F2) auf „Standbild“. Dann ruht die Grafikkarte.

Für schnelle Handy-Kopien lohnt sich ein USB-3-Anschluss, wenn auch das Handy USB 3 kann.

## 1. Große Datenmengen auf mechanischen Festplatten

Viele große Festplatten, vor allem SMR-Modelle, schreiben nur so lange schnell, bis ihr Zwischenspeicher voll ist. Danach bricht das Tempo ein. Medusa stellt sich darauf ein:

- **Einbruchschutz:** Fällt die Schreibrate drastisch, legt Medusa eine Erholungspause ein, damit die Platte ihren Zwischenspeicher leeren kann.
- **Weniger Kopfbewegung:** Bei vielen Ordnern legt Medusa zuerst alle Ordner an und kopiert dann einen nach dem anderen fertig. So springt der Schreib-Lese-Kopf weniger.
- **Hänger-Wächter:** Antwortet die Platte gar nicht mehr, setzt Medusa neu an und gibt ihr Ruhe.
- **Vorher messen:** Ein Laufwerkstest findet passende Einstellungen für jede Platte und erkennt, ob sie mechanisch oder eine SSD ist.
- **Alles im Blick:** Tempo, Restzeit und Verlauf live. Gleichzeitige Dateien, Blockgröße und Tempolimit lassen sich während der Kopie ändern.
- **Fortsetzen statt neu anfangen:** Nach einem Abbruch überspringt Medusa alles, was schon vollständig da ist. Auf Wunsch prüft es jede Kopie per Prüfsumme.

## 2. Große Datenmengen von Mobilgeräten

- **Vollständiges Backup ohne die klassischen Windows-Abbrüche:** Medusa sichert alle lesbaren Dateien aus internem Speicher und SD-Karte. Eine Problemdatei beendet nicht die ganze Kopie: Medusa versucht es erneut, macht mit der nächsten weiter und schreibt am Ende eine Liste der Problemdateien. Nach einer Unterbrechung geht es dort weiter, wo es aufgehört hat. Geschützte App-Daten gibt Android nicht heraus, sie sind nicht dabei.
- **Zwei Wege:** USB-Debugging (ADB) für volles Tempo oder die normale Dateiübertragung (MTP), wenn das Handy nichts anderes zulässt.
- **Stabil bei Problemen:** Bricht das Tempo ein oder bleibt das Handy hängen, startet Medusa die USB-Verbindung neu und macht weiter (abschaltbar).
- **Vorher messen:** Medusa testet, wie viele Dateien gleichzeitig dein Handy verträgt, getrennt für internen Speicher und SD-Karte.
- **Alles oder nur das Wichtige:** ganzes Gerät, ausgewählte Ordner oder nur bestimmte Medien.
- **Auch Kontakte und Nachrichten:** Kontaktdateien (`.vcf`) aus allen Speichern, SMS und MMS als Option.

## 3. Daten und Medien sortieren

- **Schon beim Kopieren:** Dateien vom Handy landen gleich im richtigen Ordner. Ein zweiter Durchgang auf der Platte entfällt.
- **Nach Zeit:** nach Jahr, auf Wunsch auch nach Monat und Tag.
- **Nach Art und Herkunft:** Bilder, Videos, Audio, Dokumente, PDFs und Archive, dazu Kamera, Screenshots, WhatsApp, Telegram, Signal, Instagram, Downloads und mehr.
- **Musik nach Tags:** Genre, Künstler, Album.
- **WhatsApp & Co. extra:** Auf Wunsch bekommt jeder Messenger einen eigenen Ordner mit Bildern, Videos und Sprachnachrichten.
- **Aufgeräumt:** Kleine Bilder, Videos und Töne kommen in eigene Ordner. Systemdateien, Programm- und Projektordner bleiben liegen.
- **Ohne Doppelte:** Was am Ziel schon gleich vorhanden ist, wird übersprungen. Eine eigene Suche findet Duplikate auch auf ganzen Laufwerken und zwischen mehreren Datenquellen.

## Für nostalgische Freunde des DOS Norton Commander

Zwei Spalten, blinkender Cursor, Finger auf F5. Wer in den Neunzigern mit dem Norton Commander Disketten sortiert hat, findet sich hier sofort zurecht:

| Taste | Wie damals |
|---|---|
| **Tab** | Spalte wechseln |
| **Einfg**, **+**, **-**, **\*** | markieren, ganze Gruppen markieren und wieder aufheben |
| **F3** bis **F8** | Ansehen, Bearbeiten, Kopieren, Umbenennen/Verschieben, Ordner anlegen, Löschen |
| **F9**, **F10** | Menü, Ende |
| **Alt+F1**, **Alt+F2** | Laufwerk links, Laufwerk rechts |
| **Strg+O**, **Strg+U** | Fenster aus und ein, Fenster tauschen |
| **Strg+L** | Info-Fenster |
| **Strg+E**, **Strg+X** | frühere Befehle zurückholen |

Unten wartet wie früher die Befehlszeile. Neu ist nur, was damals keiner brauchte: Terabytes, Handys und eine Medusa, die im Hintergrund lebt. Die Maus darf auch mitspielen.

## Und außerdem

- Vorschau für Bilder, Videos und Musik, Suche nach Name, Größe und Datum
- Medusa lebt: Das Wurzelgeflecht im Hintergrund bewegt sich, und am Ende einer normalen Kopie zischt die Schlange. Beides lässt sich abschalten.

![Medusa-Menü](bilder/medusa-menue.png)

## Was wir besonders gern wissen möchten

- **Festplatten:** Welches Modell, wie viele Daten, und blieb das Tempo über Stunden stabil?
- **Handys:** Welches Modell, über USB-Debugging oder MTP, wie schnell, und mit SD-Karte?
- **Fortsetzen:** Geht es nach dem Abziehen des Kabels richtig weiter?
- **Sortieren:** Welche Dateien landen im falschen Ordner?
- **SMS und MMS:** Kommen sie an? Das ist neu und noch auf keinem echten Gerät bestätigt.

## Bekannte Grenzen

- **iPhone und iPad:** noch in Arbeit. Die nötigen Zusatzprogramme sind nicht im Setup.
- **Linux-Partitionen (ext2, ext3, ext4):** Lesen geht. Schreiben ist neu, ab Werk aus und bisher nur mit Test-Images geprüft, noch nicht unter Windows an einer echten Platte. Bitte nur mit Platten ausprobieren, von denen es eine Kopie gibt.
- Manche Handy-Hersteller sperren SMS auch über USB-Debugging.
- Die Oberfläche gibt es nur auf Deutsch.
- Virenscanner können anschlagen, weil Medusa Laufwerke direkt liest und Handys steuert. Bitte melde solche Fälle.

## ⚠️ Sicherheit: Windows-Defender

Defender prüft normalerweise jede kopierte Datei mit. Bei sehr vielen Dateien lastet das den Prozessor stark aus und bremst die Kopie. Medusa kann Defender deshalb **auf Wunsch** umgehen, wie im Quelltext zu sehen ist ([`app/defhold.go`](app/defhold.go), [`app/defwatch.go`](app/defwatch.go)):

- **Ab Werk ist die Funktion aus.** Du schaltest sie selbst ein, mit Adminrechten.
- Eingeschaltet prüft Defender nicht mit, was Medusa öffnet oder schreibt. Quelle und Ziel sind während der Kopie zusätzlich ausgenommen, bis etwa eine Minute danach.
- Für alle anderen Programme und Ordner arbeitet Defender normal weiter.
- **Ausschalten geht jederzeit:** Medusa-Menü (F2), „Windows-Defender beschleunigen“, dann „Ausschalten“. Medusa nimmt seine Ausnahmen damit zurück.
- Das Häkchen im Setup ist etwas anderes: Es nimmt nur den Programmordner aus, bis Medusa deinstalliert wird. Auch das ist ab Werk aus.

> **Bei fremden Dateien bitte aus lassen!** Das gilt für fremde Festplatten, USB-Sticks, Handys anderer Leute und Downloads aus unbekannter Quelle. Schadprogramme fallen beim Kopieren sonst nicht auf. Nutze die Funktion nur für eigene Daten, denen du vertraust.

## Was Medusa am System ändert

Medusa arbeitet hardwarenah: Laufwerkstests, SMART-Abfragen, Neustart von USB-Geräten. Manches braucht Adminrechte.

**Nutzung auf eigene Gefahr.** Für Schäden an Hardware, Datenverlust oder Folgeschäden wird keine Haftung übernommen. Lege vor großen Lösch-, Verschiebe- oder Sortiervorgängen eine Sicherung an.

## Selbst bauen

Du brauchst Go 1.27, NSIS, 7-Zip und eine Bash-Umgebung unter Linux.

```bash
GOOS=windows GOARCH=amd64 go build -ldflags "-H=windowsgui -s -w" -o MedusaCommander2.exe .
```

`build.sh` baut zusätzlich das Setup. Mit `SLOW=1 bash build.sh` entsteht die Slow-Version (Go-Tag `slow`). Dafür müssen `adb.exe`, `AdbWinApi.dll` und `AdbWinUsbApi.dll` aus Googles [Platform-Tools](https://developer.android.com/tools/releases/platform-tools) in `setup/adb35` (Fassung 35.0.2, mit `NOTICE.txt`) und `setup/platform-tools` (neueste Fassung) liegen.

## Lizenz

Medusa Commander steht unter der [MIT-Lizenz](LICENSE). Lizenzen der Bausteine (Go, Ebitengine, DejaVu-Schriften und weitere): [setup/LIZENZEN-Bausteine.txt](setup/LIZENZEN-Bausteine.txt). `adb` steht unter Apache 2.0.

---

Medusa Commander ist ein eigenständiges Projekt und steht in keiner Verbindung zu Norton oder Symantec. „Norton Commander“ gehört den jeweiligen Rechteinhabern.

**English:** Medusa Commander is a Norton Commander style file manager for Windows, built for three jobs: copying large amounts of data to mechanical (including SMR) hard drives without the usual speed collapse, backing up whole Android phones over ADB or MTP, and sorting files and media by date, type and source while copying. **This is a beta – please test it and report bugs or ideas under [Issues](../../issues/new/choose).** English reports are welcome; the interface is currently German only. Medusa can optionally exclude its copies from Windows Defender to save CPU time; this is off by default – **leave it off for files you do not trust.** Use at your own risk and keep backups.
