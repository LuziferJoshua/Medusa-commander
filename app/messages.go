package app

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// SMS und MMS über USB-Debugging. Android führt sie in einer geschützten Datenbank,
// die sich nur abfragen lässt („content query“). Manche Hersteller sperren auch das.
// Daneben liest Medusa Sicherungen der App „SMS Backup & Restore“ (sms-*.xml).

const msgDir = "SMS und MMS"

type message struct {
	at                      time.Time
	number, name, dir, kind string
	text, files             string
}

var (
	reMsgRow = regexp.MustCompile(`^Row: \d+ _id=(\d+), `)
	smsBox   = map[string]string{"1": "empfangen", "2": "gesendet", "3": "Entwurf", "4": "Ausgang", "5": "nicht gesendet", "6": "wartet"}
)

// parseRows wertet „content query“ mit _id als erster Spalte aus. Die letzte Spalte
// darf Kommas und Zeilenumbrüche enthalten.
func parseRows(out string, cols ...string) (rows []map[string]string) {
	var cur []string
	flush := func() {
		if len(cur) == 0 {
			return
		}
		line := strings.Join(cur, "\n")
		cur = nil
		m := reMsgRow.FindStringSubmatch(line)
		r := map[string]string{"_id": m[1]}
		rest := line[len(m[0]):]
		for i, c := range cols {
			v, ok := strings.CutPrefix(rest, c+"=")
			if !ok {
				return
			}
			rest = ""
			if i+1 < len(cols) {
				v, rest, ok = strings.Cut(v, ", "+cols[i+1]+"=")
				if !ok {
					return
				}
				rest = cols[i+1] + "=" + rest
			}
			if v != "NULL" {
				r[c] = v
			}
		}
		rows = append(rows, r)
	}
	for _, l := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		if reMsgRow.MatchString(l) {
			flush()
			cur = []string{l}
		} else if len(cur) > 0 {
			cur = append(cur, l)
		}
	}
	if n := len(cur); n > 1 && cur[n-1] == "" { // Zeilenende der Ausgabe
		cur = cur[:n-1]
	}
	flush()
	return rows
}

// msgTime: SMS zählt in Millisekunden, MMS in Sekunden.
func msgTime(s string) time.Time {
	n, _ := strconv.ParseInt(s, 10, 64)
	switch {
	case n <= 0:
		return time.Time{}
	case n < 1e11:
		return time.Unix(n, 0)
	}
	return time.UnixMilli(n)
}

// numKey macht Schreibweisen einer Nummer vergleichbar.
func numKey(s string) string {
	d := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
	if len(d) < 6 { // Dienste und Kurzwahlen, auch Namen wie „Telekom“
		return strings.ToLower(strings.TrimSpace(s))
	}
	return d[max(0, len(d)-9):]
}

// mmsExt: Endung zu einer Art von Anhang, "" = kein Anhang (Text, Ablauf).
func mmsExt(ct string) string {
	ct, _, _ = strings.Cut(strings.ToLower(ct), ";")
	if e, ok := map[string]string{"text/plain": "", "application/smil": "", "": "", "image/jpeg": ".jpg", "image/jpg": ".jpg", "image/pjpeg": ".jpg", "text/x-vcard": ".vcf", "text/vcard": ".vcf", "text/x-vcalendar": ".ics",
		"video/3gpp": ".3gp", "video/quicktime": ".mov", "audio/amr": ".amr", "audio/mpeg": ".mp3", "audio/mp4": ".m4a", "application/pdf": ".pdf", "image/svg+xml": ".svg"}[ct]; ok {
		return e
	}
	_, sub, _ := strings.Cut(ct, "/")
	if sub = safeName(strings.TrimPrefix(sub, "x-")); sub == "" || len(sub) > 8 {
		return ".dat"
	}
	return "." + sub
}

// phoneMessages liest alles aus der Datenbank. run führt einen Befehl am Handy aus,
// raw holt Bytes. Anhänge kommen nach dir, eine Datei nach der anderen.
func phoneMessages(run func(string) (string, error), raw func(string) ([]byte, error), dir string, stop func() bool, show func(string)) (l []message, files, lost int, err error) {
	q := func(uri, proj string, cols ...string) []map[string]string {
		if stop() {
			return nil
		}
		out, e := run("content query --uri '" + uri + "' --projection " + proj + " 2>&1")
		rows := parseRows(out, cols...)
		if len(rows) == 0 {
			if strings.Contains(out, "Permission Denial") || strings.Contains(out, "SecurityException") {
				err = fmt.Errorf("Android erlaubt den Zugriff auf die Nachrichten nicht")
			} else if e != nil && err == nil {
				err = e
			}
		}
		devLog("Nachrichten: %s: %d Zeilen (%v)", uri, len(rows), e)
		return rows
	}
	for _, r := range q("content://sms", "_id:address:date:type:body", "address", "date", "type", "body") {
		l = append(l, message{at: msgTime(r["date"]), number: r["address"], dir: smsBox[r["type"]], kind: "SMS", text: r["body"]})
	}
	mms := q("content://mms", "_id:thread_id:date:msg_box:sub", "thread_id", "date", "msg_box", "sub")
	if len(mms) == 0 {
		return l, 0, 0, err
	}
	// Mit wem: Unterhaltung → Empfänger → Nummer. Das sind zwei Abfragen statt einer je MMS.
	addr, who := map[string]string{}, map[string]string{}
	for _, r := range q("content://mms-sms/canonical-addresses", "_id:address", "address") {
		addr[r["_id"]] = r["address"]
	}
	for _, r := range q("content://mms-sms/conversations?simple=true", "_id:recipient_ids", "recipient_ids") {
		var n []string
		for _, id := range strings.Fields(r["recipient_ids"]) {
			if addr[id] != "" {
				n = append(n, addr[id])
			}
		}
		who[r["_id"]] = strings.Join(n, ", ")
	}
	parts := map[string][]map[string]string{}
	for _, r := range q("content://mms/part", "_id:mid:ct:text", "mid", "ct", "text") {
		parts[r["mid"]] = append(parts[r["mid"]], r)
	}
	for i, r := range mms {
		if stop() {
			break
		}
		m := message{at: msgTime(r["date"]), number: who[r["thread_id"]], dir: smsBox[r["msg_box"]], kind: "MMS"}
		var text, names []string
		if s := r["sub"]; s != "" {
			text = append(text, s)
		}
		for _, p := range parts[r["_id"]] {
			if t := p["text"]; t != "" && strings.HasPrefix(p["ct"], "text/plain") {
				text = append(text, t)
			}
			ext := mmsExt(p["ct"])
			if ext == "" || stop() {
				continue
			}
			day := "ohne Datum"
			if !m.at.IsZero() {
				day = m.at.Format("2006-01-02 1504")
			}
			n := day + " MMS " + p["_id"] + ext
			f := filepath.Join(dir, n)
			if st, e := os.Stat(lp(f)); e != nil || st.Size() == 0 {
				show(fmt.Sprintf("MMS %d von %d: Anhang wird geholt ...", i+1, len(mms)))
				b, e := raw("content read --uri content://mms/part/" + p["_id"] + " 2>/dev/null")
				if e == nil && len(b) > 0 {
					if e = os.MkdirAll(lp(dir), 0o777); e == nil {
						e = writeWhole(f, b, m.at)
					}
				}
				if e != nil || len(b) == 0 {
					lost++
					continue
				}
			}
			files++
			names = append(names, n)
		}
		m.text, m.files = strings.Join(text, "\n"), strings.Join(names, ", ")
		l = append(l, m)
	}
	return l, files, lost, err
}

// writeWhole schreibt daneben und tauscht dann, damit nie eine halbe Datei bleibt.
func writeWhole(p string, b []byte, at time.Time) error {
	if err := os.WriteFile(lp(p+".neu"), b, 0o644); err != nil {
		os.Remove(lp(p + ".neu"))
		return err
	}
	if !at.IsZero() {
		os.Chtimes(lp(p+".neu"), at, at)
	}
	return os.Rename(lp(p+".neu"), lp(p))
}

// parseSmsXml liest eine Sicherung von „SMS Backup & Restore“.
func parseSmsXml(b []byte) (l []message) {
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Strict = false
	for {
		t, err := d.Token()
		if err != nil {
			return l
		}
		e, ok := t.(xml.StartElement)
		if !ok || e.Name.Local != "sms" {
			continue
		}
		v := map[string]string{}
		for _, a := range e.Attr {
			if a.Value != "null" {
				v[a.Name.Local] = a.Value
			}
		}
		m := message{at: msgTime(v["date"]), number: v["address"], dir: smsBox[v["type"]], kind: "SMS", text: v["body"], name: v["contact_name"]}
		if m.name == "(Unknown)" {
			m.name = ""
		}
		if m.number != "" || m.text != "" {
			l = append(l, m)
		}
	}
}

// xmlMessages sucht solche Sicherungen auf allen Speichern.
func xmlMessages(sts []adbStorage, run func(string) (string, error), stop func() bool) (l []message, files int) {
	for _, st := range sts {
		if stop() {
			break
		}
		out, _ := run("find " + shq(st.path+"/") + ` -type f -iname 'sms-*.xml' -size -204800 2>/dev/null | head -n 50; true`) // bis 100 MB
		for _, p := range strings.Split(out, "\n") {
			if p = strings.TrimRight(p, "\r"); !strings.HasPrefix(p, st.path+"/") || stop() {
				continue
			}
			if b, e := run("cat " + shq(p) + " 2>/dev/null; true"); e == nil {
				if x := parseSmsXml([]byte(b)); len(x) > 0 {
					l, files = append(l, x...), files+1
				}
			}
		}
	}
	return l, files
}

// msgTidy: doppelte weg (Datenbank und Sicherung), Namen dazu, nach Datum geordnet.
func msgTidy(l []message, book []phoneEntry) (out []message) {
	names := map[string]string{}
	for _, e := range book {
		if k := numKey(e.number); names[k] == "" {
			names[k] = e.name
		}
	}
	seen := map[string]bool{}
	for _, m := range l {
		k := fmt.Sprint(m.at.Unix(), "|", numKey(m.number), "|", m.dir, "|", m.kind, "|", m.text)
		if m.kind == "SMS" && seen[k] {
			continue
		}
		seen[k] = true
		if m.name == "" {
			var n []string
			for _, x := range strings.Split(m.number, ", ") {
				if v := names[numKey(x)]; v != "" {
					n = append(n, v)
				}
			}
			m.name = strings.Join(n, ", ")
		}
		out = append(out, m)
	}
	slices.SortStableFunc(out, func(a, b message) int { return a.at.Compare(b.at) })
	return out
}

func writeMessages(path string, l []message) error {
	var rows [][]string
	for _, m := range l {
		day := ""
		if !m.at.IsZero() {
			day = m.at.Format("2006-01-02 15:04:05")
		}
		rows = append(rows, []string{day, m.name, m.number, m.dir, m.kind, m.text, m.files})
	}
	return writeTable(path, msgDir, []tableCol{{"Datum", 20}, {"Name", 28}, {"Telefonnummer", 22}, {"Richtung", 13}, {"Art", 7}, {"Text", 90}, {"Anhänge", 40}}, rows)
}

// saveMessages holt alles und sagt, was herauskam.
func saveMessages(serial, name, dst string, stop func() bool, show func(string)) string {
	const t = "SMS und MMS: "
	if serial == "" {
		return t + "nicht dabei. Dafür muss am Handy USB-Debugging an sein."
	}
	run := func(cmd string) (string, error) { return adbRunT(3*time.Minute, "-s", serial, "shell", cmd) }
	raw := func(cmd string) ([]byte, error) {
		s, err := adbRunT(time.Minute, "-s", serial, "exec-out", cmd)
		return []byte(s), err
	}
	dir := filepath.Join(dst, msgDir)
	l, files, lost, err := phoneMessages(run, raw, filepath.Join(dir, "Anhänge"), stop, show)
	show("SMS: Sicherungen am Handy werden gesucht ...")
	x, n := xmlMessages(adbRoots(serial), run, stop)
	if stop() { // keine halbe Tabelle über eine ganze schreiben
		return ""
	}
	if l = append(l, x...); len(l) == 0 {
		if err != nil {
			return t + "nicht dabei. " + firstLine(err.Error()) + ".\nAusweg: am Handy mit der App „SMS Backup & Restore“ sichern, dann noch\neinmal starten. Medusa liest die Sicherung."
		}
		return t + "keine gefunden. Entweder sind keine da, oder das Handy\nverschweigt sie (kommt bei Samsung vor)."
	}
	book, _ := adbPhones(serial)
	l = msgTidy(l, book)
	// Das Datum im Namen: Am Handy Gelöschtes bleibt in der älteren Tabelle erhalten.
	p, e := saveTable(filepath.Join(dir, "Nachrichten "+safeName(name)+time.Now().Format(" 2006-01-02")+".xlsx"), func(p string) error { return writeMessages(p, l) })
	if e != nil {
		return t + "Tabelle ließ sich nicht schreiben (" + firstLine(e.Error()) + ")."
	}
	s := fmt.Sprintf(t+"%s Nachrichten in %s", thousands(int64(len(l))), filepath.Join(msgDir, filepath.Base(p)))
	if files > 0 {
		s += fmt.Sprintf("\n%d MMS-Anhänge im Ordner „Anhänge“ daneben", files)
	}
	if lost > 0 {
		s += fmt.Sprintf("\n⚠ %d MMS-Anhänge gab das Handy nicht heraus", lost)
	}
	if n > 0 {
		s += fmt.Sprintf("\nDarin auch %d Sicherungsdateien vom Handy", n)
	}
	if err != nil {
		s += "\n⚠ " + firstLine(err.Error())
	}
	return s
}
