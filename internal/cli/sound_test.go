package cli

import (
	"context"
	"io"
	"os"
	"sync"
	"testing"
	"time"

	"glonk.dev/engine"

	"usr.games/tty1/internal/floor"
)

// ear is a floor.Speaker that keeps the names of the sounds asked of it, and plays none.
type ear struct {
	mu    sync.Mutex
	heard []string
}

func (e *ear) Cue(name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.heard = append(e.heard, name)
}

func (e *ear) Open() {}

func (e *ear) count(name string) (n int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, h := range e.heard {
		if h == name {
			n++
		}
	}
	return n
}

// floorUntilQ runs the floor on in and out, with keys read from a pipe, presses Enter for each
// game in games, and Q after: it returns once the floor has ended, and how many games started.
func floorUntilQ(t *testing.T, w *world, out io.Writer, games int) int {
	t.Helper()
	started := make(chan struct{})
	w.app.Child = func(string, []string, []string, <-chan os.Signal) (int, error) {
		started <- struct{}{}
		return 0, nil
	}
	keys, typed, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer typed.Close()
	status := make(chan int)
	go func() {
		status <- w.app.Floor(context.Background(), engine.Config{Width: 80, Height: 24, Input: keys, Output: out})
	}()
	n := 0
	for range games {
		typed.WriteString("\r")
		select {
		case <-started:
			n++
		case <-time.After(10 * time.Second):
			t.Fatal("no game started")
		}
		time.Sleep(300 * time.Millisecond) // the floor again
	}
	typed.WriteString("q")
	select {
	case s := <-status:
		if s != 0 {
			t.Fatalf("wanted status 0 at Q, got %d: %s", s, w.err.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the floor did not end at Q")
	}
	return n
}

// Off a terminal the floor opens no sound device: tty1's input and the floor's screen must both be
// one.
func TestNoSpeakerOffATerminal(t *testing.T) {
	for _, c := range []struct {
		what    string
		in, out bool
	}{{"neither a terminal", false, false}, {"input alone a terminal", true, false}, {"the screen alone a terminal", false, true}} {
		w := newWorld(t)
		onTheFloor(t, w)
		w.app.Now = func() time.Time { return noon }
		w.app.Speaker = func(func(string) string) floor.Speaker {
			t.Errorf("%s: a speaker opened", c.what)
			return nil
		}
		master, slave := openPty(t)
		go io.Copy(io.Discard, master)
		w.app.In, w.app.Probe = nil, func() (engine.Terminal, error) { return engine.Terminal{IsTerminal: true, Width: 80, Height: 24}, nil }
		if c.in {
			w.app.In = slave
		}
		var out io.Writer = io.Discard
		if c.out {
			out = slave
		}
		floorUntilQ(t, w, out, 1)
	}
}

// On a terminal the floor opens its speaker once, reading tty1's environment, and keeps it across
// games: a game plays its own sound meanwhile, and the floor's comes back after it.
func TestOneSpeakerAcrossGames(t *testing.T) {
	w := newWorld(t)
	onTheFloor(t, w)
	w.app.Now = func() time.Time { return noon }
	w.app.Environ = []string{"TTY1_INTRO=off", "SSH_TTY=/dev/ttys999"}
	w.app.Probe = func() (engine.Terminal, error) { return engine.Terminal{IsTerminal: true, Width: 80, Height: 24}, nil }
	master, slave := openPty(t)
	go io.Copy(io.Discard, master)
	w.app.In = slave
	e := &ear{}
	opens := 0
	w.app.Speaker = func(getenv func(string) string) floor.Speaker {
		opens++
		if getenv("SSH_TTY") != "/dev/ttys999" {
			t.Errorf("the speaker was not given tty1's environment: SSH_TTY is %q", getenv("SSH_TTY"))
		}
		return e
	}
	if n := floorUntilQ(t, w, slave, 2); n != 2 {
		t.Fatalf("wanted two games played, got %d", n)
	}
	if opens != 1 || e.count("go") != 2 {
		t.Errorf("wanted one speaker for both games, each card heard on it: opened %d, cards heard %d", opens, e.count("go"))
	}
}
