package fetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// serve starts a local server that answers each path with what the map gives it: a body, or a
// status when the body is one of "404", "500". It plays the site and the releases at once.
func serve(t *testing.T, answers map[string]string) (Client, *[]string) {
	t.Helper()
	var agents []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agents = append(agents, r.Header.Get("User-Agent"))
		switch body, ok := answers[r.URL.Path]; {
		case !ok || body == "404":
			http.NotFound(w, r)
		case body == "500":
			http.Error(w, "broken", http.StatusInternalServerError)
		default:
			io.WriteString(w, body)
		}
	}))
	t.Cleanup(srv.Close)
	return Client{Site: srv.URL, Releases: srv.URL + "/usrgames", Agent: "tty1/test"}, &agents
}

const list = `{"schema": 1, "games": [{"name": "breakshot", "players": "2p net", "blurb": "Eight-ball pool.", "version": "v0.11.0"}, {"name": "rustwake", "players": "1p", "blurb": "Rogue machines."}]}`

func TestTheSitesListIsRead(t *testing.T) {
	c, agents := serve(t, map[string]string{"/etc/games.json": list})
	games, rows, err := c.Games(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(games) != 2 || games[0] != (Game{"breakshot", "2p net", "Eight-ball pool.", "v0.11.0"}) || games[1].Name != "rustwake" || rows != nil {
		t.Errorf("wanted breakshot and rustwake as the site lists them, and no rows, got %+v %+v", games, rows)
	}
	if len(*agents) != 1 || (*agents)[0] != "tty1/test" {
		t.Errorf("wanted tty1 to say who is asking, got %q", *agents)
	}
}

// manyGames returns the entries of a list of n games, each with a name of its own.
func manyGames(n int) string {
	var games []string
	for i := range n {
		games = append(games, fmt.Sprintf(`{"name": "game%d"}`, i))
	}
	return strings.Join(games, ",")
}

// A list may give rows beside its programs: each a game, and the program that holds it, in the
// order to print them. Whoever reads them holds them to the programs.
func TestTheListsRowsAreReadInTheirOrder(t *testing.T) {
	c, _ := serve(t, map[string]string{"/etc/games.json": `{"schema": 1, "games": [{"name": "merryround"}], "rows": [
		{"name": "round", "program": "merryround", "players": "1p", "blurb": "Three small games a day."},
		{"name": "ringroll", "program": "merryround", "players": "2p", "blurb": "Nine balls up a lane."}]}`})
	_, rows, err := c.Games(context.Background())
	want := []Row{{"round", "merryround", "1p", "Three small games a day."}, {"ringroll", "merryround", "2p", "Nine balls up a lane."}}
	if err != nil || len(rows) != 2 || rows[0] != want[0] || rows[1] != want[1] {
		t.Errorf("wanted the two rows in the list's order, got %+v and %v", rows, err)
	}
}

// As many games as a list may hold is a list like any other.
func TestAFullListIsRead(t *testing.T) {
	c, _ := serve(t, map[string]string{"/etc/games.json": `{"schema": 1, "games": [` + manyGames(MaxGames) + `]}`})
	if got, _, err := c.Games(context.Background()); err != nil || len(got) != MaxGames {
		t.Errorf("wanted %d games and no error, got %d and %v", MaxGames, len(got), err)
	}
}

func TestAListTty1CannotUseIsRefusedWhole(t *testing.T) {
	for what, body := range map[string]string{
		"no list where one should be":   "404",
		"a site that is broken":         "500",
		"text that is not JSON":         "<html>",
		"a list of a kind not known":    `{"schema": 2, "games": []}`,
		"a list of no kind":             `{"games": []}`,
		"a game with a path for a name": `{"schema": 1, "games": [{"name": "../etc"}]}`,
		"a game with a capital":         `{"schema": 1, "games": [{"name": "Rustwake"}]}`,
		"a game with no name":           `{"schema": 1, "games": [{"players": "1p"}]}`,
		"a list far too long":           `{"schema": 1, "games": [], "padding": "` + strings.Repeat("x", maxList) + `"}`,
		"a game named twice":            `{"schema": 1, "games": [{"name": "rustwake"}, {"name": "skyspear"}, {"name": "rustwake"}]}`,
		"more games than a list holds":  `{"schema": 1, "games": [` + manyGames(MaxGames+1) + `]}`,
		"more rows than a list holds":   `{"schema": 1, "games": [], "rows": [` + manyGames(MaxGames+1) + `]}`,
	} {
		c, _ := serve(t, map[string]string{"/etc/games.json": body})
		games, rows, err := c.Games(context.Background())
		if !errors.Is(err, ErrAnswer) || games != nil || rows != nil {
			t.Errorf("%s: wanted %v and no games, got %v, %v and %v", what, ErrAnswer, games, rows, err)
		}
		// Too long is refused for being too long, not for whatever its first megabyte happens to say.
		if what == "a list far too long" && !strings.Contains(err.Error(), "more than") {
			t.Errorf("%s: wanted it refused for its size, got %v", what, err)
		}
	}
}

func TestTheNewestReleaseIsAskedOfItsRepository(t *testing.T) {
	c, _ := serve(t, map[string]string{
		"/usrgames/rustwake.6/releases/latest/download/manifest.json":     `{"schema": 1}`,
		"/usrgames/rustwake.6/releases/latest/download/manifest.json.sig": "a signature",
		"/usrgames/nosig.6/releases/latest/download/manifest.json":        `{"schema": 1}`,
		"/usrgames/broken.6/releases/latest/download/manifest.json":       "500",
		"/usrgames/huge.6/releases/latest/download/manifest.json":         strings.Repeat("x", maxManifest+1),
		"/usrgames/rustwake.6/releases/download/v1.0.0/rustwake.tar.gz":   "the archive",
		"/usrgames/tty1/releases/latest/download/manifest.json":           `{"schema": 1, "name": "tty1"}`,
		"/usrgames/tty1/releases/latest/download/manifest.json.sig":       "tty1's signature",
		// A game's own repository is private and answers nothing; only its release repository does.
		"/usrgames/skyspear/releases/latest/download/manifest.json": `{"schema": 1}`,
	})
	manifest, sig, err := c.Newest(context.Background(), "rustwake")
	if err != nil || string(manifest) != `{"schema": 1}` || string(sig) != "a signature" {
		t.Errorf("wanted the manifest and its signature as served, got %q, %q and %v", manifest, sig, err)
	}
	// tty1's own releases stay in its own repository.
	if manifest, sig, err := c.Newest(context.Background(), "tty1"); err != nil || string(sig) != "tty1's signature" || !strings.Contains(string(manifest), "tty1") {
		t.Errorf("wanted tty1's own release from usrgames/tty1, got %q, %q and %v", manifest, sig, err)
	}
	for name, want := range map[string]error{"skyspear": ErrNoRelease, "nosig": ErrAnswer, "broken": ErrAnswer, "huge": ErrAnswer} {
		m, s, err := c.Newest(context.Background(), name)
		if !errors.Is(err, want) || m != nil || s != nil {
			t.Errorf("%s: wanted %v and nothing else, got %v, %q, %q", name, want, err, m, s)
		}
		if name == "huge" && !strings.Contains(err.Error(), "more than") {
			t.Errorf("%s: wanted it refused for its size, got %v", name, err)
		}
	}

	body, err := c.File(context.Background(), "rustwake", "v1.0.0", "rustwake.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(body)
	body.Close()
	if string(got) != "the archive" {
		t.Errorf("wanted the archive as served, got %q", got)
	}
	if _, err := c.File(context.Background(), "rustwake", "v1.0.0", "missing.tar.gz"); !errors.Is(err, ErrAnswer) {
		t.Errorf("a file the release does not hold: wanted %v, got %v", ErrAnswer, err)
	}
}

func TestNoNetworkIsSaidAsNoNetwork(t *testing.T) {
	c, _ := serve(t, nil)
	srv := httptest.NewServer(http.NotFoundHandler())
	c.Site, c.Releases = srv.URL, srv.URL
	srv.Close()
	if _, _, err := c.Games(context.Background()); !errors.Is(err, ErrUnreachable) {
		t.Errorf("the list: wanted %v, got %v", ErrUnreachable, err)
	}
	if _, _, err := c.Newest(context.Background(), "rustwake"); !errors.Is(err, ErrUnreachable) {
		t.Errorf("a release: wanted %v, got %v", ErrUnreachable, err)
	}
	if _, err := c.File(context.Background(), "rustwake", "v1.0.0", "x"); !errors.Is(err, ErrUnreachable) {
		t.Errorf("a file: wanted %v, got %v", ErrUnreachable, err)
	}
}

// GitHub hands a download on to another of its hosts, so tty1 follows redirects. It does not
// follow one out of https, and it does not follow them for ever.
func TestARequestMadeInPrivateIsNotFinishedInTheOpen(t *testing.T) {
	req := func(address string) *http.Request {
		u, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Request{URL: u}
	}
	for _, tt := range []struct {
		what, from, to string
		ok             bool
	}{
		{"https to https on another host", "https://github.com/a", "https://objects.githubusercontent.com/b", true},
		{"http to http, as a test's own server does", "http://127.0.0.1:1/a", "http://127.0.0.1:1/b", true},
		{"https to http", "https://github.com/a", "http://github.com/a", false},
		{"https to a file", "https://github.com/a", "file:///etc/passwd", false},
	} {
		if err := redirect(req(tt.to), []*http.Request{req(tt.from)}); (err == nil) != tt.ok {
			t.Errorf("%s: wanted it followed: %v, got %v", tt.what, tt.ok, err)
		}
	}
	via := make([]*http.Request, 10)
	for i := range via {
		via[i] = req("https://github.com/a")
	}
	if redirect(req("https://github.com/b"), via) == nil {
		t.Error("wanted the eleventh redirect in a row refused")
	}
}

func TestOnlyAPlainNameGoesIntoAnAddress(t *testing.T) {
	for _, name := range []string{"rustwake", "skyspear", "tty1", "a", "game2"} {
		if !Name(name) {
			t.Errorf("%q: wanted it taken for a name", name)
		}
	}
	for _, name := range []string{"", "Rustwake", "1up", "rust-wake", "rust_wake", "rust wake", "rust/wake", "../rustwake", ".", "rustwake.git", "rustwake?x=1", "rüstwake", strings.Repeat("a", 41)} {
		if Name(name) {
			t.Errorf("%q: wanted it refused as a name", name)
		}
	}
}

// A game's still is asked of the site at the one place it pins them, and no more of it is read
// than a still can weigh. A name that is no game's goes into no address.
func TestAGamesStillIsAskedOfTheSiteAndCapped(t *testing.T) {
	c, _ := serve(t, map[string]string{
		"/media/putt/putt.png": "a still",
		"/media/huge/huge.png": strings.Repeat("x", MaxPicture+1),
	})
	if got, err := c.Picture(context.Background(), "putt"); err != nil || string(got) != "a still" {
		t.Errorf("wanted the still as served, got %q and %v", got, err)
	}
	if got, err := c.Picture(context.Background(), "huge"); !errors.Is(err, ErrAnswer) || got != nil {
		t.Errorf("a still over the cap: wanted %v and nothing, got %d bytes and %v", ErrAnswer, len(got), err)
	}
	if _, err := c.Picture(context.Background(), "gone"); err == nil {
		t.Error("a still the site does not have: wanted an error")
	}
	if _, err := c.Picture(context.Background(), "../etc"); !errors.Is(err, ErrAnswer) {
		t.Errorf("a name that is no game's: wanted %v, got %v", ErrAnswer, err)
	}
}
