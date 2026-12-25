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
	"syscall"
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
	w.app.Self = filepath.Join(home, ".local", "bin", "tty1")
	put(t, w.app.Self, "the tty1 that is running")
	os.Chmod(w.app.Self, 0o755)
	w.app.Environ = []string{"HOME=" + home}
	w.app.Manual = []byte(ownPage)
	w.answers("player@example.com", "123456", "kyro")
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
		held[rel] = what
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

func TestUninstallRemovesEverythingTty1Made(t *testing.T) {
	w, f, home := atHome(t)
	w.lived(home)
	w.answers("yes")
	status, out, errs := w.run("uninstall")
	// A path of a test's runs past a line, and is broken as fit breaks it.
	want := "This removes tty1 from this computer:\n\n" +
		fit("  the games, pictures and settings in "+home+"/.local/share/tty1") + "\n" +
		fit("  tty1 itself, at "+home+"/.local/bin/tty1") + "\n" +
		fit("  the line the installer added to "+home+"/.zshrc") + "\n\n" +
		"It signs kyro out here. The account stays: to delete it too,\nrun tty1 account delete first.\n\n" +
		"Type yes to go on: Signed out.\n" + comeBack
	if status != 0 || out != want || errs != "" {
		t.Errorf("uninstall = %d %q\n%s\nwant\n%s", status, errs, out, want)
	}
	left := tree(t, home)
	if got := names(left); !slices.Equal(got, []string{".", ".local", ".local/bin", ".local/share", ".zshrc"}) {
		t.Errorf("left in the home: %q, want the startup file and the two folders other programs share", got)
	}
	if left[".zshrc"] != "-rw-r--r-- alias ll='ls -l'\n" {
		t.Errorf("the startup file = %q, want it without the line", left[".zshrc"])
	}
	if !slices.Equal(f.calls, []string{"POST /v2/logout"}) || len(f.tokens) != 0 || len(f.accounts) != 1 {
		t.Errorf("the arcade was asked %v and holds %d sessions, %d accounts; want the session ended and the account kept", f.calls, len(f.tokens), len(f.accounts))
	}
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

// echo yes | tty1 uninstall, and printf yes | tty1 uninstall, which ends with no line's end.
func TestUninstallTakesAYesFromAPipe(t *testing.T) {
	w, _, home := atHome(t)
	w.app.In, w.app.prompter = strings.NewReader("yes"), nil
	if status, _, errs := w.run("uninstall"); status != 0 || errs != "" {
		t.Errorf("uninstall = %d %q", status, errs)
	}
	if got := names(tree(t, home)); !slices.Equal(got, []string{".", ".local", ".local/bin", ".local/share"}) {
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
	if status != 0 || errs != "" || !strings.HasSuffix(out, "Signed out.\n"+fit(dir+" holds files tty1 did not make, so the folder stays.")+"\n"+comeBack) {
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

func TestUninstallTakesTheInstallersLineOutAndNothingElse(t *testing.T) {
	const mine = "# mine\nexport EDITOR=vi\n"
	const unmarked = "export PATH=\"$HOME/.local/bin:$PATH\"\n"
	edited := strings.TrimSuffix(shLine, "\n")
	for _, tt := range []struct {
		what, name, zdotdir, before, after string
	}{
		// The files of the contract.
		{"zsh", ".zshrc", "", mine + shLine, mine},
		{"zsh with ZDOTDIR", "conf/zsh/.zshrc", "conf/zsh", mine + shLine, mine},
		{"zsh's own place, with ZDOTDIR set", ".zshrc", "conf/zsh", mine + shLine, mine},
		{"bash's first", ".bash_profile", "", mine + shLine, mine},
		{"bash's second", ".bash_login", "", mine + shLine, mine},
		{"every sh's", ".profile", "", mine + shLine, mine},
		{"bash on Linux", ".bashrc", "", mine + shLine, mine},
		{"fish", ".config/fish/config.fish", "", mine + fishLine, mine},
		{"nothing but the line, and the file stays", ".zshrc", "", shLine, ""},
		{"lines after it", ".zshrc", "", shLine + mine, mine},
		{"the line twice", ".zshrc", "", shLine + mine + shLine, mine},
		{"the line last, with no line's end", ".zshrc", "", mine + edited, mine},
		{"a last line of the player's with no line's end", ".zshrc", "", shLine + "alias a=b", "alias a=b"},
		{"other bytes", ".zshrc", "", "\xff\x00\r\n" + shLine + "\n\n\t", "\xff\x00\r\n\n\n\t"},
		// Not the line, whole, so someone's own, and as it was after.
		{"edited at its end", ".zshrc", "", edited + ", kept\n", edited + ", kept\n"},
		{"edited at its start", ".zshrc", "", "  " + shLine, "  " + shLine},
		{"commented out", ".zshrc", "", "# " + shLine, "# " + shLine},
		{"without its mark", ".zshrc", "", unmarked, unmarked},
		{"a line's end of another kind", ".zshrc", "", edited + "\r\n", edited + "\r\n"},
		{"empty", ".zshrc", "", "", ""},
		{"in a file the installer never picks", ".zshenv", "", shLine, shLine},
	} {
		w, _, home := atHome(t)
		file := filepath.Join(home, tt.name)
		put(t, file, tt.before)
		os.Chmod(file, 0o640)
		if tt.zdotdir != "" {
			w.app.Environ = append(w.app.Environ, "ZDOTDIR="+filepath.Join(home, tt.zdotdir))
		}
		times := 0
		if tt.after != tt.before {
			times = 1
		}
		w.answers("yes")
		status, out, errs := w.run("uninstall")
		if status != 0 || errs != "" || strings.Count(unfit(out), "  the line the installer added to "+file+" ") != times {
			t.Errorf("%s: uninstall = %d %q %q, want the file named %d times", tt.what, status, out, errs, times)
		}
		left := tree(t, home)
		if left[tt.name] != "-rw-r----- "+tt.after {
			t.Errorf("%s: the file = %q, want %q of mode 0640", tt.what, left[tt.name], tt.after)
		}
		if got, _ := os.ReadDir(filepath.Dir(file)); len(got) > 2 { // the file, and .local or nothing
			t.Errorf("%s: something was left beside the file: %q", tt.what, names(left))
		}
	}
}

// Every file with the line is named, on a line of its own, and each loses it.
func TestUninstallNamesEachFileWithTheLineOnce(t *testing.T) {
	w, _, home := atHome(t)
	for _, name := range []string{".zshrc", ".bash_profile", ".profile", ".config/fish/config.fish"} {
		put(t, filepath.Join(home, name), shLine+fishLine+"# mine\n")
	}
	// A second name for the same file, as many keep their .bashrc, and ZDOTDIR at the home itself.
	if err := os.Symlink(".bash_profile", filepath.Join(home, ".bashrc")); err != nil {
		t.Fatal(err)
	}
	w.app.Environ = append(w.app.Environ, "ZDOTDIR="+home+"/")
	w.answers("yes")
	status, out, errs := w.run("uninstall")
	var said []string
	for line := range strings.Lines(strings.ReplaceAll(out, " to\n", " to ")) {
		if file, ok := strings.CutPrefix(line, "  the line the installer added to "+home+"/"); ok {
			said = append(said, strings.TrimSpace(file))
		}
	}
	if want := []string{".zshrc", ".bash_profile", ".profile", ".config/fish/config.fish"}; status != 0 || errs != "" || !slices.Equal(said, want) {
		t.Errorf("uninstall = %d %q, naming %q; want %q", status, errs, said, want)
	}
	for name, held := range tree(t, home) {
		if strings.Contains(held, "installer") {
			t.Errorf("%s still holds the line: %q", name, held)
		}
	}
	if end, _ := os.Readlink(filepath.Join(home, ".bashrc")); end != ".bash_profile" {
		t.Errorf("the link .bashrc leads to %q now", end)
	}
}

// Many keep their startup files in a folder of their own, with a link where the shell looks.
func TestUninstallWritesAStartupFileThroughItsLink(t *testing.T) {
	w, _, home := atHome(t)
	real := filepath.Join(home, "dotfiles", "zshrc")
	put(t, real, "# mine\n"+shLine)
	os.Chmod(real, 0o600)
	// A group of the player's that a new file would not have by itself, where there is one.
	info, _ := os.Stat(real)
	group := int(info.Sys().(*syscall.Stat_t).Gid)
	if groups, err := os.Getgroups(); err == nil {
		for _, g := range groups {
			if g != group && os.Chown(real, -1, g) == nil {
				group = g
				break
			}
		}
	}
	if err := os.Symlink(filepath.Join("dotfiles", "zshrc"), filepath.Join(home, ".zshrc")); err != nil {
		t.Fatal(err)
	}
	w.answers("yes")
	status, out, errs := w.run("uninstall")
	if status != 0 || errs != "" || !strings.Contains(unfit(out), "the line the installer added to "+home+"/.zshrc") {
		t.Errorf("uninstall = %d %q %q", status, out, errs)
	}
	left := tree(t, home)
	if !strings.HasSuffix(left[".zshrc"], " to dotfiles/zshrc") {
		t.Errorf("the link = %q, want it left", left[".zshrc"])
	}
	if left["dotfiles/zshrc"] != "-rw------- # mine\n" {
		t.Errorf("the file = %q, want it without the line, of mode 0600", left["dotfiles/zshrc"])
	}
	if info, _ := os.Stat(real); int(info.Sys().(*syscall.Stat_t).Gid) != group {
		t.Errorf("the file's group = %d, want %d", info.Sys().(*syscall.Stat_t).Gid, group)
	}
	if got, _ := os.ReadDir(filepath.Dir(real)); len(got) != 1 {
		t.Errorf("something was left beside the file: %q", names(left))
	}
}

// Without the line, what else is in ~/.local/bin would no longer be found.
func TestUninstallLeavesTheLineWhileOtherProgramsNeedIt(t *testing.T) {
	for _, tt := range []struct {
		what  string
		leave func(bin string) error
		stays bool
	}{
		{"another program", func(bin string) error { return os.WriteFile(filepath.Join(bin, "tool"), nil, 0o755) }, true},
		{"a link to a program", func(bin string) error { return os.Symlink("/bin/sh", filepath.Join(bin, "tool")) }, true},
		{"a link that leads nowhere now", func(bin string) error { return os.Symlink("/none/tool", filepath.Join(bin, "tool")) }, true},
		{"a file that is no program", func(bin string) error { return os.WriteFile(filepath.Join(bin, "README"), nil, 0o644) }, false},
		{"a folder", func(bin string) error { return os.Mkdir(filepath.Join(bin, "lib"), 0o755) }, false},
		{"a new tty1 an update left", func(bin string) error { return os.WriteFile(filepath.Join(bin, ".tty1-new-1"), nil, 0o755) }, false},
		{"another name for tty1 itself", func(bin string) error { return os.Symlink("tty1", filepath.Join(bin, "t")) }, false},
	} {
		w, _, home := atHome(t)
		put(t, filepath.Join(home, ".zshrc"), shLine)
		if err := tt.leave(filepath.Dir(w.app.Self)); err != nil {
			t.Fatal(err)
		}
		w.answers("yes")
		status, out, errs := w.run("uninstall")
		if status != 0 || errs != "" || strings.Contains(out, "the line the installer added") == tt.stays {
			t.Errorf("%s: uninstall = %d %q %q, want the line named: %v", tt.what, status, out, errs, !tt.stays)
		}
		if text, _ := os.ReadFile(filepath.Join(home, ".zshrc")); (string(text) == shLine) != tt.stays {
			t.Errorf("%s: the startup file = %q, want the line kept: %v", tt.what, text, tt.stays)
		}
		if _, err := os.Lstat(w.app.Self); err == nil {
			t.Errorf("%s: tty1 is still there", tt.what)
		}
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

// What cannot be removed is said, tty1 stays, and once it can be, a second run finishes.
func TestUninstallFinishesOnASecondRun(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	for _, tt := range []struct {
		what     string
		shut     func(w *world, home string) (path string, as fs.FileMode) // what is made read-only
		says     string                                                    // what could not be removed, under the home
		lineGone bool
	}{
		{what: "a game", shut: func(w *world, home string) (string, fs.FileMode) {
			saved := filepath.Join(w.app.Shelf.Dir(), "games", "rustwake", "saved")
			put(t, filepath.Join(saved, "x"), "x")
			return saved, 0o500
		}, says: ".local/share/tty1/games/rustwake"},
		{what: "tty1's folder, which cannot be read", shut: func(w *world, home string) (string, fs.FileMode) {
			return filepath.Join(w.app.Shelf.Dir(), "pictures"), 0
		}, says: ".local/share/tty1/pictures"},
		{what: "a read-only startup file", shut: func(w *world, home string) (string, fs.FileMode) {
			return filepath.Join(home, ".zshrc"), 0o444
		}, says: "the line the installer added to HOME/.zshrc"},
		{what: "a startup file in a folder that takes no new file", shut: func(w *world, home string) (string, fs.FileMode) {
			os.Remove(filepath.Join(home, ".zshrc"))
			put(t, filepath.Join(home, ".config", "fish", "config.fish"), fishLine)
			return filepath.Join(home, ".config", "fish"), 0o500
		}, says: "the line the installer added to HOME/.config/fish/config.fish"},
		{what: "tty1 itself", shut: func(w *world, home string) (string, fs.FileMode) {
			for _, name := range []string{".tty1-new-535", ".tty1-new.a1B2c3"} {
				os.Remove(filepath.Join(filepath.Dir(w.app.Self), name))
			}
			return filepath.Dir(w.app.Self), 0o500
		}, says: ".local/bin/tty1", lineGone: true},
		{what: "a new tty1 left beside it", shut: func(w *world, home string) (string, fs.FileMode) {
			os.Remove(filepath.Join(filepath.Dir(w.app.Self), ".tty1-new.a1B2c3"))
			return filepath.Dir(w.app.Self), 0o500
		}, says: ".local/bin/.tty1-new-535", lineGone: true},
	} {
		w, _, home := atHome(t)
		w.lived(home)
		path, mode := tt.shut(w, home)
		was, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		os.Chmod(path, mode)
		t.Cleanup(func() { os.Chmod(path, 0o755) })

		w.answers("yes")
		status, out, errs := w.run("uninstall")
		says := home + "/" + tt.says
		if rest, line := strings.CutPrefix(tt.says, "the line the installer added to HOME"); line {
			says = "the line the installer added to " + home + rest
		}
		if want := fit("tty1 could not remove "+says+": permission denied") + "\nRun tty1 uninstall again to finish.\n"; status != 1 || errs != want {
			t.Errorf("%s: uninstall = %d %q, want 1 %q", tt.what, status, errs, want)
		}
		if strings.Contains(out, "tty1 is removed") || strings.Contains(out, "did not make") {
			t.Errorf("%s: uninstall said %q of a tty1 that is still here", tt.what, out)
		}
		if got, err := os.ReadFile(w.app.Self); err != nil || string(got) != "the tty1 that is running" {
			t.Errorf("%s: tty1 itself = %q, %v, want it left to finish", tt.what, got, err)
		}
		os.Chmod(path, was.Mode())
		// The rest went, but for the line, while tty1 is still to be found by it.
		if left, _ := os.ReadDir(filepath.Join(w.app.Shelf.Dir(), "man")); len(left) != 0 {
			t.Errorf("%s: the rest was not removed", tt.what)
		}
		held := false
		for name, text := range tree(t, home) {
			held = held || !strings.HasPrefix(name, ".local/") && strings.Contains(text, "tty1's installer")
		}
		if held == tt.lineGone {
			t.Errorf("%s: the line is there: %v, want %v", tt.what, held, !tt.lineGone)
		}

		w.answers("yes")
		if status, out, errs := w.run("uninstall"); status != 0 || errs != "" || !strings.HasSuffix(out, "Type yes to go on: "+comeBack) || strings.Contains(out, "It signs") {
			t.Errorf("%s: the second run = %d %q %q", tt.what, status, out, errs)
		}
		for name, text := range tree(t, home) {
			if strings.Contains(name, "tty1") || strings.Contains(text, "installer") {
				t.Errorf("%s: %s is still there after the second run", tt.what, name)
			}
		}
	}
}

// A session that cannot be removed here has been ended at the arcade all the same. Every failure is
// said, what to do about them once, and the next run says the player is signed out.
func TestUninstallSignsOutOfASessionItCannotRemove(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	w, f, home := atHome(t)
	dir := w.app.Shelf.Dir()
	put(t, filepath.Join(dir, "floor.json"), "{}")
	os.Chmod(dir, 0o500)
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	w.answers("yes")
	status, out, errs := w.run("uninstall")
	want := fit("tty1 could not remove "+dir+"/floor.json: permission denied") + "\n" +
		fit("tty1 could not remove "+dir+"/session.json: permission denied") + "\nRun tty1 uninstall again to finish.\n"
	if status != 1 || errs != want || !strings.HasSuffix(out, "Type yes to go on: ") || len(f.tokens) != 0 {
		t.Errorf("uninstall = %d %q %q, sessions at the arcade %d; want %q and none", status, out, errs, len(f.tokens), want)
	}
	os.Chmod(dir, 0o755)
	w.answers("yes")
	if status, out, errs := w.run("uninstall"); status != 0 || errs != "" || !strings.HasSuffix(out, "Type yes to go on: Signed out.\n"+comeBack) {
		t.Errorf("the second run = %d %q %q", status, out, errs)
	}
	if got := names(tree(t, home)); !slices.Equal(got, []string{".", ".local", ".local/bin", ".local/share"}) {
		t.Errorf("left in the home: %q", got)
	}
}

func TestUninstallOfflineRemovesEverythingHere(t *testing.T) {
	w, f, home := atHome(t)
	w.lived(home)
	f.srv.Close()
	w.answers("yes")
	status, out, errs := w.run("uninstall")
	if status != 0 || errs != "" || !strings.HasSuffix(unfit(out), unfit("Type yes to go on: Signed out here. The arcade could not be reached, so tty1 cannot say whether the session ended at the arcade too. If not, it ends by itself after 180 days unused.\n"+comeBack)) {
		t.Errorf("uninstall with the arcade gone = %d %q %q", status, out, errs)
	}
	if got := names(tree(t, home)); !slices.Equal(got, []string{".", ".local", ".local/bin", ".local/share", ".zshrc"}) {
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
		if status != 0 || errs != "" || !strings.HasSuffix(out, "Type yes to go on: "+tt.says+comeBack) || strings.Contains(out, "It signs kyro out here.") != tt.named {
			t.Errorf("%s: uninstall = %d %q %q, want it to say %q", tt.what, status, out, errs, tt.says)
		}
		if len(f.calls) != tt.calls {
			t.Errorf("%s: the arcade was asked %v, want %d calls", tt.what, f.calls, tt.calls)
		}
		if got := names(tree(t, home)); !slices.Equal(got, []string{".", ".local", ".local/bin", ".local/share"}) {
			t.Errorf("%s: left in the home: %q", tt.what, got)
		}
	}
}

// What uninstall deletes is found from what tty1 was handed, never from the process it is in: a
// test that hands it a home folder cannot reach the one of whoever runs the test.
func TestUninstallLooksInNoHomeButTheOneItWasHanded(t *testing.T) {
	w, _, home := atHome(t)
	w.lived(home)
	other := t.TempDir()
	for _, name := range []string{".zshrc", ".profile", "conf/.zshrc", ".local/bin/tty1", ".local/bin/.tty1-new-1", ".local/share/tty1/floor.json", "data/tty1/floor.json", "tty1/floor.json"} {
		put(t, filepath.Join(other, name), shLine)
	}
	for name, dir := range map[string]string{"HOME": "", "ZDOTDIR": "conf", "XDG_DATA_HOME": "data", "XDG_CONFIG_HOME": ".config", "TTY1_HOME": "tty1"} {
		t.Setenv(name, filepath.Join(other, dir))
	}
	before := tree(t, other)
	w.answers("yes")
	if status, out, errs := w.run("uninstall"); status != 0 || strings.Contains(out, other) {
		t.Errorf("uninstall = %d %q %q", status, out, errs)
	}
	if after := tree(t, other); !maps.Equal(before, after) {
		t.Errorf("the process's own home changed: %q, was %q", names(after), names(before))
	}
	if text, _ := os.ReadFile(filepath.Join(home, ".zshrc")); strings.Contains(string(text), "installer") {
		t.Errorf("the home it was handed still has the line: %q", text)
	}
	// Handed no home, or one that is no full path, it looks in none, and not in the folder it is
	// started in either.
	t.Chdir(other)
	for _, environ := range [][]string{nil, {"HOME="}, {"HOME=."}, {"HOME=" + home, "ZDOTDIR=."}} {
		w.app.Environ = environ
		if got := w.app.lined(); len(got) != 0 {
			t.Errorf("with %q it found %q", environ, got)
		}
	}
}
