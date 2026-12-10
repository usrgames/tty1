package floor

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"glonk.dev/engine"
)

var update = flag.Bool("update", false, "write the intro's frames in testdata")

// t0 is the wall clock when an intro's floor first draws.
var t0 = time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC)

// itrip is the floor opening in a form, on a wall clock the test sets. Its frames pass no time
// of the floor's own, so that what the floor animates holds still and a frame is the same each
// time it is drawn.
type itrip struct {
	*trip
	h  *house
	at time.Time
}

// opened opens the floor in a form at a size, with three games listed and their pictures home,
// and runs it on a stopped clock until all of that has come in: the title's first frame.
func opened(t *testing.T, form Form, w, ht int, c Colours) *itrip {
	t.Helper()
	h := aDay()
	h.pictures = map[string][]byte{}
	for _, r := range h.list {
		h.pictures[r.Name] = still(t, 132, 68)
	}
	it := &itrip{h: h, at: t0}
	f := New(h, Config{Dir: t.TempDir(), Now: func() time.Time { return day9 }, Colours: c, Intro: form, Version: "v0.10.0",
		Clock: func() time.Time { return it.at }})
	t.Cleanup(f.Close)
	fb, err := engine.NewFrameBuffer(w, ht)
	if err != nil {
		t.Fatal(err)
	}
	f.Resize(w, ht)
	it.trip = &trip{t: t, f: f, kb: engine.NewKeyboard(), fb: fb}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		it.frame()
		if len(f.tiles) == 3 && !f.noList && it.pictured() && h.count("profile") > 0 && h.count("scores") >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("waited 5 s for the floor's games and pictures (asked %v, tiles %d, pictured %v), and it showed\n%s", h.asked, len(f.tiles), it.pictured(), fb.String())
		}
	}
	for range 30 {
		time.Sleep(time.Millisecond)
		it.frame() // what was asked with them answers
	}
	f.t = 100 // what came in has warmed in, and the floor's own motion holds here
	return it
}

// frame runs one frame of the floor that passes no time of its own, at the wall clock set.
func (it *itrip) frame() error {
	err := it.f.Update(0, it.kb.Input())
	it.kb.EndFrame()
	it.fb.Clear()
	it.f.Draw(it.fb)
	return err
}

// press presses a key for a frame, and lets it go.
func (it *itrip) press(k engine.Key) error {
	it.kb.Press(k)
	err := it.frame()
	it.kb.Release(k)
	return err
}

// after sets the wall clock to s seconds after t0 and runs a frame.
func (it *itrip) after(s float64) error {
	it.at = t0.Add(seconds(s))
	return it.frame()
}

// pictured says whether every picture the wall shows has come in.
func (it *itrip) pictured() bool {
	f := it.f
	l := f.wall()
	if l.words {
		return true
	}
	fr := f.slideRow(l)
	for p, i := range f.view() {
		if _, shown := l.at(p, fr); shown && f.tiles[i].pic == nil {
			return false
		}
	}
	return true
}

// drawn is the frame at s seconds after t0, drawn and voiced as Run would, without an Update.
func (it *itrip) drawn(s float64) *engine.FrameBuffer {
	it.at = t0.Add(seconds(s))
	fb, _ := engine.NewFrameBuffer(it.f.w, it.f.h)
	it.f.Draw(fb)
	return fb
}

// whole is the floor's own frame at its last stage, voiced: what the floor shows once it is up.
func (it *itrip) whole() *engine.FrameBuffer {
	fb, _ := engine.NewFrameBuffer(it.f.w, it.f.h)
	it.f.drawFloor(fb, stWhole)
	it.f.voice(fb)
	return fb
}

// voiceOf is one letter for a colour: its voice, or ~ for another.
func voiceOf(c engine.Color) byte {
	switch c {
	case glass:
		return 'g'
	case plain:
		return 'p'
	case bright:
		return 'b'
	case dim:
		return 'd'
	case smear:
		return 's'
	case ghost:
		return 'h'
	}
	if c.IsDefault() {
		return '-'
	}
	return '~'
}

// voices is a frame's voice map, one letter a cell: a blank on the glass is a dot, a cell on
// anything but the glass is its background's voice in capitals (# for another), and any other
// cell its foreground's voice. Under NO_COLOR a cell is its attribute: R reversed, b bold, d
// faint, - none.
func voices(fb *engine.FrameBuffer) string {
	var rows []string
	for y := range fb.Height() {
		var b strings.Builder
		for x := range fb.Width() {
			c := fb.At(x, y)
			switch v := voiceOf(c.Background); {
			case v == '-' && c.Foreground.IsDefault() && c.Attrs&engine.Reverse != 0:
				b.WriteByte('R')
			case v == '-' && (c.Character == ' ' || c.Character == 0):
				b.WriteByte('.')
			case v == '-' && c.Foreground.IsDefault() && c.Attrs&engine.Bold != 0:
				b.WriteByte('b')
			case v == '-' && c.Foreground.IsDefault() && c.Attrs&engine.Dim != 0:
				b.WriteByte('d')
			case v != 'g' && v != '-' && v == '~':
				b.WriteByte('#')
			case v != 'g' && v != '-':
				b.WriteByte(v - 'a' + 'A')
			case c.Character == ' ' || c.Character == 0:
				b.WriteByte('.')
			default:
				b.WriteByte(voiceOf(c.Foreground))
			}
		}
		rows = append(rows, strings.TrimRight(b.String(), "."))
	}
	return strings.Join(rows, "\n")
}

// picture is a frame's characters with its voice map under them.
func picture(fb *engine.FrameBuffer) string { return fb.String() + "\n\n" + voices(fb) }

// The title, Develop, the short and still reveals and a game's card, at fixed times and three
// sizes, cell by cell and voice by voice, as testdata holds them (-update writes them).
func TestTheIntrosFramesAtFixedTimes(t *testing.T) {
	var title, develop, short, stillF, card strings.Builder
	sizes := [][2]int{{80, 24}, {120, 40}, {60, 16}}
	for _, size := range sizes {
		w, h := size[0], size[1]
		times := []float64{0.10, tDone}
		if w == 80 {
			times = []float64{0, 0.10, 0.40, 0.70, 0.80}
		}
		it := opened(t, Full, w, h, True)
		for _, e := range times {
			fmt.Fprintf(&title, "full title at %dx%d, %.2f s\n%s\n\n", w, h, e, picture(it.drawn(e)))
		}
		it.after(2)
		it.press(engine.KeyEnter)
		times = []float64{0.62}
		if w == 80 {
			times = []float64{0, 0.18, 0.42, 0.62, 1.05, 1.25}
		}
		for _, e := range times {
			fmt.Fprintf(&develop, "Develop at %dx%d, %.2f s\n%s\n\n", w, h, e, picture(it.drawn(2+e)))
		}

		it = opened(t, Short, w, h, True)
		it.press(engine.KeyEnter)
		fmt.Fprintf(&short, "short at %dx%d, 0.15 s\n%s\n\n", w, h, picture(it.drawn(0.15)))

		it = opened(t, Still, w, h, True)
		fmt.Fprintf(&stillF, "still title at %dx%d\n%s\n\n", w, h, picture(it.drawn(0)))
		it.press(engine.KeyEnter)
		for _, e := range []float64{0, stillVoiced, stillPicture} {
			fmt.Fprintf(&stillF, "still at %dx%d, %.2f s\n%s\n\n", w, h, e, picture(it.drawn(e)))
		}

		it = opened(t, Off, w, h, True)
		it.press(engine.KeyEnter)
		it.frame() // the card's first frame starts its clock
		for _, e := range []float64{0, 0.08, cardWrite} {
			fmt.Fprintf(&card, "breakshot's card at %dx%d, %.2f s\n%s\n\n", w, h, e, picture(it.drawn(e)))
		}
	}
	// The card warms in under the full form, which the floor's own card shows; under off it is
	// whole at once, as above.
	it := opened(t, Full, 80, 24, True)
	it.press(engine.KeyEnter)
	it.after(5)
	it.press(engine.KeyEnter)
	it.frame()
	for _, e := range []float64{0, 0.08, cardWrite} {
		fmt.Fprintf(&card, "breakshot's card, full, at 80x24, %.2f s\n%s\n\n", e, picture(it.drawn(5+e)))
	}

	for name, got := range map[string]*strings.Builder{"title": &title, "develop": &develop, "short": &short, "still": &stillF, "card": &card} {
		file := filepath.Join("testdata", "intro-"+name+".txt")
		if *update {
			if err := os.MkdirAll("testdata", 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(got.String()), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if got.String() != string(want) {
			t.Errorf("%s's frames differ from %s; run go test -update and read the diff", name, file)
		}
	}
}

// standIn is a floor the intro is drawn over in place of tty1's own, so that what the intro holds
// does not depend on where the floor puts things.
type standIn func(fb *engine.FrameBuffer, stage int)

// listingFloor is a listing with a picture in a box beside it, and a row's mark for the cursor.
func listingFloor(fb *engine.FrameBuffer, stage int) {
	w, h := fb.Width(), fb.Height()
	fb.FillRect(0, 0, w, h, cell(glass))
	say(fb, 1, 1, "#!/usr/games", plain)
	say(fb, w-12, 1, "wed 9 dec", dim)
	for i, name := range []string{"barrage(6)", "breakshot(6)", "putt(6)", "rustwake(6)"} {
		say(fb, 3, 4+i, name, plain)
		say(fb, 18, 4+i, "2p net", dim)
		say(fb, 27, 4+i, "best 7", bright)
	}
	say(fb, 1, h-2, "8 games. You have played 3 today.", dim)
	bx := w / 2
	for x := bx; x < w-1; x++ {
		say(fb, x, 3, "─", plain)
		say(fb, x, 10, "─", plain)
	}
	if stage >= stPicture {
		for y := 4; y < 10; y++ {
			for x := bx; x < w-1; x++ {
				fb.Set(x, y, engine.Cell{Character: '▀', Foreground: engine.RGB(uint8(4*x), 40, 90), Background: engine.RGB(90, uint8(9*y), 40)})
			}
		}
	}
	if stage == stWhole {
		say(fb, 1, 4, ">", plain)
		for x := 3; x < 13; x++ {
			c := fb.At(x, 4)
			c.Foreground, c.Background = glass, plain
			fb.Set(x, 4, c)
		}
	}
	if stage == stDim {
		dimAll(fb)
	}
}

// twoPictures has two pictures and a box around one of them for the cursor.
func twoPictures(fb *engine.FrameBuffer, stage int) {
	w, h := fb.Width(), fb.Height()
	fb.FillRect(0, 0, w, h, cell(glass))
	say(fb, 1, 0, "#!/usr/games", plain)
	pw := (w - 6) / 2
	for i, name := range []string{"fuse(6)", "silt(6)"} {
		x := 2 + i*(pw+2)
		say(fb, x, h-4, name, bright)
		say(fb, x, h-3, "best 4", dim)
		if stage >= stPicture {
			for y := 3; y < h-6; y++ {
				for dx := range pw {
					fb.Set(x+dx, y, engine.Cell{Character: '▀', Foreground: engine.RGB(uint8(30*i+dx), 120, 60), Background: engine.RGB(60, uint8(4*y), 200)})
				}
			}
		}
		if stage == stWhole && i == 0 {
			for dx := -1; dx <= pw; dx++ {
				say(fb, x+dx, 2, "─", plain)
				say(fb, x+dx, h-6, "─", plain)
			}
		}
	}
	say(fb, 1, h-1, "Enter play", dim)
	if stage == stDim {
		dimAll(fb)
	}
}

// developOver is Develop over a stand-in at a size: the floor whose title and voices it draws.
func developOver(t *testing.T, w, h int, c Colours) *Floor {
	t.Helper()
	f := New(&house{}, Config{Dir: t.TempDir(), Now: func() time.Time { return day9 }, Colours: c, Intro: Full})
	t.Cleanup(f.Close)
	f.Resize(w, h)
	return f
}

// stages draws a stand-in at each stage the intro reads.
func stages(s standIn, w, h int) (v, p, wh *engine.FrameBuffer) {
	v, _ = engine.NewFrameBuffer(w, h)
	p, _ = engine.NewFrameBuffer(w, h)
	wh, _ = engine.NewFrameBuffer(w, h)
	s(v, stVoiced)
	s(p, stPicture)
	s(wh, stWhole)
	return v, p, wh
}

// Over every 1/60 s of Develop, at three sizes and over tty1's floor and both stand-ins, each
// cell is the title's, the floor's or the glass, and no floor cell shows before the title's cell
// there has gone.
func TestEachCellOfDevelopIsOneLayers(t *testing.T) {
	blank := cell(glass)
	for _, size := range [][2]int{{80, 24}, {120, 40}, {60, 16}} {
		w, h := size[0], size[1]
		it := opened(t, Full, w, h, True)
		floors := map[string]standIn{"a listing": listingFloor, "two pictures": twoPictures, "tty1's": it.f.drawFloor}
		for name, s := range floors {
			f := it.f
			if name != "tty1's" {
				f = developOver(t, w, h, True)
			}
			_, p, wh := stages(s, w, h)
			fb, _ := engine.NewFrameBuffer(w, h)
			for n := 0; float64(n)/60 <= dEnd; n++ {
				e := float64(n) / 60
				f.develop(fb, e, s)
				title := f.layers[0]
				for y := range h {
					for x := range w {
						out, tc := fb.At(x, y), title.At(x, y)
						titled := tc != blank
						gone := e >= dOutAt+dOut*hash(x, y)
						switch {
						case out == blank:
						case titled && out == tc && !gone:
						case out.Character == p.At(x, y).Character || out.Character == wh.At(x, y).Character:
							if titled && !gone {
								t.Fatalf("%s at %dx%d, %.3f s: a floor cell at %d,%d before its title cell went: %+v", name, w, h, e, x, y, out)
							}
						default:
							t.Fatalf("%s at %dx%d, %.3f s: the cell at %d,%d is no layer's: %+v (title %+v)", name, w, h, e, x, y, out, tc)
						}
					}
				}
			}
		}
	}
}

// On both stand-ins and tty1's floor every dim word starts before any picture cell, and the
// cursor's cells take their look only from 1.20.
func TestDevelopBringsTheQuietWordsFirstAndTheCursorLast(t *testing.T) {
	it := opened(t, Full, 80, 24, True)
	for name, s := range map[string]standIn{"a listing": listingFloor, "two pictures": twoPictures, "tty1's": it.f.drawFloor} {
		f := it.f
		if name != "tty1's" {
			f = developOver(t, 80, 24, True)
		}
		v, p, wh := stages(s, 80, 24)
		fb, _ := engine.NewFrameBuffer(80, 24)
		first := map[pt]float64{} // when each cell first shows something of the floor's
		cursor := 0
		for n := 0; float64(n)/60 <= dEnd; n++ {
			e := float64(n) / 60
			f.develop(fb, e, s)
			for y := range 24 {
				for x := range 80 {
					out, pc, wc := fb.At(x, y), p.At(x, y), wh.At(x, y)
					if pc != wc && e < dCursorAt && out == wc {
						t.Fatalf("%s: the cursor's cell at %d,%d has its look at %.3f s", name, x, y, e)
					}
					shows := out != f.layers[0].At(x, y) && (out.Foreground != glass && out.Character != ' ' || out.Background != glass)
					if _, ok := first[pt{x, y}]; shows && !ok {
						first[pt{x, y}] = e
					}
				}
			}
		}
		lastDim, firstPicture := -1.0, 99.0
		for y := range 24 {
			for x := range 80 {
				vc, pc, wc := v.At(x, y), p.At(x, y), wh.At(x, y)
				at, ok := first[pt{x, y}]
				switch {
				case pc != wc:
					cursor++
				case !ok:
				case vc != pc:
					firstPicture = min(firstPicture, at)
				case pc.Foreground == dim && pc.Character != ' ':
					lastDim = max(lastDim, at)
				}
			}
		}
		if lastDim < 0 || firstPicture == 99 || cursor == 0 {
			t.Fatalf("%s: wanted dim words, pictures and a cursor, got %v %v %d", name, lastDim, firstPicture, cursor)
		}
		if lastDim >= firstPicture {
			t.Errorf("%s: a dim word starts at %.3f s, after the first picture cell at %.3f s", name, lastDim, firstPicture)
		}
		f.develop(fb, dCursorAt+dCursor, s)
		for y := range 24 {
			for x := range 80 {
				if pc, wc := p.At(x, y), wh.At(x, y); pc != wc && fb.At(x, y) != wc {
					t.Fatalf("%s: the cursor's cell at %d,%d has not its look at %.2f s", name, x, y, dCursorAt+dCursor)
				}
			}
		}
	}
}

// The last frame of each reveal is the floor's own whole frame, cells and voices, the next frame
// is the floor's, and it is what the floor shows with the intro off; in every colour mode.
func TestEachRevealEndsOnTheFloor(t *testing.T) {
	for _, c := range []Colours{True, Palette256, None} {
		off := opened(t, Off, 80, 24, c)
		want := picture(off.drawn(0))
		for _, form := range []Form{Full, Short, Still} {
			if c == None && form != Still {
				continue // NO_COLOR opens still
			}
			it := opened(t, form, 80, 24, c)
			it.press(engine.KeyEnter)
			if got := picture(it.drawn(revealEnd(form))); got != want {
				t.Errorf("colours %d, form %d: the reveal's last frame\n%s\nis not the floor's\n%s", c, form, got, want)
			}
			if picture(it.whole()) != want {
				t.Errorf("colours %d, form %d: the floor's own frame is not off's", c, form)
			}
			it.after(revealEnd(form))
			if it.f.phase != phFloor || picture(it.fb) != want {
				t.Errorf("colours %d, form %d: wanted the floor in the frame after the reveal, got phase %d\n%s", c, form, it.f.phase, picture(it.fb))
			}
		}
	}
}

// The still form's title is one frame, and after Enter there are exactly four frames: dim,
// voiced, with the pictures, and whole; three under NO_COLOR, which draws no pictures.
func TestStillMovesInWholeSteps(t *testing.T) {
	for _, c := range []Colours{True, None} {
		it := opened(t, Still, 80, 24, c)
		seen := map[string]bool{}
		for n := range 300 {
			seen[picture(it.drawn(float64(n)/60))] = true
		}
		if len(seen) != 1 {
			t.Errorf("colours %d: wanted the still title to be one frame over 5 s, got %d", c, len(seen))
		}
		it.after(5)
		it.press(engine.KeyEnter)
		seen = map[string]bool{}
		for n := 0; float64(n)/60 <= stillEnd+0.2; n++ {
			seen[picture(it.drawn(5+float64(n)/60))] = true
		}
		want := 4
		if c == None {
			want = 3 // no pictures without colour, so the third step draws as the second
		}
		if len(seen) != want {
			t.Errorf("colours %d: wanted %d frames after Enter, got %d", c, want, len(seen))
		}
	}
}

// The key blinks four times from the rest, reversed then its word on the glass, 1.10 s each,
// then holds reversed; another key starts the four again; it never blinks still or uncoloured.
func TestTheKeyBlinksFourTimesThenHolds(t *testing.T) {
	lit := func(it *itrip, s float64) bool {
		c := it.drawn(s).At(40, 18) // the E of the key at 80 by 24
		return c.Character == 'E' && c.Background != glass && !c.Background.IsDefault() || c.Attrs&engine.Reverse != 0
	}
	it := opened(t, Full, 80, 24, True)
	for _, c := range []struct {
		s    float64
		want bool
	}{
		{tDone + 0.1, true}, {tDone + 0.6, false}, {tDone + 1.2, true}, {tDone + 1.7, false},
		{tDone + 3*1.1 + 0.6, false}, {tDone + 4*1.1 + 0.1, true}, {tDone + 4*1.1 + 0.6, true}, {60, true},
	} {
		if got := lit(it, c.s); got != c.want {
			t.Errorf("at %.2f s the key is reversed %v, want %v", c.s, got, c.want)
		}
	}
	it.after(60)
	it.press(engine.KeyDown)
	if !lit(it, 60.1) || lit(it, 60.6) {
		t.Error("wanted the blinks started again by Down")
	}
	if it.f.phase != phTitle {
		t.Errorf("Down opened the floor: phase %d", it.f.phase)
	}
	for _, c := range []struct {
		form Form
		c    Colours
	}{{Still, True}, {Still, None}, {Short, None}} {
		it := opened(t, c.form, 80, 24, c.c)
		for n := range 400 {
			if !lit(it, float64(n)/60) {
				t.Fatalf("form %d, colours %d: the key was not reversed at %.2f s", c.form, c.c, float64(n)/60)
			}
		}
	}
}

// In 256 colours every cell at the title's rest, in Develop at 0.62 and at the end is in the
// palette's voices or the pictures' own colours; under NO_COLOR every cell is the terminal's own.
func TestTheIntroSendsOnlyTheModesColours(t *testing.T) {
	it := opened(t, Full, 80, 24, Palette256)
	allowed := map[engine.Color]bool{{}: true}
	for _, p := range pal256 {
		allowed[p] = true
	}
	whole := it.whole()
	for y := range 24 {
		for x := range 80 {
			allowed[whole.At(x, y).Foreground], allowed[whole.At(x, y).Background] = true, true
		}
	}
	check := func(what string, fb *engine.FrameBuffer) {
		for y := range fb.Height() {
			for x := range fb.Width() {
				if c := fb.At(x, y); !allowed[c.Foreground] || !allowed[c.Background] {
					t.Fatalf("256 colours, %s: the cell at %d,%d is no voice's: %+v", what, x, y, c)
				}
			}
		}
	}
	check("the title at rest", it.drawn(tDone))
	for n := range 48 {
		check("the rise", it.drawn(float64(n)/60))
	}
	it.after(2)
	it.press(engine.KeyEnter)
	for n := 0; float64(n)/60 <= dEnd; n++ {
		check(fmt.Sprintf("Develop at %.2f s", float64(n)/60), it.drawn(2+float64(n)/60))
	}

	it = opened(t, Still, 80, 24, None)
	frames := []*engine.FrameBuffer{it.drawn(0)}
	it.press(engine.KeyEnter)
	for _, e := range []float64{0, stillVoiced, stillPicture, stillEnd} {
		frames = append(frames, it.drawn(e))
	}
	for i, fb := range frames {
		for y := range 24 {
			for x := range 80 {
				if c := fb.At(x, y); !c.Foreground.IsDefault() || !c.Background.IsDefault() {
					t.Fatalf("NO_COLOR, frame %d: a colour at %d,%d: %+v", i, x, y, c)
				}
			}
		}
	}
}

// The reveal is drawn by the wall clock: a clock that jumps from 0 to 0.9 s shows Develop at
// 0.9 s, not a frame stretched out of an earlier one.
func TestDevelopIsDrawnByTheWallClock(t *testing.T) {
	it := opened(t, Full, 80, 24, True)
	it.after(2)
	it.press(engine.KeyEnter)
	it.after(2.9)
	want, _ := engine.NewFrameBuffer(80, 24)
	it.f.develop(want, 0.9, it.f.drawFloor)
	if it.f.phase != phReveal || picture(it.fb) != picture(want) {
		t.Errorf("wanted Develop at 0.9 s after the clock jumped, got\n%s", picture(it.fb))
	}
}

// The title's keys and the reveal's: Enter and Space open the floor, mid-rise too; Q and Esc
// leave; Down finishes the rise; a key in Develop gives the floor and is used up, and in the short
// and still reveals it acts on the floor; a resize ends the reveal and finishes the rise.
func TestTheIntrosKeys(t *testing.T) {
	for _, k := range []engine.Key{engine.KeyEnter, ' '} {
		it := opened(t, Full, 80, 24, True)
		it.after(0.2)
		if err := it.press(k); err != nil || it.f.phase != phReveal {
			t.Errorf("%v mid-rise: wanted the reveal at once, got phase %d, %v", k, it.f.phase, err)
		}
	}
	for _, k := range []engine.Key{'q', 'Q', engine.KeyEscape} {
		it := opened(t, Full, 80, 24, True)
		if err := it.press(k); !errors.Is(err, engine.ErrQuit) {
			t.Errorf("%v on the title: wanted tty1 to end, got %v", k, err)
		}
	}
	it := opened(t, Full, 80, 24, True)
	it.after(0.2)
	it.press(engine.KeyDown)
	if it.f.phase != phTitle || picture(it.drawn(0.2)) != picture(it.drawn(5)) {
		t.Errorf("Down mid-rise: wanted the title at rest, got phase %d\n%s", it.f.phase, picture(it.drawn(0.2)))
	}

	it = opened(t, Full, 80, 24, True)
	it.press(engine.KeyEnter)
	it.after(0.5)
	if err := it.press(engine.KeyEnter); err != nil || it.f.phase != phFloor || it.f.Play() != "" || it.f.starting != nil {
		t.Errorf("Enter in Develop: wanted the floor and no game, got phase %d, %q, %v", it.f.phase, it.f.Play(), err)
	}
	for _, form := range []Form{Short, Still} {
		it := opened(t, form, 80, 24, True)
		it.press(engine.KeyEnter)
		it.after(0.1)
		if it.press(engine.KeyRight); it.f.phase != phFloor || it.f.sel != 1 {
			t.Errorf("form %d, Right at 0.1 s: wanted the floor with the cursor moved, got phase %d at %d", form, it.f.phase, it.f.sel)
		}
	}

	it = opened(t, Full, 80, 24, True)
	it.after(0.2)
	it.f.Resize(100, 30)
	if it.fb, _ = engine.NewFrameBuffer(100, 30); it.f.phase != phTitle || picture(it.drawn(0.2)) != picture(it.drawn(5)) {
		t.Errorf("a resize mid-rise: wanted the title at rest, got\n%s", picture(it.drawn(0.2)))
	}
	it.press(engine.KeyEnter)
	it.f.Resize(80, 24)
	if it.f.phase != phFloor {
		t.Errorf("a resize in Develop: wanted the floor, got phase %d", it.f.phase)
	}
	it = opened(t, Full, 80, 24, True)
	it.f.Resize(59, 16)
	it.f.Resize(80, 24)
	if it.f.phase != phFloor {
		t.Errorf("the title under 60 by 16 gives way to the floor for good, got phase %d", it.f.phase)
	}
}

// The floor comes back from a game whole, in its first frame, with no title.
func TestTheFloorComesBackFromAGameWhole(t *testing.T) {
	it := opened(t, Full, 80, 24, True)
	it.press(engine.KeyEnter)
	it.after(5)
	it.press(engine.KeyEnter)
	it.after(5.1) // the card's first frame
	for n := 0; n < 1000 && it.f.Play() == ""; n++ {
		time.Sleep(time.Millisecond)
		it.after(6) // past the card's least, once the token has answered
	}
	if it.f.Play() != "breakshot" {
		t.Fatalf("wanted breakshot started, got %q", it.f.Play())
	}
	it.f.Back("breakshot", nil)
	it.after(7)
	if it.f.phase != phFloor || picture(it.fb) != picture(it.whole()) {
		t.Errorf("wanted the floor whole in the first frame back, got phase %d\n%s", it.f.phase, picture(it.fb))
	}
}
