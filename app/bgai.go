package app

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Rechnet auf dem PC gerade eine KI (Ollama, LM Studio ...), geht der 3D-Hintergrund
// sofort auf Standbild: Die Grafikkarte gehört dann ganz dem Sprachmodell. Ist es
// wieder entladen, laufen die Würmer weiter.
//
// Ollama nach geladenen Modellen zu fragen, wäre zu spät: Es nennt sie erst, wenn sie
// fertig geladen sind. Da ist längst entschieden, wie viel davon auf die Grafikkarte
// kommt und wie viel der Prozessor rechnen muss. Darum zählen schon die ersten
// Anzeichen: ein neuer Aufruf von ollama, Rechenzeit in ollama.exe, der Hilfsprozess
// fürs Laden und ein Sprung beim Grafikspeicher.

const (
	aiEvery = 500 * time.Millisecond
	aiQuick = 100 * time.Millisecond // so oft dazwischen: Ist ein neuer Aufruf von Ollama da?
	aiGone  = 10 * time.Second       // so lange nichts mehr zu sehen: Animation läuft wieder
	aiHint  = 20 * time.Second       // so lange gilt ein Anzeichen, dann muss ein Modell da sein
	aiBig   = 2 << 30                // ab so viel Arbeitsspeicher ist ein Modell geladen
	aiGPU   = 600 << 20              // ab so viel Grafikspeicher ebenso
	aiJump  = 1 << 30                // so viel Grafikspeicher auf einmal nimmt sonst nur ein Spiel
	aiReal  = 400 << 20              // darunter hat ein Hilfsprozess kein Sprachmodell geladen
	aiIdle  = time.Minute            // so lange darf er dafür brauchen
	aiDoubt = 30 * time.Minute       // nach zwei Fehlalarmen zählen nur noch geladene Modelle
	aiCPU   = 0.25                   // so viel eines Kerns: Ollama tut etwas
)

type procInfo struct {
	pid, parent uint32
	name        string
}

// aiRunners laufen nur, solange ein Modell geladen ist.
var aiRunners = []struct{ start, title string }{
	{"llama-server", "llama.cpp"}, {"llama-cli", "llama.cpp"}, {"llama-run", "llama.cpp"}, {"llama-mtmd-cli", "llama.cpp"}, {"llama-bench", "llama.cpp"},
	{"com.docker.llama-server", "Docker Model Runner"}, {"llama-box", "llama-box"}, {"whisper-server", "whisper.cpp"}, {"whisper-cli", "whisper.cpp"},
	{"sd-server", "stable-diffusion.cpp"}, {"sd-cli", "stable-diffusion.cpp"}, {"mistralrs-server", "mistral.rs"},
	{"ollama_llama_server", "Ollama"}, {"koboldcpp", "KoboldCpp"}, {"llamafile", "llamafile"},
}

// aiHosts laufen auch ohne Modell. Dann verrät es nur der Speicher.
var aiHosts = map[string]string{
	"lm studio.exe": "LM Studio", "llmster.exe": "LM Studio", "gpt4all.exe": "GPT4All", "jan.exe": "Jan", "cortex-server.exe": "Jan", "inference.service.agent.exe": "Foundry Local",
	"msty.exe": "Msty", "anythingllm.exe": "AnythingLLM", "backyard ai.exe": "Backyard AI", "tabby.exe": "Tabby", "local-ai.exe": "LocalAI", "nexa.exe": "Nexa",
	"lemonade-server.exe": "Lemonade", "lemonade-router.exe": "Lemonade", "flm.exe": "FastFlowLM", "koboldai.exe": "KoboldAI", "comfyui.exe": "ComfyUI",
}

// aiSee: was sich über einzelne Prozesse erfragen lässt.
type aiSee struct {
	mem func(pid uint32) uint64        // Arbeitsspeicher
	cpu func(pid uint32) time.Duration // bisherige Rechenzeit
	gpu map[uint32]uint64              // Grafikspeicher auf der Karte, auf der Medusa läuft, nil = gerade nicht gemessen
	far map[uint32]uint64              // auf allen anderen Karten

	idle map[uint32]bool // Hilfsprozesse von Ollama, die schon länger kein Modell geladen haben
}

// aiFind: das Programm, in dem gerade ein Sprachmodell geladen ist, "" = keines.
func aiFind(l []procInfo, see aiSee) string {
	ollama := map[uint32]bool{}
	for _, p := range l {
		if strings.EqualFold(p.name, "ollama.exe") {
			ollama[p.pid] = true
		}
	}
	for _, p := range l {
		if see.far[p.pid] >= aiGPU && see.gpu[p.pid] < aiGPU/2 {
			continue // rechnet auf einer anderen Karte, Medusa stört dort nicht
		}
		n := strings.ToLower(p.name)
		// Ollama wartet immer im Hintergrund. Erst fürs Modell startet es sich selbst noch einmal.
		if ollama[p.pid] && (ollama[p.parent] && p.pid != p.parent && !see.idle[p.pid] || see.gpu[p.pid] >= aiGPU) {
			return "Ollama"
		}
		for _, r := range aiRunners {
			if strings.HasPrefix(n, r.start) {
				return r.title
			}
		}
		if t := aiHosts[n]; t != "" && (see.gpu[p.pid] >= aiGPU || see.mem(p.pid) >= aiBig) {
			return t
		}
	}
	return ""
}

// aiWatch merkt sich, was vorher war: Erst der Vergleich zeigt die frühen Anzeichen.
type aiWatch struct {
	at     time.Time
	ollama map[uint32]time.Duration // ollama.exe → Rechenzeit
	gpu    map[uint32]uint64
	far    map[uint32]uint64
	big    map[uint32]string    // hat auf einmal viel Grafikspeicher genommen und behält ihn
	hint   time.Time            // bis dahin gilt das letzte Anzeichen
	doubt  time.Time            // bis dahin zählen Anzeichen nicht: Die letzten waren Fehlalarme
	fails  int                  // so viele hintereinander
	full   map[uint32]time.Time // ollama.exe → zuletzt mit Modell gesehen, anfangs der Start
	name   string
	llm    bool // ein bekanntes KI-Programm, sonst nur eines mit viel Grafikspeicher
	seen   time.Time
}

// add nimmt eine Momentaufnahme und liefert, was gerade rechnet, "" = nichts.
func (w *aiWatch) add(now time.Time, l []procInfo, see aiSee, me uint32) string {
	if see.gpu == nil {
		see.gpu, see.far = w.gpu, w.far
	}
	full := map[uint32]time.Time{}
	see.idle = map[uint32]bool{}
	for _, p := range l {
		if !strings.EqualFold(p.name, "ollama.exe") {
			continue
		}
		t, known := w.full[p.pid]
		if !known || see.gpu == nil || see.gpu[p.pid]+see.far[p.pid] >= aiReal || see.mem(p.pid) >= aiReal {
			t = now
		}
		full[p.pid], see.idle[p.pid] = t, now.Sub(t) >= aiIdle
	}
	w.full = full
	name := aiFind(l, see)
	cpu, big := map[uint32]time.Duration{}, map[uint32]string{}
	var used time.Duration
	fresh := false
	for _, p := range l {
		if strings.EqualFold(p.name, "ollama.exe") {
			t := see.cpu(p.pid)
			was, known := w.ollama[p.pid]
			cpu[p.pid] = t
			if fresh = fresh || !known; known {
				used += max(t-was, 0)
			}
		}
		if g, was := see.gpu[p.pid], w.gpu[p.pid]; p.pid != me && w.gpu != nil && !strings.EqualFold(p.name, "dwm.exe") {
			if g >= was+aiJump || w.big[p.pid] != "" && g >= aiJump/2 {
				big[p.pid] = strings.TrimSuffix(p.name, filepath.Ext(p.name))
			}
		}
	}
	if gap := now.Sub(w.at); !w.at.IsZero() && gap < time.Minute && w.hint.IsZero() && !now.Before(w.doubt) && (fresh || float64(used) >= aiCPU*float64(gap)) {
		w.hint = now.Add(aiHint)
	}
	w.at, w.ollama, w.gpu, w.far, w.big = now, cpu, see.gpu, see.far, big
	if name != "" {
		w.hint, w.doubt, w.fails = time.Time{}, time.Time{}, 0 // hat sich bestätigt
	} else if now.Before(w.hint) {
		name = "Ollama"
	} else if !w.hint.IsZero() { // es kam kein Modell: Ollama hat nur etwas nachgesehen
		w.hint = time.Time{}
		if w.fails++; w.fails >= 2 {
			w.doubt = now.Add(aiDoubt)
		}
	}
	llm := name != ""
	if name == "" && len(big) > 0 {
		name = big[slices.Min(slices.Collect(maps.Keys(big)))]
	}
	if name != "" {
		w.name, w.llm, w.seen = name, llm, now
	} else if now.Sub(w.seen) >= aiGone { // beim Wechsel des Modells nicht hin und her
		w.name = ""
	}
	return w.name
}

type aiNow struct {
	name string
	llm  bool
}

var (
	bgAI    atomic.Pointer[aiNow] // dieses Programm rechnet, nil = keines
	bgAIOff atomic.Bool
	bgHand  atomic.Bool // währenddessen von Hand umgestellt: bis zum nächsten Modell in Ruhe lassen
)

// bgAIName: das Programm, wegen dem gerade das Standbild steht.
func bgAIName() string {
	if n := bgAI.Load(); n != nil && !bgAIOff.Load() && !bgHand.Load() {
		return n.name
	}
	return ""
}

// BgNotice: der Hinweis für die Kopfzeile, solange die Grafik für ein anderes Programm
// ruht, in mehreren Fassungen (je Zeile eine, die längste zuerst). "" = nichts.
func BgNotice() string {
	name := bgAIName()
	if name == "" {
		return ""
	}
	if rs := []rune(name); len(rs) > 24 {
		name = string(rs[:23]) + "…"
	}
	if n := bgAI.Load(); n != nil && !n.llm {
		return name + ": Grafik deaktiviert, Grafikspeicher freigegeben\n" + name + ": Grafik aus, Speicher frei\nGrafik aus"
	}
	return name + ": Grafik deaktiviert, Speicher für LLM freigegeben\n" + name + ": Grafik aus, Speicher für LLM frei\nGrafik aus, Speicher für LLM frei\nLLM: Grafik aus"
}

// aiFresh: Ist seit der Liste old ein Prozess von Ollama oder ein Hilfsprozess fürs
// Laden dazugekommen? Ollama misst den freien Grafikspeicher gleich nach dem Start,
// da zählt jede Zehntelsekunde.
func aiFresh(old map[uint32]bool, l []procInfo) bool {
	return slices.ContainsFunc(l, func(p procInfo) bool { return !old[p.pid] && aiName(p.name) })
}

func aiName(name string) bool {
	n := strings.ToLower(name)
	return n == "ollama.exe" || slices.ContainsFunc(aiRunners, func(r struct{ start, title string }) bool { return strings.HasPrefix(n, r.start) })
}

// aiPause wartet bis zur nächsten vollen Messung. Startet vorher eine KI, kommt gleich
// die neue Liste zurück, sonst nil.
func aiPause(last []procInfo) []procInfo {
	old := map[uint32]bool{}
	for _, p := range last {
		if aiName(p.name) {
			old[p.pid] = true
		}
	}
	rest := aiQuick
	for end := time.Now().Add(aiEvery); time.Now().Add(rest).Before(end); {
		time.Sleep(rest)
		t := time.Now()
		if l, ok := procList(); ok && aiFresh(old, l) {
			return l
		}
		rest = max(aiQuick, 50*time.Since(t)) // auf langsamen PCs seltener
	}
	time.Sleep(aiQuick)
	return nil
}

func watchBgAI() {
	var w aiWatch
	was := aiNow{}
	gpuNext, gpuOff := time.Time{}, false
	var l []procInfo
	for {
		early := aiPause(l)
		if bgAIOff.Load() {
			w, was = aiWatch{}, aiNow{}
			bgAI.Store(nil)
			continue
		}
		ok := early != nil
		if l = early; !ok {
			if l, ok = procList(); !ok {
				continue
			}
		}
		see := aiSee{mem: procMem, cpu: procCPU}
		if t := time.Now(); early == nil && !gpuOff && t.After(gpuNext) { // die Messung dauert, bei einem Start erst reagieren
			if see.gpu, see.far, ok = procGPU(); !ok {
				gpuOff = true // kennt dieses Windows nicht
				devLog("Hintergrund: Grafikspeicher je Programm lässt sich hier nicht messen")
			}
			gpuNext = time.Now().Add(max(aiEvery/2, 40*time.Since(t))) // das Messen selbst soll nichts kosten
		}
		w.add(time.Now(), l, see, uint32(os.Getpid()))
		n := aiNow{w.name, w.llm}
		if n == was {
			continue
		}
		if was = n; n.name == "" {
			bgAI.Store(nil)
			bgHand.Store(false)
			devLog("Hintergrund: KI-Programm fertig")
		} else {
			bgAI.Store(&n)
			devLog("Hintergrund: Standbild, %s rechnet oder lädt ein Modell", n.name)
		}
	}
}

// gpuKey: ein Programm auf einer Grafikkarte. luid ist die Kennung der Karte in Windows,
// gleich für NVIDIA, AMD und Intel.
type gpuKey struct {
	pid  uint32
	luid string
}

// gpuSplit trennt nach der Karte, auf der Medusa (me) läuft, und allen anderen. held:
// Grafikspeicher auf der Karte, all: samt ausgelagertem. Ein im Prozessor eingebauter
// Grafikteil hat keinen eigenen Speicher, darum zeigt erst all, wo Medusa läuft.
func gpuSplit(held, all map[gpuKey]uint64, me uint32) (near, far map[uint32]uint64) {
	own, most := "", uint64(0)
	for k, v := range all {
		if k.pid == me && (v > most || v == most && v > 0 && k.luid < own) {
			own, most = k.luid, v
		}
	}
	near, far = map[uint32]uint64{}, map[uint32]uint64{}
	for k, v := range held {
		if own == "" || k.luid == own { // unbekannt: lieber alle bewachen
			near[k.pid] += v
		} else {
			far[k.pid] += v
		}
	}
	return near, far
}

// pdhRead liest die Antwort von Windows: n Einträge zu 24 Byte (Adresse des Namens,
// Status, Wert), dahinter die Namen in UTF-16: „pid_1234_luid_0x…_0x…_phys_0“. base:
// dort lag buf im Speicher.
func pdhRead(buf []uint64, base uint64, n int) map[gpuKey]uint64 {
	m := map[gpuKey]uint64{}
	for i := 0; i < n && 3*i+2 < len(buf); i++ {
		at, status, val := buf[3*i], uint32(buf[3*i+1]), int64(buf[3*i+2])
		if status > 1 || val < 0 || at < base || (at-base)%2 != 0 {
			continue
		}
		var name []byte // nur ASCII
		for at = (at - base) / 2; at/4 < uint64(len(buf)) && len(name) < 200; at++ {
			c := uint16(buf[at/4] >> (at % 4 * 16))
			if c == 0 {
				break
			}
			name = append(name, byte(c))
		}
		rest, ok := strings.CutPrefix(string(name), "pid_")
		no, card, _ := strings.Cut(rest, "_luid_")
		if pid, err := strconv.ParseUint(no, 10, 32); ok && err == nil {
			card, _, _ = strings.Cut(card, "_phys_")
			m[gpuKey{uint32(pid), card}] += uint64(val)
		}
	}
	return m
}
