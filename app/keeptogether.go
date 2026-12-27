package app

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Was „Dateien sortieren“ und „Duplikate finden“ in Ruhe lassen: Dateien des
// Systems und Ordner, deren Inhalt zusammengehört.

var sysExt = setOf(".dll", ".sys", ".drv", ".ocx", ".cpl", ".mui", ".lnk", ".tmp", ".etl", ".pf", ".dmp", ".lock", ".crdownload", ".part",
	".so", ".ko", ".o", ".pyc") // Linux

var sysNames = setOf("thumbs.db", "ehthumbs.db", "ehthumbs_vista.db", "desktop.ini", "iconcache.db", "pagefile.sys", "hiberfil.sys", "swapfile.sys", "bootmgr", "ntldr", "dumpstack.log")

// sysJunk: eine Datei von Windows, Linux, Android oder dem Mac, kein eigener Inhalt.
func sysJunk(name string) bool {
	l := strings.ToLower(name)
	return sysFile(name, false) || strings.HasPrefix(l, ".") || strings.HasPrefix(l, "~$") || strings.HasPrefix(l, "ntuser.") ||
		sysNames[l] || sysExt[filepath.Ext(l)] || strings.Contains(l, ".so.") && strings.Trim(l[strings.LastIndex(l, ".so.")+4:], "0123456789.") == "" || strings.HasSuffix(l, tmpSuffix)
}

const (
	keepProg = "Programm"
	keepProj = "Projekt"
	keepDisc = "DVD/Blu-ray"
	keepVM   = "Virtueller Rechner"
)

var projFiles = setOf("go.mod", "package.json", "cargo.toml", "pom.xml", "cmakelists.txt", "build.gradle", "pyvenv.cfg", "pyproject.toml", ".git", ".svn", ".hg")
var projExt = setOf(".sln", ".csproj", ".vcxproj", ".xcodeproj")

// keepDir: Gehört der Inhalt des Ordners zusammen, etwa bei einem Programm, einem
// Projekt oder einer DVD? "" = nein. Sammelordner wie Downloads oder Desktop sind
// es nie, auch wenn dort einmal so eine Datei herumliegt.
func keepDir(path string) string {
	return keepNames(path, func() []string { return dirNames(path) })
}

func keepNames(path string, list func() []string) string {
	l := strings.ToLower(filepath.Base(path))
	switch {
	case l == "video_ts" || l == "audio_ts",
		l == "bdmv" && !strings.EqualFold(filepath.Base(filepath.Dir(path)), "avchd"): // AVCHD: eigene Videos einer Kamera
		return keepDisc
	case mediaDowns[l] || l == "desktop" || l == "schreibtisch" || l == "eigene dateien" || l == "my documents":
		return ""
	}
	for _, f := range mediaFolders {
		if f.names[l] && !slices.Contains(f.need, "code") {
			return ""
		}
	}
	exe, dll := false, false
	for _, n := range list() {
		n = strings.ToLower(n)
		x := filepath.Ext(n)
		switch {
		case projFiles[n] || projExt[x]:
			return keepProj
		case n == "unins000.exe" || n == "uninstall.exe":
			return keepProg
		case x == ".vbox" || x == ".vmx":
			return keepVM
		}
		exe, dll = exe || x == ".exe", dll || x == ".dll"
	}
	if exe && dll {
		return keepProg
	}
	return ""
}

// plainPath nimmt das \\?\ weg, das lp davorsetzt: Der Papierkorb kennt es nicht.
func plainPath(p string) string {
	if runtime.GOOS != "windows" {
		return p
	}
	if r, ok := strings.CutPrefix(p, `\\?\UNC\`); ok {
		return `\\` + r
	}
	return strings.TrimPrefix(p, `\\?\`)
}

// pcKinds: Arten, die es nur beim Sortieren auf dem PC gibt.
var pcKinds = []struct {
	name string
	ext  map[string]bool
}{
	{kindDisc, discExts},
	{kindVM, vmExts},
	{"Installationsdateien", setOf(".msi", ".msix", ".msixbundle", ".appx", ".appxbundle", ".msu", ".deb", ".rpm", ".appimage", ".flatpak", ".run")},
	{"Schriften", fontExt},
	{"3D-Druck & CAD", cadExt},
	{kindFirm, firmExt},
	{kindAI, aiExt},
	{kindMail, mailExt},
	{kindDesign, designExt},
	{kindCraft, craftExt},
	{kindLoad, loadExt},
}

// sortKindPC: wie sortKind, dazu die Arten vom PC. Einzelne Programme (.exe)
// zählen nur, wenn ihr Name nach Installation aussieht.
func sortKindPC(rel string) string {
	k := sortKind(rel)
	if isDriverFile(filepath.Base(rel)) {
		return kindDrv
	}
	for _, e := range kindEarly {
		if e.ext[strings.ToLower(filepath.Ext(rel))] {
			return e.name
		}
	}
	if k != sortOther {
		return k
	}
	l := strings.ToLower(filepath.Base(rel))
	x := filepath.Ext(l)
	for _, p := range pcKinds {
		if p.ext[x] {
			return p.name
		}
	}
	if x == ".exe" && (strings.Contains(l, "setup") || strings.Contains(l, "install")) {
		return "Installationsdateien"
	}
	if isFirmware(rel) {
		return kindFirm
	}
	return k
}

type mediaKind struct {
	name string
	ext  []string // ohne Punkt, leer = alle
}

// mediaKinds: „Dateityp“ beim Sortieren und bei den Duplikaten.
var mediaKinds = func() []mediaKind {
	l := []mediaKind{{name: "Alle Dateien"}}
	add := func(name string, m map[string]bool) {
		k := mediaKind{name: name}
		for e := range m {
			k.ext = append(k.ext, strings.TrimPrefix(e, "."))
		}
		slices.Sort(k.ext)
		l = append(l, k)
	}
	for _, id := range []string{"img", "vid", "aud", "doc", "pdf", "arc", "code"} {
		for _, h := range mediaHomes {
			if h.id == id {
				add(h.dir, mediaExt(id))
			}
		}
	}
	add(sortApps, appExt)
	for _, p := range pcKinds {
		m := maps.Clone(p.ext)
		switch p.name {
		case "Installationsdateien":
			m[".exe"] = true
		case kindDisc:
			m[".bin"], m[".cue"], m[".sub"] = true, true, true
		}
		add(p.name, m)
	}
	return l
}()

// cadExt: Modelle, Zeichnungen und fertige Druckdateien, auch die eigenen Formate der Hersteller.
// .asm bleibt draußen, das ist fast immer Quelltext.
var cadExt = setOf(
	// Modelle zum Austauschen
	".stl", ".3mf", ".amf", ".obj", ".ply", ".step", ".stp", ".stpz", ".iges", ".igs", ".brep", ".x_t", ".x_b", ".sat", ".sab", ".jt",
	".3ds", ".fbx", ".dae", ".glb", ".gltf", ".usdz", ".usd", ".usda", ".usdc", ".wrl", ".x3d", ".3dxml",
	// Drucker mit Filament: allgemein, Prusa, UltiMaker, MakerBot, FlashForge, XYZprinting, Dremel, Zortrax, Raise3D, Simplify3D, Cura, Stratasys
	".gcode", ".gco", ".bgcode", ".ufp", ".makerbot", ".x3g", ".s3g", ".gx", ".g3drem", ".fpp", ".3w", ".zcode", ".zcodex", ".zprojx",
	".idea", ".factory", ".curaprofile", ".cmb", ".thing",
	// Drucker mit Harz: Anycubic, Elegoo, Creality, Prusa SL1, Formlabs, Phrozen, Longer, Voxelab, Nova3D, Chitubox, Lychee
	".photon", ".photons", ".pws", ".pw0", ".pwmx", ".pwmo", ".pwma", ".pwmb", ".pwms", ".pwsq", ".pwsz", ".pwscene", ".pm3", ".pm3m", ".pm3n", ".pm3r",
	".pm4n", ".pm4u", ".pm5", ".pm5s", ".pmsq", ".pmx2", ".dlp", ".dl2p", ".goo", ".ctb", ".cbddlp", ".phz", ".chitubox", ".cxdlp", ".cxdlpv4",
	".sl1", ".sl1s", ".form", ".prz", ".lgs", ".lgs30", ".lgs120", ".lgs4k", ".fdg", ".cws", ".lys", ".lyt", ".osla", ".svgx",
	// CAD: AutoCAD, Fusion, Inventor, SolidWorks, Solid Edge, CATIA, Creo/NX, Rhino, SketchUp, FreeCAD, OpenSCAD, Revit, MicroStation, Shapr3D
	".dwg", ".dxf", ".dwt", ".dwf", ".dwfx", ".f3d", ".f3z", ".ipt", ".iam", ".idw", ".ipn", ".sldprt", ".sldasm", ".slddrw", ".eprt", ".easm", ".edrw",
	".par", ".psm", ".catpart", ".catproduct", ".catdrawing", ".prt", ".3dm", ".skp", ".skb", ".fcstd", ".scad", ".rvt", ".rfa", ".ifc", ".dgn",
	".shapr", ".123dx",
	// 3D-Programme: Blender, 3ds Max, Maya, Cinema 4D, ZBrush, LEGO
	".blend", ".max", ".ma", ".mb", ".c4d", ".ztl", ".zpr", ".ldr", ".mpd", ".lxf")

// dirNames: nur die Namen, das geht am schnellsten.
func dirNames(path string) (names []string) {
	if lxIs(path) {
		l, _ := rdDir(path)
		for _, e := range l {
			names = append(names, e.Name())
		}
	} else if f, err := os.Open(lp(path)); err == nil {
		names, _ = f.Readdirnames(-1)
		f.Close()
	}
	return names
}
