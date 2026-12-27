package cli

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"usr.games/tty1/internal/shelf"
)

// TestMain gives every test of this package an empty home folder of its own, since uninstall
// deletes: a tty1 that looked past what it was handed would find nothing of the player's.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "tty1-home-")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	for _, name := range []string{"ZDOTDIR", "XDG_DATA_HOME", "XDG_CONFIG_HOME", "TTY1_HOME"} {
		os.Unsetenv(name)
	}
	status := m.Run()
	os.RemoveAll(home)
	os.Exit(status)
}

// The lines, as the installer writes them. They are written out again here, since they are what
// the two repositories agree on.
const (
	shLine   = "export PATH=\"$HOME/.local/bin:$PATH\" # added by tty1's installer\n"
	fishLine = "fish_add_path ~/.local/bin # added by tty1's installer\n"
)

const comeBack = "tty1 is removed. To come back:\ncurl -fsSL https://usr.games/install.sh | sh\n"

// comeBack is how uninstall ends here: on Windows with the folder that is left to delete.
func (w *world) comeBack() string {
	if posix {
		return comeBack
	}
	return "The games and what tty1 kept are removed, and its folder is off your PATH.\n" +
		"Windows keeps tty1's own file while it runs. To finish, delete this folder:\n" +
		filepath.Dir(w.app.Self) + "\nTo come back:\nirm https://usr.games/install.ps1 | iex\n"
}

// stays returns the paths left in a home once tty1 is uninstalled, with tty1's own file among them
// on Windows, which keeps the file of a program that runs.
func stays(paths ...string) []string {
	if !posix {
		paths = slices.Sorted(slices.Values(append(paths, ".local/bin/tty1.exe")))
	}
	return paths
}

// atHome returns a world whose tty1 is where the installer puts it, in a home folder made for the
// test, with a player signed in, and that folder.
func atHome(t *testing.T) (w *world, f *fakeArcade, home string) {
	t.Helper()
	w, f = signingIn(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if w.app.Shelf, err = shelf.At(filepath.Join(home, ".local", "share", "tty1")); err != nil {
		t.Fatal(err)
	}
	w.app.Self = filepath.Join(home, ".local", "bin", shelf.File("tty1"))
	put(t, w.app.Self, "the tty1 that is running")
	os.Chmod(w.app.Self, 0o755)
	w.app.Environ = []string{"HOME=" + home}
	w.app.Manual = []byte(ownPage)
	w.answers("player@example.com", "123456", "mira")
	if status, _, errs := w.run("login"); status != 0 {
		t.Fatalf("login = %d %s", status, errs)
	}
	f.set(func() { f.calls = nil })
	return w, f, home
}

// put writes a file, with the folders to it.
func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// still returns a PNG of a size, with a palette as most of the site's stills have.
func still(t *testing.T, w, h int) string {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{color.Black, color.White})); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// tree returns everything under a folder by its path there: a file's mode and text, a link's end.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	held := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		what := info.Mode().String()
		switch {
		case info.Mode().IsRegular():
			text, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			what += " " + string(text)
		case info.Mode()&fs.ModeSymlink != 0:
			end, _ := os.Readlink(path)
			what += " to " + end
		}
		rel, _ := filepath.Rel(dir, path)
		held[filepath.ToSlash(rel)] = what
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return held
}

// names returns the paths of a tree, A to Z.
func names(tree map[string]string) []string { return slices.Sorted(maps.Keys(tree)) }

// lived fills the home with everything tty1 can leave in it: a game, what an install, a sign-in, an
// update and the installer were stopped in, and all the rest by the code that writes it.
func (w *world) lived(home string) {
	w.t.Helper()
	w.publish("rustwake", "v0.1.0", rel{})
	if status, _, errs := w.run("install", "rustwake"); status != 0 {
		w.t.Fatal(errs)
	}
	if err := w.app.Shelf.SetRows("rustwake", []string{"putt"}); err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.app.ownPage(); err != nil {
		w.t.Fatal(err)
	}
	staged, err := w.app.Shelf.Stage()
	if err != nil {
		w.t.Fatal(err)
	}
	put(w.t, filepath.Join(staged, "rustwake"), "half of it")
	put(w.t, filepath.Join(staged+".old", "rustwake"), "the one it was to replace")
	dir, bin := w.app.Shelf.Dir(), filepath.Dir(w.app.Self)
	for _, name := range []string{"staging/archive-271828", "pictures/.floor-31", "man/page-41", "floor.json", ".floor-59"} {
		put(w.t, filepath.Join(dir, name), "x")
	}
	shot := still(w.t, 1320, 672)
	put(w.t, filepath.Join(dir, "pictures", "rustwake.png"), shot)
	put(w.t, filepath.Join(dir, "pictures", "putt.png"), shot[:len(shot)/2]) // cut short on the disk
	put(w.t, filepath.Join(dir, ".session-26"), `{"relay":"https://relay.invalid","token":"half`)
	put(w.t, filepath.Join(bin, ".tty1-new-535"), "a new tty1, half")
	put(w.t, filepath.Join(bin, ".tty1-new.a1B2c3"), "a new tty1, half")
	put(w.t, filepath.Join(home, ".zshrc"), "alias ll='ls -l'\n"+shLine)
}

// The words the player reads are the ones that were agreed, to the line's end: they are held here
// at a path of the length they were written for.
func TestUninstallsWordsBreakWhereTheyWereWrittenTo(t *testing.T) {
	w, _ := signingIn(t)
	w.app.Self, w.app.Released = "/Users/p/go/bin/tty1", false
	w.app.Shelf, _ = shelf.At("/Users/p/none")
	w.answers("yes")
	if status, out, errs := w.run("uninstall"); status != 0 || errs != "" ||
		out != "There is nothing to remove.\ntty1 itself, at /Users/p/go/bin/tty1, was not installed from a release,\nso it stays. Remove it the way you got it.\n" {
		t.Errorf("uninstall with nothing there = %d %q %q", status, out, errs)
	}
}

func TestUninstallRemovesNothingWithoutAYes(t *testing.T) {
	stopped, stop := context.WithCancel(context.Background())
	stop()
	for what, tt := range map[string]struct {
		ctx context.Context
		in  string
	}{
		"no":                  {context.Background(), "no\n"},
		"y":                   {context.Background(), "y\n"},
		"YES":                 {context.Background(), "YES\n"},
		"yes and more":        {context.Background(), "yes please\n"},
		"a line and then yes": {context.Background(), "\nyes\n"},
		"the end of input":    {context.Background(), ""},
		"Ctrl-C":              {stopped, ""},
	} {
		w, f, home := atHome(t)
		w.lived(home)
		before := tree(t, home)
		f.set(func() { f.calls = nil })
		w.out.Reset()
		w.err.Reset()
		w.app.In, w.app.prompter = strings.NewReader(tt.in), nil
		status := w.app.Run(tt.ctx, []string{"uninstall"})
		if status != 1 || w.err.String() != "Nothing was removed.\n" {
			t.Errorf("%s: uninstall = %d %q, want 1 and to be told nothing was removed", what, status, w.err.String())
		}
		if after := tree(t, home); !maps.Equal(before, after) {
			t.Errorf("%s: the home changed: %q, was %q", what, names(after), names(before))
		}
		if len(f.calls) != 0 {
			t.Errorf("%s: the arcade was asked %v", what, f.calls)
		}
	}
	w, _, home := atHome(t)
	before := tree(t, home)
	w.answers("yes")
	if status, _, errs := w.run("uninstall", "rustwake"); status != 2 || !strings.HasPrefix(errs, "tty1 uninstall takes nothing after it.\n") {
		t.Errorf("uninstall rustwake = %d %q, want it misunderstood", status, errs)
	}
	if !maps.Equal(before, tree(t, home)) {
		t.Error("uninstall rustwake removed something")
	}
}

// Windows keeps the file of a program that runs, so there uninstall ends by naming what is left to
// delete: tty1's folder, or its file alone where the folder holds anything else.
func TestUninstallOnWindowsNamesWhatIsLeft(t *testing.T) {
	if leftover("linux", ".tty1-old-7") {
		t.Error("a file no tty1 leaves on Linux is taken for one")
	}
	const back = "\nTo come back:\nirm https://usr.games/install.ps1 | iex\n"
	for remains, beside := range map[string]string{"folder": ".tty1-old-7.exe", "file": "mine.exe"} {
		w, _, home := atHome(t)
		w.lived(home)
		w.app.OS = "windows"
		bin := filepath.Dir(w.app.Self)
		put(t, filepath.Join(bin, beside), "x")
		w.answers("yes")
		status, out, errs := w.run("uninstall")
		want := "This removes tty1 from this computer:\n\n" +
			fit("  the games, pictures and settings in "+w.app.Shelf.Dir()) + "\n" +
			fit("  tty1 itself, at "+w.app.Self+", which you delete at the end") + "\n" +
			"\nIt signs mira out here. The account stays: to delete it too,\nrun tty1 account delete first.\n\n" +
			"Type yes to go on: Signed out.\n" +
			"The games and what tty1 kept are removed, and its folder is off your PATH.\n" +
			"Windows keeps tty1's own file while it runs. To finish, delete this " + remains + ":\n" +
			map[string]string{"folder": bin, "file": w.app.Self}[remains] + back
		if status != 0 || errs != "" || out != want {
			t.Errorf("%s: uninstall = %d %q\n%s\nwant\n%s", remains, status, errs, out, want)
		}
		left := []string{".", filepath.Base(w.app.Self)}
		if remains == "file" {
			left = []string{".", "mine.exe", filepath.Base(w.app.Self)}
		}
		if got := names(tree(t, bin)); !slices.Equal(got, left) {
			t.Errorf("%s: left beside tty1: %q, want %q", remains, got, left)
		}
		if _, err := os.Lstat(w.app.Shelf.Dir()); err == nil {
			t.Errorf("%s: tty1's folder of games is still there", remains)
		}
		// The installer adds no line to a startup file there, so none is looked for.
		if text, _ := os.ReadFile(filepath.Join(home, ".zshrc")); !strings.HasSuffix(string(text), shLine) {
			t.Errorf("%s: the startup file = %q, want it as it was", remains, text)
		}
	}
}

// echo yes | tty1 uninstall, and printf yes | tty1 uninstall, which ends with no line's end.
func TestUninstallTakesAYesFromAPipe(t *testing.T) {
	w, _, home := atHome(t)
	w.app.In, w.app.prompter = strings.NewReader("yes"), nil
	if status, _, errs := w.run("uninstall"); status != 0 || errs != "" {
		t.Errorf("uninstall = %d %q", status, errs)
	}
	if got := names(tree(t, home)); !slices.Equal(got, stays(".", ".local", ".local/bin", ".local/share")) {
		t.Errorf("left in the home: %q", got)
	}
}

// TTY1_HOME can be a folder of the player's. What tty1 did not make stays there to the byte,
// whatever it is called and however near tty1's own names.
func TestUninstallLeavesWhatTty1DidNotMake(t *testing.T) {
	w, _, home := atHome(t)
	w.lived(home)
	dir := w.app.Shelf.Dir()
	for name, text := range map[string]string{
		"notes.txt":                "mine",
		"session.json.bak":         "mine",
		".floor-plans/x":           "mine",
		"games/doom/doom.wad":      "mine",
		"games/webgame/index.html": "mine",
		// Another kind of manifest, and one that names another program than its folder does.
		"games/webgame/manifest.json": `{"name": "My web game", "version": "v1.0"}`,
		"games/readme":                "mine",
		"staging/game-assets/a.txt":   "mine",
		"staging/server.conf":         "mine",
		"pictures/cat.jpg":            "mine",
		"pictures/cat.png/deep":       "mine",
		"pictures/dog.png":            "mine, and no picture",
		"pictures/low.png":            still(t, 1320, 671),
		"pictures/my-dog.png":         still(t, 1320, 672), // a still's size, and no program's name
		"pictures/slim.png":           still(t, 1319, 672),
		"pictures/.floor-plans/x":     "mine",
		"man/ls.1":                    "mine",
		"man/page-one/x":              "mine",
	} {
		put(t, filepath.Join(dir, name), text)
	}
	mine := filepath.Join(home, "shot.png")
	put(t, mine, still(t, 1320, 672))
	if err := os.Symlink(mine, filepath.Join(dir, "pictures", "link.png")); err != nil { // tty1 makes no links
		t.Fatal(err)
	}
	w.answers("yes")
	status, out, errs := w.run("uninstall")
	if status != 0 || errs != "" || !strings.HasSuffix(out, "Signed out.\n"+fit(dir+" holds files tty1 did not make, so the folder stays.")+"\n"+w.comeBack()) {
		t.Errorf("uninstall = %d %q %q", status, out, errs)
	}
	got := names(tree(t, dir))
	want := []string{".", ".floor-plans", ".floor-plans/x", "games", "games/doom", "games/doom/doom.wad", "games/readme", "games/webgame", "games/webgame/index.html", "games/webgame/manifest.json",
		"man", "man/ls.1", "man/page-one", "man/page-one/x", "notes.txt", "pictures", "pictures/.floor-plans", "pictures/.floor-plans/x", "pictures/cat.jpg", "pictures/cat.png", "pictures/cat.png/deep", "pictures/dog.png",
		"pictures/link.png", "pictures/low.png", "pictures/my-dog.png", "pictures/slim.png", "session.json.bak", "staging", "staging/game-assets", "staging/game-assets/a.txt", "staging/server.conf"}
	if !slices.Equal(got, want) {
		t.Errorf("left in the folder:\n%q\nwant\n%q", got, want)
	}

	// Again, with nothing of tty1's in the folder: it is not named among what goes.
	put(t, w.app.Self, "tty1, come back")
	w.answers("no")
	if _, out, _ := w.run("uninstall"); strings.Contains(out, dir) || !strings.Contains(out, "tty1 itself, at") {
		t.Errorf("the question names a folder with nothing of tty1's in it: %q", out)
	}
}

// On a Mac a file is found by its name in any case, so a Pictures of the player's own would be
// tty1's pictures to anything that asked for it by name.
func TestUninstallTakesNamesAsTheyAreOnTheDisk(t *testing.T) {
	w, _, home := atHome(t)
	dir := w.app.Shelf.Dir()
	put(t, filepath.Join(dir, "Pictures", "cat.png"), still(t, 1320, 672))
	os.Mkdir(filepath.Join(dir, "Games"), 0o755)
	w.answers("yes")
	if status, _, errs := w.run("uninstall"); status != 0 {
		t.Errorf("uninstall = %d %q", status, errs)
	}
	if got := names(tree(t, dir)); !slices.Equal(got, []string{".", "Games", "Pictures", "Pictures/cat.png"}) {
		t.Errorf("left in %s: %q, want the player's own folders", home, got)
	}
}

func TestUninstallFollowsNoLinkOutOfTheFolder(t *testing.T) {
	w, _, home := atHome(t)
	w.lived(home)
	dir := w.app.Shelf.Dir()
	away, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// What the links lead to looks like tty1's own, so that following one would remove it.
	put(t, filepath.Join(away, "pictures", "cat.png"), still(t, 1320, 672))
	for _, name := range []string{"man/tty1.1", "staging/game-1/x", "breakshot/breakshot", "floor.json", "page"} {
		put(t, filepath.Join(away, name), "not tty1's to remove")
	}
	put(t, filepath.Join(away, "breakshot", "manifest.json"), `{"name": "breakshot", "version": "v1.0.0"}`)
	before := tree(t, away)
	for at, to := range map[string]string{
		"pictures": "pictures", "man": "man", "staging": "staging", "floor.json": "floor.json", // tty1's own names
		"games/breakshot": "breakshot", "games/mine": "man", "games/rustwake/saved": "breakshot", // a game, no game, and in a game
	} {
		at = filepath.Join(dir, at)
		os.RemoveAll(at)
		if err := os.Symlink(filepath.Join(away, to), at); err != nil {
			t.Fatal(err)
		}
	}
	w.answers("yes")
	if status, _, errs := w.run("uninstall"); status != 0 || errs != "" {
		t.Errorf("uninstall = %d %q", status, errs)
	}
	if after := tree(t, away); !maps.Equal(before, after) {
		t.Errorf("what the links led to changed: %q, was %q", names(after), names(before))
	}
	if _, err := os.Lstat(dir); err == nil {
		t.Errorf("the folder is still there, with %q", names(tree(t, dir)))
	}
}

// The folder itself as a link, as to a larger disk: what tty1 made there goes, and the link and the
// folder it leads to stay.
func TestUninstallEmptiesAFolderThatIsALink(t *testing.T) {
	w, _, home := atHome(t)
	w.lived(home)
	dir := w.app.Shelf.Dir()
	away := filepath.Join(home, "disk")
	if err := os.Rename(dir, away); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(away, dir); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(away, "notes.txt"), "mine")
	w.answers("yes")
	status, out, errs := w.run("uninstall")
	if status != 0 || errs != "" || !strings.Contains(unfit(out), dir+" holds files tty1 did not make, so the folder stays.") {
		t.Errorf("uninstall = %d %q %q", status, out, errs)
	}
	if got := names(tree(t, away)); !slices.Equal(got, []string{".", "notes.txt"}) {
		t.Errorf("left where the link leads: %q, want the player's file alone", got)
	}
	if end, err := os.Readlink(dir); err != nil || end != away {
		t.Errorf("the link = %q, %v, want it left", end, err)
	}
	// Emptied of the player's file too, the link still stays, with nothing more to say of it.
	os.Remove(filepath.Join(away, "notes.txt"))
	put(t, w.app.Self, "tty1, come back")
	w.answers("yes")
	if status, out, _ := w.run("uninstall"); status != 0 || strings.Contains(out, dir) {
		t.Errorf("uninstall with an empty folder behind the link = %d %q", status, out)
	}
	if _, err := os.Lstat(dir); err != nil {
		t.Errorf("the link is gone: %v", err)
	}
}

// A tty1 from go install, or built by hand, is someone else's to remove, with what lies beside it.
func TestATty1NotFromAReleaseKeepsItself(t *testing.T) {
	w, _, home := atHome(t)
	w.lived(home)
	w.app.Released = false
	bin := filepath.Dir(w.app.Self)
	before := tree(t, bin)
	w.answers("yes")
	status, out, errs := w.run("uninstall")
	stays := fit("tty1 itself, at "+w.app.Self+", was not installed from a release,\nso it stays. Remove it the way you got it.") + "\n"
	if status != 0 || errs != "" || !strings.HasSuffix(out, "Signed out.\n"+stays) || strings.Count(unfit(out), "tty1 itself, at") != 1 || strings.Contains(out, "tty1 is removed") {
		t.Errorf("uninstall = %d %q %q", status, out, errs)
	}
	if after := tree(t, bin); !maps.Equal(before, after) {
		t.Errorf("tty1's folder changed: %q, was %q", names(after), names(before))
	}
	// It is a program in ~/.local/bin like any other, so the line stays with it.
	if text, _ := os.ReadFile(filepath.Join(home, ".zshrc")); !strings.HasSuffix(string(text), shLine) {
		t.Errorf("the startup file = %q, want the line kept", text)
	}
	if _, err := os.Lstat(w.app.Shelf.Dir()); err == nil {
		t.Error("tty1's folder of games is still there")
	}
}

func TestUninstallOfflineRemovesEverythingHere(t *testing.T) {
	w, f, home := atHome(t)
	w.lived(home)
	f.srv.Close()
	w.answers("yes")
	status, out, errs := w.run("uninstall")
	if status != 0 || errs != "" || !strings.HasSuffix(unfit(out), unfit("Type yes to go on: Signed out here. The arcade could not be reached, so tty1 cannot say whether the session ended at the arcade too. If not, it ends by itself after 180 days unused.\n"+w.comeBack())) {
		t.Errorf("uninstall with the arcade gone = %d %q %q", status, out, errs)
	}
	if got := names(tree(t, home)); !slices.Equal(got, stays(".", ".local", ".local/bin", ".local/share", ".zshrc")) {
		t.Errorf("left in the home: %q", got)
	}
}

// Ctrl-C while the arcade is slow to answer stops it there, before a file is touched.
func TestUninstallStoppedAsItSignsOutRemovesNothing(t *testing.T) {
	w, f, home := atHome(t)
	w.lived(home)
	ctx, stop := context.WithCancel(context.Background())
	f.set(func() {
		f.around = func(_ http.ResponseWriter, r *http.Request, _ http.HandlerFunc) {
			stop()
			<-r.Context().Done()
		}
	})
	before := tree(t, home)
	w.answers("yes")
	w.out.Reset()
	w.err.Reset()
	if status := w.app.Run(ctx, []string{"uninstall"}); status != 1 || w.err.String() != "Nothing was removed.\n" || !strings.Contains(unfit(w.out.String()), "Signed out here. tty1 was stopped") {
		t.Errorf("uninstall stopped = %d %q %q", status, w.out.String(), w.err.String())
	}
	delete(before, ".local/share/tty1/session.json")
	if after := tree(t, home); !maps.Equal(before, after) {
		t.Errorf("the home changed: %q, was %q", names(after), names(before))
	}
}

// A session is ended only at the relay it was made at, and only if that is the one tty1 is pointed
// at. Any other, and one that cannot be read, is told to nobody and goes with the folder.
func TestUninstallSendsASessionNowhereElse(t *testing.T) {
	const notTold = "Signed out here; the arcade could not be told,\nso the session ends by itself after 180 days unused.\n"
	for _, tt := range []struct {
		what  string
		leave func(w *world, file string)
		named bool // whether the question says who is signed out
		calls int
		says  string
	}{
		{"made at another relay", func(w *world, file string) { w.app.Relay = "https://relay.invalid" }, true, 0, notTold},
		{"not a session", func(w *world, file string) { put(w.t, file, "?") }, false, 0, notTold},
		{"a link", func(w *world, file string) {
			os.Remove(file)
			os.Symlink("floor.json", file)
		}, false, 0, notTold},
		{"one others can read, as tty1 logout ends it", func(w *world, file string) { os.Chmod(file, 0o644) }, true, 1, "Signed out.\n"},
		{"none", func(w *world, file string) { os.Remove(file) }, false, 0, ""},
	} {
		w, f, home := atHome(t)
		tt.leave(w, w.app.Shelf.Session())
		w.answers("yes")
		status, out, errs := w.run("uninstall")
		if status != 0 || errs != "" || !strings.HasSuffix(out, "Type yes to go on: "+tt.says+w.comeBack()) || strings.Contains(out, "It signs mira out here.") != tt.named {
			t.Errorf("%s: uninstall = %d %q %q, want it to say %q", tt.what, status, out, errs, tt.says)
		}
		if len(f.calls) != tt.calls {
			t.Errorf("%s: the arcade was asked %v, want %d calls", tt.what, f.calls, tt.calls)
		}
		if got := names(tree(t, home)); !slices.Equal(got, stays(".", ".local", ".local/bin", ".local/share")) {
			t.Errorf("%s: left in the home: %q", tt.what, got)
		}
	}
}
