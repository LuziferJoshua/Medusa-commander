package app

import (
	"strings"
	"sync/atomic"
	"time"
)

// Rechnet auf dem PC gerade eine KI (Ollama, LM Studio ...), geht der 3D-Hintergrund
// sofort auf Standbild: Die Grafikkarte gehört dann ganz dem Sprachmodell. Ist es
// wieder entladen, laufen die Würmer weiter. Medusa sieht dafür nur nach, welche
// Programme laufen.

const (
	aiEvery = 3 * time.Second
	aiGone  = 10 * time.Second // so lange nichts mehr zu sehen: Animation läuft wieder
	aiBig   = 2 << 30          // ab so viel Speicher ist ein Modell geladen
)

type procInfo struct {
	pid, parent uint32
	name        string
}

// aiRunners laufen nur, solange ein Modell geladen ist.
var aiRunners = []struct{ start, title string }{
	{"llama-server", "llama.cpp"}, {"llama-cli", "llama.cpp"}, {"llama-run", "llama.cpp"}, {"llama-mtmd-cli", "llama.cpp"}, {"llama-bench", "llama.cpp"},
	{"ollama_llama_server", "Ollama"}, {"koboldcpp", "KoboldCpp"}, {"llamafile", "llamafile"},
}

// aiHosts laufen auch ohne Modell. Dann verrät es nur der Speicher.
var aiHosts = map[string]string{
	"lm studio.exe": "LM Studio", "llmster.exe": "LM Studio", "gpt4all.exe": "GPT4All", "jan.exe": "Jan", "cortex-server.exe": "Jan", "inference.service.agent.exe": "Foundry Local",
}

// aiFind: das Programm, in dem gerade ein Sprachmodell geladen ist, "" = keines.
// mem: so viel Speicher belegt ein Prozess.
func aiFind(l []procInfo, mem func(pid uint32) uint64) string {
	ollama := map[uint32]bool{}
	for _, p := range l {
		if strings.EqualFold(p.name, "ollama.exe") {
			ollama[p.pid] = true
		}
	}
	for _, p := range l {
		n := strings.ToLower(p.name)
		// Ollama wartet immer im Hintergrund. Erst fürs Modell startet es sich selbst noch einmal.
		if ollama[p.pid] && ollama[p.parent] && p.pid != p.parent {
			return "Ollama"
		}
		for _, r := range aiRunners {
			if strings.HasPrefix(n, r.start) {
				return r.title
			}
		}
		if t := aiHosts[n]; t != "" && mem(p.pid) >= aiBig {
			return t
		}
	}
	return ""
}

var (
	bgAI    atomic.Pointer[string] // dieses Programm rechnet, nil = keines
	bgAIOff atomic.Bool
	bgHand  atomic.Bool // währenddessen von Hand umgestellt: bis zum nächsten Modell in Ruhe lassen
)

// bgAIName: das Programm, wegen dem gerade das Standbild steht.
func bgAIName() string {
	if n := bgAI.Load(); n != nil && !bgAIOff.Load() && !bgHand.Load() {
		return *n
	}
	return ""
}

// aiKeeper lässt das Standbild kurz stehen, wenn ein Modell nur gewechselt wird.
type aiKeeper struct {
	name string
	seen time.Time
}

func (k *aiKeeper) add(now time.Time, name string) string {
	if name != "" {
		k.name, k.seen = name, now
	} else if now.Sub(k.seen) >= aiGone {
		k.name = ""
	}
	return k.name
}

func watchBgAI() {
	var k aiKeeper
	was := ""
	for ; ; time.Sleep(aiEvery) {
		if bgAIOff.Load() {
			k, was = aiKeeper{}, ""
			bgAI.Store(nil)
			continue
		}
		l, ok := procList()
		if !ok {
			continue
		}
		n := k.add(time.Now(), aiFind(l, procMem))
		if n == was {
			continue
		}
		if was = n; n == "" {
			bgAI.Store(nil)
			bgHand.Store(false)
			devLog("Hintergrund: KI-Programm fertig")
		} else {
			bgAI.Store(&n)
			devLog("Hintergrund: Standbild, in %s ist ein Sprachmodell geladen", n)
		}
	}
}
