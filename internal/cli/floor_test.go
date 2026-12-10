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
	"syscall"
	"testing"
	"time"

	"glonk.dev/engine"

	"usr.games/tty1/internal/floor"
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

func (w *world) floor(cols, rows int) *walk {
	w.t.Helper()
	w.app.Now = func() time.Time { return noon }
	f := floor.New(&asked{a: w.app}, floor.Config{Dir: w.app.Shelf.Dir(), Now: w.app.Now, Colours: floor.True})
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
			return strings.Contains(s, "best 12") && strings.Contains(s, "●○○") && strings.Contains(s, "ada ★")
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
// that ended with an error says so, and after one a signal ended tty1 turns off what it left on.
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
	if run[0] != filepath.Join(w.app.Shelf.Dir(), "games", "rustwake", "rustwake") || run[1] != "rustwake" {
		t.Errorf("wanted rustwake's program started, got %q", run[:2])
	}
	if env := run[2:]; !slices.Equal(env, []string{"HOME=/home/player", "TTY1_FLOOR=1"}) {
		t.Errorf("wanted the game told it came from the floor and nothing inherited, got %q", env)
	}
	ends <- ended{err: errors.New("exec format error")}

	// The floor again, saying why, and lit: started is started.
	time.Sleep(300 * time.Millisecond)
	for _, status := range []int{-1, 2, 0} {
		keys.WriteString("\r")
		<-started
		ends <- ended{status: status}
		time.Sleep(300 * time.Millisecond)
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
	if n := strings.Count(w.out.String(), leave); n != 1 {
		t.Errorf("wanted the game's modes turned off after the one game a signal ended, sent %d times", n)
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
		syscall.Kill(os.Getpid(), syscall.SIGINT)
		<-interrupted
		syscall.Kill(os.Getpid(), sent)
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
