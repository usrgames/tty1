package floor

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"glonk.dev/engine"
	"glonk.dev/sound"

	"usr.games/tty1/internal/arcade"
	"usr.games/tty1/internal/words"
)

// ear is a Speaker that keeps the names of the sounds asked of it, in order, and plays none.
type ear struct {
	mu    sync.Mutex
	heard []string
}

func (e *ear) Cue(name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.heard = append(e.heard, name)
}

// took is what was asked since it was last read.
func (e *ear) took() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	h := e.heard
	e.heard = nil
	return h
}

// listening gives the floor an ear in place of a speaker.
func listening(tr *trip) *ear {
	e := &ear{}
	tr.f.speaker = e
	return e
}

// heard fails the test unless the sounds asked since the last look are want, in order.
func heard(t *testing.T, e *ear, what string, want ...string) {
	t.Helper()
	if got := e.took(); !slices.Equal(got, want) {
		t.Errorf("%s: wanted %q, got %q", what, want, got)
	}
}

// Each of the floor's moments asks for its sound: a move, a page, a row and a choice tick; zoom
// plays its two notes; a sign-in, a redeem and a box found punched land; a game's card goes. A
// key that changes nothing asks for none.
func TestEachMomentAsksItsSound(t *testing.T) {
	h := aDay()
	tr := open(t, h, t.TempDir(), 120, 40, True)
	tr.listed(3)
	e := listening(tr)

	tr.press(engine.KeyDown)
	heard(t, e, "a move", "step")
	tr.press(engine.KeyUp)
	tr.press(engine.KeyUp) // the top already
	heard(t, e, "a move back, then none", "step")
	tr.press('-')
	heard(t, e, "two columns", "zoom")
	tr.press('-')
	tr.press('-')
	tr.press('-') // three is the most
	heard(t, e, "three columns, then none", "zoom")

	tr.press(engine.KeyTab)
	heard(t, e, "Tab", "step")
	tr.press('2') // Today already
	tr.press(engine.KeyDown)
	heard(t, e, "Today's next row", "step")

	tr.to('4', "the card", shows("1 of 3"))
	heard(t, e, "the card's page", "step")
	tr.press('j')
	tr.press('k')
	tr.press('k') // the top already
	heard(t, e, "the card's rows", "step", "step")
	h.mu.Lock()
	h.card.Boxes[1].Punched = true
	h.mu.Unlock()
	tr.f.Back("putt", nil)
	tr.until("the punch", shows("2 of 3"))
	heard(t, e, "a box found punched", "land")
	for range 4 {
		tr.press('j') // the switch
	}
	e.took()
	tr.press('l')
	tr.until("the card off", shows(cardOffLine))
	heard(t, e, "the card off", "step")

	tr.to('5', "the counter", shows("You have 120 tickets."))
	e.took()
	tr.press('l')
	heard(t, e, "the next prize", "step")
	tr.press(engine.KeyEnter)
	tr.typed("yes\n")
	tr.until("the redeem", says(words.Redeemed("mark", "dot", 100)))
	heard(t, e, "a redeem", "land")
	tr.until("the mark", func(s string) bool { return strings.Contains(head(s), "ada •") })
	heard(t, e, "the prize redeemed put in use")
	tr.press('h')
	tr.press(engine.KeyEnter)
	tr.until("none in use", shows(words.Using("mark", "none")))
	heard(t, e, "a prize used", "step", "step")

	tr.to('6', "You", shows("Sound"))
	e.took()
	tr.press(engine.KeyDown)
	tr.press(engine.KeyRight)
	tr.press(engine.KeyRight)
	tr.press(engine.KeyRight)
	tr.press(engine.KeyRight) // off, the last already
	heard(t, e, "the Intro row and its choices", "step", "step", "step", "step")
	tr.press(engine.KeyUp)
	tr.press(engine.KeyUp) // the top already
	heard(t, e, "the row up", "step")

	tr.press('1')
	tr.press(engine.KeyLeft) // breakshot, which is home: Today's row moved the cursor to putt
	e.took()
	tr.press(engine.KeyEnter)
	if tr.f.phase != phCard {
		t.Fatalf("wanted a game's card, got phase %d", tr.f.phase)
	}
	heard(t, e, "the card's first frame", "go")
}

// Signing in lands, once, where the sign-in began: S from Today ends back on Today.
func TestASignInLands(t *testing.T) {
	h := &house{list: three(), card: &arcade.Card{}}
	tr := open(t, h, t.TempDir(), 80, 24, True)
	tr.listed(3)
	tr.press('2')
	e := listening(tr)
	tr.press('S')
	tr.typed("ada@example.com\n")
	tr.until("the code", shows(words.CodeSent))
	e.took() // the page that asks
	tr.typed("123456\n")
	tr.until("signed in", func(string) bool { return tr.f.signedIn && tr.f.page == pgToday })
	if got := e.took(); len(got) == 0 || got[0] != "land" || slices.Index(got[1:], "land") >= 0 {
		t.Errorf("wanted one land as the sign-in took, got %q", got)
	}
}

// The title's Enter plays the key, every form; Develop plays a tone as its voices come up and lands
// on its cursor; short and still land as they end. A key that ends the reveal plays none of its own.
func TestTheIntroAsksItsSounds(t *testing.T) {
	it := opened(t, Full, 80, 24, True)
	e := listening(it.trip)
	it.after(0.4)
	heard(t, e, "the title at rest")
	it.at = t0
	it.press(engine.KeyEnter)
	heard(t, e, "Enter on the title", "key")
	it.after(dFloor - 0.01)
	heard(t, e, "before the voices")
	it.after(dFloor)
	it.after(dFloor + 0.1)
	heard(t, e, "the voices", "pad")
	it.after(dCursorAt)
	it.after(revealEnd(Full))
	it.after(revealEnd(Full) + 1)
	heard(t, e, "the cursor, then the floor", "land")
	if it.f.phase != phFloor {
		t.Errorf("wanted the floor, got phase %d", it.f.phase)
	}

	it = opened(t, Full, 80, 24, True)
	e = listening(it.trip)
	it.press(' ')
	it.after(0.1)
	it.press(engine.KeyEnter)
	it.after(5)
	heard(t, e, "Develop ended by a key", "key")

	for _, form := range []Form{Short, Still} {
		it := opened(t, form, 80, 24, True)
		e := listening(it.trip)
		it.press(engine.KeyEnter)
		it.after(revealEnd(form) - 0.01)
		heard(t, e, "Enter", "key")
		it.after(revealEnd(form))
		it.after(revealEnd(form) + 1)
		heard(t, e, "the reveal's end", "land")

		it = opened(t, form, 80, 24, True)
		e = listening(it.trip)
		it.press(engine.KeyEnter)
		it.after(0.05)
		it.press(engine.KeyRight)
		it.after(5)
		heard(t, e, "Right in the reveal", "key", "step")
	}
}

// Off plays nothing: none of the floor's moments, nor the title's, nor Develop's.
func TestSoundOffPlaysNothing(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "floor.json"), []byte(`{"sound":"off"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	h := aDay()
	tr := open(t, h, dir, 120, 40, True)
	tr.listed(3)
	e := listening(tr)
	for _, k := range []engine.Key{engine.KeyDown, '-', engine.KeyTab, engine.KeyDown, '4', 'j', '6', engine.KeyDown, engine.KeyRight, '1', engine.KeyUp} {
		tr.press(k)
	}
	tr.press(engine.KeyEnter)
	if tr.f.phase != phCard {
		t.Fatalf("wanted a game's card, got phase %d", tr.f.phase)
	}
	heard(t, e, "the floor, sound off")

	it := opened(t, Full, 80, 24, True)
	e = listening(it.trip)
	it.f.mute = true
	it.press(engine.KeyEnter)
	for _, s := range []float64{dFloor, dCursorAt, revealEnd(Full) + 1} {
		it.after(s)
	}
	heard(t, e, "the title and Develop, sound off")
}

// M and the Sound row turn the same setting, which floor.json keeps for the next start. Turned on,
// the floor ticks; turned off, it plays nothing. In a field, M is a letter.
func TestMAndTheSoundRowSetTheSame(t *testing.T) {
	dir := t.TempDir()
	h := aDay()
	tr := open(t, h, dir, 120, 40, True)
	tr.listed(3)
	e := listening(tr)
	kept := func() string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, "floor.json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	tr.press('m')
	if !tr.f.mute || !strings.Contains(kept(), `"sound":"off"`) {
		t.Fatalf("M: wanted the sound off and kept, got %v, %s", tr.f.mute, kept())
	}
	heard(t, e, "M off")
	if again := New(h, Config{Dir: dir, Now: func() time.Time { return day9 }}); !again.mute {
		t.Error("the next start: wanted the sound off, as kept")
	} else {
		again.Close()
	}

	tr.to('6', "You", shows("Sound"))
	tr.press(engine.KeyDown)
	tr.press(engine.KeyDown) // Sound
	if screen := tr.fb.String(); !strings.Contains(screen, "Sound      on  [off]") || !strings.Contains(screen, soundOff) {
		t.Errorf("wanted the Sound row on off, and its sentence, got\n%s", screen)
	}
	tr.press(engine.KeyRight) // off, already
	tr.press(engine.KeyLeft)
	if tr.f.mute || !strings.Contains(kept(), `"sound":"on"`) {
		t.Fatalf("Left: wanted the sound on and kept, got %v, %s", tr.f.mute, kept())
	}
	heard(t, e, "the row on", "step")
	if screen := tr.fb.String(); !strings.Contains(screen, "Sound      [on]  off") || !strings.Contains(screen, soundOn) {
		t.Errorf("wanted the Sound row on on, and its sentence, got\n%s", screen)
	}
	tr.press(engine.KeyLeft) // on, already
	tr.press(engine.KeyEnter)
	heard(t, e, "Left and Enter on on")
	tr.press('M')
	if !tr.f.mute || !strings.Contains(kept(), `"sound":"off"`) {
		t.Fatalf("M on You: wanted the sound off and kept, got %v, %s", tr.f.mute, kept())
	}
	tr.press('m')
	heard(t, e, "M off, then on", "step")
	tr.kb.Press('m')
	tr.frame()
	tr.kb.Press('m') // held: the key repeats
	tr.frame()
	tr.kb.Release('m')
	if !tr.f.mute {
		t.Error("M held: wanted the sound turned off once, not back and forth as the key repeats")
	}
	tr.press('m')
	if again := New(h, Config{Dir: dir, Now: func() time.Time { return day9 }}); again.mute {
		t.Error("the next start: wanted the sound on, as kept")
	} else {
		again.Close()
	}

	// Enter on a guest's Sound row signs nobody in, as on Intro; and a guest's field takes M as a
	// letter.
	g := open(t, &house{list: three()}, t.TempDir(), 80, 24, True)
	g.listed(3)
	g.to('6', "You", shows("Sound"))
	g.press(engine.KeyDown)
	g.press(engine.KeyDown) // Sound
	g.press(engine.KeyEnter)
	if g.f.field != nil {
		t.Errorf("Enter on a guest's Sound row: wanted no field, got %q", g.f.fieldFor)
	}
	g.press('S')
	g.typed("m")
	if g.f.mute || g.f.field == nil || g.f.field.Text != "m" || g.f.fieldFor != "email" {
		t.Errorf("M in the email field: wanted it typed and the sound kept on, got mute %v\n%s", g.f.mute, g.fb.String())
	}
}

// A game played and back leaves the floor its speaker: what comes after asks it still.
func TestTheSpeakerOutlivesAGame(t *testing.T) {
	it := opened(t, Off, 80, 24, True)
	e := listening(it.trip)
	it.press(engine.KeyEnter)
	it.after(0.1) // the card's first frame
	for n := 0; n < 1000 && it.f.Play() == ""; n++ {
		time.Sleep(time.Millisecond)
		it.after(6) // past the card's least, once the token has answered
	}
	if it.f.Play() == "" {
		t.Fatalf("wanted a game started, got phase %d, asked %v", it.f.phase, it.h.asked)
	}
	it.f.Back(it.f.Play(), nil)
	it.after(7)
	e.took()
	it.press(engine.KeyRight)
	heard(t, e, "a move after the game", "step")
	if _, ok := any(&speaker{}).(interface{ Close() error }); ok {
		t.Error("the speaker has a Close: glonk.dev/sound's ends the program's sound, a game's with it")
	}
}

// Over SSH no device is opened, since the sound would play on the far machine.
func TestNoDeviceOverSSH(t *testing.T) {
	for _, v := range []string{"SSH_CONNECTION", "SSH_TTY"} {
		var opens atomic.Int32
		s := listen(func(k string) string {
			if k == v {
				return "x"
			}
			return ""
		}, func(*sound.Mixer) error { opens.Add(1); return nil })
		time.Sleep(100 * time.Millisecond)
		s.Cue("key")
		if opens.Load() != 0 || s.on.Load() != nil {
			t.Errorf("%s set: wanted no device opened, got %d", v, opens.Load())
		}
	}
}

// The device opens in the background, never waited on: a sound asked before it is open is dropped,
// and one asked after plays. One that will not open is silence, and no error.
func TestTheDeviceOpensInTheBackground(t *testing.T) {
	gate := make(chan struct{})
	var m *sound.Mixer
	var opens atomic.Int32
	start := time.Now()
	s := listen(func(string) string { return "" }, func(got *sound.Mixer) error {
		opens.Add(1)
		m = got
		<-gate
		return nil
	})
	if time.Since(start) > 50*time.Millisecond {
		t.Errorf("wanted OpenSpeaker to return at once, took %v", time.Since(start))
	}
	s.Cue("key") // before the device: dropped
	close(gate)
	for deadline := time.Now().Add(5 * time.Second); s.on.Load() == nil; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("waited 5 s for the device")
		}
	}
	buf := make([]float32, 2*sound.Rate)
	if m.Read(buf); slices.ContainsFunc(buf, func(v float32) bool { return v != 0 }) {
		t.Error("a sound asked before the device was open played")
	}
	s.Cue("nothing by this name")
	s.Cue("key")
	if m.Read(buf); !slices.ContainsFunc(buf, func(v float32) bool { return v != 0 }) {
		t.Error("a sound asked once the device was open did not play")
	}
	if opens.Load() != 1 {
		t.Errorf("wanted one open, got %d", opens.Load())
	}

	failed := listen(func(string) string { return "" }, func(*sound.Mixer) error { return errors.New("no device") })
	time.Sleep(100 * time.Millisecond)
	failed.Cue("key")
	if failed.on.Load() != nil {
		t.Error("a device that did not open: wanted silence")
	}
}

// No test opens the machine's sound device, so no test makes a sound: tty1's own tests run tty1.
func TestATestOpensNoDevice(t *testing.T) {
	var asked bool
	was := opener
	opener = func(*sound.Mixer) (*sound.Speaker, error) { asked = true; return nil, nil }
	t.Cleanup(func() { opener = was })
	if err := openDevice(sound.NewMixer(1)); !errors.Is(err, errTest) || asked {
		t.Errorf("wanted the device refused in a test, got %v, asked %v", err, asked)
	}
}

// The six sounds are there, each as long as made.
func TestTheClips(t *testing.T) {
	cs := clips()
	for name, ms := range map[string]int{"key": 90, "pad": 1000, "land": 250, "go": 250, "step": 70, "zoom": 140} {
		c := cs[name]
		if c == nil {
			t.Errorf("no %s", name)
			continue
		}
		if d := c.Duration().Milliseconds(); d < int64(ms)-1 || d > int64(ms) {
			t.Errorf("%s: %d ms, want %d", name, d, ms)
		}
	}
	if len(cs) != 6 {
		t.Errorf("wanted six sounds, got %d", len(cs))
	}
}
