package app

import (
	"cmp"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// bench misst ein Laufwerk mit eigenen Testdateien in einem eigenen Ordner.
type bench struct {
	dir     string
	log     func(string)
	stop    *atomic.Bool
	per     time.Duration // Dauer je Messung
	m       meter
	buf     []byte
	testVol int64 // nur Tests: Mengenobergrenze je Messung
	fileNo  atomic.Int64
	written atomic.Int64
	ram     bool // RAM-Disk: nutzt sich nicht ab
}

// steady wiederholt eine Messung, bis zusammen eine Sekunde gemessen ist. Auf einer
// kleinen RAM-Disk ist eine einzelne nach einer Zehntelsekunde vorbei, und jeder
// Ruckler von Windows halbiert das Ergebnis. Andere Laufwerke schont eine Grenze: nie
// mehr schreiben als auf einem mit viel freiem Platz.
func (b *bench) steady(run func() (float64, error)) (float64, error) {
	var vol, sec float64
	for {
		t := time.Now()
		r, err := run()
		if err != nil {
			return 0, err
		}
		d := time.Since(t).Seconds()
		vol, sec = vol+r*d, sec+d
		if sec <= 0 || sec >= min(b.per.Seconds(), 1) || !b.ram && vol+r*d > benchVol {
			return vol / max(sec, 1e-9), nil
		}
	}
}

const benchVol = 3 << 30 // so viel schreibt eine Messung höchstens

func newBench(target string, stop *atomic.Bool, log func(string)) (*bench, error) {
	dir, err := os.MkdirTemp(lp(target), "medusa-test-")
	if err != nil {
		return nil, err
	}
	b := &bench{dir: dir, log: log, stop: stop, per: 4 * time.Second}
	if b.buf, err = allocAligned(maxBlockMB << 20); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	// Zufallsdaten, damit kein Controller durch Komprimieren schummelt.
	r := rand.NewChaCha8([32]byte{1})
	r.Read(b.buf)
	return b, nil
}

func (b *bench) cleanup() {
	os.RemoveAll(b.dir)
	freeAligned(b.buf)
}

func (b *bench) newFile(size int64) (*ioFile, string, error) {
	p := filepath.Join(b.dir, fmt.Sprintf("t%06d.bin", b.fileNo.Add(1)))
	f, err := openWrite(p, size, true)
	return f, p, err
}

// large: n Dateien gleichzeitig mit großem Block schreiben, Ergebnis in Bytes/s.
func (b *bench) large(n, blockMB int, budget int64) (float64, error) {
	blk := int64(blockMB) << 20
	per := (budget / int64(n) / blk) * blk // auf ganze Blöcke, aber nicht auf 0
	if per < blk {
		per = blk
	}
	return b.parallel(n, func(end time.Time) (int64, error) {
		f, p, err := b.newFile(per)
		if err != nil {
			return 0, err
		}
		defer os.Remove(p)
		defer f.close()
		var sum int64
		for sum < per && time.Now().Before(end) && !b.stop.Load() {
			if err := f.write(b.buf[:blockMB<<20]); err != nil {
				return sum, err
			}
			sum += int64(blockMB << 20)
		}
		return sum, f.flush()
	})
}

const smallSize = 64 << 10

// small schreibt kleine Dateien, zusammen höchstens vol Byte. Sie bleiben bis zum Ende
// des Tests liegen: Eine schnelle RAM-Disk wäre ohne die Grenze in Sekunden voll.
func (b *bench) small(n int, vol int64) (float64, error) {
	var all atomic.Int64
	return b.parallel(n, func(end time.Time) (int64, error) {
		var sum int64
		for i := 0; i < 20000 && all.Add(smallSize) <= vol && time.Now().Before(end) && !b.stop.Load(); i++ {
			f, _, err := b.newFile(smallSize)
			if err != nil {
				return sum, err
			}
			err = f.write(b.buf[:smallSize])
			f.close()
			if err != nil {
				return sum, err
			}
			sum += smallSize
		}
		return sum, nil
	})
}

func (b *bench) parallel(n int, fn func(time.Time) (int64, error)) (float64, error) {
	start := time.Now()
	var wg sync.WaitGroup
	var sum atomic.Int64
	var mu sync.Mutex
	var first error
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			k, err := fn(start.Add(b.per))
			sum.Add(k)
			if err != nil {
				mu.Lock()
				first = err
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	el := time.Since(start).Seconds()
	if b.stop.Load() {
		return 0, errCancelled
	}
	return float64(sum.Load()) / el, first
}

type benchPoint struct {
	n, block int
	rate     float64
}

// pick nimmt den kleinsten Wert, der fast so gut ist wie der beste: weniger
// gleichzeitige Dateien schonen die Platte und zerstückeln weniger.
func pick(pts []benchPoint) benchPoint {
	best := pts[0]
	for _, p := range pts[1:] {
		if p.rate > best.rate*1.10 {
			best = p
		}
	}
	return best
}

// cleanupStale löscht liegengebliebene Testordner früherer (abgebrochener) Läufe,
// damit nie Datenmüll zurückbleibt.
func cleanupStale(target string) {
	for _, pat := range []string{"medusa-test-*", "hddcmd-test-*"} {
		if m, err := filepath.Glob(filepath.Join(lp(target), pat)); err == nil {
			for _, d := range m {
				os.RemoveAll(d)
			}
		}
	}
}

// rnd4k misst 4-KB-Zufallslesen bei n gleichzeitigen Zugriffen (wie RND4K). Es
// springt über alle Testdateien: Eine allein läge ganz im Cache der Platte.
func (b *bench) rnd4k(n int, files []string) (float64, error) {
	var id atomic.Int64
	st, err := os.Stat(lp(files[0]))
	if err != nil {
		return 0, err
	}
	blocks := max(st.Size()/4096, 1)
	return b.parallel(n, func(end time.Time) (int64, error) {
		buf, err := allocAligned(4096)
		if err != nil {
			return 0, err
		}
		defer freeAligned(buf)
		var open []*ioFile
		defer func() {
			for _, f := range open {
				f.close()
			}
		}()
		for _, path := range files {
			f, err := openRead(path, true)
			if err != nil {
				return 0, err
			}
			open = append(open, f)
		}
		rng := rand.NewPCG(uint64(id.Add(1)), 0x4b4b)
		var sum int64
		for time.Now().Before(end) && !b.stop.Load() {
			f, off := open[rng.Uint64()%uint64(len(open))], int64(rng.Uint64()%uint64(blocks))*4096
			if f.seek(off) != nil {
				break
			}
			if _, err := f.readFull(buf); err != nil {
				break
			}
			sum += 4096
		}
		return sum, nil
	})
}

// blockSweep testet Blockgrößen von 4 MB bis 1 GB im Einzelstrom. Je Blockgröße
// wird eine feste, große Menge geschrieben (nicht nur wenige Sekunden), damit
// das Ergebnis nicht allein aus dem Platten-Cache stammt.
func (b *bench) blockSweep(free int64) ([]benchPoint, int, error) {
	maxMB := 1024
	buf, err := allocAligned(maxMB << 20)
	if err != nil {
		maxMB = 256
		buf, err = allocAligned(maxMB << 20)
	}
	if err != nil {
		return nil, 0, fmt.Errorf("zu wenig Arbeitsspeicher für den Blocktest: %w", err)
	}
	defer freeAligned(buf)
	rand.NewChaCha8([32]byte{7}).Read(buf)
	vol := min(free/16, 1<<30) // feste, ausreichend große Menge je Messung
	if vol < 256<<20 {
		vol = min(free/3, 256<<20)
	}
	if b.testVol > 0 && vol > b.testVol {
		vol = b.testVol
	}
	var pts []benchPoint
	for _, mb := range []int{4, 16, 64, 256, 512, 1024} {
		if mb > maxMB || mb > 4 && int64(mb)<<20 > free/3 { // der Block allein wäre schon zu viel
			continue
		}
		if b.stop.Load() {
			return nil, 0, errCancelled
		}
		var sum int64
		r, err := b.steady(func() (float64, error) {
			if b.stop.Load() {
				return 0, errCancelled
			}
			f, p, err := b.newFile(vol)
			if err != nil {
				return 0, err
			}
			defer os.Remove(p)
			defer f.close()
			start := time.Now()
			for sum = 0; sum < vol && !b.stop.Load(); sum += int64(mb << 20) {
				if err := f.write(buf[:mb<<20]); err != nil {
					return 0, err
				}
			}
			f.flush()
			return float64(sum) / max(time.Since(start).Seconds(), 0.001), nil
		})
		if err != nil {
			return nil, 0, err
		}
		b.log(fmt.Sprintf("   %5d MB-Blöcke : %s/s  (%s je Messung geschrieben)", mb, human(int64(r)), human(sum)))
		pts = append(pts, benchPoint{1, mb, r})
	}
	return pts, maxMB, nil
}

func (b *bench) quick(target string) (profile, error) {
	free, _ := freeSpace(target)
	budget := min(int64(benchVol), free/4)
	if budget < 256<<20 {
		return profile{}, fmt.Errorf("zu wenig freier Platz für den Test")
	}
	free2, _ := freeSpace(target)
	b.log("Blockgröße im Einzelstrom (4 MB … 1 GB):")
	blocks, _, err := b.blockSweep(free2)
	if err != nil {
		return profile{}, err
	}
	bl := pick(blocks)
	copyBlock := min(bl.block, maxBlockMB) // Kopier-Block aus Speichergründen begrenzt
	if bl.block > maxBlockMB {
		b.log(fmt.Sprintf("   bestes Tempo bei %d MB; fürs Kopieren auf %d MB begrenzt (Speicher).", bl.block, maxBlockMB))
	}
	b.log("Gleichzeitig schreiben (Kurz-Burst, bis 64):")
	ladderBlock := min(copyBlock, 32) // viele Ströme × kleiner Block = wenig RAM
	b.log(fmt.Sprintf("(Ladder mit %d MB-Blöcken)", ladderBlock))
	steps := slices.DeleteFunc([]int{1, 2, 4, 8, 16, 24, 32, 48, 64}, func(n int) bool { return n > 1 && int64(n*ladderBlock)<<20 > free2/2 })
	sustain, maxW, wpts, err := b.ladder(nil, steps,
		func(n int) (float64, error) {
			return b.steady(func() (float64, error) { return b.large(n, ladderBlock, budget) })
		})
	if err != nil {
		return profile{}, err
	}
	burstN, burstRate, singleRate := burstPeak(wpts)
	b.log(fmt.Sprintf("   Kurz-Burst am besten mit %d gleichzeitig (%s/s), Einzelstrom %s/s", burstN, human(int64(burstRate)), human(int64(singleRate))))
	b.log("Gleichzeitig lesen (lege Testdateien an ...)")
	files, err := b.readSet(min(budget*2/3, 2<<30))
	if err != nil {
		return profile{}, err
	}
	_, maxR, rpts, err := b.ladder(nil, []int{1, 2, 4, 8, 16, 32}, func(n int) (float64, error) { return b.reads(n, ladderBlock, files) }) // wie beim Schreiben: 32 Zugriffe × 1 GB sprengten den Speicher
	if err != nil {
		return profile{}, err
	}
	b.log("4K-Zufallslesen (wie RND4K):")
	rnd := 0.0
	for i, nn := range []int{1, max(maxR, 1)} {
		r, err := b.rnd4k(nn, files)
		if err != nil {
			return profile{}, err
		}
		if i == 0 {
			rnd = r
		}
		b.log(fmt.Sprintf("   Q%-2d : %.0f IOPS (%s/s)", nn, r/4096, human(int64(r))))
	}
	b.log("Kleine Dateien (64 KB) gleichzeitig:")
	var small []benchPoint
	free3, _ := freeSpace(target)
	for _, n := range []int{1, 2, 4, 8} {
		r, err := b.small(n, free3/8) // vier Messungen, die Hälfte bleibt frei
		if err != nil {
			return profile{}, err
		}
		b.log(fmt.Sprintf("   %2d gleichzeitig : %.0f Dateien/s", n, r/smallSize))
		small = append(small, benchPoint{n, 0, r})
	}
	// Unter 8 MB bringt kleiner Block nur Kopfbewegungen beim Mischbetrieb.
	return profile{Workers: min(sustain.n, maxR), SustainWorkers: min(sustain.n, maxR), SmallWorkers: pick(small).n,
		BlockMB: max(copyBlock, 8), Rate: burstRate, SingleRate: singleRate,
		MaxWrite: maxW, BurstWorkers: burstN, BurstRate: burstRate, MaxRead: maxR,
		SeqRead: rpts[0].rate, ReadPeak: slices.MaxFunc(rpts, func(a, b benchPoint) int { return cmp.Compare(a.rate, b.rate) }).rate, RndRead: rnd, RndWide: budget*2/3 >= 1<<30,
		Tested: time.Now().Format("02.01.2006")}, nil
}

// ladder erhöht die Zahl der gleichzeitigen Zugriffe, bis die Geschwindigkeit
// auf unter die Hälfte des Bestwerts fällt. Liefert die beste Stufe und die
// letzte Stufe vor dem Absturz.
func (b *bench) ladder(pts []benchPoint, steps []int, run func(int) (float64, error)) (benchPoint, int, []benchPoint, error) {
	best := 0.0
	for _, p := range pts {
		best = max(best, p.rate)
	}
	last := 1
	for _, n := range steps {
		if n == 1 && len(pts) > 0 {
			continue // schon gemessen
		}
		r, err := run(n)
		if err != nil {
			return benchPoint{}, 0, nil, err
		}
		best = max(best, r)
		if r < best/2 {
			b.log(fmt.Sprintf("   %2d gleichzeitig : %s/s  ABSTURZ, Grenze ist %d", n, human(int64(r)), last))
			break
		}
		b.log(fmt.Sprintf("   %2d gleichzeitig : %s/s", n, human(int64(r))))
		pts = append(pts, benchPoint{n: n, rate: r})
		last = n
	}
	return pick(pts), last, pts, nil
}

// burstPeak liefert die höchste Parallelität, die noch nahe am Spitzenwert
// liegt (gut für kleine Pakete), und ihre Rate sowie die Rate bei 1 Strom.
func burstPeak(pts []benchPoint) (n int, rate, single float64) {
	peak := 0.0
	for _, p := range pts {
		peak = max(peak, p.rate)
		if p.n == 1 {
			single = p.rate
		}
	}
	n, rate = 1, single
	for _, p := range pts {
		if p.rate >= 0.85*peak && p.n >= n {
			n, rate = p.n, p.rate
		}
	}
	return
}

// readSet legt 16 Dateien nacheinander an, damit jede am Stück liegt.
func (b *bench) readSet(total int64) ([]string, error) {
	size := total / 16 &^ (8<<20 - 1)
	var out []string
	for range 16 {
		f, p, err := b.newFile(size)
		if err != nil {
			return nil, err
		}
		for n := int64(0); n < size && err == nil; n += 8 << 20 {
			if b.stop.Load() {
				err = errCancelled
			} else {
				err = f.write(b.buf[:8<<20])
			}
		}
		if err == nil {
			err = f.flush()
		}
		f.close()
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// reads: n Leser, jeder mit eigenen Dateien.
func (b *bench) reads(n, blockMB int, files []string) (float64, error) {
	var id atomic.Int64
	return b.parallel(n, func(end time.Time) (int64, error) {
		buf, err := allocAligned(blockMB << 20)
		if err != nil {
			return 0, err
		}
		defer freeAligned(buf)
		var sum int64
		for i := int(id.Add(1)) - 1; ; i += n {
			f, err := openRead(files[i%len(files)], true)
			if err != nil {
				return sum, err
			}
			for {
				if !time.Now().Before(end) || b.stop.Load() {
					f.close()
					return sum, nil
				}
				k, err := f.readFull(buf)
				if err != nil {
					f.close()
					return sum, err
				}
				if k == 0 {
					break
				}
				sum += int64(k)
			}
			f.close()
		}
	})
}

// endurance schreibt am Stück, bis der Durchsatz einbricht, und misst dann,
// welche Pause der Platte hilft.
func (b *bench) endurance(target string, thresholdMB int, p *profile) error {
	free, _ := freeSpace(target)
	limit := min(int64(100<<30), free*6/10)
	if limit < 10<<30 {
		return fmt.Errorf("für den Dauertest sind mindestens 17 GB freier Platz nötig")
	}
	b.log(fmt.Sprintf("Dauertest: schreibe bis zu %s am Stück ...", human(limit)))
	// Die Überwachung läuft nebenher, weil ein einzelner Zugriff minutenlang hängen kann.
	var hit atomic.Bool
	done := make(chan struct{})
	defer close(done)
	go func() {
		w := window{span: guardWindow}
		next := time.Now().Add(20 * time.Second)
		for {
			select {
			case <-done:
				return
			case <-time.After(500 * time.Millisecond):
			}
			w.add(b.m.read())
			d := w.delta()
			if collapsed(d, guardBusy, thresholdMB) {
				hit.Store(true)
				w.reset()
			}
			if time.Now().After(next) {
				next = time.Now().Add(20 * time.Second)
				b.log(fmt.Sprintf("   %9s geschrieben, aktuell %s/s", human(b.written.Load()), human(int64(d.rate()))))
			}
		}
	}()
	var f *ioFile
	defer func() {
		if f != nil {
			f.close()
		}
	}()
	const fileSize = 4 << 30
	var inFile int64
	write := func() error {
		if f == nil || inFile >= fileSize {
			if f != nil {
				f.close()
			}
			var err error
			if f, _, err = b.newFile(fileSize); err != nil {
				f = nil
				return err
			}
			inFile = 0
		}
		block := b.buf[:16<<20]
		b.m.begin()
		err := f.write(block)
		b.m.end(len(block))
		inFile += int64(len(block))
		b.written.Add(int64(len(block)))
		return err
	}
	for b.written.Load() < limit && !hit.Load() {
		if b.stop.Load() {
			return errCancelled
		}
		if err := write(); err != nil {
			return err
		}
	}
	if !hit.Load() {
		b.log(fmt.Sprintf("KEIN Einbruch bis %s. Diese Platte hält durch.", human(limit)))
		return nil
	}
	p.CacheGB = float64(b.written.Load()) / (1 << 30)
	b.log(fmt.Sprintf("EINBRUCH nach %.1f GB.", p.CacheGB))
	if f != nil {
		f.close()
		f = nil
	}
	// Jetzt ist der Cache voll: HIER zeigt sich die nachhaltige Parallelität
	// für große Mengen (jenseits des Caches), nicht im kurzen Burst-Test.
	b.log("Nachhaltige Parallelität bei vollem Cache:")
	bestN, bestR := 1, 0.0
	for _, n := range []int{1, 2, 4, 8} {
		if b.stop.Load() {
			return errCancelled
		}
		r, err := b.large(n, 16, min(free/20, 4<<30))
		if err != nil {
			return err
		}
		b.log(fmt.Sprintf("   %d gleichzeitig : %s/s", n, human(int64(r))))
		if r > bestR*1.05 {
			bestR, bestN = r, n
		}
	}
	p.SustainWorkers, p.SustainRate, p.Workers = bestN, bestR, bestN
	b.log(fmt.Sprintf("NACHHALTIG festgelegt: %d gleichzeitig (%s/s) für große Mengen.", bestN, human(int64(bestR))))
	b.log("Teste Erholungspausen:")
	for _, sec := range []int{30, 60, 120, 240} {
		for t := 0; t < sec*5; t++ {
			if b.stop.Load() {
				return errCancelled
			}
			time.Sleep(200 * time.Millisecond)
		}
		before := b.m.read()
		start := time.Now()
		for time.Since(start) < 20*time.Second && !b.stop.Load() {
			if err := write(); err != nil {
				return err
			}
		}
		r := b.m.read().sub(before).rate()
		b.log(fmt.Sprintf("   nach %3d s Pause: %s/s", sec, human(int64(r))))
		if r > 3*float64(thresholdMB)*(1<<20) {
			p.RestSec = sec
			b.log(fmt.Sprintf("Pause von %d s genügt und wird gespeichert.", sec))
			return nil
		}
	}
	p.RestSec = 240
	b.log("Auch 240 s reichen nicht. Bitte SMART-Werte der Platte und das Kabel prüfen.")
	return nil
}
