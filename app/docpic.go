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
				img, pages, err = docRender(path, docPx)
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
