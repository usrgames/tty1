package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"usr.games/tty1/internal/fetch"
)

// man shows a manual page with the machine's own man, which takes tty1's place as a game does:
// the page an installed game's archive held, or tty1's own, which is built into the program.
// It needs no network. Windows has no man, so there it says where the site shows the page.
func (a *App) man(rest []string) error {
	name := "tty1"
	if len(rest) == 1 {
		name = rest[0]
	}
	var page string
	program := name // whose page it is
	switch {
	case !fetch.Name(name):
		return fmt.Errorf("%q is not the name of a game. tty1 ls lists them.", name)
	case name == "tty1" && a.OS == "windows": // the site has it
	case name == "tty1":
		var err error
		if page, err = a.ownPage(); err != nil {
			return fmt.Errorf("tty1 could not write its manual page where man can read it: %w.", err)
		}
	case reserved[name]:
		return fmt.Errorf("%s is not a game, and tty1 holds no page for it.", name)
	default:
		// A game of a program's is in the program's page.
		var installed, ok bool
		if program, installed = a.home(name); !installed {
			return fmt.Errorf("%s is not installed, and its manual page comes with it. tty1 install %s brings it home.", name, name)
		}
		if page, ok = a.Shelf.Manual(program); !ok {
			return fmt.Errorf("%s came without a manual page.", name)
		}
	}
	if a.OS == "windows" {
		fmt.Fprintf(a.Out, "The manual for %s is at https://usr.games/man/%s\n", name, program)
		return nil
	}
	man, err := exec.LookPath("man")
	if err != nil {
		return fmt.Errorf("This machine has no man to show a page with. The file %s holds the page.", page)
	}
	if err := a.Exec(man, []string{"man", page}, a.Environ); err != nil {
		return fmt.Errorf("tty1 could not start man: %w.", err)
	}
	return nil
}

// ownPage writes tty1's manual page into its folder, since man reads a page from a file, and
// returns where. It is written beside and moved into place, so that whatever is at that path,
// a link included, is replaced and never written through.
func (a *App) ownPage() (string, error) {
	dir := filepath.Join(a.Shelf.Dir(), "man")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, "page-")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(a.Manual)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o644)
	}
	page := filepath.Join(dir, "tty1.1")
	if err == nil {
		err = os.Rename(tmp.Name(), page)
	}
	return page, err
}
