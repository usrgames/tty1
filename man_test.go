//go:build linux || darwin

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// standInCat returns a folder holding a man that prints the file it is handed, with the shell's
// own words only: the folder is the whole PATH, so there is no cat for it to call.
func standInCat(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\nwhile IFS= read -r line || [ -n \"$line\" ]; do printf '%s\\n' \"$line\"; done < \"$1\"\n"
	if err := os.WriteFile(filepath.Join(dir, "man"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// The manual page and the full help are two accounts of one program, so a command in one is in the
// other. The page also says where tty1 writes, what it reads from the environment, and what its
// exit statuses mean: a page that lost one of those is caught here.
func TestThePageNamesEveryCommandTheHelpNames(t *testing.T) {
	help, err := tty1(nil, "help", "all").Output()
	if err != nil {
		t.Fatal(err)
	}
	// In a manual page's source a hyphen that is to stay a hyphen is written \-.
	page := strings.ReplaceAll(string(manual), `\-`, "-")
	// A command is in the page twice: once in the synopsis, once where it is described. The two
	// parts are read apart, since the same line in one would otherwise stand in for the other.
	_, rest, _ := strings.Cut(page, ".SH SYNOPSIS\n")
	synopsis, rest, _ := strings.Cut(rest, ".SH DESCRIPTION\n")
	description, _, found := strings.Cut(rest, ".SH ")
	if !found || synopsis == "" || description == "" {
		t.Fatal("the page no longer has a synopsis, then a description, then more: find them again")
	}
	commands := 0
	for _, line := range strings.Split(string(help), "\n") {
		words := strings.Fields(line)
		if !strings.HasPrefix(line, "  tty1 ") || len(words) < 2 {
			continue
		}
		commands++
		// tty1 alone, with nothing after it, opens the floor.
		if strings.HasPrefix(line, "  tty1  ") {
			if !strings.HasPrefix(synopsis, ".B tty1\n.br\n") {
				t.Errorf("the help names `tty1` alone, and the page's synopsis does not")
			}
			if !strings.Contains(description, ".TP\n.B tty1\n") {
				t.Errorf("the help names `tty1` alone, and the page does not describe it")
			}
			continue
		}
		// A game's name alone, as in tty1 NAME, is a word the player puts in: italic in the page.
		if words[1] == "NAME" {
			if !strings.Contains(synopsis, ".B tty1\n.I name\n") {
				t.Errorf("the help names `tty1 NAME`, and the page's synopsis does not")
			}
			if !strings.Contains(description, `.BI "tty1 " name`) {
				t.Errorf("the help names `tty1 NAME`, and the page does not describe it")
			}
			continue
		}
		// A command that takes a word, as account takes delete, has it on the same line.
		if !strings.Contains(synopsis, ".B tty1 "+words[1]+"\n") && !strings.Contains(synopsis, ".B tty1 "+strings.Join(words[1:min(3, len(words))], " ")+"\n") {
			t.Errorf("the help names `tty1 %s`, and the page's synopsis does not", words[1])
		}
		if !strings.Contains(description, "tty1 "+words[1]) {
			t.Errorf("the help names `tty1 %s`, and the page does not describe it", words[1])
		}
	}
	if commands < 8 {
		t.Fatalf("found only %d commands in the help, which this test reads line by line: has its layout changed?", commands)
	}
	// The short help points at tty1 help all, which is not a line of the full help.
	if !strings.Contains(synopsis, ".B tty1 help\n.RB [ all ]\n") || !strings.Contains(description, `.BR "tty1 help " [ all ]`) {
		t.Error("the short help points at `tty1 help all`, and the page's synopsis or description does not name it")
	}
	for _, want := range []string{
		".SH FILES", "~/.local/share/tty1/games/", "~/.local/share/tty1/staging/", "~/.local/share/tty1/man/tty1.1", "~/.local/share/tty1/session.json",
		"~/.local/share/tty1/floor.json", "~/.local/share/tty1/pictures/",
		".SH ENVIRONMENT", ".B TTY1_HOME", ".B TTY1_SITE", ".B TTY1_RELEASES", ".B TTY1_RELAY", ".B TTY1_PLAY", ".B TTY1_USES", ".B TTY1_FLOOR", ".B NO_COLOR", ".B XDG_DATA_HOME",
		".SH EXIT STATUS", ".B 0\n", ".B 1\n", ".B 2\n",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("wanted the page to hold %q", want)
		}
	}
}

// What a token for playing may do is said to players twice, in the README and in the manual page,
// and in the same words: all of what it does, and that it cannot spend or change an account.
func TestTheTokenForPlayingIsSaidToDoWhatItDoes(t *testing.T) {
	const does = "opens the arcade's lobby, posts your runs and reads the day's board as you, and does nothing else: it cannot spend your tickets or change your account."
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"README.md": string(readme), "man/tty1.1": string(manual)} {
		// A sentence runs over lines in the page's source, and over none in the README.
		if !strings.Contains(strings.Join(strings.Fields(text), " "), does) {
			t.Errorf("%s: wanted it to say that a token for playing %s", name, does)
		}
	}
}

// The real program shows the page that is built into it: with a stand-in man first on the PATH,
// `tty1 man` hands it a file that holds man/tty1.1 as it is in this repository.
func TestTheRealProgramCarriesItsPage(t *testing.T) {
	home := t.TempDir()
	cmd := tty1([]string{"TTY1_HOME=" + home, "PATH=" + standInCat(t)}, "man")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("tty1 man: %v", err)
	}
	if string(out) != string(manual) {
		t.Errorf("wanted man handed the page as it is written, %d bytes, got %d bytes", len(manual), len(out))
	}
}
