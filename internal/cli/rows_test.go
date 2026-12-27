package cli

import (
	"context"
	"errors"
	"io"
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

	"usr.games/tty1/internal/fetch"
)

// withRows is a list as the site gives it once it has rows: the programs, each as before, and a
// row for each game, in the order to print them. merryround holds two games and has no row of
// its own.
const withRows = `{"schema": 1,
	"games": [
		{"name": "breakshot", "players": "2p net", "blurb": "Eight-ball pool, alone or online."},
		{"name": "merryround", "players": "1p", "blurb": "Small games, and a round of three each day."},
		{"name": "rustwake", "players": "1p", "blurb": "Clear the plant."}],
	"rows": [
		{"name": "rustwake", "program": "rustwake", "players": "1p", "blurb": "Clear the plant."},
		{"name": "breakshot", "program": "breakshot", "players": "2p net", "blurb": "Eight-ball pool, alone or online."},
		{"name": "round", "program": "merryround", "players": "1p", "blurb": "Three small games a day, the same for everyone, and one score to share."},
		{"name": "ringroll", "program": "merryround", "players": "2p", "blurb": "Nine balls up a lane into the rings."}]}`

// withPutt is a list with one game of a program's: putt, which merryround holds.
const withPutt = `{"schema": 1,
	"games": [{"name": "merryround", "players": "1p", "blurb": "Small games."}],
	"rows": [{"name": "putt", "program": "merryround", "players": "1p", "blurb": "Minigolf, nine holes."}]}`

// merryround publishes a release of merryround, a program of several games, with its manual
// page: its program says its version and what it was handed.
func merryround(t *testing.T, w *world, version string) {
	t.Helper()
	program := "#!/bin/sh\necho \"merryround " + version + " $*\"\n"
	w.publish("merryround", version, rel{archive: pack(t, entry{name: "./merryround", body: program}, entry{name: "./merryround.6", body: ".TH MERRYROUND 6\n"})})
}

// rowsWorld is a world signed in as mira whose site lists withRows, with rustwake released and
// merryround installed.
func rowsWorld(t *testing.T) (*world, *fakeArcade) {
	t.Helper()
	w, f := signedInAs(t, "mira")
	w.files["/etc/games.json"] = []byte(withRows)
	w.publish("rustwake", "v0.3.1", rel{})
	merryround(t, w, "v0.1.0")
	if status, out, errs := w.run("install", "merryround"); status != 0 {
		t.Fatalf("install merryround = %d %s%s", status, out, errs)
	}
	return w, f
}

// asked returns the calls the fake arcade was sent that begin with prefix.
func (f *fakeArcade) asked(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var found []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			found = append(found, c)
		}
	}
	return found
}

// A list without rows is every list a site gave before them: ls prints a line for each program,
// and signed in it asks the arcade nothing.
func TestAListWithoutRowsPrintsALineEachProgram(t *testing.T) {
	w, f := signedInAs(t, "mira")
	w.publish("rustwake", "v0.1.0", rel{})
	if status, _, errs := w.run("install", "rustwake"); status != 0 {
		t.Fatal(errs)
	}
	const today = "GAME          PLAYERS  HOME            ABOUT\n" +
		"breakshot(6)  1p       no release yet  A game called breakshot.\n" +
		"rustwake(6)   1p       yes             A game called rustwake.\n"
	if status, out, errs := w.run("ls"); status != 0 || out != today || errs != "" {
		t.Errorf("ls signed in = %d\n%q\nwant\n%q\n%s", status, out, today, errs)
	}
	if calls := append(f.asked("GET /v2/scores/"), f.asked("GET /v2/stamps")...); len(calls) != 0 {
		t.Errorf("a list without rows asked the arcade %v", calls)
	}
	w.run("logout")
	if status, out, _ := w.run("ls"); status != 0 || out != today {
		t.Errorf("ls signed out = %d\n%q\nwant\n%q", status, out, today)
	}
}

func TestRowsArePrintedInTheirOrderAndEachProgramAskedAboutOnce(t *testing.T) {
	w, _ := rowsWorld(t)
	w.run("logout")
	// ls asks about several programs at once, so what it asked is counted under a lock.
	var mu sync.Mutex
	asked := map[string]int{}
	inner := w.app.Net.Releases
	count := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked[strings.Split(r.URL.Path, "/")[1]]++
		mu.Unlock()
		http.Redirect(rw, r, inner+r.URL.Path, http.StatusFound)
	}))
	defer count.Close()
	w.app.Net.Releases = count.URL

	// A game of a program's says what the program's release does, and names neither the
	// program nor its version, which every row of it would repeat.
	want := "GAME          PLAYERS  HOME            ABOUT\n" +
		"rustwake(6)   1p       no              Clear the plant.\n" +
		"breakshot(6)  2p net   no release yet  Eight-ball pool, alone or online.\n" +
		"round(6)      1p       yes             Three small games a day, the same for everyone, and one score to share.\n" +
		"ringroll(6)   2p       yes             Nine balls up a lane into the rings.\n"
	if status, out, errs := w.run("ls"); status != 0 || out != want || errs != "" {
		t.Errorf("ls with rows, signed out = %d\n%q\nwant\n%q\n%s", status, out, want, errs)
	}
	// Two questions of a release that has one, the manifest and its signature; one of one that has none.
	if asked["merryround.6"] != 2 || asked["rustwake.6"] != 2 || asked["breakshot.6"] != 1 {
		t.Errorf("wanted each program's newest release asked for once, got %v", asked)
	}
}

func TestSignedInEachRowSaysHowTodayGoes(t *testing.T) {
	w, f := rowsWorld(t)
	place := func(rank int, handle string, score int) map[string]any {
		return map[string]any{"rank": rank, "handle": handle, "score": score}
	}
	stamp := func(game, stamp string) map[string]string {
		return map[string]string{"game": game, "stamp": stamp, "day": "2026-12-09"}
	}
	f.mu.Lock()
	f.board = map[string]any{"day": "2026-12-09", "board": []any{place(1, "ana", 12)}, "you": place(3, "mira", 30)}
	f.boards["round"] = map[string]any{"day": "2026-12-09", "board": []any{place(1, "ana", 95), place(2, "mira", 70)}, "you": place(2, "mira", 70)}
	f.boards["ringroll"] = map[string]any{"day": "2026-12-09", "board": []any{place(1, "ana", 310)}, "you": place(2, "mira", 240)}
	// Out of order, with a stamp tty1 does not know and one the game does not have: the marks
	// are played, par and ace, of those the game has.
	f.stamps = map[string]any{
		"has":   map[string]any{"breakshot": []string{"played", "par", "ace"}, "round": []string{"ace", "sparkle", "played", "par"}, "ringroll": []string{"played"}},
		"yours": []any{stamp("round", "played"), stamp("round", "par"), stamp("round", "sparkle"), stamp("ringroll", "played"), stamp("ringroll", "ace")},
	}
	f.mu.Unlock()

	want := "GAME          PLAYERS  HOME            BEST  YOURS  STAMPS  ABOUT\n" +
		"rustwake(6)   1p       no                                   Clear the plant.\n" +
		"breakshot(6)  2p net   no release yet  12    30     ○○○     Eight-ball pool, alone or online.\n" +
		"round(6)      1p       yes             95    70     ●●○     Three small games a day, the same for everyone, and one score to share.\n" +
		"ringroll(6)   2p       yes             310   240    ●       Nine balls up a lane into the rings.\n"
	if status, out, errs := w.run("ls"); status != 0 || out != want || errs != "" {
		t.Errorf("ls signed in = %d\n%s\nwant\n%s\n%s", status, out, want, errs)
	}
	if got := f.asked("GET /v2/stamps"); len(got) != 1 {
		t.Errorf("wanted the stamps asked for once, got %v", got)
	}
	scores := f.asked("GET /v2/scores/")
	slices.Sort(scores)
	if want := []string{"GET /v2/scores/breakshot", "GET /v2/scores/ringroll", "GET /v2/scores/round", "GET /v2/scores/rustwake"}; !slices.Equal(scores, want) {
		t.Errorf("wanted each row's board asked for once, got %v", scores)
	}
}

// Stamps are an arcade's newer call. One that does not answer it, or answers what tty1 cannot
// read, shows no marks and says nothing of it; an arcade that answers nothing shows the rows as
// signed out.
func TestAnArcadeWithoutStampsShowsNoMarksAndNoError(t *testing.T) {
	w, f := rowsWorld(t)
	f.mu.Lock()
	f.boards["round"] = map[string]any{"day": "2026-12-09", "board": []any{map[string]any{"rank": 1, "handle": "ana", "score": 95}}}
	f.mu.Unlock()
	edge := func(rw http.ResponseWriter, r *http.Request, arcade http.HandlerFunc) {
		if r.URL.Path == "/v2/stamps" {
			rw.WriteHeader(http.StatusGatewayTimeout)
			io.WriteString(rw, "<!DOCTYPE html><p>Error code: 503</p>")
			return
		}
		arcade(rw, r)
	}
	for _, tt := range []struct {
		what   string
		stamps map[string]any
		around func(http.ResponseWriter, *http.Request, http.HandlerFunc)
	}{
		{"no such call", nil, nil},
		{"another shape", map[string]any{"has": "everything", "yours": 3}, nil},
		{"the edge's page", map[string]any{"has": fakeHas}, edge},
	} {
		f.mu.Lock()
		f.stamps, f.around = tt.stamps, tt.around
		f.mu.Unlock()
		status, out, errs := w.run("ls")
		if status != 0 || errs != "" || strings.ContainsAny(out, "●○") || !strings.Contains(out, "round(6)      1p       yes             95    Three small games") {
			t.Errorf("%s: ls = %d\n%s%s\nwant round's best and no marks or error", tt.what, status, out, errs)
		}
	}
	f.mu.Lock()
	f.around = nil
	f.mu.Unlock()

	w.run("logout")
	_, signedOut, _ := w.run("ls")
	w.answers("player@example.com", "123456")
	w.run("login")
	f.srv.Close()
	if status, out, errs := w.run("ls"); status != 0 || out != signedOut || errs != "" {
		t.Errorf("with the arcade gone: ls = %d\n%s%s\nwant the rows as signed out:\n%s", status, out, errs, signedOut)
	}
}

func TestARowTty1CannotUseIsLeftOutSayingWhich(t *testing.T) {
	games := []fetch.Game{{Name: "merryround"}, {Name: "rustwake"}, {Name: "tty1"}}
	rows := []fetch.Row{
		{Name: "round", Program: "merryround"},
		{Name: "rustwake", Program: "rustwake"},
		{Name: "ringroll", Program: "nowhere"},    // a program the list does not give
		{Name: "merryround", Program: "rustwake"}, // another program's name
		{Name: "rustwake", Program: "merryround"}, // another program's name, and named twice
		{Name: "round", Program: "merryround"},    // named twice
		{Name: "tty1", Program: "merryround"},     // the studio's own
		{Name: "rogue", Program: "tty1"},          // in the studio's own
		{Name: "../up", Program: "merryround"},    // no game's name
		{Name: "", Program: ""},
	}
	kept, refused := usable(games, rows)
	if want := rows[:2]; !slices.Equal(kept, want) {
		t.Errorf("kept %v, want %v", kept, want)
	}
	if want := []string{"ringroll", "merryround", "rustwake", "round", "tty1", "rogue", "../up", ""}; !slices.Equal(refused, want) {
		t.Errorf("refused %q, want %q", refused, want)
	}

	w := newWorld(t)
	merryround(t, w, "v0.1.0")
	w.files["/etc/games.json"] = []byte(`{"schema": 1, "games": [{"name": "merryround"}], "rows": [
		{"name": "round", "program": "merryround", "players": "1p", "blurb": "Three a day."},
		{"name": "ringroll", "program": "nowhere", "players": "2p", "blurb": "Nine balls."},
		{"name": "x\u001b[2J\u202e", "program": "merryround"}]}`)
	status, out, errs := w.run("ls")
	want := "The list of games has a row tty1 cannot use, \"ringroll\", so it is left out.\n" +
		"The list of games has a row tty1 cannot use, \"x\\x1b[2J\\u202e\", so it is left out.\n"
	if status != 0 || out != "GAME      PLAYERS  HOME  ABOUT\nround(6)  1p       no    Three a day.\n" || unfit(errs) != unfit(want) || len(acted(out+errs)) != 0 {
		t.Errorf("ls = %d\n%q\n%q\nwant round alone, and\n%q", status, out, errs, want)
	}
	// A row left out leads nowhere: ringroll is asked for as a program of its own, which has no release.
	if status, _, errs := w.run("install", "ringroll"); status != 1 || errs != "ringroll has no release yet, so there is nothing to bring home.\n" {
		t.Errorf("install ringroll = %d %q", status, errs)
	}
	if _, installed := w.app.Shelf.Version("merryround"); installed {
		t.Error("a row left out brought its program home")
	}
}

// A game of a program's name brings the program home, and its rows are kept beside it, so that
// the game starts by its name with no network: the program, opened at the game.
func TestAGameOfAProgramStartsItWithNoNetwork(t *testing.T) {
	w := newWorld(t)
	w.files["/etc/games.json"] = []byte(withRows)
	merryround(t, w, "v0.1.0")
	if status, out, errs := w.run("install", "ringroll"); status != 0 || out != "ringroll is home. Start it with: tty1 ringroll\n" || errs != "Bringing ringroll home...\n" {
		t.Fatalf("install ringroll = %d %q %q", status, out, errs)
	}
	if rows, _ := os.ReadFile(filepath.Join(w.app.Shelf.Dir(), "games", "merryround", "rows.json")); string(rows) != `["round","ringroll"]` {
		t.Errorf("the rows kept beside merryround = %s", rows)
	}
	// A program of one game, whose row names itself, has nothing kept beside it.
	w.publish("rustwake", "v0.3.1", rel{})
	if status, _, errs := w.run("install", "rustwake"); status != 0 {
		t.Fatal(errs)
	}
	if _, err := os.Lstat(filepath.Join(w.app.Shelf.Dir(), "games", "rustwake", "rows.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("wanted no rows beside rustwake, got %v", err)
	}
	dead := httptest.NewServer(http.NotFoundHandler())
	w.app.Net.Site, w.app.Net.Releases = dead.URL, dead.URL
	dead.Close()
	manual, man := "The manual for ringroll is at https://usr.games/man/merryround\n", []string(nil)
	if posix {
		standInMan(t)
		manual = "man was handed " + filepath.Join(w.app.Shelf.Dir(), "games", "merryround", "merryround.6") + "\nit begins: .TH MERRYROUND 6\n"
		man = []string{"man"}
	}
	// What each program is told its own name is, which the world's Exec does not hand on.
	var named []string
	started := w.app.Exec
	w.app.Exec = func(program string, args, env []string) error {
		named = append(named, args[0])
		return started(program, args, env)
	}

	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"run", "ringroll"}, "merryround v0.1.0 ringroll\n"},
		{[]string{"run", "round"}, "merryround v0.1.0 round\n"},
		{[]string{"run", "merryround"}, "merryround v0.1.0 \n"},
		// A program reads its flags before the game's name.
		{[]string{"run", "ringroll", "-mute"}, "merryround v0.1.0 -mute ringroll\n"},
		{[]string{"man", "ringroll"}, manual},
	} {
		if status, out, errs := w.run(tt.args...); status != 0 || out != tt.want || errs != "" {
			t.Errorf("%v = %d %q %q, want %q", tt.args, status, out, errs, tt.want)
		}
	}
	if want := append([]string{"merryround", "merryround", "merryround", "merryround"}, man...); !slices.Equal(named, want) {
		t.Errorf("the programs were named %q, want %q", named, want)
	}
	if status, _, errs := w.run("man", "breakshot"); status != 1 || !strings.Contains(errs, "breakshot is not installed") {
		t.Errorf("man breakshot = %d %q, want breakshot not installed", status, errs)
	}
	if status, _, errs := w.run("run", "breakshot"); status != 1 || !strings.HasPrefix(unfit(errs), "The list of games could not be read, so breakshot was not brought home: ") {
		t.Errorf("run breakshot = %d %q, want it not brought home with no list", status, errs)
	}
}

// A program installed before the list gave rows has none beside it. Asking for a game of it brings
// them; an update with no list keeps them; and a list that gives other rows replaces them.
func TestRowsAreKeptBesideTheirProgram(t *testing.T) {
	w := newWorld(t)
	w.publish("tty1", "v1.0.0", rel{})
	w.list("merryround")
	merryround(t, w, "v0.1.0")
	w.run("install", "merryround")
	w.files["/etc/games.json"] = []byte(withRows)
	// Started by a name the list gives, its program already home: nothing is downloaded, and the
	// rows are noted on the way.
	if status, out, errs := w.run("run", "ringroll"); status != 0 || out != "merryround v0.1.0 ringroll\n" || errs != "" {
		t.Errorf("run ringroll with no rows kept = %d %q %q", status, out, errs)
	}
	if rows, _ := os.ReadFile(filepath.Join(w.app.Shelf.Dir(), "games", "merryround", "rows.json")); string(rows) != `["round","ringroll"]` {
		t.Errorf("the rows kept beside merryround = %s", rows)
	}
	if status, out, errs := w.run("install", "ringroll"); status != 0 || out != "ringroll v0.1.0 is already here.\n" {
		t.Errorf("install ringroll = %d %q %q", status, out, errs)
	}
	if _, out, _ := w.run("run", "ringroll"); out != "merryround v0.1.0 ringroll\n" {
		t.Errorf("run ringroll = %q", out)
	}

	merryround(t, w, "v0.2.0")
	delete(w.files, "/etc/games.json")
	if status, out, errs := w.run("update", "ringroll"); status != 0 || out != "ringroll is now v0.2.0, up from v0.1.0.\n" || !strings.Contains(errs, "could not read the list of games") || !strings.HasSuffix(errs, "Bringing ringroll home...\n") {
		t.Errorf("update ringroll with no list = %d %q %q", status, out, errs)
	}
	if _, out, _ := w.run("run", "ringroll"); out != "merryround v0.2.0 ringroll\n" {
		t.Errorf("run ringroll after an update with no list = %q", out)
	}

	w.files["/etc/games.json"] = []byte(`{"schema": 1, "games": [{"name": "merryround"}], "rows": [{"name": "round", "program": "merryround"}]}`)
	w.run("update")
	if status, _, _ := w.run("run", "ringroll"); status != 1 {
		t.Errorf("run ringroll once the list gives round alone = %d, want 1", status)
	}
	if _, out, _ := w.run("run", "round"); out != "merryround v0.2.0 round\n" {
		t.Errorf("run round = %q", out)
	}
}

// puttMoved is the list once putt has moved out of merryround into a program of its own, released
// as v0.7.0, with a row of its own as the site writes it; merryround still holds ringroll.
const puttMoved = `{"schema": 1,
	"games": [
		{"name": "merryround", "players": "1p", "blurb": "Small games.", "version": "v0.1.0"},
		{"name": "putt", "players": "1p", "blurb": "Minigolf, nine holes.", "version": "v0.7.0"}],
	"rows": [
		{"name": "putt", "program": "putt", "players": "1p", "blurb": "Minigolf, nine holes."},
		{"name": "ringroll", "program": "merryround", "players": "2p", "blurb": "Nine balls up a lane into the rings."}]}`

// puttMovedNoRow gives putt as a program of its own and no row of it, as a list without rows does.
const puttMovedNoRow = `{"schema": 1, "games": [{"name": "merryround", "version": "v0.1.0"}, {"name": "putt", "version": "v0.7.0"}]}`

// moved is a world whose shelf holds merryround from when the list gave putt as its row, and whose
// list is now the one given, which gives putt as a program of its own.
func moved(t *testing.T, list string) *world {
	t.Helper()
	w := newWorld(t)
	w.files["/etc/games.json"] = []byte(withPutt)
	merryround(t, w, "v0.1.0")
	if status, out, errs := w.run("install", "putt"); status != 0 {
		t.Fatalf("install putt as merryround's = %d %s%s", status, out, errs)
	}
	w.files["/etc/games.json"] = []byte(list)
	w.publish("putt", "v0.7.0", rel{})
	return w
}

// A game the list gives as a program of its own is that program, whatever the shelf held: its name
// brings its own program home and starts it, never the old copy merryround holds. Once home, it
// starts as its own with no list.
func TestAGameMovedOutOfAProgramIsBroughtAsItsOwn(t *testing.T) {
	for _, list := range []string{puttMoved, puttMovedNoRow} {
		for _, args := range [][]string{{"putt"}, {"run", "putt"}} {
			w := moved(t, list)
			if status, out, errs := w.run(args...); status != 0 || out != "putt v0.7.0 \n" || errs != "Bringing putt home...\n" {
				t.Errorf("%v = %d %q %q, want putt's own program brought home and started", args, status, out, errs)
			}
			if v, ok := w.app.Shelf.Version("putt"); !ok || v != "v0.7.0" {
				t.Errorf("%v: wanted putt v0.7.0 home, got %q %v", args, v, ok)
			}
			delete(w.files, "/etc/games.json")
			if status, out, errs := w.run(args...); status != 0 || out != "putt v0.7.0 \n" || errs != "" {
				t.Errorf("%v with no list once home = %d %q %q, want putt's own program", args, status, out, errs)
			}
		}
	}
}

// With no list the shelf decides, as it always has: a game kept as a row of a program starts the
// program, and nothing is downloaded.
func TestWithNoListAGameKeptAsARowStartsItsProgram(t *testing.T) {
	for _, args := range [][]string{{"putt"}, {"run", "putt"}} {
		w := moved(t, puttMoved)
		delete(w.files, "/etc/games.json")
		if status, out, errs := w.run(args...); status != 0 || out != "merryround v0.1.0 putt\n" || errs != "" {
			t.Errorf("%v with no list = %d %q %q, want merryround opened at putt", args, status, out, errs)
		}
		if _, ok := w.app.Shelf.Version("putt"); ok {
			t.Errorf("%v with no list brought putt's own program home", args)
		}
	}
}

// From the floor too: merryround's copy does not make putt's tile ready, so Enter brings putt's own
// program home, which is then the floor's one putt. One whose own program cannot come home starts
// merryround's copy, as tty1 putt does.
func TestAGameMovedOutOfAProgramComesHomeAsItsOwnFromTheFloor(t *testing.T) {
	w := moved(t, puttMoved)
	wk := w.floor(80, 24)
	wk.listed(w, 2)
	wk.press(engine.KeyEnter)
	wk.until("putt home", func(string) bool { return wk.f.Play() != "" })
	if v, ok := w.app.Shelf.Version("putt"); wk.f.Play() != "putt" || !ok || v != "v0.7.0" {
		t.Errorf("wanted putt v0.7.0 brought home and started, got %q at %q %v", wk.f.Play(), v, ok)
	}
	// The program the floor starts a game with.
	if program, _ := w.app.home("putt"); program != "putt" {
		t.Errorf("the floor would start putt with %q", program)
	}
	if rows := (&asked{a: w.app}).Home(); len(rows) != 1 || rows[0].Name != "putt" {
		t.Errorf("wanted putt home once on the floor, got %+v", rows)
	}
	w.clean()

	w = moved(t, puttMoved)
	for path := range w.files {
		if strings.HasPrefix(path, "/usrgames/putt.6/") {
			delete(w.files, path)
		}
	}
	wk = w.floor(80, 24)
	wk.listed(w, 2)
	wk.press(engine.KeyEnter)
	wk.until("a start", func(string) bool { return wk.f.Play() != "" })
	if program, _ := w.app.home("putt"); wk.f.Play() != "putt" || program != "merryround" {
		t.Errorf("wanted putt started with merryround, got %q with %q", wk.f.Play(), program)
	}
}

// The list is not trusted to stop a game that is home: when it gives putt as a program of its own
// that cannot come home, tty1 putt says why and starts merryround's copy, as before the move.
func TestAMovedGameWhoseProgramCannotComeStartsTheCopyHere(t *testing.T) {
	for _, c := range []struct {
		why, list, said string
	}{
		{"no release", puttMoved, "putt has no release yet, so there is nothing to bring home."},
		{"a list ahead of the release", strings.Replace(puttMoved, `"v0.7.0"`, `"v9.9.9"`, 1),
			"The newest release of putt is v0.7.0, older than the v9.9.9 the list of games names: tty1 does not go back, and left it as it is."},
	} {
		for _, args := range [][]string{{"putt"}, {"run", "putt"}} {
			w := moved(t, c.list)
			if c.why == "no release" {
				for path := range w.files {
					if strings.HasPrefix(path, "/usrgames/putt.6/") {
						delete(w.files, path)
					}
				}
			}
			want := c.said + " The copy of putt already here starts instead."
			if status, out, errs := w.run(args...); status != 0 || out != "merryround v0.1.0 putt\n" || unfit(errs) != unfit(want+"\n") {
				t.Errorf("%s: %v = %d %q %q, want merryround opened at putt, after\n%s", c.why, args, status, out, errs, want)
			}
			if _, ok := w.app.Shelf.Version("putt"); ok {
				t.Errorf("%s: %v brought putt's own program home", c.why, args)
			}
		}
	}
}

// A game home as another program's row waits on the list no longer than rowWait, saying nothing:
// past it, the row's program starts it, as with no list. A list that answers within it is read,
// and what it says followed.
func TestARowGameWaitsOnTheListAFewSecondsAtMost(t *testing.T) {
	w := moved(t, puttMoved)
	hang := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer hang.Close()
	w.app.Net.Site = hang.URL
	start := time.Now()
	if status, out, errs := w.run("putt"); status != 0 || out != "merryround v0.1.0 putt\n" || errs != "" || time.Since(start) > 6*time.Second {
		t.Errorf("tty1 putt with a list that never answers = %d %q %q after %v, want merryround opened at putt within 6 s", status, out, errs, time.Since(start))
	}
	slow := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
		rw.Write([]byte(puttMoved))
	}))
	defer slow.Close()
	w.app.Net.Site = slow.URL
	if status, out, errs := w.run("putt"); status != 0 || out != "putt v0.7.0 \n" || errs != "Bringing putt home...\n" {
		t.Errorf("tty1 putt with a list that answers in 2 s = %d %q %q, want putt's own program", status, out, errs)
	}
}

// A game the list still gives as a row of the program home starts that program, and nothing is
// asked of the releases: there is nothing to bring home.
func TestARowTheListKeepsStartsWithNothingFetched(t *testing.T) {
	for _, args := range [][]string{{"putt"}, {"run", "putt"}} {
		w := moved(t, withPutt)
		var asked []string
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			asked = append(asked, r.URL.Path)
			http.NotFound(rw, r)
		}))
		w.app.Net.Releases = srv.URL
		if status, out, errs := w.run(args...); status != 0 || out != "merryround v0.1.0 putt\n" || errs != "" {
			t.Errorf("%v = %d %q %q, want merryround opened at putt", args, status, out, errs)
		}
		srv.Close()
		if len(asked) != 0 {
			t.Errorf("%v asked the releases for %v", args, asked)
		}
	}
}

// Stopped while it waits on the list, as by Ctrl-C, tty1 starts nothing and says nothing was done.
func TestAStopDuringTheListWaitStartsNothing(t *testing.T) {
	for _, args := range [][]string{{"putt"}, {"putt", "-mute"}, {"run", "putt"}} {
		w := moved(t, puttMoved)
		hang := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		w.app.Net.Site = hang.URL
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(300*time.Millisecond, cancel)
		w.out.Reset()
		w.err.Reset()
		if status := w.app.Run(ctx, args); status != 1 || w.out.String() != "" || w.err.String() != "Nothing was done.\n" {
			t.Errorf("%v stopped during the list wait = %d %q %q, want nothing started", args, status, w.out.String(), w.err.String())
		}
		hang.Close()
	}
}

// Enter on the floor before the list has come does not start merryround's copy of a game the list
// moved: the game asks the list first, as tty1 putt does, and comes home as its own program.
func TestEnterBeforeTheListAsksItOfARowGame(t *testing.T) {
	w := moved(t, puttMoved)
	slow := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/etc/games.json" {
			time.Sleep(2 * time.Second)
			rw.Write([]byte(puttMoved))
			return
		}
		http.NotFound(rw, r)
	}))
	defer slow.Close()
	w.app.Net.Site = slow.URL
	wk := w.floor(80, 24)
	wk.until("the floor", func(s string) bool { return strings.Contains(s, "putt(6)") })
	wk.press(engine.KeyEnter)
	wk.until("a start", func(string) bool { return wk.f.Play() != "" })
	program, _ := w.app.home("putt")
	if v, ok := w.app.Shelf.Version("putt"); wk.f.Play() != "putt" || program != "putt" || !ok || v != "v0.7.0" {
		t.Errorf("wanted putt v0.7.0 brought home and started, got %q with %q, putt at %q %v", wk.f.Play(), program, v, ok)
	}
}

// With no site, a game home as another program's row still starts from the floor, by its row.
func TestWithNoSiteARowGameStartsFromTheFloor(t *testing.T) {
	w := moved(t, withPutt)
	w.app.Net.Site = "http://127.0.0.1:9"
	wk := w.floor(80, 24)
	wk.until("the floor", func(s string) bool { return strings.Contains(s, "putt(6)") })
	wk.press(engine.KeyEnter)
	wk.until("a start", func(string) bool { return wk.f.Play() != "" })
	if program, _ := w.app.home("putt"); wk.f.Play() != "putt" || program != "merryround" {
		t.Errorf("wanted putt started with merryround, got %q with %q", wk.f.Play(), program)
	}
}

// Once the floor's read of the list has failed, Enter on a game home as another program's row
// starts it by its row at once: the list is not asked again, and the rows kept stay as they were.
func TestAfterTheListFailedARowGameStartsAtOnce(t *testing.T) {
	w := moved(t, withPutt)
	var mu sync.Mutex
	reads := 0
	site := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/etc/games.json" {
			mu.Lock()
			reads++
			mu.Unlock()
		}
		rw.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer site.Close()
	w.app.Net.Site = site.URL
	wk := w.floor(80, 24)
	wk.until("the list failed", func(s string) bool { return strings.Contains(s, "The arcade did not answer.") })
	wk.press(engine.KeyEnter)
	start := time.Now()
	wk.until("a start", func(string) bool { return wk.f.Play() != "" })
	if program, _ := w.app.home("putt"); wk.f.Play() != "putt" || program != "merryround" || time.Since(start) > 2*time.Second {
		t.Errorf("wanted putt started with merryround at once, got %q with %q after %v", wk.f.Play(), program, time.Since(start))
	}
	mu.Lock()
	defer mu.Unlock()
	if reads != 1 {
		t.Errorf("the list was read %d times, want once", reads)
	}
	if rows, _ := os.ReadFile(filepath.Join(w.app.Shelf.Dir(), "games", "merryround", "rows.json")); string(rows) != `["putt"]` {
		t.Errorf("the rows kept beside merryround = %s", rows)
	}
}
