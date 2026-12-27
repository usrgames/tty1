// Command tty1 is the usr.games launcher: it brings the games home, keeps them current, and
// starts them. Alone in a terminal it opens the floor, a wall of the games to walk and play.
//
//	tty1
//	tty1 ls
//	tty1 rustwake
//	tty1 install rustwake
//	tty1 doctor
//	tty1 man rustwake
//
// It asks the site for the list of games and each game's repository for its newest release,
// checks a release against the studio's signature before anything of it is unpacked, and keeps
// what it installs in one folder of its own, ~/.local/share/tty1, or %LOCALAPPDATA%\tty1 on
// Windows. It also signs a player in to the arcade, and keeps the session in that folder. Four
// variables point it elsewhere, for trying it out: TTY1_HOME for that folder, TTY1_SITE for the
// site, TTY1_RELEASES for where the release repositories are, and TTY1_RELAY for where to sign in.
// None of them changes whose signature it accepts.
package main

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"syscall"
	"time"

	"glonk.dev/engine"
	"golang.org/x/term"

	"usr.games/tty1/internal/arcade"
	"usr.games/tty1/internal/cli"
	"usr.games/tty1/internal/fetch"
	"usr.games/tty1/internal/floor"
	"usr.games/tty1/internal/release"
	"usr.games/tty1/internal/shelf"
)

// version is set when a release is built. A tty1 built any other way has "dev" here.
var version = "dev"

// The manual page is built into the program, so that `tty1 man` has it however tty1 was installed.
//
//go:embed man/tty1.1
var manual []byte

func main() { os.Exit(launch()) }

// launch is tty1, from its command line to its exit status.
func launch() int {
	leave := console()
	defer leave()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	games, err := shelf.Find(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	// Built by `go install`, tty1 still knows which version it is, from what Go recorded. It
	// only replaces itself when a release built it: otherwise it is someone else's to update.
	v, released := version, version != "dev"
	if info, ok := debug.ReadBuildInfo(); !released && ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		v = info.Main.Version
	}
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		released = false
	}
	or := func(key, otherwise string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return otherwise
	}
	app := &cli.App{
		In: os.Stdin, Out: os.Stdout, Err: os.Stderr,
		Shelf:   games,
		Net:     fetch.Client{Site: or("TTY1_SITE", fetch.Site), Releases: or("TTY1_RELEASES", fetch.Releases), Agent: "tty1/" + v},
		Signers: release.Studio(),
		Now:     time.Now,
		OS:      runtime.GOOS, Arch: runtime.GOARCH,
		Version: v, Released: released, Self: self,
		Exec:    func(program string, args, env []string) error { return become(program, args, env, leave) },
		Child:   child,
		PathKey: "Environment",
		Environ: os.Environ(),
		Relay:   or("TTY1_RELAY", arcade.Relay),
		// What a game asks its terminal as it starts, for tty1 doctor.
		Probe:   func() (engine.Terminal, error) { return engine.Probe(engine.Config{}) },
		Manual:  manual,
		Speaker: floor.NewSpeaker,
	}
	app.ClearOld()
	if len(os.Args) == 1 && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) {
		// The floor's Run catches the signals that end it, which it cannot while they are
		// caught here.
		stop()
		return app.Floor(context.Background(), engine.Config{})
	}
	return app.Run(ctx, os.Args[1:])
}

// child runs a game as tty1's child, on the same terminal, passes it each signal sent on signals,
// and returns how it ended: from the floor, the floor comes back however that was.
func child(program string, args, env []string, signals <-chan os.Signal) (int, error) {
	cmd := &exec.Cmd{Path: program, Args: args, Env: env, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	waited := make(chan struct{})
	go func() {
		for {
			select {
			case s := <-signals:
				// One sent as it ends finds it gone. Windows sends none on: a console that is
				// closing tells the game itself, as it told tty1.
				_ = cmd.Process.Signal(s)
			case <-waited:
				return
			}
		}
	}()
	err := cmd.Wait()
	close(waited)
	if cmd.ProcessState == nil {
		return 0, err // never waited for: nothing is known of how it ended
	}
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return -int(ws.Signal()), nil // which signal, that ExitCode does not say
	}
	return cmd.ProcessState.ExitCode(), nil
}
