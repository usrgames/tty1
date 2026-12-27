package shelf

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"usr.games/tty1/internal/fetch"
)

// stage makes a staged game: a program and a licence, as an archive unpacks.
func stage(t *testing.T, s Shelf, name, body string) string {
	t.Helper()
	dir, err := s.Stage()
	if err != nil {
		t.Fatal(err)
	}
	for file, text := range map[string]string{File(name): body, "LICENSE": "MIT\n"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func manifest(version string) []byte {
	return []byte(`{"schema": 1, "name": "hello", "version": "` + version + `", "files": []}`)
}

func TestAGameIsPutOnTheShelfAndReplacedWhole(t *testing.T) {
	s, err := At(filepath.Join(t.TempDir(), "not", "made", "yet"))
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := s.Version("hello"); ok {
		t.Fatalf("wanted nothing installed on a new shelf, got %s", v)
	}
	if _, ok := s.Program("hello"); ok || len(s.Installed()) != 0 {
		t.Fatal("wanted no program and no games on a new shelf")
	}

	if err := s.Put("hello", stage(t, s, "hello", "the first"), manifest("v1.0.0")); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Version("hello"); v != "v1.0.0" {
		t.Errorf("wanted v1.0.0 installed, got %q", v)
	}
	path, ok := s.Program("hello")
	if got, _ := os.ReadFile(path); !ok || string(got) != "the first" {
		t.Errorf("wanted the program as staged, got %q", got)
	}

	// A file that only the first one had must not outlive it.
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "left-over"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Put("hello", stage(t, s, "hello", "the second"), manifest("v1.1.0")); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Version("hello"); v != "v1.1.0" {
		t.Errorf("wanted v1.1.0 installed, got %q", v)
	}
	if got, _ := os.ReadFile(path); string(got) != "the second" {
		t.Errorf("wanted the second program, got %q", got)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), "left-over")); err == nil {
		t.Error("wanted nothing of the first one left in the game's folder")
	}
	if left, _ := os.ReadDir(filepath.Join(s.Dir(), "staging")); len(left) != 0 {
		t.Errorf("wanted nothing left in staging, got %d entries", len(left))
	}
	if got := s.Installed(); !slices.Equal(got, []string{"hello"}) {
		t.Errorf("wanted hello installed, got %v", got)
	}
}

// What was unpacked has to hold the program it is installed as. If it does not, the game that
// was there stays as it was.
func TestAFolderWithoutItsProgramIsNotPut(t *testing.T) {
	s, _ := At(t.TempDir())
	if err := s.Put("hello", stage(t, s, "hello", "the first"), manifest("v1.0.0")); err != nil {
		t.Fatal(err)
	}
	if err := s.Put("hello", stage(t, s, "goodbye", "another program"), manifest("v2.0.0")); err == nil {
		t.Fatal("wanted a folder with no program named hello refused")
	}
	if v, _ := s.Version("hello"); v != "v1.0.0" {
		t.Errorf("wanted v1.0.0 still installed, got %q", v)
	}
	path, _ := s.Program("hello")
	if got, _ := os.ReadFile(path); string(got) != "the first" {
		t.Errorf("wanted the first program untouched, got %q", got)
	}
}

// The one moment a game is not whole is between moving the old folder aside and moving the new
// one in. If the second move fails, the old game is moved back: a failed update costs nothing.
func TestTheOldGameIsPutBackIfTheNewOneCannotBeMovedIn(t *testing.T) {
	s, _ := At(t.TempDir())
	if err := s.Put("hello", stage(t, s, "hello", "the first"), manifest("v1.0.0")); err != nil {
		t.Fatal(err)
	}
	staged := stage(t, s, "hello", "the second")
	moves := 0
	err := swap(func(from, to string) error {
		if moves++; moves == 2 {
			return errors.New("the disk said no")
		}
		return os.Rename(from, to)
	}, staged, s.game("hello"))
	if err == nil || moves != 3 {
		t.Fatalf("wanted the swap to fail on its second move and make a third to put the old game back, got %v after %d moves", err, moves)
	}
	path, ok := s.Program("hello")
	if got, _ := os.ReadFile(path); !ok || string(got) != "the first" {
		t.Errorf("wanted the first game back in place, got %q, installed: %v", got, ok)
	}
	if v, _ := s.Version("hello"); v != "v1.0.0" {
		t.Errorf("wanted v1.0.0 still installed, got %q", v)
	}
}

// A game's manual page is the file NAME.6 its archive held, and only that: a page with no game
// around it, or a folder of that name, is no page.
func TestAGamesManualPageIsAFileOfAnInstalledGame(t *testing.T) {
	s, _ := At(t.TempDir())
	dir := stage(t, s, "hello", "the program")
	if err := os.WriteFile(filepath.Join(dir, "hello.6"), []byte(".TH HELLO 6\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Put("hello", dir, manifest("v1.0.0")); err != nil {
		t.Fatal(err)
	}
	if path, ok := s.Manual("hello"); !ok || path != filepath.Join(s.Dir(), "games", "hello", "hello.6") {
		t.Errorf("wanted the page of the installed game, got %q, %v", path, ok)
	}

	games := filepath.Join(s.Dir(), "games")
	os.MkdirAll(filepath.Join(games, "orphan"), 0o755)
	os.WriteFile(filepath.Join(games, "orphan", "orphan.6"), []byte("x"), 0o644) // a page, and no game
	if err := s.Put("folder", stage(t, s, "folder", "the program"), manifest("v1.0.0")); err != nil {
		t.Fatal(err)
	}
	os.Mkdir(filepath.Join(games, "folder", "folder.6"), 0o755) // a folder where the page would be
	if err := s.Put("bare", stage(t, s, "bare", "the program"), manifest("v1.0.0")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"orphan", "folder", "bare", "nothing"} {
		if path, ok := s.Manual(name); ok {
			t.Errorf("%s: wanted no page, got %s", name, path)
		}
	}
}

func TestOnlyAWholeGameCountsAsInstalled(t *testing.T) {
	s, _ := At(t.TempDir())
	games := filepath.Join(s.Dir(), "games")
	// A folder with a program and no manifest, one with a manifest and no program, one whose
	// manifest names no version, and a stray file.
	for path, text := range map[string]string{
		File("noman/noman"):    "x",
		"noprog/manifest.json": string(manifest("v1.0.0")),
		File("nover/nover"):    "x",
		"nover/manifest.json":  `{"schema": 1}`,
		"stray":                "x",
	} {
		full := filepath.Join(games, path)
		os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.Installed(); len(got) != 0 {
		t.Errorf("wanted none of them to count as installed, got %v", got)
	}
}

func TestTheShelfIsWhereThePlayerSaysOrUnderTheirHome(t *testing.T) {
	home, _ := os.UserHomeDir()
	kept := filepath.Join(home, ".local", "share", "tty1")
	if runtime.GOOS == "windows" {
		kept = filepath.Join(os.Getenv("LocalAppData"), "tty1")
	}
	data, games := t.TempDir(), t.TempDir()
	for _, tt := range []struct {
		what string
		env  map[string]string
		want string
	}{
		{"nothing said", nil, kept},
		{"XDG_DATA_HOME", map[string]string{"XDG_DATA_HOME": data}, filepath.Join(data, "tty1")},
		{"an XDG_DATA_HOME that is no full path, which the standard says to ignore", map[string]string{"XDG_DATA_HOME": "data"}, kept},
		{"TTY1_HOME, over everything", map[string]string{"TTY1_HOME": games, "XDG_DATA_HOME": data}, games},
	} {
		s, err := Find(func(k string) string { return tt.env[k] })
		if err != nil || s.Dir() != tt.want {
			t.Errorf("%s: wanted %s, got %s and %v", tt.what, tt.want, s.Dir(), err)
		}
	}
}

// A program of several games keeps beside it which of them have rows, and a game's name finds it.
func TestRowsAreKeptBesideTheirProgram(t *testing.T) {
	s, err := At(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetRows("hello", []string{"one"}); err == nil {
		t.Error("wanted rows refused beside a program that is not installed")
	}
	for _, name := range []string{"hello", "other"} {
		if err := s.Put(name, stage(t, s, name, "a program"), manifest("v1.0.0")); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetRows("other", []string{"one", "two"}); err != nil {
		t.Fatal(err)
	}
	if got := s.Rows("other"); !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("wanted other's rows one and two, got %v", got)
	}
	if p, ok := s.Row("two"); !ok || p != "other" {
		t.Errorf("wanted two found in other, got %q %v", p, ok)
	}
	if p, ok := s.Row("hello"); ok {
		t.Errorf("wanted a program's own name found in no rows, got %q", p)
	}

	// A link at the rows' path is replaced, never written through.
	victim := filepath.Join(t.TempDir(), "victim")
	os.WriteFile(victim, []byte("mine"), 0o644)
	rows := filepath.Join(s.Dir(), "games", "hello", "rows.json")
	if err := os.Symlink(victim, rows); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRows("hello", []string{"three"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(victim); string(got) != "mine" {
		t.Errorf("wanted the file the link led to left alone, got %q", got)
	}
	if got := s.Rows("hello"); !slices.Equal(got, []string{"three"}) {
		t.Errorf("wanted hello's rows three, got %v", got)
	}

	// No rows leave nothing beside the program, as before any were kept.
	for range 2 {
		if err := s.SetRows("hello", nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Lstat(rows); !errors.Is(err, os.ErrNotExist) || s.Rows("hello") != nil {
		t.Errorf("wanted no rows beside hello, got %v and %v", err, s.Rows("hello"))
	}

	// Rows beside a program that is gone lead nowhere.
	os.Remove(filepath.Join(s.Dir(), "games", "other", File("other")))
	if p, ok := s.Row("two"); ok || s.Rows("other") != nil {
		t.Errorf("wanted no rows and no program found for two once other is gone, got %q and %v", p, s.Rows("other"))
	}
}

// Holds is asked before a player is told what goes: it says yes to whatever Remove would remove, a
// folder left empty among it, and no to what is the player's alone.
func TestHoldsSaysWhetherThereIsAnythingToRemove(t *testing.T) {
	for _, tt := range []struct {
		what         string
		make         func(dir string) error
		holds, stays bool
	}{
		{"no folder", func(string) error { return nil }, false, false},
		{"an empty folder", func(dir string) error { return os.Mkdir(dir, 0o755) }, true, false},
		{"an empty games", func(dir string) error { return os.MkdirAll(filepath.Join(dir, "games"), 0o755) }, true, false},
		{"a file of tty1's", func(dir string) error {
			return errors.Join(os.Mkdir(dir, 0o755), os.WriteFile(filepath.Join(dir, "floor.json"), nil, 0o644))
		}, true, false},
		{"a file of the player's", func(dir string) error {
			return errors.Join(os.Mkdir(dir, 0o755), os.WriteFile(filepath.Join(dir, "notes"), nil, 0o644))
		}, false, true},
		{"a game of the player's", func(dir string) error { return os.MkdirAll(filepath.Join(dir, "games", "doom"), 0o755) }, false, true},
		{"a link that leads nowhere", func(dir string) error { return os.Symlink("nowhere", dir) }, false, false},
	} {
		s, _ := At(filepath.Join(t.TempDir(), "tty1"))
		if err := tt.make(s.Dir()); err != nil {
			t.Fatal(err)
		}
		if got := s.Holds(); got != tt.holds {
			t.Errorf("%s: Holds = %v, want %v", tt.what, got, tt.holds)
		}
		if more, failed := s.Remove(); more != tt.stays || len(failed) != 0 {
			t.Errorf("%s: Remove = %v, %v, want %v and no failure", tt.what, more, failed, tt.stays)
		}
		if s.Holds() {
			t.Errorf("%s: Holds says there is more to remove after Remove", tt.what)
		}
	}
}

// The shelf imports the standard library alone, so it has the rule for a program's name again.
func TestAStillsNameIsAProgramsName(t *testing.T) {
	for _, name := range []string{"", "a", "putt", "tty1", "2048", "Cat", "my-cat", "my cat", "cat.old", "caf\u00e9", "cat\n",
		strings.Repeat("a", 40), strings.Repeat("a", 41)} {
		if got, want := stillName.MatchString(name+".png"), fetch.Name(name); got != want {
			t.Errorf("%q: a still's name = %v, a program's = %v", name, got, want)
		}
	}
	if stillName.MatchString("puttxpng") || stillName.MatchString("putt.png.bak") {
		t.Error("a still's name need not end in .png")
	}
}
