// Package shelf is where installed games live: one folder of tty1's own, with a folder for each
// game holding what its archive held, the manifest that vouched for it, and, for a program of
// several games, which of them the site's list gives rows of their own. No game is put on the
// player's PATH, so removing this one folder removes every game tty1 installed. Remove, for tty1
// uninstall, removes by name what tty1 made in it, and the folder only if nothing else is there.
package shelf

import (
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
)

// Shelf is the folder of installed games.
type Shelf struct{ dir string }

// Find returns the shelf's place: $TTY1_HOME if it is set, else tty1 under $XDG_DATA_HOME, else
// ~/.local/share/tty1, on a Mac as on Linux, since that is where a terminal's programs keep theirs,
// and %LOCALAPPDATA%\tty1 on Windows.
func Find(getenv func(string) string) (Shelf, error) {
	if dir := getenv("TTY1_HOME"); dir != "" {
		return At(dir)
	}
	if dir := getenv("XDG_DATA_HOME"); filepath.IsAbs(dir) {
		return At(filepath.Join(dir, "tty1"))
	}
	find, under := os.UserHomeDir, filepath.Join(".local", "share", "tty1")
	if runtime.GOOS == "windows" {
		find, under = os.UserCacheDir, "tty1"
	}
	home, err := find()
	if err != nil {
		return Shelf{}, fmt.Errorf("tty1 keeps its games under your home folder, and could not find it: %w", err)
	}
	return At(filepath.Join(home, under))
}

// File returns the name of the file a program is in. Windows starts only a file that ends in .exe.
func File(program string) string {
	if runtime.GOOS == "windows" {
		return program + ".exe"
	}
	return program
}

// At returns the shelf in the folder dir, which need not exist yet.
func At(dir string) (Shelf, error) {
	abs, err := filepath.Abs(dir)
	return Shelf{abs}, err
}

// Dir returns the folder everything is kept in.
func (s Shelf) Dir() string { return s.dir }

func (s Shelf) game(name string) string { return filepath.Join(s.dir, "games", name) }

// Session returns the file a signed-in player's session is kept in.
func (s Shelf) Session() string { return filepath.Join(s.dir, "session.json") }

// Version returns the version of the game that is installed, as the manifest it was installed
// with says. This manifest was checked when it was put here and is read as it was left.
func (s Shelf) Version(name string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(s.game(name), "manifest.json"))
	if err != nil {
		return "", false
	}
	var m struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(data, &m) != nil || m.Version == "" {
		return "", false
	}
	return m.Version, true
}

// Program returns the path of an installed game's program.
func (s Shelf) Program(name string) (string, bool) {
	path := filepath.Join(s.game(name), File(name))
	info, err := os.Stat(path)
	if _, installed := s.Version(name); !installed || err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return path, true
}

// Manual returns the path of an installed game's manual page, which its archive held as NAME.6:
// the studio files its games in section 6 of the manual.
func (s Shelf) Manual(name string) (string, bool) {
	path := filepath.Join(s.game(name), name+".6")
	info, err := os.Stat(path)
	if _, installed := s.Program(name); !installed || err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return path, true
}

// Installed returns the names of the games that are installed, from A to Z.
func (s Shelf) Installed() []string {
	entries, _ := os.ReadDir(filepath.Join(s.dir, "games"))
	var names []string
	for _, e := range entries {
		if _, ok := s.Program(e.Name()); ok {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names
}

// Rows returns the games an installed program holds that the site's list gives rows of their
// own, as tty1 last wrote them beside it, so that a game's name finds its program with no network.
func (s Shelf) Rows(name string) []string {
	if _, ok := s.Program(name); !ok {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(s.game(name), "rows.json"))
	var rows []string
	if err != nil || json.Unmarshal(data, &rows) != nil {
		return nil
	}
	return rows
}

// SetRows writes the rows of an installed program beside it, in place of what it had, and with
// none leaves nothing. It is written beside and moved into place, so that a link at its path is
// replaced, never written through.
func (s Shelf) SetRows(name string, rows []string) error {
	if _, ok := s.Program(name); !ok {
		return fmt.Errorf("%s is not installed", name)
	}
	path := filepath.Join(s.game(name), "rows.json")
	if len(rows) == 0 {
		if err := os.Remove(path); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.game(name), ".rows-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	return err
}

// Row returns the installed program that holds the game of a row, if one does: the first from
// A to Z, should two.
func (s Shelf) Row(row string) (string, bool) {
	for _, name := range s.Installed() {
		if slices.Contains(s.Rows(name), row) {
			return name, true
		}
	}
	return "", false
}

// Stage returns a new, empty folder to unpack a game into, on the same disk as the shelf so
// that Put can move it into place in one step. Whoever asks for it removes it if it is not Put.
func (s Shelf) Stage() (string, error) {
	staging := filepath.Join(s.dir, "staging")
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return "", err
	}
	return os.MkdirTemp(staging, "game-")
}

// Put makes the staged folder the installed game name, with the manifest that vouched for what
// is in it, in place of whatever was installed. The game is whole at every moment but one: the
// old folder is moved aside, the new one moved in, and only then is the old one removed. If the
// new one cannot be moved in, the old one is moved back.
func (s Shelf) Put(name, staged string, manifest []byte) error {
	if info, err := os.Stat(filepath.Join(staged, File(name))); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("the archive holds no program named %s", name)
	}
	if err := os.WriteFile(filepath.Join(staged, "manifest.json"), manifest, 0o644); err != nil {
		return err
	}
	dst := s.game(name)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return swap(os.Rename, staged, dst)
}

// swap moves the folder staged to dst, in the stead of what is there. The move is handed in so
// that a test can make it fail part way, which a real disk will not do on request.
func swap(move func(from, to string) error, staged, dst string) error {
	aside := staged + ".old"
	had := true
	if err := move(dst, aside); errors.Is(err, os.ErrNotExist) {
		had = false
	} else if err != nil {
		return err
	}
	if err := move(staged, dst); err != nil {
		if had {
			move(aside, dst)
		}
		return err
	}
	if had {
		os.RemoveAll(aside)
	}
	return nil
}

// The names of what tty1 makes in its folder: the files, and the folders with what it makes in
// each. A game in games is known by the manifest it was installed with, and not by its name, and a
// still in pictures by its size too, since a folder of that name can be the player's own.
var (
	ownFiles   = []string{"floor.json", ".floor-*", "session.json", ".session-*"}
	ownFolders = map[string][]string{
		"games":    nil,
		"staging":  {"game-[0-9]*", "archive-[0-9]*"},
		"pictures": {".floor-*"},
		"man":      {"tty1.1", "page-*"},
	}
	// The name of a still: a program's, as fetch.Name has it.
	stillName = regexp.MustCompile(`^[a-z][a-z0-9]{0,39}\.png$`)
)

// made returns what tty1 made in its folder, as the paths to remove, then the folders to remove
// after them if that leaves them empty, tty1's own last. TTY1_HOME can point at a folder of the
// player's, so whatever is not known to be tty1's is left out. The names are read from the disk
// and never asked for: on a Mac, where a name matches in any case, ~/Pictures would answer to
// pictures. unread is each folder that could not be read.
func (s Shelf) made() (paths, holders []string, unread []*fs.PathError) {
	list := func(dir string) []fs.DirEntry {
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			unread = append(unread, &fs.PathError{Op: "remove", Path: dir, Err: err})
		}
		return entries
	}
	link := func(e fs.DirEntry) bool { return e.Type()&fs.ModeSymlink != 0 }
	named := func(e fs.DirEntry, names []string) bool {
		return slices.ContainsFunc(names, func(name string) bool {
			ok, _ := filepath.Match(name, e.Name())
			return ok
		})
	}
	for _, e := range list(s.dir) {
		path := filepath.Join(s.dir, e.Name())
		names, folder := ownFolders[e.Name()]
		switch {
		case folder && e.IsDir():
			for _, in := range list(path) {
				ours := named(in, names)
				switch e.Name() {
				case "games":
					ours = link(in) || s.installed(in.Name())
				case "pictures":
					ours = ours && !in.IsDir() || s.still(in)
				case "man":
					ours = ours && !in.IsDir()
				}
				if ours {
					paths = append(paths, filepath.Join(path, in.Name()))
				}
			}
			holders = append(holders, path)
		case folder && link(e), named(e, ownFiles) && !e.IsDir():
			paths = append(paths, path)
		}
	}
	// A link where the folder would be is the player's own, and stays.
	if info, err := os.Lstat(s.dir); err == nil && info.IsDir() {
		holders = append(holders, s.dir)
	}
	return paths, holders, unread
}

// installed reports whether the folder of a name in games is one tty1 put there: it holds the
// manifest of the program of that name.
func (s Shelf) installed(name string) bool {
	data, err := os.ReadFile(filepath.Join(s.game(name), "manifest.json"))
	var m struct {
		Name string `json:"name"`
	}
	return err == nil && json.Unmarshal(data, &m) == nil && m.Name == name
}

// still reports whether a file in pictures is a game's still that the floor kept: it has a
// program's name and the size of every still the site has published. Only the start of it is read,
// so one cut short on the disk is known too, unless next to nothing of it is left.
func (s Shelf) still(e fs.DirEntry) bool {
	if !e.Type().IsRegular() || !stillName.MatchString(e.Name()) {
		return false
	}
	f, err := os.Open(filepath.Join(s.dir, "pictures", e.Name()))
	if err != nil {
		return false
	}
	defer f.Close()
	size, err := png.DecodeConfig(f)
	return err == nil && size.Width == 1320 && size.Height == 672
}

// Holds reports whether Remove has anything to remove.
func (s Shelf) Holds() bool {
	paths, holders, unread := s.made()
	return len(paths)+len(unread) > 0 || slices.ContainsFunc(holders, empty)
}

// Remove removes what tty1 made in its folder, then the folder if nothing else is in it. A link is
// removed and never followed, but for the folder itself: if that is a link, what tty1 made where
// it leads goes, and the link stays. What cannot be removed is returned, and stops nothing else.
// more reports whether the folder still holds anything.
func (s Shelf) Remove() (more bool, failed []*fs.PathError) {
	paths, holders, failed := s.made()
	try := func(path string, err error) {
		if err != nil {
			failed = append(failed, &fs.PathError{Op: "remove", Path: path, Err: err})
		}
	}
	for _, path := range paths {
		try(path, remove(path))
	}
	for _, dir := range holders {
		if empty(dir) {
			try(dir, os.Remove(dir))
		}
	}
	left, _ := os.ReadDir(s.dir)
	return len(left) > 0, failed
}

// remove removes a file, a link and not what it leads to, or a folder whole. A manifest goes last:
// what is left of a game removed in part is known by it the next time.
func remove(path string) error {
	if info, err := os.Lstat(path); err == nil && info.IsDir() {
		inside, _ := os.ReadDir(path)
		for _, e := range inside {
			if e.Name() == "manifest.json" {
				continue
			}
			if err := os.RemoveAll(filepath.Join(path, e.Name())); err != nil {
				return err
			}
		}
	}
	return os.RemoveAll(path)
}

func empty(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) == 0
}
