package app

import (
	"fmt"
	"slices"
	"strings"
)

// Eigene Menüpunkte für häufige Fälle von „Dateien sortieren“: nur Serien, nur Filme, nur
// Videos, Bilder, Dokumente oder Musik. Sie fragen weniger und lassen die gemerkte Auswahl dort, wie sie ist.

const (
	onlySeries = "Serien"
	onlyFilms  = "Filme"
	onlyVideos = "Videos"
	onlyPics   = "Bilder"
	onlyDocs   = "Dokumente"

	filmDir = "Filme"
	filmMin = 300 << 20

	onlyMenu   = "Nur Musik, Filme, Bilder ... sortieren"
	picMenu    = "Bilder sortieren ..."
	docMenu    = "Dokumente sortieren ..."
	seriesMenu = "Serien sortieren ..."
	filmMenu   = "Filme sortieren (ab 300 MB) ..."
	videoMenu  = "Nur Videos sortieren ..."
	musicMenu  = "Musik nach Genre sortieren ..."

	noGenre = "Sonstiges" // Ordner für Musik ohne Angabe
)

// ownVideo: weder von Kamera und Handy noch aus einem Messenger.
func ownVideo(rel string) bool {
	c := catOf(rel, "Videos")
	return c == catRest("Videos") || c == "Download-Videos"
}

// here: der offene Ordner mit allem darin.
func (a *app) here() []source { return []source{{a.p[a.act].path, true}} }

// organizeSome: Rechtsklick. Was genau, fragt ein zweites Menü.
func (a *app) organizeSome(src []source, px, py int) {
	switch a.popup(px, py, []string{musicMenu, filmMenu, seriesMenu, videoMenu, picMenu, docMenu}) {
	case 0:
		a.organizeMusic(src)
	case 1:
		a.organizeKind(src, onlyFilms)
	case 2:
		a.organizeKind(src, onlySeries)
	case 3:
		a.organizeKind(src, onlyVideos)
	case 4:
		a.organizeKind(src, onlyPics)
	case 5:
		a.organizeKind(src, onlyDocs)
	}
}

func (a *app) organizeKind(src []source, only string) {
	job := sortJob{way: byKind, levels: kindPresets[0].levels, cat: catNone, series: true, only: only}
	switch only {
	case onlySeries:
		a.organizeOnly(src, "Serien sortieren", "Serien", []string{"Jede Serie bekommt einen eigenen Ordner."}, &job, job.seriesRoot)
	case onlyFilms:
		a.organizeOnly(src, "Filme sortieren", "Filme", []string{"Als Film zählt ein Video ab 300 MB, das zu keiner Serie gehört", "und nicht von Kamera oder Handy stammt."}, &job, func() string { return job.videoRoot(filmDir) })
	case onlyPics:
		job.small = true
		a.organizeOnly(src, "Bilder sortieren", "Bilder", []string{"Bilder kommen in Ordner nach dem Jahr der Aufnahme,", "sehr kleine in eigene Ordner."}, &job, func() string { return job.target })
	case onlyDocs:
		a.organizeOnly(src, "Dokumente sortieren", "Dokumente und PDFs", []string{"Dokumente und PDFs kommen in eigene Ordner, darin nach Jahr."}, &job, func() string { return job.target })
	default:
		a.organizeOnly(src, "Nur Videos sortieren", "Videos", []string{"Videos kommen in Ordner nach Jahr, Serien in eigene Ordner."}, &job, func() string { return job.target })
	}
}

func (a *app) organizeMusic(src []source) {
	job := sortJob{way: byTags}
	k := 0
	for i, p := range musicPresets {
		if p.levels[0] == "genre" {
			k = i
			break
		}
	}
	job.levels = musicPresets[k].levels
	a.organizeOnly(src, "Musik nach Genre sortieren", "Musik", []string{"Genre, Künstler und Album liest Medusa aus den Dateien (ID3-Tags).", "Was kein Genre hat, kommt nach „" + noGenre + "“."}, &job, func() string { return job.target },
		field{"Struktur", func() string { return musicPresets[k].name }, func(d int) {
			k = (k + d + len(musicPresets)) % len(musicPresets)
			job.levels = musicPresets[k].levels
		}, "Die Ordner, in die einsortiert wird. Jede Ebene ist ein Unterordner."})
}

// organizeOnly sucht in src und allen Ordnern darunter nur nach what.
func (a *app) organizeOnly(src []source, title, what string, info []string, job *sortJob, root func() string, more ...field) {
	first := src[0].path
	switch {
	case first == "" || first == computerPath:
		a.message(title, "Bitte erst ein Laufwerk oder einen Ordner öffnen. Dort und in allen Unterordnern sucht Medusa nach "+what+".")
		return
	case inImage(first) || isLocalAgg(first):
		a.message(title, "Bitte einen echten Ordner oder ein Laufwerk öffnen, kein Image und keine ★-Ansicht.")
		return
	case isDevicePath(first):
		a.message(title, "Das geht beim Handy nicht direkt. Bitte erst auf den PC kopieren und dort sortieren.")
		return
	}
	noProto := a.cfg.NoProto
	job.target, job.same = sortTarget(src, a.p[1-a.act].path), a.cfg.SortSame
	fs := append([]field{{"Ziel", func() string { return tail(root(), 34) }, func(int) {
		if v, ok := a.input(title, "Einsortieren nach (Ordner wird angelegt):", job.target); ok && strings.TrimSpace(v) != "" {
			job.target = a.abs(strings.TrimSpace(v))
		}
	}, "Hier entstehen die neuen Ordner. Vorgeschlagen ist der Ordner der anderen Spalte."}}, more...)
	fs = append(fs, sameField(&job.same), protoField(&noProto), field{"Aktion", func() string {
		if job.move {
			return "verschieben"
		}
		return "kopieren (Original bleibt)"
	}, func(int) { job.move = !job.move }, "Kopieren legt eine geordnete Kopie an. Verschieben räumt die Originale um. Auf demselben Laufwerk geht das schnell, weil nichts kopiert wird.\n⚠ Nach dem Verschieben sind die Dateien am alten Platz weg, und Medusa kann die alte Ordnung nicht wiederherstellen."})
	in := "\"" + tail(first, 40) + "\""
	if len(src) > 1 {
		in = fmt.Sprintf("%d markierten Einträgen", len(src))
	}
	info = append([]string{"Sucht " + what + " in " + in + " samt Unterordnern."}, append(info, "Alle anderen Dateien bleiben liegen.")...)
	for {
		if !a.form(title, info, fs, "weiter") {
			return
		}
		switch {
		case isDevicePath(job.target) || isDisc(job.target) || isLocalAgg(job.target) || job.target == computerPath:
			a.message(title, "Das Ziel muss ein Ordner auf einem Laufwerk des PCs sein.")
			continue
		case job.move && slices.ContainsFunc(src, func(s source) bool { return winRoot(s.path) }):
			a.message(title, "Von diesem Laufwerk startet Windows. Hier wird nur kopiert,\nnicht verschoben. Einzelne Ordner darauf gehen.")
			job.move = false
			continue
		case job.move && a.copying():
			a.message(title, "Es läuft noch ein Kopiervorgang. Verschieben geht erst danach.")
			continue
		case lxIs(job.target) && a.readOnly(job.target):
			continue
		case job.move && lxIs(first) && a.readOnly(first):
			a.message(title, "Dann wird nur kopiert, auf der Linux-Partition bleibt alles, wie es ist.")
			job.move = false
			continue
		}
		break
	}
	if a.cfg.SortSame != job.same || a.cfg.NoProto != noProto {
		a.cfg.SortSame, a.cfg.NoProto = job.same, noProto
		a.cfg.save()
	}
	job.log, job.taken, job.exts = !noProto, a.sortPending(), map[string]bool{}
	a.sortRun(title, src, *job, noProto)
}
