//go:build unix

package cli

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// The tests of what uninstall does where a startup file puts tty1 on the PATH, a file has an owner's
// mode and a running program can be deleted. uninstall_windows_test.go has what it does instead on
// Windows.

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
		"It signs mira out here. The account stays: to delete it too,\nrun tty1 account delete first.\n\n" +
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
