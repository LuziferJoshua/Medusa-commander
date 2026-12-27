#!/bin/bash
# Baut setup/Medusa-Anleitung.pdf neu. Braucht Python mit pypdf und Node mit Playwright.
set -e
cd "$(dirname "$0")"
MEDUSA_ANLEITUNG="$PWD/texte.json" go test -count=1 -run TestAnleitung ../app >/dev/null
export STAND=${1:-$(TZ=Europe/Berlin date +%d.%m.%Y)}
rm -f seiten.json
python3 anleitung.py "$STAND"
node pdf.js bilder
python3 anleitung.py "$STAND"; node pdf.js pdf
python3 - <<'P'
import json, pypdf
r = pypdf.PdfReader("../setup/Medusa-Anleitung.pdf")
json.dump({k.lstrip("/"): r.get_destination_page_number(v) + 1 for k, v in r.named_destinations.items()}, open("seiten.json", "w"))
P
python3 anleitung.py "$STAND"; node pdf.js pdf
rm -f titel.html kopf.html anleitung.html seiten.json
ls -la ../setup/Medusa-Anleitung.pdf
