package app

import (
	"sync/atomic"
	"testing"
	"time"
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
		if g := aiFind(c.l, func(p uint32) uint64 { return mem[p] }); g != c.want {
			t.Errorf("%s: %q statt %q", c.what, g, c.want)
		}
	}
	var k aiKeeper
	now := time.Now()
	for i, c := range []struct {
		after time.Duration
		name  string
		want  string
	}{{0, "", ""}, {0, "Ollama", "Ollama"}, {9 * time.Second, "", "Ollama"}, {12 * time.Second, "", ""}} {
		if g := k.add(now.Add(c.after), c.name); g != c.want {
			t.Error(i, g)
		}
	}
}

func TestBgAI(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	q := atomic.LoadInt32(&bgQuality)
	n := "Ollama"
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
	if BgQuality() != BgStill || !BgReduced() || a.bgText() != "volle Animation (Ollama rechnet: Standbild)" {
		t.Error(BgQuality(), BgReduced(), a.bgText())
	}
	if a.setBg(BgLow); BgQuality() != BgLow { // von Hand geht vor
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
