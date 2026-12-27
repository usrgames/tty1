package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"usr.games/tty1/internal/fetch"
	"usr.games/tty1/internal/release/releasetest"
	"usr.games/tty1/internal/shelf"
)

// world is everything tty1 touches, made for one test: a studio with its own keys, one local
// server that plays both the site and GitHub's releases, a shelf in a temporary folder, and a
// tty1 wired to them. The check of a release is the real one, against the test's studio.
type world struct {
	t      *testing.T
	studio *releasetest.Studio
	files  map[string][]byte // what the server answers, by path
	app    *App
	out    bytes.Buffer
	err    bytes.Buffer
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, studio: releasetest.New(t), files: map[string][]byte{}}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, ok := w.files[r.URL.Path]
		if !ok {
			http.NotFound(rw, r)
			return
		}
		rw.Write(body)
	}))
	t.Cleanup(srv.Close)
	games, err := shelf.At(filepath.Join(t.TempDir(), "tty1"))
	if err != nil {
		t.Fatal(err)
	}
	self := filepath.Join(t.TempDir(), shelf.File("tty1"))
	if err := os.WriteFile(self, []byte("the tty1 that is running"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.app = &App{
		Out: &w.out, Err: &w.err,
		Shelf:   games,
		Net:     fetch.Client{Site: srv.URL, Releases: srv.URL + "/usrgames"},
		Signers: w.studio.Signers,
		Now:     time.Now,
		OS:      machine(), Arch: "amd64",
		Version: "v1.0.0", Released: true, Self: self,
		// A test cannot give its own process away, so the game is run and its words kept.
		Exec: func(program string, args, env []string) error {
			cmd := exec.Command(program, args[1:]...)
			cmd.Stdout = &w.out
			cmd.Env = env
			return cmd.Run()
		},
	}
	w.list("breakshot", "rustwake")
	return w
}

// list makes the site list these games.
func (w *world) list(names ...string) {
	var games []string
	for _, n := range names {
		games = append(games, fmt.Sprintf(`{"name": %q, "players": "1p", "blurb": "A game called %s."}`, n, n))
	}
	w.files["/etc/games.json"] = []byte(`{"schema": 1, "games": [` + strings.Join(games, ",") + `]}`)
}

// unfit puts back on one line what fit broke over several, for a test that reads the words and
// not the lines. TestEveryLineFits holds the lines.
func unfit(s string) string { return strings.ReplaceAll(s, "\n", " ") }

// run runs tty1 with a command line and returns its exit status and what it printed.
func (w *world) run(args ...string) (status int, out, errs string) {
	w.t.Helper()
	w.out.Reset()
	w.err.Reset()
	status = w.app.Run(context.Background(), args)
	return status, w.out.String(), w.err.String()
}

// entry is a file in an archive made for a test.
type entry struct {
	name, body string
	kind       byte
	link       string
}

// pack returns the archive a release's is: a script in it is a program on every system, under the
// name the system's programs have.
func pack(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		if e.kind == 0 && programName.MatchString(e.name) {
			e.name, e.body = shelf.File(e.name), program(t, e.body)
		}
		h := &tar.Header{Name: e.name, Typeflag: e.kind, Linkname: e.link, Mode: 0o755, Size: int64(len(e.body))}
		if e.kind == 0 {
			h.Typeflag = tar.TypeReg
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(e.body))
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// rel is a release to publish, and how it differs from a good one. The zero value of each field
// is the good release: the right name in the manifest, signed by the studio, with an archive for
// the test's machine holding the program, which says its name, its version and what it was told.
type rel struct {
	manifestName string              // "" means the name it is published under
	signer       *releasetest.Studio // nil means the world's studio
	archive      []byte              // nil means a good archive
	served       []byte              // nil means the archive the manifest names is the one served
	os           string              // "" means the world's
	schema       int                 // 0 means 1
}

// publish makes name's newest release be version, as r says.
func (w *world) publish(name, version string, r rel) {
	w.t.Helper()
	if r.manifestName == "" {
		r.manifestName = name
	}
	if r.signer == nil {
		r.signer = w.studio
	}
	if r.os == "" {
		r.os = machine()
	}
	if r.schema == 0 {
		r.schema = 1
	}
	if r.archive == nil {
		program := fmt.Sprintf("#!/bin/sh\necho \"%s %s $*\"\n", name, version)
		r.archive = pack(w.t, entry{name: "./", kind: tar.TypeDir}, entry{name: "./LICENSE", body: "MIT\n"}, entry{name: "./" + name, body: program})
	}
	if r.served == nil {
		r.served = r.archive
	}
	sum := sha256.Sum256(r.archive)
	file := name + "_" + r.os + "_amd64.tar.gz"
	manifest := []byte(fmt.Sprintf(`{"schema": %d, "name": %q, "version": %q, "files": [{"name": %q, "size": %d, "sha256": %q, "os": %q, "arch": "amd64"}]}`,
		r.schema, r.manifestName, version, file, len(r.archive), hex.EncodeToString(sum[:]), r.os))
	repo := name + ".6"
	if name == "tty1" {
		repo = name
	}
	base := "/usrgames/" + repo + "/releases/"
	w.files[base+"latest/download/manifest.json"] = manifest
	w.files[base+"latest/download/manifest.json.sig"] = r.signer.Sign(manifest)
	w.files[base+"download/"+version+"/"+file] = r.served
}

// clean reports what is on the shelf besides whole games: nothing may be left half done.
func (w *world) clean() {
	w.t.Helper()
	left, _ := os.ReadDir(filepath.Join(w.app.Shelf.Dir(), "staging"))
	for _, e := range left {
		w.t.Errorf("wanted nothing left in staging, found %s", e.Name())
	}
}

func TestAGameIsBroughtHomeStartedAndKeptCurrent(t *testing.T) {
	w := newWorld(t)
	w.publish("tty1", "v1.0.0", rel{}) // tty1's own release, the one it runs, as GitHub always has
	w.publish("rustwake", "v0.1.0", rel{})

	ls := func(rustwake string) string {
		return "GAME          PLAYERS  HOME" + strings.Repeat(" ", max(len(rustwake), len("no release yet"))-2) + "ABOUT\n" +
			fmt.Sprintf("breakshot(6)  1p       %-*s  A game called breakshot.\n", max(len(rustwake), len("no release yet")), "no release yet") +
			fmt.Sprintf("rustwake(6)   1p       %-*s  A game called rustwake.\n", max(len(rustwake), len("no release yet")), rustwake)
	}
	if status, out, errs := w.run("ls"); status != 0 || out != ls("no") {
		t.Fatalf("ls before anything is installed = %d\n%s%s\nwant\n%s", status, out, errs, ls("no"))
	}
	if status, out, errs := w.run("install", "rustwake"); status != 0 || out != "rustwake is home. Start it with: tty1 rustwake\n" || errs != "Bringing rustwake home...\n" {
		t.Fatalf("install = %d %q %q", status, out, errs)
	}
	w.clean()
	if status, out, errs := w.run("run", "rustwake", "--fast", "two words"); status != 0 || out != "rustwake v0.1.0 --fast two words\n" {
		t.Errorf("run: wanted the game started with what followed its name, got %d: %q %s", status, out, errs)
	}
	if status, out, _ := w.run("install", "rustwake"); status != 0 || out != "rustwake v0.1.0 is already here.\n" {
		t.Errorf("install again: wanted to be told it is already here, got %d: %q", status, out)
	}
	if status, out, errs := w.run("ls"); status != 0 || out != ls("yes") {
		t.Errorf("ls once it is current = %d\n%s%s\nwant\n%s", status, out, errs, ls("yes"))
	}

	w.publish("rustwake", "v0.2.0", rel{})
	if status, out, errs := w.run("ls"); status != 0 || out != ls("yes, a newer one is out") {
		t.Errorf("ls with a newer release out = %d\n%s%s\nwant\n%s", status, out, errs, ls("yes, a newer one is out"))
	}
	if status, out, errs := w.run("update"); status != 0 || !strings.HasPrefix(out, "rustwake is now v0.2.0, up from v0.1.0.\n") || !strings.HasPrefix(errs, "Bringing rustwake home...\n") {
		t.Fatalf("update: status %d\n%s%s", status, out, errs)
	}
	w.clean()
	if _, out, _ := w.run("run", "rustwake"); out != "rustwake v0.2.0 \n" {
		t.Errorf("run after the update: wanted the new program, got %q", out)
	}
	// What was unpacked is exactly what the archive held, and the manifest that vouched for it.
	entries, _ := os.ReadDir(filepath.Join(w.app.Shelf.Dir(), "games", "rustwake"))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if strings.Join(names, " ") != "LICENSE manifest.json "+shelf.File("rustwake") {
		t.Errorf("wanted the licence, the manifest and the program in the game's folder, got %v", names)
	}
}

// Every way an install has to stop. Each time: tty1 says so and fails, the game that was there is
// as it was, and nothing is left half done.
func TestAnInstallStopsBeforeAnythingIsPutInPlace(t *testing.T) {
	good := func(w *world) []byte {
		return pack(w.t, entry{name: "rustwake", body: "#!/bin/sh\necho forged\n"})
	}
	for _, tt := range []struct {
		what    string
		publish func(w *world)
		says    string
	}{
		{"a release signed by someone else", func(w *world) { w.publish("rustwake", "v0.2.0", rel{signer: releasetest.New(w.t)}) }, "does not check out"},
		{"the studio's manifest of another program", func(w *world) { w.publish("rustwake", "v0.2.0", rel{manifestName: "breakshot"}) }, "does not check out"},
		{"a manifest of a kind not known", func(w *world) { w.publish("rustwake", "v0.2.0", rel{schema: 2}) }, "does not check out"},
		{"a version that is none", func(w *world) { w.publish("rustwake", "latest", rel{}) }, "not a version"},
		{"an older release where the newest should be", func(w *world) { w.publish("rustwake", "v0.0.9", rel{}) }, "does not go back"},
		{"a pre-release of what is installed", func(w *world) { w.publish("rustwake", "v0.1.0-rc.1", rel{}) }, "does not go back"},
		{"no build for this machine", func(w *world) { w.publish("rustwake", "v0.2.0", rel{os: "darwin"}) }, "no build for " + machine()},
		{"an archive other than the one the manifest names", func(w *world) { w.publish("rustwake", "v0.2.0", rel{served: good(w)}) }, "not what the release names"},
		{"an archive cut short on the way", func(w *world) {
			a := pack(w.t, entry{name: "rustwake", body: strings.Repeat("x", 5000)})
			w.publish("rustwake", "v0.2.0", rel{archive: a, served: a[:len(a)/2]})
		}, "not what the release names"},
		{"an archive with more after it", func(w *world) {
			a := pack(w.t, entry{name: "rustwake", body: "x"})
			w.publish("rustwake", "v0.2.0", rel{archive: a, served: append(bytes.Clone(a), "more"...)})
		}, "not what the release names"},
		{"a release whose archive is missing", func(w *world) {
			w.publish("rustwake", "v0.2.0", rel{})
			delete(w.files, "/usrgames/rustwake.6/releases/download/v0.2.0/rustwake_"+machine()+"_amd64.tar.gz")
		}, "does not hold it"},
		{"a signed archive that reaches out of its folder", func(w *world) {
			w.publish("rustwake", "v0.2.0", rel{archive: pack(w.t, entry{name: "rustwake", body: "x"}, entry{name: "../escaped", body: "x"})})
		}, "not a plain file name"},
		{"a signed archive holding a link", func(w *world) {
			w.publish("rustwake", "v0.2.0", rel{archive: pack(w.t, entry{name: "rustwake", body: "x"}, entry{name: "way-out", kind: tar.TypeSymlink, link: "/"})})
		}, "not a plain file"},
		{"a signed archive without the program", func(w *world) {
			w.publish("rustwake", "v0.2.0", rel{archive: pack(w.t, entry{name: "LICENSE", body: "MIT\n"})})
		}, "holds no program named rustwake"},
	} {
		for _, command := range []string{"install", "update"} {
			w := newWorld(t)
			w.publish("rustwake", "v0.1.0", rel{})
			if status, _, errs := w.run("install", "rustwake"); status != 0 {
				t.Fatalf("%s: the first install: %s", tt.what, errs)
			}
			tt.publish(w)
			status, out, errs := w.run(command, "rustwake")
			if status != 1 || !strings.Contains(unfit(errs), tt.says) {
				t.Errorf("%s, on %s: wanted it to fail saying %q, got %d: %s%s", tt.what, command, tt.says, status, out, errs)
			}
			if v, _ := w.app.Shelf.Version("rustwake"); v != "v0.1.0" {
				t.Errorf("%s, on %s: wanted v0.1.0 still installed, got %q", tt.what, command, v)
			}
			if _, out, _ := w.run("run", "rustwake"); out != "rustwake v0.1.0 \n" {
				t.Errorf("%s, on %s: wanted the game that was there to run as before, got %q", tt.what, command, out)
			}
			w.clean()
			if _, err := os.Lstat(filepath.Join(w.app.Shelf.Dir(), "escaped")); err == nil {
				t.Errorf("%s, on %s: a file was written outside the game's folder", tt.what, command)
			}
		}
	}
}

// listAt makes the site list one game, at the release it names.
func (w *world) listAt(name, version string) {
	w.files["/etc/games.json"] = []byte(fmt.Sprintf(`{"schema": 1, "games": [{"name": %q, "players": "1p", "blurb": "A game.", "version": %q}]}`, name, version))
}

func TestNoReleaseOlderThanTheListIsTaken(t *testing.T) {
	w := newWorld(t)
	w.publish("rustwake", "v0.1.0", rel{})
	w.listAt("rustwake", "v0.2.0")
	if status, _, errs := w.run("install", "rustwake"); status != 1 || !strings.Contains(unfit(errs), "older than the v0.2.0 the list of games names") {
		t.Errorf("wanted a first install of a release older than the list refused, got %d: %s", status, errs)
	}
	if v, ok := w.app.Shelf.Version("rustwake"); ok {
		t.Errorf("wanted nothing installed, got %s", v)
	}

	for _, listed := range []string{"v0.1.0", "v0.0.9"} {
		w := newWorld(t)
		w.publish("rustwake", "v0.1.0", rel{})
		w.listAt("rustwake", listed)
		if status, _, errs := w.run("install", "rustwake"); status != 0 || errs != "Bringing rustwake home...\n" {
			t.Errorf("listed at %s: wanted v0.1.0 installed without a word, got %d: %s", listed, status, errs)
		}
	}

	// Newer than what is installed is not enough: an update below the list is refused too.
	w = newWorld(t)
	w.publish("rustwake", "v0.1.0", rel{})
	if status, _, errs := w.run("install", "rustwake"); status != 0 {
		t.Fatalf("the first install: %s", errs)
	}
	w.publish("rustwake", "v0.2.0", rel{})
	w.listAt("rustwake", "v0.3.0")
	if status, _, errs := w.run("update", "rustwake"); status != 1 || !strings.Contains(errs, "older than the v0.3.0") {
		t.Errorf("wanted an update below the list refused, got %d: %s", status, errs)
	}
	if v, _ := w.app.Shelf.Version("rustwake"); v != "v0.1.0" {
		t.Errorf("wanted v0.1.0 still installed, got %q", v)
	}

	// A list that does not name the game, or names no version of it, is as no floor.
	for _, list := range []func(w *world){
		func(w *world) { w.listAt("breakshot", "v9.0.0") },
		func(w *world) { w.listAt("rustwake", "") },
	} {
		w := newWorld(t)
		w.publish("rustwake", "v0.1.0", rel{})
		list(w)
		if status, _, errs := w.run("install", "rustwake"); status != 0 || errs != "Bringing rustwake home...\n" {
			t.Errorf("wanted v0.1.0 installed without a word, got %d: %s", status, errs)
		}
	}

	// Without the list the install goes ahead, since the signature still holds, and says so.
	w = newWorld(t)
	w.publish("rustwake", "v0.1.0", rel{})
	delete(w.files, "/etc/games.json")
	if status, _, errs := w.run("install", "rustwake"); status != 0 || !strings.Contains(unfit(errs), "could not check that rustwake v0.1.0 is the newest release") {
		t.Errorf("wanted v0.1.0 installed, with a word that it could not be checked, got %d: %s", status, errs)
	}
}

func TestWhatCannotBeAGameIsNotAskedFor(t *testing.T) {
	w := newWorld(t)
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked++ }))
	defer srv.Close()
	w.app.Net.Site, w.app.Net.Releases = srv.URL, srv.URL
	for _, name := range []string{"tty1", "arcade", "relay", "../etc", "Rustwake", "rust wake", "rustwake/../../x", ""} {
		for _, command := range []string{"install", "update", "run"} {
			if status, _, errs := w.run(command, name); status != 1 || errs == "" {
				t.Errorf("%s %q: wanted it refused with a reason, got %d: %s", command, name, status, errs)
			}
		}
	}
	if asked != 0 {
		t.Errorf("wanted nothing asked of the network for names that cannot be games, got %d requests", asked)
	}

	// A name is never a path. A program lying beside the games, where a name with a way up in
	// it would lead, is not started.
	outside := filepath.Join(w.app.Shelf.Dir(), "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(outside, "outside"), []byte("#!/bin/sh\necho started\n"), 0o755)
	os.WriteFile(filepath.Join(outside, "manifest.json"), []byte(`{"schema": 1, "name": "outside", "version": "v1.0.0"}`), 0o644)
	if status, out, errs := w.run("run", "../outside"); status != 1 || out != "" || !strings.Contains(errs, "not the name of a game") {
		t.Errorf("run ../outside: wanted it refused as no name of a game and nothing started, got %d: %q %s", status, out, errs)
	}
}

// Keeping a game current is not bringing it home: a game that is not installed is left alone.
func TestUpdateDoesNotInstall(t *testing.T) {
	w := newWorld(t)
	w.publish("tty1", "v1.0.0", rel{}) // tty1's own release, the one it runs, as GitHub always has
	w.publish("rustwake", "v0.1.0", rel{})
	if status, _, errs := w.run("update", "rustwake"); status != 1 || errs != "rustwake is not installed. tty1 install rustwake brings it home.\n" {
		t.Errorf("update of a game not installed: wanted to be told how to install it, got %d: %s", status, errs)
	}
	if _, installed := w.app.Shelf.Version("rustwake"); installed {
		t.Error("wanted nothing installed by an update")
	}
	if status, out, errs := w.run("update"); status != 0 || strings.Contains(out+errs, "rustwake") {
		t.Errorf("update with nothing installed: wanted no word of rustwake, got %d: %s%s", status, out, errs)
	}
}

func TestWithNoNetworkWhatIsInstalledStillShowsAndRuns(t *testing.T) {
	w := newWorld(t)
	w.publish("rustwake", "v0.1.0", rel{})
	if status, _, errs := w.run("install", "rustwake"); status != 0 {
		t.Fatal(errs)
	}
	dead := httptest.NewServer(http.NotFoundHandler())
	w.app.Net.Site, w.app.Net.Releases = dead.URL, dead.URL
	dead.Close()

	// With no list there is no one to play or blurb to show, so those columns take no room.
	if status, out, errs := w.run("ls"); status != 0 || out != "GAME         HOME\nrustwake(6)  yes, newest unknown\n" || !strings.Contains(errs, "could not be reached") {
		t.Errorf("ls: wanted what is installed, and to be told the list could not be read, got %d\n%s%s", status, out, errs)
	}
	for _, args := range [][]string{{"run", "rustwake"}, {"rustwake"}} {
		if status, out, _ := w.run(args...); status != 0 || out != "rustwake v0.1.0 \n" {
			t.Errorf("%v: wanted the game started with no network, got %d: %q", args, status, out)
		}
	}
	for _, command := range [][]string{{"install", "breakshot"}, {"update", "rustwake"}, {"update"}} {
		if status, _, errs := w.run(command...); status != 1 || !strings.Contains(errs, "could not be reached") {
			t.Errorf("%v: wanted it to fail saying the network could not be reached, got %d: %s", command, status, errs)
		}
	}
	// With nothing installed there is nothing to show.
	empty := newWorld(t)
	empty.app.Net.Site = dead.URL
	if status, _, _ := empty.run("ls"); status != 1 {
		t.Errorf("ls with no network and nothing installed: wanted it to fail, got %d", status)
	}
}

func TestAGameInstalledAndNoLongerListedIsStillShown(t *testing.T) {
	w := newWorld(t)
	w.publish("rustwake", "v0.1.0", rel{})
	w.run("install", "rustwake")
	w.list("breakshot")
	if status, out, _ := w.run("ls"); status != 0 || !strings.Contains(out, "rustwake(6)") || !strings.Contains(out, "no longer on the list") {
		t.Errorf("wanted rustwake shown as installed though the list dropped it, got %d\n%s", status, out)
	}
}

// The list is the site's word and no more. Whatever it says is printed as words: nothing in it
// may move the cursor or change a colour in the player's terminal.
func TestTheListIsPrintedAsWordsOnly(t *testing.T) {
	w := newWorld(t)
	w.files["/etc/games.json"] = []byte(`{"schema": 1, "games": [{"name": "rustwake", "players": "1p\u001b[2J\u009b2J", "blurb": "Clear\u001b[31m the\u0007 plant.\r\nsecond\u2028 line\u202e"}]}`)
	status, out, _ := w.run("ls")
	if status != 0 || len(acted(out)) != 0 || strings.Count(out, "\n") != 2 || !strings.Contains(out, "Clear[31m the plant.second line") {
		t.Errorf("wanted the heading and one line of words, got %d: %q", status, out)
	}
}

func TestTty1ReplacesItselfWholeOrNotAtAll(t *testing.T) {
	read := func(w *world) string {
		b, err := os.ReadFile(w.app.Self)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	// A tty1 that says its version when asked for it alone, and fails otherwise. It also needs what
	// tty1's environment holds for the system's loader, as a build for glibc does under nix-ld.
	saying := func(version string) string {
		return "#!/bin/sh\ntest \"$*\" = --version && test \"$NIX_LD\" = /the/loader && echo tty1 " + version + "\n"
	}
	// tty1's archive as the release workflow packs it: the folder itself, then the licence, the
	// notices, the program and its manual page. Only the program is kept.
	archive := func(program string) []byte {
		return pack(t, entry{name: "./", kind: tar.TypeDir}, entry{name: "./LICENSE", body: "MIT\n"}, entry{name: "./NOTICES", body: "glonk.dev\n"},
			entry{name: "./tty1", body: program}, entry{name: "./tty1.1", body: ".TH TTY1 1\n"})
	}
	newer := func(w *world, version string, r rel) {
		if r.archive == nil {
			r.archive = archive(saying(version))
		}
		w.publish("tty1", version, r)
		w.app.Environ = []string{"NIX_LD=/the/loader"}
	}

	w := newWorld(t)
	// A tty1 from a release knows there is one, so an answer of none is said to be wrong.
	if status, out, errs := w.run("update"); status != 1 || !strings.Contains(errs, "has no release, though this one came from a release") || read(w) != "the tty1 that is running" {
		t.Errorf("with no release of tty1: wanted it left alone and the answer called wrong, got %d: %s%s", status, out, errs)
	}
	newer(w, "v1.0.0", rel{})
	if status, out, _ := w.run("update"); status != 0 || !strings.Contains(out, "tty1 v1.0.0 is current") || read(w) != "the tty1 that is running" {
		t.Errorf("with the same release out: wanted it left alone and said to be current, got %d: %s", status, out)
	}
	// A new tty1 that runs here and says the version its release names is moved in.
	newer(w, "v1.1.0", rel{})
	if status, out, errs := w.run("update"); status != 0 || !strings.Contains(out, "tty1 is now v1.1.0, up from v1.0.0") || read(w) != program(t, saying("v1.1.0")) {
		t.Fatalf("with a newer release out: wanted it replaced, got %d: %s%s and %q", status, out, errs, read(w))
	}
	if info, _ := os.Stat(w.app.Self); posix && info.Mode().Perm() != 0o755 {
		t.Errorf("wanted the new tty1 to be a program, got mode %o", info.Mode().Perm())
	}
	w.app.ClearOld() // as the next start does: on Windows the old one is still there
	if left, _ := os.ReadDir(filepath.Dir(w.app.Self)); len(left) != 1 {
		t.Errorf("wanted nothing left beside the new tty1, got %d entries in its folder", len(left))
	}
	w.clean()

	for _, tt := range []struct {
		what    string
		arrange func(w *world)
		status  int
		says    string
	}{
		{"an older release where the newest should be", func(w *world) { newer(w, "v0.9.0", rel{}) }, 1, "does not go back"},
		{"a release signed by someone else", func(w *world) { newer(w, "v2.0.0", rel{signer: releasetest.New(t)}) }, 1, "does not check out"},
		{"an archive other than the one named", func(w *world) { newer(w, "v2.0.0", rel{served: pack(t, entry{name: "tty1", body: "forged"})}) }, 1, "not what the release names"},
		{"an archive with no tty1 in it", func(w *world) { newer(w, "v2.0.0", rel{archive: pack(t, entry{name: "LICENSE", body: "MIT\n"})}) }, 1, "holds no tty1"},
		{"a tty1 that no release built", func(w *world) { newer(w, "v2.0.0", rel{}); w.app.Released = false }, 0, "was not installed from a release"},
		{"a tty1 that cannot tell its own version", func(w *world) { newer(w, "v2.0.0", rel{}); w.app.Version = "dev" }, 1, "cannot tell its own version"},
		{"a folder tty1 may not write in", func(w *world) {
			newer(w, "v2.0.0", rel{})
			os.Chmod(filepath.Dir(w.app.Self), 0o555)
			t.Cleanup(func() { os.Chmod(filepath.Dir(w.app.Self), 0o755) })
		}, 1, "left itself as it is"},
		// The new tty1 is run before it is moved in, and kept out unless it runs and says its
		// version. One whose loader this machine lacks cannot start, as one built for glibc on a
		// system without it.
		{"a new tty1 that cannot start here", func(w *world) { newer(w, "v2.0.0", rel{archive: archive("#!/no/such/loader\n")}) }, 1, "does not run on this machine"},
		{"a new tty1 that fails", func(w *world) {
			newer(w, "v2.0.0", rel{archive: archive("#!/bin/sh\necho tty1 v2.0.0\nexit 1\n")})
		}, 1, "does not run on this machine"},
		{"a new tty1 that says no version", func(w *world) { newer(w, "v2.0.0", rel{archive: archive("#!/bin/sh\necho tty1\n")}) }, 1, "does not run on this machine"},
		{"a new tty1 that says another version", func(w *world) { newer(w, "v2.0.0", rel{archive: archive(saying("v1.9.0"))}) }, 1, "does not run on this machine"},
		// The version is a word of its own: v2.0.0 is not said by a tty1 that says v2.0.0-rc1.
		{"a new tty1 that says a version that begins with it", func(w *world) {
			newer(w, "v2.0.0", rel{archive: archive(saying("v2.0.0-rc1"))})
		}, 1, "does not run on this machine"},
		// Stopped at 10 seconds; its answer would come at 30, from a shell whose sleep, left
		// behind, holds its output until then. tty1 waits a second for that output, not 20.
		{"a new tty1 that answers too late", func(w *world) {
			newer(w, "v2.0.0", rel{archive: archive("#!/bin/sh\n/bin/sleep 30\necho tty1 v2.0.0\n")})
		}, 1, "does not run on this machine"},
	} {
		if tt.what == "a folder tty1 may not write in" && (os.Geteuid() == 0 || !posix) {
			continue // root may write anywhere, and Windows has no mode for it: there is no such folder to try
		}
		w := newWorld(t)
		tt.arrange(w)
		start := time.Now()
		status, out, errs := w.run("update")
		if took := time.Since(start); took > 20*time.Second {
			t.Errorf("%s: wanted the update over soon after the new tty1's 10 seconds, took %v", tt.what, took)
		}
		if status != tt.status || !strings.Contains(unfit(out+errs), tt.says) {
			t.Errorf("%s: wanted status %d saying %q, got %d: %s%s", tt.what, tt.status, tt.says, status, out, errs)
		}
		if got := read(w); got != "the tty1 that is running" {
			t.Errorf("%s: wanted the running tty1 untouched, got %q", tt.what, got)
		}
		if left, _ := os.ReadDir(filepath.Dir(w.app.Self)); len(left) != 1 {
			t.Errorf("%s: wanted nothing left beside tty1, got %d entries in its folder", tt.what, len(left))
		}
		w.clean()
	}

	// Stopped while the new tty1 runs, as by Ctrl-C, tty1 says it was stopped, not that the new
	// one does not run, and leaves itself as it is. The new one marks when it has started.
	w = newWorld(t)
	mark := filepath.Join(t.TempDir(), "started")
	newer(w, "v2.0.0", rel{archive: archive("#!/bin/sh\n: > \"$MARK\"\nexec /bin/sleep 30\n")})
	w.app.Environ = []string{"MARK=" + mark}
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		for deadline := time.Now().Add(9 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(mark); err == nil {
				break
			}
		}
		stop()
	}()
	status := w.app.Run(ctx, []string{"update"})
	stop()
	if said := unfit(w.out.String() + w.err.String()); status != 1 || !strings.Contains(said, "left itself as it is: context canceled") || strings.Contains(said, "does not run") {
		t.Errorf("stopped while the new tty1 ran: wanted status 1 saying tty1 was stopped, got %d: %s", status, said)
	}
	if _, err := os.Stat(mark); err != nil {
		t.Errorf("stopped while the new tty1 ran: it never started: %v", err)
	}
	if got := read(w); got != "the tty1 that is running" {
		t.Errorf("stopped while the new tty1 ran: wanted the running tty1 untouched, got %q", got)
	}
	if left, _ := os.ReadDir(filepath.Dir(w.app.Self)); len(left) != 1 {
		t.Errorf("stopped while the new tty1 ran: wanted nothing left beside tty1, got %d entries in its folder", len(left))
	}
	w.clean()
}

func TestTheCommandLineIsUnderstoodOrSaidNotToBe(t *testing.T) {
	w := newWorld(t)
	for _, args := range [][]string{nil, {"help"}, {"-h"}, {"--help"}, {"help", "more"}} {
		if status, out, _ := w.run(args...); status != 0 || out != short {
			t.Errorf("%v: wanted the short help, got %d: %s", args, status, out)
		}
	}
	if status, out, _ := w.run("help", "all"); status != 0 || out != usage {
		t.Errorf("help all: wanted the full help, got %d: %s", status, out)
	}
	for _, args := range [][]string{{"--version"}, {"version"}} {
		if status, out, _ := w.run(args...); status != 0 || out != "tty1 v1.0.0\n" {
			t.Errorf("%v: wanted the version, got %d: %q", args, status, out)
		}
	}
	for _, args := range [][]string{{"ls", "more"}, {"install"}, {"install", "a", "b"}, {"update", "a", "b"}, {"run"}, {"--frobnicate"}} {
		if status, out, errs := w.run(args...); status != 2 || out != "" || !strings.HasSuffix(errs, "\ntty1 help all shows what it can do.\n") {
			t.Errorf("%v: wanted status 2 and a pointer to the help, got %d: %s%s", args, status, out, errs)
		}
	}
	if _, _, errs := w.run("--frobnicate"); errs != "tty1 does not know \"--frobnicate\".\ntty1 help all shows what it can do.\n" {
		t.Errorf("a word that is no name: %q", errs)
	}
}

// The short help is the five commands a new player needs, in this order, each line word for word
// as the full help has it, then a blank line and where the full help and the manual page are.
func TestTheShortHelpIsFiveLinesOfTheFullOne(t *testing.T) {
	got := strings.Split(strings.TrimSuffix(short, "\n"), "\n")
	if len(got) != 7 {
		t.Fatalf("wanted five commands, a blank line and the pointer, got %d lines:\n%s", len(got), short)
	}
	full := strings.Split(usage, "\n")
	for i, want := range []string{"tty1", "tty1 NAME [...]", "tty1 ls", "tty1 login", "tty1 update [NAME]"} {
		line := got[i]
		if command, _, _ := strings.Cut(strings.TrimSpace(line), "  "); !strings.HasPrefix(line, "  tty1") || command != want {
			t.Errorf("line %d: wanted `%s`, got %q", i+1, want, line)
		}
		if !slices.Contains(full, line) {
			t.Errorf("line %d, %q, is not a line of the full help as it is written there", i+1, line)
		}
	}
	if got[5] != "" || !strings.Contains(got[6], "tty1 help all") || !strings.Contains(got[6], "tty1 man") {
		t.Errorf("wanted a blank line, then where the full help and the manual page are, got %q", got[5:])
	}
}

// A game starts by its name alone, as by tty1 run, and either brings a game that is not home yet
// home first, then starts it, in the one command. One that is home is started with nothing
// asked of the network, and as it is: starting is not updating.
func TestAGameStartsByItsNameAndComesHomeOnTheWay(t *testing.T) {
	for _, command := range [][]string{{"rustwake"}, {"run", "rustwake"}} {
		w := newWorld(t)
		w.publish("rustwake", "v0.1.0", rel{})
		args := append(slices.Clone(command), "--fast", "two words")
		// The download is said on the standard error, so that what the game prints is its own.
		if status, out, errs := w.run(args...); status != 0 || out != "rustwake v0.1.0 --fast two words\n" || errs != "Bringing rustwake home...\n" {
			t.Errorf("%v on an empty shelf = %d %q %q, want it brought home and started", args, status, out, errs)
		}
		if v, _ := w.app.Shelf.Version("rustwake"); v != "v0.1.0" {
			t.Errorf("%v: rustwake at %q on the shelf, want v0.1.0", command, v)
		}
		w.clean()

		w.publish("rustwake", "v0.2.0", rel{})
		asked := 0
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked++ }))
		w.app.Net.Site, w.app.Net.Releases = srv.URL, srv.URL
		if status, out, errs := w.run(command...); status != 0 || out != "rustwake v0.1.0 \n" || errs != "" || asked != 0 {
			t.Errorf("%v once home = %d %q %q with %d requests, want v0.1.0 started and nothing asked", command, status, out, errs, asked)
		}
		srv.Close()
	}

	// A game of a program's brings the program, opened at the game; the lines name the game.
	w := newWorld(t)
	w.files["/etc/games.json"] = []byte(withPutt)
	merryround(t, w, "v0.1.0")
	if status, out, errs := w.run("putt", "-mute"); status != 0 || out != "merryround v0.1.0 -mute putt\n" || errs != "Bringing putt home...\n" {
		t.Errorf("putt on an empty shelf = %d %q %q", status, out, errs)
	}

	// What stops an install stops the start, and says why.
	w = newWorld(t)
	if status, out, errs := w.run("breakshot"); status != 1 || out != "" || errs != "breakshot has no release yet, so there is nothing to bring home.\n" {
		t.Errorf("breakshot with no release = %d %q %q", status, out, errs)
	}
}

// A word that names no game brings nothing home: tty1 NAME takes it for a command line it does not
// understand, and tty1 run for an error. With no list, nothing not home is brought home at all.
func TestAWordThatNamesNoGameBringsNothingHome(t *testing.T) {
	w := newWorld(t)
	w.publish("rustwake", "v0.1.0", rel{})
	// putt's row leads to a program the list does not give, so the list names no putt. A game
	// named as a command is listed too: the command is what runs.
	w.files["/etc/games.json"] = []byte(`{"schema": 1, "games": [{"name": "rustwake"}, {"name": "whoami"}], "rows": [{"name": "putt", "program": "elsewhere"}]}`)
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked++ }))
	defer srv.Close()
	w.app.Net.Releases = srv.URL
	for _, tt := range []struct {
		args   []string
		status int
		errs   string
	}{
		{[]string{"lss"}, 2, "tty1 does not know \"lss\".\ntty1 help all shows what it can do.\n"},
		{[]string{"putt"}, 2, "tty1 does not know \"putt\".\ntty1 help all shows what it can do.\n"},
		{[]string{"arcade"}, 2, "tty1 does not know \"arcade\".\ntty1 help all shows what it can do.\n"},
		{[]string{"tty1"}, 2, "tty1 does not know \"tty1\".\ntty1 help all shows what it can do.\n"},
		{[]string{"run", "lss"}, 1, "\"lss\" is not the name of a game. tty1 ls lists them.\n"},
		{[]string{"run", "putt"}, 1, "\"putt\" is not the name of a game. tty1 ls lists them.\n"},
		{[]string{"run", "arcade"}, 1, "arcade is not a game. tty1 update keeps tty1 itself current.\n"},
		{[]string{"whoami"}, 1, "No one is signed in. tty1 login signs you in.\n"},
	} {
		if status, out, errs := w.run(tt.args...); status != tt.status || out != "" || errs != tt.errs {
			t.Errorf("%v = %d %q %q, want %d %q", tt.args, status, out, errs, tt.status, tt.errs)
		}
	}

	if asked != 0 || len(w.app.Shelf.Installed()) != 0 {
		t.Errorf("%d requests for releases and %v on the shelf, want none of either", asked, w.app.Shelf.Installed())
	}

	// With no network, a word not home may be a game or a slip of the fingers: tty1 NAME takes it
	// as a command line it does not understand, and tty1 run says why it brought nothing home.
	w.app.Net.Site, w.app.Net.Releases = "http://127.0.0.1:9", "http://127.0.0.1:9"
	for _, tt := range []struct {
		args   []string
		status int
		errs   string
	}{
		{[]string{"lss"}, 2, "tty1 does not know \"lss\": the list of games could not be read.\ntty1 help all shows what it can do.\n"},
		{[]string{"rustwake", "--fast"}, 2, "tty1 does not know \"rustwake\": the list of games could not be read.\ntty1 help all shows what it can do.\n"},
		{[]string{"run", "rustwake"}, 1, "The list of games could not be read, so rustwake was not brought home: 127.0.0.1:9 could not be reached: "},
	} {
		status, out, errs := w.run(tt.args...)
		if status != tt.status || out != "" || tt.status == 2 && errs != tt.errs || tt.status == 1 && !strings.HasPrefix(unfit(errs), tt.errs) {
			t.Errorf("%v with no network = %d %q %q, want %d %q", tt.args, status, out, errs, tt.status, tt.errs)
		}
	}
	if installed := w.app.Shelf.Installed(); len(installed) != 0 {
		t.Errorf("%v on the shelf with no network, want nothing", installed)
	}
}

// A game may have a command's name, and the command is what that name runs: such a game is
// started by tty1 run, and the line that says it is home says so.
func TestAGameNamedAsACommandStartsByRun(t *testing.T) {
	w := newWorld(t)
	w.publish("doctor", "v0.1.0", rel{})
	w.list("doctor")
	if status, out, errs := w.run("install", "doctor"); status != 0 || out != "doctor is home. Start it with: tty1 run doctor\n" || errs != "Bringing doctor home...\n" {
		t.Errorf("install doctor = %d %q %q", status, out, errs)
	}
	if status, out, errs := w.run("run", "doctor", "-x"); status != 0 || out != "doctor v0.1.0 -x\n" {
		t.Errorf("run doctor = %d %q %q", status, out, errs)
	}
}
