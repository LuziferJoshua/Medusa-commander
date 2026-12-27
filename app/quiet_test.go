package app

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Im Hintergrund darf nichts eine Festplatte ansprechen, die schon bekannt ist.
func TestQuietDrives(t *testing.T) {
	var m driveMemo
	asked := 0
	d := driveInfo{root: `D:\`, kind: "Fest", label: "Daten", total: 5}
	get := func(dev string, quiet bool) driveInfo {
		r, ok := m.get(`D:\`, dev, quiet, func() (driveInfo, bool) { asked++; return d, true })
		if !ok {
			t.Fatal("fehlt")
		}
		return r
	}
	step := func(what string, want int) {
		t.Helper()
		if asked != want {
			t.Errorf("%s: %d Abfragen statt %d", what, asked, want)
		}
		asked = 0
	}
	get("a", true)
	step("neu", 1)
	for range 50 {
		if get("a", true).label != "Daten" {
			t.Error("falsch gemerkt")
		}
	}
	step("Leerlauf", 0)
	get("a", false)
	step("Laufwerksliste geöffnet", 1)
	get("b", true)
	step("anderes Gerät, gleicher Buchstabe", 1)
	get("b", true)
	step("danach wieder Ruhe", 0)

	d.total, d.label = 0, "(nicht formatiert)" // läuft noch an, oder eine fremde Partition
	get("c", true)
	get("c", true)
	step("gerade angesteckt", 2)
	k := m.m[`D:\`]
	k.at = k.at.Add(-time.Minute)
	m.m[`D:\`] = k
	get("c", true)
	step("nicht lesbar", 0)

	for _, kind := range []string{"Wechsel", ramDisk} {
		d.kind, d.total = kind, 5
		get(kind, true)
		get(kind, true)
		step(kind, 2)
	}
}

func TestQuietPhones(t *testing.T) {
	var p phoneLook
	now := time.Now()
	disk, phone := usbNode{id: `USB\VID_1`}, usbNode{id: `USB\VID_2`, mtp: true}
	for i, c := range []struct {
		after time.Duration
		nodes []usbNode
		shown int
		want  bool
	}{
		{0, []usbNode{disk}, 0, true}, // Start: einmal nachsehen
		{time.Minute, []usbNode{disk}, 0, false},
		{time.Hour, []usbNode{disk}, 0, false},
		{time.Hour + time.Second, []usbNode{disk, {id: "neu"}}, 0, true}, // etwas angesteckt
		{time.Hour + 20*time.Second, []usbNode{disk, {id: "neu"}}, 0, true},
		{time.Hour + time.Minute, []usbNode{disk, {id: "neu"}}, 0, false},
		{2 * time.Hour, []usbNode{disk, phone}, 0, true},
		{3 * time.Hour, []usbNode{disk, phone}, 0, true}, // Handy da: weiter wie bisher
		{4 * time.Hour, []usbNode{disk}, 1, true},        // abgesteckt, steht noch in der Liste
		{5 * time.Hour, []usbNode{disk}, 0, false},
	} {
		if got := p.want(now.Add(c.after), c.nodes, c.shown); got != c.want {
			t.Error(i, got)
		}
	}
	if !p.want(now.Add(6*time.Hour), nil, 0) {
		t.Error("ohne Liste")
	}
	if idevWanted([]usbNode{disk}) || !idevWanted([]usbNode{{id: `USB\Vid_05ac&PID_12A8\1`}}) || !idevWanted(nil) {
		t.Error("Apple")
	}
}

func TestQuietLinuxDisks(t *testing.T) {
	disks, plugged := lxDisks, lxPlugged
	defer func() { lxDisks, lxPlugged = disks, plugged; lxPlug() }()
	asked := make(chan bool, 100)
	key := "0=a;."
	lxDisks = func() []lxDisk { asked <- true; return nil }
	lxPlugged = func() string { return key }
	look := func(quiet bool) int {
		lx.mu.Lock()
		lx.at = time.Time{}
		lx.mu.Unlock()
		lxLook(quiet)
		time.Sleep(20 * time.Millisecond)
		n := len(asked)
		for range n {
			<-asked
		}
		return n
	}
	rest := func() {
		lx.mu.Lock()
		lx.since = time.Now().Add(-time.Minute)
		lx.mu.Unlock()
	}
	if look(true) != 1 {
		t.Error("beim Start nicht nachgesehen")
	}
	rest()
	for range 5 {
		if look(true) != 0 {
			t.Error("im Leerlauf nachgefragt")
		}
	}
	if look(false) != 1 {
		t.Error("Laufwerksliste geöffnet")
	}
	if key = "0=a;1=b;."; look(true) != 1 {
		t.Error("angesteckt")
	}
}

// Ein unlesbares Laufwerk wurde früher jede Minute neu versucht.
func TestQuietUnreadable(t *testing.T) {
	root := filepath.Join(t.TempDir(), "weg")
	d := driveInfo{root: root, kind: "Fest", label: "(nicht formatiert)"}
	a := &app{}
	defer idxRetry(root)
	if !idxDue(d) {
		t.Fatal("neues Laufwerk nicht durchsucht")
	}
	a.indexScan(d)
	if idxDue(d) {
		t.Error("gleich noch einmal")
	}
	{
		e := d
		if e.label, e.total = "Daten", 5; !idxDue(e) {
			t.Error("inzwischen formatiert")
		}
	}
	if idxRetry(root); !idxDue(d) {
		t.Error("neu angesteckt")
	}
	a.indexScan(d)
	os.Mkdir(root, 0o755)
	idxMu.Lock()
	idxFailed[idxKey(root)] = idxFail{idxWhat(d), time.Now().Add(-4 * time.Hour)}
	idxMu.Unlock()
	if !idxDue(d) {
		t.Error("nach Stunden nicht wieder versucht")
	}
	a.indexScan(d)
	if idxDue(d) || idxHave(d) == nil {
		t.Error("lesbar, aber keine Liste")
	}
}

// SMART: jede Platte nur einmal fragen, eine neu angesteckte für sich allein.
func TestQuietHealth(t *testing.T) {
	var m healthMemo
	var mu sync.Mutex
	asked := map[string]int{}
	state := healthGood
	now := time.Now()
	get := func(disk string, after time.Duration) (int, string) {
		return m.get(disk, now.Add(after), func() (int, string) {
			mu.Lock()
			defer mu.Unlock()
			asked[disk]++
			return state, "Notiz " + disk
		})
	}
	var wg sync.WaitGroup
	for range 20 { // mehrere Partitionen, mehrere Threads
		for _, d := range []string{"a", "b"} {
			wg.Go(func() {
				if h, n := get(d, 0); h != healthGood || n != "Notiz "+d {
					t.Error(d, h, n)
				}
			})
		}
	}
	wg.Wait()
	get("a", 24*time.Hour)
	get("c", 24*time.Hour) // angesteckt
	if asked["a"] != 1 || asked["b"] != 1 || asked["c"] != 1 {
		t.Error(asked)
	}
	state = healthUnknown // läuft noch an und antwortet nicht
	get("d", 0)
	state = healthGood
	if h, _ := get("d", 5*time.Second); h != healthGood || asked["d"] != 2 {
		t.Error("nicht noch einmal gefragt", h, asked)
	}
	state = healthUnknown // kennt kein SMART
	get("e", 0)
	get("e", time.Hour)
	get("e", 2*time.Hour)
	if asked["e"] != 1 {
		t.Error("immer wieder gefragt", asked)
	}
}
