//go:build linux || darwin

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Nothing answers at this address: no test reaches the studio's site, releases or arcade.
var nowhere = []string{"TTY1_SITE=http://127.0.0.1:9", "TTY1_RELEASES=http://127.0.0.1:9", "TTY1_RELAY=http://127.0.0.1:9"}

// playing is tty1 alone on a terminal, on its floor, with putt home and started from it.
type playing struct {
	master *os.File
	fd     int
	before *unix.Termios // the terminal before tty1
	shown  func() string // what tty1 and putt have written to the terminal
	cmd    *exec.Cmd
	done   chan error // tty1's end
	child  int        // putt's process
	modes  string     // where putt kept the terminal's modes as it found them
}

// play opens the floor on a terminal, past its title, and starts putt there, which takes the
// terminal over as a game does: raw, its own screen, the cursor hidden.
func play(t *testing.T) *playing {
	t.Helper()
	master, slave := openPty(t)
	p := &playing{master: master, fd: int(slave.Fd()), done: make(chan error, 1)}
	if err := unix.IoctlSetWinsize(p.fd, unix.TIOCSWINSZ, &unix.Winsize{Col: 80, Row: 24}); err != nil {
		t.Fatalf("giving the terminal its size: %v", err)
	}
	var err error
	if p.before, err = unix.IoctlGetTermios(p.fd, getTermios); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	game, pid := filepath.Join(home, "games", "putt"), filepath.Join(home, "pid")
	p.modes = filepath.Join(home, "modes")
	if err := os.MkdirAll(game, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(game, "manifest.json"), []byte(`{"version": "v1.0.0"}`), 0o644)
	script := "#!/bin/sh\nstty -a > " + p.modes + "\nstty raw -echo\nprintf '\\033[?1049h\\033[?25l'\necho $$ > " + pid + ".new\nmv " + pid + ".new " + pid + "\nexec sleep 60\n"
	if err := os.WriteFile(filepath.Join(game, "putt"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	p.shown = collect(master)
	p.cmd = tty1(append([]string{"TTY1_HOME=" + home}, nowhere...))
	p.cmd.Stdin, p.cmd.Stdout, p.cmd.Stderr = slave, slave, slave
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { p.done <- p.cmd.Wait() }()
	t.Cleanup(func() {
		p.cmd.Process.Kill()
		if p.child > 0 { // 0 would be this test's own process group
			syscall.Kill(p.child, syscall.SIGKILL)
		}
	})

	// The floor opens on its title; the terminal does not answer the Probe, so in the still form.
	waitFor(t, "the title", func() bool { return strings.Contains(p.shown(), "Press") })
	master.WriteString("\r")
	waitFor(t, "the floor", func() bool { return strings.Contains(p.shown(), "putt(6)") })
	master.WriteString("\r")
	waitFor(t, "the game", func() bool {
		data, _ := os.ReadFile(pid)
		p.child, err = strconv.Atoi(strings.TrimSpace(string(data)))
		return err == nil
	})
	if raw, _ := unix.IoctlGetTermios(p.fd, getTermios); raw.Lflag&unix.ICANON != 0 {
		t.Fatal("the game did not leave the terminal raw, so nothing here is tested")
	}
	return p
}

// ended waits for tty1 to end, and says how.
func (p *playing) ended(t *testing.T) int {
	t.Helper()
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Fatalf("wanted tty1 to end within 10 s, and it had shown %q", p.shown())
	}
	if after, _ := unix.IoctlGetTermios(p.fd, getTermios); *after != *p.before {
		t.Errorf("the terminal was left as\n%+v\nnot as it was\n%+v", after, p.before)
	}
	return p.cmd.ProcessState.ExitCode()
}

// tty1 alone on a terminal opens the floor. A game started there that is killed mid-game, with
// the terminal left raw and its screen up, brings the floor back, and on Q the terminal is as it
// was before tty1.
func TestTheTerminalIsRestoredAfterAGameIsKilled(t *testing.T) {
	p := play(t)
	at := len(p.shown())
	if err := syscall.Kill(p.child, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the floor again", func() bool {
		after := p.shown()[at:]
		return strings.Contains(after, "\x1b[?1049h") && strings.Contains(after, "putt(6)")
	})
	// Before the floor came back, the game's screen was left and the cursor shown again.
	if cut, _, _ := strings.Cut(p.shown()[at:], "putt(6)"); !strings.Contains(cut, "\x1b[?1049l") || !strings.Contains(cut, "\x1b[?25h") {
		t.Errorf("wanted the game's screen left and the cursor shown, got %q", cut)
	}
	p.master.WriteString("q")
	if status := p.ended(t); status != 0 {
		t.Errorf("wanted status 0 at Q, got %d", status)
	}
}

// The game starts on the terminal as the player had it, not as tty1 held it raw across the gap
// after its card: what it prints after its own Run, or as it fails, comes out as lines.
func TestAGameStartsOnTheTerminalAsThePlayerHadIt(t *testing.T) {
	p := play(t)
	modes, _ := os.ReadFile(p.modes)
	fields := strings.Fields(string(modes))
	for _, want := range []string{"icanon", "echo", "opost", "onlcr"} {
		if !slices.Contains(fields, want) {
			t.Errorf("wanted the game started with %s on, found the terminal\n%s", want, modes)
		}
	}
}

// A SIGTERM sent to tty1 while a game plays reaches the game, and once it has ended tty1 ends as
// the signal would have ended it, with the terminal as it was.
func TestASignalToTty1EndsTheGameAndTty1(t *testing.T) {
	p := play(t)
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if status := p.ended(t); status != 128+int(syscall.SIGTERM) {
		t.Errorf("wanted status %d, got %d", 128+int(syscall.SIGTERM), status)
	}
	if syscall.Kill(p.child, 0) == nil {
		t.Error("the game still runs")
	}
}

// Off a terminal, tty1 alone prints its help, as it always did: the short one, as tty1 help does.
func TestTty1AloneOffATerminalPrintsItsHelp(t *testing.T) {
	help, err := tty1(nil, "help").Output()
	if err != nil {
		t.Fatal(err)
	}
	cmd := tty1(append([]string{"TTY1_HOME=" + t.TempDir()}, nowhere...))
	var out bytes.Buffer
	cmd.Stdin, cmd.Stdout = strings.NewReader(""), &out
	if err := cmd.Run(); err != nil || out.String() != string(help) || !strings.HasPrefix(out.String(), "  tty1 ") {
		t.Errorf("tty1 off a terminal = %v %q, want its help, %q", err, out.String(), help)
	}
}

// byNameOn runs tty1 putt with args on a terminal 80 by 24 that answers nothing, putt being the
// script given, and returns tty1's status and all the terminal was sent. The terminal is as it
// was before tty1 once it has ended.
func byNameOn(t *testing.T, script string, args ...string) (int, string) {
	t.Helper()
	return ptyRun(t, script, "", nil, append([]string{"putt"}, args...)...)
}

// ptyRun runs tty1 with args on a terminal 80 by 24 that answers nothing, with putt home as the
// script given, after the shell line first if it is not empty, runs during while tty1 runs if it is
// not nil, and returns tty1's status and all the terminal was sent. The terminal is as it was
// before tty1 once it has ended.
func ptyRun(t *testing.T, script, first string, during func(tty1 *os.Process, shown func() string), args ...string) (int, string) {
	t.Helper()
	master, slave := openPty(t)
	fd := int(slave.Fd())
	if err := unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Col: 80, Row: 24}); err != nil {
		t.Fatalf("giving the terminal its size: %v", err)
	}
	before, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	game := filepath.Join(home, "games", "putt")
	if err := os.MkdirAll(game, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(game, "manifest.json"), []byte(`{"version": "v1.0.0"}`), 0o644)
	if err := os.WriteFile(filepath.Join(game, "putt"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	shown := collect(master)
	cmd := tty1(append([]string{"TTY1_HOME=" + home}, nowhere...), args...)
	if first != "" { // the shell execs tty1 in its place, so that its process is tty1's
		cmd.Path, cmd.Args = "/bin/sh", append([]string{"/bin/sh", "-c", first + `; exec "$0" "$@"`}, cmd.Args...)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	if during != nil {
		during(cmd.Process, shown)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		cmd.Process.Kill()
		t.Fatalf("wanted tty1 %s to end within 10 s, and it had shown %q", strings.Join(args, " "), shown())
	}
	if after, _ := unix.IoctlGetTermios(fd, getTermios); *after != *before {
		t.Errorf("the terminal was left as\n%+v\nnot as it was\n%+v", after, before)
	}
	return cmd.ProcessState.ExitCode(), shown()
}

// lastAfter says whether the last of on comes after the last of off in out.
func lastAfter(out, on, off string) bool {
	return strings.LastIndex(out, on) > strings.LastIndex(out, off)
}

// tty1 NAME on a terminal ends as its game did. A game named with arguments starts as tty1 run
// starts it, with no card, so what it prints reaches the terminal as the player has it; one
// named alone goes through its card, and when it ends badly the terminal is let go of; one a
// signal ended ends tty1 as the signal would have.
func TestAGameByNameOnATerminalEndsAsItDid(t *testing.T) {
	status, shown := byNameOn(t, "echo 'putt v1.0.0'", "-version")
	if status != 0 || !strings.Contains(shown, "putt v1.0.0") || strings.Contains(shown, "\x1b[?1049h") {
		t.Errorf("tty1 putt -version: wanted status 0, its line, and no card, got %d and %q", status, shown)
	}
	status, shown = byNameOn(t, "echo 'putt cannot start'; exit 1")
	if status != 1 || !strings.Contains(shown, "\x1b[?1049h") {
		t.Errorf("tty1 putt that ends badly: wanted status 1 after its card, got %d and %q", status, shown)
	}
	for on, off := range map[string]string{"\x1b[?1049l": "\x1b[?1049h", "\x1b[?25h": "\x1b[?25l", "\x1b[?7h": "\x1b[?7l"} {
		if !lastAfter(shown, on, off) {
			t.Errorf("tty1 putt that ends badly: wanted %q last, after %q", on, off)
		}
	}
	if status, _ = byNameOn(t, "kill -TERM $$"); status != 128+int(syscall.SIGTERM) {
		t.Errorf("tty1 putt that a SIGTERM ends: wanted status %d, got %d", 128+int(syscall.SIGTERM), status)
	}
}

// tty1 started with SIGHUP ignored, as under nohup, leaves it ignored: a hang-up as it asks the
// terminal does not end it, and the game it starts has it ignored too.
func TestAHangUpIgnoredStaysIgnored(t *testing.T) {
	survived := filepath.Join(t.TempDir(), "survived")
	status, shown := ptyRun(t, "kill -HUP $$; touch "+survived, "trap '' HUP", func(tty1 *os.Process, shown func() string) {
		waitFor(t, "the terminal asked", func() bool { return strings.Contains(shown(), "\x1b[c") })
		tty1.Signal(syscall.SIGHUP)
	}, "putt")
	if _, err := os.Stat(survived); status != 0 || err != nil {
		t.Errorf("wanted tty1 and its game through their hang-ups, got status %d, the game through %v, and %q", status, err == nil, shown)
	}
}

// A signal that comes while tty1 asks the terminal what it can do, before the floor or a game's
// card, ends tty1 as it would have, once the terminal is back as the question found it: nothing
// drawn and no game started.
func TestASignalAsTty1AsksTheTerminalEndsIt(t *testing.T) {
	for _, c := range []struct {
		sent syscall.Signal
		args []string
	}{{syscall.SIGTERM, nil}, {syscall.SIGHUP, nil}, {syscall.SIGINT, nil}, {syscall.SIGHUP, []string{"putt"}}, {syscall.SIGTERM, []string{"putt"}}} {
		what := "tty1 " + strings.Join(c.args, " ") + ", " + c.sent.String()
		marked := filepath.Join(t.TempDir(), "started")
		status, shown := ptyRun(t, "touch "+marked, "", func(tty1 *os.Process, shown func() string) {
			waitFor(t, "the terminal asked", func() bool { return strings.Contains(shown(), "\x1b[c") })
			tty1.Signal(c.sent)
		}, c.args...)
		_, err := os.Stat(marked)
		if status != 128+int(c.sent) || strings.Contains(shown, "\x1b[?1049h") || err == nil {
			t.Errorf("%s: wanted status %d, nothing drawn and no game, got %d, started %v and %q", what, 128+int(c.sent), status, err == nil, shown)
		}
	}
}

// Two games marked with F on the floor, on a terminal 80 by 24, come first the next time tty1
// opens it, A to Z, each with its mark. Without colour the wall is names in columns, written in
// the wall's order.
func TestFavouritesMarkedOnTheFloorComeFirstNextTime(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"barrage", "putt", "rustwake"} {
		game := filepath.Join(home, "games", name)
		if err := os.MkdirAll(game, 0o755); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(game, "manifest.json"), []byte(`{"version": "v1.0.0"}`), 0o644)
		os.WriteFile(filepath.Join(game, name), []byte("#!/bin/sh\n"), 0o755)
	}
	fav := func() []string {
		var s struct{ Fav []string }
		data, _ := os.ReadFile(filepath.Join(home, "floor.json"))
		json.Unmarshal(data, &s)
		return s.Fav
	}
	// open starts tty1 on its floor, and returns the terminal's end, what tty1 has written since
	// the floor came up, and tty1's end.
	open := func() (*os.File, func() string, chan error) {
		master, slave := openPty(t)
		if err := unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Col: 80, Row: 24}); err != nil {
			t.Fatalf("giving the terminal its size: %v", err)
		}
		shown := collect(master)
		cmd := tty1(append([]string{"TTY1_HOME=" + home, "NO_COLOR=1"}, nowhere...))
		cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cmd.Process.Kill() })
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		waitFor(t, "the title", func() bool { return strings.Contains(shown(), "Press") })
		at := len(shown())
		master.WriteString("\r")
		since := func() string { return shown()[at:] }
		waitFor(t, "the floor", func() bool { return strings.Contains(since(), "rustwake(6)") })
		return master, since, done
	}
	quit := func(master *os.File, done chan error) {
		master.WriteString("q")
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("tty1 ended with %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("tty1 did not end at Q")
		}
	}

	master, _, done := open()
	master.WriteString("llf") // barrage, putt, rustwake: the third
	waitFor(t, "rustwake marked", func() bool { return slices.Equal(fav(), []string{"rustwake"}) })
	master.WriteString("hf")
	waitFor(t, "putt marked", func() bool { return slices.Equal(fav(), []string{"rustwake", "putt"}) })
	quit(master, done)

	master, shown, done := open()
	waitFor(t, "the marks", func() bool { return strings.Contains(shown(), "rustwake(6)*") })
	s := shown()
	if p, r, b := strings.Index(s, "putt(6)*"), strings.Index(s, "rustwake(6)*"), strings.Index(s, "barrage(6)"); p < 0 || p > r || r > b {
		t.Errorf("wanted putt, rustwake and barrage in that order, putt and rustwake marked, got %q", s)
	}
	quit(master, done)
}
