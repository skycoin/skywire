package glterm

import (
	"image"

	xdraw "golang.org/x/image/draw"
)

// iconSizes are the sizes a window icon is given in, for a window manager
// that draws the closest one as it is rather than scaling it.
var iconSizes = []int{16, 24, 32, 48, 64, 128}

// NetWMIcon is icon as the X11 _NET_WM_ICON property: for each size up to
// its own, its width, height and then ARGB pixels by row, kept in shape and
// centered. See
// https://specifications.freedesktop.org/wm-spec/latest/ar01s05.html#id-1.6.13
func NetWMIcon(icon image.Image) []uint32 {
	var out []uint32
	b := icon.Bounds()
	for i, n := range iconSizes {
		if i > 0 && n > max(b.Dx(), b.Dy()) {
			break
		}
		w, h := n, n
		if b.Dx() > b.Dy() {
			h = max(1, n*b.Dy()/b.Dx())
		} else if b.Dy() > b.Dx() {
			w = max(1, n*b.Dx()/b.Dy())
		}
		at := image.Pt((n-w)/2, (n-h)/2)
		scaled := image.NewNRGBA(image.Rect(0, 0, n, n))
		xdraw.CatmullRom.Scale(scaled, image.Rectangle{Min: at, Max: at.Add(image.Pt(w, h))}, icon, b, xdraw.Src, nil)
		out = append(out, uint32(n), uint32(n)) //nolint:gosec // small sizes
		for i := 0; i < len(scaled.Pix); i += 4 {
			p := scaled.Pix[i : i+4]
			out = append(out, uint32(p[3])<<24|uint32(p[0])<<16|uint32(p[1])<<8|uint32(p[2]))
		}
	}
	return out
}
