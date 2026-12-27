package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"glonk.dev/engine"

	"usr.games/tty1/internal/arcade"
	"usr.games/tty1/internal/floor"
	"usr.games/tty1/internal/shelf"
	"usr.games/tty1/internal/words"
)

var update = flag.Bool("update", false, "write the floor's frames in testdata anew")

// stillOf returns a PNG of the site's stills' shape, striped so that its half blocks show, and
// different for each game.
func stillOf(t *testing.T, game string) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 132, 68))
	for y := range 68 {
		for x := range 132 {
			img.Set(x, y, color.RGBA{uint8(x * len(game)), uint8(40 * (y % 6)), uint8(20 * (x % 7)), 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// onTheFloor makes the site list three games, each with its still, and brings rustwake home.
func onTheFloor(t *testing.T, w *world) {
	t.Helper()
	w.files["/etc/games.json"] = []byte(`{"schema": 1, "games": [
		{"name": "breakshot", "players": "2p net", "blurb": "Eight-ball pool, alone or online.", "version": "v0.15.2"},
		{"name": "putt", "players": "1p", "blurb": "Nine holes of minigolf.", "version": "v0.7.0"},
		{"name": "rustwake", "players": "2p net", "blurb": "Clear the rogue machines out of a dark plant.", "version": "v0.3.1"}]}`)
	for _, name := range []string{"breakshot", "putt", "rustwake"} {
		w.files["/media/"+name+"/"+name+".png"] = stillOf(t, name)
	}
	w.publish("putt", "v0.7.0", rel{})
	w.publish("rustwake", "v0.3.1", rel{})
	if status, out, errs := w.run("install", "rustwake"); status != 0 {
		t.Fatalf("install rustwake = %d %s%s", status, out, errs)
	}
}

// walk is the floor on a world's tty1, driven a frame at a time by a keyboard.
type walk struct {
	t  *testing.T
	f  *floor.Floor
	kb *engine.Keyboard
	fb *engine.FrameBuffer
}

var noon = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

// floor is the floor as tty1 opens it at the arcade's own relay, which the fake's address stands
// in for: a sign-in names no other.
func (w *world) floor(cols, rows int) *walk {
	w.t.Helper()
	w.app.Now = func() time.Time { return noon }
	c := w.app.floorConfig(floor.True)
	c.Elsewhere = ""
	return w.floorWith(cols, rows, c)
}

func (w *world) floorWith(cols, rows int, c floor.Config) *walk {
	w.t.Helper()
	f := floor.New(&asked{a: w.app}, c)
	w.t.Cleanup(f.Close)
	fb, err := engine.NewFrameBuffer(cols, rows)
	if err != nil {
		w.t.Fatal(err)
	}
	f.Resize(cols, rows)
	return &walk{t: w.t, f: f, kb: engine.NewKeyboard(), fb: fb}
}

func (wk *walk) frame() error {
	err := wk.f.Update(1.0/60, wk.kb.Input())
	wk.kb.EndFrame()
	wk.fb.Clear()
	wk.f.Draw(wk.fb)
	return err
}

func (wk *walk) press(k engine.Key) error {
	wk.kb.Press(k)
	err := wk.frame()
	wk.kb.Release(k)
	return err
}

// until runs frames until ok, then half a second more for what moves to come to rest.
func (wk *walk) until(what string, ok func(screen string) bool) string {
	wk.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if err := wk.frame(); err != nil && !errors.Is(err, engine.ErrQuit) {
			wk.t.Fatalf("waiting for %s: %v", what, err)
		}
		if ok(wk.fb.String()) {
			for range 30 {
				wk.frame()
			}
			return wk.fb.String()
		}
	}
	wk.t.Fatalf("waited 10 s for %s, and the floor showed\n%s", what, wk.fb.String())
	return ""
}

// listed runs frames until the floor has the site's list of n games: the first floor notes them
// all as shown.
func (wk *walk) listed(w *world, n int) string {
	wk.t.Helper()
	return wk.until("the list", func(string) bool {
		var s struct{ Shown []string }
		data, _ := os.ReadFile(filepath.Join(w.app.Shelf.Dir(), "floor.json"))
		return json.Unmarshal(data, &s) == nil && len(s.Shown) == n
	})
}

// The floor as a signed-in player sees it at 80 by 24, 120 by 40 and 60 by 16, held as text in
// testdata: run with -update to write them anew, and read what changed.
func TestTheFloorAtThreeSizes(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {120, 40}, {60, 16}} {
		w, f := signedInAs(t, "ada")
		onTheFloor(t, w)
		f.mu.Lock()
		f.marks["player@example.com"] = "★"
		f.boards["rustwake"] = map[string]any{"day": "2026-12-09", "board": []any{map[string]any{"rank": 1, "handle": "ana", "score": 12}}, "you": map[string]any{"rank": 3, "handle": "ada", "score": 30}}
		f.stamps = map[string]any{"has": map[string]any{"rustwake": []string{"played", "par", "ace"}}, "yours": []any{map[string]string{"game": "rustwake", "stamp": "played", "day": "2026-12-09"}}}
		f.mu.Unlock()
		wk := w.floor(size[0], size[1])
		wk.listed(w, 3)
		screen := wk.until("the day and every picture", func(s string) bool {
			for _, name := range []string{"breakshot", "putt", "rustwake"} {
				if _, err := os.Stat(filepath.Join(w.app.Shelf.Dir(), "pictures", name+".png")); err != nil {
					return false
				}
			}
			// The mark gives way to the tabs under 120 columns, and the handle under 80.
			me := "ada ★"
			switch {
			case size[0] < 80:
				me = ""
			case size[0] < 120:
				me = "ada\n"
			}
			return strings.Contains(s, "best 12") && strings.Contains(s, "●○○") && strings.Contains(s, me) &&
				(size[0] < 80 || strings.Contains(s, "▀"))
		})
		file := filepath.Join("testdata", fmt.Sprintf("floor-%dx%d.txt", size[0], size[1]))
		if *update {
			os.MkdirAll("testdata", 0o755)
			if err := os.WriteFile(file, []byte(screen+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if screen+"\n" != string(want) {
			t.Errorf("the floor at %dx%d:\n%s\nwant\n%s", size[0], size[1], screen, want)
		}
		// The arcade is asked for the player's mark and stamps once, and each board drawn once.
		scores := f.asked("GET /v2/scores/")
		if len(f.asked("GET /v2/profile/ada")) != 1 || len(f.asked("GET /v2/stamps")) != 1 || len(scores) == 0 || len(scores) != len(slices.Compact(slices.Sorted(slices.Values(scores)))) {
			t.Errorf("at %dx%d the arcade was asked %v", size[0], size[1], f.calls)
		}
	}
}

// Enter starts the game faced as a child of tty1, told it was started from the floor, and the
// floor opens again when it ends, however it ended: a game that could not start says why, as one
// that ended with an error says so, and after one a signal ended, or one that ended with an error,
// tty1 turns off what it left on.
func TestAGameIsPlayedFromTheFloorAndTheFloorComesBack(t *testing.T) {
	w := newWorld(t)
	onTheFloor(t, w)
	w.app.Environ = []string{"TTY1_PLAY=inherited", "TTY1_FLOOR=inherited", "HOME=/home/player"}
	w.app.Now = func() time.Time { return noon }
	type ended struct {
		status int
		err    error
	}
	started, ends := make(chan []string), make(chan ended)
	w.app.Child = func(program string, args, env []string, _ <-chan os.Signal) (int, error) {
		started <- append([]string{program, strings.Join(args, " ")}, env...)
		e := <-ends
		return e.status, e.err
	}
	in, keys, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer keys.Close()
	var screen bytes.Buffer
	status := make(chan int)
	go func() {
		status <- w.app.Floor(context.Background(), engine.Config{Width: 80, Height: 24, Input: in, Output: &screen})
	}()

	keys.WriteString("\r")
	run := <-started
	if run[0] != filepath.Join(w.app.Shelf.Dir(), "games", "rustwake", shelf.File("rustwake")) || run[1] != "rustwake" {
		t.Errorf("wanted rustwake's program started, got %q", run[:2])
	}
	if env := run[2:]; !slices.Equal(env, []string{"HOME=/home/player", "TTY1_FLOOR=1"}) {
		t.Errorf("wanted the game told it came from the floor and nothing inherited, got %q", env)
	}
	ends <- ended{err: errors.New("exec format error")}

	// The floor again, saying why, and lit: started is started.
	floorAgain(keys)
	for _, status := range []int{-1, 2, 0} {
		keys.WriteString("\r")
		<-started
		ends <- ended{status: status}
		floorAgain(keys)
	}
	keys.WriteString("q")
	select {
	case s := <-status:
		if s != 0 {
			t.Errorf("wanted status 0 at Q, got %d: %s", s, w.err.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the floor did not end at Q")
	}
	for _, line := range []string{"rustwake could not be started: exec format error.", "rustwake ended with an error: exit status 2."} {
		if !strings.Contains(screen.String(), line) {
			t.Errorf("wanted %q on the floor", line)
		}
	}
	if n := strings.Count(w.out.String(), leaveAfterWords); n != 2 {
		t.Errorf("wanted the game's modes turned off after the game a signal ended and the one that ended with 2, sent %d times", n)
	}
	var lit struct {
		Day string
		Lit []string
	}
	data, _ := os.ReadFile(filepath.Join(w.app.Shelf.Dir(), "floor.json"))
	if json.Unmarshal(data, &lit) != nil || lit.Day != "2026-12-09" || !slices.Equal(lit.Lit, []string{"rustwake"}) {
		t.Errorf("wanted rustwake lit today, got %s", data)
	}
}

// A SIGTERM or SIGHUP sent to tty1 while a game plays is passed on to the game, and once the
// game has ended tty1 ends as that signal would have ended it, with the floor not opened again.
// Ctrl-C reaches the game from the terminal, and tty1 lets it be.
func TestASignalToTty1IsPassedToTheGame(t *testing.T) {
	if !posix {
		t.Skip("Windows has no signals to send")
	}
	for _, sent := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		w := newWorld(t)
		onTheFloor(t, w)
		w.app.Now = func() time.Time { return noon }
		playing, got := make(chan struct{}), make(chan os.Signal, 1)
		w.app.Child = func(_ string, _, _ []string, signals <-chan os.Signal) (int, error) {
			close(playing)
			got <- <-signals
			return -1, nil
		}
		in, keys, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer keys.Close()
		status := make(chan int)
		go func() {
			status <- w.app.Floor(context.Background(), engine.Config{Width: 80, Height: 24, Input: in, Output: io.Discard})
		}()
		keys.WriteString("\r")
		<-playing
		// Caught here too, so that it is known to have come, and never ends the test.
		interrupted := make(chan os.Signal, 1)
		signal.Notify(interrupted, os.Interrupt)
		raise(syscall.SIGINT)
		<-interrupted
		raise(sent)
		select {
		case s := <-status:
			if s != 128+int(sent) || <-got != sent {
				t.Errorf("%v: wanted it passed on and status %d, got %d", sent, 128+int(sent), s)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%v: tty1 did not end", sent)
		}
		if n := strings.Count(w.out.String(), leave); n != 1 {
			t.Errorf("%v: wanted the game's modes turned off once, sent %d times", sent, n)
		}
		signal.Stop(interrupted)
	}
}

// The list's words reach the floor as words only, as ls prints them.
func TestTheListReachesTheFloorAsWordsOnly(t *testing.T) {
	w := newWorld(t)
	w.files["/etc/games.json"] = []byte(`{"schema": 1, "games": [{"name": "rustwake", "players": "1p\u001b[2J\u009b2J", "blurb": "Clear\u001b[31m the\u0007 plant.\r\nsecond\u2028 line\u202e"}]}`)
	rows, err := (&asked{a: w.app}).Listed(context.Background())
	if err != nil || len(rows) != 1 || rows[0].Players != "1p[2J2J" || rows[0].Blurb != "Clear[31m the plant.second line" {
		t.Errorf("wanted rustwake's words alone, got %+v %v", rows, err)
	}
}

// A game not home is brought home by the install tty1 install is, then started.
func TestAGameNotHomeComesHomeAndStarts(t *testing.T) {
	w := newWorld(t)
	onTheFloor(t, w)
	wk := w.floor(80, 24)
	wk.listed(w, 3)
	// The floor faces rustwake, the game home before the list came; putt is above it.
	wk.press(engine.KeyUp)
	wk.press(engine.KeyEnter)
	wk.until("putt home", func(string) bool { return wk.f.Play() != "" })
	if wk.f.Play() != "putt" {
		t.Errorf("wanted putt started, got %q", wk.f.Play())
	}
	if v, ok := w.app.Shelf.Version("putt"); !ok || v != "v0.7.0" {
		t.Errorf("wanted putt v0.7.0 home, got %q %v", v, ok)
	}
	w.clean()

	// A game with no release says so, and starts nothing.
	wk.f.Back("putt", nil)
	wk.press(engine.KeyUp)
	wk.press(engine.KeyEnter)
	wk.until("the reason", func(s string) bool { return strings.Contains(s, "breakshot has no release yet") })
	if wk.f.Play() != "" {
		t.Errorf("wanted nothing started, got %q", wk.f.Play())
	}
}

// A game older than the list says is brought up to it before it starts.
func TestAGameOlderThanTheListComesUpToItFirst(t *testing.T) {
	w := newWorld(t)
	onTheFloor(t, w)
	w.files["/etc/games.json"] = bytes.Replace(w.files["/etc/games.json"], []byte(`"v0.3.1"`), []byte(`"v0.3.2"`), 1)
	w.publish("rustwake", "v0.3.2", rel{})
	wk := w.floor(80, 24)
	wk.listed(w, 3)
	wk.press(engine.KeyEnter)
	wk.until("rustwake current", func(string) bool { return wk.f.Play() != "" })
	if v, _ := w.app.Shelf.Version("rustwake"); wk.f.Play() != "rustwake" || v != "v0.3.2" {
		t.Errorf("wanted rustwake v0.3.2 started, got %q at %s", wk.f.Play(), v)
	}
}

// A game home that cannot be brought up to the list still starts, as the copy installed: when
// the list is ahead of its release, and when the releases cannot be reached.
func TestAGameThatCannotComeUpToTheListStartsAsItIs(t *testing.T) {
	for _, why := range []string{"the list ahead", "no releases"} {
		w := newWorld(t)
		onTheFloor(t, w)
		w.files["/etc/games.json"] = bytes.Replace(w.files["/etc/games.json"], []byte(`"v0.3.1"`), []byte(`"v0.3.2"`), 1)
		if why == "no releases" {
			w.publish("rustwake", "v0.3.2", rel{})
			w.app.Net.Releases = "http://127.0.0.1:9"
		}
		wk := w.floor(80, 24)
		wk.listed(w, 3)
		wk.press(engine.KeyEnter)
		wk.until("rustwake started", func(string) bool { return wk.f.Play() != "" })
		if v, _ := w.app.Shelf.Version("rustwake"); wk.f.Play() != "rustwake" || v != "v0.3.1" {
			t.Errorf("%s: wanted rustwake v0.3.1 started, got %q at %s", why, wk.f.Play(), v)
		}
		w.clean()
	}
}

// Esc stops a download half done, and nothing of it is left.
func TestEscStopsAGameComingHomeAndLeavesNothing(t *testing.T) {
	// putt is not home; rustwake is, and older than the list, so it is being brought up to it.
	for _, game := range []string{"putt", "rustwake"} {
		w := newWorld(t)
		onTheFloor(t, w)
		w.files["/etc/games.json"] = bytes.Replace(w.files["/etc/games.json"], []byte(`"v0.3.1"`), []byte(`"v0.3.2"`), 1)
		w.publish("rustwake", "v0.3.2", rel{})
		half := make(chan struct{}, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			body, ok := w.files["/usrgames"+r.URL.Path]
			if !ok {
				http.NotFound(rw, r)
				return
			}
			if !strings.HasSuffix(r.URL.Path, ".tar.gz") {
				rw.Write(body)
				return
			}
			rw.Header().Set("Content-Length", fmt.Sprint(len(body)))
			rw.Write(body[:len(body)/2])
			rw.(http.Flusher).Flush()
			half <- struct{}{}
			<-r.Context().Done()
		}))
		t.Cleanup(srv.Close)
		w.app.Net.Releases = srv.URL
		wk := w.floor(80, 24)
		wk.listed(w, 3)
		if game == "putt" {
			wk.press(engine.KeyUp)
		}
		wk.press(engine.KeyEnter)
		<-half
		wk.until("the download", func(s string) bool { return strings.Contains(s, "Bringing "+game+" home...  ") })
		wk.press(engine.KeyEscape)
		screen := wk.until("the stop", func(s string) bool { return !strings.Contains(s, "Bringing") })
		if wk.f.Play() != "" || strings.Contains(screen, game+" home") {
			t.Errorf("%s: wanted nothing started or said after Esc, got %q and\n%s", game, wk.f.Play(), screen)
		}
		if v, _ := w.app.Shelf.Version(game); game == "putt" && v != "" || game == "rustwake" && v != "v0.3.1" {
			t.Errorf("%s: wanted it left as it was, got %q", game, v)
		}
		w.clean()
	}
}

// A download says how much of it has come, from nothing to the whole archive.
func TestADownloadTellsHowMuchHasCome(t *testing.T) {
	w := newWorld(t)
	onTheFloor(t, w)
	var told [][2]int64
	w.app.progress = func(done, of int64) { told = append(told, [2]int64{done, of}) }
	if status, _, errs := w.run("install", "putt"); status != 0 {
		t.Fatal(errs)
	}
	if len(told) < 2 || told[0][0] != 0 || told[len(told)-1][0] != told[0][1] {
		t.Fatalf("wanted progress from 0 to the archive's size, got %v", told)
	}
	for i := 1; i < len(told); i++ {
		if told[i][0] < told[i-1][0] || told[i][1] != told[0][1] {
			t.Errorf("progress went %v", told)
		}
	}
}

// A session the arcade says has ended is forgotten, and the floor is a guest's.
func TestAnEndedSessionIsForgottenOnTheFloor(t *testing.T) {
	w, f := signedInAs(t, "ada")
	onTheFloor(t, w)
	f.mu.Lock()
	clear(f.tokens)
	f.mu.Unlock()
	wk := w.floor(120, 40)
	screen := wk.until("the guest's floor", func(string) bool {
		_, ok := w.session()
		return !ok
	})
	if strings.Contains(screen, "ada") {
		t.Errorf("wanted a guest's header, got\n%s", strings.SplitN(screen, "\n", 3)[1])
	}
}

// With no site, the games home show and the floor says the arcade did not answer.
func TestWithNoSiteTheGamesHomeShow(t *testing.T) {
	w := newWorld(t)
	onTheFloor(t, w)
	w.app.Net.Site = "http://127.0.0.1:9"
	wk := w.floor(80, 24)
	screen := wk.until("the line", func(s string) bool {
		return strings.Contains(s, "The arcade did not answer. The games here still play.")
	})
	if !strings.Contains(screen, "rustwake(6)") || strings.Contains(screen, "putt") {
		t.Errorf("wanted rustwake alone, got\n%s", screen)
	}
}

// A game started by its name is lit on the floor too, and is never told it came from the floor.
func TestAGameStartedByItsNameIsLitAndNotFromTheFloor(t *testing.T) {
	w := newWorld(t)
	onTheFloor(t, w)
	w.publish("putt", "v0.7.1", rel{archive: pack(t, entry{name: "./", kind: '5'}, entry{name: "./putt", body: "#!/bin/sh\necho \"floor=$TTY1_FLOOR\"\n"})})
	w.app.Environ = []string{"TTY1_FLOOR=1"}
	if status, out, errs := w.run("putt"); status != 0 || out != "floor=\n" {
		t.Errorf("tty1 putt = %d %q %q, want the game not told it came from the floor", status, out, errs)
	}
	data, _ := os.ReadFile(filepath.Join(w.app.Shelf.Dir(), "floor.json"))
	if !strings.Contains(string(data), `"lit":["putt"]`) {
		t.Errorf("wanted putt lit, got %s", data)
	}
}

// A list that names one of the studio's own programs makes no tile of it, and nothing of it is
// downloaded even when the floor is asked to bring it home.
func TestTheStudiosOwnProgramsAreNoGamesOnTheFloor(t *testing.T) {
	for _, name := range []string{"tty1", "relay"} {
		w := newWorld(t)
		w.list(name, "putt")
		w.publish(name, "v9.0.0", rel{})
		releases := 0
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			releases++
			http.NotFound(rw, r)
		}))
		t.Cleanup(srv.Close)
		w.app.Net.Releases = srv.URL
		s := &asked{a: w.app}
		rows, err := s.Listed(context.Background())
		if err != nil || len(rows) != 1 || rows[0].Name != "putt" {
			t.Errorf("a list naming %s: wanted putt's tile alone, got %+v %v", name, rows, err)
		}
		if err := s.Bring(context.Background(), name, nil); err == nil || !strings.Contains(err.Error(), "is not a game") {
			t.Errorf("Bring %s: wanted it refused as no game, got %v", name, err)
		}
		if _, ok := w.app.Shelf.Version(name); ok || releases != 0 {
			t.Errorf("Bring %s: wanted nothing asked or brought home, got %d requests", name, releases)
		}
	}
}

// pageDay readies a fake arcade's day for the floor's pages: boards, stamps, a card, a counter, a
// plan and players in, of the three games onTheFloor lists.
func pageDay(f *fakeArcade) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.marks["player@example.com"] = "♠" // the spade, which the counter shows in use
	f.owned["player@example.com"] = map[string]bool{"mark spade": true}
	f.using["player@example.com"] = map[string]string{"mark": "spade"}
	f.plans["player@example.com"] = "Sinks the eight from anywhere"
	f.balance["player@example.com"] = 120
	f.played = []map[string]any{{"game": "breakshot", "matches": 14, "won": 9}}
	f.present = []map[string]string{{"handle": "ana", "game": "breakshot", "where": "lobby"}, {"handle": "ada", "game": "putt", "where": "playing"}}
	f.boards["rustwake"] = map[string]any{"day": "2026-12-09", "board": []any{map[string]any{"rank": 1, "handle": "ana", "score": 12}}, "you": map[string]any{"rank": 3, "handle": "ada", "score": 30}}
	f.boards["breakshot"] = map[string]any{"day": "2026-12-09", "board": []any{map[string]any{"rank": 1, "handle": "ada", "score": 41}, map[string]any{"rank": 2, "handle": "ana", "score": 39}}, "you": map[string]any{"rank": 1, "handle": "ada", "score": 41}}
	f.stamps = map[string]any{"has": map[string]any{"rustwake": []string{"played", "par", "ace"}, "breakshot": []string{"played", "par", "ace"}, "putt": []string{"played"}}, "yours": []any{map[string]string{"game": "rustwake", "stamp": "played", "day": "2026-12-09"}}}
	f.card = map[string]any{"week": "2026-12-07", "until": "2026-12-13", "pays": 0, "boxes": []any{
		box("rustwake", "played", true), box("rustwake", "par", false), box("breakshot", "played", true), box("breakshot", "par", false), box("putt", "played", false)}}
}

// pageShown is what each page shows once its answers are in, signed in and as a guest.
var pageShown = map[string][2]string{
	"today":  {"in the arcade now", "Playing as a guest."},
	"boards": {"ana", "Playing as a guest."},
	"card":   {"par", "Playing as a guest."},
	"prizes": {"You have 120 tickets.", "Playing as a guest."},
	"you":    {"Plan: Sinks", "Email:"}, // Sign out is under the fold at 60 by 16
}

// Every page but Games, as a signed-in player and as a guest sees it, at 80 by 24, 120 by 40 and
// 60 by 16, held as text in testdata: run with -update to write them anew, and read what changed.
func TestEveryPageAtThreeSizes(t *testing.T) {
	pages := []string{"today", "boards", "card", "prizes", "you"}
	got := map[string]*strings.Builder{}
	for _, p := range pages {
		got[p] = &strings.Builder{}
	}
	for _, who := range []string{"ada", "a guest"} {
		for _, size := range [][2]int{{80, 24}, {120, 40}, {60, 16}} {
			var w *world
			var f *fakeArcade
			if who == "ada" {
				w, f = signedInAs(t, "ada")
			} else {
				w, f = signingIn(t)
			}
			onTheFloor(t, w)
			pageDay(f)
			wk := w.floor(size[0], size[1])
			wk.listed(w, 3)
			for i, p := range pages {
				wk.press(engine.Key('2' + i))
				want := pageShown[p][0]
				if who != "ada" {
					want = pageShown[p][1]
				}
				screen := wk.until(p, func(s string) bool {
					// Boards draws pictures beside the boards when there is room for them.
					return strings.Contains(s, want) && (p != "boards" || who != "ada" || size[0] < 80 || strings.Contains(s, "▀"))
				})
				fmt.Fprintf(got[p], "%s at %dx%d\n%s\n\n", who, size[0], size[1], screen)
			}
		}
	}
	for _, p := range pages {
		file := filepath.Join("testdata", "page-"+p+".txt")
		if *update {
			if err := os.WriteFile(file, []byte(got[p].String()), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if got[p].String() != string(want) {
			t.Errorf("%s:\n%s\nwant\n%s", p, got[p], want)
		}
	}
}

// A guest signs in on the floor as tty1 login signs in: the same questions at the relay tty1 is
// pointed at, said so, and the session kept in the same file, mode and shape. Signing out on You
// is tty1 logout's, and the next sign-in of an account asks no handle.
func TestTheFloorSignsInAsLoginDoes(t *testing.T) {
	w, f := signingIn(t)
	onTheFloor(t, w)
	w.app.Now = func() time.Time { return noon }
	wk := w.floorWith(80, 24, w.app.floorConfig(floor.True)) // as TTY1_RELAY points tty1 at the fake
	wk.listed(w, 3)
	wk.press('S')
	if screen := wk.fb.String(); !strings.Contains(screen, words.SigningAt(f.srv.URL)) {
		t.Errorf("wanted the relay named, as tty1 login names it, got\n%s", screen)
	}
	wk.kb.Type("player@example.com\n")
	wk.until("the code", func(s string) bool { return strings.Contains(s, words.CodeSent) })
	wk.kb.Type("123456\n")
	wk.until("the handle", func(s string) bool { return strings.Contains(s, words.PickHandle) })
	wk.kb.Type("ada\n")
	wk.until("signed in", func(s string) bool { return strings.Contains(s, words.SignedIn("ada")) })
	s, ok := w.session()
	if !ok || s.Handle != "ada" || s.Relay != f.srv.URL || f.tokens[s.Token] != "player@example.com" {
		t.Fatalf("the session kept = %+v %v", s, ok)
	}
	data, _ := os.ReadFile(w.app.Shelf.Session())
	if strings.Contains(string(data), "example.com") {
		t.Errorf("the session file holds the email: %s", data)
	}
	if !ownersAlone(t, w.app.Shelf.Session()) {
		t.Error("the session file's mode is not 0600")
	}
	if status, out, _ := w.run("whoami"); status != 0 || out != "ada\n" {
		t.Errorf("whoami = %d %q, want ada", status, out)
	}

	wk.press('6')
	wk.until("the profile", func(s string) bool { return strings.Contains(s, "Sign out") })
	wk.press(engine.KeyDown) // Intro
	wk.press(engine.KeyDown) // Sound
	wk.press(engine.KeyDown) // Sign out
	wk.press(engine.KeyEnter)
	wk.until("signed out", func(s string) bool { return strings.Contains(s, "Signed out.") })
	if _, ok := w.session(); ok || len(f.tokens) != 0 {
		t.Errorf("wanted the session ended here and at the arcade, got %v", f.tokens)
	}
	wk.press('S')
	wk.kb.Type("player@example.com\n")
	wk.until("the code", func(s string) bool { return strings.Contains(s, words.CodeSent) })
	wk.kb.Type("123456\n")
	wk.until("signed in", func(s string) bool { return strings.Contains(s, words.SignedIn("ada")) })
	if s, ok := w.session(); !ok || s.Handle != "ada" {
		t.Errorf("wanted ada signed in again with no handle asked, got %+v", s)
	}
}

// What the floor is told of a call is what tty1 prints: the arcade's refusal as tty1's sentence
// with its kind kept, no answer as it is, and an ended session forgotten here, as every command
// forgets it.
func TestTheFloorIsToldWhatTty1Prints(t *testing.T) {
	w, f := signedInAs(t, "ada")
	s := &asked{a: w.app}
	seat := s.Player()
	if !seat.SignedIn {
		t.Fatal("wanted ada signed in")
	}
	ctx := context.Background()
	err := s.SetPlan(ctx, seat.N, "see www.example.com")
	if want := "A plan is one line of 80 characters at most, plain text, with no links or addresses."; arcade.Kind(err) != "plan" || err.Error() != want {
		t.Errorf("a refusal = %v (%s), want %q", err, arcade.Kind(err), want)
	}
	f.set(func() { f.broken = true })
	if err := s.SetPlan(ctx, seat.N, "breaks"); !errors.Is(err, arcade.ErrNotAnswering) && !errors.Is(err, arcade.ErrUnreachable) {
		t.Errorf("no answer = %v, want it kept as no answer", err)
	}
	f.set(func() { f.broken = false; clear(f.tokens) })
	if err := s.SetPlan(ctx, seat.N, "ended"); arcade.Kind(err) != "session" {
		t.Errorf("an ended session = %v", err)
	}
	if _, ok := w.session(); ok {
		t.Error("wanted the ended session forgotten here")
	}
}

// A yes on the floor that waits for a place goes under the session it was given under, or not at
// all: when a game ends with another player's session kept, nothing is redeemed for either.
func TestAYesWaitingGoesOnlyUnderItsOwnSession(t *testing.T) {
	w, f := signedInAs(t, "ada")
	onTheFloor(t, w)
	f.set(func() { f.balance["player@example.com"] = 120 })
	clock := noon
	w.app.Now = func() time.Time { return noon }
	c := w.app.floorConfig(floor.True)
	c.Elsewhere, c.Now = "", func() time.Time { return clock }
	wk := w.floorWith(120, 40, c)
	wk.listed(w, 3)
	wk.press('5')
	wk.until("the counter", func(s string) bool { return strings.Contains(s, "You have 120 tickets.") })

	// The arcade holds every question from now, and a new day asks four.
	release := make(chan struct{})
	var held atomic.Int32
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	f.set(func() {
		f.around = func(rw http.ResponseWriter, r *http.Request, arcade http.HandlerFunc) {
			if r.Method == http.MethodGet {
				held.Add(1)
				<-release
			}
			arcade(rw, r)
		}
	})
	clock = noon.Add(24 * time.Hour)
	wk.press('1')
	wk.until("four questions held", func(string) bool { return held.Load() == 4 })
	wk.press('5')
	wk.press('l') // the dot
	wk.press(engine.KeyEnter)
	wk.kb.Type("yes\n")
	wk.frame()
	wk.press('1')
	wk.press('l')
	wk.press('l') // rustwake, which is home
	wk.press(engine.KeyEnter)
	wk.until("rustwake's card", func(string) bool { return wk.f.Play() != "" })
	if wk.f.Play() != "rustwake" {
		t.Fatalf("wanted rustwake started while the yes waits, got %q", wk.f.Play())
	}

	// bob signs in elsewhere while the game plays.
	var bob string
	f.set(func() {
		bob = f.secret()
		f.tokens[bob], f.accounts["bob@example.com"], f.balance["bob@example.com"] = "bob@example.com", "bob", 500
		f.around = nil
	})
	if err := arcade.Save(w.app.Shelf.Session(), arcade.Session{Relay: f.srv.URL, Handle: "bob", Token: bob}); err != nil {
		t.Fatal(err)
	}
	wk.f.Back("rustwake", nil)
	close(release)
	wk.until("bob's floor", func(s string) bool { return strings.Contains(strings.Split(s, "\n")[1], "bob") })
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		wk.frame()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if slices.Contains(f.calls, "POST /v2/prizes/mark/dot") || f.balance["bob@example.com"] != 500 || f.owned["bob@example.com"]["mark dot"] {
		t.Errorf("wanted nothing redeemed, got bob at %d tickets, the calls %v", f.balance["bob@example.com"], f.calls)
	}
}

// A session kept here that tty1 does not use, one made at another relay or one others can read,
// is said on the floor in the words every command says it in; S refuses to sign in over it, as
// tty1 login does, and the floor's sign-in never writes over it, even when it is kept while a code
// is on its way.
func TestTheFloorNeverSignsInOverASessionKept(t *testing.T) {
	for c, part := range map[string]string{"another relay": "A session is used only where it was made", "others can read it": "can be read by others on this machine"} {
		if c == "others can read it" && !posix {
			continue // Windows has no such mode
		}
		w, f := signedInAs(t, "ada")
		onTheFloor(t, w)
		path := w.app.Shelf.Session()
		elsewhere := newFakeArcade(t)
		if c == "another relay" {
			w.app.Relay = elsewhere.srv.URL
		} else if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(path)
		f.set(func() { f.calls = nil }) // the sign-in that kept ada's session
		_, _, refused := w.app.signedIn()
		if refused == nil {
			t.Fatalf("%s: wanted the session refused", c)
		}
		saysWhy := func(s string) bool { return strings.Contains(strings.Join(strings.Fields(s), " "), part) }

		wk := w.floor(120, 40)
		wk.listed(w, 3)
		wk.until("the refusal", saysWhy)
		wk.press('4')
		wk.press('S')
		if screen := wk.until("the refusal again", saysWhy); strings.Contains(screen, words.Email) {
			t.Errorf("%s: wanted no sign-in offered, got\n%s", c, screen)
		}
		s := &asked{a: w.app}
		ctx := context.Background()
		for call, err := range map[string]error{
			"login":  s.Login(ctx, "player@example.com"),
			"code":   func() error { _, err := s.Code(ctx, "player@example.com", "123456"); return err }(),
			"create": s.Create(ctx, "bob"),
		} {
			if !errors.Is(err, floor.ErrSeat) {
				t.Errorf("%s: %s = %v, want it not sent", c, call, err)
			}
		}
		if after, _ := os.ReadFile(path); !bytes.Equal(after, before) {
			t.Errorf("%s: the session file changed: %s", c, after)
		}
		for _, a := range []*fakeArcade{f, elsewhere} {
			a.mu.Lock()
			if slices.Contains(a.calls, "POST /v2/login") || slices.Contains(a.calls, "POST /v2/login/code") {
				t.Errorf("%s: wanted no sign-in asked of the arcade, got %v", c, a.calls)
			}
			a.mu.Unlock()
		}
	}

	// A session kept while the code is on its way stays, and the one the code made is ended.
	w, f := signingIn(t)
	s := &asked{a: w.app}
	ctx := context.Background()
	if err := s.Login(ctx, "player@example.com"); err != nil {
		t.Fatal(err)
	}
	f.set(func() { f.accounts["player@example.com"] = "ada" })
	kept := arcade.Session{Relay: f.srv.URL, Handle: "bob", Token: strings.Repeat("b", 43)}
	f.set(func() {
		f.around = func(rw http.ResponseWriter, r *http.Request, arcade http.HandlerFunc) {
			if r.URL.Path == "/v2/login/code" {
				if err := arcadeSave(w, kept); err != nil {
					t.Error(err)
				}
			}
			arcade(rw, r)
		}
	})
	if _, err := s.Code(ctx, "player@example.com", "123456"); !errors.Is(err, floor.ErrSeat) {
		t.Errorf("a code with a session kept meanwhile = %v, want it not kept", err)
	}
	if got, _ := w.session(); got != kept {
		t.Errorf("the session kept = %+v, want bob's", got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.tokens) != 0 {
		t.Errorf("wanted the session the code made ended, got %v", f.tokens)
	}
}

// arcadeSave keeps a session as tty1 login keeps it.
func arcadeSave(w *world, s arcade.Session) error { return arcade.Save(w.app.Shelf.Session(), s) }

// relog has another terminal sign ada out and bob in, under whatever has ada's session open, and
// returns bob's session as it is kept.
func relog(t *testing.T, w *world, f *fakeArcade) arcade.Session {
	t.Helper()
	var bob string
	f.set(func() {
		clear(f.tokens) // ada's tty1 logout
		bob = f.secret()
		f.tokens[bob], f.accounts["bob@example.com"] = "bob@example.com", "bob"
	})
	kept := arcade.Session{Relay: f.srv.URL, Handle: "bob", Token: bob}
	if err := arcadeSave(w, kept); err != nil {
		t.Fatal(err)
	}
	return kept
}

// Once another terminal has signed in as someone else, nothing the floor asks goes under the
// session it read before, and the session kept now stays kept: a change, a reread and a sign-out.
func TestAnotherTerminalsSessionIsNeitherSentUnderNorRemoved(t *testing.T) {
	w, f := signedInAs(t, "ada")
	ada, _ := w.session()
	s := &asked{a: w.app}
	seat := s.Player()
	var mu sync.Mutex
	var sent []string
	f.set(func() {
		f.around = func(rw http.ResponseWriter, r *http.Request, arcade http.HandlerFunc) {
			mu.Lock()
			sent = append(sent, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
			mu.Unlock()
			arcade(rw, r)
		}
	})
	kept := relog(t, w, f)
	ctx := context.Background()
	for _, c := range []struct {
		what string
		call func() error
	}{
		{"a change", func() error { return s.SetPlan(ctx, seat.N, "hello") }},
		{"a reread", func() error { _, err := s.Counter(ctx); return err }},
		{"a sign-out", func() error { _, err := s.Logout(ctx, seat.N); return err }},
	} {
		err := c.call()
		if got, ok := w.session(); !ok || got != kept || err == nil {
			t.Errorf("%s: = %v, and the session kept is %+v, want bob's", c.what, err, got)
			arcadeSave(w, kept)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, call := range sent {
		if strings.HasSuffix(call, "Bearer "+ada.Token) {
			t.Errorf("wanted nothing sent under ada's session, got %s", call)
		}
	}
}

// A session another terminal keeps while a call is on its way stays kept, whatever the call comes
// to: a change the arcade refuses as the session ended, the floor's sign-out and tty1 logout, which
// says what it always says.
func TestASessionKeptDuringACallIsNotRemoved(t *testing.T) {
	for _, c := range []string{"a change", "the floor's sign-out", "tty1 logout"} {
		w, f := signedInAs(t, "ada")
		s := &asked{a: w.app}
		seat := s.Player()
		var kept arcade.Session
		f.set(func() {
			f.around = func(rw http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				if r.Method != http.MethodGet && kept.Token == "" {
					if c == "a change" {
						kept = relog(t, w, f)
					} else {
						kept = arcade.Session{Relay: f.srv.URL, Handle: "bob", Token: strings.Repeat("b", 43)}
						arcadeSave(w, kept)
					}
				}
				next(rw, r)
			}
		})
		ctx := context.Background()
		var said string
		var err error
		switch c {
		case "a change":
			err = s.SetPlan(ctx, seat.N, "hello")
			if arcade.Kind(err) != "session" {
				t.Errorf("%s = %v, want the session ended", c, err)
			}
		case "the floor's sign-out":
			said, err = s.Logout(ctx, seat.N)
			if err != nil || said != "Signed out." {
				t.Errorf("%s = %q, %v", c, said, err)
			}
		default:
			if status, out, _ := w.run("logout"); status != 0 || out != "Signed out.\n" {
				t.Errorf("%s = %d %q", c, status, out)
			}
		}
		if got, ok := w.session(); !ok || got != kept {
			t.Errorf("%s: the session kept is %+v, want bob's", c, got)
		}
	}
}

// The floor whose plan meets another terminal's session becomes that player's floor, says so, and
// sends nothing under the session it had.
func TestTheFloorBecomesAnotherTerminalsPlayers(t *testing.T) {
	w, f := signedInAs(t, "ada")
	onTheFloor(t, w)
	wk := w.floor(120, 40)
	wk.listed(w, 3)
	wk.press('6')
	// What the floor asks as ada is answered first: an answer that her session ended would make it
	// bob's floor before the plan does.
	wk.until("You", func(s string) bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, call := range []string{"stamps", "profile/ada", "scores/rustwake", "scores/putt"} {
			if !slices.Contains(f.calls, "GET /v2/"+call) {
				return false
			}
		}
		return strings.Contains(s, "Sign out")
	})
	kept := relog(t, w, f)
	f.set(func() { f.calls = nil })
	wk.press(engine.KeyEnter)
	wk.kb.Type("hello\n")
	wk.until("bob's floor", func(s string) bool {
		return strings.Contains(s, words.SignedIn("bob")) && strings.Contains(strings.Split(s, "\n")[1], "bob")
	})
	if got, _ := w.session(); got != kept {
		t.Errorf("the session kept is %+v, want bob's", got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if slices.Contains(f.calls, "PUT /v2/plan") {
		t.Errorf("wanted no plan set, got %v", f.calls)
	}
}

// A command, a game's start and an account's deletion remove only the session they used: one
// another terminal kept while the call was on its way stays, and each says what it always says.
func TestACommandRemovesOnlyTheSessionItUsed(t *testing.T) {
	for _, c := range []struct {
		what, path  string
		ended       bool // the arcade ends ada's session too, rather than answer it
		run         func(w *world) (int, string, string)
		status      int
		out, errors string
	}{
		{"whoami", "/v2/whoami", true, func(w *world) (int, string, string) { return w.run("whoami") },
			1, "", "The session ended, so no one is signed in now. tty1 login signs you in.\n"},
		{"a game's start", "/v2/play", true, func(w *world) (int, string, string) { aGame(t, w); return w.run("run", "rustwake") },
			0, " \n", "Your session ended, so rustwake plays as a guest. tty1 login signs you in again.\n"},
		{"account delete, refused", "/v2/account", true, func(w *world) (int, string, string) { w.answers("ada"); return w.run("account", "delete") },
			1, "This deletes the account ada at once, with every session of it.\nType ada to go on: ", "The session ended, so nothing was deleted.\ntty1 login, then tty1 account delete.\n"},
		{"account delete, done", "/v2/account", false, func(w *world) (int, string, string) { w.answers("ada"); return w.run("account", "delete") },
			0, "This deletes the account ada at once, with every session of it.\nType ada to go on: The account ada is deleted.\n", ""},
	} {
		w, f := signedInAs(t, "ada")
		var kept arcade.Session
		f.set(func() {
			f.around = func(rw http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				if r.URL.Path == c.path && kept.Token == "" {
					if c.ended {
						kept = relog(t, w, f)
					} else {
						kept = arcade.Session{Relay: f.srv.URL, Handle: "bob", Token: strings.Repeat("b", 43)}
						arcadeSave(w, kept)
					}
				}
				next(rw, r)
			}
		})
		if status, out, errs := c.run(w); status != c.status || out != c.out || errs != c.errors {
			t.Errorf("%s = %d %q %q", c.what, status, out, errs)
		}
		if got, ok := w.session(); !ok || got != kept {
			t.Errorf("%s: the session kept is %+v, want bob's", c.what, got)
		}
	}
}

// tty1 login looks again just before it keeps the session it made: one another terminal kept
// meanwhile stays, the one made is ended, and login says what it says of a session kept.
func TestLoginNeverWritesOverASessionKeptMeanwhile(t *testing.T) {
	w, f := signingIn(t)
	kept := arcade.Session{Relay: f.srv.URL, Handle: "bob", Token: strings.Repeat("b", 43)}
	f.set(func() {
		f.accounts["player@example.com"] = "ada"
		f.around = func(rw http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
			if r.URL.Path == "/v2/login/code" {
				arcadeSave(w, kept)
			}
			next(rw, r)
		}
	})
	w.answers("player@example.com", "123456")
	if status, _, errs := w.run("login"); status != 1 || errs != words.Already("bob")+"\n" {
		t.Errorf("login = %d %q", status, errs)
	}
	if got, _ := w.session(); got != kept {
		t.Errorf("the session kept is %+v, want bob's", got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.tokens) != 0 {
		t.Errorf("wanted the session login made ended, got %v", f.tokens)
	}
}

// recorder is a terminal that keeps what is written to it, in order, from the floor and from a
// game alike.
type recorder struct {
	mu  sync.Mutex
	out bytes.Buffer
}

func (r *recorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.out.Write(p)
}

func (r *recorder) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.out.String()
}

// lastAfter says whether the last of on comes after the last of off in out.
func lastAfter(out, on, off string) bool {
	return strings.LastIndex(out, on) > strings.LastIndex(out, off)
}

// tty1 holds the glass across a game's start. Each Run begins inside a synchronized update;
// the card's last frame begins one, and the still goes on the alternate screen with no cursor
// and no wrapping inside it, before the game starts; a game that cannot start leaves the
// alternate screen again.
func TestTheGlassIsHeldAcrossAGamesStart(t *testing.T) {
	w := newWorld(t)
	onTheFloor(t, w)
	var term recorder
	w.app.Out = &term
	fails := errors.New("exec format error")
	starts := make(chan error, 2)
	starts <- fails
	starts <- nil
	w.app.Child = func(program string, args, env []string, _ <-chan os.Signal) (int, error) {
		term.Write([]byte("<game>"))
		return 0, <-starts
	}
	in, keys, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer keys.Close()
	status := make(chan int)
	go func() {
		status <- w.app.Floor(context.Background(), engine.Config{Width: 80, Height: 24, Input: in, Output: &term})
	}()
	for i := range 2 { // the first cannot start, the second starts
		keys.WriteString("\r")
		for deadline := time.Now().Add(5 * time.Second); strings.Count(term.String(), "<game>") <= i; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("game %d did not start", i)
			}
		}
		floorAgain(keys)
	}
	keys.WriteString("q")
	if s := <-status; s != 0 {
		t.Fatalf("wanted status 0 at Q, got %d: %s", s, w.err.String())
	}
	out := term.String()
	if !strings.HasPrefix(out, syncBegin) {
		t.Errorf("wanted the first Run inside a synchronized update, got %q", out[:min(40, len(out))])
	}
	for i, part := range strings.Split(out, "<game>")[:2] {
		cut := strings.LastIndex(part, syncBegin+holdGlass)
		if cut < 0 || !strings.HasSuffix(part, syncEnd) {
			t.Fatalf("game %d: wanted the card's update begun, the glass held and the update ended before it, got %q", i, part[max(0, len(part)-80):])
		}
		still := part[cut+len(syncBegin+holdGlass) : len(part)-len(syncEnd)]
		if strings.Contains(still, "\x1b[?2026") || !strings.Contains(still, "Clear the rogue machines") {
			t.Errorf("game %d: wanted the card's still alone between the hold and its end, got %q", i, still)
		}
	}
	after := strings.Split(out, "<game>")
	if !strings.HasPrefix(after[1], letGo+syncBegin) {
		t.Errorf("a game that cannot start: wanted the alternate screen left, then the floor's Run begun, got %q", after[1][:min(60, len(after[1]))])
	}
	if !strings.HasPrefix(after[2], syncBegin) {
		t.Errorf("after a game: wanted the floor's Run begun at once, got %q", after[2][:min(60, len(after[2]))])
	}
}

// tty1 run starts the game with Exec once and writes no escape byte before it; so does tty1 NAME
// off a terminal, in a window under the floor's least size, or with arguments for the game,
// whose help or bad flag then reaches the terminal as the player has it.
func TestRunAndAGameByNameOffATerminalStartNoCard(t *testing.T) {
	for _, c := range []struct {
		args  []string
		probe *engine.Terminal
	}{
		{[]string{"run", "rustwake"}, &engine.Terminal{IsTerminal: true, Width: 80, Height: 24}},
		{[]string{"rustwake"}, nil},
		{[]string{"rustwake"}, &engine.Terminal{IsTerminal: false, Width: 80, Height: 24}},
		{[]string{"rustwake"}, &engine.Terminal{IsTerminal: true, Width: 59, Height: 24}},
		{[]string{"rustwake"}, &engine.Terminal{IsTerminal: true, Width: 80, Height: 15}},
		{[]string{"rustwake", "-version"}, &engine.Terminal{IsTerminal: true, Width: 80, Height: 24}},
	} {
		w := newWorld(t)
		onTheFloor(t, w)
		var term recorder
		w.app.Out = &term
		if c.probe != nil {
			p := *c.probe
			w.app.Probe = func() (engine.Terminal, error) { return p, nil }
		}
		execs := 0
		w.app.Exec = func(string, []string, []string) error {
			execs++
			term.Write([]byte("<game>"))
			return nil
		}
		w.app.Child = func(string, []string, []string, <-chan os.Signal) (int, error) {
			t.Errorf("%v: a child started", c.args)
			return 0, nil
		}
		w.app.Run(context.Background(), c.args)
		if out := term.String(); execs != 1 || strings.ContainsRune(out, '\x1b') {
			t.Errorf("%v on %+v: wanted one Exec and no escape byte, got %d and %q", c.args, c.probe, execs, out)
		}
		data, _ := os.ReadFile(filepath.Join(w.app.Shelf.Dir(), "floor.json"))
		if strings.Contains(string(data), "intro") {
			t.Errorf("%v wrote the intro's day: %s", c.args, data)
		}
	}
}

// tty1 NAME on a terminal shows the game's card, starts the game as its child on the card's
// still, says on the card what tty1 run would print, and ends with the game's status; Esc on the
// card ends it with none.
func TestAGameByNameOnATerminalGoesThroughItsCard(t *testing.T) {
	w, _ := signedInAs(t, "ada")
	onTheFloor(t, w)
	w.app.Environ = []string{"TTY1_PLAY=inherited", "HOME=/home/player"}
	var term recorder
	w.app.Out = &term
	in, keys, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer keys.Close()
	w.app.In = in
	w.app.Probe = func() (engine.Terminal, error) {
		return engine.Terminal{IsTerminal: true, Width: 80, Height: 24}, nil
	}
	w.app.Exec = func(string, []string, []string) error {
		t.Error("tty1 NAME on a terminal gave its process away")
		return nil
	}
	var env []string
	w.app.Child = func(program string, args, e []string, _ <-chan os.Signal) (int, error) {
		env = e
		term.Write([]byte("<game>"))
		return 3, nil
	}
	w.err.Reset() // what installing it said
	status := w.app.Run(context.Background(), []string{"rustwake"})
	out := term.String()
	if status != 3 || !strings.Contains(out, "<game>") {
		t.Fatalf("wanted the game's status 3, got %d: %s", status, w.err.String())
	}
	if !strings.HasPrefix(out, syncBegin) || !strings.HasSuffix(strings.Split(out, "<game>")[0], syncEnd) || !strings.Contains(out, syncBegin+holdGlass) {
		t.Errorf("wanted the card held across the start as on the floor, got %q", out)
	}
	if w.err.Len() != 0 {
		t.Errorf("wanted nothing printed before the game, got %q", w.err.String())
	}
	if !slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "TTY1_PLAY=") && kv != "TTY1_PLAY=inherited" }) {
		t.Errorf("wanted the card's token handed to the game, got %q", env)
	}
	if slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "TTY1_FLOOR=") }) {
		t.Errorf("wanted the game not told it came from the floor, got %q", env)
	}
	// A game that ended badly is let go of: what it left on turned off, and the screen, the cursor
	// and the wrapping given back, with the cursor kept where the game left it.
	if !strings.HasPrefix(strings.Split(out, "<game>")[1], leaveAfterWords) || !lastAfter(out, "\x1b[?1049l", "\x1b[?1049h") || !lastAfter(out, "\x1b[?25h", "\x1b[?25l") || !lastAfter(out, "\x1b[?7h", "\x1b[?7l") {
		t.Errorf("wanted the terminal let go of after a game that ended with status 3, got %q", strings.Split(out, "<game>")[1])
	}
	data, _ := os.ReadFile(filepath.Join(w.app.Shelf.Dir(), "floor.json"))
	if strings.Contains(string(data), "intro") {
		t.Errorf("tty1 NAME wrote the intro's day: %s", data)
	}

	// Esc on the card goes back to the shell, and the game does not start.
	started := false
	w.app.Child = func(string, []string, []string, <-chan os.Signal) (int, error) {
		started = true
		return 3, nil
	}
	floorAgain(keys)
	keys.WriteString("\x1b")
	if status := w.app.Run(context.Background(), []string{"rustwake"}); status != 0 || started {
		t.Errorf("Esc on the card: wanted status 0 and no game, got %d, started %v", status, started)
	}
}

// byName is tty1 NAME on a terminal 80 by 24 that the test types into, whose game is child.
func byName(t *testing.T, child func(string, []string, []string, <-chan os.Signal) (int, error)) (*world, *recorder, *os.File) {
	t.Helper()
	w := newWorld(t)
	onTheFloor(t, w)
	term := &recorder{}
	w.app.Out = term
	in, keys, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { keys.Close() })
	w.app.In = in
	w.app.Probe = func() (engine.Terminal, error) {
		return engine.Terminal{IsTerminal: true, Width: 80, Height: 24}, nil
	}
	w.app.Child = child
	w.err.Reset() // what installing it said
	return w, term, keys
}

// tty1 NAME ends as its game did, as tty1 run would have: with its status, or as the signal that
// ended it would have ended tty1, and with a signal passed on to it, as the game then ends. A game
// that could not start is let go of; one that ended badly too, with the cursor kept where the game
// left it, under the words it may have said; one that ended well let go itself, and is not let go
// of again, since a let-go can move the cursor.
func TestAGameByNameEndsAsItsGameDoes(t *testing.T) {
	for _, c := range []struct {
		what   string
		status int
		err    error
		passed bool // a SIGTERM to tty1 reaches the game, which ends with status
		want   int
		after  string // what tty1 writes once the game has ended
	}{
		{"well", 0, nil, false, 0, ""},
		// Inside one update: the alternate screen entered, then what the game left on turned off.
		{"badly", 1, nil, false, 1, "\x1b[?2026h\x1b[?1049h" + leave + "\x1b[?2026l"},
		{"by a signal", -int(syscall.SIGTERM), nil, false, 128 + int(syscall.SIGTERM), "\x1b[?2026h\x1b[?1049h" + leave + "\x1b[?2026l"},
		{"not started", 0, errors.New("exec format error"), false, 1, letGo},
		{"a SIGTERM passed on", 7, nil, true, 7, "\x1b[?2026h\x1b[?1049h" + leave + "\x1b[?2026l"},
	} {
		if c.passed && !posix {
			continue // there is no SIGTERM to send
		}
		playing := make(chan struct{})
		w, term, _ := byName(t, func(_ string, _, _ []string, signals <-chan os.Signal) (int, error) {
			close(playing)
			if c.passed {
				<-signals
			}
			return c.status, c.err
		})
		status := make(chan int)
		go func() { status <- w.app.Run(context.Background(), []string{"rustwake"}) }()
		<-playing
		if c.passed {
			raise(syscall.SIGTERM) // caught while the game runs, and passed on
		}
		if s := <-status; s != c.want {
			t.Errorf("a game that ended %s: wanted status %d, got %d: %s", c.what, c.want, s, w.err.String())
		}
		out := term.String()
		_, after, held := strings.Cut(out, syncBegin+holdGlass)
		if !held {
			t.Fatalf("a game that ended %s: wanted the card held, got %q", c.what, out[max(0, len(out)-80):])
		}
		// After the hold, its still and the end of its update: what tty1 wrote once the game ended.
		if i := strings.Index(after, syncEnd); after[i+len(syncEnd):] != c.after {
			t.Errorf("a game that ended %s: wanted %q written after it, got %q", c.what, c.after, after[i+len(syncEnd):])
		}
	}
}

// Ctrl-C before Run's first frame, which ends Run before the frame could end the synchronized
// update begun for it, leaves no update on: on the floor and on a game's card, and nothing
// starts.
func TestCtrlCBeforeTheFirstFrameLeavesNoUpdateOn(t *testing.T) {
	started := func(string, []string, []string, <-chan os.Signal) (int, error) {
		t.Error("a game started")
		return 0, nil
	}
	w, term, keys := byName(t, started)
	keys.WriteString("\x03")
	if s := w.app.Run(context.Background(), []string{"rustwake"}); s != 0 || !lastAfter(term.String(), syncEnd, syncBegin) {
		t.Errorf("tty1 NAME: wanted status 0 and the update ended, got %d and %q", s, term.String())
	}
	w, term, keys = byName(t, started)
	keys.WriteString("\x03")
	if s := w.app.Floor(context.Background(), engine.Config{Width: 80, Height: 24, Input: w.app.In, Output: term}); s != 0 || !lastAfter(term.String(), syncEnd, syncBegin) {
		t.Errorf("the floor: wanted status 0 and the update ended, got %d and %q", s, term.String()[:min(80, len(term.String()))])
	}
}

// A signal on a game's card, which ends the context tty1 NAME runs under, stops the card as Esc
// does: nothing is said, nothing starts, and the update is ended.
func TestASignalOnTheCardStopsIt(t *testing.T) {
	w, term, _ := byName(t, func(string, []string, []string, <-chan os.Signal) (int, error) {
		t.Error("a game started")
		return 0, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if s := w.app.Run(ctx, []string{"rustwake"}); s != 0 || w.err.Len() != 0 || !lastAfter(term.String(), syncEnd, syncBegin) {
		t.Errorf("wanted status 0, nothing said and the update ended, got %d, %q and %q", s, w.err.String(), term.String())
	}
}
