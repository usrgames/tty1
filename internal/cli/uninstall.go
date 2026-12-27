package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"usr.games/tty1/internal/words"
)

// installerLines are the lines the site's installer adds to a shell's startup file so that new
// terminals find tty1, for sh, bash and zsh, and for fish. They are a contract with install.sh in
// usrgames/usr.games, to the byte: a line is taken out only if it is one of these, whole.
var installerLines = []string{
	`export PATH="$HOME/.local/bin:$PATH" # added by tty1's installer`,
	`fish_add_path ~/.local/bin # added by tty1's installer`,
}

// uninstall removes tty1 from this computer, once the player has read what goes and typed yes. A
// step that fails is said and the rest goes on, but tty1 itself stays, so that a second run, which
// passes over what is gone, can finish.
func (a *App) uninstall(ctx context.Context) int {
	dir, holds, lined := a.Shelf.Dir(), a.Shelf.Holds(), a.lined()
	// Windows keeps the file of a running program, so there tty1 removes the rest and says what is
	// left to delete.
	windows, bin := a.OS == "windows", filepath.Dir(a.Self)
	pathed := windows && a.Released && onPath(a.PathKey, bin)
	s, signedIn, unusable := a.toEnd()
	stays := fmt.Sprintf("tty1 itself, at %s, was not installed from a release,\nso it stays. Remove it the way you got it.", Clean(a.Self))
	if !a.Released && !holds && len(lined) == 0 {
		fmt.Fprintln(a.Out, "There is nothing to remove.")
		fmt.Fprintln(a.Out, fit(stays))
		return 0
	}

	fmt.Fprintln(a.Out, "This removes tty1 from this computer:")
	fmt.Fprintln(a.Out)
	if holds {
		fmt.Fprintln(a.Out, fit("  the games, pictures and settings in "+Clean(dir)))
	}
	switch {
	case a.Released && windows:
		fmt.Fprintln(a.Out, fit("  tty1 itself, at "+Clean(a.Self)+", which you delete at the end"))
	case a.Released:
		fmt.Fprintln(a.Out, fit("  tty1 itself, at "+Clean(a.Self)))
	}
	if pathed {
		fmt.Fprintln(a.Out, "  tty1's folder from your PATH")
	}
	for _, file := range lined {
		fmt.Fprintln(a.Out, fit("  the line the installer added to "+Clean(file)))
	}
	if signedIn {
		fmt.Fprintf(a.Out, "\nIt signs %s out here. The account stays: to delete it too,\nrun tty1 account delete first.\n", s.Handle)
	}
	fmt.Fprintln(a.Out)
	// No answer, at the end of the input or at Ctrl-C, is not a yes.
	if typed, _ := a.ask(ctx, words.Ask); typed != "yes" {
		return a.status(errors.New("Nothing was removed."))
	}

	switch {
	case unusable != nil:
		// It was made at another relay than the one tty1 is pointed at, or cannot be read: its
		// token is sent nowhere, and it goes with the folder.
		fmt.Fprintln(a.Out, words.NotTold)
	case signedIn:
		// Its error is a session file that cannot be removed, which the shelf says below.
		if said, err := a.signOut(ctx, s); err == nil {
			fmt.Fprintln(a.Out, fit(said))
		}
		// Stopped while the arcade was asked, as by Ctrl-C.
		if ctx.Err() != nil {
			return a.status(errors.New("Nothing was removed."))
		}
	}

	failed := false
	try := func(thing string, err error) {
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			return
		}
		// The system's own reason, without the call and the path around it.
		var reason syscall.Errno
		if errors.As(err, &reason) {
			err = reason
		}
		failed = true
		fmt.Fprintln(a.Err, fit(fmt.Sprintf("tty1 could not remove %s: %s", Clean(thing), Clean(err.Error()))))
	}
	more, left := a.Shelf.Remove()
	for _, e := range left {
		try(e.Path, e.Err)
	}
	if more && !failed {
		fmt.Fprintln(a.Out, fit(Clean(dir)+" holds files tty1 did not make, so the folder stays."))
	}
	// tty1 stays once a step has failed, and so does the line, or a new terminal would not find the
	// tty1 that is to finish.
	if !failed {
		for _, file := range lined {
			try("the line the installer added to "+file, unline(file))
		}
	}
	if a.Released {
		beside, _ := os.ReadDir(bin)
		for _, e := range beside {
			if leftover(a.OS, e.Name()) && !e.IsDir() {
				path := filepath.Join(bin, e.Name())
				try(path, os.Remove(path))
			}
		}
		if !failed && pathed {
			try("tty1's folder from your PATH", offPath(a.PathKey, bin))
		}
		if !failed && !windows {
			try(a.Self, os.Remove(a.Self))
		}
	}
	switch {
	case failed:
		fmt.Fprintln(a.Err, "Run tty1 uninstall again to finish.")
		return 1
	case a.Released && windows:
		remains, at := "folder", bin
		if !a.alone(bin) { // the folder holds something of the player's
			remains, at = "file", a.Self
		}
		fmt.Fprintf(a.Out, "The games and what tty1 kept are removed, and its folder is off your PATH.\nWindows keeps tty1's own file while it runs. To finish, delete this %s:\n", remains)
		fmt.Fprintln(a.Out, Clean(at))
		fmt.Fprintln(a.Out, "To come back:\nirm https://usr.games/install.ps1 | iex")
	case a.Released:
		fmt.Fprintln(a.Out, "tty1 is removed. To come back:\ncurl -fsSL https://usr.games/install.sh | sh")
	default:
		fmt.Fprintln(a.Out, fit(stays))
	}
	return 0
}

// leftover reports whether a file beside tty1 is a new tty1 that an update, or the installer, was
// stopped before moving in, or on Windows an old one either moved aside while it ran.
func leftover(goos, name string) bool {
	return strings.HasPrefix(name, ".tty1-new-") || strings.HasPrefix(name, ".tty1-new.") ||
		goos == "windows" && (strings.HasPrefix(name, ".tty1-old-") || strings.HasPrefix(name, ".tty1-old."))
}

// alone reports whether a folder holds tty1, what its updates left, and nothing else.
func (a *App) alone(bin string) bool {
	entries, err := os.ReadDir(bin)
	return err == nil && !slices.ContainsFunc(entries, func(e fs.DirEntry) bool {
		return !leftover(a.OS, e.Name()) && !strings.EqualFold(e.Name(), filepath.Base(a.Self))
	})
}

// ClearOld removes, on Windows, what an update that has ended left beside tty1. It is for the start
// of a tty1 from a release, whose folder is its own.
func (a *App) ClearOld() {
	if a.Released {
		clearOld(filepath.Dir(a.Self), a.Now())
	}
}

// lined returns the startup files that hold the installer's line, each once however many names
// lead to it, or none while other programs are in ~/.local/bin, which would be lost without it.
// Where they are is read from the environment tty1 was handed, never from the process's own. On
// Windows no file holds it: the PATH is in the registry.
func (a *App) lined() []string {
	if a.OS == "windows" {
		return nil
	}
	home := a.env("HOME")
	if !filepath.IsAbs(home) || a.shared(filepath.Join(home, ".local", "bin")) {
		return nil
	}
	var names []string
	if dir := a.env("ZDOTDIR"); filepath.IsAbs(dir) {
		names = append(names, filepath.Join(dir, ".zshrc"))
	}
	for _, name := range []string{".zshrc", ".bash_profile", ".bash_login", ".profile", ".bashrc", ".config/fish/config.fish"} {
		names = append(names, filepath.Join(home, name))
	}
	var files []string
	seen := map[string]bool{}
	for _, name := range names {
		file, err := filepath.EvalSymlinks(name)
		if err != nil || seen[file] {
			continue
		}
		seen[file] = true
		if _, held, _ := without(file); held {
			files = append(files, name)
		}
	}
	return files
}

// shared reports whether a folder holds a program that is not the tty1 to be removed. One that
// cannot be looked at, such as a link to a disk that is not there now, is taken for a program.
func (a *App) shared(bin string) bool {
	entries, err := os.ReadDir(bin)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	var self os.FileInfo
	if a.Released {
		self, _ = os.Stat(a.Self)
	}
	return slices.ContainsFunc(entries, func(e fs.DirEntry) bool {
		if leftover(a.OS, e.Name()) {
			return false
		}
		info, err := os.Stat(filepath.Join(bin, e.Name()))
		if err != nil {
			return true
		}
		return !info.IsDir() && info.Mode()&0o111 != 0 && !(self != nil && os.SameFile(self, info))
	})
}

// without returns what a startup file holds without the installer's lines, and whether it holds
// one. Anything but a plain file holds none.
func without(file string) (rest []byte, held bool, err error) {
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() {
		return nil, false, err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, false, err
	}
	for line := range bytes.Lines(data) {
		if slices.Contains(installerLines, string(bytes.TrimSuffix(line, []byte("\n")))) {
			held = true
		} else {
			rest = append(rest, line...)
		}
	}
	return rest, held, nil
}

// unline takes the installer's lines out of a startup file, which keeps its every other byte, its
// mode and its owner, and stays even if that leaves it empty. The file a link leads to is the one
// changed. It is written beside and moved into place, so it is whole at every moment.
func unline(name string) error {
	file, err := filepath.EvalSymlinks(name)
	if err != nil {
		return err
	}
	rest, held, err := without(file)
	if err != nil || !held {
		return err
	}
	// The move asks no leave of the file itself, so one its owner made read-only is refused here.
	f, err := os.OpenFile(file, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".tty1-line-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(rest)
	if err == nil {
		err = keepOwner(tmp, info)
	}
	if err == nil {
		err = tmp.Chmod(info.Mode())
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), file)
	}
	return err
}
