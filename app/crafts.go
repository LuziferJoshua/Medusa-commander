package app

const (
	kindDesign = "Grafik & Design"
	kindCraft  = "Laser, Plotter & CNC"
)

// designExt: Arbeitsdateien von Grafikprogrammen, keine fertigen Bilder.
var designExt = setOf(
	".ai", ".ait", ".eps", ".svg", ".svgz", ".psd", ".psb", ".indd", ".indt", ".idml", ".indb", // Adobe
	".cdr", ".cdt", ".cmx", ".csl", ".cpt", ".afdesign", ".afphoto", ".afpub", ".af", // Corel, Affinity
	".xcf", ".kra", ".ora", ".clip", ".procreate", ".sketch", ".fig", ".xd", ".sla", // GIMP, Krita, Clip Studio, Procreate, Sketch, Figma, Scribus
	".qxd", ".qxp", ".pub", ".wmf", ".emf", ".fh11", ".fh10", ".pdn", ".psp", ".pspimage", ".sai2", ".sai", ".mdp",
	".ase", ".aco", ".act", ".gpl", ".abr", ".pat", ".asl", ".icc", ".icm", ".cube") // Paletten, Pinsel, Farbprofile

// craftExt: für Laser, Schneideplotter, Fräsen und Stickmaschinen, meist eigene Formate der Hersteller.
var craftExt = setOf(
	// Laser: LightBurn, EZCAD, RDWorks und LaserCut, xTool, Beam Studio, K40 Whisperer, Trotec
	".lbrn", ".lbrn2", ".clb", ".lbset", ".ezd", ".rld", ".rd", ".ecp", ".mol", ".xcs", ".xtool", ".beam", ".bvg", ".egv", ".tsf", ".lsr",
	// Plotter: HPGL, Silhouette, Brother, Sure Cuts A Lot, Graphtec
	".plt", ".hpgl", ".hpg", ".hpgl2", ".hgl", ".studio", ".studio3", ".gsp", ".gst", ".fcm", ".scut", ".scut4", ".scut5", ".gsd", ".cutstudio",
	// Fräsen: Werkzeugwege, Vectric, ArtCAM, Carveco, Easel, Estlcam, Mach3
	".nc", ".cnc", ".ngc", ".tap", ".ncc", ".crv", ".crv3d", ".crt", ".rlf", ".art", ".e10", ".e11", ".e12", ".din", ".mpf",
	// Sticken: Tajima, Brother, Janome, Husqvarna, Pfaff, Wilcom, Melco
	".dst", ".pes", ".pec", ".jef", ".hus", ".vip", ".vp3", ".xxx", ".emb", ".exp", ".sew", ".pcs")

// fontExt: Schriften für Windows, Mac und Linux, für Webseiten und die Arbeitsdateien der Schriftgestalter.
var fontExt = setOf(".ttf", ".otf", ".ttc", ".otc", ".woff", ".woff2", ".eot", ".fon", ".fnt", ".pfb", ".pfm", ".pfa", ".afm", ".mmm", ".dfont", ".suit",
	".bdf", ".pcf", ".psf", ".sfd", ".glyphs", ".glyphspackage", ".vfb", ".vfj", ".vfc", ".ttx", ".designspace", ".shx")

// kindEarly: Diese Arten gehen vor, auch wenn eine Endung vom Handy her anders eingeordnet ist.
var kindEarly = []struct {
	name string
	ext  map[string]bool
}{{kindAI, aiExt}, {kindMail, mailExt}, {kindDesign, designExt}, {kindCraft, craftExt}}
