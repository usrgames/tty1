//go:build linux || darwin

package cli

import (
	"context"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"glonk.dev/engine"
	"golang.org/x/sys/unix"
)

// atTheHold is a terminal that runs at once, as tty1 writes the hold: in the gap between a card
// and its game.
type atTheHold struct {
	*recorder
	at   func()
	once sync.Once
}

func (h *atTheHold) Write(p []byte) (int, error) {
	n, err := h.recorder.Write(p)
	if strings.Contains(string(p), holdGlass) {
		h.once.Do(h.at)
	}
	return n, err
}

// onATerminal gives w's tty1 a pseudo-terminal to hold, and returns it and its modes as the
// player had them.
func onATerminal(t *testing.T, w *world) (int, *unix.Termios) {
	t.Helper()
	_, slave := openPty(t)
	w.app.In = slave
	fd := int(slave.Fd())
	before, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		t.Fatal(err)
	}
	return fd, before
}

// raw says whether the terminal at fd reads keys as they come, with nothing typed shown.
func raw(t *testing.T, fd int) bool {
	t.Helper()
	m, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		t.Fatal(err)
	}
	return m.Lflag&(unix.ICANON|unix.ECHO) == 0
}

// asThePlayerHadIt says whether the terminal at fd has the modes it had before tty1.
func asThePlayerHadIt(t *testing.T, fd int, before *unix.Termios) bool {
	t.Helper()
	m, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		t.Fatal(err)
	}
	return m.Lflag == before.Lflag && m.Oflag == before.Oflag && m.Iflag == before.Iflag
}

// signalled sends tty1 a signal and returns once it has come, a moment after this test's own
// catch of it, so that tty1's has it too.
func signalled(t *testing.T, s syscall.Signal) {
	t.Helper()
	came := make(chan os.Signal, 1)
	signal.Notify(came, s)
	defer signal.Stop(came)
	syscall.Kill(os.Getpid(), s)
	select {
	case <-came:
	case <-time.After(5 * time.Second):
		t.Fatalf("%v did not come", s)
	}
	time.Sleep(50 * time.Millisecond)
}

var ends = []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP}

// A signal that comes while tty1 NAME asks the terminal what it can do ends tty1 as it would have,
// once the terminal is back as the question found it, with no card and no game.
func TestASignalAsTty1NameAsksTheTerminalEndsIt(t *testing.T) {
	for _, sent := range ends {
		w, term, _ := byName(t, func(string, []string, []string, <-chan os.Signal) (int, error) {
			t.Errorf("%v: a game started", sent)
			return 0, nil
		})
		w.app.Probe = func() (engine.Terminal, error) {
			syscall.Kill(os.Getpid(), sent) // caught while the Probe holds the terminal, not fatal
			time.Sleep(100 * time.Millisecond)
			return engine.Terminal{IsTerminal: true, Width: 80, Height: 24}, nil
		}
		if s := w.app.Run(context.Background(), []string{"rustwake"}); s != 128+int(sent) || term.String() != "" || w.err.Len() != 0 {
			t.Errorf("%v: wanted status %d with nothing written, got %d, %q and %q", sent, 128+int(sent), s, term.String(), w.err.String())
		}
	}
}

// The gap between a card and its game is held raw, so that nothing typed shows over the still, and
// the game starts on the terminal as the player had it.
func TestTheGapIsRawAndTheGameFindsThePlayersModes(t *testing.T) {
	var fd int
	var before *unix.Termios
	gap, game := false, false
	w, rec, _ := byName(t, func(string, []string, []string, <-chan os.Signal) (int, error) {
		game = asThePlayerHadIt(t, fd, before)
		return 0, nil
	})
	fd, before = onATerminal(t, w)
	w.app.Out = &atTheHold{recorder: rec, at: func() { gap = raw(t, fd) }}
	if s := w.app.Run(context.Background(), []string{"rustwake"}); s != 0 {
		t.Fatalf("wanted status 0, got %d: %s", s, w.err.String())
	}
	if !gap || !game || !asThePlayerHadIt(t, fd, before) {
		t.Errorf("wanted the gap raw, and the game and the shell after it on the player's modes: gap raw %v, game %v, after %v", gap, game, asThePlayerHadIt(t, fd, before))
	}
}

// A signal that comes in the gap between a card and its game starts no game: tty1 lets go of the
// screen, gives the terminal back as the player had it, and ends as the signal would have ended
// it. So on the floor and by name.
func TestASignalInTheGapStartsNoGame(t *testing.T) {
	for _, sent := range ends {
		w, rec, _ := byName(t, func(string, []string, []string, <-chan os.Signal) (int, error) {
			t.Errorf("by name, %v: a game started", sent)
			return 0, nil
		})
		fd, before := onATerminal(t, w)
		w.app.Out = &atTheHold{recorder: rec, at: func() { signalled(t, sent) }}
		if s := w.app.Run(context.Background(), []string{"rustwake"}); s != 128+int(sent) {
			t.Errorf("by name, %v: wanted status %d, got %d: %s", sent, 128+int(sent), s, w.err.String())
		}
		gapEnd(t, "by name, "+sent.String(), rec.String(), fd, before)

		w = newWorld(t)
		onTheFloor(t, w)
		w.app.Child = func(string, []string, []string, <-chan os.Signal) (int, error) {
			t.Errorf("on the floor, %v: a game started", sent)
			return 0, nil
		}
		fd, before = onATerminal(t, w)
		in, keys, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		rec = &recorder{}
		status := make(chan int)
		go func() {
			status <- w.app.Floor(context.Background(), engine.Config{Width: 80, Height: 24, Input: in, Output: &atTheHold{recorder: rec, at: func() { signalled(t, sent) }}})
		}()
		keys.WriteString("\r")
		select {
		case s := <-status:
			if s != 128+int(sent) {
				t.Errorf("on the floor, %v: wanted status %d, got %d: %s", sent, 128+int(sent), s, w.err.String())
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("on the floor, %v: tty1 did not end", sent)
		}
		keys.Close()
		gapEnd(t, "on the floor, "+sent.String(), rec.String(), fd, before)
	}
}

// gapEnd checks what tty1 left after a signal in the gap: the screen let go of after the hold, no
// update left on, and the terminal as the player had it.
func gapEnd(t *testing.T, what, out string, fd int, before *unix.Termios) {
	t.Helper()
	_, after, ok := strings.Cut(out, syncBegin+holdGlass)
	if i := strings.Index(after, syncEnd); !ok || i < 0 || after[i+len(syncEnd):] != letGo {
		t.Errorf("%s: wanted the screen let go of after the hold, got %q", what, out[max(0, len(out)-80):])
	}
	if !lastAfter(out, syncEnd, syncBegin) || !asThePlayerHadIt(t, fd, before) {
		t.Errorf("%s: wanted no update left on and the terminal as the player had it", what)
	}
}
