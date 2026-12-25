package floor

import (
	"math"
	"slices"

	"glonk.dev/engine"
)

// lay is the Wall's grid for a window: every game a screen, the row faced in the middle and the
// rows above and below peeking in.
type lay struct {
	cols, cw, tw, th int  // columns, a column's width, a picture's width and height in cells
	side             bool // one column: the words beside the picture, not under it
	pitch, boxH      int  // rows from one picture to the next; the faced box's height
	x0, span         int  // the grid's first column and its width
	top, bot         int  // the window the wall slides in: rows top to bot-1
	mid              int  // the faced row's first picture row, which stays put
	strip            int  // the faced game's blurb and key, under the window; 0 when beside
	header, foot     int
	words            bool // no pictures: NO_COLOR, or under 80 by 24
}

const (
	mostCols = 3    // more columns than this make pictures too small to read
	sideText = 30   // the words beside a lone column's picture
	peekMin  = 3    // rows of the next and the last row that always show
	peekDark = 0.55 // how far a row a whole step away is mixed toward the glass
)

// at is the row where tile i's picture starts with the wall slid to row fr, and whether any of
// its box is in the window.
func (l lay) at(i int, fr float64) (int, bool) {
	y := l.mid + int(math.Round((float64(i/l.cols)-fr)*float64(l.pitch)))
	return y, y+l.boxH-1 >= l.top && y-1 < l.bot
}

// autoCols is the columns for a width: 1, 2 from 180, 3 from 260.
func autoCols(w int) int {
	switch {
	case w >= 260:
		return 3
	case w >= 180:
		return 2
	}
	return 1
}

// margin is the blank row kept above the header and below the foot, where there is room.
func (f *Floor) margin() int {
	if f.h >= 20 {
		return 1
	}
	return 0
}

// wall lays the floor out for the window and the columns chosen.
func (f *Floor) wall() lay {
	var l lay
	mg := f.margin()
	l.header, l.foot = mg, f.h-1-mg
	l.words = f.colours == None || f.w < 80 || f.h < 24
	cwOf := func(cols int) int { return (f.w - 4 - 4*(cols-1)) / cols }
	cols := autoCols(f.w)
	if l.words {
		cols = 4 // names alone, in columns as ls prints them
		for cols > 1 && cwOf(cols) < 16 {
			cols--
		}
	}
	if f.cols > 0 {
		cols = f.cols
	}
	l.cols, l.cw = cols, cwOf(cols)
	l.side = (cols == 1 || f.page == pgBoards) && !l.words // Boards: each board beside its screen
	l.top = l.header + 2
	if l.side {
		l.bot = l.foot - 1
	} else {
		l.strip = l.foot - 3
		l.bot = l.strip - 1
	}
	v := l.bot - l.top
	thOf := func(tw int) int {
		if l.words {
			return 0
		}
		return (int(math.Round(float64(tw)*672/1320)) + 1) / 2 // the stills' shape, 1320 by 672
	}
	boxOf := func(th int) int {
		if l.side {
			return th + 2
		}
		return th + 4 // the name and the line under it
	}
	tw := l.cw
	if l.side {
		tw = l.cw - 3 - sideText
	}
	for !l.words && tw > 1 && boxOf(thOf(tw))+2*peekMin > v {
		tw-- // a short window takes a smaller picture
	}
	l.tw, l.th, l.boxH = tw, thOf(tw), boxOf(thOf(tw))
	l.pitch = l.boxH - 1
	l.span = cols*l.cw + 4*(cols-1)
	if !l.side {
		l.span = cols*tw + 4*(cols-1)
	}
	l.x0 = (f.w - l.span) / 2
	l.mid = l.top + (v-l.boxH)/2 + 1
	return l
}

// across is a tile's width: its picture in a grid, its picture and words beside it in one column.
func (l lay) across() int {
	if l.side {
		return l.cw
	}
	return l.tw
}

// slideRow is the row the wall is centred on: the cursor's, or on the way to it.
func (f *Floor) slideRow(l lay) float64 {
	to := float64(f.pos(f.view()) / l.cols)
	k := (f.t - f.slideAt) / slideLen
	if k >= 1 || k < 0 {
		return to
	}
	return f.slideFrom + (to-f.slideFrom)*easeOutCubic(k)
}

// dark mixes a colour toward the glass for a row k rows from the one faced.
func (f *Floor) dark(c engine.Color, k float64) engine.Color {
	if k <= 0 {
		return c
	}
	if f.colours == Palette256 {
		if k < 0.5 {
			return c
		}
		switch c {
		case dim:
			return smear
		case smear:
			return glass
		}
		return c
	}
	return engine.Mix(c, glass, peekDark*k)
}

// luma is how bright a colour looks.
func luma(c engine.Color) float64 {
	r, g, b := c.RGB()
	return 0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b)
}

// look is an unfaced tile's green: brighter for a game started today.
func (f *Floor) look(c engine.Color, t tileGeo) engine.Color {
	if f.colours == Palette256 {
		hi := luma(c) > t.mean
		switch {
		case t.lit && hi:
			return dim
		case t.lit, hi:
			return smear
		}
		return glass
	}
	s, p := 0.35, 0.12
	if t.lit {
		s, p = 0.70, 0.25
	}
	return engine.Mix(engine.Shade(c, s), plain, p)
}

// greenCell is a picture's cell on an unfaced tile, in the floor's green.
func (f *Floor) greenCell(c engine.Cell, t tileGeo) engine.Cell {
	top, bot := halves(c)
	return fromHalves(f.dark(f.look(top, t), t.far), f.dark(f.look(bot, t), t.far))
}

// drawWall draws the header, the page's tiles, the box on the one faced and the foot.
func (f *Floor) drawWall(fb *engine.FrameBuffer) {
	l := f.wall()
	fr := f.slideRow(l)
	f.drawn, f.showing = f.drawn[:0], f.showing[:0]
	fw, fh := f.fineSize()
	v := f.view()
	for p, i := range v {
		g := &f.tiles[i]
		row := p / l.cols
		y, in := l.at(p, fr)
		if !in {
			continue // nothing of it in the window
		}
		f.drawn = append(f.drawn, i)
		f.showing = append(f.showing, i)
		x := l.x0 + (p%l.cols)*(l.across()+4)
		r := rect{x, y, l.tw, l.th}
		far := clamp01(math.Abs(float64(row) - fr))
		if f.page == pgBoards {
			f.boardWords(fb, l, r, i, far)
		} else {
			f.tileWords(fb, l, r, i, far)
		}
		if l.words || g.pic == nil || f.stage < stPicture {
			continue
		}
		// Only the part in the window is the floor's to move.
		y0, y1 := max(r.y, l.top), min(r.y+r.h, l.bot)
		// Before the cursor, the faced picture is in the floor's green as the others are.
		t := tileGeo{r: rect{r.x, y0, r.w, max(0, y1-y0)}, tile: i, lit: f.lit[g.Name], own: i == f.sel && f.stage == stWhole, far: far}
		// The opening is in blocks to its end: it mixes the cells of the frames it is made of.
		if f.phase == phFloor && g.fine.fits(g.pic, fw, fh) {
			t.fine = true
			f.drawFine(fb, g.fine, r, t)
			f.g.tiles = append(f.g.tiles, t)
			continue
		}
		drawPicture(fb, g.pic, r)
		var sum float64
		for y := y0; y < y1; y++ {
			for x := r.x; x < r.x+r.w; x++ {
				top, bot := halves(fb.At(x, y))
				sum += luma(top) + luma(bot)
			}
		}
		t.mean = sum / float64(max(1, 2*r.w*(y1-y0)))
		if !t.own {
			for y := y0; y < y1; y++ {
				for x := r.x; x < r.x+r.w; x++ {
					fb.Set(x, y, f.greenCell(fb.At(x, y), t))
				}
			}
		}
		f.g.tiles = append(f.g.tiles, t)
	}
	for y := range f.h {
		if y < l.top || y >= l.bot {
			fb.FillRect(0, y, f.w, 1, cell(glass))
		}
	}
	f.drawHeader(fb, 1, f.w-2, l.header)
	drawKeys(fb, 1, l.foot, f.foot(l))
	if len(v) == 0 {
		return
	}

	// The box stays in the middle; the wall slides through it. It is the cursor, so it is drawn
	// only with the floor whole.
	box := rect{l.x0 + (f.pos(v)%l.cols)*(l.across()+4) - 1, l.mid - 1, l.across() + 2, l.boxH}
	if f.stage == stWhole {
		f.drawBox(fb, box, plain)
		f.g.box = box
		if f.page == pgBoards && l.th < 14 {
			say(fb, box.x+2, box.y, " "+f.tiles[f.sel].Name+"(6) ", plain) // no room inside
		}
	}
	if l.side {
		return
	}
	g := f.tiles[f.sel]
	lines := 2
	if f.w >= 120 {
		lines = 1
	}
	for i, line := range wrap(g.Blurb, l.span-16) {
		if i < lines {
			say(fb, l.x0, l.strip+i, line, dim)
		}
	}
	end := l.x0 + l.span // the strip lines up with the grid
	f.drawChip(fb, end-len(chipWord)-1-len(playWord), l.strip)
	if g.yours != "" && f.signedIn {
		y := "yours " + g.yours
		say(fb, end-len(y), l.strip+1, y, f.tone(dim, f.warm(g.dayAt)))
	}
}

// tileWords are a tile's words: under its picture in a grid, beside it in one column, where the
// faced one also carries its blurb, the key and the player's own score. A row away from the
// faced one is darkened.
func (f *Floor) tileWords(fb *engine.FrameBuffer, l lay, r rect, i int, far float64) {
	g := f.tiles[i]
	in := func(y int) bool { return y >= l.top && y < l.bot }
	sayIn := func(x, y int, s string, c engine.Color) {
		if in(y) {
			say(fb, x, y, s, f.dark(c, far))
		}
	}
	x, y, w := r.x, r.y+r.h, r.w
	if l.side {
		x, y, w = r.x+r.w+3, r.y, l.span-r.w-3
	}
	name := dim
	if f.lit[g.Name] {
		name = plain
	}
	label := g.Name + "(6)"
	if slices.Contains(f.fav, g.Name) {
		// shortcut: the stamps draw over the * of a name of 10 letters or more, and no row's name
		// is that long; when one is, make the column wider or move the stamps.
		label += "*" // one cell, so that a name of nine letters and its stamps fill a column of 16
	}
	sayIn(x, y, label, name)
	// A guest's wall shows no scores or stamps: they are a signed-in player's day, and forgotten
	// with the player.
	day := f.warm(g.dayAt)
	if marks := f.stamps.Marks(g.Name); marks != "" && in(y) && far < 0.5 {
		stampsAt(fb, x+w-3, y, marks, f.tone(plain, day), f.tone(dim, day))
	}
	sayIn(x, y+1, g.Players, dim)
	if f.signedIn && g.best != "" {
		b := "best " + g.best
		sayIn(x+w-len(b), y+1, b, f.tone(dim, day))
	}
	if !l.side {
		return
	}
	for j, line := range wrap(g.Blurb, w) {
		if 3+j < r.h-2 {
			sayIn(x, y+3+j, line, dim)
		}
	}
	if i == f.sel && far < 0.5 && in(y+r.h-1) {
		f.drawChip(fb, x, y+r.h-1)
		if g.yours != "" && f.signedIn {
			yy := "yours " + g.yours
			say(fb, x+w-len(yy), y+r.h-1, yy, f.tone(dim, day))
		}
	}
}

// drawBox draws the box's line around b.
func (f *Floor) drawBox(fb *engine.FrameBuffer, b rect, col engine.Color) {
	set := func(x, y int, r rune) { fb.Set(x, y, engine.Cell{Character: r, Foreground: col, Background: glass}) }
	for x := b.x + 1; x < b.x+b.w-1; x++ {
		set(x, b.y, '─')
		set(x, b.y+b.h-1, '─')
	}
	for y := b.y + 1; y < b.y+b.h-1; y++ {
		set(b.x, y, '│')
		set(b.x+b.w-1, y, '│')
	}
	set(b.x, b.y, '┌')
	set(b.x+b.w-1, b.y, '┐')
	set(b.x, b.y+b.h-1, '└')
	set(b.x+b.w-1, b.y+b.h-1, '┘')
}

// woken is how far cell (x, y) of the faced tile has woken from its green.
func (f *Floor) woken(x, y int) float64 {
	wake := restFor
	if f.slideAt == f.moveAt {
		wake = slideLen // a move that slid wakes once it lands
	}
	return smoothstep((f.t - f.moveAt - wake - wakeGrain*hash(x, y)) / wakeLen)
}

// warmed is how far cell (x, y) of a tile's still that arrived late has warmed in.
func (f *Floor) warmed(t tileGeo, x, y int) float64 {
	at := f.tiles[t.tile].picAt
	if at < 0 {
		return 1
	}
	return smoothstep((f.t - at - arriveGrain*hash(x, y)) / arriveLen)
}

// animate is the Wall's motion at rest: the box lands bright and cools, the faced tile wakes from
// its green once the cursor rests, and a still that arrives late warms in.
func (f *Floor) animate(fb *engine.FrameBuffer) {
	for _, t := range f.g.tiles {
		if t.fine {
			continue // drawn with its motion
		}
		for y := t.r.y; y < t.r.y+t.r.h; y++ {
			for x := t.r.x; x < t.r.x+t.r.w; x++ {
				c := fb.At(x, y)
				if k := f.woken(x, y); t.own && k < 1 {
					c = f.mixCells(f.greenCell(c, t), c, k)
				}
				fb.Set(x, y, f.warmHalves(c, f.warmed(t, x, y)))
			}
		}
	}
	if e := f.t - f.moveAt; e < landCool && f.g.box.w > 0 {
		f.drawBox(fb, f.g.box, f.mixV(plain, bright, 1-e/landCool))
	}
}

// warm is how far an answer that arrived at at has warmed in: 0 before it, 1 once it has.
func (f *Floor) warm(at float64) float64 {
	if at < 0 || f.colours == None {
		return 1
	}
	return smoothstep((f.t - at) / numWarm)
}
