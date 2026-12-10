// Package floor is what tty1 shows when it runs alone in a terminal: a wall of screens, one a
// game, to walk, start one from and come back to. tty1 hands it what it knows through Tty1. The
// floor imports what decides an install, never the reverse, and changes nothing of it.
package floor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"glonk.dev/bitmap"
	"glonk.dev/engine"
	"glonk.dev/widget"

	"usr.games/tty1/internal/arcade"
)

// The words a player reads.
const (
	signText     = "#!/usr/games"
	checkLine    = "Checking the studio's signature..."
	homeLine     = "Bringing %s home...  %d%%"
	newLine      = "New on the floor: %s."
	tooSmallLine = "Make the window larger: the floor needs 60 by 16 cells."
	offlineLine  = "The arcade did not answer. The games here still play."
	chipWord     = " Enter "
	playWord     = "play"
)

// keys is the panel ? opens.
var keys = [][2]string{
	{"Arrows, h j k l", "choose a game"},
	{"Enter", "play it"},
	{"+ -", "zoom"},
	{"Esc", "stop bringing a game home"},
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
	// Player returns the handle of the player signed in, if one is.
	Player() (handle string, signedIn bool)
	// Mark returns the mark the player signed in uses, if any.
	Mark(ctx context.Context) (string, error)
	// Stamps returns the stamps of the player signed in.
	Stamps(ctx context.Context) (arcade.Stamps, error)
	// Scores returns today's board of a game.
	Scores(ctx context.Context, game string) (arcade.Board, error)
	// Bring brings a game home, the way tty1 install does, telling progress how much of its
	// download has come once the download starts.
	Bring(ctx context.Context, game string, progress func(done, of int64)) error
}

// Config is where the floor keeps what it keeps, and how it reaches the terminal.
type Config struct {
	Dir     string // tty1's folder
	Now     func() time.Time
	Colours Colours
}

// Floor is the floor, an engine.Game that Run drives.
type Floor struct {
	tty1    Tty1
	dir     string
	now     func() time.Time
	colours Colours

	w, h int
	t    float64 // seconds of the floor's frames

	tiles []tile
	sel   int
	cols  int // columns asked for with + and -; 0 lets the width choose

	handle, mark string
	stamps       arcade.Stamps // the player's, for every game, whether its tile is up yet
	signedIn     bool
	noList       bool // the site's list could not be read
	noArcade     bool // the arcade did not answer the last call
	lit          map[string]bool
	litDay       string
	news         string // the game New on the floor names, until a key
	said         string // what went wrong, until a key
	help         bool

	moveAt, slideAt, slideFrom float64

	bringing string // the game being brought home
	stop     context.CancelFunc
	done, of atomic.Int64

	play string // the game Enter chose to start

	ctx     context.Context
	end     context.CancelFunc
	wg      sync.WaitGroup
	answers chan func()
	calls   chan struct{}
	drawn   []int // the tiles the last frame drew
	opened  bool  // a frame has been drawn
	g       geo
}

type tile struct {
	Row
	pic         *bitmap.Bitmap // held only while the tile is drawn
	picAt       float64        // when its picture arrived; -1 if it was there from the start
	read        bool           // its kept picture has been asked for since it was last dropped
	had         bool           // a picture of it has been shown, so one read again does not warm in
	best, yours string
	dayAt       float64 // when today's board arrived; -1 for none
	asked       bool    // today's board has been asked for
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
	far      float64 // rows from the one faced, up to 1
}

// New returns the floor with what is home, and starts asking for the rest.
func New(t Tty1, c Config) *Floor {
	f := &Floor{tty1: t, dir: c.Dir, now: c.Now, colours: c.Colours, moveAt: -99, slideAt: -99}
	f.ctx, f.end = context.WithCancel(context.Background())
	f.answers = make(chan func(), 64)
	f.calls = make(chan struct{}, atOnce)
	f.lighten()
	f.setRows(t.Home(), load(c.Dir))
	f.handle, f.signedIn = t.Player()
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
	if err != nil {
		f.said = err.Error()
	}
	f.lighten()
	// Starting a game may have found the session ended.
	was := f.signedIn
	f.handle, f.signedIn = f.tty1.Player()
	if !f.signedIn {
		f.forget()
		return
	}
	if !was {
		f.askPlayer()
		return
	}
	f.askStamps()
	for i := range f.tiles {
		if f.tiles[i].Name == game {
			f.askScores(i)
		}
	}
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
// listed game whose kept picture is of another release, or which has none, has one fetched.
func (f *Floor) setRows(rows []Row, s state) {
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
// the pictures it will draw are read at once, so that the floor opens with them.
func (f *Floor) see() {
	drawn := map[int]bool{}
	if l := f.wall(); !l.words { // a window too small is in words too
		if f.opened {
			for _, i := range f.drawn {
				drawn[i] = true
			}
		} else {
			fr := f.slideRow(l)
			for i := range f.tiles {
				_, drawn[i] = l.at(i, fr)
			}
		}
	}
	for i := range f.tiles {
		t := &f.tiles[i]
		switch {
		case !drawn[i]:
			if t.pic != nil {
				t.pic, t.read = nil, false
			}
		case !t.read && !f.opened:
			t.read, t.had = true, true
			if t.pic, _ = kept(f.dir, t.Name); t.pic != nil {
				t.pic.Halved(1)
			}
		case !t.read:
			t.read = true
			name := t.Name
			f.call(func(context.Context) func() {
				pic, _ := kept(f.dir, name)
				if pic != nil {
					pic.Halved(1) // made here, not in the frame that first draws it
				}
				return func() { f.shown(name, pic) }
			})
		}
	}
}

// shown puts up a game's picture read from what is kept, warming in the first time it shows.
func (f *Floor) shown(name string, pic *bitmap.Bitmap) {
	for i := range f.tiles {
		if t := &f.tiles[i]; t.Name == name {
			t.pic = pic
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
	var fresh []string
	for _, r := range rows {
		if r.Listed && !slices.Contains(s.Shown, r.Name) {
			fresh = append(fresh, r.Name)
		}
	}
	if len(fresh) == 0 {
		return
	}
	// The first time, every game is new: none is singled out.
	if s.Shown != nil {
		f.news = fresh[0]
	}
	s.Shown = append(s.Shown, fresh...)
	_ = s.save(f.dir)
}

// askPlayer asks the arcade for the signed-in player's mark and stamps.
func (f *Floor) askPlayer() {
	if !f.signedIn {
		return
	}
	f.call(func(ctx context.Context) func() {
		mark, err := f.tty1.Mark(ctx)
		return func() {
			if f.answered(err) {
				f.mark = mark
			}
		}
	})
	f.askStamps()
}

// askStamps asks the arcade for the player's stamps, for every game at once.
func (f *Floor) askStamps() {
	f.call(func(ctx context.Context) func() {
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
	f.tiles[i].asked = true
	name := f.tiles[i].Name
	f.call(func(ctx context.Context) func() {
		b, err := f.tty1.Scores(ctx, name)
		return func() {
			if !f.answered(err) {
				return
			}
			for i := range f.tiles {
				if t := &f.tiles[i]; t.Name == name {
					t.best, t.yours, t.dayAt = "", "", f.t
					if len(b.Board) > 0 {
						t.best, t.yours = fmt.Sprint(b.Board[0].Score), "-"
					}
					if b.You != nil {
						t.yours = fmt.Sprint(b.You.Score)
					}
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
	if arcade.Kind(err) == "session" {
		f.signedIn = false
		f.forget()
		return false
	}
	// An arcade from before a call answers it with none, and that is no failure.
	f.noArcade = errors.Is(err, arcade.ErrUnreachable) || errors.Is(err, arcade.ErrNotAnswering) && !errors.Is(err, arcade.ErrNoCall)
	return err == nil
}

// forget drops a player's day, for a guest's floor.
func (f *Floor) forget() {
	f.mark, f.stamps, f.noArcade = "", arcade.Stamps{}, false
	for i := range f.tiles {
		t := &f.tiles[i]
		t.best, t.yours, t.dayAt, t.asked = "", "", -1, false
	}
}

// Resize is the window's size, before the first frame and whenever it changes.
func (f *Floor) Resize(w, h int) { f.w, f.h = w, h }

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
		return engine.ErrQuit // brought home: it starts
	}
	if day(f.now()) != f.litDay {
		// The arcade's day turned over: nothing is lit, and today's boards and stamps are another
		// day's.
		f.lighten()
		for i := range f.tiles {
			f.tiles[i].asked, f.tiles[i].best, f.tiles[i].yours = false, "", ""
		}
		f.stamps = arcade.Stamps{}
		if f.signedIn {
			f.askStamps()
		}
	}
	f.see()
	if f.signedIn {
		for _, i := range f.drawn {
			if i < len(f.tiles) && !f.tiles[i].asked {
				f.askScores(i)
			}
		}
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
		switch {
		case !press:
		case e.Key == 'q' || e.Key == 'Q':
			return engine.ErrQuit
		case e.Key == '?':
			f.help = true
			continue
		case e.Key == engine.KeyEscape && f.bringing != "":
			f.stop()
			continue
		case e.Key == '+' || e.Key == '=' || e.Key == '-':
			cols := f.wall().cols - 1 // in: fewer, larger pictures
			if e.Key == '-' {
				cols += 2
			}
			f.cols = max(1, min(mostCols, cols))
			continue
		}
		// A game being brought home holds the cursor on it.
		if f.tooSmall() || f.bringing != "" || len(f.tiles) == 0 {
			continue
		}
		if e.Key == engine.KeyEnter && press {
			if f.enter() {
				return engine.ErrQuit
			}
			continue
		}
		f.walk(e.Key)
	}
	return nil
}

// enter starts the game faced, or if it is not home and current, brings it home first.
func (f *Floor) enter() bool {
	t := f.tiles[f.sel]
	if t.Ready {
		f.play = t.Name
		return true
	}
	name := t.Name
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
	return false
}

// brought is a game's bringing home over: started if it came home, said if it could not.
func (f *Floor) brought(name string, ctx context.Context, err error) {
	f.bringing = ""
	switch {
	case ctx.Err() != nil:
		// Stopped: what was half downloaded is gone with the install that stopped.
	case err != nil:
		f.said = err.Error()
	default:
		for i := range f.tiles {
			if f.tiles[i].Name == name {
				f.tiles[i].Ready = true
			}
		}
		f.play = name
	}
	f.stop()
}

// walk moves the cursor over the tiles in reading order; Up and Down keep the column.
func (f *Floor) walk(k engine.Key) {
	cols, n := f.wall().cols, len(f.tiles)
	switch k {
	case engine.KeyLeft, 'h':
		f.moveTo(f.sel - 1)
	case engine.KeyRight, 'l':
		f.moveTo(f.sel + 1)
	case engine.KeyUp, 'k':
		if f.sel-cols >= 0 {
			f.moveTo(f.sel - cols)
		}
	case engine.KeyDown, 'j':
		if f.sel+cols < n {
			f.moveTo(f.sel + cols)
		} else if (f.sel/cols+1)*cols < n {
			f.moveTo(n - 1) // the last tile of a short row
		}
	}
}

// moveTo puts the cursor on tile i, and slides the wall if that is another row.
func (f *Floor) moveTo(i int) {
	i = max(0, min(len(f.tiles)-1, i))
	if i == f.sel {
		return
	}
	if l := f.wall(); i/l.cols != f.sel/l.cols {
		f.slideFrom, f.slideAt = f.slideRow(l), f.t
	}
	f.sel, f.moveAt = i, f.t
}

// Draw draws the floor, or under its least size the line that asks for a larger window.
func (f *Floor) Draw(fb *engine.FrameBuffer) {
	fb.FillRect(0, 0, fb.Width(), fb.Height(), cell(glass))
	f.g, f.opened = geo{}, true
	if f.tooSmall() {
		f.drawn = f.drawn[:0]
		lines := wrap(tooSmallLine, f.w-2)
		for i, l := range lines {
			sayCentred(fb, (f.h-len(lines))/2+i, l, plain)
		}
		f.voice(fb)
		return
	}
	f.drawWall(fb)
	if f.colours != None {
		f.animate(fb) // no motion without colour: a mix has no voice there
	}
	f.drawNote(fb)
	if f.help {
		f.drawHelp(fb)
	}
	f.voice(fb)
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
	say(fb, x0, y, signText, plain)
	const tab = "[Games]"
	x := max((f.w-len(tab))/2, x0+len(signText)+3)
	x = say(fb, x, y, "[", plain)
	x = say(fb, x, y, "Games", bright)
	end := say(fb, x, y, "]", plain)
	date := strings.ToLower(f.now().UTC().Format("Mon 2 Jan"))
	tries := [][2]string{{date, ""}}
	if f.signedIn {
		me := f.handle
		if f.mark != "" {
			me += " " + f.mark
		}
		tries = [][2]string{{date, me}, {date, f.handle}, {"", f.handle}}
	}
	for _, r := range tries {
		w := engine.TextWidth(r[1])
		if r[0] != "" && r[1] != "" {
			w += 3
		}
		w += len(r[0])
		rx := x0 + m - w
		if rx < end+3 {
			continue
		}
		if r[0] != "" {
			rx = say(fb, rx, y, r[0], dim) + 3
		}
		say(fb, rx, y, r[1], bright)
		return
	}
}

// foot is the keys under the wall.
func (f *Floor) foot() [][2]string {
	pairs := [][2]string{{"←↑↓→", "walk"}, {"+-", "zoom"}, {"?", "keys"}, {"Q", "quit"}}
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
	x, y := (f.w-w)/2, max(0, (f.h-h)/2)
	widget.Panel{Title: "Keys", Style: cell(plain), Fill: cell(plain)}.Draw(fb, x, y, w, h)
	for i, k := range keys {
		say(fb, x+2, y+2+i, k[0], bright)
		say(fb, x+20, y+2+i, k[1], dim)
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
