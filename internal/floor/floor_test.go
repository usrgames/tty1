package floor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"glonk.dev/engine"

	"usr.games/tty1/internal/arcade"
	"usr.games/tty1/internal/fetch"
)

// still returns a PNG of w by h, striped so that its half blocks show.
func still(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{uint8(x), uint8(40 * (y % 6)), 90, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// A still is the site's and not trusted: only a PNG of a sane size and weight is decoded, and
// its size is read from its header first.
func TestOnlyAStillOfASaneSizeIsDecoded(t *testing.T) {
	if pic, err := decode(still(t, 132, 68)); err != nil || pic.Width() != 132 || pic.Height() != 68 {
		t.Fatalf("a still of 132 by 68: got %v", err)
	}
	if _, err := decode(still(t, 1320, 672)); err != nil {
		t.Fatalf("a still of the site's 1320 by 672: got %v", err)
	}
	var gifs bytes.Buffer
	gif.Encode(&gifs, image.NewPaletted(image.Rect(0, 0, 8, 8), color.Palette{color.Black}), nil)
	heavy := append(still(t, 8, 8), make([]byte, fetch.MaxPicture)...)
	for what, data := range map[string][]byte{
		"nothing":                     nil,
		"words":                       []byte("<html>not a picture</html>"),
		"a GIF":                       gifs.Bytes(),
		"wider than a still":          still(t, 1321, 8),
		"taller than a still":         still(t, 8, 673),
		"more bytes than a still has": heavy,
		"a PNG cut short":             still(t, 132, 68)[:200],
	} {
		if _, err := decode(data); err == nil {
			t.Errorf("%s: decoded, wanted it refused", what)
		}
	}
}

// What the floor keeps is only ever a nicety: a file it cannot read is an empty one, and a start
// is noted whatever was there.
func TestTheFloorsFileIsEmptyWhenItCannotBeRead(t *testing.T) {
	now := time.Date(2026, 12, 9, 23, 59, 0, 0, time.UTC)
	for what, put := range map[string]func(dir string) error{
		"none": func(string) error { return nil },
		"words": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "floor.json"), []byte("not json"), 0o600)
		},
		"of the wrong shape": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "floor.json"), []byte(`{"lit": 3}`), 0o600)
		},
		"far too long": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "floor.json"), []byte(`{"day": "2026-12-09", "lit": ["putt"]`+strings.Repeat(" ", 64<<10)+"}"), 0o600)
		},
		"a folder in its stead": func(dir string) error { return os.Mkdir(filepath.Join(dir, "floor.json"), 0o755) },
	} {
		dir := t.TempDir()
		if err := put(dir); err != nil {
			t.Fatal(err)
		}
		if s := load(dir); s.Day != "" || s.Lit != nil || s.Shown != nil || s.Pictures != nil {
			t.Errorf("%s: read as %+v, wanted it empty", what, s)
		}
		err := Started(dir, "putt", now)
		if what == "a folder in its stead" {
			if err == nil {
				t.Errorf("%s: wanted an error, which no caller stops for", what)
			}
			continue
		}
		if err != nil || !load(dir).lit(now)["putt"] {
			t.Errorf("%s: wanted putt lit after a start, got %v", what, err)
		}
	}
}

// A game started is lit for the rest of the arcade's day, UTC, and only once in the file.
func TestAStartLightsAGameForTheArcadesDay(t *testing.T) {
	dir := t.TempDir()
	late := time.Date(2026, 12, 9, 23, 59, 0, 0, time.UTC)
	for range 2 {
		if err := Started(dir, "putt", late); err != nil {
			t.Fatal(err)
		}
	}
	Started(dir, "rustwake", late)
	if s := load(dir); strings.Join(s.Lit, " ") != "putt rustwake" || s.Day != "2026-12-09" {
		t.Errorf("wanted putt and rustwake lit on 2026-12-09, got %+v", s)
	}
	// Five to four in the afternoon in Los Angeles is midnight at the arcade.
	if lit := load(dir).lit(late.Add(2 * time.Minute)); len(lit) != 0 {
		t.Errorf("wanted nothing lit the next day, got %v", lit)
	}
	Started(dir, "breakshot", late.Add(2*time.Minute))
	if s := load(dir); strings.Join(s.Lit, " ") != "breakshot" || s.Day != "2026-12-10" {
		t.Errorf("wanted the new day to light breakshot alone, got %+v", s)
	}
}

// The file is written whole beside itself and moved over: nothing is left beside it, and a link
// at its place is replaced, never written through.
func TestTheFloorsFileIsWrittenWhole(t *testing.T) {
	dir := t.TempDir()
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	os.WriteFile(elsewhere, []byte("someone's file"), 0o600)
	if err := os.Symlink(elsewhere, filepath.Join(dir, "floor.json")); err != nil {
		t.Fatal(err)
	}
	if err := Started(dir, "putt", time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(elsewhere); string(got) != "someone's file" {
		t.Errorf("the file a link pointed at became %q", got)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Type()&os.ModeSymlink != 0 {
		t.Errorf("wanted floor.json alone, a file, got %v", entries)
	}
}

// house is tty1 for the floor's tests: rows, pictures and a day of its own, and what it was asked.
type house struct {
	mu       sync.Mutex
	home     []Row
	list     []Row
	listErr  error
	listed   chan struct{} // if set, the list is given once it is closed
	pictures map[string][]byte
	handle   string
	mark     string
	stamps   arcade.Stamps
	noStamps bool // the arcade does not answer for stamps from now; held under mu
	boards   map[string]arcade.Board
	arcade   error // what every arcade call answers, if set
	bring    func(ctx context.Context, game string, progress func(done, of int64)) error
	asked    []string

	profile arcade.Profile // the player's own, but for the handle and the mark
	present int            // how many are in the arcade
	card    *arcade.Card   // nil answers as an arcade from before the card
	counter arcade.Counter
	refuse  map[string]error // what a change answers, by its call's name, if set
	ticket  bool             // a right code finds no account, and a handle is to be picked
	hold    chan struct{}    // if set, the next profile asked is answered once it is closed
	said    []string         // what a token's call says before a game
	token   chan struct{}    // if set, a token's call is answered once it is closed

	seat      int           // counts the handles Player has read, as tty1 counts its sessions
	seen      string        // the handle Player read last
	refused   string        // why a session kept is not used, if one is not
	gate      chan struct{} // if set, every question waits for it to close
	out, most int           // the questions out now, and the most ever out at once
}

// in is a question coming in: it waits on the gate, if set, and counts the questions out.
func (h *house) in(ctx context.Context) func() {
	h.mu.Lock()
	h.out++
	h.most = max(h.most, h.out)
	gate := h.gate
	h.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
		}
	}
	return func() {
		h.mu.Lock()
		h.out--
		h.mu.Unlock()
	}
}

// as is a change under the seat it was confirmed under: noted and answered as change does, or
// with another seat kept by then, noted as not sent.
func (h *house) as(seat int, call string) error {
	h.mu.Lock()
	moved := seat != h.seat
	h.mu.Unlock()
	if moved {
		h.note("unsent " + call)
		return ErrSeat
	}
	if err := h.kept(call); err != nil {
		return err
	}
	return h.change(call)
}

// kept refuses a call, noted as not sent, once the handle Player read last is no longer the one
// kept, as tty1 reads its session file again before every call. A guest sends no token.
func (h *house) kept(call string) error {
	h.mu.Lock()
	moved := h.seen != "" && h.handle != h.seen
	h.mu.Unlock()
	if moved {
		h.note("unsent " + call)
		return ErrSeat
	}
	return nil
}

func (h *house) note(s string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asked = append(h.asked, s)
}

// count returns how many of the calls asked begin with prefix.
func (h *house) count(prefix string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, a := range h.asked {
		if strings.HasPrefix(a, prefix) {
			n++
		}
	}
	return n
}

// times returns how many times call was asked.
func (h *house) times(call string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, a := range h.asked {
		if a == call {
			n++
		}
	}
	return n
}

func (h *house) Home() []Row { return h.home }
func (h *house) Listed(ctx context.Context) ([]Row, error) {
	h.note("list")
	if h.listed != nil {
		select {
		case <-h.listed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return h.list, h.listErr
}
func (h *house) Picture(_ context.Context, game string) ([]byte, error) {
	h.note("picture " + game)
	if p, ok := h.pictures[game]; ok {
		return p, nil
	}
	return nil, fetch.ErrUnreachable
}
func (h *house) Player() Seat {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.handle != h.seen {
		h.seat, h.seen = h.seat+1, h.handle
	}
	return Seat{Handle: h.handle, SignedIn: h.handle != "", N: h.seat, Refused: h.refused}
}
func (h *house) Profile(ctx context.Context) (arcade.Profile, error) {
	if err := h.kept("profile"); err != nil {
		return arcade.Profile{}, err
	}
	h.note("profile")
	defer h.in(ctx)()
	h.mu.Lock()
	p := h.profile
	p.Handle, p.Mark = h.handle, arcade.Symbol(h.mark)
	hold, err := h.hold, h.arcade
	h.hold = nil
	h.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return arcade.Profile{}, ctx.Err()
		}
	}
	return p, err
}
func (h *house) Who(ctx context.Context) ([]arcade.Present, error) {
	if err := h.kept("who"); err != nil {
		return nil, err
	}
	h.note("who")
	defer h.in(ctx)()
	return make([]arcade.Present, h.present), h.arcade
}
func (h *house) Card(ctx context.Context) (arcade.Card, error) {
	if err := h.kept("card"); err != nil {
		return arcade.Card{}, err
	}
	h.note("card")
	defer h.in(ctx)()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.card == nil {
		return arcade.Card{}, arcade.ErrNoCall
	}
	c := *h.card
	c.Boxes = slices.Clone(c.Boxes)
	return c, h.arcade
}
func (h *house) Counter(ctx context.Context) (arcade.Counter, error) {
	if err := h.kept("counter"); err != nil {
		return arcade.Counter{}, err
	}
	h.note("counter")
	defer h.in(ctx)()
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.counter
	c.Prizes, c.Uses, c.Defaults = slices.Clone(c.Prizes), maps.Clone(c.Uses), maps.Clone(c.Defaults)
	return c, h.arcade
}

// change notes a call that changes something, and returns what it is set to answer.
func (h *house) change(call string) error {
	h.note(call)
	h.mu.Lock()
	defer h.mu.Unlock()
	if err, ok := h.refuse[strings.Fields(call)[0]]; ok {
		return err
	}
	return h.arcade
}
func (h *house) SetCardOff(_ context.Context, seat int, off bool) error {
	err := h.as(seat, fmt.Sprint("cardoff ", off))
	if err == nil {
		h.mu.Lock()
		h.card.Off = off
		h.mu.Unlock()
	}
	return err
}
func (h *house) Redeem(_ context.Context, seat int, kind, name string, price int) (int, error) {
	if err := h.as(seat, fmt.Sprintf("redeem %s %s %d", kind, name, price)); err != nil {
		return 0, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.counter.Tickets -= price
	for i, p := range h.counter.Prizes {
		if p.Kind == kind && p.Name == name {
			h.counter.Prizes[i].Yours = true
		}
	}
	return h.counter.Tickets, nil
}
func (h *house) Use(ctx context.Context, seat int, kind, name string) error {
	defer h.in(ctx)()
	err := h.as(seat, "use "+kind+" "+name)
	if err == nil {
		h.mu.Lock()
		h.counter.Uses[kind] = name
		for _, p := range h.counter.Prizes {
			if kind == "mark" && p.Name == name {
				h.mark = string(p.Shows)
			}
		}
		h.mu.Unlock()
	}
	return err
}
func (h *house) SetPlan(_ context.Context, seat int, plan string) error {
	err := h.as(seat, "plan "+plan)
	if err == nil {
		h.mu.Lock()
		h.profile.Plan = strings.TrimSpace(plan)
		h.mu.Unlock()
	}
	return err
}
func (h *house) Login(ctx context.Context, email string) error {
	if err := h.free("login " + email); err != nil {
		return err
	}
	defer h.in(ctx)()
	return h.change("login " + email)
}

// free refuses a sign-in, noted as not sent, over a session kept, used or refused, as tty1 does.
func (h *house) free(call string) error {
	h.mu.Lock()
	taken := h.handle != "" || h.refused != ""
	h.mu.Unlock()
	if taken {
		h.note("unsent " + call)
		return ErrSeat
	}
	return nil
}
func (h *house) Code(ctx context.Context, email, code string) (bool, error) {
	if err := h.free("code " + email + " " + code); err != nil {
		return false, err
	}
	defer h.in(ctx)()
	if err := h.change("code " + email + " " + code); err != nil {
		return false, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ticket {
		return true, nil
	}
	h.handle = "ada"
	return false, nil
}
func (h *house) Create(_ context.Context, handle string) error {
	if err := h.free("create " + handle); err != nil {
		return err
	}
	if err := h.change("create " + handle); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.handle = handle
	return nil
}
func (h *house) Logout(_ context.Context, seat int) (string, error) {
	h.mu.Lock()
	moved := seat != h.seat
	h.mu.Unlock()
	if moved {
		h.note("unsent logout")
		return "", ErrSeat
	}
	if err := h.kept("logout"); err != nil {
		return "", err
	}
	h.note("logout")
	h.mu.Lock()
	defer h.mu.Unlock()
	h.handle = ""
	return "Signed out.", nil
}
func (h *house) Stamps(ctx context.Context) (arcade.Stamps, error) {
	if err := h.kept("stamps"); err != nil {
		return arcade.Stamps{}, err
	}
	h.note("stamps")
	defer h.in(ctx)()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.noStamps {
		return arcade.Stamps{}, arcade.ErrUnreachable
	}
	return h.stamps, h.arcade
}

// stampsOf returns stamps as the arcade gives them for an answer of body.
func stampsOf(t *testing.T, body string) arcade.Stamps {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		io.WriteString(rw, body)
	}))
	defer srv.Close()
	s, err := arcade.Client{Relay: srv.URL}.Stamps(context.Background(), "a token")
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func (h *house) Scores(ctx context.Context, game string) (arcade.Board, error) {
	if err := h.kept("scores"); err != nil {
		return arcade.Board{}, err
	}
	h.note("scores " + game)
	defer h.in(ctx)()
	return h.boards[game], h.arcade
}
func (h *house) Token(ctx context.Context, game string) []string {
	h.note("token " + game)
	h.mu.Lock()
	wait := h.token
	h.mu.Unlock()
	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			h.note("token " + game + " stopped")
			return nil
		}
	}
	return h.said
}
func (h *house) Bring(ctx context.Context, game string, progress func(done, of int64)) error {
	h.note("bring " + game)
	return h.bring(ctx, game, progress)
}

// trip is a floor under test: its keyboard, and a frame of a size it is drawn into.
type trip struct {
	t  *testing.T
	f  *Floor
	kb *engine.Keyboard
	fb *engine.FrameBuffer
}

var day9 = time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC)

func open(t *testing.T, h *house, dir string, w, ht int, c Colours) *trip {
	t.Helper()
	f := New(h, Config{Dir: dir, Now: func() time.Time { return day9 }, Colours: c})
	t.Cleanup(f.Close)
	fb, err := engine.NewFrameBuffer(w, ht)
	if err != nil {
		t.Fatal(err)
	}
	f.Resize(w, ht)
	return &trip{t: t, f: f, kb: engine.NewKeyboard(), fb: fb}
}

// Resize gives the floor and its frame another size, and draws a frame at it.
func (tr *trip) Resize(w, h int) {
	tr.t.Helper()
	fb, err := engine.NewFrameBuffer(w, h)
	if err != nil {
		tr.t.Fatal(err)
	}
	tr.fb = fb
	tr.f.Resize(w, h)
	tr.frame()
}

// frame runs one frame of the floor, with the keys pressed since the last.
func (tr *trip) frame() error {
	err := tr.f.Update(1.0/60, tr.kb.Input())
	tr.kb.EndFrame()
	tr.fb.Clear()
	tr.f.Draw(tr.fb)
	return err
}

// press presses a key for a frame, and lets it go.
func (tr *trip) press(k engine.Key) error {
	tr.kb.Press(k)
	err := tr.frame()
	tr.kb.Release(k)
	return err
}

// until runs frames until the screen shows what ok looks for, and then half a second more, so
// that what moves has come to rest.
func (tr *trip) until(what string, ok func(screen string) bool) string {
	tr.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if err := tr.frame(); err != nil {
			tr.t.Fatalf("waiting for %s: %v", what, err)
		}
		if ok(tr.fb.String()) {
			for range 30 {
				tr.frame()
			}
			return tr.fb.String()
		}
	}
	tr.t.Fatalf("waited 5 s for %s, and the floor showed\n%s", what, tr.fb.String())
	return ""
}

// started runs frames until the floor ends to start a game, for 5 s at most: a game comes home
// off the frames, however long that takes.
func (tr *trip) started() {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if err := tr.frame(); errors.Is(err, engine.ErrQuit) {
			return
		}
	}
}

// listed runs frames until the list has come in, n games long.
func (tr *trip) listed(n int) string {
	tr.t.Helper()
	return tr.until("the list", func(string) bool { return len(tr.f.tiles) == n && !tr.f.noList })
}

func shows(s string) func(string) bool {
	return func(screen string) bool { return strings.Contains(screen, s) }
}

func three() []Row {
	return []Row{
		{Name: "breakshot", Players: "2p net", Blurb: "Eight-ball pool, alone or online.", Version: "v0.15.2", Listed: true, Ready: true},
		{Name: "putt", Players: "1p", Blurb: "Nine holes of minigolf.", Version: "v0.7.0", Listed: true},
		{Name: "rustwake", Players: "2p net", Blurb: "Clear the rogue machines out of a dark plant.", Version: "v0.3.1", Listed: true, Ready: true},
	}
}

// Bringing a game home says what it is doing, in the order it does it: the signature of its
// release first, then the download as it comes. Esc stops it and starts nothing.
func TestAGameComingHomeSaysSoAndEscStopsIt(t *testing.T) {
	asked, carry := make(chan func(done, of int64)), make(chan error)
	h := &house{list: three(), bring: func(ctx context.Context, _ string, progress func(done, of int64)) error {
		asked <- progress
		select {
		case err := <-carry:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	token := make(chan struct{}) // the token too is still on its way at Esc
	h.token = token
	tr := open(t, h, t.TempDir(), 80, 24, True)
	tr.until("the list", shows("putt(6)"))
	tr.press(engine.KeyDown)
	tr.press(engine.KeyEnter)
	progress := <-asked
	// The game's card holds the floor while it comes, and says how Esc stops it after a second.
	tr.until("the check", shows("Checking the studio's signature..."))
	tr.until("Esc", shows("Esc stops."))
	progress(0, 200)
	progress(100, 200)
	tr.until("the download", shows("Bringing putt home...  50%"))
	// Keys that would move or start another are held while it comes.
	tr.press(engine.KeyUp)
	tr.press(engine.KeyEnter)
	if h.count("bring") != 1 {
		t.Errorf("wanted one game coming home, got %v", h.asked)
	}
	tr.press(engine.KeyEscape)
	screen := tr.until("it stopped", func(s string) bool { return !strings.Contains(s, "Bringing") })
	if tr.f.Play() != "" || strings.Contains(screen, "Esc stop") || !strings.Contains(screen, "putt(6)") {
		t.Errorf("wanted the floor again, nothing started and no Esc after a stop, got %q and\n%s", tr.f.Play(), screen)
	}
	tr.until("the token's call stopped", func(string) bool { return h.count("token putt stopped") == 1 })

	// Again, and this time it comes home and starts.
	close(token)
	tr.press(engine.KeyEnter)
	<-asked
	// Its token answered and more than half a second gone, its card still waits for the game.
	for end := time.Now().Add(700 * time.Millisecond); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		tr.frame()
	}
	if tr.f.Play() != "" {
		t.Fatalf("wanted the card to wait for the game to come home, got %q started", tr.f.Play())
	}
	carry <- nil
	tr.started()
	if tr.f.Play() != "putt" {
		t.Errorf("wanted putt started once home, got %q", tr.f.Play())
	}
}

// The keys after Enter in the frame that opened a game's card are not the floor's: they quit
// nothing, change no page and open no second card.
func TestKeysAfterEnterInItsFrameAreNotTheFloors(t *testing.T) {
	for _, after := range []engine.Key{'q', engine.KeyTab, engine.KeyEnter} {
		h := &house{list: three(), token: make(chan struct{})} // the token stays out: the card stays up
		tr := open(t, h, t.TempDir(), 80, 24, True)
		tr.until("the list", shows("breakshot(6)"))
		tr.kb.Press(engine.KeyEnter, after)
		err := tr.frame()
		tr.kb.Release(engine.KeyEnter, after)
		if err != nil || tr.f.phase != phCard || tr.f.page != pgGames {
			t.Errorf("Enter, then %v: wanted the card up on Games, got %v, phase %d, page %d", after, err, tr.f.phase, tr.f.page)
		}
		tr.until("the token asked for", func(string) bool { return h.count("token") > 0 })
		for range 30 {
			tr.frame()
		}
		if n := h.count("token"); n != 1 {
			t.Errorf("Enter, then %v: wanted one card asking for one token, got %v", after, h.asked)
		}
	}
}

// What went wrong bringing a game home is said in the window, until a key.
func TestAGameThatCannotComeHomeSaysWhy(t *testing.T) {
	why := "The newest release of putt does not check out, so nothing of it was touched: the signature is not the studio's."
	h := &house{list: three(), bring: func(context.Context, string, func(int64, int64)) error { return errors.New(why) }}
	tr := open(t, h, t.TempDir(), 80, 24, True)
	tr.until("the list", shows("putt(6)"))
	tr.press(engine.KeyDown)
	tr.press(engine.KeyEnter)
	screen := tr.until("the reason", shows("does not check out"))
	if flat := strings.Join(strings.Fields(screen), " "); !strings.Contains(flat, why) {
		t.Errorf("wanted the whole reason, got\n%s", screen)
	}
	tr.press('j')
	if strings.Contains(tr.fb.String(), "check out") || tr.f.Play() != "" {
		t.Errorf("wanted the reason gone at a key and nothing started, got\n%s", tr.fb.String())
	}
}

// Arrows and h j k l walk the wall in reading order; + and - zoom from 1 to 3 columns.
func TestTheWallIsWalkedAndZoomed(t *testing.T) {
	var rows []Row
	for _, n := range []string{"breakshot", "putt", "rustwake", "putt2", "putt3"} {
		rows = append(rows, Row{Name: n, Listed: true, Ready: true})
	}
	tr := open(t, &house{list: rows}, t.TempDir(), 120, 40, True)
	tr.listed(5)
	at := func() string { return tr.f.tiles[tr.f.sel].Name }
	for _, step := range []struct {
		key  engine.Key
		want string
	}{{'j', "putt"}, {engine.KeyDown, "rustwake"}, {'l', "putt2"}, {engine.KeyLeft, "rustwake"}, {'k', "putt"}, {'h', "breakshot"}, {engine.KeyUp, "breakshot"}} {
		tr.press(step.key)
		if at() != step.want {
			t.Errorf("after %v, wanted %s faced, got %s", step.key, step.want, at())
		}
	}
	for _, step := range []struct {
		key  engine.Key
		cols int
	}{{'-', 2}, {'-', 3}, {'-', 3}, {'+', 2}, {'=', 1}, {'+', 1}} {
		tr.press(step.key)
		if c := tr.f.wall().cols; c != step.cols {
			t.Errorf("after %c, wanted %d columns, got %d", step.key, step.cols, c)
		}
	}
	// Three columns: down from the middle of the first row, then down past the last full one
	// to the end of the short row.
	tr.press('-')
	tr.press('-')
	tr.press('l')
	tr.press('j')
	if at() != "putt3" {
		t.Errorf("wanted putt3 under putt in three columns, got %s", at())
	}
	tr.press('h')
	tr.press('h')
	tr.press('k')
	tr.press('l')
	tr.press('l')
	tr.press('j')
	if at() != "putt3" {
		t.Errorf("wanted the last tile of the short row from above its gap, got %s", at())
	}
}

// A guest's wall carries no scores, and asks the arcade nothing; a player's carries today's best,
// their own and their stamps, and asks about the games it draws, each once.
func TestScoresAreAPlayersAndAskedOfTheGamesDrawn(t *testing.T) {
	guest := &house{list: three()}
	tr := open(t, guest, t.TempDir(), 80, 24, True)
	screen := tr.until("the list", shows("putt(6)"))
	if guest.count("profile")+guest.count("stamps")+guest.count("scores") != 0 || strings.Contains(screen, "best") {
		t.Errorf("a guest's floor asked %v and showed\n%s", guest.asked, screen)
	}
	// At 80 columns a guest's way in takes the day's place; wider, both show.
	if head := strings.Split(screen, "\n")[1]; !strings.HasSuffix(head, "S sign in") || strings.Contains(head, "dec") {
		t.Errorf("wanted the way in at the end of a guest's header, got\n%s", screen)
	}
	tr.Resize(120, 40)
	if head := strings.Split(tr.fb.String(), "\n")[1]; !strings.Contains(head, "wed 9 dec   S sign in") {
		t.Errorf("wanted the arcade's day and the way in in a guest's header at 120, got\n%s", tr.fb.String())
	}

	var rows []Row
	for i := range 9 {
		rows = append(rows, Row{Name: []string{"breakshot", "putt", "rustwake"}[i%3] + strings.Repeat("x", i/3), Listed: true, Ready: true})
	}
	player := &house{list: rows, handle: "ada", mark: "★", boards: map[string]arcade.Board{
		"breakshot": {Day: "2026-12-09", Board: []arcade.Placing{{Rank: 1, Handle: "ana", Score: 12}}, You: &arcade.Placing{Rank: 3, Handle: "ada", Score: 30}},
		"putt":      {Day: "2026-12-09", Board: []arcade.Placing{{Rank: 1, Handle: "ana", Score: 31}}},
	}}
	tr = open(t, player, t.TempDir(), 80, 24, True)
	screen = tr.until("the scores", func(s string) bool { return strings.Contains(s, "best 12") && tr.f.mark != "" })
	// At 80 columns the mark gives way to the six tabs; at 120 it shows.
	for _, want := range []string{"wed 9 dec   ada\n", "yours 30"} {
		if !strings.Contains(screen, want) {
			t.Errorf("wanted %q, got\n%s", want, screen)
		}
	}
	tr.Resize(120, 40)
	if !strings.Contains(tr.fb.String(), "wed 9 dec   ada ★\n") {
		t.Errorf("wanted the mark at 120 columns, got\n%s", tr.fb.String())
	}
	tr.Resize(80, 24)
	// At 80 by 24 one column shows the game faced and the next: the rest are not asked about.
	if n := player.count("scores"); n == 0 || n >= len(rows) {
		t.Errorf("wanted the boards of the games drawn alone, got %v", player.asked)
	}
	for range 3 {
		tr.press('j')
	}
	tr.until("the walk", shows("putt(6)"))
	for _, name := range []string{"breakshot", "putt", "rustwake"} {
		if n := player.times("scores " + name); n > 1 {
			t.Errorf("%s's board asked %d times", name, n)
		}
	}
	before := player.times("scores breakshot")
	tr.f.Back("breakshot", nil)
	tr.until("the board again", func(string) bool { return player.times("scores breakshot") > before && player.count("stamps") == 2 })
	if player.count("stamps") != 2 || player.count("profile") != 1 {
		t.Errorf("wanted the stamps asked again after a game and the profile once, got %v", player.asked)
	}
}

// At midnight UTC, with the floor open, what was lit goes out and today's boards and stamps are
// asked again, the old day's put away meanwhile.
func TestTheArcadesDayTurnsOverOnAnOpenFloor(t *testing.T) {
	dir := t.TempDir()
	Started(dir, "breakshot", day9)
	now := day9
	h := &house{list: three(), handle: "ada", boards: map[string]arcade.Board{
		"breakshot": {Day: "2026-12-09", Board: []arcade.Placing{{Rank: 1, Handle: "ana", Score: 12}}},
	}, stamps: stampsOf(t, `{"has": {"breakshot": ["played"]}, "yours": [{"game": "breakshot", "stamp": "played"}]}`), listed: make(chan struct{})}
	f := New(h, Config{Dir: dir, Now: func() time.Time { return now }, Colours: True})
	t.Cleanup(f.Close)
	fb, _ := engine.NewFrameBuffer(80, 24)
	f.Resize(80, 24)
	tr := &trip{t: t, f: f, kb: engine.NewKeyboard(), fb: fb}
	// The stamps come before the list: a game's tile shows them when it comes.
	tr.until("the stamps", func(string) bool { return h.times("stamps") == 1 })
	close(h.listed)
	tr.until("the board and stamps", func(s string) bool { return strings.Contains(s, "best 12") && strings.Contains(s, "●") })
	if !f.lit["breakshot"] {
		t.Fatal("wanted breakshot lit on the day it was started")
	}
	asked, stamps := h.times("scores breakshot"), h.times("stamps")
	h.mu.Lock()
	h.noStamps = true
	h.mu.Unlock()
	now = day9.Add(6 * time.Hour)
	tr.until("the new day's board and stamps", func(string) bool {
		return h.times("scores breakshot") > asked && h.times("stamps") > stamps
	})
	if f.lit["breakshot"] {
		t.Error("breakshot still lit on the next day")
	}
	if marks := f.stamps.Marks("breakshot"); marks != "" {
		t.Errorf("wanted the old day's stamps put away, got %q", marks)
	}
}

// The arcade saying the session ended makes the floor a guest's.
func TestAnEndedSessionShowsAGuestsFloor(t *testing.T) {
	h := &house{list: three(), handle: "ada", arcade: &arcade.Error{Kind: "session", Words: "not signed in"}}
	tr := open(t, h, t.TempDir(), 120, 40, True)
	screen := tr.until("the asking", func(string) bool { return h.count("profile") > 0 && h.count("stamps") > 0 })
	if strings.Contains(screen, "ada") || strings.Contains(screen, "did not answer") {
		t.Errorf("wanted a guest's floor and no complaint, got\n%s", screen)
	}
}

// A player who signed out while a game played comes back to a guest's floor.
func TestSigningOutInAGameLeavesAGuestsFloor(t *testing.T) {
	h := &house{list: three(), handle: "ada", mark: "★", boards: map[string]arcade.Board{
		"breakshot": {Day: "2026-12-09", Board: []arcade.Placing{{Rank: 1, Handle: "ana", Score: 12}}},
	}, stamps: stampsOf(t, `{"has": {"breakshot": ["played"]}, "yours": [{"game": "breakshot", "stamp": "played"}]}`)}
	tr := open(t, h, t.TempDir(), 120, 40, True)
	tr.until("the player's floor", func(s string) bool {
		return strings.Contains(s, "best 12") && strings.Contains(s, "ada ★") && strings.Contains(s, "●")
	})
	h.handle = ""
	tr.f.Back("breakshot", nil)
	tr.frame()
	if screen := tr.fb.String(); strings.Contains(screen, "ada") || strings.Contains(screen, "★") || strings.Contains(screen, "best") {
		t.Errorf("wanted a guest's floor after signing out, got\n%s", screen)
	}
	// Signed in again in a later game, as anyone, the boards and stamps are asked again for them,
	// and the last player's stamps are not shown as theirs.
	asked, stamps := h.times("scores breakshot"), h.times("stamps")
	h.mu.Lock()
	h.noStamps = true
	h.mu.Unlock()
	h.handle = "ana"
	tr.f.Back("breakshot", nil)
	screen := tr.until("the boards and stamps again", func(string) bool {
		return h.times("scores breakshot") > asked && h.times("stamps") > stamps
	})
	if strings.Contains(screen, "●") {
		t.Errorf("wanted none of ada's stamps on ana's floor, got\n%s", screen)
	}
}

// Without the network the games home still show and play, and the floor says the arcade did
// not answer.
func TestWithNoNetworkTheGamesHomeStillPlay(t *testing.T) {
	h := &house{home: []Row{{Name: "rustwake", Ready: true}}, listErr: fetch.ErrUnreachable, handle: "ada", arcade: arcade.ErrUnreachable}
	tr := open(t, h, t.TempDir(), 80, 24, True)
	screen := tr.until("the line", shows("The arcade did not answer. The games here still play."))
	if !strings.Contains(screen, "rustwake(6)") {
		t.Errorf("wanted rustwake on the floor, got\n%s", screen)
	}
	tr.press(engine.KeyEnter)
	if tr.started(); tr.f.Play() != "rustwake" {
		t.Errorf("Enter = %q, want rustwake started", tr.f.Play())
	}
}

// A game the list names that this tty1 has never shown is named once; the first time the floor
// opens, every game is new, and none is singled out.
func TestNewOnTheFloorNamesAGameOnce(t *testing.T) {
	dir := t.TempDir()
	h := &house{list: three()[:1]}
	tr := open(t, h, dir, 80, 24, True)
	if screen := tr.until("the list", shows("breakshot(6)")); strings.Contains(screen, "New on the floor") {
		t.Errorf("a first floor singled a game out:\n%s", screen)
	}
	h.list = three()
	tr = open(t, h, dir, 80, 24, True)
	tr.until("putt named", shows("New on the floor: putt."))
	tr.press('j')
	if strings.Contains(tr.fb.String(), "New on the floor") {
		t.Errorf("wanted the line gone at a key, got\n%s", tr.fb.String())
	}
	tr = open(t, h, dir, 80, 24, True)
	if screen := tr.listed(3); strings.Contains(screen, "New on the floor") {
		t.Errorf("putt named twice:\n%s", screen)
	}
}

// A listed game's picture is fetched once and kept, and fetched again only for a new release; a
// game the list does not give is never asked about, and one that is no still is not kept.
func TestPicturesAreFetchedForListedGamesAndKept(t *testing.T) {
	dir := t.TempDir()
	h := &house{
		home:     []Row{{Name: "rustwake", Ready: true}, {Name: "gone", Ready: true}},
		pictures: map[string][]byte{"breakshot": still(t, 132, 68), "putt": []byte("<html>"), "rustwake": still(t, 132, 68)},
	}
	h.list = append(three(), Row{Name: "gone", Ready: true})
	tr := open(t, h, dir, 80, 24, True)
	tr.until("the pictures", func(string) bool { return tr.f.tiles[tr.f.sel].pic != nil && h.count("picture rustwake") == 1 })
	if tr.f.tiles[tr.f.sel].picAt < 0 {
		t.Error("wanted the picture fetched after the first frame to warm in")
	}
	if h.count("picture gone") != 0 {
		t.Errorf("asked for the picture of a game the list does not give: %v", h.asked)
	}
	if _, err := os.Stat(filepath.Join(dir, "pictures", "putt.png")); err == nil {
		t.Error("kept what is no still")
	}

	tr.f.Close()
	h.mu.Lock()
	h.asked = nil
	h.mu.Unlock()
	h.listed = make(chan struct{})
	tr = open(t, h, dir, 80, 24, True)
	// The kept picture is there from the first frame, and stays as the list comes in.
	for range 3 {
		tr.frame()
	}
	close(h.listed)
	for deadline := time.Now().Add(5 * time.Second); len(tr.f.tiles) != 4 && time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if tr.frame(); tr.f.tiles[tr.f.sel].pic == nil || tr.f.tiles[tr.f.sel].picAt != -1 {
			t.Fatalf("wanted rustwake's kept picture up from the first frame, and with %d games it was not", len(tr.f.tiles))
		}
	}
	tr.listed(4)
	if h.count("picture breakshot")+h.count("picture rustwake") != 0 {
		t.Errorf("asked again for pictures kept: %v", h.asked)
	}
	if tr.f.tiles[tr.f.sel].pic == nil {
		t.Error("the kept picture was not shown")
	}

	tr.f.Close()
	h.list[0].Version = "v0.16.0"
	tr = open(t, h, dir, 80, 24, True)
	tr.until("the new release's picture", func(string) bool { return h.count("picture breakshot") == 1 })
}

// Under 60 by 16 the floor asks for a larger window and nothing else; at 60 by 16 the keys and
// what a game coming home says still fit.
func TestASmallWindowAsksToBeLarger(t *testing.T) {
	tr := open(t, &house{list: three()}, t.TempDir(), 59, 16, True)
	screen := tr.until("the line", shows("Make the window larger:"))
	if flat := strings.Join(strings.Fields(screen), " "); flat != tooSmallLine {
		t.Errorf("wanted the line alone, got\n%s", screen)
	}
	if err := tr.press(engine.KeyEnter); err != nil || tr.f.Play() != "" {
		t.Errorf("Enter in a small window started %q", tr.f.Play())
	}

	tr = open(t, &house{list: three()}, t.TempDir(), 60, 16, True)
	tr.until("the list", shows("putt(6)"))
	tr.press('?')
	screen = tr.fb.String()
	for _, k := range keys {
		if !strings.Contains(screen, k[0]) || !strings.Contains(screen, k[1]) {
			t.Errorf("wanted %q in the keys at 60 by 16, got\n%s", k, screen)
		}
	}
	tr.press('x')
	if strings.Contains(tr.fb.String(), "choose a game") {
		t.Errorf("wanted the keys gone at a key, got\n%s", tr.fb.String())
	}
}

// Under NO_COLOR the floor draws in the terminal's own colours, with bold, faint and reverse; in
// 256 colours each voice is the palette colour picked for it.
func TestTheVoicesFollowTheColourMode(t *testing.T) {
	tr := open(t, &house{list: three()}, t.TempDir(), 80, 24, None)
	tr.until("the list", shows("putt(6)"))
	chip := false
	for y := range tr.fb.Height() {
		for x := range tr.fb.Width() {
			c := tr.fb.At(x, y)
			if !c.Foreground.IsDefault() || !c.Background.IsDefault() {
				t.Fatalf("a colour at %d,%d under NO_COLOR: %+v", x, y, c)
			}
			chip = chip || c.Character == 'E' && c.Attrs&engine.Reverse != 0
		}
	}
	if !chip {
		t.Error("wanted the Enter key reversed under NO_COLOR")
	}
	tr = open(t, &house{list: three()}, t.TempDir(), 80, 24, Palette256)
	tr.until("the list", shows("putt(6)"))
	if c := tr.fb.At(1, 1); c.Foreground != pal256[plain] {
		t.Errorf("wanted the sign in the palette's green, got %+v", c)
	}
	if ColoursOf("linux", "1", "truecolor") != None || ColoursOf("linux", "", "24bit") != True || ColoursOf("linux", "", "") != Palette256 ||
		ColoursOf("windows", "", "") != True || ColoursOf("windows", "1", "") != None {
		t.Error("the colour mode is not the environment's")
	}
}

// The floor holds in memory the pictures of the tiles the last frame drew and no others, however
// many games the list gives: one drawn is read again from what is kept, and those kept stay.
func TestOnlyThePicturesDrawnAreHeld(t *testing.T) {
	h := &house{pictures: map[string][]byte{}}
	for i := range 40 {
		name := fmt.Sprintf("game%d", i)
		h.list = append(h.list, Row{Name: name, Version: "v1.0.0", Listed: true})
		h.pictures[name] = still(t, 132, 68)
	}
	dir := t.TempDir()
	tr := open(t, h, dir, 120, 40, True)
	tr.listed(40)
	tr.until("every picture kept", func(string) bool { return h.count("picture") == 40 && len(load(dir).Pictures) == 40 })
	most, seen := 0, map[string]bool{}
	// step presses k and runs frames until the wall has slid, holding the floor to its bound.
	step := func(k engine.Key) {
		tr.kb.Press(k)
		for range 15 {
			drew := slices.Clone(tr.f.drawn)
			tr.f.Update(1.0/60, tr.kb.Input())
			tr.kb.EndFrame()
			tr.kb.Release(k)
			held := 0
			for i, g := range tr.f.tiles {
				if g.pic == nil {
					continue
				}
				held++
				seen[g.Name] = true
				if !slices.Contains(drew, i) {
					t.Fatalf("%s's picture is held, and the last frame drew %v", g.Name, drew)
				}
			}
			most = max(most, held)
			tr.fb.Clear()
			tr.f.Draw(tr.fb)
			time.Sleep(time.Millisecond) // for the reads off the frames
		}
	}
	for range 39 {
		step(engine.KeyDown)
	}
	for range 39 {
		step(engine.KeyUp)
	}
	if len(seen) != 40 || most > 3 {
		t.Errorf("wanted every picture shown and no more than 3 held at once, got %d shown and %d held", len(seen), most)
	}
	if h.count("picture") != 40 {
		t.Errorf("wanted each picture fetched once, kept and read again, got %d fetches", h.count("picture"))
	}

	tr.until("game0's picture again", func(string) bool { return tr.f.tiles[0].pic != nil })

	// Pictures are not drawn in words, and none is held there.
	tr.f.Resize(79, 24)
	for range 5 {
		tr.frame()
	}
	for _, g := range tr.f.tiles {
		if g.pic != nil {
			t.Errorf("%s's picture is held in words", g.Name)
		}
	}

	// A floor that opens on all of them home reads before its first frame only those it draws.
	tr.f.Close()
	h.home, h.listed = h.list, make(chan struct{})
	tr = open(t, h, dir, 120, 40, True)
	tr.frame()
	held := 0
	for i, g := range tr.f.tiles {
		if g.pic != nil {
			held++
			if !slices.Contains(tr.f.drawn, i) {
				t.Errorf("%s's picture was read for the first frame, which did not draw it", g.Name)
			}
		}
	}
	if held == 0 || tr.f.tiles[tr.f.sel].pic == nil {
		t.Errorf("wanted the first frame to open on its pictures, got %d", held)
	}
}

// What went wrong keeps the lines tty1 broke it into, though it would fit on one.
func TestWhatGoesWrongKeepsItsLines(t *testing.T) {
	tr := open(t, &house{list: three()}, t.TempDir(), 120, 40, True)
	tr.listed(3)
	tr.f.Back("putt", errors.New("putt could not be started.\nIt said why."))
	screen := tr.until("the line", shows("It said why."))
	lines := strings.Split(screen, "\n")
	if !slices.ContainsFunc(lines, func(l string) bool { return strings.TrimSpace(l) == "putt could not be started." }) {
		t.Errorf("wanted the two lines as they were broken, got\n%s", screen)
	}
	if got := wrap("one two\nthree", 5); !slices.Equal(got, []string{"one", "two", "three"}) {
		t.Errorf("wrap at 5: got %q", got)
	}
}

// A picture is kept and read only under a game's name: a name with a way up in it leads nowhere.
func TestAPictureIsKeptOnlyUnderAGamesName(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(pictures(dir), 0o755)
	beside := filepath.Join(dir, "beside.png")
	if err := decodeAndKeep(dir, "../beside", still(t, 8, 8)); err == nil {
		t.Error("kept a picture under ../beside")
	}
	if _, err := os.Stat(beside); err == nil {
		t.Fatal("wrote beside the pictures")
	}
	os.WriteFile(beside, still(t, 8, 8), 0o644)
	if pic, ok := kept(dir, "../beside"); ok || pic != nil {
		t.Error("read a picture from beside the pictures")
	}
	if err := decodeAndKeep(dir, "putt", still(t, 8, 8)); err != nil {
		t.Fatal(err)
	}
	if _, ok := kept(dir, "putt"); !ok {
		t.Error("putt's picture was not read back")
	}
}
