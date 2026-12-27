package app

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"
)

func TestAIFind(t *testing.T) {
	mem := map[uint32]uint64{7: 600 << 20, 8: 5 << 30}
	for _, c := range []struct {
		what string
		l    []procInfo
		want string
	}{
		{"nichts", []procInfo{{1, 0, "explorer.exe"}, {8, 1, "firefox.exe"}}, ""},
		{"Ollama wartet nur", []procInfo{{2, 1, "ollama app.exe"}, {3, 2, "ollama.exe"}}, ""},
		{"Ollama im Eingabefenster, ohne Modell", []procInfo{{3, 2, "ollama.exe"}, {4, 9, "ollama.exe"}}, ""},
		{"Ollama mit Modell", []procInfo{{5, 3, "ollama.exe"}, {2, 1, "ollama app.exe"}, {3, 2, "ollama.exe"}}, "Ollama"},
		{"älteres Ollama", []procInfo{{3, 2, "ollama.exe"}, {5, 3, "ollama_llama_server.exe"}}, "Ollama"},
		{"LM Studio offen", []procInfo{{7, 1, "LM Studio.exe"}}, ""},
		{"LM Studio mit Modell", []procInfo{{7, 1, "LM Studio.exe"}, {8, 7, "LM Studio.exe"}}, "LM Studio"},
		{"llama.cpp", []procInfo{{7, 1, "Llama-Server.exe"}}, "llama.cpp"},
		{"KoboldCpp", []procInfo{{7, 1, "koboldcpp_cu12.exe"}}, "KoboldCpp"},
	} {
		if g := aiFind(c.l, aiSee{mem: func(p uint32) uint64 { return mem[p] }}); g != c.want {
			t.Errorf("%s: %q statt %q", c.what, g, c.want)
		}
	}
}

func TestAIWatch(t *testing.T) {
	now := time.Now()
	cpu := map[uint32]time.Duration{}
	var w aiWatch
	mem := map[uint32]uint64{5: 3 << 30} // darin liegt das Modell
	step := func(what string, secs int, l []procInfo, gpu map[uint32]uint64, want string) {
		t.Helper()
		got := ""
		for range secs {
			now = now.Add(time.Second)
			got = w.add(now, l, aiSee{func(p uint32) uint64 { return mem[p] }, func(p uint32) time.Duration { return cpu[p] }, gpu, nil, nil}, 99)
		}
		if got != want {
			t.Errorf("%s: %q statt %q", what, got, want)
		}
	}
	none, serve := map[uint32]uint64{}, []procInfo{{2, 1, "ollama app.exe"}, {3, 2, "ollama.exe"}, {9, 1, "dwm.exe"}, {99, 1, "medusa.exe"}}
	step("lief schon beim Start", 5, serve, none, "")
	run := append(serve[:4:4], procInfo{4, 8, "ollama.exe"})
	step("„ollama run“ eingetippt, lädt noch nicht", 1, run, none, "Ollama")
	step("nur das Eingabefenster offen", 40, run, none, "")
	cpu[3] += 400 * time.Millisecond
	step("Anfrage von einem anderen Programm", 1, run, none, "Ollama")
	load := append(run[:5:5], procInfo{5, 3, "ollama.exe"})
	step("Modell lädt und bleibt", 300, load, none, "Ollama")
	step("gleich nach dem Entladen", 5, run, none, "Ollama")
	step("danach", 10, run, none, "")
	cpu[3] += 20 * time.Millisecond
	step("etwas Leerlauf-Rechenzeit", 1, run, none, "")
	step("Grafikspeicher steigt langsam", 1, append(run[:5:5], procInfo{6, 1, "video.exe"}), map[uint32]uint64{6: 700 << 20, 9: 5 << 30, 99: 5 << 30}, "")
	py := append(run[:5:5], procInfo{7, 1, "python.exe"})
	step("Programm offen", 1, py, map[uint32]uint64{7: 100 << 20}, "")
	step("Grafikspeicher springt", 1, py, map[uint32]uint64{7: 4 << 30}, "python")
	step("bleibt belegt, zwischendurch nicht gemessen", 60, py, nil, "python")
	step("frei", 12, py, map[uint32]uint64{7: 100 << 20}, "")
	if g := aiFind([]procInfo{{7, 1, "LM Studio.exe"}}, aiSee{func(uint32) uint64 { return 0 }, nil, map[uint32]uint64{7: 1 << 30}, nil, nil}); g != "LM Studio" {
		t.Error("LM Studio am Grafikspeicher", g)
	}
}

func TestBgAI(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	q := atomic.LoadInt32(&bgQuality)
	n := aiNow{"Ollama", true}
	defer func() {
		atomic.StoreInt32(&bgQuality, q)
		bgAI.Store(nil)
		bgAIOff.Store(false)
		bgHand.Store(false)
		bgFresh.Store(false)
	}()
	a := &app{cfg: config{}}
	a.setBg(BgFull)
	bgAI.Store(&n)
	if BgQuality() != BgStill || !BgReduced() || a.bgText() != "volle Animation (Ollama rechnet: Standbild)" || !strings.HasPrefix(BgNotice(), "Ollama: Grafik deaktiviert, Speicher für LLM freigegeben") {
		t.Error(BgQuality(), BgReduced(), a.bgText())
	}
	if a.setBg(BgLow); BgQuality() != BgLow || BgNotice() != "" { // von Hand geht vor
		t.Error("von Hand", BgQuality())
	}
	bgHand.Store(false)
	if bgAIOff.Store(true); BgQuality() != BgLow || BgReduced() {
		t.Error("abgeschaltet", BgQuality())
	}
	bgAIOff.Store(false)
	if a.setBg(BgStill); BgReduced() {
		t.Error("eingestelltes Standbild")
	}
}

// Mehrere Grafikkarten: Nur die mit Medusa zählt.
func TestAICards(t *testing.T) {
	const nv, amd = "0x00000000_0x0000C3F1", "0x00000000_0x0000D2A0"
	const me, llm = 99, 5
	run := []procInfo{{3, 2, "ollama.exe"}, {llm, 3, "ollama.exe"}}
	for _, c := range []struct {
		what      string
		held, all map[gpuKey]uint64
		want      string
	}{
		{"eine Karte", map[gpuKey]uint64{{me, nv}: 90 << 20, {llm, nv}: 6 << 30}, map[gpuKey]uint64{{me, nv}: 99 << 20}, "Ollama"},
		{"Modell auf der anderen", map[gpuKey]uint64{{me, amd}: 90 << 20, {llm, nv}: 6 << 30}, map[gpuKey]uint64{{me, amd}: 99 << 20, {me, nv}: 1 << 20}, ""},
		{"Medusa auf dem Grafikteil im Prozessor", map[gpuKey]uint64{{me, amd}: 0, {me, nv}: 0, {llm, nv}: 6 << 30}, map[gpuKey]uint64{{me, amd}: 99 << 20}, ""},
		{"Modell auf beiden", map[gpuKey]uint64{{llm, amd}: 5 << 30, {llm, nv}: 6 << 30}, map[gpuKey]uint64{{me, amd}: 99 << 20}, "Ollama"},
		{"Karte unbekannt", map[gpuKey]uint64{{llm, nv}: 6 << 30}, nil, "Ollama"},
		{"Modell rechnet nur im Prozessor", map[gpuKey]uint64{{me, nv}: 90 << 20}, map[gpuKey]uint64{{me, nv}: 99 << 20}, "Ollama"},
	} {
		near, far := gpuSplit(c.held, c.all, me)
		if g := aiFind(run, aiSee{gpu: near, far: far}); g != c.want {
			t.Errorf("%s: %q statt %q", c.what, g, c.want)
		}
	}
}

func TestPdhRead(t *testing.T) {
	const a, b = "0x00000000_0x0000C3F1", "0x00000000_0x0000D2A0"
	names := []string{"pid_1234_luid_" + a + "_phys_0", "pid_7_luid_" + a + "_phys_0", "pid_1234_luid_" + b + "_phys_0", "_Total", "pid_9_luid_" + a + "_phys_0", "pid_1234_luid_" + a + "_phys_1"}
	vals, stat := []uint64{5 << 30, 77, 3, 9, 8, 1}, []uint64{0, 1, 0, 0, 0xC0000BC6, 0}
	const base = 0x1000
	buf := make([]uint64, 3*len(names))
	var text []uint16
	for i, n := range names {
		buf[3*i], buf[3*i+1], buf[3*i+2] = uint64(base+8*len(buf)+2*len(text)), stat[i]|0xAAAAAAAA<<32, vals[i]
		text = append(append(text, utf16.Encode([]rune(n))...), 0)
	}
	for i := 0; i < len(text); i += 4 {
		x := uint64(0)
		for j, c := range text[i:min(i+4, len(text))] {
			x |= uint64(c) << (16 * j)
		}
		buf = append(buf, x)
	}
	if m := pdhRead(buf, base, len(names)); len(m) != 3 || m[gpuKey{1234, a}] != 5<<30+1 || m[gpuKey{1234, b}] != 3 || m[gpuKey{7, a}] != 77 {
		t.Error(m)
	}
	pdhRead(buf[:4], base, 99) // unsinnige Anzahl: kein Absturz
	pdhRead(buf, base+1<<40, 5)
}

func TestAIFresh(t *testing.T) {
	old := map[uint32]bool{3: true}
	for _, c := range []struct {
		l    []procInfo
		want bool
	}{
		{[]procInfo{{3, 2, "ollama.exe"}, {9, 1, "notepad.exe"}}, false},
		{[]procInfo{{3, 2, "ollama.exe"}, {5, 3, "Ollama.exe"}}, true},
		{[]procInfo{{3, 2, "ollama.exe"}, {6, 3, "llama-server.exe"}}, true},
		{[]procInfo{{8, 2, "ollama app.exe"}}, false},
		{nil, false},
	} {
		if g := aiFresh(old, c.l); g != c.want {
			t.Error(c.l, g)
		}
	}
	// Ein Start mitten in der Pause wird gleich gemeldet
	f := filepath.Join(t.TempDir(), "ai")
	t.Setenv("MEDUSA_FAKEAI", f)
	os.WriteFile(f, []byte("3 2 ollama.exe\n"), 0o644)
	last, ok := procList()
	if !ok {
		t.Fatal("keine Liste")
	}
	if aiPause(last) != nil {
		t.Error("ohne Anlass")
	}
	time.AfterFunc(50*time.Millisecond, func() {
		os.WriteFile(f+"2", []byte("3 2 ollama.exe\n5 3 ollama.exe\n"), 0o644)
		os.Rename(f+"2", f)
	})
	t0 := time.Now()
	if l := aiPause(last); len(l) != 2 || time.Since(t0) > 350*time.Millisecond {
		t.Error(l, time.Since(t0))
	}
}

// Ollama sieht immer wieder etwas nach, ohne ein Modell zu laden: höchstens zwei Fehlalarme,
// danach läuft der Hintergrund. Kommt wirklich ein Modell, zählt es sofort.
func TestAiFalseAlarm(t *testing.T) {
	now, w := time.Now(), aiWatch{}
	const mb = 1 << 20
	mem := map[uint32]uint64{10: 60 * mb, 11: 90 * mb}
	var cpu time.Duration
	see := aiSee{mem: func(p uint32) uint64 { return mem[p] }, cpu: func(p uint32) time.Duration { return cpu }, gpu: map[uint32]uint64{}}
	serve := []procInfo{{10, 1, "ollama.exe"}}
	still := 0
	for i := range 20 * 120 { // 20 Minuten, alle 10 s etwas Rechenzeit
		if now = now.Add(500 * time.Millisecond); i%20 == 0 {
			cpu += 400 * time.Millisecond
		}
		if w.add(now, serve, see, 99) != "" {
			still++
		}
	}
	if still > 140 {
		t.Errorf("stand %d s ohne Modell", still/2)
	}
	kid := append(serve, procInfo{11, 10, "ollama.exe"})
	if w.add(now.Add(time.Second), kid, see, 99) != "Ollama" {
		t.Error("Laden nicht sofort bemerkt")
	}
	for i := range 160 { // der Hilfsprozess bleibt ohne Modell liegen
		w.add(now.Add(time.Duration(i+3)*500*time.Millisecond), kid, see, 99)
	}
	if now = now.Add(82 * time.Second); w.add(now, kid, see, 99) != "" {
		t.Error("leerer Hilfsprozess hält den Hintergrund an")
	}
	mem[11] = 3000 * mb
	if w.add(now.Add(time.Second), kid, see, 99) != "Ollama" {
		t.Error("geladenes Modell nicht bemerkt")
	}
}
