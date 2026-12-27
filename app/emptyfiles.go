package app

import (
	"path/filepath"
	"strings"
)

// Leere Dateien (0 Byte), die nie leer sein dürften: abgebrochene Downloads oder Reste
// eines Absturzes. Sie werden nicht kopiert, sondern gemeldet.

// emptyExt neben Videos, Bildern und Ton. Leere Textdateien, .gitkeep und Ähnliches sind
// dagegen oft Absicht und werden kopiert.
var emptyExt = setOf(".heic", ".heif", ".avif", ".tif", ".tiff", ".cr2", ".cr3", ".nef", ".arw", ".dng", ".raf", ".rw2", ".orf", ".psd",
	".pdf", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".odt", ".ods", ".odp", ".epub",
	".zip", ".rar", ".7z", ".gz", ".xz", ".bz2", ".tgz", ".iso", ".img", ".vhd", ".vhdx", ".vmdk", ".vdi", ".qcow2",
	".exe", ".msi", ".apk", ".gguf", ".safetensors", ".stl", ".3mf", ".step", ".stp", ".gcode")

func neverEmpty(path string) bool {
	return isVideo(path) || isImage(path) || isAudio(path) || emptyExt[strings.ToLower(filepath.Ext(path))]
}

type emptyFiles struct {
	n     int
	names []string // die ersten
}

func (p *plan) blank(path string, dir int) {
	if p.empty.n++; len(p.empty.names) < 5 {
		p.empty.names = append(p.empty.names, path)
	}
	p.skip(path, 0, dir, stEmpty)
}

// text ist der Absatz für die Meldung nach dem Kopieren.
func (e *emptyFiles) text() string {
	if e.n == 0 {
		return ""
	}
	t := "\n\n⚠ " + thousands(int64(e.n)) + " Dateien sind leer (0 Byte), also fehlerhaft oder unvollständig. Sie wurden NICHT kopiert:\n"
	if e.n == 1 {
		t = "\n\n⚠ 1 Datei ist leer (0 Byte), also fehlerhaft oder unvollständig. Sie wurde NICHT kopiert:\n"
	}
	for _, p := range e.names {
		t += "  " + tail(p, 62) + "\n"
	}
	if more := e.n - len(e.names); more > 0 {
		t += "  … und " + thousands(int64(more)) + " weitere (stehen im Kopierprotokoll)\n"
	}
	return t + "Bitte die Quelle prüfen: abgebrochener Download, Absturz oder Fehler auf dem Laufwerk."
}
