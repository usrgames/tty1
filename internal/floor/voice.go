package floor

import (
	"math"

	"glonk.dev/engine"
)

// The green tube and its voices, as the site's BRAND.md gives them.
var (
	glass  = engine.RGB(0x03, 0x0a, 0x05)
	plain  = engine.RGB(0x45, 0xff, 0x86)
	bright = engine.RGB(0xd6, 0xff, 0xe4)
	dim    = engine.RGB(0x2f, 0xd1, 0x6a)
	smear  = engine.Mix(glass, plain, 0.24)
)

// Colours is how the floor's voices reach the terminal.
type Colours int

const (
	// True sends every colour exactly.
	True Colours = iota
	// Palette256 sends each voice as a palette colour picked for it, and a picture's colours as
	// the nearest the palette has.
	Palette256
	// None, for NO_COLOR, draws with the terminal's own colours and plain, bold, faint and reverse,
	// and no pictures.
	None
)

// pal256 is each voice as the palette colour it is sent as, picked by hand: glonk's own rounding
// turns the smear grey.
var pal256 = map[engine.Color]engine.Color{
	glass:  engine.RGB(0x08, 0x08, 0x08), // 232
	plain:  engine.RGB(0x5f, 0xff, 0x87), // 84
	bright: engine.RGB(0xd7, 0xff, 0xd7), // 194
	dim:    engine.RGB(0x00, 0xd7, 0x5f), // 41
	smear:  engine.RGB(0x00, 0x5f, 0x00), // 22
}

var noColourAttr = map[engine.Color]engine.Attr{plain: 0, bright: engine.Bold, dim: engine.Dim, smear: engine.Dim}

// The easing of the floor's motion, over 0 to 1.
func clamp01(x float64) float64      { return min(1, max(0, x)) }
func smoothstep(x float64) float64   { x = clamp01(x); return x * x * (3 - 2*x) }
func easeOutCubic(x float64) float64 { x = clamp01(x); return 1 - math.Pow(1-x, 3) }

// hash is a fixed number from 0 to 1 for a cell, so that a grain is the same every time.
func hash(x, y int) float64 {
	h := uint32(x)*374761393 + uint32(y)*668265263
	h = (h ^ h>>13) * 1274126177
	h ^= h >> 16
	return float64(h%1000) / 1000
}

// tone is v.tone in the floor's colour mode.
func (f *Floor) tone(col engine.Color, h float64) engine.Color { return f.colours.tone(col, h) }

// tone is col at heat h, from the glass (0) to itself (1). In 256 colours it steps through the
// voices, and a picture's colour is off or on.
func (v Colours) tone(col engine.Color, h float64) engine.Color {
	if col.IsDefault() || col == glass {
		return col
	}
	h = clamp01(h)
	if v != Palette256 {
		return engine.Mix(glass, col, h)
	}
	if _, voiced := pal256[col]; !voiced {
		if h < 0.5 {
			return glass
		}
		return col
	}
	switch {
	case h < 0.15:
		return glass
	case h < 0.45:
		return smear
	case h < 0.8 && (col == plain || col == bright):
		return dim
	}
	return col
}

// mixV is v.mixV in the floor's colour mode.
func (f *Floor) mixV(a, b engine.Color, k float64) engine.Color { return f.colours.mixV(a, b, k) }

// mixV mixes two voices, snapped to the nearest voice in 256 colours.
func (v Colours) mixV(a, b engine.Color, k float64) engine.Color {
	m := engine.Mix(a, b, k)
	if v != Palette256 {
		return m
	}
	best, bd := glass, math.MaxFloat64
	r, g, bl := m.RGB()
	for _, c := range []engine.Color{glass, smear, dim, plain, bright} {
		vr, vg, vb := c.RGB()
		d := math.Pow(float64(r)-float64(vr), 2) + math.Pow(float64(g)-float64(vg), 2) + math.Pow(float64(bl)-float64(vb), 2)
		if d < bd {
			best, bd = c, d
		}
	}
	return best
}

// halves returns the colours of a cell's upper and lower half, as a half-block picture draws them.
func halves(c engine.Cell) (top, bot engine.Color) {
	top, bot = c.Foreground, c.Background
	switch c.Character {
	case '▄':
		top, bot = c.Background, c.Foreground
	case '█':
		bot = top
	case ' ', 0:
		top = bot
	}
	if top.IsDefault() {
		top = glass
	}
	if bot.IsDefault() {
		bot = glass
	}
	return top, bot
}

// fromHalves is the cell that shows top over bot.
func fromHalves(top, bot engine.Color) engine.Cell {
	if top == bot {
		return engine.Cell{Character: ' ', Background: top}
	}
	return engine.Cell{Character: '▀', Foreground: top, Background: bot}
}

// isHalf says whether r is drawn by its halves' colours alone.
func isHalf(r rune) bool { return r == '▀' || r == '▄' || r == '█' || r == ' ' || r == 0 }

// warmHalves is a picture's cell at heat h.
func (f *Floor) warmHalves(c engine.Cell, h float64) engine.Cell {
	if h >= 1 {
		return c
	}
	top, bot := halves(c)
	return fromHalves(f.tone(top, h), f.tone(bot, h))
}

// mixCells is the cell k of the way from a to b; in 256 colours it is one or the other.
func (f *Floor) mixCells(a, b engine.Cell, k float64) engine.Cell {
	switch {
	case k > 0.999:
		return b
	case k <= 0:
		return a
	case f.colours != True:
		if k < 0.5 {
			return a
		}
		return b
	case isHalf(a.Character) && isHalf(b.Character):
		at, ab := halves(a)
		bt, bb := halves(b)
		return fromHalves(engine.Mix(at, bt, k), engine.Mix(ab, bb, k))
	}
	aBg := a.Background
	if aBg.IsDefault() {
		aBg = glass
	}
	aFg := a.Foreground
	if isHalf(a.Character) || aFg.IsDefault() {
		aFg = aBg // a blank's ink is its glass
	}
	c := b
	c.Foreground = engine.Mix(aFg, b.Foreground, k)
	c.Background = engine.Mix(aBg, b.Background, k)
	return c
}

// voice is v.voice in the floor's colour mode.
func (f *Floor) voice(fb *engine.FrameBuffer) { f.colours.voice(fb) }

// voice turns a drawn frame into the colour mode's voices: palette colours, or for NO_COLOR the
// terminal's own colours with bold, faint and reverse. Under NO_COLOR a cell of any other colour
// is blank.
func (v Colours) voice(fb *engine.FrameBuffer) {
	if v == True {
		return
	}
	for y := range fb.Height() {
		for x := range fb.Width() {
			c := fb.At(x, y)
			if v == Palette256 {
				if p, ok := pal256[c.Foreground]; ok {
					c.Foreground = p
				}
				if p, ok := pal256[c.Background]; ok {
					c.Background = p
				}
				fb.Set(x, y, c)
				continue
			}
			attr, fgOK := noColourAttr[c.Foreground]
			if c.Foreground == glass {
				attr, fgOK = 0, true
			}
			lit := c.Background == plain || c.Background == bright || c.Background == dim
			bgOK := lit || c.Background == glass || c.Background == smear || c.Background.IsDefault()
			if !fgOK || !bgOK {
				fb.Set(x, y, engine.Cell{Character: ' '})
				continue
			}
			c.Attrs |= attr
			if lit {
				c.Attrs ^= engine.Reverse
			}
			c.Foreground, c.Background = engine.Color{}, engine.Color{}
			fb.Set(x, y, c)
		}
	}
}

// ColoursOf is the colour mode the environment asks for: none where NO_COLOR is set to anything,
// every colour exactly where COLORTERM says the terminal can, and 256 colours otherwise. Every
// console of Windows can, and says so nowhere.
func ColoursOf(goos, noColor, colorTerm string) Colours {
	switch {
	case noColor != "":
		return None
	case goos == "windows" || colorTerm == "truecolor" || colorTerm == "24bit":
		return True
	}
	return Palette256
}
