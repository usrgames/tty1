package floor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"glonk.dev/engine"
	"glonk.dev/widget"

	"usr.games/tty1/internal/arcade"
	"usr.games/tty1/internal/words"
)

// The floor's pages, in the order of their tabs and of the keys 1 to 6.
const (
	pgGames = iota
	pgToday
	pgBoards
	pgCard
	pgPrizes
	pgYou
)

var pageNames = []string{"Games", "Today", "Boards", "Card", "Prizes", "You"}

// The pages' motion, and how long their answers are good for.
const (
	pageGrain = 0.08 // a page's cells come up by a grain,
	pageLen   = 0.12 // so it is whole 0.20 s after its key
	backCool  = 0.40 // the row just played lands bright and cools
	punchLen  = 0.40 // a box found punched turns ○ to ● and cools
	prizeCool = 0.30 // a prize just redeemed warms to plain
	noteFor   = 4.0  // a sentence after an action holds this long
	reread    = 30.0 // the least time before the arcade is asked again what a page shows
)

// The pages' own words.
const (
	boardsPitch = "Today's best on every game, and your place."
	cardPitch   = "This week's card: boxes your runs punch."
	prizesPitch = "Tickets from play, traded for marks, titles and looks."
	signInHead  = "Sign in to the arcade, with a code mailed to you."
	cardOffLine = "Your card is off. Runs punch no boxes."
	planLine    = "One line other players see. Enter changes it."
	presentLine = "%d in the arcade now"
	cardShort   = "This week's card"
	soundOn     = "The title and the floor make their sounds."
	soundOff    = "tty1 is silent. A game keeps its own sound."
)

// The foot's keys.
var (
	kTab    = [2]string{"Tab", "pages"}
	kHelp   = [2]string{"?", "keys"}
	kQuit   = [2]string{"Q", "quit"}
	kPlay   = [2]string{"Enter", "play"}
	kWalk   = [2]string{"↑↓", "walk"}
	kSignIn = [2]string{"Enter", "sign in"}
	kAll    = [2]string{"←↑↓→", "walk"}
	kChange = [2]string{"←→", "change"}
	kZoom   = [2]string{"+-", "zoom"}
	kBack   = [][2]string{{"Enter", "send"}, {"Esc", "back"}}
)

// answer is what the arcade last said to one of the pages' questions, and when.
type answer[T any] struct {
	v       T
	ok      bool    // v is an answer
	none    bool    // the arcade has no such call: one from before it
	failed  bool    // the last question came to no answer
	asking  bool    // a question is out
	askedAt float64 // when it was last asked; -1 never
	at      float64 // when it was last answered; -1 never
	stale   bool    // something changed it since: ask again when shown
}

// due says whether the question is to be asked again.
func (a *answer[T]) due(now float64) bool {
	return !a.asking && (a.askedAt < 0 || a.stale || now-a.askedAt >= reread)
}

// pages is what the floor keeps of its pages.
type pages struct {
	page, pageFrom    int
	pageAt, pageDelay float64
	signFrom          int // the page a sign-in started from, to go back to

	scrollSet                        bool
	scrollFrom, scrollGoal, scrollAt float64

	field    *widget.TextField
	fieldFor string // email, code, handle, plan or yes
	busy     bool   // a change is with the arcade
	strip    string // a sentence after an action, in the strip
	stripAt  float64

	backGame string // the game just played, which lands bright on Today
	backAt   float64

	profile answer[arcade.Profile]
	card    answer[arcade.Card]
	who     answer[int]
	counter answer[arcade.Counter]
	punchAt map[int]float64 // when a box of the card was found punched

	cardSel, prizeSel int
	youRow            string  // the row of You the player is on, by its name; none is the first
	prizeAt           float64 // when the faced prize was redeemed
	yes               prize   // the prize a yes is asked for, at the price seen

	signStep    int  // 0 the email, 1 the code, 2 a handle
	signing     bool // a sign-in's call is out; its answer always comes, as none is dropped
	email, code string
}

func newPages() pages {
	p := pages{pageAt: -99, backAt: -99, prizeAt: -99, punchAt: map[int]float64{}}
	p.dropAnswers()
	return p
}

// dropAnswers forgets what the arcade said for the pages, for another player or a guest.
func (p *pages) dropAnswers() {
	p.profile = answer[arcade.Profile]{askedAt: -1, at: -1}
	p.card = answer[arcade.Card]{askedAt: -1, at: -1}
	p.who = answer[int]{askedAt: -1, at: -1}
	p.counter = answer[arcade.Counter]{askedAt: -1, at: -1}
	p.punchAt = map[int]float64{}
	p.busy = false
}

// ask asks the arcade one of the pages' questions off the frames, for the player signed in now,
// and keeps its answer. then, if given, runs on an answer.
func ask[T any](f *Floor, a *answer[T], q func(context.Context) (T, error), then func(old, new T)) {
	a.asking, a.askedAt, a.stale = true, f.t, false
	f.askArcade(func(ctx context.Context) func() {
		v, err := q(ctx)
		return func() {
			a.asking = false
			gen := f.gen
			switch {
			case errors.Is(err, arcade.ErrNoCall):
				a.none, a.failed = true, false
				return
			case !f.answered(err):
				// Only a session that ended or changed, which makes a new floor, or a stop is no
				// failure.
				a.failed = gen == f.gen && f.signedIn && !errors.Is(err, context.Canceled)
				return
			}
			old := a.v
			a.v, a.ok, a.none, a.failed, a.at = v, true, false, false, f.t
			if then != nil {
				then(old, v)
			}
		}
	})
}

// noAnswer says whether a call came to no answer of the arcade's: it may have been done or not.
func noAnswer(err error) bool {
	return errors.Is(err, arcade.ErrUnreachable) || errors.Is(err, arcade.ErrNotAnswering) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// failed is what to say of a change that was not done: the arcade's refusal, or with no answer
// that tty1 cannot say whether it was, as the commands say.
func failed(err error, whether string) string {
	if noAnswer(err) {
		return words.Unsure(err, whether)
	}
	return err.Error()
}

// askArcade runs q off the frames for the player signed in now, and drops what it comes to if
// another is, or none, by the time it comes.
func (f *Floor) askArcade(q func(ctx context.Context) func()) {
	gen := f.gen
	f.call(func(ctx context.Context) func() {
		then := q(ctx)
		return func() {
			if gen == f.gen {
				then()
			}
		}
	})
}

// need asks the arcade for what the page shows that it has not been asked for lately.
func (f *Floor) need() {
	if !f.signedIn {
		return
	}
	switch f.page {
	case pgGames:
		for _, i := range f.drawn {
			if i < len(f.tiles) && !f.tiles[i].asked {
				f.askScores(i)
			}
		}
	case pgToday:
		for _, i := range f.showing {
			if i < len(f.tiles) && f.boardDue(i) {
				f.askScores(i)
			}
		}
		f.askCard()
		if f.who.due(f.t) {
			ask(f, &f.who, func(ctx context.Context) (int, error) {
				p, err := f.tty1.Who(ctx)
				return len(p), err
			}, nil)
		}
	case pgBoards:
		// Every game is asked once, to know which have a board; only those in sight are read again.
		for i, t := range f.tiles {
			if !t.asked && !t.asking {
				f.askScores(i)
			}
		}
		for _, i := range f.showing {
			if i < len(f.tiles) && f.boardDue(i) {
				f.askScores(i)
			}
		}
	case pgCard:
		f.askCard()
	case pgPrizes:
		if f.counter.due(f.t) {
			ask(f, &f.counter, f.tty1.Counter, nil)
		}
	case pgYou:
		if f.profile.due(f.t) {
			f.askProfile()
		}
	}
}

// boardDue says whether tile i's board is to be read again for a page that shows it.
func (f *Floor) boardDue(i int) bool {
	t := f.tiles[i]
	return !t.asking && (!t.asked || f.t-t.askedAt >= reread)
}

// askCard asks for this week's card, if it is due; a box punched since the last answer warms in.
func (f *Floor) askCard() {
	if !f.card.due(f.t) {
		return
	}
	had := f.card.ok
	ask(f, &f.card, f.tty1.Card, func(old, c arcade.Card) {
		// A card of another length keeps the switch for one who was on it, and no one else.
		if had && len(old.Boxes) > 0 && f.cardSel == len(old.Boxes) {
			f.cardSel = len(c.Boxes)
		} else {
			f.cardSel = min(f.cardSel, max(0, len(c.Boxes)-1))
		}
		if !had {
			return
		}
		found := false
		for i, b := range c.Boxes {
			if b.Punched && i < len(old.Boxes) && !old.Boxes[i].Punched && old.Boxes[i].Game == b.Game {
				f.punchAt[i], found = f.t, true
			}
		}
		if found {
			f.cue("land")
		}
	})
}

// askProfile asks for the player's profile, and the mark it carries for the header.
func (f *Floor) askProfile() {
	ask(f, &f.profile, f.tty1.Profile, func(_, p arcade.Profile) { f.mark = string(p.Mark) })
}

// view is the tiles a page walks, in their order: every game, or on Boards the ones with a board
// today.
func (f *Floor) view() []int {
	v := make([]int, 0, len(f.tiles))
	for i, t := range f.tiles {
		if f.page != pgBoards || len(t.board) > 0 || t.you != nil {
			v = append(v, i)
		}
	}
	return v
}

// pos is where the faced tile is in the page's view, or 0 if it is not in it.
func (f *Floor) pos(v []int) int {
	if p := slices.Index(v, f.sel); p >= 0 {
		return p
	}
	return 0
}

// snap faces the nearest game in the page's view, if the one faced is not in it.
func (f *Floor) snap() {
	v := f.view()
	if len(v) == 0 || slices.Contains(v, f.sel) {
		return
	}
	at := len(v) - 1
	for p, i := range v {
		if i > f.sel {
			at = p
			break
		}
	}
	f.sel = v[at]
}

// setPage goes to page p, keeping the game faced; a Tab held down warms nothing until it rests.
func (f *Floor) setPage(p int, repeat bool) {
	if p == f.page {
		return
	}
	f.pageFrom, f.page, f.pageAt, f.pageDelay = f.page, p, f.t, 0
	if repeat {
		f.pageDelay = restFor
	}
	f.scrollSet, f.strip = false, ""
	f.field, f.fieldFor = nil, "" // a field lives on its page alone: a yes left so spends nothing
	f.cue("step")                 // a page is the same tick as a move
}

// wallShown is whether page p draws the Wall's pictures.
func (f *Floor) wallShown(p int) bool {
	l := f.wall()
	switch p {
	case pgGames:
		return !l.words
	case pgBoards:
		return f.signedIn && !l.words && !f.offline(f.boardsFailed())
	}
	return false
}

// offline says whether a page that needs the arcade has no answer to show: the last question
// came to none and there is no earlier one.
func (f *Floor) offline(failed, ok bool) bool { return failed && !ok }

// boardsFailed is how Boards' answers stand: whether a board came to no answer, and whether any
// came to one.
func (f *Floor) boardsFailed() (failed, ok bool) {
	for _, t := range f.tiles {
		if t.dayAt >= 0 {
			ok = true
		}
	}
	return f.noArcade, ok
}

// The page's rows: the header, the window its body slides in, the strip and the foot.
type pageLay struct{ header, foot, top, bot, strip int }

func (f *Floor) pageLay(strip bool) pageLay {
	m := f.margin()
	l := pageLay{header: m, foot: f.h - 1 - m}
	l.top, l.bot = l.header+2, l.foot-1
	if strip {
		l.strip = l.foot - 3
		l.bot = l.strip - 1
	}
	return l
}

// measure is a page's column: at most most cells wide, in the middle of the window.
func (f *Floor) measure(most int) (x0, m int) {
	m = min(f.w-2, most)
	return (f.w - m) / 2, m
}

// sheet is a frame the window's width and h rows high, for a page taller than the window.
func (f *Floor) sheet(h int) *engine.FrameBuffer {
	sh, _ := engine.NewFrameBuffer(f.w, max(1, h))
	sh.FillRect(0, 0, f.w, sh.Height(), cell(glass))
	return sh
}

// show puts the sheet in rows [top, bot) with tail rows under it: centred when it fits, else
// scrolled so the focus row sits mid-window, sliding there as the Wall's rows do. It returns the
// first row under the sheet, and the sheet's row at top.
func (f *Floor) show(fb, sh *engine.FrameBuffer, top, bot, focus, tail int) (under, off int) {
	v := bot - top
	if sh.Height()+tail <= v {
		y0 := top + (v-sh.Height()-tail)/2
		blit(fb, sh, y0, top, bot, 0)
		f.scrollSet = false
		return y0 + sh.Height(), top - y0
	}
	v -= tail
	target := float64(max(0, min(focus-v/2, sh.Height()-v)))
	if !f.scrollSet || f.colours == None {
		f.scrollSet, f.scrollFrom, f.scrollGoal, f.scrollAt = true, target, target, -99
	} else if target != f.scrollGoal {
		f.scrollFrom, f.scrollGoal, f.scrollAt = f.scrollNow(), target, f.t
	}
	off = int(math.Round(f.scrollNow()))
	blit(fb, sh, top, top, top+v, off)
	return top + v, off
}

func (f *Floor) scrollNow() float64 {
	k := (f.t - f.scrollAt) / slideLen
	if k >= 1 || k < 0 {
		return f.scrollGoal
	}
	return f.scrollFrom + (f.scrollGoal-f.scrollFrom)*easeOutCubic(k)
}

// blit copies the sheet's rows into fb's rows [lo, hi), its row off at row at.
func blit(fb, sh *engine.FrameBuffer, at, lo, hi, off int) {
	for y := lo; y < hi; y++ {
		if sy := y - at + off; sy >= 0 && sy < sh.Height() {
			for x := range min(fb.Width(), sh.Width()) {
				fb.Set(x, y, sh.At(x, sy))
			}
		}
	}
}

// chipAt is the key, reversed, and its word after it.
func (f *Floor) chipAt(fb *engine.FrameBuffer, x, y int, word string) int {
	if f.stage < stWhole {
		return x + len(chipWord) + 1 + engine.TextWidth(word) // the key goes with the cursor
	}
	c := engine.Cell{Foreground: glass, Background: plain}
	if f.colours == None {
		c.Attrs = engine.Bold
	}
	for i, r := range chipWord {
		c.Character = r
		fb.Set(x+i, y, c)
	}
	return say(fb, x+len(chipWord)+1, y, word, dim)
}

// plateAt writes text reversed on a plate w cells wide from x.
func plateAt(fb *engine.FrameBuffer, x, y, w int, text string, bg engine.Color) {
	c := engine.Cell{Character: ' ', Foreground: glass, Background: bg}
	fb.FillRect(x, y, w, 1, c)
	for i, r := range []rune(text) {
		c.Character = r
		fb.Set(x+1+i, y, c)
	}
}

// labelled is a label, dim, and its value after it, bright once it has warmed in.
func (f *Floor) labelled(fb *engine.FrameBuffer, x, y int, label, value string, at float64) {
	x = say(fb, x, y, label, dim)
	col := bright
	if value == "-" {
		col = dim
	}
	say(fb, x+1, y, value, f.tone(col, f.warm(at)))
}

// tell keeps a sentence after an action for the strip.
func (f *Floor) tell(s string) { f.strip, f.stripAt = s, f.t }

// noted is the strip's sentence, while it holds.
func (f *Floor) noted() string {
	if f.strip != "" && f.t-f.stripAt < noteFor {
		return f.strip
	}
	return ""
}

// drawPage draws a page that is not the Wall.
func (f *Floor) drawPage(fb *engine.FrameBuffer) {
	f.showing = f.showing[:0]
	pitch := map[int]string{pgBoards: boardsPitch, pgCard: cardPitch, pgPrizes: prizesPitch}[f.page]
	switch {
	case !f.signedIn && pitch != "":
		f.drawPitch(fb, pitch, guestLine)
	case f.page == pgToday:
		f.drawToday(fb)
	case f.page == pgBoards && f.offline(f.boardsFailed()):
		f.drawPitch(fb, offlineLine, "")
	case f.page == pgBoards && len(f.view()) == 0:
		f.drawPitch(fb, boardsPitch, "")
	case f.page == pgBoards:
		f.drawBoardsWords(fb)
	case f.page == pgCard && f.offline(f.card.failed, f.card.ok):
		f.drawPitch(fb, offlineLine, "")
	case f.page == pgCard:
		f.drawCardPage(fb)
	case f.page == pgPrizes && f.offline(f.counter.failed, f.counter.ok):
		f.drawPitch(fb, offlineLine, "")
	case f.page == pgPrizes:
		f.drawPrizes(fb)
	case f.page == pgYou:
		f.drawYou(fb)
	}
	f.drawHeader(fb, 1, f.w-2, f.margin())
}

// drawPitch is a page with nothing to show yet: what it holds, then the guest line.
func (f *Floor) drawPitch(fb *engine.FrameBuffer, what, then string) {
	l := f.pageLay(false)
	lines, n := wrap(what, f.w-4), 0
	if then != "" {
		lines = append(lines, "")
		n = len(lines)
		lines = append(lines, wrap(then, f.w-4)...)
	}
	y := l.top + (l.bot-l.top-len(lines))/2
	for i, s := range lines {
		col := dim
		if n > 0 && i >= n {
			col = plain
		}
		sayCentred(fb, y+i, s, col)
	}
	drawKeys(fb, 1, l.foot, [][2]string{kTab, kHelp, kQuit})
}

// todayCols are where Today's stamps, yours, place and best start, from the measure's left.
func todayCols(m int) [4]int {
	if m < 78 {
		return [4]int{16, 21, 31, 40}
	}
	e := m - 78
	return [4]int{19, 28 + e/4, 41 + e/2, 53 + 3*e/4}
}

// drawToday is the day on one sheet: a row per game in the Wall's order, then the week's card and
// who is here.
func (f *Floor) drawToday(fb *engine.FrameBuffer) {
	l := f.pageLay(false)
	x0, m := f.measure(96)
	wide := m >= 78
	cols := todayCols(m)
	n := max(1, len(f.tiles))
	sh := f.sheet(2*n + 1)
	for i, t := range f.tiles {
		y := 1 + 2*i
		col := dim
		if f.lit[t.Name] {
			col = plain
		}
		if i == f.sel {
			col = bright
		}
		say(sh, x0+2, y, t.Name+"(6)", col)
		if !f.signedIn || t.dayAt < 0 || len(t.board) == 0 && t.you == nil {
			continue
		}
		day := f.warm(t.dayAt)
		if marks := f.stamps.Marks(t.Name); marks != "" {
			stampsAt(sh, x0+cols[0], y, marks, f.tone(plain, day), f.tone(dim, day))
		}
		f.labelled(sh, x0+cols[1], y, "yours", t.yours, t.dayAt)
		if t.you != nil {
			f.labelled(sh, x0+cols[2], y, "place", strconv.Itoa(t.you.Rank), t.dayAt)
		}
		if t.best != "" {
			f.labelled(sh, x0+cols[3], y, "best", t.best, t.dayAt)
		}
	}
	by := 2 * f.sel
	if len(f.tiles) > 0 {
		col := plain
		if e := f.t - f.moveAt; e < landCool {
			col = f.mixV(plain, bright, 1-e/landCool)
		}
		if back := f.t - f.backAt; f.tiles[f.sel].Name == f.backGame && back < backCool {
			col = f.mixV(plain, bright, 1-back/backCool)
		}
		f.drawBox(sh, rect{x0, by, m, 3}, col)
		if wide {
			f.chipAt(sh, x0+m-14, by+1, playWord)
		}
	}
	// A sentence in the last row's place is wrapped to the measure: the window keeps it whole.
	var last []string
	col := plain
	switch {
	case !f.signedIn:
		last = wrap(guestLine, m-3)
	case f.offline(f.card.failed, f.card.ok):
		last, col = wrap(offlineLine, m-3), dim
	}
	y, off := f.show(fb, sh, l.top, l.bot, by+1, max(1, len(last)))
	// The tiles whose rows are in the window are the ones whose day is asked for.
	for i := range f.tiles {
		if sy := 1 + 2*i - off; sy >= 0 && sy < y-l.top {
			f.showing = append(f.showing, i)
		}
	}
	switch {
	case last != nil:
		for i, s := range last {
			say(fb, x0+2, y+i, s, col)
		}
	case f.card.ok || f.card.none:
		x := say(fb, x0+2, y, cardShort, dim)
		at := f.warm(f.card.at)
		switch c := f.card.v; {
		case f.card.none || len(c.Boxes) == 0:
			say(fb, x+3, y, "-", f.tone(dim, at))
		case c.Off:
			say(fb, x+3, y, "off", f.tone(dim, at))
		default:
			say(fb, x+3, y, fmt.Sprintf("%d of %d", punched(c), len(c.Boxes)), f.tone(bright, at))
		}
		if f.who.ok {
			p := fmt.Sprintf(presentLine, f.who.v)
			say(fb, x0+m-1-len(p), y, p, f.tone(dim, f.warm(f.who.at)))
		}
	}
	pairs := [][2]string{kWalk}
	if !wide {
		pairs = append(pairs, kPlay)
	}
	drawKeys(fb, 1, l.foot, append(pairs, kTab, kHelp, kQuit))
}

func punched(c arcade.Card) int {
	n := 0
	for _, b := range c.Boxes {
		if b.Punched {
			n++
		}
	}
	return n
}

// boardRows are the rows of a board a page shows: its best, at most n, with the player's own on
// the last if they are outside them.
func boardRows(t tile, n int) []arcade.Placing {
	rows := slices.Clone(t.board[:min(n, len(t.board))])
	if t.you != nil && n > 0 && !slices.Contains(rows, *t.you) {
		if len(rows) == n {
			rows[n-1] = *t.you
		} else {
			rows = append(rows, *t.you)
		}
	}
	return rows
}

// boardRow is one row of a board: rank, handle and mark at x, the score at the right of w cells;
// the player's own row reversed.
func (f *Floor) boardRow(fb *engine.FrameBuffer, x, y, w int, p arcade.Placing, you bool, col func(engine.Color) engine.Color) {
	left := fmt.Sprintf("%2d  %s", p.Rank, words.Marked(p.Handle, p.Mark))
	score := strconv.Itoa(p.Score)
	if you {
		bg := col(plain)
		plateAt(fb, x-1, y, w+1, left, bg)
		for i, r := range score {
			fb.Set(x+w-len(score)+i, y, engine.Cell{Character: r, Foreground: glass, Background: bg})
		}
		return
	}
	say(fb, x, y, left, col(dim))
	say(fb, x+w-len(score), y, score, col(plain))
}

// boardWords are a tile's words on Boards: beside its picture, today's best ten in place of the
// blurb. With room the name and players head them and the key ends them; without, the faced one
// gives its name to the box's border and every row to the board.
func (f *Floor) boardWords(fb *engine.FrameBuffer, l lay, r rect, i int, far float64) {
	t := f.tiles[i]
	in := func(y int) bool { return y >= l.top && y < l.bot }
	col := func(c engine.Color) engine.Color { return f.dark(f.tone(c, f.warm(t.dayAt)), far) }
	x, y, w := r.x+r.w+3, r.y, l.cw-r.w-3
	name := dim
	if f.lit[t.Name] {
		name = plain
	}
	faced := i == f.sel
	first, n := y+3, min(10, r.h-5)
	switch {
	case r.h >= 14:
		if in(y) {
			say(fb, x, y, t.Name+"(6)", f.dark(name, far))
			if marks := f.stamps.Marks(t.Name); marks != "" && far < 0.5 {
				day := f.warm(t.dayAt)
				stampsAt(fb, x+w-3, y, marks, f.tone(plain, day), f.tone(dim, day))
			}
		}
		if in(y + 1) {
			say(fb, x, y+1, t.Players, f.dark(dim, far))
		}
	case faced:
		first, n = y, min(10, r.h)
	default:
		if in(y) {
			say(fb, x, y, t.Name+"(6)", f.dark(name, far))
		}
		first, n = y+1, min(10, r.h-1)
	}
	for j, p := range boardRows(t, n) {
		if in(first + j) {
			f.boardRow(fb, x, first+j, w, p, t.you != nil && p == *t.you, col)
		}
	}
	if r.h >= 14 && faced && far < 0.5 && in(y+r.h-1) {
		f.drawChip(fb, x, y+r.h-1)
	}
}

// drawBoardsWords is Boards with no pictures: each game's name and board in a column that slides.
func (f *Floor) drawBoardsWords(fb *engine.FrameBuffer) {
	l := f.pageLay(false)
	x0, m := f.measure(60)
	v := f.view()
	const per = 12
	sh := f.sheet(per*len(v) - 1)
	at := 0
	for p, i := range v {
		t := f.tiles[i]
		y := p * per
		col := dim
		if f.lit[t.Name] {
			col = plain
		}
		if i == f.sel {
			col, at = bright, p
		}
		say(sh, x0+1, y, t.Name+"(6)", col)
		warm := func(c engine.Color) engine.Color { return f.tone(c, f.warm(t.dayAt)) }
		for j, row := range boardRows(t, 10) {
			f.boardRow(sh, x0+2, y+1+j, m-3, row, t.you != nil && row == *t.you, warm)
		}
		f.showing = append(f.showing, i)
	}
	f.show(fb, sh, l.top, l.bot, at*per+5, 0)
	drawKeys(fb, 1, l.foot, [][2]string{kWalk, kPlay, kTab, kHelp, kQuit})
}

// drawCardPage is the week's card as one object: its boxes in a column, the faced one bright with
// the key, then when a new one comes, then the switch. No pay words while the arcade sends none.
func (f *Floor) drawCardPage(fb *engine.FrameBuffer) {
	l := f.pageLay(false)
	x0, cw := f.measure(56)
	c := f.card.v
	if !f.card.ok && !f.card.none {
		drawKeys(fb, 1, l.foot, [][2]string{kTab, kHelp, kQuit})
		return // the card is on its way, and warms in when it comes
	}
	if f.card.none || len(c.Boxes) == 0 {
		lines := wrap(words.NoCard, f.w-4)
		for i, s := range lines {
			sayCentred(fb, l.top+(l.bot-l.top-len(lines))/2+i, s, dim)
		}
		drawKeys(fb, 1, l.foot, [][2]string{kTab, kHelp, kQuit})
		return
	}
	bs := c.Boxes
	n := len(bs)
	f.cardSel = min(f.cardSel, n)
	at := f.warm(f.card.at)
	vo := func(col engine.Color) engine.Color {
		if c.Off && col != glass {
			col = dim
		}
		return f.tone(col, at)
	}
	every := words.NewCard
	if c.Pays.Sent && c.Pays.N > 0 {
		every = words.Pays(c.Pays.N) + " " + every
	}
	if c.Off {
		every = cardOffLine
	}
	lines := wrap(every, f.w-x0-4)
	sh := f.sheet(n + 7 + len(lines))
	f.drawBox(sh, rect{x0, 0, cw, n + 4}, vo(plain))
	for x := x0 + 1; x < x0+cw-1; x++ {
		sh.Set(x, 2, engine.Cell{Character: '─', Foreground: vo(plain), Background: glass})
	}
	sh.Set(x0, 2, engine.Cell{Character: '├', Foreground: vo(plain), Background: glass})
	sh.Set(x0+cw-1, 2, engine.Cell{Character: '┤', Foreground: vo(plain), Background: glass})
	say(sh, x0+2, 1, words.CardHead(c), vo(plain))
	for i, b := range bs {
		y := 3 + i
		col, glyph := dim, "○"
		if b.Punched {
			col, glyph = plain, "●"
			if p, ok := f.punchAt[i]; ok && f.t-p < punchLen && f.colours != None {
				if f.t-p < 0.10 {
					glyph = "○"
				}
				col = f.mixV(plain, bright, 1-(f.t-p)/punchLen)
			}
		}
		if i == f.cardSel {
			col = bright
		}
		col = vo(col)
		say(sh, x0+3, y, glyph, col)
		say(sh, x0+7, y, b.Game, col)
		say(sh, x0+20, y, b.Stamp, col)
		if i == f.cardSel && !c.Off && f.tile(b.Game) >= 0 {
			f.chipAt(sh, x0+cw-15, y, playWord)
		}
	}
	for i, s := range lines {
		say(sh, x0+2, n+5+i, s, dim)
	}
	sw := n + 6 + len(lines)
	col := dim
	if f.cardSel == n {
		col = bright
	}
	x := say(sh, x0+2, sw, "Card", col)
	off := 0
	if c.Off {
		off = 1
	}
	choices(sh, x+3, sw, []string{"on", "off"}, off)
	focus := 3 + f.cardSel
	if f.cardSel == n {
		focus = sw
	}
	f.show(fb, sh, l.top, l.bot, focus, 0)
	pairs := [][2]string{kWalk}
	if f.cardSel == n {
		pairs = append(pairs, kChange)
	}
	drawKeys(fb, 1, l.foot, append(pairs, kTab, kHelp, kQuit))
}

// choices writes a set with the chosen one in brackets, as the tabs are.
func choices(fb *engine.FrameBuffer, x, y int, names []string, chosen int) {
	for i, s := range names {
		if i > 0 {
			x += 2
		}
		if i == chosen {
			x = say(fb, x, y, "[", plain)
			x = say(fb, x, y, s, bright)
			x = say(fb, x, y, "]", plain)
		} else {
			x = say(fb, x, y, s, dim)
		}
	}
}

// tile returns the index of the tile of a game, or -1.
func (f *Floor) tile(name string) int {
	return slices.IndexFunc(f.tiles, func(t tile) bool { return t.Name == name })
}

// keyCard is the card's keys: walk the boxes and the switch, play a box's game, turn it off or on.
func (f *Floor) keyCard(k engine.Key, press bool) {
	if !f.card.ok || f.card.none || len(f.card.v.Boxes) == 0 {
		return
	}
	c := f.card.v
	n := len(c.Boxes)
	switch k {
	case engine.KeyUp, 'k', engine.KeyDown, 'j':
		to := max(0, f.cardSel-1)
		if k == engine.KeyDown || k == 'j' {
			to = min(n, f.cardSel+1)
		}
		if to != f.cardSel {
			f.cardSel = to
			f.cue("step")
		}
	case engine.KeyLeft, 'h', engine.KeyRight, 'l', engine.KeyEnter:
		if !press || f.busy {
			return
		}
		if f.cardSel < n {
			if i := f.tile(c.Boxes[f.cardSel].Game); k == engine.KeyEnter && !c.Off && i >= 0 {
				f.sel = i
				f.enterPlay()
			}
			return
		}
		off := k == engine.KeyRight || k == 'l' || k == engine.KeyEnter && !c.Off
		if off == c.Off {
			return
		}
		f.busy = true
		seat := f.seat
		f.askArcade(func(ctx context.Context) func() {
			err := f.tty1.SetCardOff(ctx, seat, off)
			return func() {
				f.busy = false
				if err == nil {
					f.card.v.Off, f.card.stale = off, true
					f.cue("step")
					return
				}
				if f.changeAnswered(err) {
					state := "on"
					if off {
						state = "off"
					}
					f.said = failed(err, words.WhetherCard(state))
				}
			}
		})
	}
}

// changeAnswered takes what a change came to that was not done: false if the session ended, which
// makes the floor a guest's.
func (f *Floor) changeAnswered(err error) bool {
	if arcade.Kind(err) == "session" || errors.Is(err, ErrSeat) {
		f.answered(err)
		return false
	}
	return true
}

// prize is a prize on the counter, or the default of its kind, which every player has.
type prize struct {
	kind, name string
	game       string // the game it is for, if the arcade says
	shows      arcade.Symbol
	price      int
	free       bool
	yours      bool
}

// shown is how a prize stands on its shelf: its mark, or its name.
func (p prize) shown() string {
	if p.shows != "" {
		return string(p.shows)
	}
	return strings.ReplaceAll(p.name, "-", " ")
}

// slot is a prize on the counter: its column, its width, and its row, counted over the shelves.
type slot struct {
	p      prize
	x, w   int
	row, y int
}

// shelves are the counter's prizes by kind, in the arcade's order, each kind's default first.
func shelves(c arcade.Counter) (kinds []string, byKind map[string][]prize) {
	byKind = map[string][]prize{}
	for _, p := range c.Prizes {
		if _, seen := byKind[p.Kind]; !seen {
			kinds = append(kinds, p.Kind)
			if d := c.Defaults[p.Kind]; d != "" {
				byKind[p.Kind] = append(byKind[p.Kind], prize{kind: p.Kind, name: d, free: true, yours: true})
			}
		}
		byKind[p.Kind] = append(byKind[p.Kind], prize{kind: p.Kind, name: p.Name, game: p.Game, shows: p.Shows, price: p.Price, yours: p.Yours})
	}
	return kinds, byKind
}

// prizeSlots lays the shelves out in rows from x0, wrapping a shelf that does not fit m cells.
func prizeSlots(c arcade.Counter, x0, m int) (slots []slot, heads []int, h int) {
	kinds, byKind := shelves(c)
	y, row := 0, 0
	for _, k := range kinds {
		heads = append(heads, y)
		y++
		x := x0 + 3
		for _, p := range byKind[k] {
			w := max(engine.TextWidth(p.shown()), len("in use"), len(strconv.Itoa(p.price))) + 3
			if p.shows != "" {
				w = 8
			}
			if x > x0+3 && x+w-3 > x0+m {
				y, row, x = y+2, row+1, x0+3
			}
			slots = append(slots, slot{p: p, x: x, w: w, row: row, y: y})
			x += w
		}
		y, row = y+3, row+1
	}
	return slots, heads, y - 1
}

// state is what a prize is to the player: in use, theirs, or its price.
func (f *Floor) state(p prize) (label string, yours, inUse bool) {
	use := f.counter.v.Uses[p.kind]
	inUse = use == p.name || use == "" && p.free
	switch {
	case inUse:
		return "in use", true, true
	case p.free && p.name == "none":
		return "", true, false
	case p.free:
		return "yours", true, false
	case p.yours:
		return "yours", true, false
	}
	return strconv.Itoa(p.price), false, false
}

// drawPrizes is the counter: its shelves, the faced prize a reversed plate, and the strip saying
// what it costs in tty1 redeem's own sentences.
func (f *Floor) drawPrizes(fb *engine.FrameBuffer) {
	l := f.pageLay(true)
	x0, m := f.measure(78)
	c := f.counter.v
	if !f.counter.ok {
		drawKeys(fb, 1, l.foot, [][2]string{kTab, kHelp, kQuit})
		return // the counter is on its way, and warms in when it comes
	}
	slots, heads, h := prizeSlots(c, x0, m)
	if len(slots) == 0 {
		lines := wrap(words.EmptyCounter, f.w-4)
		for i, s := range lines {
			sayCentred(fb, l.top+(l.bot-l.top-len(lines))/2+i, s, dim)
		}
		drawKeys(fb, 1, l.foot, [][2]string{kTab, kHelp, kQuit})
		return
	}
	f.prizeSel = min(f.prizeSel, len(slots)-1)
	at := f.warm(f.counter.at)
	sh := f.sheet(h)
	kinds, byKind := shelves(c)
	for i, k := range kinds {
		say(sh, x0+1, heads[i], words.Shelf(k, gameOf(byKind[k])), f.tone(plain, at))
	}
	b := words.Have(c.Tickets)
	say(sh, x0+m-1-len(b), heads[0], b, f.tone(plain, at))
	for i, s := range slots {
		label, yours, _ := f.state(s.p)
		if i == f.prizeSel {
			bg := plain
			if e := f.t - f.prizeAt; e < prizeCool {
				bg = f.mixV(bright, plain, e/prizeCool)
			}
			plateAt(sh, s.x-1, s.y, s.w, s.p.shown(), f.tone(bg, at))
			plateAt(sh, s.x-1, s.y+1, s.w, label, f.tone(bg, at))
			continue
		}
		col := dim
		if yours {
			col = plain
		}
		say(sh, s.x, s.y, s.p.shown(), f.tone(col, at))
		say(sh, s.x, s.y+1, label, f.tone(col, at))
	}
	f.show(fb, sh, l.top, l.bot, slots[f.prizeSel].y, 0)
	f.prizeStrip(fb, l.strip, x0, m, slots[f.prizeSel].p)
	pairs := [][2]string{kAll, kTab, kHelp, kQuit}
	if f.field != nil {
		pairs = kBack
	}
	drawKeys(fb, 1, l.foot, pairs)
}

// gameOf is the game a shelf's prizes are for, if the arcade says.
func gameOf(ps []prize) string {
	for _, p := range ps {
		if p.game != "" {
			return p.game
		}
	}
	return ""
}

// prizeStrip is what the faced prize costs, or the question, or what came of an action: three
// rows at most, each sentence wrapped to the measure.
func (f *Floor) prizeStrip(fb *engine.FrameBuffer, y, x0, m int, p prize) {
	var keyed string // the key's word, on the first row if the row has room for it, else the last

	have := f.counter.v.Tickets
	type line struct {
		s   string
		col engine.Color
	}
	var ls []line
	add := func(s string, col engine.Color) {
		for _, w := range wrap(s, m-2) {
			ls = append(ls, line{w, col})
		}
	}
	switch _, yours, inUse := f.state(p); {
	case f.fieldFor == "yes":
		add(words.Costs(f.yes.kind, f.yes.name, f.yes.price, have), plain)
		ls = ls[:min(len(ls), 2)]
		x := say(fb, x0+1, y+len(ls), words.Ask, plain)
		f.field.Draw(fb, x+1, y+len(ls), 8)
	case f.noted() != "":
		add(f.noted(), plain)
	case inUse:
	case yours:
		keyed = "use"
	case p.price > have:
		add(words.Dear(p.kind, p.name, p.price, have), dim)
	default:
		add(words.Costs(p.kind, p.name, p.price, have), plain)
		add(words.Traded, dim)
		keyed = "redeem"
	}
	for i, l := range ls[:min(len(ls), 3)] {
		say(fb, x0+1, y+i, l.s, l.col)
	}
	if keyed != "" {
		kx, ky := x0+m-1-len(chipWord)-1-len(keyed), y
		if len(ls) > 0 && x0+1+engine.TextWidth(ls[0].s)+2 > kx {
			ky = y + 2
		}
		f.chipAt(fb, kx, ky, keyed)
	}
}

// keyPrizes is the counter's keys: walk the shelves, use a prize of yours, ask for a yes.
func (f *Floor) keyPrizes(k engine.Key, press bool) {
	if !f.counter.ok {
		return
	}
	x0, m := f.measure(78)
	slots, _, _ := prizeSlots(f.counter.v, x0, m)
	if len(slots) == 0 {
		return
	}
	f.prizeSel = min(f.prizeSel, len(slots)-1) // an answer this frame may have shortened the shelves
	cur := slots[f.prizeSel]
	to := f.prizeSel
	switch k {
	case engine.KeyLeft, 'h':
		if to > 0 && slots[to-1].p.kind == cur.p.kind {
			to--
		}
	case engine.KeyRight, 'l':
		if to+1 < len(slots) && slots[to+1].p.kind == cur.p.kind {
			to++
		}
	case engine.KeyUp, 'k', engine.KeyDown, 'j':
		want := cur.row - 1
		if k == engine.KeyDown || k == 'j' {
			want = cur.row + 1
		}
		best := math.MaxInt
		for i, s := range slots {
			if d := max(s.x-cur.x, cur.x-s.x); s.row == want && d < best {
				to, best = i, d
			}
		}
	case engine.KeyEnter:
		if !press || f.busy {
			return
		}
		switch _, yours, inUse := f.state(cur.p); {
		case inUse:
		case yours:
			f.use(f.seat, cur.p.kind, cur.p.name, "")
		case cur.p.price <= f.counter.v.Tickets:
			f.yes = cur.p
			f.focus("yes", "")
		}
		return
	}
	if to != f.prizeSel {
		f.prizeSel, f.strip = to, ""
		f.cue("step")
	}
}

// use has the player use a prize, saying so in tty1 use's words, or after a redeem what it came
// to and what is left.
func (f *Floor) use(seat int, kind, name, redeemed string) {
	f.busy = true
	f.askArcade(func(ctx context.Context) func() {
		err := f.tty1.Use(ctx, seat, kind, name)
		return func() {
			f.busy = false
			f.counter.stale, f.profile.stale = true, true
			f.askProfile() // the header's handle carries the mark in use
			switch {
			case err == nil && redeemed != "":
				f.tell(redeemed)
			case err == nil:
				f.tell(words.Using(kind, name))
				f.cue("step")
			case redeemed != "":
				// It is theirs whatever putting it in use came to, which shows on the shelf; a
				// session that ended makes a guest's floor, whose note says both.
				if !f.changeAnswered(err) {
					f.said = redeemed + " " + f.said
					return
				}
				f.tell(redeemed)
			case !f.changeAnswered(err):
			case arcade.Kind(err) == "not-yours":
				f.tell(words.NotYours(kind, name))
			case arcade.Kind(err) == "no-prize":
				f.tell(words.NoPrize(kind, name))
			default:
				f.tell(failed(err, words.WhetherUsed(kind)))
			}
		}
	})
}

// redeem spends on the typed yes, at the price the player saw: the prize is theirs and in use.
func (f *Floor) redeem(p prize) {
	f.busy = true
	seat := f.seat
	f.askArcade(func(ctx context.Context) func() {
		left, err := f.tty1.Redeem(ctx, seat, p.kind, p.name, p.price)
		return func() {
			f.busy = false
			f.counter.stale = true
			switch {
			case err == nil:
				f.prizeAt = f.t
				f.cue("land")
				f.counter.v.Tickets = left
				redeemed := words.Redeemed(p.kind, p.name, left)
				f.tell(redeemed) // said now, whatever putting it in use comes to
				f.use(seat, p.kind, p.name, redeemed)
			case !f.changeAnswered(err):
				if errors.Is(err, ErrSeat) {
					f.said = strings.TrimSpace(words.NotRedeemed + " " + f.said)
				}
			case arcade.Kind(err) == "yours":
				f.tell(words.Owned(p.kind, p.name))
			case arcade.Kind(err) == "no-prize":
				f.tell(words.NoPrize(p.kind, p.name))
			case arcade.Kind(err) == "short":
				f.tell(words.Short(p.kind, p.name, p.price))
			case arcade.Kind(err) == "price":
				f.tell(words.Repriced(p.kind, p.name))
			default:
				f.tell(failed(err, words.WhetherSpent))
			}
		}
	})
}

// youRows are the rows of You: for a guest the card itself first, which is the sign-in, then
// the rows under the card. The intro's and the sound's are everyone's, since they live on this
// machine.
func (f *Floor) youRows() []string {
	switch {
	case !f.signedIn:
		return []string{"signin", "intro", "sound"}
	case f.offline(f.profile.failed, f.profile.ok):
		return []string{"intro", "sound", "signout"}
	}
	return []string{"plan", "intro", "sound", "signout"}
}

// youOrder is every row You can have, in its order.
var youOrder = []string{"signin", "plan", "intro", "sound", "signout"}

// youOn is the row of rows the player is on, and keeps it: by name, so that a row an answer brings
// or takes moves nobody. On a row that went it is the nearest, the one before on a tie; never Sign
// out from another, since Sound, just before it, is always there. None is the first.
func (f *Floor) youOn(rows []string) string {
	at := slices.Index(youOrder, f.youRow)
	for d := 0; at >= 0 && d < len(youOrder); d++ {
		for _, i := range []int{at - d, at + d} {
			if i >= 0 && i < len(youOrder) && slices.Contains(rows, youOrder[i]) {
				f.youRow = youOrder[i]
				return f.youRow
			}
		}
	}
	f.youRow = rows[0]
	return f.youRow
}

var rowLabels = map[string]string{"plan": "Plan", "intro": "Intro", "sound": "Sound", "signout": "Sign out"}

// soundWords are the Sound row's choices, in its order: off is the second.
var soundWords = []string{"on", "off"}

// introSaid is what each of the intro's settings does, as the strip says it under its row; full's
// is in two literals, the two lines the row was written in, each inside 78 columns.
var introSaid = map[string]string{
	"full":  "The sign rises and the floor comes up out of the dark, once a" + " day. After that, the short one.",
	"still": "The title holds still and the floor comes in whole steps.",
	"short": "The title is there at once, and the floor soon after.",
	"off":   "No title. The floor is there at once.",
}

// introSet is the intro's setting kept in floor.json as the floor opened, or as You set it since:
// full where none is.
func (f *Floor) introSet() string {
	if introSaid[f.setting] != "" {
		return f.setting
	}
	return "full"
}

// profileLines are the player's card as tty1 profile prints it, a pair to a row: left and right,
// the plan broken into lines of w columns.
func (f *Floor) profileLines(w int) [][2]string {
	p := f.profile.v
	right := ""
	if p.Tickets != nil {
		right = words.Balance(*p.Tickets)
	}
	lines := [][2]string{{words.Marked(p.Handle, p.Mark), right}, {string(p.Title), words.Since(p.Since)}}
	if len(p.Games) == 0 {
		lines = append(lines, [2]string{words.NoMatches, ""})
	}
	for _, g := range p.Games {
		lines = append(lines, [2]string{words.Plays(g.Game, g.Matches, g.Won), ""})
	}
	if p.Plan != "" {
		for _, s := range wrap(words.Plan(p.Plan), w) {
			lines = append(lines, [2]string{s, ""})
		}
	}
	return lines
}

// drawYou is the player's card as tty1 profile prints it, then Plan and Sign out; for a guest,
// the sign-in in its place.
func (f *Floor) drawYou(fb *engine.FrameBuffer) {
	l := f.pageLay(true)
	x0, m := f.measure(78)
	rows := f.youRows()
	on := f.youOn(rows)
	var lines [][2]string
	switch {
	case !f.signedIn && f.refused != "":
		lines = [][2]string{{signInHead, ""}, {"", ""}}
		for _, s := range wrap(f.refused, m-4) {
			lines = append(lines, [2]string{s, ""})
		}
	case !f.signedIn:
		lines = f.signInLines(m - 4)
	case f.offline(f.profile.failed, f.profile.ok):
		lines = [][2]string{{offlineLine, ""}}
	case !f.profile.ok:
		lines = [][2]string{{"", ""}} // on its way, and warms in when it comes
	default:
		lines = f.profileLines(m - 4)
	}
	cardH := len(lines) + 2
	under := slices.DeleteFunc(slices.Clone(rows), func(r string) bool { return r == "signin" })
	sh := f.sheet(cardH + 1 + 2*len(under))
	border := plain
	if f.signedIn && !f.profile.ok || !f.signedIn && on != "signin" {
		border = dim
	}
	f.drawBox(sh, rect{x0, 0, m, cardH}, border)
	at := f.warm(f.profile.at)
	for i, ln := range lines {
		y := 1 + i
		switch {
		case !f.signedIn:
			f.signInLine(sh, x0+2, y, m-4, ln[0])
		case !f.profile.ok:
			say(sh, x0+2, y, ln[0], dim)
		default:
			col := plain
			if i == 0 {
				col = bright
			}
			say(sh, x0+2, y, ln[0], f.tone(col, at))
			say(sh, x0+m-2-engine.TextWidth(ln[1]), y, ln[1], f.tone(dim, at))
		}
	}
	focus := 0
	for i, r := range under {
		y := cardH + 1 + 2*i
		label := rowLabels[r]
		if r == on {
			plateAt(sh, x0+1, y, len(label)+2, label, plain)
			focus = y
		} else {
			say(sh, x0+2, y, label, dim)
		}
		if r == "plan" {
			if f.fieldFor == "plan" {
				f.field.Draw(sh, x0+13, y, m-15)
			} else if f.profile.ok {
				plan := f.profile.v.Plan
				if engine.TextWidth(plan) > m-15 {
					plan, _ = cut(plan, m-16)
					plan += "…" // the card above holds it whole
				}
				say(sh, x0+13, y, plan, f.tone(plain, at))
			}
		}
		if r == "intro" {
			choices(sh, x0+13, y, introWords, slices.Index(introWords, f.introSet()))
		}
		if r == "sound" {
			chosen := 0
			if f.mute {
				chosen = 1
			}
			choices(sh, x0+13, y, soundWords, chosen)
		}
	}
	if f.field != nil && f.fieldFor != "plan" {
		focus = 0
	}
	f.show(fb, sh, l.top, l.bot, focus, 0)
	switch s := f.noted(); {
	case s != "":
		for i, line := range wrap(s, m-4) {
			if i < 3 {
				say(fb, x0+2, l.strip+i, line, plain)
			}
		}
	case on == "plan" && f.field == nil:
		say(fb, x0+2, l.strip, planLine, dim)
	case on == "intro":
		for i, line := range wrap(introSaid[f.introSet()], m-4) {
			if i < 3 {
				say(fb, x0+2, l.strip+i, line, dim)
			}
		}
	case on == "sound" && f.mute:
		say(fb, x0+2, l.strip, soundOff, dim)
	case on == "sound":
		say(fb, x0+2, l.strip, soundOn, dim)
	}
	pairs := [][2]string{kWalk, kTab, kHelp, kQuit}
	switch {
	case on == "intro" || on == "sound":
		pairs = [][2]string{kWalk, kChange, kTab, kHelp, kQuit}
	case !f.signedIn && f.refused == "":
		pairs = [][2]string{kSignIn, kWalk, kTab, kHelp, kQuit}
	}
	if f.field != nil {
		pairs = kBack
	}
	drawKeys(fb, 1, l.foot, pairs)
}

// signInLines are the sign-in's steps so far: email, then the code, then a handle the first time.
func (f *Floor) signInLines(w int) [][2]string {
	ls := [][2]string{{signInHead, ""}, {"", ""}}
	if f.elsewhere != "" {
		for _, s := range wrap(words.SigningAt(f.elsewhere), w) {
			ls = append(ls, [2]string{s, ""})
		}
	}
	ls = append(ls, [2]string{"email", ""})
	if f.signStep >= 1 {
		ls = append(ls, [2]string{words.CodeSent, ""}, [2]string{"code", ""})
	}
	if f.signStep >= 2 {
		ls = append(ls, [2]string{words.PickHandle, ""}, [2]string{words.HandleRule, ""}, [2]string{"handle", ""})
	}
	return ls
}

// signInLine is one line of the sign-in: a sentence, or a field with its label.
func (f *Floor) signInLine(fb *engine.FrameBuffer, x, y, w int, what string) {
	field := func(label, which, done string) {
		x := say(fb, x, y, label, dim)
		if f.fieldFor == which {
			f.field.Draw(fb, x+1, y, w-len(label)-1)
		} else {
			say(fb, x+1, y, done, plain)
		}
	}
	switch what {
	case "email":
		field(words.Email, "email", f.email)
	case "code":
		x := say(fb, x, y, words.Code+" ", dim)
		code := f.code
		if f.fieldFor == "code" {
			code = f.field.Text
		}
		for i := range 6 {
			c := " "
			switch {
			case i < len(code):
				c = code[i : i+1]
			case i == len(code) && f.fieldFor == "code":
				c = "_"
			}
			say(fb, x+1+2*i, y, c, bright)
		}
	case "handle":
		field(words.Handle, "handle", "")
	default:
		say(fb, x, y, what, plain)
	}
}

// keyYou is You's keys: walk the rows, edit the plan, sign out, or for a guest sign in.
func (f *Floor) keyYou(k engine.Key, press bool) {
	rows := f.youRows()
	on := f.youOn(rows) // an answer this frame may have brought or taken a row
	i := slices.Index(rows, on)
	switch k {
	case engine.KeyUp, 'k':
		if i > 0 {
			f.youRow, f.strip = rows[i-1], ""
			f.cue("step")
		}
	case engine.KeyDown, 'j':
		if i < len(rows)-1 {
			f.youRow, f.strip = rows[i+1], ""
			f.cue("step")
		}
	case engine.KeyLeft, 'h', engine.KeyRight, 'l':
		if !press {
			return
		}
		d := 1
		if k == engine.KeyLeft || k == 'h' {
			d = -1
		}
		switch on {
		case "intro":
			if i := slices.Index(introWords, f.introSet()) + d; i >= 0 && i < len(introWords) {
				f.setting = introWords[i]
				// The title and the reveal are over: what the setting changes now is the cards, as
				// it is here whether or not floor.json could keep it.
				f.form = opening(f.word, choose(f.dir, f.setting), day(f.now()), f.version, f.colours == None, f.slow)
				f.cue("step")
			}
		case "sound":
			if off := d > 0; off != f.mute {
				f.toggleSound() // as M does
			}
		}
	case engine.KeyEnter:
		if !press || f.busy || on == "intro" || on == "sound" {
			return
		}
		if !f.signedIn {
			if f.reseat(); f.signedIn {
				return // signed in from another terminal since: the rows were a guest's
			}
		}
		switch {
		case !f.signedIn && f.refused != "":
			f.said = f.refused
		case !f.signedIn && f.signStep == 0:
			f.signFrom = pgYou
			f.focus("email", f.email)
		case !f.signedIn:
			f.signFrom = pgYou
			f.focus(signSteps[f.signStep], "")
		case on == "plan" && f.profile.ok:
			f.focus("plan", f.profile.v.Plan)
		case on == "signout":
			f.signOut()
		}
	}
}

// signOut signs the player out as tty1 logout does, and says what it says.
func (f *Floor) signOut() {
	f.busy = true
	seat := f.seat
	f.askArcade(func(ctx context.Context) func() {
		said, err := f.tty1.Logout(ctx, seat)
		return func() {
			f.busy = false
			if !f.changeAnswered(err) {
				return // another session is kept now, and the floor is its player's or a guest's
			}
			if f.sit() || !f.signedIn {
				f.forget()
				f.youRow, f.signStep, f.email, f.code = "", 0, "", ""
			}
			if err != nil {
				said = err.Error()
			}
			f.tell(said)
		}
	})
}

// startSignIn takes a guest to You with the email field ready, and back where they were after.
func (f *Floor) startSignIn() {
	f.signFrom = f.page
	f.setPage(pgYou, false)
	f.signStep, f.code, f.youRow = 0, "", "signin" // the field is on the sign-in row
	f.focus("email", f.email)
}

// focus gives the keyboard to a field: letters type until Enter or Esc.
func (f *Floor) focus(which, text string) {
	tf := &widget.TextField{Text: text, Cursor: utf8.RuneCountInString(text), Style: cell(bright)}
	switch which {
	case "email":
		tf.MaxLength, tf.Accept = 254, func(r rune) bool { return r > ' ' && r < 0x7f }
	case "code":
		tf.MaxLength, tf.Accept = 6, func(r rune) bool { return r >= '0' && r <= '9' }
	case "handle":
		tf.MaxLength, tf.Accept = 16, func(r rune) bool { return r >= 'a' && r <= 'z' || r >= '0' && r <= '9' }
	case "plan":
		tf.MaxLength = 80
	case "yes":
		tf.MaxLength = 8
	}
	f.field, f.fieldFor, f.strip = tf, which, ""
}

// signSteps are the sign-in's fields, a step each.
var signSteps = []string{"email", "code", "handle"}

// focusOnYou is a sign-in's answer giving its field the keyboard, if the player is still on You
// and the sign-in at the step that draws it: one who left, or started again, has the step moved
// on, and Enter there takes it up.
func (f *Floor) focusOnYou(which, text string) {
	if !f.signedIn && f.page == pgYou && signSteps[f.signStep] == which {
		f.focus(which, text)
	}
}

// leaveField takes the keyboard back from a field; a yes not given redeems nothing.
func (f *Floor) leaveField() {
	if f.fieldFor == "yes" {
		f.tell(words.NotRedeemed)
	}
	f.field, f.fieldFor = nil, ""
}

// updateField is the keyboard while a field has it: Esc leaves, Enter sends, all else types.
func (f *Floor) updateField(in *engine.Input) {
	if in.Started(engine.KeyEscape) {
		f.leaveField()
		return
	}
	if !f.field.Update(in) || f.busy || f.signing {
		return
	}
	text := f.field.Text
	switch which := f.fieldFor; which {
	case "yes":
		f.field, f.fieldFor = nil, ""
		if text != "yes" {
			f.tell(words.NotRedeemed)
			return
		}
		f.redeem(f.yes)
	case "plan":
		f.busy = true
		seat := f.seat
		f.askArcade(func(ctx context.Context) func() {
			err := f.tty1.SetPlan(ctx, seat, text)
			return func() {
				f.busy = false
				switch {
				case err == nil:
					f.field, f.fieldFor = nil, ""
					f.profile.v.Plan, f.profile.stale = strings.TrimSpace(text), true
					if strings.TrimSpace(text) == "" {
						f.tell(words.PlanCleared)
					} else {
						f.tell(words.PlanSet)
					}
				case f.changeAnswered(err):
					f.tell(failed(err, words.WhetherPlan))
				}
			}
		})
	case "email":
		email := strings.TrimSpace(text)
		if email == "" {
			return
		}
		f.signing = true
		f.call(func(ctx context.Context) func() {
			err := f.tty1.Login(ctx, email)
			return func() {
				f.signing = false
				if f.seatTaken(err) {
					return
				}
				if err != nil {
					f.tell(failed(err, words.WhetherMailed))
					return
				}
				f.email, f.signStep = email, 1
				f.focusOnYou("code", "")
			}
		})
	case "code":
		if len(text) != 6 {
			return
		}
		email := f.email
		f.signing = true
		f.call(func(ctx context.Context) func() {
			pick, err := f.tty1.Code(ctx, email, text)
			return func() {
				f.signing = false
				switch {
				case f.seatTaken(err):
				case err == nil && pick:
					f.code, f.signStep = text, 2
					f.focusOnYou("handle", "")
				case err == nil:
					f.welcome()
				case arcade.Kind(err) == "wrong-code" || arcade.Kind(err) == "code":
					f.focusOnYou("code", "")
					f.tell(err.Error())
				default:
					// A code that worked is used up: the sign-in starts again from the email.
					f.signStep, f.code = 0, ""
					f.focusOnYou("email", f.email)
					f.tell(failed(err, words.WhetherCode))
				}
			}
		})
	case "handle":
		handle := strings.TrimSpace(text)
		if !arcade.Handle(handle) {
			f.tell(words.BadHandle)
			return
		}
		f.signing = true
		f.call(func(ctx context.Context) func() {
			err := f.tty1.Create(ctx, handle)
			return func() {
				f.signing = false
				switch {
				case f.seatTaken(err):
				case err == nil:
					f.welcome()
				case arcade.Kind(err) == "taken" || arcade.Kind(err) == "handle":
					f.focusOnYou("handle", "")
					f.tell(err.Error())
				default:
					f.signStep, f.code = 0, ""
					f.focusOnYou("email", f.email)
					f.tell(failed(err, words.WhetherCreated(handle)))
				}
			}
		})
	}
}

// seatTaken is a sign-in refused as a session is kept here now, which it never writes over: the
// floor reads the seat again, and is that player's or says why the session is not used.
func (f *Floor) seatTaken(err error) bool {
	if !errors.Is(err, ErrSeat) {
		return false
	}
	if !f.reseat() && !f.signedIn {
		f.said = cmp.Or(f.refused, endedLine) // or kept though ended, as when it cannot be removed
	}
	return true
}

// welcome is a sign-in done: the floor is the player's, back on the page it started from.
func (f *Floor) welcome() {
	f.field, f.fieldFor = nil, ""
	f.signStep, f.code = 0, ""
	f.sit()
	if !f.signedIn {
		return
	}
	f.forget() // nothing of a guest's floor is the player's
	f.askPlayer()
	f.cue("land")
	if f.page == pgYou && f.signFrom != pgYou {
		f.setPage(f.signFrom, false)
	}
	f.said = words.SignedIn(f.handle)
}

// keyPage is a page's own keys, after the floor's.
func (f *Floor) keyPage(k engine.Key, press bool) {
	switch f.page {
	case pgGames:
		switch {
		case k == engine.KeyEnter && press:
			f.enterPlay()
		case (k == 'f' || k == 'F') && press:
			f.favour()
		default:
			f.walk(k)
		}
	case pgToday:
		switch {
		case k == engine.KeyEnter && press:
			f.enterPlay()
		case k == engine.KeyUp || k == 'k':
			f.step(f.sel - 1)
		case k == engine.KeyDown || k == 'j':
			f.step(f.sel + 1)
		}
	case pgBoards:
		if !f.signedIn || len(f.view()) == 0 {
			return
		}
		switch {
		case k == engine.KeyEnter && press:
			f.enterPlay()
		case f.wall().words && (k == engine.KeyUp || k == 'k'):
			f.moveTo(f.pos(f.view()) - 1)
		case f.wall().words && (k == engine.KeyDown || k == 'j'):
			f.moveTo(f.pos(f.view()) + 1)
		case !f.wall().words:
			f.walk(k)
		}
	case pgCard:
		if f.signedIn {
			f.keyCard(k, press)
		}
	case pgPrizes:
		if f.signedIn {
			f.keyPrizes(k, press)
		}
	case pgYou:
		f.keyYou(k, press)
	}
}

// step moves Today's cursor to tile i, in the Wall's order.
func (f *Floor) step(i int) {
	i = max(0, min(len(f.tiles)-1, i))
	if i != f.sel {
		f.sel, f.moveAt = i, f.t
		f.cue("step")
	}
}

// escape is Esc: a game coming home stops; a field is left; a guest's sign-in started over; then
// Games.
func (f *Floor) escape() {
	switch {
	case f.bringing != "":
		f.stop()
	case f.field != nil:
		f.leaveField() // with the window too small for it, Update sends its Esc here
	case f.page == pgYou && !f.signedIn && f.signStep > 0:
		f.signStep, f.code, f.strip = 0, "", ""
	default:
		f.setPage(pgGames, false)
	}
}

// arrive is a page coming up: nothing while a held Tab runs, then its cells by a grain. The
// picture holds where the Wall is on both pages.
func (f *Floor) arrive(fb *engine.FrameBuffer) {
	if f.colours == None {
		return
	}
	e := f.t - f.pageAt - f.pageDelay
	if e >= pageGrain+pageLen {
		return
	}
	hold := f.wallShown(f.pageFrom) && f.wallShown(f.page)
	m := f.margin()
	for y := m + 1; y < f.h-1-m; y++ {
		for x := range f.w {
			if in, fine := f.inPicture(x, y); fine || in && hold {
				continue // a fine one is drawn as far up as its page is
			}
			if e < 0 {
				fb.Set(x, y, cell(glass))
				continue
			}
			k := f.up(x, y)
			c := fb.At(x, y)
			c.Foreground, c.Background = f.tone(c.Foreground, k), f.tone(c.Background, k)
			fb.Set(x, y, c)
		}
	}
}

// up is how far cell (x, y) of a page coming up has.
func (f *Floor) up(x, y int) float64 {
	return smoothstep((f.t - f.pageAt - f.pageDelay - pageGrain*hash(x, y)) / pageLen)
}

// inPicture says whether a cell is in a picture the Wall drew this frame, and whether in fine
// pixels.
func (f *Floor) inPicture(x, y int) (in, fine bool) {
	for _, t := range f.g.tiles {
		if x >= t.r.x && x < t.r.x+t.r.w && y >= t.r.y && y < t.r.y+t.r.h {
			return true, t.fine
		}
	}
	return false, false
}
