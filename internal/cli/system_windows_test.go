package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

// in returns the names in a folder.
func in(t *testing.T, dir string) (names []string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// Windows lets nobody write over a program that runs, nor put another in its place. So the update
// is tried by one that runs: a copy of these tests, which updates its own file.
func TestUpdateReplacesATty1ThatRuns(t *testing.T) {
	const script = "#!/bin/sh\necho tty1 v1.1.0\n"
	if self := os.Getenv("TTY1_TEST_SELF"); self != "" {
		if new := filepath.Join(filepath.Dir(self), "new"); os.WriteFile(new, nil, 0o755) != nil ||
			os.Rename(new, self) == nil || os.WriteFile(self, nil, 0o755) == nil || os.Remove(self) == nil {
			t.Fatal("a program that runs can be replaced, written or removed here, so nothing is tested")
		} else {
			os.Remove(new)
		}
		w := newWorld(t)
		w.app.Self = self
		w.publish("tty1", "v1.1.0", rel{archive: pack(t, entry{name: "./tty1", body: script})})
		if status, out, errs := w.run("update"); status != 0 || out != "tty1 is now v1.1.0, up from v1.0.0.\n" {
			t.Fatalf("update = %d %q %q", status, out, errs)
		}
		w.app.ClearOld() // the old one still runs, so it stays, and nothing is said of it
		if left := in(t, filepath.Dir(self)); len(left) != 2 || !strings.HasPrefix(left[0], ".tty1-old-") || left[1] != "tty1.exe" {
			t.Fatalf("beside tty1 while the old one runs: %q", left)
		}
		return
	}
	test, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	copied, err := os.ReadFile(test)
	if err != nil {
		t.Fatal(err)
	}
	w := newWorld(t)
	if err := os.WriteFile(w.app.Self, copied, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(w.app.Self, "-test.run=^TestUpdateReplacesATty1ThatRuns$")
	cmd.Env = append(os.Environ(), "TTY1_TEST_SELF="+w.app.Self)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if said, err := exec.Command(w.app.Self, "--version").Output(); err != nil || string(said) != "tty1 v1.1.0\n" {
		t.Errorf("the new tty1 = %q, %v", said, err)
	}
	w.app.ClearOld()
	if left := in(t, filepath.Dir(w.app.Self)); !slices.Equal(left, []string{"tty1.exe"}) {
		t.Errorf("beside tty1 at the next start: %q", left)
	}
}

// A new tty1 that cannot be moved in leaves the old one where it was.
func TestTheOldTty1IsPutBackIfTheNewOneCannotBeMovedIn(t *testing.T) {
	w := newWorld(t)
	if err := replace(filepath.Join(t.TempDir(), "nothing here"), w.app.Self); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("replace with no new tty1 = %v", err)
	}
	if text, _ := os.ReadFile(w.app.Self); string(text) != "the tty1 that is running" {
		t.Errorf("tty1 = %q, want the old one back", text)
	}
	if left := in(t, filepath.Dir(w.app.Self)); !slices.Equal(left, []string{"tty1.exe"}) {
		t.Errorf("left beside tty1: %q", left)
	}
}

// Each start clears what updates and the installer left, and nothing else. A new tty1 made within
// the hour may be one that is being moved in now.
func TestAStartClearsWhatUpdatesLeft(t *testing.T) {
	w := newWorld(t)
	bin := filepath.Dir(w.app.Self)
	for _, name := range []string{".tty1-old-1.exe", ".tty1-old.a1.exe", ".tty1-new-1.exe", ".tty1-new.a1.exe", ".tty1-older", "notes.txt"} {
		put(t, filepath.Join(bin, name), "x")
	}
	os.Mkdir(filepath.Join(bin, ".tty1-old-folder"), 0o755)
	w.app.Released = false
	w.app.ClearOld()
	if left := in(t, bin); len(left) != 8 {
		t.Errorf("a tty1 from no release cleared the folder it is in: %q", left)
	}
	w.app.Released = true
	w.app.ClearOld()
	if left, want := in(t, bin), []string{".tty1-new-1.exe", ".tty1-new.a1.exe", ".tty1-old-folder", ".tty1-older", "notes.txt", "tty1.exe"}; !slices.Equal(left, want) {
		t.Errorf("after a start: %q, want %q", left, want)
	}
	w.app.Now = func() time.Time { return time.Now().Add(61 * time.Minute) }
	w.app.ClearOld()
	if left, want := in(t, bin), []string{".tty1-old-folder", ".tty1-older", "notes.txt", "tty1.exe"}; !slices.Equal(left, want) {
		t.Errorf("after a start an hour on: %q, want %q", left, want)
	}
}

// pathKey makes a key of the test's own with a PATH in it, and returns its name and a way to read
// the PATH back as it is written, with its kind. No test touches the key Windows reads.
func pathKey(t *testing.T, path string, kind uint32) (name string, read func() (string, uint32)) {
	t.Helper()
	name = fmt.Sprintf(`Software\tty1-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	key, _, err := registry.CreateKey(registry.CURRENT_USER, name, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		key.Close()
		registry.DeleteKey(registry.CURRENT_USER, name)
	})
	set := key.SetStringValue
	if kind == registry.EXPAND_SZ {
		set = key.SetExpandStringValue
	}
	if err := set("Path", path); err != nil {
		t.Fatal(err)
	}
	return name, func() (string, uint32) {
		path, kind, err := key.GetStringValue("Path")
		if err != nil {
			t.Fatal(err)
		}
		return path, kind
	}
}

// Every entry that names tty1's folder goes from the PATH, however it is written, and every other
// one stays to the byte, as does the kind of the value.
func TestOnlyTty1sFolderComesOffThePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TTY1_TEST_HOME", home)
	dir := filepath.Join(home, "Programs", "tty1")
	const others = `%USERPROFILE%\bin;C:\Tools\;;"C:\Program Files\x";C:\tools`
	for what, tt := range map[string]struct{ path, want string }{
		"first":                    {dir + ";" + others, others},
		"last":                     {others + ";" + dir, others},
		"between":                  {others + ";" + dir + ";" + others, others + ";" + others},
		"alone":                    {dir, ""},
		"in capitals":              {strings.ToUpper(dir) + ";" + others, others},
		"with a backslash":         {dir + `\;` + others, others},
		"through a variable":       {`%tty1_test_home%\Programs\tty1;` + others, others},
		"twice":                    {dir + ";" + others + ";" + strings.ToLower(dir) + `\`, others},
		"not there":                {others, others},
		"a folder in it":           {dir + `\bin;` + others, dir + `\bin;` + others},
		"a folder named near it":   {dir + `2;` + others, dir + `2;` + others},
		"another tty1's folder":    {`C:\Programs\tty1;` + others, `C:\Programs\tty1;` + others},
		"nothing at all":           {"", ""},
		"an empty entry at an end": {dir + ";" + others + ";", others + ";"},
	} {
		for _, kind := range []uint32{registry.SZ, registry.EXPAND_SZ} {
			name, read := pathKey(t, tt.path, kind)
			if held := onPath(name, dir); held != (tt.path != tt.want) {
				t.Errorf("%s: on the PATH = %v", what, held)
			}
			if err := offPath(name, dir); err != nil {
				t.Errorf("%s: %v", what, err)
			}
			if path, now := read(); path != tt.want || now != kind {
				t.Errorf("%s, of kind %d:\n%q of kind %d, want\n%q", what, kind, path, now, tt.want)
			}
		}
	}
	// With no PATH of the user's own, there is nothing to take it off.
	if name := `Software\tty1-test-none`; onPath(name, dir) {
		t.Error("tty1's folder is on a PATH that is not there")
	}
}

// Uninstall takes tty1's folder off the PATH with the rest, and says so before it asks.
func TestUninstallTakesTty1OffThePath(t *testing.T) {
	for _, tt := range []struct {
		what   string
		change func(w *world, bin string)
		answer string
		off    bool
	}{
		{"yes", func(*world, string) {}, "yes", true},
		{"no", func(*world, string) {}, "no", false},
		{"a tty1 from no release", func(w *world, _ string) { w.app.Released = false }, "yes", false},
		{"beside a file of the player's", func(w *world, bin string) { put(w.t, filepath.Join(bin, "mine.exe"), "mine") }, "yes", true},
	} {
		w, _, home := atHome(t)
		w.lived(home)
		bin := filepath.Dir(w.app.Self)
		const others = `%USERPROFILE%\bin;C:\Tools\`
		name, read := pathKey(t, bin+";"+others, registry.EXPAND_SZ)
		w.app.PathKey = name
		tt.change(w, bin)
		w.answers(tt.answer)
		status, out, errs := w.run("uninstall")
		want := bin + ";" + others
		if tt.off {
			want = others
		}
		if path, kind := read(); path != want || kind != registry.EXPAND_SZ {
			t.Errorf("%s: the PATH = %q of kind %d, want %q", tt.what, path, kind, want)
		}
		if named := strings.Contains(out, "\n  tty1's folder from your PATH\n"); named != w.app.Released {
			t.Errorf("%s: uninstall = %d %q %q", tt.what, status, out, errs)
		}
	}
}

// One step that fails leaves tty1 on the PATH, so that a new terminal finds the one that is to
// finish.
func TestTty1StaysOnThePathUntilAllIsRemoved(t *testing.T) {
	w, _, home := atHome(t)
	w.lived(home)
	bin := filepath.Dir(w.app.Self)
	name, read := pathKey(t, bin, registry.SZ)
	w.app.PathKey = name
	held, err := os.Open(filepath.Join(w.app.Shelf.Dir(), "games", "rustwake", "rustwake.exe"))
	if err != nil {
		t.Fatal(err)
	}
	w.answers("yes")
	status, _, errs := w.run("uninstall")
	if path, _ := read(); status != 1 || path != bin || !strings.HasSuffix(errs, "Run tty1 uninstall again to finish.\n") {
		t.Errorf("uninstall with a game's file open = %d %q, the PATH %q", status, errs, path)
	}
	held.Close()
	w.answers("yes")
	status, out, errs := w.run("uninstall")
	if path, _ := read(); status != 0 || path != "" || !strings.HasSuffix(out, w.comeBack()) {
		t.Errorf("uninstall again = %d %q %q, the PATH %q", status, out, errs, path)
	}
	if left := in(t, bin); !slices.Equal(left, []string{"tty1.exe"}) {
		t.Errorf("left beside tty1: %q", left)
	}
}
