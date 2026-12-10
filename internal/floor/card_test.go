package floor

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"glonk.dev/engine"
)

// aCard is a game's card on a clock the test sets, with what its token's call says.
type aCard struct {
	k     *Card
	kb    *engine.Keyboard
	at    time.Time
	glass bytes.Buffer
}

func newACard(t *testing.T, c CardConfig, w, h int) *aCard {
	t.Helper()
	a := &aCard{kb: engine.NewKeyboard(), at: t0}
	c.Clock = func() time.Time { return a.at }
	c.Glass = &a.glass
	a.k = NewCard(c)
	t.Cleanup(a.k.Close)
	a.k.Resize(w, h)
	return a
}

// update runs the card's Update s seconds after t0.
func (a *aCard) update(s float64) error {
	a.at = t0.Add(seconds(s))
	err := a.k.Update(0, a.kb.Input())
	a.kb.EndFrame()
	return err
}

// frame is the card drawn s seconds in.
func (a *aCard) frame(s float64) *engine.FrameBuffer {
	a.at = t0.Add(seconds(s))
	fb, _ := engine.NewFrameBuffer(a.k.w, a.k.h)
	a.k.Draw(fb)
	return fb
}

// answered runs updates at s until the token's call has come back.
func (a *aCard) answered(t *testing.T, s float64) error {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if err := a.update(s); err != nil || a.k.answered {
			return err
		}
	}
	t.Fatal("the token's call did not come back")
	return nil
}

// A card ends at half a second on a token that answers at once, and begins the synchronized
// update that holds its still as it ends.
func TestACardEndsAtHalfASecondOnAFastToken(t *testing.T) {
	a := newACard(t, CardConfig{Game: "breakshot", Blurb: "Eight-ball pool, alone or online.", Form: Full}, 80, 24)
	if err := a.answered(t, 0); err != nil {
		t.Fatalf("the card ended at its first frame: %v", err)
	}
	if err := a.update(0.49); err != nil {
		t.Fatalf("the card ended before half a second: %v", err)
	}
	if a.glass.Len() != 0 {
		t.Fatalf("wanted nothing written to the terminal while the card shows, got %q", a.glass.String())
	}
	if err := a.update(0.5); !errors.Is(err, engine.ErrQuit) || a.k.Stopped() || len(a.k.Still()) == 0 {
		t.Fatalf("wanted the card to end for its game at half a second, got %v, stopped %v", err, a.k.Stopped())
	}
	if a.glass.String() != syncBegin {
		t.Errorf("wanted the card's last frame to begin a synchronized update, wrote %q", a.glass.String())
	}
}

// What tty1 says before the game stays up two seconds from the first frame that shows it, however
// late it came, and Esc still stops the card meanwhile.
func TestWhatTty1SaysStaysUpTwoSeconds(t *testing.T) {
	said := func(context.Context) []string { return []string{"Your session ended, so breakshot plays as a guest."} }
	a := newACard(t, CardConfig{Game: "breakshot", Form: Full, Token: said}, 80, 24)
	a.answered(t, 0)
	if err := a.update(1); err != nil {
		t.Fatalf("the card ended before a frame showed what tty1 says: %v", err)
	}
	a.frame(1)
	for _, s := range []float64{1.5, 2.99} {
		if err := a.update(s); err != nil {
			t.Fatalf("the card ended %.2f s in, %.2f s after it showed what tty1 says: %v", s, s-1, err)
		}
	}
	a.frame(2.99)
	if err := a.update(3); !errors.Is(err, engine.ErrQuit) || a.k.Stopped() {
		t.Fatalf("wanted the card to end for its game two seconds after it showed what tty1 says, got %v", err)
	}

	a = newACard(t, CardConfig{Game: "breakshot", Form: Full, Token: said}, 80, 24)
	a.answered(t, 0)
	a.frame(0)
	a.kb.Press(engine.KeyEscape)
	if err := a.update(0.6); !errors.Is(err, engine.ErrQuit) || !a.k.Stopped() {
		t.Errorf("Esc: wanted the card stopped while what tty1 says is up, got %v, stopped %v", err, a.k.Stopped())
	}
}

// A card waits for a slow token for as long as it takes, and Esc ends it with nothing written and
// no game to start.
func TestACardWaitsOnASlowTokenAndEscStopsIt(t *testing.T) {
	slow := make(chan struct{})
	a := newACard(t, CardConfig{Game: "breakshot", Form: Full, Token: func(ctx context.Context) []string {
		select {
		case <-slow:
		case <-ctx.Done():
		}
		return nil
	}}, 80, 24)
	for _, s := range []float64{0, 0.6, 3, 4.9} {
		if err := a.update(s); err != nil {
			t.Fatalf("the card ended at %.1f s with the token out: %v", s, err)
		}
	}
	close(slow)
	if err := a.answered(t, 5); !errors.Is(err, engine.ErrQuit) {
		t.Fatalf("wanted the card to end once the token came, got %v", err)
	}

	a = newACard(t, CardConfig{Game: "breakshot", Form: Full, Token: func(ctx context.Context) []string {
		<-ctx.Done()
		return nil
	}}, 80, 24)
	a.update(0)
	a.kb.Press(engine.KeyEscape)
	if err := a.update(0.2); !errors.Is(err, engine.ErrQuit) || !a.k.Stopped() || a.glass.Len() != 0 {
		t.Errorf("Esc: wanted the card stopped with nothing written, got %v, stopped %v, %q", err, a.k.Stopped(), a.glass.String())
	}
}

// The name's cells are all lit in every frame, warming as one with no beam; under off, still
// and NO_COLOR it is whole at once. "Esc stops." shows on the foot row after a second.
func TestACardsNameWarmsInPlace(t *testing.T) {
	name := "breakshot(6)"
	on, wide := cells(name)
	a := newACard(t, CardConfig{Game: "breakshot", Form: Full}, 80, 24)
	a.update(0)
	x0, y0 := (80-wide)/2, (24-letterRows)/2-3
	for n := 0; float64(n)/60 <= cardWrite+0.05; n++ {
		fb := a.frame(float64(n) / 60)
		for _, c := range on {
			if fb.At(x0+c.x, y0+c.y).Character != '█' {
				t.Fatalf("at %.3f s a cell of the name is not lit: %d,%d", float64(n)/60, c.x, c.y)
			}
		}
	}
	if c := a.frame(0).At(x0+on[0].x, y0+on[0].y); c.Foreground != ghost {
		t.Errorf("wanted the name a ghost in its first frame, got %+v", c)
	}
	if c := a.frame(cardWrite).At(x0+on[0].x, y0+on[0].y); c.Foreground != plain {
		t.Errorf("wanted the name plain once warmed, got %+v", c)
	}
	for _, c := range []struct {
		form Form
		col  Colours
		want engine.Color
	}{{Off, True, plain}, {Still, True, plain}, {Full, None, engine.Color{}}} {
		a := newACard(t, CardConfig{Game: "breakshot", Form: c.form, Colours: c.col}, 80, 24)
		a.update(0)
		if got := a.frame(0).At(x0+on[0].x, y0+on[0].y); got.Foreground != c.want {
			t.Errorf("form %d, colours %d: wanted the name whole at once, got %+v", c.form, c.col, got)
		}
	}

	foot := func(fb *engine.FrameBuffer) string { return strings.TrimSpace(strings.Split(fb.String(), "\n")[22]) }
	if foot(a.frame(escAfter-0.01)) != "" || foot(a.frame(escAfter)) != escLine {
		t.Errorf("wanted %q on the foot row from a second, got %q", escLine, foot(a.frame(escAfter)))
	}
}

// A name wider than the window is quartered; a name with a letter the studio has not drawn is
// the name as words, bright. The blurb is dim under it, and what tty1 says of the token after it.
func TestACardsNameFitsAndSaysWhatTty1Would(t *testing.T) {
	a := newACard(t, CardConfig{Game: "breakshot", Blurb: "Eight-ball pool, alone or online.", Form: Off,
		Token: func(context.Context) []string {
			return []string{"Your session ended, so breakshot plays as a guest. tty1 login signs you in again."}
		}}, 60, 16)
	a.answered(t, 0)
	fb := a.frame(0)
	quartered := false
	for y := range 16 {
		for x := range 60 {
			r := fb.At(x, y).Character
			quartered = quartered || r != '█' && strings.ContainsRune(string(quads), r) && r != ' '
		}
	}
	screen := fb.String()
	if !quartered || strings.Contains(screen, "breakshot(6)") {
		t.Errorf("wanted breakshot quartered at 60 columns, got\n%s", screen)
	}
	for _, line := range []string{"Eight-ball pool, alone or online.", "Your session ended, so breakshot plays as a guest. tty1 login signs you in again."} {
		if !strings.Contains(strings.Join(strings.Fields(screen), " "), line) {
			t.Errorf("wanted %q on the card, got\n%s", line, screen)
		}
	}
	if i := strings.Index(screen, "Your session"); i < strings.Index(screen, "Eight-ball") {
		t.Errorf("wanted what tty1 says under the blurb, got\n%s", screen)
	}
	y := strings.Count(screen[:strings.Index(screen, "Your session")], "\n")
	if c := fb.At(strings.Index(strings.Split(screen, "\n")[y], "Y"), y); c.Foreground != dim {
		t.Errorf("wanted what tty1 says dim, got %+v", c)
	}

	a = newACard(t, CardConfig{Game: "jump", Form: Full}, 80, 24)
	a.update(0)
	screen = a.frame(0).String()
	y = (24-1)/2 - 3
	if row := strings.Split(screen, "\n")[y]; strings.TrimSpace(row) != "jump(6)" || a.frame(0).At(strings.Index(row, "j"), y).Foreground != bright {
		t.Errorf("wanted jump(6) as words, bright, got\n%s", screen)
	}
}

// The still is the card's end state, its name and blurb, as the last frame of a headless run of
// the whole card writes it.
func TestTheStillIsTheCardsLastFrame(t *testing.T) {
	a := newACard(t, CardConfig{Game: "breakshot", Blurb: "Eight-ball pool, alone or online.", Form: Off, Colours: Palette256}, 80, 24)
	a.answered(t, 0)
	if err := a.update(cardLeast); !errors.Is(err, engine.ErrQuit) {
		t.Fatalf("wanted the card to end, got %v", err)
	}
	k := NewCard(CardConfig{Game: "breakshot", Blurb: "Eight-ball pool, alone or online.", Form: Off, Colours: Palette256,
		Clock: func() time.Time { return t0 }})
	k.Resize(80, 24)
	var out bytes.Buffer
	err := engine.Run(context.Background(), &timed{k: k}, engine.Config{Width: 80, Height: 24, FPS: 1000, Colors: engine.Colors256,
		Input: strings.NewReader(""), Output: &out})
	k.Close()
	if err != nil {
		t.Fatal(err)
	}
	// A headless run writes each frame whole, so its last frame is its last len(still) bytes.
	if still := a.k.Still(); len(still) == 0 || !bytes.HasSuffix(out.Bytes(), still) || out.Len()%len(still) != 0 {
		t.Errorf("the still is not the last frame of the card's own run:\n%q\n%q", still, out.Bytes())
	}
}

// timed runs a card past its least, as a terminal would see it.
type timed struct {
	k *Card
	n int
}

func (s *timed) Update(dt float64, in *engine.Input) error {
	s.n++
	at := t0.Add(seconds(min(float64(s.n)/10, 0.6))) // past its least, short of the Esc line
	s.k.c.Clock = func() time.Time { return at }
	return s.k.Update(dt, in)
}

func (s *timed) Draw(fb *engine.FrameBuffer) { s.k.Draw(fb) }
