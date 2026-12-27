package app

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Defender-Test im Medusa-Menü: schreibt und liest Testdateien verschiedener Arten
// und Größen am Ziel, erst mit Prüfung, dann mit Ausnahme, und misst dabei die
// Prozessorlast von Defender. So zeigt sich, wobei sie ansteigt.

type defCase struct {
	name string
	ext  string
	make func() []byte
}

// defLoad: was Defender bei einer Art gebraucht hat, in Prozent des ganzen PCs.
type defLoad struct {
	avg, peak float64
	files     int
	bytes     int64
	ok        bool
}

type defRow struct {
	name       string
	with, free defLoad // mit Prüfung, mit Ausnahme
}

var (
	defTestTime = 2500 * time.Millisecond // so lange je Art schreiben
	defTestRest = time.Second             // Defender arbeitet danach noch kurz weiter
)

const (
	defTestMax = 300 << 20 // höchstens so viel je Art
	defHigh    = 40        // Prozent: ab hier gilt die Last als sehr hoch
)

func randBytes(head string, n int) []byte {
	b := make([]byte, n)
	r := rand.NewChaCha8([32]byte{byte(rand.Uint32()), byte(rand.Uint32()), byte(rand.Uint32()), byte(rand.Uint32())})
	r.Read(b)
	copy(b, head)
	return b
}

func randText(n int) []byte {
	words := []string{"var ", "function ", "return ", "Medusa ", "Datei ", "= ", "(x) ", "{ ", "} ", "if ", "Test ", ";\r\n"}
	var b bytes.Buffer
	for b.Len() < n {
		b.WriteString(words[rand.IntN(len(words))])
		if rand.IntN(9) == 0 {
			fmt.Fprintf(&b, "a%d ", rand.Uint32())
		}
	}
	return b.Bytes()[:n]
}

// randZip: ein echtes Archiv mit vielen Dateien darin. Defender packt so etwas aus.
func randZip(names func(i int) string, n, size int) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for i := range n {
		if w, err := z.Create(names(i)); err == nil {
			w.Write(randText(size))
		}
	}
	z.Close()
	return b.Bytes()
}

var defCases = []defCase{
	{"Bilder, klein (100 KB)", ".jpg", func() []byte { return randBytes("\xff\xd8\xff\xe0\x00\x10JFIF\x00", 100<<10) }},
	{"Bilder, groß (5 MB)", ".jpg", func() []byte { return randBytes("\xff\xd8\xff\xe0\x00\x10JFIF\x00", 5<<20) }},
	{"Musik (4 MB)", ".mp3", func() []byte { return randBytes("ID3\x03\x00\x00\x00\x00\x00\x00\xff\xfb\x90\x00", 4<<20) }},
	{"Videos (50 MB)", ".mp4", func() []byte { return randBytes("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom", 50<<20) }},
	{"Texte, Skripte (20 KB)", ".js", func() []byte { return randText(20 << 10) }},
	{"PDF (500 KB)", ".pdf", func() []byte { return randBytes("%PDF-1.4\n", 500<<10) }},
	{"ZIP-Archive", ".zip", func() []byte {
		return randZip(func(i int) string { return fmt.Sprintf("Ordner/Datei %d.txt", i) }, 60, 30<<10)
	}},
	{"Android-Apps (APK)", ".apk", func() []byte {
		return randZip(func(i int) string { return fmt.Sprintf("assets/www/teil%d.js", i) }, 60, 30<<10)
	}},
}

// defRun schreibt und liest Dateien einer Art und misst Defender dabei.
func defRun(dir string, c defCase, times func() (cpuRaw, bool), stop func() bool) (l defLoad, err error) {
	if err = os.MkdirAll(lp(dir), 0o777); err != nil {
		return l, err
	}
	defer os.RemoveAll(lp(dir))
	first, ok := times()
	if !ok {
		return l, errors.New("Die Prozessorlast lässt sich nicht lesen.")
	}
	last, at := first, time.Now()
	look := func() {
		if time.Since(at) < 400*time.Millisecond {
			return
		}
		at = time.Now()
		if n, ok := times(); ok {
			if u, ok := n.since(last); ok {
				l.peak = max(l.peak, u.def)
			}
			last = n
		}
	}
	for t := time.Now(); time.Since(t) < defTestTime && l.bytes < defTestMax; look() {
		if stop() {
			return l, errCancelled
		}
		b := c.make()
		f := filepath.Join(dir, fmt.Sprintf("Test %d%s", l.files, c.ext))
		if err = os.WriteFile(lp(f), b, 0o644); err != nil {
			return l, err
		}
		if _, err = os.ReadFile(lp(f)); err != nil {
			return l, err
		}
		l.files++
		l.bytes += int64(len(b))
	}
	for t := time.Now(); time.Since(t) < defTestRest && !stop(); look() {
		time.Sleep(50 * time.Millisecond)
	}
	end, _ := times()
	u, _ := end.since(first)
	l.avg, l.peak, l.ok = u.def, max(l.peak, u.def), true
	return l, nil
}

func (l defLoad) text() string {
	if !l.ok {
		return "      –      "
	}
	return fmt.Sprintf("%3.0f %% (%3.0f %%)", l.avg, l.peak)
}

func defTable(rows []defRow) []string {
	l := []string{fmt.Sprintf("  %-24s %-14s %s", "Dateiart", "mit Prüfung", "mit Ausnahme")}
	for _, r := range rows {
		mark := "  "
		if max(r.with.peak, r.free.peak) >= defHigh {
			mark = "⚠ "
		}
		l = append(l, fmt.Sprintf("%s%-24s %-14s %s", mark, r.name, r.with.text(), r.free.text()))
	}
	return l
}

// defVerdict: was der Test ergeben hat. blocked: Windows nahm die Ausnahme nicht an.
func defVerdict(rows []defRow, blocked bool) string {
	var top, rest *defRow
	var with, free float64
	n := 0
	for i := range rows {
		r := &rows[i]
		if top == nil || r.with.peak > top.with.peak {
			top = r
		}
		if r.free.ok {
			if n++; rest == nil || r.free.peak > rest.free.peak {
				rest = r
			}
			with, free = with+r.with.avg, free+r.free.avg
		}
	}
	if top == nil {
		return ""
	}
	s := fmt.Sprintf("Am meisten arbeitet Defender bei: %s, bis %.0f %%.", top.name, top.with.peak)
	switch {
	case blocked:
		return s + "\n⚠ Windows hat die Ausnahme nicht übernommen, meist wegen des\n  Manipulationsschutzes. Den Zielordner bitte von Hand ausschließen."
	case n == 0:
		return s
	case with/float64(n) < 3:
		return s + "\nDefender hatte insgesamt kaum etwas zu tun. Vielleicht ist dieser Ordner\nschon ausgenommen oder der Echtzeitschutz aus."
	case free > with/2:
		return s + fmt.Sprintf("\n⚠ Die Ausnahme hilft kaum. Mit ihr noch am meisten: %s, bis %.0f %%.", rest.name, rest.free.peak)
	}
	return s + "\n✔ Die Ausnahme wirkt."
}

// defenderTest: Medusa-Menü › Windows-Defender testen.
func (a *app) defenderTest() {
	if slowEdition {
		return
	}
	const title = "Windows-Defender testen"
	if !defenderPresent() && os.Getenv("MEDUSA_FAKECPU") == "" {
		a.message(title, "Auf diesem PC ist der Windows-Defender nicht aktiv, oder es läuft ein\nanderes Schutzprogramm.")
		return
	}
	dst := ""
	for _, p := range []*panel{a.p[1-a.act], a.p[a.act]} { // dorthin würde auch kopiert
		if dst == "" && p.path != computerPath && !isDevicePath(p.path) && !isLocalAgg(p.path) && !discView(p.path) {
			dst = p.path
		}
	}
	if dst == "" {
		a.message(title, "Bitte zuerst in einem der beiden Fenster einen Ordner auf der Festplatte\nöffnen, in den du kopieren willst.")
		return
	}
	if a.choose(title, fmt.Sprintf("Medusa schreibt Testdateien nach\n%s\nund misst, wie stark Defender dabei den Prozessor belastet: kleine und\ngroße Dateien, Bilder, Musik, Videos, Archive und Apps, jede Art einmal\nmit Prüfung und einmal mit Ausnahme.\n\nDauert etwa eine Minute. Danach ist alles wieder gelöscht.", tail(dst, 70)), false, "Testen", "Abbrechen") != 0 {
		return
	}
	if free, _ := freeSpace(dst); free < 2<<30 {
		a.message(title, "Dort sind weniger als 2 GB frei, zu wenig für den Test.")
		return
	}
	var rows []defRow
	blocked := false
	err := a.busyLive("⚠ Bitte solange nichts anderes am PC machen, sonst stimmen die Werte nicht!", "", 78, 13, nil, func(stop func() bool, show func(string, []string)) error {
		tmp, err := os.MkdirTemp(lp(dst), "~medusa-defender-")
		if err != nil {
			return err
		}
		defer func() {
			for i := 0; i < 10 && os.RemoveAll(tmp) != nil; i++ { // Defender hält noch etwas fest
				time.Sleep(300 * time.Millisecond)
			}
		}()
		for _, c := range defCases {
			rows = append(rows, defRow{name: c.name})
		}
		show(title, append(defTable(rows), "", "► Defender prüft für die Messung kurz wieder mit ..."))
		defer defPause()()
		round := func(sub, what string, to func(*defRow) *defLoad) error {
			for i, c := range defCases {
				show(title, append(defTable(rows), "", fmt.Sprintf("► %s: %s (%d von %d)", what, c.name, i+1, len(defCases))))
				l, err := defRun(filepath.Join(tmp, sub, fmt.Sprint(i)), c, cpuTimes, stop)
				if err != nil {
					return err
				}
				*to(&rows[i]) = l
			}
			return nil
		}
		if err = round("a", "mit Prüfung", func(r *defRow) *defLoad { return &r.with }); err != nil {
			return err
		}
		show(title, append(defTable(rows), "", "► Ausnahme wird eingetragen ..."))
		free := filepath.Join(tmp, "b")
		os.MkdirAll(free, 0o777)
		undo, no, err := defTrial(strings.TrimPrefix(free, `\\?\`))
		if err != nil {
			devLog("Defender-Test: Ausnahme: %v", err)
			blocked = true
			return nil
		}
		defer undo()
		blocked = no
		time.Sleep(time.Second)
		return round("b", "mit Ausnahme", func(r *defRow) *defLoad { return &r.free })
	})
	if err == errCancelled {
		return
	}
	if err != nil {
		a.message(title, "⚠ Der Test ließ sich nicht zu Ende führen:\n"+err.Error())
		return
	}
	text := strings.Join(defTable(rows), "\n") + "\n\nLast von Defender im Schnitt, in Klammern die Spitze.\n\n" + defVerdict(rows, blocked)
	if f, e := os.OpenFile(filepath.Join(appDir(), "defender-test.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); e == nil {
		f.WriteString(strings.ReplaceAll(fmt.Sprintf("=== %s  %s\n%s\n\n", time.Now().Format("02.01.2006 15:04"), dst, text), "\n", "\r\n"))
		f.Close()
	}
	a.message(title, text+"\n\nGespeichert in defender-test.txt.")
}
