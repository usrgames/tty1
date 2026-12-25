//go:build linux || darwin

package main

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// images is how many images out sent the terminal, and how many of them it did not delete.
func images(out string) (sent, left int) {
	have := map[string]bool{}
	for _, part := range strings.Split(out, "\x1b_G")[1:] {
		head, _, _ := strings.Cut(part, "\x1b\\")
		head, _, _ = strings.Cut(head, ";")
		f := map[string]string{}
		for _, kv := range strings.Split(head, ",") {
			k, v, _ := strings.Cut(kv, "=")
			f[k] = v
		}
		switch {
		case f["i"] == "" || f["a"] == "q": // more of the last one, or the question
		case f["a"] == "d":
			delete(have, f["i"])
		default:
			have[f["i"]] = true
			sent++
		}
	}
	return sent, len(have)
}

// answer plays a terminal that shows pictures, and says so to each question it is asked, until the
// test ends.
func answer(t *testing.T, master *os.File, shown func() string) {
	over := make(chan struct{})
	t.Cleanup(func() { close(over) })
	go func() {
		for at := 0; ; time.Sleep(time.Millisecond) {
			select {
			case <-over:
				return
			default:
			}
			// A question ends in the one every terminal answers.
			asked, _, ok := strings.Cut(shown()[at:], "\x1b[c")
			if !ok {
				continue
			}
			at += len(asked) + len("\x1b[c")
			if strings.Contains(asked, "\x1b[16t") {
				master.WriteString("\x1b[6;16;8t") // a cell is 16 pixels high and 8 wide
			}
			if _, q, ok := strings.Cut(asked, "\x1b_Ga=q"); ok {
				_, id, _ := strings.Cut(q, "i=")
				id, _, _ = strings.Cut(id, ";")
				master.WriteString("\x1b_Gi=" + id + ";OK\x1b\\")
			}
			master.WriteString("\x1b[?62c")
		}
	}()
}

// On a terminal that shows pictures the floor sends its stills as images, and leaves none behind:
// not when a game starts, and not when tty1 ends, however it does.
func TestNoPictureIsLeftOnTheTerminal(t *testing.T) {
	for what, end := range map[string]func(master *os.File, tty1 *os.Process){
		"Q":       func(master *os.File, _ *os.Process) { master.WriteString("q") },
		"Ctrl-C":  func(master *os.File, _ *os.Process) { master.WriteString("\x03") },
		"SIGTERM": func(_ *os.File, tty1 *os.Process) { tty1.Signal(syscall.SIGTERM) },
	} {
		t.Run(what, func(t *testing.T) {
			master, slave := openPty(t)
			if err := unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Col: 80, Row: 24, Xpixel: 640, Ypixel: 384}); err != nil {
				t.Fatalf("giving the terminal its size: %v", err)
			}
			home := t.TempDir()
			for name, data := range map[string]string{"games/putt/manifest.json": `{"version": "v1.0.0"}`, "games/putt/putt": "#!/bin/sh\nprintf '<game>'\n"} {
				p := filepath.Join(home, name)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(data), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			img := image.NewRGBA(image.Rect(0, 0, 132, 68))
			for y := range 68 {
				for x := range 132 {
					img.Set(x, y, color.RGBA{uint8(x), uint8(3 * y), 90, 255})
				}
			}
			if err := os.Mkdir(filepath.Join(home, "pictures"), 0o755); err != nil {
				t.Fatal(err)
			}
			f, err := os.Create(filepath.Join(home, "pictures", "putt.png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
			f.Close()

			shown := collect(master)
			answer(t, master, shown)
			cmd := tty1(append([]string{"TTY1_HOME=" + home, "TTY1_INTRO=short", "TERM=xterm-ghostty", "TERM_PROGRAM=ghostty", "COLORTERM=truecolor",
				"NO_COLOR=", "SSH_CONNECTION=", "SSH_CLIENT=", "SSH_TTY=", "TMUX=", "STY="}, nowhere...))
			cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { cmd.Process.Kill() })
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()

			pictured := func(out string) bool { _, left := images(out); return left > 0 }
			waitFor(t, "the title", func() bool { return strings.Contains(shown(), "Press") })
			master.WriteString("\r")
			waitFor(t, "the floor's picture", func() bool { return pictured(shown()) })
			master.WriteString("\r")
			waitFor(t, "the game", func() bool { return strings.Contains(shown(), "<game>") })
			before, _, _ := strings.Cut(shown(), "<game>")
			if _, left := images(before); left > 0 {
				t.Errorf("%d images were left as the game started", left)
			}
			waitFor(t, "the floor's picture again", func() bool { return pictured(shown()[len(before):]) })
			end(master, cmd.Process)
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("tty1 did not end within 10 s")
			}
			waitFor(t, "the end of what it wrote", func() bool { return lastAfter(shown(), "\x1b[?1049l", "\x1b[?1049h") })
			if sent, left := images(shown()); sent < 2 || left > 0 {
				t.Errorf("of %d images sent, %d were left on the terminal", sent, left)
			}
		})
	}
}
