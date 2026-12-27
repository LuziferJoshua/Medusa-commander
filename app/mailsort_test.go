package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSortMail(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	prof := "/x1.default/"
	for _, n := range []string{"Post/a.eml", "Post/alt.pst", "Post/brief.docx", "Sicherung/Local Folders/Inbox", "Sicherung/Local Folders/Inbox.msf", "Sicherung/Local Folders/Alt.sbd/2019",
		"ich/.thunderbird" + prof + "prefs.js", "ich/.thunderbird" + prof + "parent.lock", "ich/.thunderbird" + prof + "Mail/Local Folders/Inbox", "ich/.thunderbird" + prof + "Mail/anlage.pdf",
		"Users/du/AppData/Roaming/Thunderbird/Profiles" + prof + "prefs.js", "Users/du/AppData/Roaming/Thunderbird/Profiles" + prof + "ImapMail/web/INBOX",
		"Users/du/AppData/Local/Microsoft/Outlook/ich.pst", "Users/du/AppData/Local/Microsoft/Outlook/ich.ost", "Users/du/AppData/Local/Muell/foto.jpg"} {
		p := filepath.Join(src, filepath.FromSlash(n))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(n), 0o644)
	}
	run := func(on, move bool) (string, sortFound) {
		off := (&config{}).sortOffNow()
		if !off["E-Mails"] {
			t.Error("anfangs aus")
		}
		off["E-Mails"] = !on
		j := &sortJob{src: []source{{path: src}}, target: dst, levels: []string{"art"}, cat: catNone, off: sortOffKinds(off), move: move}
		p, f, err := j.plan(func() bool { return false }, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		var l []string
		for _, f := range p.files {
			r, _ := filepath.Rel(dst, f.dst)
			l = append(l, filepath.ToSlash(r))
		}
		slices.Sort(l)
		return strings.Join(l, "\n"), f
	}
	k := "E-Mails/"
	want := []string{"Dokumente/brief.docx", k + "a.eml", k + "alt.pst", k + "ich.pst",
		k + "Local Folders/Inbox", k + "Local Folders/Inbox.msf", k + "Local Folders/Alt.sbd/2019",
		k + "Thunderbird x1.default (2)/prefs.js", k + "Thunderbird x1.default (2)/Mail/Local Folders/Inbox", k + "Thunderbird x1.default (2)/Mail/anlage.pdf",
		k + "Thunderbird x1.default/prefs.js", k + "Thunderbird x1.default/ImapMail/web/INBOX"}
	slices.Sort(want)
	if g, _ := run(true, false); g != strings.Join(want, "\n") {
		t.Error(g)
	}
	if g, f := run(true, true); f.mail != 3 || strings.Contains(g, "x1.default") || strings.Contains(g, "ich.pst") {
		t.Error("verschieben", f.mail, g)
	}
	if g, _ := run(false, false); g != "Dokumente/brief.docx" {
		t.Error("aus", g)
	}
}
