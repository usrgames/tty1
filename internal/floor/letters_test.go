package floor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// entries returns the lines of the map literal named letters in a Go file: what is drawn, with
// whatever the file calls its row count left out.
func entries(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(data), "\nvar letters = map[rune][")
	if !ok {
		t.Fatalf("%s has no map literal named letters", file)
	}
	_, body, _ = strings.Cut(body, "{\n")
	body, _, ok = strings.Cut(body, "\n}\n")
	if !ok || strings.Count(body, "\n") < 30 {
		t.Fatalf("%s: the map literal named letters does not end as expected", file)
	}
	return body
}

// The letters are the site's own, drawing for drawing. The site's file is read at
// TTY1_BRAND_LETTERS, or in a clone of the site beside this repository; with neither the test
// skips, and CI fetches the site's file and requires the pass.
func TestTheLettersAreTheSites(t *testing.T) {
	site := os.Getenv("TTY1_BRAND_LETTERS")
	if site == "" {
		site = filepath.Join("..", "..", "..", "usr.games", "internal", "brand", "letters.go")
		if _, err := os.Stat(site); err != nil {
			t.Skip("no copy of the site's letters: set TTY1_BRAND_LETTERS to its internal/brand/letters.go")
		}
	}
	if got, want := entries(t, "letters.go"), entries(t, site); got != want {
		t.Errorf("the letters differ from the site's %s:\n%s\nwant\n%s", site, got, want)
	}
}

// Every character a game's name may have, and those of the sign, are drawn: lowercase letters
// the studio uses and digits are as the site has them, and what it has not drawn is said.
func TestLetteredSaysWhatIsDrawn(t *testing.T) {
	for text, want := range map[string]bool{"#!/usr/games": true, "breakshot(6)": true, "jump(6)": false, "": false, "ringroll(6)": true, "Putt(6)": false} {
		if got := lettered(text); got != want {
			t.Errorf("lettered(%q) = %v, want %v", text, got, want)
		}
	}
	if _, w := cells("#!/usr/games"); w != 71 {
		t.Errorf("the sign is %d cells wide, want 71", w)
	}
}
