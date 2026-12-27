package app

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// Was von GitHub und von Filehostern stammt: Projekte als ganze Ordner, Archive in Teilen
// zusammen in einem Ordner, dazu die Listen der Ladeprogramme.

const (
	kindGit  = "GitHub & Projekte"
	kindLoad = "Download-Listen"
)

// loadExt: JDownloader (.dlc, .ccf, .rsdf), Usenet, Torrent, Metalink. Halb Geladenes
// (.part, .crdownload) fehlt mit Absicht, damit fängt ein anderer Ort nichts an.
var loadExt = setOf(".dlc", ".ccf", ".rsdf", ".nzb", ".torrent", ".metalink", ".meta4", ".jdc")

var (
	gitName = regexp.MustCompile(`(?i).-(main|master|develop)( ?\(\d+\)| - kopie| - copy)?$`)
	gitTail = regexp.MustCompile(`(?i)\.(zip|tar\.gz|tgz)$`)
	gitFrom = regexp.MustCompile(`(?im)^(HostUrl|ReferrerUrl)=https?://([a-z0-9.-]*\.)?(github\.com|githubusercontent\.com|gitlab\.com|bitbucket\.org|codeberg\.org)(/|\s|$)`)
	readMe  = regexp.MustCompile(`(?i)^(readme|license|licence|copying)(\.|$)`)
)

// isGitDir: ein geklontes oder als ZIP geladenes und entpacktes Projekt.
func isGitDir(path string, names []string) bool {
	return !isDriveRoot(path) && (slices.Contains(names, ".git") || gitName.MatchString(filepath.Base(path)) && slices.ContainsFunc(names, readMe.MatchString))
}

// isGitZip: Der Name verrät es, sonst weiß Windows noch, von welcher Seite die Datei kam.
func isGitZip(path string) bool {
	name := filepath.Base(path)
	base := gitTail.ReplaceAllString(name, "")
	if base == name {
		return false
	}
	if gitName.MatchString(base) {
		return true
	}
	if runtime.GOOS != "windows" || lxIs(path) {
		return false
	}
	f, err := os.Open(lp(path) + ":Zone.Identifier")
	if err != nil {
		return false
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, 8<<10))
	return gitFrom.Match(b)
}

var (
	volPart = regexp.MustCompile(`(?i)^(.+)\.part\d+\.(rar|exe)$`)
	volNum  = regexp.MustCompile(`(?i)^(.+\.(?:7z|zip|rar|tar|tar\.gz|gz|arj))\.\d{3}$`)
	volOld  = regexp.MustCompile(`(?i)^(.+)\.[rsz]\d\d$`)
	volHead = regexp.MustCompile(`(?i)^(.+)\.(rar|zip)$`)
)

// volName: Zu welchem geteilten Archiv gehört die Datei? sure: Sie ist sicher ein Teil, eine
// .rar oder .zip ist es erst, wenn .r00 oder .z01 danebenliegt.
func volName(name string) (base string, sure bool) {
	for _, r := range []*regexp.Regexp{volPart, volNum, volOld} {
		if m := r.FindStringSubmatch(name); m != nil {
			base = m[1]
			if r == volNum {
				base = strings.TrimSuffix(base, filepath.Ext(base))
			}
			return base, true
		}
	}
	if m := volHead.FindStringSubmatch(name); m != nil {
		return m[1], false
	}
	return "", false
}

// volSets fasst Archive aus mehreren Teilen zusammen, je eines in einem Ordner.
// Zurück kommt auch, welche Dateien damit vergeben sind.
func volSets(paths []string) (sets [][]int, taken map[int]bool) {
	type set struct {
		at   []int
		sure bool
	}
	all, order := map[string]*set{}, []string{}
	for i, p := range paths {
		base, sure := volName(filepath.Base(p))
		if base == "" {
			continue
		}
		k := strings.ToLower(filepath.Join(filepath.Dir(p), base))
		s := all[k]
		if s == nil {
			s = &set{}
			all[k] = s
			order = append(order, k)
		}
		s.at, s.sure = append(s.at, i), s.sure || sure
	}
	taken = map[int]bool{}
	for _, k := range order {
		if s := all[k]; s.sure && len(s.at) > 1 {
			sets = append(sets, s.at)
			for _, i := range s.at {
				taken[i] = true
			}
		}
	}
	return sets, taken
}
