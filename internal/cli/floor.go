package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"glonk.dev/engine"
	"golang.org/x/term"

	"usr.games/tty1/internal/arcade"
	"usr.games/tty1/internal/fetch"
	"usr.games/tty1/internal/floor"
	"usr.games/tty1/internal/version"
)

// leave is what a game turns off as it ends: its colours, the keyboard protocol it pushed, focus,
// mouse and paste reports, the hidden cursor, wrapping and its screen. tty1 sends it after a game
// a signal ended, which had no chance to.
const leave = "\x1b[0m\x1b[<u\x1b[?1004l\x1b[?1016l\x1b[?1006l\x1b[?1003l\x1b[?2004l\x1b[?25h\x1b[?7h\x1b[?1049l"

// Floor opens the floor, tty1 alone in a terminal: Enter there starts a game as a child of tty1,
// and when the game ends the floor opens again on it, until the player quits. screen is how Run
// reaches the terminal, left empty for this process's own.
func (a *App) Floor(ctx context.Context, screen engine.Config) int {
	colours := floor.ColoursOf(a.env("NO_COLOR"), a.env("COLORTERM"))
	screen.FPS, screen.Colors = 60, engine.ColorsTrue
	if colours == floor.Palette256 {
		screen.Colors = engine.Colors256
	}
	// The terminal as it was before anything of the floor's, put back after every game: a game
	// that dies leaves it raw, and Run would take raw for how the player had it.
	fd := -1
	if in, ok := a.In.(*os.File); ok {
		fd = int(in.Fd())
	}
	saved, terr := term.GetState(fd)

	f := floor.New(&asked{a: a}, floor.Config{Dir: a.Shelf.Dir(), Now: a.Now, Colours: colours})
	defer f.Close()
	for {
		if err := engine.Run(ctx, f, screen); err != nil {
			fmt.Fprintln(a.Err, printed(err))
			return 1
		}
		game := f.Play()
		if game == "" {
			return 0
		}
		end, err := a.child(ctx, game)
		if terr == nil {
			_ = term.Restore(fd, saved) // the floor's Run starts from it, whether or not it took
		}
		if end != 0 {
			return 128 + int(end) // as the signal would have ended tty1
		}
		f.Back(game, err)
	}
}

// child starts a game from the floor and waits for it to end. A SIGTERM or SIGHUP tty1 is sent
// meanwhile is passed on to the game and returned once it has ended, and the floor does not open
// again. Its error says why the game could not start, or that it ended with an error.
func (a *App) child(ctx context.Context, game string) (syscall.Signal, error) {
	program, ok := a.home(game)
	if !ok {
		return 0, fmt.Errorf("%s is not home.", game)
	}
	// The game has the terminal: a key that stops a program stops the game, and tty1 waits for it.
	sig := make(chan os.Signal, 4)
	signal.Notify(sig, os.Interrupt, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sig)
	var told syscall.Signal
	ending := func(s os.Signal) bool {
		if s != syscall.SIGTERM && s != syscall.SIGHUP {
			return false
		}
		told = s.(syscall.Signal)
		return true
	}
	pass, played, watched := make(chan os.Signal, 4), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watched)
		for {
			select {
			case s := <-sig:
				if ending(s) {
					select {
					case pass <- s:
					default: // the game has more than it can be waiting for
					}
				}
			case <-played:
				return
			}
		}
	}()
	status := 0
	b := *a
	b.Exec = func(path string, args, env []string) error {
		var err error
		status, err = a.Child(path, args, append(env, "TTY1_FLOOR=1"), pass)
		return err
	}
	err := b.start(ctx, game, program, nil)
	close(played)
	<-watched
	switch {
	case err != nil:
	case status < 0:
		io.WriteString(a.Out, leave) // a signal ended it before it could
	case status > 0:
		err = fmt.Errorf("%s ended with an error: exit status %d.", game, status)
	}
	for {
		select {
		case s := <-sig:
			ending(s) // with the game gone, tty1 ends in its place
		default:
			return told, err
		}
	}
}

// env returns the value of a variable of tty1's environment.
func (a *App) env(name string) string {
	for _, kv := range a.Environ {
		if len(kv) > len(name) && kv[:len(name)] == name && kv[len(name)] == '=' {
			return kv[len(name)+1:]
		}
	}
	return ""
}

// asked is tty1 as the floor asks it things. Nothing it does prints: the floor holds the terminal.
type asked struct {
	a *App

	mu      sync.Mutex
	session arcade.Session
	games   []fetch.Game // the list, as Listed last read it
	all     []fetch.Row
}

// Home returns the games installed, each row of a program that has rows.
func (s *asked) Home() []floor.Row {
	var rows []floor.Row
	for _, program := range s.a.installed() {
		names := s.a.Shelf.Rows(program)
		if len(names) == 0 {
			names = []string{program}
		}
		for _, name := range names {
			if fetch.Name(name) {
				rows = append(rows, floor.Row{Name: name, Ready: true})
			}
		}
	}
	return rows
}

// Listed returns the lines ls prints, as rows: the list's, then the games home it does not give.
func (s *asked) Listed(ctx context.Context) ([]floor.Row, error) {
	games, all, err := s.a.games(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.games, s.all = games, all
	s.mu.Unlock()
	versions := map[string]string{}
	for _, g := range games {
		versions[g.Name] = g.Version
	}
	kept, _ := usable(games, all)
	lines, listed := s.a.lines(games, kept)
	var rows []floor.Row
	for i, l := range lines {
		if refused(l.Name) != nil {
			continue // a list naming one of the studio's own programs makes no tile of it
		}
		r := floor.Row{Name: l.Name, Version: versions[l.Program], Listed: i < listed}
		// The list is the site's word, not the studio's signature: it is shown as words only.
		if r.Listed {
			r.Players, r.Blurb = Clean(l.Players), Clean(l.Blurb)
		}
		if program, ok := s.a.home(l.Name); ok {
			r.Ready = s.a.current(program, versions[program])
		}
		rows = append(rows, r)
	}
	return rows, nil
}

// current reports whether an installed program is no older than the release the list names.
func (a *App) current(program, listed string) bool {
	least, err := version.Parse(listed)
	if err != nil {
		return true // the list names none to be older than
	}
	have, _ := a.Shelf.Version(program)
	v, err := version.Parse(have)
	return err == nil && v.Compare(least) >= 0
}

// Picture returns a game's still from the site.
func (s *asked) Picture(ctx context.Context, game string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return s.a.Net.Picture(ctx, game)
}

// Player reads the session kept, which a game may have ended or begun.
func (s *asked) Player() (string, bool) {
	session, ok, err := s.a.signedIn()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.session = session
	return session.Handle, ok && err == nil
}

// signed returns the session Player last read, and the arcade it is good at.
func (s *asked) signed() (arcade.Session, arcade.Client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.session, s.a.client(s.session.Relay)
}

// ended forgets a session the arcade says has ended, as every command does.
func (s *asked) ended(err error) error {
	if arcade.Kind(err) == "session" {
		_ = arcade.Remove(s.a.Shelf.Session()) // the floor shows a guest's either way
	}
	return err
}

// Mark returns the mark on the player's profile.
func (s *asked) Mark(ctx context.Context) (string, error) {
	session, c := s.signed()
	p, err := c.ProfileOf(ctx, session.Token, session.Handle)
	return string(p.Mark), s.ended(err)
}

// Stamps returns the player's stamps.
func (s *asked) Stamps(ctx context.Context) (arcade.Stamps, error) {
	session, c := s.signed()
	stamps, err := c.Stamps(ctx, session.Token)
	return stamps, s.ended(err)
}

// Scores returns today's board of a game.
func (s *asked) Scores(ctx context.Context, game string) (arcade.Board, error) {
	session, c := s.signed()
	b, err := c.Scores(ctx, session.Token, game)
	return b, s.ended(err)
}

// Bring brings a game home as tty1 install does, against the list Listed read.
func (s *asked) Bring(ctx context.Context, game string, progress func(done, of int64)) error {
	s.mu.Lock()
	games, all := s.games, s.all
	s.mu.Unlock()
	b := *s.a
	b.Out, b.Err, b.progress = io.Discard, io.Discard, progress
	if err := b.bring(ctx, game, false, io.Discard, games, all, nil); err != nil {
		// A game home that could not be brought up to date still plays, as tty1 NAME starts it.
		if _, home := s.a.home(game); home && ctx.Err() == nil {
			return nil
		}
		return errors.New(printed(err))
	}
	return nil
}

// told is a download that tells how much of it has come.
type told struct {
	r    io.Reader
	n    int64
	of   int64
	tell func(done, of int64)
}

// Read reads on, and tells how much has come.
func (t *told) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	t.n += int64(n)
	t.tell(t.n, t.of)
	return n, err
}
