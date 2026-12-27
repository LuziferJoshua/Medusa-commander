#!/bin/bash
# Baut Medusa Commander für Windows und das Setup – immer beides zusammen,
# und prüft am Ende, dass im Setup genau das frisch gebaute Programm steckt.
# Aufruf mit SLOW=1: Slow-Version ohne Defender-Beschleunigung (nach dist/versand-slow).
set -e
cd "$(dirname "$0")"
BUILD="$(TZ=Europe/Berlin date +"%d.%m.%Y %H:%M")" # Stand: im Programm und im Setup gleich
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ${SLOW:+-tags slow} -ldflags "-H=windowsgui -s -w -X 'medusa2/app.build=$BUILD'" -o setup/MedusaCommander2.exe .
cp setup/MedusaCommander2.exe dist/MedusaCommander2.exe
# Vorsetup (nur für den Vertreiber, nicht im Setup): ändert das Passwort einer Setup-Datei
cp rsrc_windows_amd64.syso vorsetup/
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -C vorsetup -ldflags "-H=windowsgui -s -w" -o ../dist/privat/Medusa-Vorsetup.exe .
(cd setup && makensis -V2 ${SLOW:+-DSLOW} -DBUILD="$BUILD" medusa.nsi)
cp setup/MedusaCommander-2.0-Setup.exe dist/
rm -f dist/Medusa-Setup.zip
zip -j -q dist/Medusa-Setup.zip dist/MedusaCommander-2.0-Setup.exe
# Gegenprobe: Programm aus dem fertigen Setup auspacken und vergleichen
T=$(mktemp -d)
(cd "$T" && unzip -q "$OLDPWD/dist/Medusa-Setup.zip" && 7z x -y -o"$T/x" MedusaCommander-2.0-Setup.exe MedusaCommander2.exe >/dev/null)
a=$(sha256sum setup/MedusaCommander2.exe | cut -c1-16)
b=$(sha256sum "$T/x/MedusaCommander2.exe" | cut -c1-16)
rm -rf "$T"
if [ "$a" != "$b" ]; then echo "FEHLER: Setup enthält nicht das neue Programm ($a / $b)"; exit 1; fi
echo "OK: Setup enthält das neue Programm (sha256 $a…)"
# Zum Verschicken: Stand im Dateinamen, damit ältere Downloads nicht verwechselt werden
N="${SLOW:+Slow-}Stand-$(echo "$BUILD" | tr -d ':' | tr ' ' '_')"
V="dist/versand${SLOW:+-slow}"; rm -rf "$V"; mkdir -p "$V"
cp dist/MedusaCommander-2.0-Setup.exe "$V/Medusa-Setup-$N.exe"
(cd "$V" && zip -q "Medusa-Setup-$N.zip" "Medusa-Setup-$N.exe" && rm "Medusa-Setup-$N.exe")
echo "Versand: $V/Medusa-Setup-$N.zip"
