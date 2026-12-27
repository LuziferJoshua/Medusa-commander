package app

import (
	"fmt"
	"image"
	"sync"
)

// Fertige Voransichten von Dokumenten. Gemalt wird im Hintergrund, ein PDF kann dauern.

type docPic struct {
	img   *image.RGBA
	pages int
	err   error
	done  bool
	key   string
	used  int
}

const (
	docPx   = 2200 // längere Kante der großen Voransicht: reicht für einen 4K-Bildschirm, gezoomt wird das fertige Bild
	docKeep = 6
)

var docPics struct {
	sync.Mutex
	m    map[string]*docPic
	tick int
}

// docPicture: die erste Seite für die große Voransicht. done=false: wird noch gemalt.
func docPicture(path string) docPic {
	mod, size, err := statAny(path)
	if err != nil {
		return docPic{err: err, done: true}
	}
	key := fmt.Sprint(mod.UnixNano(), size)
	c := &docPics
	c.Lock()
	defer c.Unlock()
	c.tick++
	p := c.m[path]
	if p == nil || p.key != key {
		if c.m == nil {
			c.m = map[string]*docPic{}
		}
		for len(c.m) >= docKeep {
			old := ""
			for k, o := range c.m {
				if old == "" || o.used < c.m[old].used {
					old = k
				}
			}
			delete(c.m, old)
		}
		p = &docPic{key: key}
		c.m[path] = p
		go func() {
			img, in, ok := thumbs.get(path, docPx, mod, size)
			pages, err := in.pages, error(nil)
			if ok && in.slow {
				err = errDocSlow
			} else if !ok {
				img, pages, err = docRender(path, docPx, false)
				thumbs.put(path, docPx, mod, size, img, thumbInfo{pages, err == errDocSlow})
			}
			c.Lock()
			p.img, p.pages, p.err, p.done = img, pages, err, true
			c.Unlock()
			tileVer.Add(1)
			wake()
		}()
	}
	p.used = c.tick
	return *p
}

// DocPicture: für die GPU-Ebene, nil = (noch) nichts da.
func DocPicture(path string) *image.RGBA {
	c := &docPics
	c.Lock()
	defer c.Unlock()
	if p := c.m[path]; p != nil {
		return p.img
	}
	return nil
}

func IsDoc(path string) bool { return isDoc(path) }

const docZoomMax = 4

func (a *app) docZoom(dir int) {
	z := a.docZ
	if z <= 0 {
		z = 1
	}
	if dir > 0 {
		z *= 1.2
	} else {
		z /= 1.2
	}
	if z > 0.95 && z < 1.05 {
		z = 1
	}
	a.docZ = min(max(z, 0.4), docZoomMax)
	a.cfg.DocZoom = min(a.docZ, 1) // hineingezoomt wird nur in dieses eine Dokument
}

// docView: Größe der Voransicht in Zellen und Größe der Seite in Prozent. Passt die Seite
// nicht mehr ins Fenster, zeigt sie einen Ausschnitt, der der Maus folgt.
func (a *app) docView(path string, iw, ih int) (tc, tr, percent int) {
	if a.docOf != path {
		a.docOf, a.docZ, a.docAt = path, a.cfg.DocZoom, [2]float64{0.5, 0}
	}
	if a.docZ <= 0 {
		a.docZ = 1
	}
	c, r := fitCells(iw, ih, max(min(a.w/2-2, 90)-2, 8), max(min(a.h-4, 48)-3, 3)) // größer als Bilder: Text soll lesbar sein
	pc, pr := max(float64(c)*a.docZ, 6), max(float64(r)*a.docZ, 3)
	tc, tr = min(int(pc), a.w-6), min(int(pr), a.h-6)
	if b := a.prevBox; a.inPrevBox(a.mouseX, a.mouseY) {
		at := func(v, from, n int) float64 { // am Rand etwas früher ganz am Ende
			return min(max((float64(v-from)/float64(max(n-1, 1))-0.1)/0.8, 0), 1)
		}
		a.docAt = [2]float64{at(a.mouseX, b[0], b[2]), at(a.mouseY, b[1], b[3])}
	}
	fw, fh := min(float64(tc)/pc, 1), min(float64(tr)/pr, 1)
	if float64(tc)+1 > pc {
		fw = 1
	}
	if float64(tr)+1 > pr {
		fh = 1
	}
	x, y := a.docAt[0]*(1-fw), a.docAt[1]*(1-fh)
	setCrop([4]float64{x, y, x + fw, y + fh})
	return tc, tr, int(a.docZ*100 + 0.5)
}
