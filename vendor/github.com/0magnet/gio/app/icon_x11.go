// SPDX-License-Identifier: Unlicense OR MIT

//go:build ((linux && !android) || freebsd || openbsd) && !nox11

package app

import (
	"image"

	"golang.org/x/image/draw"
)

// netWMIconSizes are the sizes a window icon is given in, for a window
// manager that draws the closest one as it is rather than scaling it.
var netWMIconSizes = []uint32{16, 24, 32, 48, 64, 128}

// netWMIcon is icon as the _NET_WM_ICON property: for each size up to its
// own, its width, height and then ARGB pixels by row. See
// https://specifications.freedesktop.org/wm-spec/latest/ar01s05.html#id-1.6.13
func netWMIcon(icon *image.NRGBA) []uint32 {
	var out []uint32
	b := icon.Bounds()
	for i, size := range netWMIconSizes {
		n := int(size)
		if i > 0 && n > max(b.Dx(), b.Dy()) {
			break
		}
		scaled := image.NewNRGBA(image.Rect(0, 0, n, n))
		draw.CatmullRom.Scale(scaled, fitSquare(icon.Bounds().Size(), n), icon, icon.Bounds(), draw.Src, nil)
		out = append(out, size, size)
		for i := 0; i < len(scaled.Pix); i += 4 {
			p := scaled.Pix[i : i+4]
			out = append(out, uint32(p[3])<<24|uint32(p[0])<<16|uint32(p[1])<<8|uint32(p[2]))
		}
	}
	return out
}

// fitSquare is where an image of size goes in an n by n square, as large as
// fits without changing its shape, centered.
func fitSquare(size image.Point, n int) image.Rectangle {
	w, h := n, n
	if size.X > size.Y {
		h = max(1, n*size.Y/size.X)
	} else if size.Y > size.X {
		w = max(1, n*size.X/size.Y)
	}
	at := image.Pt((n-w)/2, (n-h)/2)
	return image.Rectangle{Min: at, Max: at.Add(image.Pt(w, h))}
}
