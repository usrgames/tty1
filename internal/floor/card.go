package floor

import (
	"bytes"
	"context"
	"io"
	"strings"
	"time"

	"glonk.dev/engine"
	"glonk.dev/widget"
)

// The card's motion and its word. Its longest wait is the playing token's own 5 s, which tty1
// holds, and then sayLeast if the token's answer has something to say.
const (
	cardWrite = 0.15 // the name warms: ghost to bright, then bright to plain, half each
	cardLeast = 0.50
	sayLeast  = 2.0 // what tty1 says before the game stays up this long, from the first frame showing it
	escAfter  = 1.0 // "Esc stops." comes up
	escLine   = "Esc stops."
	barWidth  = 30 // the download's bar under its line
)

// syncBegin asks the terminal to show nothing more until the end of a synchronized update.
const syncBegin = "\x1b[?2026h"

// CardConfig is what a game's card shows, and how.
type CardConfig struct {
	Game, Blurb string
	// Form is how the floor opens: the name warms in under Full and Short, and is whole at once
	// under Still and Off.
	Form    Form
	Colours Colours
	// Clock is the wall clock the card's time is read from; nil is time.Now.
	Clock func() time.Time
	// Glass is the terminal Run draws on, where the card's last Update begins the synchronized
	// update that holds it across the game's start. Nil begins none.
	Glass io.Writer
	// Token asks for the token the game is handed for playing, off the frames, as the card
	// starts, and returns what is to be said before the game: why it plays as a guest, if it does.
	Token func(ctx context.Context) []string
}

// Card is a game's card: its name in the studio's letters, warming in place, its blurb under it
// and what tty1 has to say before the game. It holds the screen from Enter until the game can
// start: half a second at least, and until the token for playing has answered and the game is
// home. It is a phase of the floor, and on its own an engine.Game, for tty1 NAME on a terminal.
type Card struct {
	c    CardConfig
	w, h int

	begun    time.Time // its first Update; zero before it
	notice   []string
	noticed  time.Time     // the first live frame that showed the notice; zero before it
	answered bool          // the token's call has come back
	tokened  chan []string // where it comes back
	cancel   context.CancelFunc
	done     chan struct{} // closed once the token's call is over

	home     bool                     // the game is home
	progress func() (string, float64) // while it comes home: the floor's line, and how much has come
	still    []byte
	held     bool // it ended for its game to start
}

// NewCard returns a game's card, and asks for the game's token as it starts.
func NewCard(c CardConfig) *Card { return newCard(context.Background(), c) }

func newCard(ctx context.Context, c CardConfig) *Card {
	if c.Clock == nil {
		c.Clock = time.Now
	}
	ctx, cancel := context.WithCancel(ctx)
	k := &Card{c: c, cancel: cancel, tokened: make(chan []string, 1), done: make(chan struct{}), home: true}
	go func() {
		defer close(k.done)
		var said []string
		if c.Token != nil {
			said = c.Token(ctx)
		}
		k.tokened <- said
	}()
	return k
}

// Resize lays the card out for the window.
func (k *Card) Resize(w, h int) { k.w, k.h = w, h }

// Update ends Run once the game can start, or at Esc.
func (k *Card) Update(_ float64, in *engine.Input) error {
	k.poll()
	for _, e := range in.KeyEvents() {
		if e.Action == engine.ActionPress && e.Key == engine.KeyEscape {
			return engine.ErrQuit
		}
	}
	if k.ready() {
		k.hold()
		return engine.ErrQuit
	}
	return nil
}

// Draw draws the card as it is now.
func (k *Card) Draw(fb *engine.FrameBuffer) {
	k.draw(fb, k.elapsed(), false)
	k.c.Colours.voice(fb)
}

// Stopped says whether the card ended before its game could start, at Esc or as Run was ended
// another way, so that the game is not to start.
func (k *Card) Stopped() bool { return !k.held }

// Still is the card's end state, its name, blurb and what tty1 said, as the bytes a headless Run
// writes: what holds the screen until the game draws. It is made by the card's last Update.
func (k *Card) Still() []byte { return k.still }

// Close stops the token's call if it is still out, and waits for it.
func (k *Card) Close() {
	k.cancel()
	<-k.done
}

// poll starts the card's clock at its first Update, and takes the token's answer once it comes.
func (k *Card) poll() {
	if k.begun.IsZero() {
		k.begun = k.c.Clock()
	}
	select {
	case said := <-k.tokened:
		k.notice, k.answered = said, true
	default:
	}
}

// elapsed is the seconds since the card's first Update, on the wall clock.
func (k *Card) elapsed() float64 {
	if k.begun.IsZero() {
		return 0
	}
	return k.c.Clock().Sub(k.begun).Seconds()
}

// ready says whether the game can start: the card has shown its least, the token has answered,
// what tty1 said of it has been up long enough to read, and the game is home.
func (k *Card) ready() bool {
	said := len(k.notice) == 0 || !k.noticed.IsZero() && k.c.Clock().Sub(k.noticed).Seconds() >= sayLeast
	return k.answered && k.home && k.elapsed() >= cardLeast && said
}

// hold makes the still, then begins the synchronized update that Run's teardown and tty1's own
// write of the still go inside, so that the shell never shows between the card and the game.
func (k *Card) hold() {
	k.still, k.held = k.makeStill(), true
	if k.c.Glass != nil {
		// shortcut: this relies on the engine writing nothing that ends the update between this
		// Update and Run's return, true of glonk v0.17.0 and not promised; if a release does, the
		// write moves after Run and the shell shows for a moment.
		_, _ = io.WriteString(k.c.Glass, syncBegin)
	}
}

// warms says whether the name warms in, or is whole at once.
func (k *Card) warms() bool {
	return (k.c.Form == Full || k.c.Form == Short) && k.c.Colours != None
}

// draw draws the card e seconds in; held is its end state, with nothing that is about the wait.
func (k *Card) draw(fb *engine.FrameBuffer, e float64, held bool) {
	fb.FillRect(0, 0, fb.Width(), fb.Height(), cell(glass))
	name := k.c.Game + "(6)"
	col := plain
	if p := e / cardWrite; p < 1 && k.warms() {
		if p < 0.5 {
			col = k.c.Colours.mixV(ghost, bright, p*2)
		} else {
			col = k.c.Colours.mixV(bright, plain, p*2-1)
		}
	}
	rows, y := 1, (k.h-1)/2-3
	if lettered(name) {
		_, wide := cells(name)
		q := wide+2 > k.w
		rows = letterRows
		if q {
			wide, rows = (wide+1)/2, (letterRows+1)/2
		}
		y = (k.h-rows)/2 - 3
		drawLetters(fb, (k.w-wide)/2, y, name, q, col)
	} else {
		sayCentred(fb, y, name, bright) // a letter the studio has not drawn: the name as words
	}
	foot := k.h - 1
	if k.h >= 20 {
		foot--
	}
	if !held && e >= escAfter {
		sayCentred(fb, foot, escLine, dim)
	}
	y += rows + 1
	m := min(k.w-4, 60)
	for _, line := range wrap(k.c.Blurb, m) {
		sayCentred(fb, y, line, dim)
		y++
	}
	if len(k.notice) > 0 && k.c.Blurb != "" {
		y++
	}
	if len(k.notice) > 0 && k.noticed.IsZero() {
		k.noticed = k.c.Clock()
	}
	for _, said := range k.notice {
		for _, line := range wrap(said, m) {
			sayCentred(fb, y, line, dim)
			y++
		}
	}
	if held || k.home || k.progress == nil {
		return
	}
	// The floor's own line, over a bar of what has come.
	line, done := k.progress()
	x := (k.w - barWidth) / 2
	say(fb, x, y+1, line, plain)
	widget.Bar{
		Value: max(0, done),
		Full:  engine.Cell{Character: ' ', Background: plain},
		Empty: engine.Cell{Character: ' ', Background: smear},
	}.Draw(fb, x, y+3, barWidth)
}

// stillFrame is the card's end state for one headless Run: one frame, then it quits.
type stillFrame struct {
	k *Card
	n int
}

func (s *stillFrame) Update(float64, *engine.Input) error {
	if s.n++; s.n >= 2 {
		return engine.ErrQuit
	}
	return nil
}

func (s *stillFrame) Draw(fb *engine.FrameBuffer) {
	s.k.draw(fb, cardWrite, true)
	s.k.c.Colours.voice(fb)
}

// makeStill is the card's end state as the bytes one headless Run writes of it: whole rows and
// nothing else, in the colours the terminal is sent.
func (k *Card) makeStill() []byte {
	var buf bytes.Buffer
	_ = engine.Run(context.Background(), &stillFrame{k: k}, engine.Config{
		Width: max(1, k.w), Height: max(1, k.h), FPS: 1000, Colors: k.c.Colours.mode(),
		Input: strings.NewReader(""), Output: &buf,
	})
	return buf.Bytes()
}

// mode is how glonk is to send the colours of the mode.
func (v Colours) mode() engine.ColorMode {
	if v == Palette256 {
		return engine.Colors256
	}
	return engine.ColorsTrue
}

// keyStarting is the floor's card: Esc goes back to the floor, and once the game can start the card
// holds the screen and Run ends to start it.
func (f *Floor) keyStarting(in *engine.Input) error {
	k := f.starting
	k.poll()
	for _, e := range in.KeyEvents() {
		if e.Action == engine.ActionPress && e.Key == engine.KeyEscape {
			f.closeStarting()
			return nil
		}
	}
	if !k.ready() {
		return nil
	}
	k.hold()
	f.play, f.still, f.starting, f.phase = k.c.Game, k.Still(), nil, phFloor
	k.cancel()
	return engine.ErrQuit
}

// closeStarting is the floor again, with the game's card gone and its coming home stopped.
func (f *Floor) closeStarting() {
	if f.bringing != "" {
		f.stop()
	}
	if f.starting != nil {
		f.starting.cancel()
	}
	f.starting, f.phase = nil, phFloor
}

// Still is the end state of the card of the game Play returns: what holds the screen until the
// game draws.
func (f *Floor) Still() []byte { return f.still }
