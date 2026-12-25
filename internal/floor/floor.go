// Package floor is what tty1 shows when it runs alone in a terminal: a wall of screens, one a
// game, to walk, start one from and come back to, and five pages more of the player's day at the
// arcade. tty1 hands it what it knows through Tty1. The floor imports what decides an install,
// never the reverse, and changes nothing of it.
package floor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"glonk.dev/bitmap"
	"glonk.dev/engine"
	"glonk.dev/widget"

	"usr.games/tty1/internal/arcade"
	"usr.games/tty1/internal/words"
)

// The words a player reads.
const (
	signText     = "#!/usr/games"
	checkLine    = "Checking the studio's signature..."
	homeLine     = "Bringing %s home...  %d%%"
	newLine      = "New on the floor: %s."
	tooSmallLine = "Make the window larger: the floor needs 60 by 16 cells."
	offlineLine  = "The arcade did not answer. The games here still play."
	guestLine    = "Playing as a guest. Press S to sign in and keep your scores."
	endedLine    = "Your session ended. Press S to sign in again."
	chipWord     = " Enter "
	playWord     = "play"
)

// keys is the panel ? opens.
var keys = [][2]string{
	{"Arrows, h j k l", "choose a game"},
	{"Enter", "play it"},
	{"F", "mark or unmark a favourite"},
	{"Tab, Shift+Tab", "change page"},
	{"1 to 6", "a page"},
	{"+ -", "zoom"},
	{"S", "sign in"},
	{"M", "sound on or off"},
	{"Esc", "back a step, then Games"},
	{"Q", "quit"},
}

// The floor's motion.
const (
	landCool    = 0.12 // the box, bright to plain
	restFor     = 0.12 // the cursor rests this long before the faced picture wakes
	wakeGrain   = 0.08 // a cell's own delay, by hash
	wakeLen     = 0.12 // one cell, green to itself
	slideLen    = 0.18 // the wall slides a row
	arriveLen   = 0.15 // a still that arrives late warms in
	arriveGrain = 0.05
	numWarm     = 0.15 // a score that arrives late warms in
)

// atOnce is how many of the floor's calls are in flight at the same time.
const atOnce = 4

// Row is a game as the floor shows it.
type Row struct {
	Name, Players, Blurb string
	// Version is the release the site's list names for the game's program, which its picture
	// is kept against; empty where it names none.
	Version string
	// Listed is whether the site's list gives the game, which a picture is asked for only if.
	Listed bool
	// Ready is whether the game is home and no older than the list's release, so Enter starts
	// it at once.
	Ready bool
}

// Tty1 is what the floor asks of tty1. A call that may take a while is made off the floor's
// frames, and none of them prints.
type Tty1 interface {
	// Home returns the games that are home, with no network.
	Home() []Row
	// Listed returns the games the site's list gives, then those home it does not.
	Listed(ctx context.Context) ([]Row, error)
	// Picture returns the site's still of a game the list gives.
	Picture(ctx context.Context, game string) ([]byte, error)
	// Player reads again who tty1 keeps signed in.
	Player() Seat
	// Profile returns the profile of the player signed in, which carries their mark.
	Profile(ctx context.Context) (arcade.Profile, error)
	// Stamps returns the stamps of the player signed in.
	Stamps(ctx context.Context) (arcade.Stamps, error)
	// Scores returns today's board of a game.
	Scores(ctx context.Context, game string) (arcade.Board, error)
	// Who returns the players in the arcade now.
	Who(ctx context.Context) ([]arcade.Present, error)
	// Card returns this week's card.
	Card(ctx context.Context) (arcade.Card, error)
	// SetCardOff turns the player's card off, or on again. It and every change below are sent
	// only under the seat they were confirmed under: with another session kept by then, never.
	SetCardOff(ctx context.Context, seat int, off bool) error
	// Counter returns the prize counter.
	Counter(ctx context.Context) (arcade.Counter, error)
	// Redeem trades tickets for a prize at the price the player saw, and returns the tickets left.
	Redeem(ctx context.Context, seat int, kind, name string, price int) (int, error)
	// Use has the player use a prize of theirs, or the default of its kind.
	Use(ctx context.Context, seat int, kind, name string) error
	// SetPlan sets the player's plan; an empty one clears it.
	SetPlan(ctx context.Context, seat int, plan string) error
	// Login has the arcade mail a code to email.
	Login(ctx context.Context, email string) error
	// Code signs in with the code mailed to email and keeps the session as tty1 login does, or
	// for an email with no account says a handle is to be picked.
	Code(ctx context.Context, email, code string) (pick bool, err error)
	// Create makes the account Code found none for, with handle, and keeps its session.
	Create(ctx context.Context, handle string) error
	// Logout signs the player out here and at the arcade as tty1 logout does, and returns what
	// tty1 logout says of it.
	Logout(ctx context.Context, seat int) (string, error)
	// Bring brings a game home, the way tty1 install does, telling progress how much of its
	// download has come once the download starts.
	Bring(ctx context.Context, game string, progress func(done, of int64)) error
	// Token asks for the token a game is handed for playing, as tty1 run does as it starts one,
	// and keeps it for the game's start; it returns what is to be said before the game, which is
	// why it plays as a guest, if it does.
	Token(ctx context.Context, game string) []string
}

// ErrSeat is a call not sent, since the session the floor read is no longer the one kept: nothing
// goes under a token the session file no longer holds. The floor reads the seat again on it.
var ErrSeat = errors.New("another session is kept here now, so nothing was sent")

// Seat is who tty1 keeps signed in, as the floor reads it.
type Seat struct {
	Handle   string
	SignedIn bool
	// N changes whenever the session kept does, so that a change is sent only under the session
	// the player confirmed it under.
	N int
	// Refused is why a session kept here is not used, as the commands say it. The floor's sign-in
	// refuses with it too, as tty1 login does, and never writes over that session.
	Refused string
}

// Config is where the floor keeps what it keeps, and how it reaches the terminal.
type Config struct {
	Dir     string // tty1's folder
	Now     func() time.Time
	Colours Colours
	// Detail is the pixels a cell of a game's picture is asked to have across, as glonk's
	// Canvas.SetDetail has it, set only where Colours is True. A terminal that shows no pictures
	// gives 1, the half blocks, which 0 is without asking.
	Detail int
	// Elsewhere is the relay TTY1_RELAY names, where it is not the arcade's own: the sign-in says
	// where the email and the code go, as tty1 login does.
	Elsewhere string
	// Intro is how the floor opens: Opening's form. The zero Form, Off, is the floor at once.
	Intro Form
	// Word is TTY1_INTRO, and Slow whether the terminal was slow to answer: with NO_COLOR, what
	// Opening reads the form again by once the You page changes the setting, for the cards after.
	Word string
	Slow bool
	// Version is this tty1's, noted with the day the full form played.
	Version string
	// Clock is the wall clock the title, the reveal and the card are timed by; nil is time.Now.
	Clock func() time.Time
	// Glass is the terminal Run draws on, where a game's card begins the synchronized update that
	// holds it across the game's start. Nil begins none.
	Glass io.Writer
	// Speaker plays the title's and the floor's sounds, unless floor.json keeps them off. Nil
	// plays none.
	Speaker Speaker
}

// Floor is the floor, an engine.Game that Run drives.
type Floor struct {
	tty1      Tty1
	dir       string
	now       func() time.Time
	colours   Colours
	detail    int // asked for
	got       int // what Run's last frame gave
	elsewhere string

	w, h int
	t    float64 // seconds of the floor's frames

	tiles []tile
	sel   int
	cols  int // columns asked for with + and -; 0 lets the width choose

	handle, mark string
	seat         int           // the session's, as Player last read it
	dead         int           // a seat whose session the arcade ended but could not be removed
	refused      string        // why a session kept here is not used, if it is not
	stamps       arcade.Stamps // the player's, for every game, whether its tile is up yet
	signedIn     bool
	noList       bool // the site's list could not be read
	noArcade     bool // the arcade did not answer the last call
	lit          map[string]bool
	litDay       string
	news         string // the game New on the floor names, until a key
	said         string // what went wrong, until a key
	help         bool

	fav   []string // the games marked as favourites, which F changes
	first []string // the favourites as the floor opened, which come first on the wall

	moveAt, slideAt, slideFrom float64

	bringing string // the game being brought home
	stop     context.CancelFunc
	done, of atomic.Int64

	play string // the game Enter chose to start

	// How the floor opens, and the game card before a game.
	form     Form
	word     string // TTY1_INTRO
	slow     bool   // the terminal was slow to answer
	version  string
	clock    func() time.Time
	glass    io.Writer
	phase    int                    // the title, the reveal, a card, or the floor itself
	phaseAt  time.Time              // when the phase began, on the wall clock; zero before the title's first frame
	starting *Card                  // the card of the game starting
	still    []byte                 // the end state of the last card, which holds the screen until its game draws
	layers   [4]*engine.FrameBuffer // the frames Develop draws its layers into
	stage    int                    // the stage the frame being drawn is at
	setting  string                 // the intro's, as You shows it

	speaker Speaker
	mute    bool // the sounds are off
	cued    int  // Develop's sounds played so far

	pages

	ctx     context.Context
	end     context.CancelFunc
	wg      sync.WaitGroup
	answers chan func()
	calls   chan struct{}
	drawn   []int // the tiles whose pictures the last frame drew
	showing []int // the tiles whose day the last frame showed
	opened  bool  // a frame has been drawn
	gen     int   // the player's session, counted, so that an answer for one before is dropped
	g       geo
}

type tile struct {
	Row
	pic         *bitmap.Bitmap // held only while the tile is drawn
	fine        *fine          // pic in fine pixels, at the size it was last wanted
	busy        bool           // either is on its way
	picAt       float64        // when its picture arrived; -1 if it was there from the start
	read        bool           // its kept picture has been asked for since it was last dropped
	had         bool           // a picture of it has been shown, so one read again does not warm in
	best, yours string
	board       []arcade.Placing // today's best, in order
	you         *arcade.Placing  // the player's place, if they have one
	dayAt       float64          // when today's board arrived; -1 for none
	asked       bool             // today's board has been asked for
	askedAt     float64          // when it was last asked for
	asking      bool
}

// geo is where the last frame put things, for the motion over it.
type geo struct {
	box   rect
	tiles []tileGeo
}

type rect struct{ x, y, w, h int }

type tileGeo struct {
	r        rect
	tile     int
	mean     float64
	lit, own bool
	fine     bool    // drawn in fine pixels, with its motion and its page's
	far      float64 // rows from the one faced, up to 1
}

// The phases of the floor's Run. The zero phase is the floor itself.
const (
	phFloor = iota
	phTitle
	phReveal
	phCard
)

// New returns the floor with what is home, and starts asking for the rest.
func New(t Tty1, c Config) *Floor {
	f := &Floor{tty1: t, dir: c.Dir, now: c.Now, colours: c.Colours, detail: c.Detail, elsewhere: c.Elsewhere, moveAt: -99, slideAt: -99}
	f.form, f.version, f.clock, f.glass, f.stage = c.Intro, c.Version, c.Clock, c.Glass, stWhole
	f.word, f.slow = c.Word, c.Slow
	if f.clock == nil {
		f.clock = time.Now
	}
	if f.form != Off {
		f.phase = phTitle
	}
	f.pages = newPages()
	f.ctx, f.end = context.WithCancel(context.Background())
	f.answers = make(chan func(), 64)
	f.calls = make(chan struct{}, atOnce)
	f.dead = -1
	f.lighten()
	s := load(c.Dir)
	f.setting = s.Intro
	f.speaker, f.mute = c.Speaker, s.Sound == "off"
	f.first, f.fav = s.Fav, slices.Clone(s.Fav)
	f.wake()
	f.setRows(t.Home(), s)
	f.sit()
	f.said = f.refused
	f.call(func(ctx context.Context) func() {
		rows, err := t.Listed(ctx)
		return func() { f.listed(rows, err) }
	})
	f.askPlayer()
	return f
}

// Play returns the game Enter chose, once Run has ended to start it; none if the player quit.
func (f *Floor) Play() string { return f.play }

// Back is the floor again after a game, on that game: what it started is lit, and the
// player's day there is asked again. err is why it could not be started, if it could not.
func (f *Floor) Back(game string, err error) {
	f.play, f.moveAt = "", f.t
	f.backGame, f.backAt = game, f.t
	if err != nil {
		f.said = err.Error()
	}
	f.lighten()
	// Starting a game may have found the session ended, or another kept.
	was := f.signedIn
	moved := f.sit()
	if !f.signedIn {
		switch {
		case f.said != "":
		case f.refused != "":
			f.said = f.refused
		case was:
			f.said = endedLine
		}
		f.forget()
		return
	}
	if !was || moved {
		f.forget() // nothing of another player's day, or a guest's, is this player's
		f.askPlayer()
		return
	}
	f.askStamps()
	// A run may have punched a box and won tickets: what shows them is read again when it shows.
	f.card.stale, f.counter.stale, f.profile.stale = true, true, true
	for i := range f.tiles {
		if f.tiles[i].Name == game {
			f.askScores(i)
		}
	}
}

// reseat reads who tty1 keeps signed in again, and if the session kept changed makes the floor
// the new player's, or a guest's, as after a game. It says whether it changed.
func (f *Floor) reseat() bool {
	was := f.signedIn
	if !f.sit() {
		return false
	}
	f.forget()
	switch {
	case f.signedIn:
		f.field, f.fieldFor, f.signStep, f.code = nil, "", 0, "" // a guest's sign-in is over
		f.askPlayer()
		f.said = words.SignedIn(f.handle)
	case f.refused != "":
		f.said = f.refused
	case was:
		f.said = endedLine
	}
	return true
}

// sit reads who tty1 keeps signed in again, and says whether the session kept changed.
func (f *Floor) sit() bool {
	s := f.tty1.Player()
	if s.N == f.dead {
		s.Handle, s.SignedIn = "", false // still kept, though the arcade ended it: a guest's floor
	}
	moved := s.N != f.seat
	f.handle, f.signedIn, f.seat, f.refused = s.Handle, s.SignedIn, s.N, s.Refused
	return moved
}

// Close stops what the floor started and waits for it: a game half brought home is cleared
// away by the install it was, before Close returns.
func (f *Floor) Close() {
	f.end()
	f.wg.Wait()
}

// call runs ask off the frames, a few at a time, and hands what it returns to the next Update.
func (f *Floor) call(ask func(ctx context.Context) func()) {
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		select {
		case f.calls <- struct{}{}:
		case <-f.ctx.Done():
			return
		}
		then := ask(f.ctx)
		<-f.calls
		select {
		case f.answers <- then:
		case <-f.ctx.Done():
		}
	}()
}

// lighten reads which games were started today again.
func (f *Floor) lighten() {
	f.lit, f.litDay = load(f.dir).lit(f.now()), day(f.now())
}

// setRows shows rows, keeping the game faced and what is known of each game already shown. A
// listed game whose kept picture is of another release, or which has none, has one fetched. The
// favourites the floor opened with come first, A to Z, then the rest in the list's order: marked
// since, a game moves at the next launch, never under the cursor.
func (f *Floor) setRows(rows []Row, s state) {
	rows = slices.Clone(rows)
	slices.SortStableFunc(rows, func(a, b Row) int {
		af, bf := slices.Contains(f.first, a.Name), slices.Contains(f.first, b.Name)
		switch {
		case af && bf:
			return strings.Compare(a.Name, b.Name)
		case af:
			return -1
		case bf:
			return 1
		}
		return 0
	})
	faced := ""
	if f.sel < len(f.tiles) {
		faced = f.tiles[f.sel].Name
	}
	had, drawn := map[string]tile{}, map[string]bool{}
	for _, t := range f.tiles {
		had[t.Name] = t
	}
	for _, i := range f.drawn {
		if i < len(f.tiles) {
			drawn[f.tiles[i].Name] = true
		}
	}
	f.tiles, f.sel = nil, 0
	for _, r := range rows {
		t, ok := had[r.Name]
		if !ok {
			t = tile{picAt: -1, dayAt: -1}
		}
		t.Row = r
		if r.Name == faced {
			f.sel = len(f.tiles)
		}
		f.tiles = append(f.tiles, t)
	}
	// What the last frame drew, at the tiles' new places: its pictures are not dropped and read again.
	f.drawn = f.drawn[:0]
	for i, t := range f.tiles {
		if drawn[t.Name] {
			f.drawn = append(f.drawn, i)
		}
	}
	for _, t := range f.tiles {
		if v, ok := s.Pictures[t.Name]; !t.Listed || ok && v == t.Version {
			continue
		}
		name, version := t.Name, t.Version
		f.call(func(ctx context.Context) func() {
			data, err := f.tty1.Picture(ctx, name)
			if err != nil || decodeAndKeep(f.dir, name, data) != nil {
				return func() {}
			}
			return func() { f.arrived(name, version) }
		})
	}
}

// see holds in memory the pictures of the tiles the last frame drew and no others: one drawn is
// read from what is kept, off the frames, and one not drawn is dropped. Before the first frame
// the pictures it will draw are read at once, so that the floor opens with them. A picture that is
// up has its fine copy made off the frames too, and is in half blocks until that comes.
func (f *Floor) see() {
	if f.page != pgGames && f.page != pgBoards {
		return // a page with no pictures keeps what the Wall held, for the way back
	}
	drawn := map[int]bool{}
	w, h := f.fineSize()
	if l := f.wall(); !l.words { // a window too small is in words too
		if f.opened {
			for _, i := range f.drawn {
				drawn[i] = true
			}
		} else {
			fr := f.slideRow(l)
			for p, i := range f.view() {
				_, drawn[i] = l.at(p, fr)
			}
		}
	}
	for i := range f.tiles {
		t := &f.tiles[i]
		switch {
		case !drawn[i]:
			if t.pic != nil {
				t.pic, t.fine, t.read = nil, nil, false
			}
		case !t.read && !f.opened:
			t.read, t.had = true, true
			if t.pic, _ = kept(f.dir, t.Name); t.pic != nil {
				t.pic.Halved(1)
			}
		case t.busy:
		case !t.read, w > 0 && t.pic != nil && !t.fine.fits(t.pic, w, h):
			name, pic, read := t.Name, t.pic, t.read
			t.read, t.busy = true, true
			f.call(func(context.Context) func() {
				if !read {
					if pic, _ = kept(f.dir, name); pic != nil {
						pic.Halved(1) // made here, not in the frame that first draws it
					}
				}
				s := newFine(pic, w, h)
				return func() { f.shown(name, pic, s) }
			})
		}
	}
}

// fineSize is the size of a tile's picture in the pixels the terminal gave, or none where it shows
// no pictures or no frame has asked it yet.
func (f *Floor) fineSize() (w, h int) {
	if f.got <= 1 {
		return 0, 0
	}
	l := f.wall()
	return l.tw * f.got, l.th * 2 * f.got
}

// shown puts up a game's picture read from what is kept, warming in the first time it shows, and
// its fine copy. One made for a size the tiles no longer have is not drawn, and see has another made.
func (f *Floor) shown(name string, pic *bitmap.Bitmap, s *fine) {
	for i := range f.tiles {
		if t := &f.tiles[i]; t.Name == name {
			t.pic, t.fine, t.busy = pic, s, false
			if pic != nil && !t.had {
				t.picAt, t.had = f.t, true
			}
		}
	}
}

// arrived notes which release a game's fetched picture came with, and has it read if it shows.
func (f *Floor) arrived(name, version string) {
	for i := range f.tiles {
		if t := &f.tiles[i]; t.Name == name {
			t.read = false
			if slices.Contains(f.drawn, i) {
				t.had = false // a new release's still warms in where it is seen
			}
		}
	}
	s := load(f.dir)
	if s.Pictures == nil {
		s.Pictures = map[string]string{}
	}
	s.Pictures[name] = version
	_ = s.save(f.dir) // what is kept only spares a download next time
}

// listed is the site's list come in: its games in its order, and the first it names that this
// tty1 has not shown before.
func (f *Floor) listed(rows []Row, err error) {
	if err != nil {
		f.noList = true
		return
	}
	s := load(f.dir)
	f.setRows(rows, s)
	// A favourite the list no longer gives is dropped: only the list tells which games are gone.
	had := len(f.fav)
	f.fav = slices.DeleteFunc(f.fav, func(name string) bool {
		return !slices.ContainsFunc(rows, func(r Row) bool { return r.Name == name })
	})
	s.Fav = f.fav
	var fresh []string
	for _, r := range rows {
		if r.Listed && !slices.Contains(s.Shown, r.Name) {
			fresh = append(fresh, r.Name)
		}
	}
	if len(fresh) == 0 && len(f.fav) == had {
		return
	}
	// The first time, every game is new: none is singled out.
	if len(fresh) > 0 && s.Shown != nil {
		f.news = fresh[0]
	}
	s.Shown = append(s.Shown, fresh...)
	_ = s.save(f.dir)
}

// askPlayer asks the arcade for the signed-in player's profile, which carries their mark, and
// their stamps.
func (f *Floor) askPlayer() {
	if !f.signedIn {
		return
	}
	f.askProfile()
	f.askStamps()
}

// askStamps asks the arcade for the player's stamps, for every game at once.
func (f *Floor) askStamps() {
	f.askArcade(func(ctx context.Context) func() {
		s, err := f.tty1.Stamps(ctx)
		return func() {
			if f.answered(err) {
				f.stamps = s
			}
		}
	})
}

// askScores asks for today's board of tile i, which the floor asks for once a game has been
// drawn, so the arcade is asked about the games a player looks at.
func (f *Floor) askScores(i int) {
	t := &f.tiles[i]
	t.asked, t.asking, t.askedAt = true, true, f.t
	name := t.Name
	f.askArcade(func(ctx context.Context) func() {
		b, err := f.tty1.Scores(ctx, name)
		return func() {
			ok := f.answered(err)
			for i := range f.tiles {
				t := &f.tiles[i]
				if t.Name != name {
					continue
				}
				t.asking = false
				if !ok {
					continue
				}
				t.best, t.yours, t.dayAt, t.board, t.you = "", "", f.t, b.Board, b.You
				if len(b.Board) > 0 {
					t.best, t.yours = fmt.Sprint(b.Board[0].Score), "-"
				}
				if b.You != nil {
					t.yours = fmt.Sprint(b.You.Score)
				}
			}
		}
	})
}

// answered says whether an arcade call came to an answer, and makes the floor a guest's if it
// says the session ended.
func (f *Floor) answered(err error) bool {
	if errors.Is(err, context.Canceled) || !f.signedIn {
		return false
	}
	if arcade.Kind(err) == "session" || errors.Is(err, ErrSeat) {
		// Another terminal may have signed in or out since: the floor becomes whoever is kept now.
		if !f.reseat() && arcade.Kind(err) == "session" {
			// The session file could not be removed: the floor is a guest's until another is kept.
			f.dead = f.seat
			f.handle, f.signedIn, f.said = "", false, endedLine
			f.forget()
		}
		return false
	}
	// An arcade from before a call answers it with none, and that is no failure.
	f.noArcade = errors.Is(err, arcade.ErrUnreachable) || errors.Is(err, arcade.ErrNotAnswering) && !errors.Is(err, arcade.ErrNoCall)
	return err == nil
}

// forget drops a player's day, for a guest's floor; what was asked for them is dropped as it comes.
func (f *Floor) forget() {
	f.gen++
	f.mark, f.stamps, f.noArcade = "", arcade.Stamps{}, false
	for i := range f.tiles {
		t := &f.tiles[i]
		t.best, t.yours, t.dayAt, t.asked, t.asking, t.board, t.you = "", "", -1, false, false, nil, nil
	}
	f.dropAnswers()
	f.strip, f.yes = "", prize{} // what was said to, and asked of, the player before is not this one's
	if f.field != nil && f.fieldFor != "email" && f.fieldFor != "code" && f.fieldFor != "handle" {
		f.field, f.fieldFor = nil, ""
	}
}

// Resize is the window's size, before the first frame and whenever it changes. On the title, once
// it has shown, a resize finishes the rise; the reveal gives way to the floor; and under the
// floor's least size the title gives way to the floor's own line and does not come back.
func (f *Floor) Resize(w, h int) {
	f.w, f.h = w, h
	switch {
	case f.phase == phTitle && f.tooSmall(), f.phase == phReveal:
		f.phase = phFloor
	case f.phase == phTitle && !f.phaseAt.IsZero():
		f.phaseAt = f.clock().Add(-seconds(tDone))
	}
	if f.starting != nil {
		f.starting.Resize(w, h)
	}
}

// seconds is s seconds as a duration.
func seconds(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }

// tooSmall says whether the window is under the floor's least.
func (f *Floor) tooSmall() bool { return f.w < 60 || f.h < 16 }

// Update takes what came back from the calls, then the keys, and ends Run to start a game or quit.
func (f *Floor) Update(dt float64, in *engine.Input) error {
	f.t += dt
	for more := true; more; {
		select {
		case then := <-f.answers:
			then()
		default:
			more = false
		}
	}
	if f.play != "" {
		return engine.ErrQuit // its card let it start, and it is not back yet
	}
	now := f.clock()
	if f.phase == phTitle && f.phaseAt.IsZero() {
		// The title's clock starts at its first frame; a form with no rise starts at rest.
		f.phaseAt = now
		if f.form != Full {
			f.phaseAt = now.Add(-seconds(tDone))
		}
	}
	if day(f.now()) != f.litDay {
		// The arcade's day turned over: nothing is lit, and today's boards and stamps are another
		// day's.
		f.lighten()
		for i := range f.tiles {
			t := &f.tiles[i]
			t.asked, t.best, t.yours, t.board, t.you = false, "", "", nil, nil
		}
		f.stamps = arcade.Stamps{}
		f.card.stale, f.counter.stale = true, true
		if f.signedIn {
			f.askStamps()
		}
	}
	if f.page == pgBoards {
		f.snap()
	}
	f.see()
	f.need()
	switch f.phase {
	case phTitle:
		if !f.tooSmall() {
			return f.keyTitle(in, now)
		}
		f.phase = phFloor
	case phReveal:
		if f.revealed(in, now) {
			return nil
		}
	case phCard:
		return f.keyStarting(in)
	}
	if f.field != nil && !f.tooSmall() {
		f.updateField(in)
		return nil // a field has every key but Esc
	}
	for _, e := range in.KeyEvents() {
		if e.Action == engine.ActionRelease {
			continue
		}
		press := e.Action == engine.ActionPress
		if press {
			f.news, f.said = "", ""
		}
		if f.help {
			f.help = !press
			continue
		}
		// A game being brought home holds the floor on it.
		held := f.tooSmall() || f.bringing != ""
		switch {
		case f.field != nil && e.Key != engine.KeyEscape:
			continue // the window is too small to show the field: a key meant for it is dropped
		case e.Key == engine.KeyTab && !held:
			d := 1
			if e.Mods&engine.ModShift != 0 {
				d = len(pageNames) - 1
			}
			f.setPage((f.page+d)%len(pageNames), e.Action == engine.ActionRepeat)
			continue
		case !press:
		case e.Key == 'q' || e.Key == 'Q':
			return engine.ErrQuit
		case e.Key == '?':
			f.help = true
			continue
		case e.Key == engine.KeyEscape:
			f.escape()
			continue
		case (e.Key == '+' || e.Key == '=' || e.Key == '-') && (f.page == pgGames || f.page == pgBoards):
			was := f.wall().cols
			cols := was - 1 // in: fewer, larger pictures
			if e.Key == '-' {
				cols += 2
			}
			if f.cols = max(1, min(mostCols, cols)); f.cols != was {
				f.cue("zoom")
			}
			continue
		case e.Key == 'm' || e.Key == 'M':
			f.toggleSound() // a field focused has every key, so M is typed there
			continue
		case held:
			continue
		case e.Key >= '1' && e.Key <= '6':
			f.setPage(int(e.Key-'1'), false)
			continue
		case (e.Key == 's' || e.Key == 'S') && !f.signedIn:
			if f.signing {
				continue // the sign-in's call is out
			}
			f.reseat() // another terminal may have signed in, or out, since the floor last looked
			switch {
			case f.signedIn:
			case f.refused != "":
				f.said = f.refused // as tty1 login refuses: the session kept here is not written over
			default:
				f.startSignIn()
				return nil // the rest of this frame's keys are not the field's
			}
			continue
		}
		if held {
			continue
		}
		f.keyPage(e.Key, press)
		if f.phase == phCard {
			return nil // a game's card opened: the rest of this frame's keys are not the floor's
		}
		if f.field != nil {
			return nil // the rest of this frame's keys are not the field's
		}
	}
	return nil
}

// enterPlay is Enter on a game: it starts, or comes home first.
func (f *Floor) enterPlay() {
	if len(f.tiles) > 0 {
		f.enter()
	}
}

// favour marks the game faced as a favourite, or unmarks it, and keeps that in floor.json. The
// wall keeps its order until the next launch, so nothing moves under the cursor. As with the
// sound, a write that fails is ignored, and the mark holds while the floor is open.
func (f *Floor) favour() {
	if len(f.tiles) == 0 {
		return
	}
	name := f.tiles[f.sel].Name
	if i := slices.Index(f.fav, name); i >= 0 {
		f.fav = slices.Delete(f.fav, i, i+1)
	} else {
		f.fav = append(f.fav, name)
	}
	s := load(f.dir)
	s.Fav = f.fav
	_ = s.save(f.dir)
	f.cue("step")
}

// enter opens the card of the game faced, and if the game is not home and current, brings it
// home meanwhile.
func (f *Floor) enter() {
	t := f.tiles[f.sel]
	name := t.Name
	f.starting = newCard(f.ctx, CardConfig{
		Game: name, Blurb: t.Blurb, Form: f.form, Colours: f.colours, Clock: f.clock, Glass: f.glass,
		Token: func(ctx context.Context) []string { return f.tty1.Token(ctx, name) },
	})
	f.starting.Resize(f.w, f.h)
	f.phase = phCard
	f.cue("go")
	k := f.starting
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		<-k.done
	}()
	if t.Ready {
		return
	}
	k.home, k.progress = false, f.homeward
	ctx, stop := context.WithCancel(f.ctx)
	f.bringing, f.stop = name, stop
	f.done.Store(0)
	f.of.Store(-1)
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		err := f.tty1.Bring(ctx, name, func(done, of int64) {
			f.done.Store(done)
			f.of.Store(of)
		})
		select {
		case f.answers <- func() { f.brought(name, ctx, err) }:
		case <-f.ctx.Done():
		}
	}()
}

// brought is a game's bringing home over: its card lets it start once it came home, and gives
// way to the floor saying why if it could not.
func (f *Floor) brought(name string, ctx context.Context, err error) {
	f.bringing = ""
	switch {
	case ctx.Err() != nil:
		// Stopped: what was half downloaded is gone with the install that stopped.
	case err != nil:
		f.said = err.Error()
		f.closeStarting()
	default:
		for i := range f.tiles {
			if f.tiles[i].Name == name {
				f.tiles[i].Ready = true
			}
		}
		if f.starting != nil && f.starting.c.Game == name {
			f.starting.home = true
		}
	}
	f.stop()
}

// homeward is the floor's line while a game comes home, and how much of it has come: none while
// its signature is checked.
func (f *Floor) homeward() (string, float64) {
	line, _ := f.note()
	if of := f.of.Load(); of > 0 {
		return line, min(1, float64(f.done.Load())/float64(of))
	}
	return line, 0
}

// walk moves the cursor over the page's tiles in reading order; Up and Down keep the column.
func (f *Floor) walk(k engine.Key) {
	v := f.view()
	cols, n, at := f.wall().cols, len(v), f.pos(v)
	switch k {
	case engine.KeyLeft, 'h':
		f.moveTo(at - 1)
	case engine.KeyRight, 'l':
		f.moveTo(at + 1)
	case engine.KeyUp, 'k':
		if at-cols >= 0 {
			f.moveTo(at - cols)
		}
	case engine.KeyDown, 'j':
		if at+cols < n {
			f.moveTo(at + cols)
		} else if (at/cols+1)*cols < n {
			f.moveTo(n - 1) // the last tile of a short row
		}
	}
}

// moveTo puts the cursor on the tile at place p of the page's view, and slides the wall if that
// is another row.
func (f *Floor) moveTo(p int) {
	v := f.view()
	if len(v) == 0 {
		return
	}
	p = max(0, min(len(v)-1, p))
	at := f.pos(v)
	if v[p] == f.sel {
		return
	}
	if l := f.wall(); p/l.cols != at/l.cols {
		f.slideFrom, f.slideAt = f.slideRow(l), f.t
	}
	f.sel, f.moveAt = v[p], f.t
	f.cue("step") // every move is the same tick
}

// Draw draws the phase the floor is in: the title, the floor coming up, a game's card, or the
// floor itself.
func (f *Floor) Draw(fb *engine.FrameBuffer) {
	if f.detail > 1 {
		// Only the frame Run hands over knows what the terminal shows: one the floor makes for a
		// layer gives all it is asked for in any terminal.
		f.got = fb.Canvas().SetDetail(f.detail)
	}
	switch f.phase {
	case phTitle:
		// The floor is laid out unseen behind the title, so that it asks for what it will show
		// while the title waits, and Develop finds it there.
		f.drawFloor(f.layer(3), stPicture)
		fb.FillRect(0, 0, fb.Width(), fb.Height(), cell(glass))
		f.drawTitle(fb, f.elapsed())
	case phReveal:
		f.drawReveal(fb, f.elapsed())
	case phCard:
		f.starting.draw(fb, f.starting.elapsed(), false)
	default:
		f.drawFloor(fb, stWhole)
	}
	f.voice(fb)
}

// elapsed is the seconds since the phase began, on the wall clock.
func (f *Floor) elapsed() float64 { return f.clock().Sub(f.phaseAt).Seconds() }

// drawFloor draws the floor's own frame at a stage, or under its least size the line that asks
// for a larger window. The draw is the same for the same state, however often it is called.
func (f *Floor) drawFloor(fb *engine.FrameBuffer, stage int) {
	f.stage = stage
	defer func() { f.stage = stWhole }()
	fb.FillRect(0, 0, fb.Width(), fb.Height(), cell(glass))
	f.g, f.opened = geo{}, true
	if f.tooSmall() {
		f.drawn = f.drawn[:0]
		lines := wrap(tooSmallLine, f.w-2)
		for i, l := range lines {
			sayCentred(fb, (f.h-len(lines))/2+i, l, plain)
		}
		return
	}
	switch {
	case f.page == pgGames || f.page == pgBoards && f.wallShown(pgBoards) && len(f.view()) > 0:
		f.drawWall(fb)
		if f.colours != None && stage == stWhole {
			f.animate(fb) // no motion without colour: a mix has no voice there
		}
	default:
		f.drawPage(fb)
	}
	f.arrive(fb)
	f.drawNote(fb)
	if f.help {
		f.drawHelp(fb)
	}
	if stage == stDim {
		dimAll(fb)
	}
}

// note is the line over the foot: a game coming home, what went wrong, a new game, or the
// arcade not answering, the first of these there is.
func (f *Floor) note() (string, engine.Color) {
	switch {
	case f.bringing != "" && f.of.Load() < 0:
		return checkLine, plain
	case f.bringing != "":
		done, of := f.done.Load(), f.of.Load()
		pc := int64(100)
		if of > 0 {
			pc = min(100, done*100/of)
		}
		return fmt.Sprintf(homeLine, f.bringing, pc), plain
	case f.said != "":
		return f.said, plain
	case f.news != "":
		return fmt.Sprintf(newLine, f.news), plain
	case f.noList || f.noArcade:
		return offlineLine, dim
	}
	return "", dim
}

// drawNote writes the note up from the row over the foot, a line of the window each.
func (f *Floor) drawNote(fb *engine.FrameBuffer) {
	text, col := f.note()
	if text == "" {
		return
	}
	lines := wrap(text, f.w-2)
	foot := f.h - 1 - f.margin()
	for i, line := range lines {
		y := foot - len(lines) + i
		fb.FillRect(0, y, f.w, 1, cell(glass))
		say(fb, 1, y, line, col)
	}
}

// drawHeader is the one row: the sign, the page, and at the right the arcade's day and the
// player with their mark. Short of room the mark gives way first, then the day.
func (f *Floor) drawHeader(fb *engine.FrameBuffer, x0, m, y int) {
	fb.FillRect(0, y, f.w, 1, cell(glass))
	say(fb, x0, y, signText, plain)
	n := 2 // the brackets
	for i, p := range pageNames {
		if i > 0 {
			n += 2
		}
		n += len(p)
	}
	x := max((f.w-n)/2, x0+len(signText)+3)
	for i, p := range pageNames {
		if i > 0 {
			x += 2
		}
		if i == f.page {
			x = say(fb, x, y, "[", plain)
			x = say(fb, x, y, p, bright)
			x = say(fb, x, y, "]", plain)
		} else {
			x = say(fb, x, y, p, dim)
		}
	}
	end := x
	// A guest's right end asks them in; a player's is the date and their handle with its mark.
	date := strings.ToLower(f.now().UTC().Format("Mon 2 Jan"))
	type right struct{ date, key, who string }
	tries := []right{{date, "S", "sign in"}, {"", "S", "sign in"}}
	if f.signedIn {
		tries = []right{{date, "", words.Marked(f.handle, arcade.Symbol(f.mark))}, {date, "", f.handle}, {"", "", f.handle}}
	}
	for _, r := range tries {
		w := engine.TextWidth(r.who)
		if r.key != "" {
			w += len(r.key) + 1
		}
		if r.date != "" {
			w += len(r.date) + 3
		}
		rx := x0 + m - w
		if rx < end+3 {
			continue
		}
		if r.date != "" {
			rx = say(fb, rx, y, r.date, dim) + 3
		}
		if r.key != "" {
			rx = say(fb, rx, y, r.key, bright) + 1
			say(fb, rx, y, r.who, dim)
			return
		}
		say(fb, rx, y, r.who, bright)
		return
	}
}

// foot is the keys under the wall: on Games, and on Boards, where Enter is in the foot when the
// key has no room beside a board.
func (f *Floor) foot(l lay) [][2]string {
	pairs := [][2]string{kAll, kZoom, kTab, kHelp, kQuit}
	if f.page == pgBoards {
		if l.cols == 1 {
			pairs[0] = kWalk
		}
		if l.th < 14 && f.bringing == "" { // Enter is held while a game comes home
			pairs = slices.Insert(pairs, 2, kPlay)
		}
	}
	if f.bringing != "" {
		pairs = append([][2]string{{"Esc", "stop"}}, pairs...)
	}
	return pairs
}

// drawKeys writes pairs from x: the key bright, its word dim.
func drawKeys(fb *engine.FrameBuffer, x, y int, pairs [][2]string) {
	for i, p := range pairs {
		if i > 0 {
			x += 3
		}
		x = say(fb, x, y, p[0], bright)
		x = say(fb, x+1, y, p[1], dim)
	}
}

// drawChip is the key, reversed, with its word after it.
func (f *Floor) drawChip(fb *engine.FrameBuffer, x, y int) {
	if f.stage < stWhole {
		return // the key goes with the cursor
	}
	c := engine.Cell{Foreground: glass, Background: plain}
	if f.colours == None {
		c.Attrs = engine.Bold
	}
	for i, r := range chipWord {
		c.Character = r
		fb.Set(x+i, y, c)
	}
	say(fb, x+len(chipWord)+1, y, playWord, dim)
}

// drawHelp is the panel of keys over the wall.
func (f *Floor) drawHelp(fb *engine.FrameBuffer) {
	w, h := 50, len(keys)+4
	if f.signedIn {
		h--
	}
	x, y := (f.w-w)/2, max(0, (f.h-h)/2)
	widget.Panel{Title: "Keys", Style: cell(plain), Fill: cell(plain)}.Draw(fb, x, y, w, h)
	y += 2
	for _, k := range keys {
		if k[0] == "S" && f.signedIn {
			continue // signing in is a guest's
		}
		say(fb, x+2, y, k[0], bright)
		say(fb, x+20, y, k[1], dim)
		y++
	}
}

// stampsAt writes stamps, one the player has in on and one not yet in off.
func stampsAt(fb *engine.FrameBuffer, x, y int, s string, on, off engine.Color) {
	for _, r := range s {
		col := off
		if r == '●' {
			col = on
		}
		x = say(fb, x, y, string(r), col)
	}
}

// cell is a blank cell on the glass, in fg.
func cell(fg engine.Color) engine.Cell {
	return engine.Cell{Character: ' ', Foreground: fg, Background: glass}
}

// say writes text from x and returns the column after it.
func say(fb *engine.FrameBuffer, x, y int, text string, fg engine.Color) int {
	n := engine.TextWidth(text)
	widget.Label{Text: text, Style: cell(fg)}.Draw(fb, x, y, n)
	return x + n
}

// sayCentred writes text in the middle of row y.
func sayCentred(fb *engine.FrameBuffer, y int, text string, fg engine.Color) {
	say(fb, (fb.Width()-engine.TextWidth(text))/2, y, text, fg)
}

// wrap breaks text into lines of at most w cells, at its own line breaks and then at spaces. A
// line that fits is left as it is.
func wrap(text string, w int) []string {
	var lines []string
	for _, para := range strings.Split(text, "\n") {
		if engine.TextWidth(para) <= w {
			lines = append(lines, para)
			continue
		}
		line := ""
		for _, word := range strings.Fields(para) {
			for w > 0 && engine.TextWidth(word) > w {
				// A word longer than a line is cut, so that it stays inside what holds it.
				if line != "" {
					lines = append(lines, line)
				}
				line, word = cut(word, w)
				lines = append(lines, line)
				line = ""
			}
			if line != "" && engine.TextWidth(line)+1+engine.TextWidth(word) > w {
				lines = append(lines, line)
				line = ""
			}
			if line != "" {
				line += " "
			}
			line += word
		}
		lines = append(lines, line)
	}
	return lines
}

// cut splits s where it would pass w columns, keeping at least one character before the cut.
func cut(s string, w int) (head, tail string) {
	n := 0
	for i, r := range s {
		if n += engine.TextWidth(string(r)); n > w && i > 0 {
			return s[:i], s[i:]
		}
	}
	return s, ""
}
