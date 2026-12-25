package floor

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"glonk.dev/bitmap"
	"glonk.dev/engine"

	"usr.games/tty1/internal/shelf"
)

// hand is a floor of nine games run by hand, a 60th of a second a frame. The calls go out between
// its frames, and all are back before the next one, so that a run is the same each time.
type hand struct {
	*Floor
	test  *testing.T
	kb    *engine.Keyboard
	now   time.Time
	frame int
	keys  map[int]engine.Key // pressed at a frame, for a Run
	seen  map[int]bool       // the phases drawn
	stuck bool               // no call goes out between the frames either
}

// byHand opens a floor for pictures of a detail, or 0 for none. paint gives game i's still; nil is
// one that has all colours in it, and no two pixels beside each other alike.
func byHand(t *testing.T, form Form, w, h, detail int, paint func(i, x, y int) color.RGBA) *hand {
	t.Helper()
	if paint == nil {
		paint = func(i, x, y int) color.RGBA {
			return color.RGBA{uint8(x*7 + y + 30*i), uint8(255 - 5*y - x), uint8(x * y), 255}
		}
	}
	m := &hand{test: t, kb: engine.NewKeyboard(), now: t0, seen: map[int]bool{}}
	stub := aDay()
	stub.list, stub.pictures = nil, map[string][]byte{}
	for i := range 9 {
		name := fmt.Sprintf("game%d", i)
		stub.list = append(stub.list, Row{Name: name, Players: "1p", Blurb: "A game.", Version: "v1.0.0", Listed: true, Ready: true})
		img := image.NewRGBA(image.Rect(0, 0, 264, 136))
		for y := range 136 {
			for x := range 264 {
				img.SetRGBA(x, y, paint(i, x, y))
			}
		}
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		stub.pictures[name] = b.Bytes()
	}
	m.Floor = New(stub, Config{Dir: t.TempDir(), Now: func() time.Time { return day9 }, Clock: func() time.Time { return m.now },
		Colours: True, Detail: detail, Intro: form, Version: "v0.13.0"})
	t.Cleanup(m.Close)
	m.Resize(w, h)
	return m
}

// step is one Update, with keys pressed in it.
func (m *hand) step(keys ...engine.Key) error {
	if !m.stuck {
		m.wg.Wait()
		m.hold()
		defer m.let()
	}
	m.kb.Press(keys...)
	m.kb.Release(keys...)
	err := m.Floor.Update(1.0/60, m.kb.Input())
	m.kb.EndFrame()
	m.frame++
	m.now = m.now.Add(time.Second / 60)
	return err
}

// hold keeps the calls from going out, and let lets them.
func (m *hand) hold() {
	for range atOnce {
		m.calls <- struct{}{}
	}
}

func (m *hand) let() {
	for range atOnce {
		<-m.calls
	}
}

// Update and Draw are the floor's in a Run, by the script and the hand's own clock.
func (m *hand) Update(float64, *engine.Input) error {
	if k, ok := m.keys[m.frame]; ok {
		return m.step(k)
	}
	return m.step()
}

func (m *hand) Draw(fb *engine.FrameBuffer) {
	m.seen[m.phase] = true
	m.Floor.Draw(fb)
}

// draw is the floor drawn for a terminal that shows pictures.
func (m *hand) draw() *engine.FrameBuffer {
	m.test.Helper()
	fb, err := engine.NewFrameBuffer(m.w, m.h)
	if err != nil {
		m.test.Fatal(err)
	}
	m.Draw(fb)
	return fb
}

// rest runs n frames with none of the keys.
func (m *hand) rest(n int) *engine.FrameBuffer {
	m.test.Helper()
	fb := m.draw()
	for range n {
		if err := m.step(); err != nil {
			m.test.Fatal(err)
		}
		fb = m.draw()
	}
	return fb
}

// fines is how many of the tiles the last frame drew are in fine pixels, and how many there are.
func (m *hand) fines() (fine, all int) {
	for _, t := range m.g.tiles {
		if t.fine {
			fine++
		}
	}
	return fine, len(m.g.tiles)
}

// A whole visit: the opening, a move that slides, another size, another page and back, and a game.
func visit() map[int]engine.Key {
	return map[int]engine.Key{8: engine.KeyEnter, 110: engine.KeyDown, 122: engine.KeyDown, 150: '-', 165: engine.KeyRight, 180: '3', 200: '1', 235: '+', 250: engine.KeyEnter}
}

// run is what a headless Run of the visit writes, and the phases that showed a picture.
func (m *hand) run(pictures bool) (out string, shown map[int]int) {
	m.test.Helper()
	var b bytes.Buffer
	shown = map[int]int{}
	c := engine.Config{FPS: 1000, Width: m.w, Height: m.h, Colors: engine.ColorsTrue, Input: strings.NewReader(""), Output: &b}
	if pictures {
		c.Picture = func([]byte, int, int) { shown[m.phase]++ }
	}
	m.keys = visit()
	if m.form == Off {
		delete(m.keys, 8) // there is no title to leave
	}
	if err := engine.Run(context.Background(), m, c); err != nil {
		m.test.Fatal(err)
	}
	if m.Play() == "" {
		m.test.Fatalf("the visit did not end in a game, but after %d frames", m.frame)
	}
	return b.String(), shown
}

// In a terminal that shows no pictures a floor told to ask for them writes the bytes of one that is
// not, through every form of the opening, a move, a slide, another size, a page and a game's card.
func TestWhereNoPictureShowsTheFloorIsAsItWas(t *testing.T) {
	for _, form := range []Form{Full, Short, Still, Off} {
		was, _ := byHand(t, form, 100, 30, 0, nil).run(false)
		m := byHand(t, form, 100, 30, 4, nil)
		if now, _ := m.run(false); now != was {
			t.Errorf("form %v: the same visit wrote %d bytes, and not the %d it did", form, len(now), len(was))
		}
		if !m.seen[phFloor] || !m.seen[phCard] || form != Off && (!m.seen[phTitle] || form != Still && !m.seen[phReveal]) {
			t.Errorf("form %v: the visit missed a phase: %v", form, m.seen)
		}
	}
}

// Where pictures show, only the floor itself has one: the title, the reveal and a game's card are
// drawn in blocks, so the frame before a game starts has none of it left.
func TestOnlyTheFloorItselfShowsAPicture(t *testing.T) {
	for _, form := range []Form{Full, Short} {
		m := byHand(t, form, 100, 30, 4, nil)
		if _, shown := m.run(true); shown[phFloor] < 100 || len(shown) != 1 || !m.seen[phReveal] || !m.seen[phCard] {
			t.Errorf("form %v: wanted pictures on the floor alone, got %v of %v", form, shown, m.seen)
		}
	}
}

// The opening is in blocks to its last frame, the ones it always was, and the frame after it has
// every tile in fine pixels.
func TestTheOpeningIsInBlocks(t *testing.T) {
	for _, form := range []Form{Full, Short, Still} {
		a, b := byHand(t, form, 100, 30, 0, nil), byHand(t, form, 100, 30, 4, nil)
		a.rest(8)
		b.rest(8)
		a.step(engine.KeyEnter)
		b.step(engine.KeyEnter)
		revealed := 0
		for ; b.phase == phReveal && revealed < 300; revealed++ {
			was, now := a.draw(), b.draw()
			for y := range 30 {
				for x := range 100 {
					if p, q := was.At(x, y), now.At(x, y); p != q {
						t.Fatalf("form %v, frame %d at %d,%d: wanted %+v, got %+v", form, revealed, x, y, p, q)
					}
				}
			}
			a.step()
			b.step()
		}
		b.draw()
		if n, all := b.fines(); b.phase != phFloor || revealed < 5 || n == 0 || n != all {
			t.Errorf("form %v: after %d frames of the reveal wanted every tile in fine pixels, got %d of %d", form, revealed, n, all)
		}
	}
}

// Each pixel of a fine copy is the mean of the part of the still it covers.
func TestAFineCopyIsTheMeanOfWhatItCovers(t *testing.T) {
	pic := bitmap.New(6, 4)
	for y := range 4 {
		for x := range 6 {
			pic.Set(x, y, engine.RGB(uint8(40*x), uint8(60*y), 255))
		}
	}
	want := []engine.Color{
		engine.RGB(20, 30, 255), engine.RGB(100, 30, 255), engine.RGB(180, 30, 255),
		engine.RGB(20, 150, 255), engine.RGB(100, 150, 255), engine.RGB(180, 150, 255),
	}
	if got := newFine(pic, 3, 2); !slices.Equal(got.px, want) {
		t.Errorf("each of the 3 by 2 covers 2 by 2: wanted %v, got %v", want, got.px)
	}
	// 6 to 4 across and 4 to 3 down: a pixel is one and half of the next, by one and a third.
	if got := newFine(pic, 4, 3); got.px[0] != engine.RGB(13, 15, 255) || got.px[5] != engine.RGB(67, 90, 255) {
		t.Errorf("wanted parts of the pixels at its edges, got %v and %v", got.px[0], got.px[5])
	}
	if got := newFine(pic, 12, 8); got.px[0] != pic.At(0, 0) || got.px[12*7+11] != pic.At(5, 3) {
		t.Errorf("a still smaller than its tile: got %v and %v", got.px[0], got.px[12*7+11])
	}
}

// At rest the tile faced is its still, and each other the floor's green of its own, by the same rule
// as in blocks: a pixel at a time, brighter for a game started today, darker a row away.
func TestAFineTileAtRestIsItsStill(t *testing.T) {
	m := byHand(t, Off, 200, 55, 4, nil)
	m.lit["game1"] = true
	m.rest(5)
	m.step(engine.KeyDown)
	fb := m.rest(60)
	c := fb.Canvas()
	own, lit, far := 0, 0, 0
	for _, g := range m.g.tiles {
		s := m.tiles[g.tile].fine
		if !g.fine || s.of != m.tiles[g.tile].pic || c.Detail() != 4 {
			t.Fatalf("%s is not in fine pixels at rest", m.tiles[g.tile].Name)
		}
		top := g.r.y // the picture's own, over the window's for a row that is half out of it
		if l := m.wall(); g.r.y == l.top {
			top = g.r.y + g.r.h - l.th
		}
		all := newFine(m.tiles[g.tile].pic, s.w, s.h)
		for y := g.r.y * 8; y < (g.r.y+g.r.h)*8; y++ {
			for x := g.r.x * 4; x < (g.r.x+g.r.w)*4; x++ {
				want := all.px[(y-top*8)*s.w+x-g.r.x*4]
				if !g.own {
					want = m.dark(m.look(want, g), g.far)
				}
				if got := c.At(x, y); got != want {
					t.Fatalf("%s at %d,%d: wanted %v, got %v", m.tiles[g.tile].Name, x, y, want, got)
				}
			}
		}
		for _, is := range []struct {
			n  *int
			ok bool
		}{{&own, g.own}, {&lit, g.lit}, {&far, g.far > 0}} {
			if is.ok {
				*is.n++
			}
		}
	}
	if own != 1 || lit != 1 || far == 0 {
		t.Errorf("wanted a tile faced, one lit and one a row away, got %d, %d and %d", own, lit, far)
	}
}

// Whatever a frame does to a tile in blocks it does to one in fine pixels: with stills of one colour
// each the two floors show the same, cell by cell, as stills arrive late, the wall slides, the faced
// one wakes, a page comes up, the size changes and the help opens.
func TestFineTilesMoveAsBlocksDo(t *testing.T) {
	flat := func(i, _, _ int) color.RGBA {
		return color.RGBA{uint8(250 - 28*i), uint8(40 + 25*i), uint8(97 * i), 255}
	}
	a, b := byHand(t, Off, 120, 40, 0, flat), byHand(t, Off, 120, 40, 4, flat)
	keys := map[int]engine.Key{60: engine.KeyDown, 66: engine.KeyDown, 110: '3', 150: '1', 153: engine.KeyRight, 180: '4', 200: '1', 235: '-', 250: engine.KeyDown, 290: '?', 300: '?'}
	arrived, slid, risen := 0, 0, 0
	for frame := range 310 {
		var press []engine.Key
		if k, ok := keys[frame]; ok {
			press = []engine.Key{k}
		}
		a.step(press...)
		b.step(press...)
		was, now := a.draw(), b.draw()
		for y := range 40 {
			for x := range 120 {
				p, q := was.At(x, y), now.At(x, y)
				pt, pb := halves(p)
				qt, qb := halves(q)
				if !same(pt, qt) || !same(pb, qb) || !isHalf(p.Character) && p != q {
					t.Fatalf("frame %d at %d,%d: in blocks %+v, in fine pixels %+v", frame, x, y, p, q)
				}
			}
		}
		n, all := b.fines()
		if n != all && frame < 235 {
			t.Fatalf("frame %d: a still came in with no fine copy, %d of %d tiles have one", frame, n, all)
		}
		if n > 0 {
			if b.tiles[b.sel].picAt >= 0 && b.t-b.tiles[b.sel].picAt < arriveLen {
				arrived++
			}
			if b.t-b.slideAt < slideLen {
				slid++
			}
			if b.t-b.pageAt < pageLen {
				risen++
			}
		}
	}
	if arrived < 5 || slid < 20 || risen < 10 {
		t.Errorf("wanted frames in fine pixels as stills arrive, slide and come up, got %d, %d and %d", arrived, slid, risen)
	}
}

// same says whether two colours look the same, whatever kind each is.
func same(a, b engine.Color) bool {
	ar, ag, ab := a.RGB()
	br, bg, bb := b.RGB()
	return ar == br && ag == bg && ab == bb
}

// A still that arrives late and a page coming up fade with every pixel of the picture in them: no
// cell that has many colours at rest is one flat colour on the way, but before its fade begins.
func TestAFadeKeepsTheFinePixels(t *testing.T) {
	m := byHand(t, Off, 100, 30, 4, nil)
	for m.tiles == nil || m.tiles[m.sel].picAt < 0 {
		if m.frame > 60 {
			t.Fatal("no still arrived")
		}
		m.rest(1)
	}
	fades := func(what string, k func(g tileGeo, x, y int) float64) {
		t.Helper()
		some := 0
		for range 40 {
			im := m.rest(1).Image(engine.ImageOptions{Scale: 4})
			for _, g := range m.g.tiles {
				if !g.own {
					continue // the others are too dark to tell their colours apart on the way
				}
				for y := g.r.y; y < g.r.y+g.r.h; y++ {
					for x := g.r.x; x < g.r.x+g.r.w; x++ {
						if h := k(g, x, y); h < 0.3 || h > 0.9 {
							continue
						}
						some++
						if colours(im, x, y) < 4 {
							t.Fatalf("%s: the cell at %d,%d is one flat colour", what, x, y)
						}
					}
				}
			}
		}
		if some < 200 {
			t.Errorf("%s: only %d cells were seen on the way", what, some)
		}
	}
	fades("a still arriving", m.warmed)
	m.step('4')
	m.rest(30)
	m.step('1')
	fades("a page coming up", func(_ tileGeo, x, y int) float64 { return m.up(x, y) })
}

// colours is how many colours a cell shows on the screen.
func colours(im *image.RGBA, x, y int) int {
	have := map[color.RGBA]bool{}
	for py := y * 8; py < (y+1)*8; py++ {
		for px := x * 4; px < (x+1)*4; px++ {
			have[im.RGBAAt(px, py)] = true
		}
	}
	return len(have)
}

// No frame makes a fine copy, whatever brought it about: with the calls held none comes, and the
// tiles are in blocks; let go, they come, and only for the tiles' new size.
func TestAFineCopyIsMadeOffTheFrames(t *testing.T) {
	m := byHand(t, Off, 120, 40, 4, nil)
	m.rest(60)
	if n, all := m.fines(); n == 0 || n != all {
		t.Fatalf("at rest wanted every tile in fine pixels, got %d of %d", n, all)
	}
	stick := func(stuck bool) {
		if m.stuck = stuck; stuck {
			m.wg.Wait()
			m.hold()
		} else {
			m.let()
		}
	}
	for _, change := range []struct {
		what string
		do   func()
	}{
		{"another size of tile", func() { m.step('-') }},
		{"another window", func() { m.Resize(200, 55) }},
		{"a page", func() { m.step('4'); m.Resize(160, 45); m.rest(3); m.step('1') }},
	} {
		stick(true)
		change.do()
		for range 5 {
			fb := m.rest(1)
			if n, all := m.fines(); n > 0 || all == 0 {
				t.Fatalf("%s: a frame made %d of %d fine copies itself", change.what, n, all)
			}
			if fb.Canvas().Detail() != 1 {
				t.Fatalf("%s: wanted the tiles in blocks till then", change.what)
			}
		}
		stick(false)
		m.wg.Wait()
		if n := len(m.answers); n > len(m.tiles) {
			t.Errorf("%s: wanted each still asked for once, got %d answers", change.what, n)
		}
		m.rest(3)
		if n, all := m.fines(); n != all {
			t.Errorf("%s: wanted every tile in fine pixels again, got %d of %d", change.what, n, all)
		}
	}

	// A copy asked for at one size that comes at another is never drawn.
	stick(true)
	m.step('+')
	m.rest(1)
	w, _ := m.fineSize()
	m.Resize(200, 55)
	m.rest(1)
	stick(false)
	m.rest(1)
	n, _ := m.fines()
	if s := m.tiles[m.sel].fine; s == nil || s.w != w || n > 0 {
		t.Fatalf("wanted the late copy, %d wide, in and not drawn, got it %v and %d fine tiles", w, s != nil && s.w == w, n)
	}
	m.rest(1)
	if n, all := m.fines(); n != all || m.tiles[m.sel].fine.w == w {
		t.Errorf("wanted copies at the size the tiles are, got %d of %d", n, all)
	}
}

// The heaviest of the site's finer stills weighs 73 KB, and the floor keeps it.
func TestAFinerStillIsKept(t *testing.T) {
	if err := decodeAndKeep(t.TempDir(), "breakshot", append(still(t, 132, 68), make([]byte, 73<<10)...)); err != nil {
		t.Errorf("a still of 73 KB: %v", err)
	}
}

// The floor and uninstall each have the size of the site's stills: the floor keeps one of that size,
// and uninstall knows it by its size.
func TestUninstallKnowsAStillTheFloorKeeps(t *testing.T) {
	dir := t.TempDir()
	if err := decodeAndKeep(dir, "putt", still(t, maxWidth, maxHeight)); err != nil {
		t.Fatal(err)
	}
	s, err := shelf.At(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Remove()
	if _, err := os.Stat(filepath.Join(dir, "pictures", "putt.png")); err == nil {
		t.Errorf("uninstall left a still of %d by %d that the floor kept", maxWidth, maxHeight)
	}
}
