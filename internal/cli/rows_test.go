package cli

import (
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

// merryround publishes a release of merryround, a program of several games, with its manual
// page: its program says its version and what it was handed.
func merryround(t *testing.T, w *world, version string) {
	t.Helper()
	program := "#!/bin/sh\necho \"merryround " + version + " $*\"\n"
	w.publish("merryround", version, rel{archive: pack(t, entry{name: "./merryround", body: program}, entry{name: "./merryround.6", body: ".TH MERRYROUND 6\n"})})
}

// rowsWorld is a world signed in as kyro whose site lists withRows, with rustwake released and
// merryround installed.
func rowsWorld(t *testing.T) (*world, *fakeArcade) {
	t.Helper()
	w, f := signedInAs(t, "kyro")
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

// A list without rows is every list a site gave before them: ls prints it as it always has, and
// signed in it asks the arcade nothing.
func TestAListWithoutRowsPrintsAsToday(t *testing.T) {
	w, f := signedInAs(t, "kyro")
	w.publish("rustwake", "v0.1.0", rel{})
	if status, _, errs := w.run("install", "rustwake"); status != 0 {
		t.Fatal(errs)
	}
	const today = "breakshot(6)  1p  no release yet  A game called breakshot.\nrustwake(6)   1p  v0.1.0          A game called rustwake.\n"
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

	want := "rustwake(6)   1p      not installed, v0.3.1 is out  Clear the plant.\n" +
		"breakshot(6)  2p net  no release yet                Eight-ball pool, alone or online.\n" +
		"round(6)      1p      v0.1.0                        Three small games a day, the same for everyone, and one score to share.\n" +
		"ringroll(6)   2p      v0.1.0                        Nine balls up a lane into the rings.\n"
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
	f.board = map[string]any{"day": "2026-12-09", "board": []any{place(1, "ana", 12)}, "you": place(3, "kyro", 30)}
	f.boards["round"] = map[string]any{"day": "2026-12-09", "board": []any{place(1, "ana", 95), place(2, "kyro", 70)}, "you": place(2, "kyro", 70)}
	f.boards["ringroll"] = map[string]any{"day": "2026-12-09", "board": []any{place(1, "ana", 310)}, "you": place(2, "kyro", 240)}
	// Out of order, with a stamp tty1 does not know and one the game does not have: the marks
	// are played, par and ace, of those the game has.
	f.stamps = map[string]any{
		"has":   map[string]any{"breakshot": []string{"played", "par", "ace"}, "round": []string{"ace", "sparkle", "played", "par"}, "ringroll": []string{"played"}},
		"yours": []any{stamp("round", "played"), stamp("round", "par"), stamp("round", "sparkle"), stamp("ringroll", "played"), stamp("ringroll", "ace")},
	}
	f.mu.Unlock()

	want := "rustwake(6)   1p      not installed, v0.3.1 is out                            Clear the plant.\n" +
		"breakshot(6)  2p net  no release yet                best 12   yours 30   ○○○  Eight-ball pool, alone or online.\n" +
		"round(6)      1p      v0.1.0                        best 95   yours 70   ●●○  Three small games a day, the same for everyone, and one score to share.\n" +
		"ringroll(6)   2p      v0.1.0                        best 310  yours 240  ●    Nine balls up a lane into the rings.\n"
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
		if status != 0 || errs != "" || strings.ContainsAny(out, "●○") || !strings.Contains(out, "round(6)      1p      v0.1.0                        best 95  Three small games") {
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
	if status != 0 || out != "round(6)  1p  not installed, v0.1.0 is out  Three a day.\n" || errs != want || len(acted(out+errs)) != 0 {
		t.Errorf("ls = %d\n%q\n%q\nwant round alone, and\n%q", status, out, errs, want)
	}
	// A row left out leads nowhere: ringroll is asked for as a program of its own, which has no release.
	if status, _, errs := w.run("install", "ringroll"); status != 1 || errs != "ringroll has no release yet, so there is nothing to bring home\n" {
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
	if status, out, errs := w.run("install", "ringroll"); status != 0 || out != "merryround v0.1.0 is home. Start it with: tty1 run ringroll\n" || errs != "" {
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
	standInMan(t)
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
		{[]string{"man", "ringroll"}, "man was handed " + filepath.Join(w.app.Shelf.Dir(), "games", "merryround", "merryround.6") + "\nit begins: .TH MERRYROUND 6\n"},
	} {
		if status, out, errs := w.run(tt.args...); status != 0 || out != tt.want || errs != "" {
			t.Errorf("%v = %d %q %q, want %q", tt.args, status, out, errs, tt.want)
		}
	}
	if want := []string{"merryround", "merryround", "merryround", "merryround", "man"}; !slices.Equal(named, want) {
		t.Errorf("the programs were named %q, want %q", named, want)
	}
	for _, args := range [][]string{{"run", "breakshot"}, {"man", "breakshot"}} {
		if status, _, errs := w.run(args...); status != 1 || !strings.Contains(errs, "breakshot is not installed") {
			t.Errorf("%v = %d %q, want breakshot not installed", args, status, errs)
		}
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
	if status, _, errs := w.run("run", "ringroll"); status != 1 || errs != "ringroll is not installed. Bring it home with: tty1 install ringroll\n" {
		t.Errorf("run ringroll with no rows kept = %d %q", status, errs)
	}
	if status, out, errs := w.run("install", "ringroll"); status != 0 || out != "merryround v0.1.0 is already here.\n" {
		t.Errorf("install ringroll = %d %q %q", status, out, errs)
	}
	if _, out, _ := w.run("run", "ringroll"); out != "merryround v0.1.0 ringroll\n" {
		t.Errorf("run ringroll = %q", out)
	}

	merryround(t, w, "v0.2.0")
	delete(w.files, "/etc/games.json")
	if status, out, errs := w.run("update", "ringroll"); status != 0 || out != "merryround is now v0.2.0, up from v0.1.0.\n" || !strings.Contains(errs, "could not read the list of games") {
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
