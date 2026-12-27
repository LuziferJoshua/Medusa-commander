package app

import (
	"testing"
	"time"
)

// Nur wer zur Voransicht hin fährt, behält das Video. Wer die Liste hinunter fährt, nicht.
func TestKeepPreview(t *testing.T) {
	for name, x := range map[string]struct {
		path string
		way  [][2]int
		want bool
	}{
		"zur Seite":         {"/f.mp4", [][2]int{{30, 5}, {40, 6}, {50, 7}}, true},
		"schräg":            {"/f.mp4", [][2]int{{22, 6}, {25, 8}, {29, 10}}, true},
		"Liste hinunter":    {"/f.mp4", [][2]int{{20, 6}}, false},
		"weg davon":         {"/f.mp4", [][2]int{{15, 5}}, false},
		"hin und zurück":    {"/f.mp4", [][2]int{{40, 6}, {35, 6}}, false},
		"in der Voransicht": {"/f.mp4", [][2]int{{70, 12}, {65, 20}}, true},
		"Audio nie":         {"/f.mp3", [][2]int{{40, 6}}, false},
	} {
		a := &app{shown: x.path, prevBox: [4]int{60, 10, 40, 15}, rested: [2]int{20, 5}, leftFrom: [2]int{20, 5}, mouseX: 20, mouseY: 5, leaving: true}
		a.boxDist = a.toBox()
		got := true
		for _, p := range x.way {
			a.mouseX, a.mouseY = p[0], p[1]
			got = got && a.keepPreview()
		}
		if got != x.want {
			t.Error(name, got)
		}
		if name == "zur Seite" {
			if !a.keepPreview() {
				t.Error("kurz stehen geblieben")
			}
			if a.leaveAt = time.Now().Add(-leaveMax); a.keepPreview() {
				t.Error("bleibt ewig")
			}
		}
	}
}

func TestAudioSwitch(t *testing.T) {
	a := &app{}
	if !a.previewOK("/Musik/a.mp3") || !a.previewOK("/a.mp4") {
		t.Error("ab Werk an")
	}
	a.cfg.NoAudioPrev = true
	if a.previewOK("/Musik/a.mp3") || !a.previewOK("/a.mp4") {
		t.Error("nur Audio aus")
	}
}
