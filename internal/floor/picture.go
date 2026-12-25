package floor

import (
	"bytes"
	"errors"
	"image"
	"image/png"

	"glonk.dev/bitmap"
	"glonk.dev/engine"

	"usr.games/tty1/internal/fetch"
)

// A still is at most the size of the site's: 1320 by 672.
const maxWidth, maxHeight = 1320, 672

var errNotAStill = errors.New("not a still the floor can show")

// decode reads a game's still, which the site sends and tty1 does not trust: a PNG of no more
// than fetch.MaxPicture bytes, whose size is read from its header and held to the site's before
// any of it is decoded.
func decode(data []byte) (*bitmap.Bitmap, error) {
	if len(data) > fetch.MaxPicture {
		return nil, errNotAStill
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxWidth || cfg.Height > maxHeight {
		return nil, errNotAStill
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	return bitmap.FromImage(img), nil
}

// drawPicture draws a still into r, in cells, two pixels to a cell's height, in half blocks.
func drawPicture(fb *engine.FrameBuffer, pic *bitmap.Bitmap, r rect) {
	px := r.h * 2
	// Halved first, as far as it stays at least as large as r: scaling down by a lot in one step
	// would keep one pixel in many and lose the rest.
	n := 0
	for pic.Width()>>(n+1) >= r.w && pic.Height()>>(n+1) >= px {
		n++
	}
	c := fb.Canvas()
	c.SetDetail(1) // where the terminal shows pictures the frame may hold finer ones too
	pic.Halved(n).DrawScaled(c, r.x, r.y*2, r.w, px)
	c.ComposeRect(r.x, r.y*2, r.w, px)
}

// fine is a still at the size its tile has in the frame's own pixels. Making one reads every pixel of
// the still, so it is made off the frames, and a frame only colours it.
type fine struct {
	of   *bitmap.Bitmap // the still it was made from
	w, h int
	px   []engine.Color
}

// newFine is pic at w by h, each pixel the mean of the part of the still it covers: with the nearest
// one instead, as DrawScaled has it, thin lines and small words come and go with the tile's size.
// There is none of no still, or where the floor draws no fine pixels.
func newFine(pic *bitmap.Bitmap, w, h int) *fine {
	if pic == nil || w == 0 || h == 0 {
		return nil
	}
	s := &fine{of: pic, w: w, h: h, px: make([]engine.Color, 0, w*h)}
	// In w-ths of the still's pixels across and h-ths down, a pixel covers pw by ph of them.
	pw, ph := pic.Width(), pic.Height()
	all := pw * ph
	for y := range h {
		y0, y1 := y*ph, (y+1)*ph
		for x := range w {
			x0, x1 := x*pw, (x+1)*pw
			var r, g, b int
			for sy := y0 / h; sy*h < y1; sy++ {
				down := min((sy+1)*h, y1) - max(sy*h, y0)
				for sx := x0 / w; sx*w < x1; sx++ {
					part := down * (min((sx+1)*w, x1) - max(sx*w, x0))
					pr, pg, pb := pic.At(sx, sy).RGB()
					r, g, b = r+part*int(pr), g+part*int(pg), b+part*int(pb)
				}
			}
			s.px = append(s.px, engine.RGB(uint8((r+all/2)/all), uint8((g+all/2)/all), uint8((b+all/2)/all)))
		}
	}
	return s
}

// fits says whether s is pic at w by h.
func (s *fine) fits(pic *bitmap.Bitmap, w, h int) bool {
	return s != nil && s.of == pic && s.w == w && s.h == h
}

// drawFine draws s, tile t's still with its picture's place at r, in the frame's own pixels. A cell
// that shows them is one flat colour once it is mixed or toned, so all that drawWall, animate and
// arrive do to a tile's cells is done to the pixels here, by the same rules, before they go down.
func (f *Floor) drawFine(fb *engine.FrameBuffer, s *fine, r rect, t tileGeo) {
	c, n := fb.Canvas(), f.got
	c.SetDetail(n)
	// A tile's green and its distance change each of a colour's three parts by itself.
	var green [3][256]uint8
	for v := range 256 {
		green[0][v], green[1][v], green[2][v] = f.dark(f.look(engine.RGB(uint8(v), uint8(v), uint8(v)), t), t.far).RGB()
	}
	hold := f.wallShown(f.pageFrom) && f.wallShown(f.page)
	for cy := t.r.y; cy < t.r.y+t.r.h; cy++ {
		for cx := t.r.x; cx < t.r.x+t.r.w; cx++ {
			woken, warmed, up := 0.0, f.warmed(t, cx, cy), 1.0
			if t.own {
				woken = f.woken(cx, cy)
			}
			if !hold {
				up = f.up(cx, cy)
			}
			for y := cy * 2 * n; y < (cy+1)*2*n; y++ {
				for x := cx * n; x < (cx+1)*n; x++ {
					p := s.px[(y-r.y*2*n)*s.w+x-r.x*n]
					if woken <= 0.999 { // as mixCells has it
						pr, pg, pb := p.RGB()
						q := engine.RGB(green[0][pr], green[1][pg], green[2][pb])
						if woken > 0 {
							q = engine.Mix(q, p, woken)
						}
						p = q
					}
					if warmed < 1 {
						p = f.tone(p, warmed)
					}
					if up < 1 {
						p = f.tone(p, up)
					}
					c.Set(x, y, p)
				}
			}
		}
	}
	c.ComposeRect(t.r.x*n, t.r.y*2*n, t.r.w*n, t.r.h*2*n)
}
