package main

import (
	"bytes"
	"image/color"
)

func bytesReader(b []byte) *bytes.Reader { return bytes.NewReader(b) }

var prevBG = color.RGBA{3, 6, 5, 255}
