#!/usr/bin/env python3
"""Baut die Bedienungsanleitung (Medusa-Anleitung.pdf). Aufruf über bauen.sh.

Die Erklärungen zu Menüs und Einstellungen kommen aus dem Programm (texte.json,
geschrieben von app/anleitung_test.go), damit sie immer dazu passen."""
import html, json, math, os, random, re, subprocess, sys
from pathlib import Path

HIER = Path(__file__).resolve().parent
T = json.loads((HIER / "texte.json").read_text(encoding="utf8"))
STAND = sys.argv[1] if len(sys.argv) > 1 else ""
SIG = "✦ LUCIFER JOSHUA · I AM! ✦"

def felder(datei, func):
    """Zeilen eines Einstellungsfensters aus dem Quelltext: Name und Erklärung."""
    s = (HIER.parent / "app" / datei).read_text(encoding="utf8")
    s = s[s.index("func (a *app) " + func + "("):]
    s = s[:s.index("\n}\n")]
    out = []
    teile = re.split(r'(?:field)?\{(?=\s*"[^"\n]+",\s*(?:func|c\.))', s)[1:]
    for t in teile:
        name = json.loads(re.match(r'\s*("(?:[^"\\]|\\.)*")', t).group(1))
        texte = [json.loads(x) for x in re.findall(r'"(?:[^"\\\n]|\\.)*"', t)]
        lang = [x for x in texte if len(x) > 45]
        if lang:
            out.append((name.replace("\n  ", " "), "", lang[0]))
    return out

e = html.escape
def warn(t):
    a, _, b = t.partition("⚠")
    r = "<br>".join(e(x) for x in a.strip().split("\n") if x)
    return r + (f'<div class="w">⚠ {e(b.strip())}</div>' if b else "")

def tab(rows, kopf=("Einstellung", "Was sie macht"), cls=""):
    r = "".join(f'<tr><td class="n{" ein" if n.startswith("  ") else ""}">{e(n.strip())}</td><td>{warn(h)}</td></tr>' for n, _, h in rows)
    return f'<table class="{cls}"><thead><tr><th>{kopf[0]}</th><th>{kopf[1]}</th></tr></thead><tbody>{r}</tbody></table>'

def tabelle(kopf, *rows, cls=""):
    k = "".join(f"<th>{x}</th>" for x in kopf)
    return f'<table class="{cls}"><thead><tr>{k}</tr></thead><tbody>' + "".join("<tr>" + "".join(f'<td{" class=n" if i == 0 else ""}>{x}</td>' for i, x in enumerate(r)) + "</tr>" for r in rows) + "</tbody></table>"

W, H = 1200, 740
bildnr = 0
def bild(name, text, marken=(), schnitt=(0, 0, W, H), breite=100):
    """Bildschirmfoto mit nummerierten Marken. Koordinaten in Punkten des Fotos."""
    global bildnr
    bildnr += 1
    x0, y0, x1, y1 = schnitt
    w, h = x1 - x0, y1 - y0
    m = "".join(f'<b class="m" style="left:{(x-x0)/w*100:.2f}%;top:{(y-y0)/h*100:.2f}%">{i}</b>' for i, (x, y) in enumerate(marken, 1))
    return (f'<figure style="width:{breite}%"><div class="foto" style="aspect-ratio:{w}/{h}">'
            f'<img src="bilder/{name}.jpg" style="width:{W/w*100:.3f}%;left:{-x0/w*100:.3f}%;top:{-y0/h*100:.3f}%">{m}</div>'
            f'<figcaption><b>Bild {bildnr}</b> {text}</figcaption></figure>')

def legende(*l):
    return '<ol class="leg">' + "".join(f"<li>{x}</li>" for x in l) + "</ol>"

def tipp(t): return f'<div class="tipp"><b>Tipp</b> {t}</div>'
def achtung(t): return f'<div class="acht"><b>⚠ Achtung</b> {t}</div>'
def taste(*k): return " + ".join(f"<kbd>{x}</kbd>" for x in k)

kap, inhalt = 0, []
def h1(t):
    global kap, unter
    kap, unter = kap + 1, 0
    i = f"k{kap}"
    inhalt.append((1, i, f"{kap}", t))
    return f'<h1 id="{i}"><span>{kap}</span>{t}</h1>'
def h2(t):
    global unter
    unter += 1
    i = f"k{kap}-{unter}"
    inhalt.append((2, i, f"{kap}.{unter}", t))
    return f'<h2 id="{i}"><span>{kap}.{unter}</span>{t}</h2>'

# ---------- Zeichnungen ----------
def tentakel():
    ziele = ["Festplatten, SSD, USB", "Handys: Android, iPhone", "Linux-Platten", "NAS-Verbünde", "Netzwerk", "CD-, DVD-, Blu-ray-Images",
             "Virtuelle Rechner", "Defekte Dateien retten", "Videos reparieren", "Duplikate finden", "Alles einsortieren", "Vorschau bis 3D und CAD",
             "Platten messen", "Defender im Griff"]
    r, s, n = random.Random(7), "", len(ziele)
    cx, cy = 430, 300
    for i, z in enumerate(ziele):
        w = 2 * math.pi * (i + .5) / n - math.pi / 2
        ex, ey = cx + 318 * math.cos(w), cy + 238 * math.sin(w)
        q = r.choice((-1, 1)) * r.uniform(45, 75)
        px, py = -math.sin(w), math.cos(w)
        def p(t):
            wob = math.sin(t * math.pi * 2) * q * (.35 + .65 * t) * (1 - t * .55)
            return cx + (ex - cx) * t + px * wob, cy + (ey - cy) * t + py * wob
        li, re_ = [], []
        for k in range(41):
            t = k / 40
            x, y = p(t); x2, y2 = p(min(t + .01, 1.01))
            l = math.hypot(x2 - x, y2 - y) or 1
            d = 13 * (1 - t) ** .8 + 1.6 + .9 * math.sin(k * 1.55)
            li.append((x - (y2 - y) / l * d, y + (x2 - x) / l * d)); re_.append((x + (y2 - y) / l * d, y - (x2 - x) / l * d))
        pts = " ".join(f"{x:.1f},{y:.1f}" for x, y in li + re_[::-1])
        s += f'<polygon points="{pts}" fill="url(#t)" stroke="#0c2a20" stroke-width="1"/>'
        lx, ly = cx + 345 * math.cos(w), cy + 262 * math.sin(w)
        a = "middle" if abs(math.cos(w)) < .35 else ("start" if math.cos(w) > 0 else "end")
        s += f'<circle cx="{ex:.1f}" cy="{ey:.1f}" r="6" fill="#e9c54a"/><text x="{lx:.1f}" y="{ly+5:.1f}" text-anchor="{a}">{e(z)}</text>'
    return (f'<svg class="gr" viewBox="-120 0 1100 600"><defs><radialGradient id="t" gradientUnits="userSpaceOnUse" cx="{cx}" cy="{cy}" r="330">'
            f'<stop offset="0" stop-color="#0f3d2e"/><stop offset=".6" stop-color="#2f8f6b"/><stop offset="1" stop-color="#8fe3b8"/></radialGradient>'
            f'<clipPath id="c"><circle cx="{cx}" cy="{cy}" r="92"/></clipPath></defs>{s}<circle cx="{cx}" cy="{cy}" r="96" fill="#e9c54a"/>'
            f'<image href="bilder/gesicht.jpg" x="{cx-98}" y="{cy-98}" width="196" height="196" clip-path="url(#c)"/></svg>')

def einbruch():
    def kurve(f, c): return f'<polyline fill="none" stroke="{c}" stroke-width="4" stroke-linejoin="round" points="' + " ".join(f"{70+x*7.6:.0f},{250-f(x)*1.25:.0f}" for x in range(0, 101)) + '"/>'
    ex = lambda x: 150 + 5 * math.sin(x) if x < 28 else max(3, 150 - (x - 28) * 24)
    me = lambda x: 4 if x % 34 > 27 else 128 + 5 * math.sin(x * 1.3)
    return ('<svg class="gr" viewBox="0 0 860 310"><rect x="70" y="30" width="760" height="222" fill="#f3f7f4"/>'
            '<path d="M70 30V252H835" stroke="#444" stroke-width="2" fill="none"/>'
            '<text x="62" y="70" text-anchor="end" class="k">schnell</text><text x="62" y="250" text-anchor="end" class="k">steht</text><text x="830" y="275" text-anchor="end" class="k">Zeit</text>'
            + kurve(ex, "#c0392b") + kurve(me, "#1f7a57") +
            '<text x="312" y="60" fill="#c0392b" class="f">Zwischenspeicher voll: Einbruch</text><text x="292" y="215" fill="#c0392b" class="k">ohne Schutz: kriecht nur noch</text>'
            '<text x="545" y="112" fill="#1f7a57" class="f">Medusa: kurze Pause, dann wieder voll da</text>'
            '<text x="70" y="300" class="k">Schema, keine Messung. Wie deine Platte sich verhält, zeigt der Dauertest.</text></svg>')

def platte():
    def eine(x, arm, dreh, titel, unter):
        a = math.radians(arm)
        px, py = x + 92, 158
        return (f'<g><rect x="{x-88}" y="22" width="208" height="176" rx="12" fill="#dfe7e2" stroke="#7a8c83"/><circle cx="{x}" cy="100" r="68" fill="#b9c6bf" stroke="#5c6f65" stroke-width="2"/>'
                f'<circle cx="{x}" cy="100" r="46" fill="none" stroke="#9fb0a7"/><circle cx="{x}" cy="100" r="16" fill="#5c6f65"/>'
                f'<path d="M{x-40} 58 A58 58 0 0 1 {x+40} 58" fill="none" stroke="#1f7a57" stroke-width="{dreh}" stroke-dasharray="{"none" if dreh>4 else "6 7"}"/>'
                f'<line x1="{px}" y1="{py}" x2="{px+108*math.cos(a):.0f}" y2="{py+108*math.sin(a):.0f}" stroke="#c79a22" stroke-width="9" stroke-linecap="round"/><circle cx="{px}" cy="{py}" r="12" fill="#8a6a12"/>'
                f'<text x="{x+16}" y="224" text-anchor="middle" class="f">{titel}</text><text x="{x+16}" y="245" text-anchor="middle" class="k">{unter}</text></g>')
    return '<svg class="gr" viewBox="0 0 960 255">' + eine(100, 212, 6, "arbeitet oder ist wach", "volle Drehzahl, Köpfe draußen") + eine(338, 272, 6, "Köpfe geparkt", "nach etwa 2 Minuten Ruhe") + eine(576, 272, 3, "Drehzahl reduziert", "nach etwa 4 Minuten Ruhe") + eine(814, 272, 0, "steht still", "Aufwachen dauert Sekunden") + "</svg>"

def raid():
    def p(x, y, t, l):
        s = f'<rect x="{x}" y="{y}" width="120" height="{34*len(l)+34}" rx="8" fill="#dfe7e2" stroke="#7a8c83"/><text x="{x+60}" y="{y+20}" text-anchor="middle" class="k">{t}</text>'
        for i, (b, f) in enumerate(l): s += f'<rect x="{x+10}" y="{y+28+34*i}" width="100" height="30" rx="3" fill="{f}"/><text x="{x+60}" y="{y+48+34*i}" text-anchor="middle" fill="#fff" class="k">{b}</text>'
        return s
    g, o = "#1f7a57", "#a67c12"
    return ('<svg class="gr" viewBox="0 0 960 265"><g>'
            + p(20, 40, "Platte 1", [("Teil 1", g), ("Teil 2", g), ("Teil 3", g)]) + p(155, 40, "Platte 2", [("Teil 1", g), ("Teil 2", g), ("Teil 3", g)])
            + p(355, 40, "Platte 1", [("Teil 1", g), ("Teil 3", g), ("Teil 5", g)]) + p(490, 40, "Platte 2", [("Teil 2", o), ("Teil 4", o), ("Teil 6", o)])
            + p(690, 40, "Platte 1", [("Teil 1", g), ("Teil 2", g), ("Teil 3", g)]) + p(825, 40, "Platte 2", [("Teil 4", o), ("Teil 5", o), ("Teil 6", o)])
            + '<text x="147" y="24" text-anchor="middle" class="f">RAID 1, gespiegelt</text><text x="482" y="24" text-anchor="middle" class="f">RAID 0, abwechselnd</text><text x="817" y="24" text-anchor="middle" class="f">aneinandergehängt</text>'
            '<text x="147" y="205" text-anchor="middle" class="k">Alles doppelt.</text><text x="147" y="225" text-anchor="middle" class="k">Eine Platte genügt zum Lesen.</text>'
            '<text x="482" y="205" text-anchor="middle" class="k">Doppelter Platz.</text><text x="482" y="225" text-anchor="middle" class="k">Nur beide zusammen sind lesbar.</text>'
            '<text x="817" y="205" text-anchor="middle" class="k">Doppelter Platz.</text><text x="817" y="225" text-anchor="middle" class="k">Medusa braucht beide.</text></g></svg>')

def rettung():
    s = ""
    reihen = [("1. Durchgang", "große Stücke, springt über Kaputtes hinweg", "ggggggxxxxxxgggggggggxxxxgggggg"), ("2. Durchgang", "kleinere Stücke in den Lücken", "gggggggmxxxxgggggggggmxxgggggg"),
              ("3. Durchgang", "ganz kleine Stücke, von beiden Seiten", "gggggggmmxxmgggggggggmmxgggggg")]
    for j, (a, b, z) in enumerate(reihen):
        y = 12 + j * 62
        s += f'<text x="0" y="{y+16}" class="f">{a}</text><text x="0" y="{y+35}" class="k">{b}</text>'
        for i, c in enumerate(z): s += f'<rect x="{350+i*19}" y="{y}" width="17" height="38" fill="{dict(g="#1f7a57", m="#e0b93c", x="#c0392b")[c]}"/>'
    return f'<svg class="gr" viewBox="0 0 930 215">{s}<g class="k"><rect x="350" y="194" width="14" height="14" fill="#1f7a57"/><text x="370" y="206" class="k">gelesen</text><rect x="460" y="194" width="14" height="14" fill="#e0b93c"/><text x="480" y="206" class="k">dazu geholt</text><rect x="600" y="194" width="14" height="14" fill="#c0392b"/><text x="620" y="206" class="k">bleibt als Lücke leer</text></g></svg>'

# ---------- Text ----------
exec((HIER / "text.py").read_text(encoding="utf8"))

# ---------- Zusammenbau ----------
CSS = (HIER / "stil.css").read_text(encoding="utf8")

def verzeichnis(seiten):
    return "".join(f'<a class="z{s}" href="#{i}"><span class="nr">{n}</span><span class="t">{t}</span><span class="p"></span><span class="s">{seiten.get(i, "00")}</span></a>' for s, i, n, t in inhalt)

def seite(seiten):
    return f"""<!doctype html><html lang="de"><head><meta charset="utf-8"><title>Medusa Commander 2.0 – Bedienungsanleitung</title><style>{CSS}</style></head><body>
<section class="titel"><img src="bilder/titel.jpg" alt="Medusa Commander 2.0, Bedienungsanleitung, {SIG}"></section>
{WILLKOMMEN}
<section class="toc"><h1 class="ohne" id="inhalt">Inhalt</h1><p class="klein">Ein Klick auf eine Zeile springt zur Stelle. Zurück geht es über „Inhalt“ in der Seitenleiste deines PDF-Programms.</p>{verzeichnis(seiten)}</section>
{INHALT}</body></html>"""

def titelblatt():
    return f"""<!doctype html><html lang="de"><head><meta charset="utf-8"><style>
@font-face{{font-family:G;src:url(../assets/serif-bold.ttf)}}@font-face{{font-family:M;src:url(../assets/mono.ttf)}}
*{{margin:0;box-sizing:border-box}}body{{width:1050px;height:1485px;background:#030605;position:relative;overflow:hidden;color:#cfe;text-align:center;font-family:M}}
.bg{{position:absolute;inset:0;background:url(bilder/wurzeln.jpg) center/cover;opacity:.75}}
.v{{position:absolute;inset:0;background:radial-gradient(circle at 50% 43%,rgba(0,0,0,.9) 0 24%,rgba(0,0,0,.15) 58%,rgba(0,0,0,.85) 100%)}}
.k{{position:absolute;left:225px;top:345px;width:600px;height:600px;-webkit-mask:radial-gradient(circle,#000 52%,transparent 70%)}}
.g{{font-family:G;background:linear-gradient(#fff6c4 0,#f6d36e 28%,#c48e28 50%,#845410 54%,#d6a43a 74%,#ffe696 100%);-webkit-background-clip:text;color:transparent;filter:drop-shadow(2px 3px 0 #5a3a08) drop-shadow(4px 7px 5px #000)}}
.s{{background:linear-gradient(90deg,#8fe6b9,#e9c54a);-webkit-background-clip:text;color:transparent;white-space:nowrap}}
.a{{position:absolute;left:0;right:0}}
.band{{position:absolute;left:0;right:0;top:0;height:66px;background:rgba(3,6,5,.85);border-bottom:2px solid #96702a;font-size:25px;line-height:64px}}
</style></head><body><div class="bg"></div><div class="v"></div><img class="k" src="bilder/gesicht.jpg">
<div class="band"><span class="s">{SIG}</span></div>
<div class="a g" style="top:118px;font-size:120px;line-height:1.05">Ψ</div><div class="a g" style="top:252px;font-size:68px;line-height:1.1">Medusa Commander 2.0</div>
<div class="a" style="top:965px;font-size:44px;color:#9fe8c3">Bedienungsanleitung</div>
<div class="a" style="top:1035px;font-size:23px;line-height:1.6;color:#b9cfc4">Der lebendige Dateimanager<br>mit echter GPU-Oberfläche</div>
<div class="a s" style="top:1180px;font-size:52px">{SIG}</div>
<div class="a" style="top:1390px;font-size:20px;color:#7f978b">Beta · Stand {STAND}</div></body></html>"""

def kopfband():
    return f"""<!doctype html><html><head><meta charset="utf-8"><style>@font-face{{font-family:G;src:url(../assets/serif-bold.ttf)}}@font-face{{font-family:M;src:url(../assets/mono.ttf)}}
*{{margin:0}}body{{width:1050px;height:52px;background:#050b09 url(bilder/wurzeln.jpg) 50% 40%/1400px;position:relative;overflow:hidden}}
div{{position:absolute;line-height:52px;top:0}}.v{{inset:0;background:rgba(3,6,5,.72);border-bottom:2px solid #96702a;box-sizing:border-box}}
.g{{left:70px;font:25px/50px G;background:linear-gradient(#fff6c4 14px,#f6d36e 20px,#c48e28 26px,#845410 27px,#d6a43a 33px,#ffe696 38px);-webkit-background-clip:text;color:transparent}}
.s{{right:70px;font:19px/50px M;background:linear-gradient(90deg,#8fe6b9,#e9c54a);-webkit-background-clip:text;color:transparent}}</style></head>
<body><div class="v"></div><div class="g">Ψ Medusa Commander 2.0</div><div class="s">{SIG}</div></body></html>"""

if __name__ == "__main__":
    seiten = json.loads((HIER / "seiten.json").read_text()) if (HIER / "seiten.json").exists() else {}
    (HIER / "titel.html").write_text(titelblatt(), encoding="utf8")
    (HIER / "kopf.html").write_text(kopfband(), encoding="utf8")
    (HIER / "anleitung.html").write_text(seite(seiten), encoding="utf8")
