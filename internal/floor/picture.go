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

// maxPixels is the most pixels a still may have: the site's are 1320 by 672.
const maxPixels = 2048 * 1024

var errNotAStill = errors.New("not a still the floor can show")

// decode reads a game's still, which the site sends and tty1 does not trust: a PNG of no more
// than fetch.MaxPicture bytes, whose size is read from its header and held to maxPixels before
// any of it is decoded.
func decode(data []byte) (*bitmap.Bitmap, error) {
	if len(data) > fetch.MaxPicture {
		return nil, errNotAStill
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width < 1 || cfg.Height < 1 || int64(cfg.Width)*int64(cfg.Height) > maxPixels {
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
	pic.Halved(n).DrawScaled(c, r.x, r.y*2, r.w, px)
	c.ComposeRect(r.x, r.y*2, r.w, px)
}
