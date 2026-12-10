//go:build linux || darwin

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Nothing answers at this address: no test reaches the studio's site, releases or arcade.
var nowhere = []string{"TTY1_SITE=http://127.0.0.1:9", "TTY1_RELEASES=http://127.0.0.1:9", "TTY1_RELAY=http://127.0.0.1:9"}

// tty1 alone on a terminal opens the floor. A game started there that is killed mid-game, with
// the terminal left raw and its screen up, brings the floor back, and on Q the terminal is as it
// was before tty1.
func TestTheTerminalIsRestoredAfterAGameIsKilled(t *testing.T) {
	master, slave := openPty(t)
	fd := int(slave.Fd())
	if err := unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Col: 80, Row: 24}); err != nil {
		t.Fatalf("giving the terminal its size: %v", err)
	}
	before, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		t.Fatal(err)
	}

	// putt, home, takes the terminal over as a game does and says who it is.
	home := t.TempDir()
	game, pid := filepath.Join(home, "games", "putt"), filepath.Join(home, "pid")
	if err := os.MkdirAll(game, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(game, "manifest.json"), []byte(`{"version": "v1.0.0"}`), 0o644)
	script := "#!/bin/sh\nstty raw -echo\nprintf '\\033[?1049h\\033[?25l'\necho $$ > " + pid + ".new\nmv " + pid + ".new " + pid + "\nexec sleep 60\n"
	if err := os.WriteFile(filepath.Join(game, "putt"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	shown := collect(master)
	cmd := tty1(append([]string{"TTY1_HOME=" + home}, nowhere...))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() { cmd.Process.Kill() })

	waitFor(t, "the floor", func() bool { return strings.Contains(shown(), "putt(6)") })
	master.WriteString("\r")
	var child int
	waitFor(t, "the game", func() bool {
		data, _ := os.ReadFile(pid)
		child, err = strconv.Atoi(strings.TrimSpace(string(data)))
		return err == nil
	})
	if raw, _ := unix.IoctlGetTermios(fd, getTermios); raw.Lflag&unix.ICANON != 0 {
		t.Fatal("the game did not leave the terminal raw, so nothing here is tested")
	}
	at := len(shown())
	if err := syscall.Kill(child, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the floor again", func() bool {
		after := shown()[at:]
		return strings.Contains(after, "\x1b[?1049h") && strings.Contains(after, "putt(6)")
	})
	// Before the floor came back, the game's screen was left and the cursor shown again.
	if cut, _, _ := strings.Cut(shown()[at:], "\x1b[?1049h"); !strings.Contains(cut, "\x1b[?1049l") || !strings.Contains(cut, "\x1b[?25h") {
		t.Errorf("wanted the game's screen left and the cursor shown, got %q", cut)
	}

	master.WriteString("q")
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("wanted tty1 to end at Q within 10 s, and it had shown %q", shown())
	}
	if status := cmd.ProcessState.ExitCode(); status != 0 {
		t.Errorf("wanted status 0, got %d", status)
	}
	if after, _ := unix.IoctlGetTermios(fd, getTermios); *after != *before {
		t.Errorf("the terminal was left as\n%+v\nnot as it was\n%+v", after, before)
	}
}

// Off a terminal, tty1 alone prints its help, as it always did.
func TestTty1AloneOffATerminalPrintsItsHelp(t *testing.T) {
	cmd := tty1(append([]string{"TTY1_HOME=" + t.TempDir()}, nowhere...))
	var out bytes.Buffer
	cmd.Stdin, cmd.Stdout = strings.NewReader(""), &out
	if err := cmd.Run(); err != nil || !strings.HasPrefix(out.String(), "tty1 is the usr.games launcher") {
		t.Errorf("tty1 off a terminal = %v %q, want its help", err, out.String())
	}
}
