package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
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
// a signal ended, which had no chance to, and after one that ended badly, which may not have.
const leave = "\x1b[0m\x1b[<u\x1b[?1004l\x1b[?1016l\x1b[?1006l\x1b[?1003l\x1b[?2004l\x1b[?25h\x1b[?7h\x1b[?1049l"

// tty1 holds the glass across a game's start. A synchronized update begins before each Run and
// around the gap between a card and its game; the card's still is put back on the alternate
// screen, with no cursor and no wrapping, until the game draws.
const (
	syncBegin = "\x1b[?2026h"
	syncEnd   = "\x1b[?2026l"
	holdGlass = "\x1b[?1049h\x1b[?25l\x1b[?7l"
	letGo     = "\x1b[?7h\x1b[?25h\x1b[?1049l"
)

// leaveAfterWords is leave after a game that ended badly or by a signal, with the cursor where its
// words left it. Entering the alternate screen first saves the cursor where the game left it, if
// the game had let go, so leave's restore puts it back there; if it had not, the entry does nothing
// or saves on the alternate screen, and the hold's saved cursor comes back. The synchronized update
// hides the blank alternate screen between the two, and ends any update the game left on.
const leaveAfterWords = syncBegin + "\x1b[?1049h" + leave + syncEnd

// slowAnswer is how long the terminal may take to answer the Probe before the floor opens in the
// still form: the link to it is slow, and a reveal of scattered cells would come in late.
const slowAnswer = 150 * time.Millisecond

// Floor opens the floor, tty1 alone in a terminal: Enter there starts a game as a child of tty1,
// and when the game ends the floor opens again on it, until the player quits. screen is how Run
// reaches the terminal, left empty for this process's own.
func (a *App) Floor(ctx context.Context, screen engine.Config) int {
	colours := floor.ColoursOf(a.OS, a.env("NO_COLOR"), a.env("COLORTERM"))
	screen.FPS, screen.Colors = 60, engine.ColorsTrue
	if colours == floor.Palette256 {
		screen.Colors = engine.Colors256
	}
	out := screen.Output
	if out == nil {
		out = a.Out
	}
	// The terminal as it was before anything of the floor's, put back after every game: a game
	// that dies leaves it raw, and Run would take raw for how the player had it.
	fd := -1
	if in, ok := a.In.(*os.File); ok {
		fd = int(in.Fd())
	}
	saved, _ := term.GetState(fd) // nil where there is no terminal

	s := &asked{a: a}
	c := a.floorConfig(colours)
	if colours == floor.True {
		c.Detail = 4 // the finest glonk draws; Run finds out whether the terminal shows it
	}
	// Once, and never closed: a game plays its own sound meanwhile.
	if a.Speaker != nil && isTerminal(a.In) && isTerminal(out) {
		c.Speaker = a.Speaker(a.env)
	}
	var end syscall.Signal
	c.Intro, c.Word, c.Slow, end = a.opening(colours, out)
	if end != 0 {
		return 128 + int(end) // as the signal would have ended tty1, with the terminal back as it was
	}
	c.Version, c.Glass = a.Version, out
	f := floor.New(s, c)
	defer f.Close()
	for {
		io.WriteString(out, syncBegin) // Run's first frame ends it
		if err := engine.Run(ctx, f, screen); err != nil {
			io.WriteString(out, syncEnd)
			fmt.Fprintln(a.Err, printed(err))
			return 1
		}
		game := f.Play()
		if game == "" {
			io.WriteString(out, syncEnd) // a Run ended before its first frame left the update on
			return 0
		}
		h := a.hold(out, fd, saved, f.Still())
		end, status, err := a.child(ctx, game, s.granted(game), h)
		if err != nil {
			io.WriteString(out, letGo)
		}
		h.release() // the floor's Run starts from it, whether or not it took
		if end != 0 {
			return 128 + int(end) // as the signal would have ended tty1
		}
		if status > 0 {
			err = fmt.Errorf("%s ended with an error: exit status %d.", game, status)
		}
		f.Back(game, err)
	}
}

// opening is how the floor opens: off away from a terminal, and otherwise by TTY1_INTRO, what
// floor.json keeps, the day, this version, NO_COLOR and how long the terminal takes to answer. It
// also returns the word and the answer's slowness the floor reads the form again by, once the
// You page changes the setting, and the signal that came while the terminal was asked, if one did.
func (a *App) opening(colours floor.Colours, out io.Writer) (floor.Form, string, bool, syscall.Signal) {
	if !isTerminal(a.In) || !isTerminal(out) {
		return floor.Off, "off", false, 0 // whatever the setting: there is no terminal to open on
	}
	_, slow, _, end := a.probe() // only its time is read here: Run asks the terminal its own questions
	word := a.env("TTY1_INTRO")
	return floor.Opening(a.Shelf.Dir(), word, a.Now(), a.Version, colours == floor.None, slow), word, slow, end
}

// probe asks the terminal what it can do, once, and says whether its answer was slow and
// whether there was one. The Probe holds the terminal raw while it waits, so a signal that would
// end tty1 is caught until it has put the terminal back, and returned for tty1 to end as it would
// have.
func (a *App) probe() (t engine.Terminal, slow, ok bool, end syscall.Signal) {
	if a.Probe == nil {
		return engine.Terminal{}, false, false, 0
	}
	caught := make(chan os.Signal, 1)
	signal.Notify(caught, ending(os.Interrupt, syscall.SIGTERM)...)
	defer signal.Stop(caught)
	asked := time.Now()
	t, err := a.Probe()
	slow = time.Since(asked) > slowAnswer
	select {
	case s := <-caught:
		return t, slow, false, s.(syscall.Signal)
	default:
		return t, slow, err == nil, 0
	}
}

// ending is the signals given, and SIGHUP unless tty1 was started with it ignored, as under
// nohup: caught, it would no longer be ignored by tty1, nor by the game it starts.
func ending(sigs ...os.Signal) []os.Signal {
	if !signal.Ignored(syscall.SIGHUP) {
		sigs = append(sigs, syscall.SIGHUP)
	}
	return sigs
}

// isTerminal says whether r is a terminal.
func isTerminal(r any) bool {
	f, ok := r.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// held is the terminal tty1 holds raw for a game, from its card's still until the game starts.
// The signals that end tty1 are caught across it: one that comes before the game starts ends
// tty1 as it would have, instead of the game starting, and later ones are the game's.
type held struct {
	fd    int
	saved *term.State // the modes the player had; nil where there is no terminal
	sig   chan os.Signal
}

// hold puts a card's still back on the screen inside the synchronized update its last frame
// began, raw so that nothing typed shows, and lets the terminal show it. The signals are caught
// from before the terminal is made raw.
func (a *App) hold(out io.Writer, fd int, saved *term.State, still []byte) *held {
	h := &held{fd: fd, saved: saved, sig: make(chan os.Signal, 4)}
	signal.Notify(h.sig, ending(os.Interrupt, syscall.SIGQUIT, syscall.SIGTERM)...)
	_, _ = term.MakeRaw(fd) // no terminal, nothing to hold raw
	io.WriteString(out, holdGlass+string(still)+syncEnd)
	return h
}

// release gives the terminal the modes the player had: the game starts on them, and the floor or
// the shell has them after it.
func (h *held) release() {
	if h.saved != nil {
		_ = term.Restore(h.fd, h.saved)
	}
}

// ended takes every signal caught so far, and returns the first, if one came.
func (h *held) ended() (end syscall.Signal) {
	for {
		select {
		case s, ok := <-h.sig:
			if !ok {
				return end
			}
			if end == 0 {
				end = s.(syscall.Signal)
			}
		default:
			return end
		}
	}
}

// stop stops catching the signals. Once it returns, every signal caught before it is in sig, and
// none comes after.
func (h *held) stop() {
	signal.Stop(h.sig)
	close(h.sig)
}

// errHeld is a game that was not started: a signal came while its screen was held. It is never
// printed: tty1 ends as the signal would have ended it.
var errHeld = errors.New("A signal came before the game started.")

// onCard starts a game named alone on a terminal as the floor does: its card holds the screen
// until the game can start, then the game runs as tty1's child on the card's still, and tty1
// ends with the game's exit status, as tty1 run would. Esc, Ctrl-C or a signal on the card goes
// back to the shell, with status 0.
func (a *App) onCard(ctx context.Context, t engine.Terminal, slow bool, name, program string) int {
	colours := floor.ColoursOf(a.OS, a.env("NO_COLOR"), a.env("COLORTERM"))
	screen := engine.Config{FPS: 60, Colors: engine.ColorsTrue, Input: a.In, Output: a.Out}
	if colours == floor.Palette256 {
		screen.Colors = engine.Colors256
	}
	if !isTerminal(a.In) || !isTerminal(a.Out) {
		screen.Width, screen.Height = t.Width, t.Height // what the Probe said: there is no terminal to ask
	}
	fd := -1
	if in, ok := a.In.(*os.File); ok {
		fd = int(in.Fd())
	}
	saved, _ := term.GetState(fd) // nil where there is no terminal
	// No title and no reveal: the form says only whether the name warms in. Nothing is written.
	form := floor.Opening(a.Shelf.Dir(), a.env("TTY1_INTRO"), a.Now(), a.Version, colours == floor.None, slow)
	var g grant
	card := floor.NewCard(floor.CardConfig{
		Game: name, Form: form, Colours: colours, Glass: a.Out,
		Token: func(ctx context.Context) []string {
			g = a.playing(ctx, name)
			return g.said
		},
	})
	io.WriteString(a.Out, syncBegin)
	err := engine.Run(ctx, card, screen)
	card.Close() // the token's call is over, and g is the card's
	// A card that did not end ready for its game is stopped, by a key or a signal. The update is
	// ended here, since a Run that ended before its first frame left it on.
	if err != nil || card.Stopped() {
		io.WriteString(a.Out, syncEnd)
		if err != nil && ctx.Err() == nil {
			return a.status(err)
		}
		return 0 // the signal ctx was ended by was for the card, which it stopped
	}
	h := a.hold(a.Out, fd, saved, card.Still())
	end, status, err := a.childOf(ctx, name, program, nil, &g, false, h)
	// A game that could not start never had the screen tty1 held for it; childOf has let go after
	// one that ended badly or by a signal. One that ended well let go itself, and a let-go could
	// move the cursor.
	// shortcut: a game that ends well without having taken the screen leaves it held, and none
	// is known; if one is, tty1 lets go after every game and the cursor may move.
	if err != nil {
		io.WriteString(a.Out, letGo)
	}
	h.release()
	// A signal passed on to the game is the game's to answer: tty1 ends as the game does.
	switch {
	case errors.Is(err, errHeld):
		return 128 + int(end) // as the signal would have ended tty1, with no game
	case err != nil:
		return a.status(err)
	case status < 0:
		return 128 - status // as the signal that ended the game would have ended tty1
	}
	return status
}

// carded says whether a game named alone is started from its card: on a terminal of the floor's
// least size, 60 by 16, at least. It returns what the Probe found, and whether it was slow.
func (a *App) carded() (engine.Terminal, bool, bool, syscall.Signal) {
	t, slow, ok, end := a.probe()
	return t, slow, ok && t.IsTerminal && t.Width >= 60 && t.Height >= 16, end
}

// child starts a game from the floor and waits for it to end, with the token its card got.
func (a *App) child(ctx context.Context, game string, g *grant, h *held) (syscall.Signal, int, error) {
	program, ok := a.home(game)
	if !ok {
		h.stop()
		return 0, 0, fmt.Errorf("%s is not home.", game)
	}
	return a.childOf(ctx, game, program, nil, g, true, h)
}

// childOf starts a game as a child of tty1 on the screen h holds, and waits for it to end, told it
// was started from the floor if it was. A SIGINT, SIGQUIT, SIGTERM or SIGHUP that came while the
// screen was held starts no game: it is returned with errHeld. A SIGTERM or SIGHUP tty1 is sent
// once the game runs is passed on to it and returned once it has ended. It returns the game's exit
// status, minus the signal's number for a game a signal ended; after either, tty1 turns off what
// the game left on. Its error says why the game could not start. It stops catching the signals
// before it returns.
func (a *App) childOf(ctx context.Context, game, program string, args []string, g *grant, fromFloor bool, h *held) (syscall.Signal, int, error) {
	var told syscall.Signal
	started := false
	pass, watched := make(chan os.Signal, 4), make(chan struct{})
	status := 0
	b := *a
	b.Exec = func(path string, args, env []string) error {
		if told = h.ended(); told != 0 {
			return errHeld
		}
		started = true
		go func() {
			defer close(watched)
			// The game has the terminal: a key that stops a program stops the game, and tty1 waits
			// for it.
			for s := range h.sig {
				if s != syscall.SIGTERM && s != syscall.SIGHUP {
					continue
				}
				told = s.(syscall.Signal)
				select {
				case pass <- s:
				default: // the game has more than it can be waiting for, or has ended
				}
			}
		}()
		if fromFloor {
			env = append(env, "TTY1_FLOOR=1")
		}
		h.release() // the game starts on the terminal as the player had it: raw was tty1's, for the gap
		var err error
		status, err = a.Child(path, args, env, pass)
		return err
	}
	err := b.start(ctx, game, program, args, g)
	h.stop()
	if started {
		<-watched
	}
	// A game that ended badly may not have let go, nor one a signal ended, maybe inside a frame.
	// Either may have let go and said why: a plain leave would put the cursor back where the hold
	// was, and the shell's prompt over those words.
	if status != 0 {
		io.WriteString(a.Out, leaveAfterWords)
	}
	return told, status, err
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

// floorConfig is what the floor is told of this tty1.
func (a *App) floorConfig(colours floor.Colours) floor.Config {
	c := floor.Config{Dir: a.Shelf.Dir(), Now: a.Now, Colours: colours}
	if a.Relay != arcade.Relay {
		c.Elsewhere = a.Relay // the email and the code go wherever TTY1_RELAY says, which a player should see
	}
	return c
}

// asked is tty1 as the floor asks it things. Nothing it does prints: the floor holds the terminal.
type asked struct {
	a *App

	mu      sync.Mutex
	session arcade.Session // the one Player last read, and a guest's when none is used
	seat    int            // counts the sessions Player has read, so a change goes under its own
	games   []fetch.Game   // the list, as Listed last read it
	all     []fetch.Row
	known   bool   // whether Listed's read of the list has ended, read or not
	unread  error  // why it was not, if it was not
	ticket  string // what a right code gave an email with no account, to pick a handle with

	asks    int    // counts the tokens asked for, so that only the newest is kept
	grant   *grant // the token for playing a card got, kept for its game's start
	grantOf string
}

// Home returns the games installed, each row of a program that has rows, and each once: a game
// moved out of a program is home as its own program while the old one's rows still name it.
func (s *asked) Home() []floor.Row {
	var rows []floor.Row
	for _, program := range s.a.installed() {
		names := s.a.Shelf.Rows(program)
		if len(names) == 0 {
			names = []string{program}
		}
		for _, name := range names {
			if fetch.Name(name) && !slices.ContainsFunc(rows, func(r floor.Row) bool { return r.Name == name }) {
				// A game home only as another program's row may have moved into a program of its
				// own: it is not ready until the list says, which Bring asks if Enter comes first.
				home, _ := s.a.home(name)
				rows = append(rows, floor.Row{Name: name, Ready: home == name})
			}
		}
	}
	return rows
}

// Listed returns the lines ls prints, as rows: the list's, then the games home it does not give.
func (s *asked) Listed(ctx context.Context) ([]floor.Row, error) {
	games, all, err := s.a.games(ctx)
	s.mu.Lock()
	s.games, s.all, s.known, s.unread = games, all, true, err
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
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
		if program, ok := s.a.listedHome(l.Name, games); ok {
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

// Token asks for the token a game is handed, as tty1 run does as it starts it, and keeps it for
// the game's start; it returns what tty1 run would print of it before the game.
func (s *asked) Token(ctx context.Context, game string) []string {
	s.mu.Lock()
	s.asks++
	n := s.asks
	s.mu.Unlock()
	g := s.a.playing(ctx, game)
	s.mu.Lock()
	if n == s.asks { // a card closed since, and another opened, asked again
		s.grant, s.grantOf = &g, game
	}
	s.mu.Unlock()
	return g.said
}

// granted returns the token a card got for a game, once: nil if none was kept for it.
func (s *asked) granted(game string) *grant {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.grant
	if s.grantOf != game {
		g = nil
	}
	s.grant, s.grantOf = nil, ""
	return g
}

// Picture returns a game's still from the site.
func (s *asked) Picture(ctx context.Context, game string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return s.a.Net.Picture(ctx, game)
}

// Player reads the session kept, which a game may have ended or begun, and says why one kept is
// not used as every command says it.
func (s *asked) Player() floor.Seat {
	session, ok, err := s.a.signedIn()
	refused := ""
	if err != nil {
		refused = printed(err)
	}
	if !ok || err != nil {
		session = arcade.Session{} // a session refused is sent nowhere
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if session.Token != s.session.Token {
		s.seat++
	}
	s.session = session
	return floor.Seat{Handle: session.Handle, SignedIn: ok && err == nil, N: s.seat, Refused: refused}
}

// signed returns the session Player last read, and the arcade it is good at, while the session
// file still holds it: another terminal may have signed out, or in, since. A guest sends no token.
func (s *asked) signed() (arcade.Session, arcade.Client, error) {
	s.mu.Lock()
	session := s.session
	s.mu.Unlock()
	if session.Token != "" {
		if kept, ok, err := s.a.signedIn(); err != nil || !ok || kept.Token != session.Token {
			return arcade.Session{}, arcade.Client{}, floor.ErrSeat
		}
	}
	return session, s.a.client(session.Relay), nil
}

// as returns the session a change was confirmed under, if it is still the one kept: a change is
// never sent under another.
func (s *asked) as(seat int) (arcade.Session, arcade.Client, error) {
	s.mu.Lock()
	moved := seat != s.seat
	s.mu.Unlock()
	if moved {
		return arcade.Session{}, arcade.Client{}, floor.ErrSeat
	}
	return s.signed()
}

// free refuses a sign-in, with floor.ErrSeat, over a session kept here, used or refused, as tty1
// login refuses: the floor never writes over one, and reads the seat again to show whose it is.
func (s *asked) free() error {
	if _, ok, err := s.a.signedIn(); ok || err != nil {
		return floor.ErrSeat
	}
	return nil
}

// ended forgets the session with token if the arcade says it has ended, as every command does,
// and puts what a call came to in the words the floor shows: the arcade's refusal cleaned into a
// sentence with its kind kept, no answer as it is, and anything else as tty1 prints it.
func (s *asked) ended(token string, err error) error {
	k := arcade.Kind(err)
	switch {
	case err == nil:
		return nil
	case k == "session":
		_ = s.a.forget(token) // the floor reads who is kept now either way
		return err
	case k != "":
		return &arcade.Error{Kind: k, Words: said(err)}
	case errors.Is(err, arcade.ErrUnreachable), errors.Is(err, arcade.ErrNotAnswering), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	}
	return errors.New(printed(err))
}

// Profile returns the player's own profile, its plan cleaned as tty1 profile prints it.
func (s *asked) Profile(ctx context.Context) (arcade.Profile, error) {
	session, c, err := s.signed()
	if err != nil {
		return arcade.Profile{}, err
	}
	p, err := c.ProfileOf(ctx, session.Token, session.Handle)
	p.Plan = Clean(p.Plan)
	return p, s.ended(session.Token, err)
}

// Who returns the players in the arcade now.
func (s *asked) Who(ctx context.Context) ([]arcade.Present, error) {
	session, c, err := s.signed()
	if err != nil {
		return nil, err
	}
	p, err := c.Who(ctx, session.Token)
	return p, s.ended(session.Token, err)
}

// Card returns this week's card, its words cleaned as tty1 card prints them.
func (s *asked) Card(ctx context.Context) (arcade.Card, error) {
	session, c, err := s.signed()
	if err != nil {
		return arcade.Card{}, err
	}
	card, err := c.Card(ctx, session.Token)
	for i := range card.Boxes {
		card.Boxes[i].Game, card.Boxes[i].Stamp = Clean(card.Boxes[i].Game), Clean(card.Boxes[i].Stamp)
	}
	return card, s.ended(session.Token, err)
}

// SetCardOff turns the player's card off, or on again, as tty1 card does.
func (s *asked) SetCardOff(ctx context.Context, seat int, off bool) error {
	session, c, err := s.as(seat)
	if err != nil {
		return err
	}
	return s.ended(session.Token, c.SetCardOff(ctx, session.Token, off))
}

// Counter returns the prize counter.
func (s *asked) Counter(ctx context.Context) (arcade.Counter, error) {
	session, c, err := s.signed()
	if err != nil {
		return arcade.Counter{}, err
	}
	counter, err := c.Counter(ctx, session.Token)
	return counter, s.ended(session.Token, err)
}

// Redeem trades tickets for a prize at the price the player saw, as tty1 redeem does.
func (s *asked) Redeem(ctx context.Context, seat int, kind, name string, price int) (int, error) {
	session, c, err := s.as(seat)
	if err != nil {
		return 0, err
	}
	left, err := c.Redeem(ctx, session.Token, kind, name, price)
	return left, s.ended(session.Token, err)
}

// Use has the player use a prize, as tty1 use does.
func (s *asked) Use(ctx context.Context, seat int, kind, name string) error {
	session, c, err := s.as(seat)
	if err != nil {
		return err
	}
	return s.ended(session.Token, c.Use(ctx, session.Token, kind, name))
}

// SetPlan sets the player's plan, as tty1 plan does.
func (s *asked) SetPlan(ctx context.Context, seat int, plan string) error {
	session, c, err := s.as(seat)
	if err != nil {
		return err
	}
	return s.ended(session.Token, c.SetPlan(ctx, session.Token, plan))
}

// Login has the arcade mail a code, as tty1 login does, at the relay tty1 is pointed at.
func (s *asked) Login(ctx context.Context, email string) error {
	if err := arcade.Check(s.a.Relay); err != nil {
		return errors.New(printed(err))
	}
	if err := s.free(); err != nil {
		return err
	}
	return s.ended("", s.a.client(s.a.Relay).Login(ctx, email))
}

// Code signs in with a code, keeping the session as tty1 login does, or keeps the ticket for a
// handle to be picked with.
func (s *asked) Code(ctx context.Context, email, code string) (bool, error) {
	if err := s.free(); err != nil {
		return false, err
	}
	c := s.a.client(s.a.Relay)
	signed, err := c.Code(ctx, email, code)
	if err != nil {
		return false, s.ended("", err)
	}
	if signed.Ticket != "" {
		s.mu.Lock()
		s.ticket = signed.Ticket
		s.mu.Unlock()
		return true, nil
	}
	return false, s.keep(ctx, c, signed)
}

// keep keeps a session the sign-in made as tty1 login does, unless one was kept here meanwhile,
// which it ends at the arcade rather than write over.
func (s *asked) keep(ctx context.Context, c arcade.Client, signed arcade.Signed) error {
	if err := s.free(); err != nil {
		c.Logout(ctx, signed.Token)
		return err
	}
	return s.ended("", s.a.keep(ctx, c, signed))
}

// Create makes the account Code found none for, and keeps its session as tty1 login does.
func (s *asked) Create(ctx context.Context, handle string) error {
	if err := s.free(); err != nil {
		return err
	}
	s.mu.Lock()
	ticket := s.ticket
	s.mu.Unlock()
	c := s.a.client(s.a.Relay)
	signed, err := c.Create(ctx, ticket, handle)
	if err != nil {
		return s.ended("", err)
	}
	s.mu.Lock()
	s.ticket = ""
	s.mu.Unlock()
	return s.keep(ctx, c, signed)
}

// Logout signs the player out here and at the arcade, as tty1 logout does, and returns what it
// says of it, on one line.
func (s *asked) Logout(ctx context.Context, seat int) (string, error) {
	session, _, err := s.as(seat)
	if err != nil {
		return "", err
	}
	said, err := s.a.signOut(ctx, session)
	if err != nil {
		return "", errors.New(printed(err))
	}
	return strings.ReplaceAll(said, "\n", " "), nil
}

// Stamps returns the player's stamps.
func (s *asked) Stamps(ctx context.Context) (arcade.Stamps, error) {
	session, c, err := s.signed()
	if err != nil {
		return arcade.Stamps{}, err
	}
	stamps, err := c.Stamps(ctx, session.Token)
	return stamps, s.ended(session.Token, err)
}

// Scores returns today's board of a game.
func (s *asked) Scores(ctx context.Context, game string) (arcade.Board, error) {
	session, c, err := s.signed()
	if err != nil {
		return arcade.Board{}, err
	}
	b, err := c.Scores(ctx, session.Token, game)
	return b, s.ended(session.Token, err)
}

// Bring brings a game home as tty1 install does, against the list Listed read, or with none if it
// could not read one; before Listed's read has ended, it starts a game home as another program's
// row as tty1 NAME does.
func (s *asked) Bring(ctx context.Context, game string, progress func(done, of int64)) error {
	s.mu.Lock()
	games, all, known, unread := s.games, s.all, s.known, s.unread
	s.mu.Unlock()
	b := *s.a
	b.Out, b.Err, b.progress = io.Discard, io.Discard, progress
	var err error
	if known {
		// With no list, as the shelf says: the rows kept beside a program stay as they are.
		err = b.bring(ctx, game, false, io.Discard, games, all, unread)
	} else {
		// Before the list has come, only a game home as another program's row is not ready: the
		// list is asked of it as tty1 NAME asks, and no longer.
		_, err = b.ready(ctx, game)
	}
	if err != nil {
		// A game home that could not be brought up to date still plays, as tty1 NAME starts it,
		// and so does one the list moved into a program of its own that could not come home.
		// Esc is the floor's: it starts nothing once the bringing was stopped.
		if _, home := s.a.home(game); home {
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
