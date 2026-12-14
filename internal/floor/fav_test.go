package floor

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"usr.games/tty1/internal/fetch"
)

// names returns the floor's games in the wall's order.
func (tr *trip) names() []string {
	var names []string
	for _, t := range tr.f.tiles {
		names = append(names, t.Name)
	}
	return names
}

// faced returns the game the cursor is on.
func (tr *trip) faced() string { return tr.f.tiles[tr.f.sel].Name }

// The favourites are kept in floor.json under "fav", by name, and read back. With none the file
// holds no "fav", as before favourites; one that is not a list of names reads as none.
func TestFavouritesAreKeptByName(t *testing.T) {
	dir := t.TempDir()
	if err := (state{Fav: []string{"putt", "rustwake"}}).save(dir); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "floor.json"))
	if !strings.Contains(string(data), `"fav":["putt","rustwake"]`) {
		t.Errorf("wanted the favourites under fav, got %s", data)
	}
	if got := load(dir).Fav; !slices.Equal(got, []string{"putt", "rustwake"}) {
		t.Errorf("read the favourites as %q", got)
	}
	if err := (state{Day: "2026-12-09"}).save(dir); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "floor.json")); strings.Contains(string(data), "fav") {
		t.Errorf("wanted no fav with no favourites, got %s", data)
	}
	for _, bad := range []string{`{"fav": "putt"}`, `{"fav": [1, 2]}`, `{"fav": {"putt": true}}`, `{"fav": ["putt"`} {
		os.WriteFile(filepath.Join(dir, "floor.json"), []byte(bad), 0o600)
		if got := load(dir).Fav; got != nil {
			t.Errorf("%s: read the favourites as %q, wanted none", bad, got)
		}
	}
}

// At launch the favourites come first, A to Z, then the rest in the list's order: among the games
// home before the list comes in, and among the list's once it does. A favourite the list no longer
// gives is dropped from floor.json, though the list has no game new; with no list, none is, since
// the games home are not all.
func TestFavouritesComeFirstAtLaunch(t *testing.T) {
	dir := t.TempDir()
	(state{Shown: []string{"breakshot", "putt", "rustwake"}, Fav: []string{"rustwake", "gone", "barrage"}}).save(dir)
	// barrage is home and no longer on the list, so it comes after the list's games.
	list := append(three(), Row{Name: "barrage", Ready: true})
	home := []Row{{Name: "rustwake", Ready: true}, {Name: "barrage", Ready: true}, {Name: "breakshot", Ready: true}}
	h := &house{home: home, list: list, listed: make(chan struct{})}
	tr := open(t, h, dir, 80, 24, True)
	if got := tr.names(); !slices.Equal(got, []string{"barrage", "rustwake", "breakshot"}) {
		t.Errorf("the games home in the order %q", got)
	}
	close(h.listed)
	tr.listed(4)
	if got := tr.names(); !slices.Equal(got, []string{"barrage", "rustwake", "breakshot", "putt"}) {
		t.Errorf("the list in the order %q", got)
	}
	if got := load(dir).Fav; !slices.Equal(got, []string{"rustwake", "barrage"}) {
		t.Errorf("kept the favourites %q, wanted gone dropped", got)
	}
	if !slices.Equal(names(h.list), []string{"breakshot", "putt", "rustwake", "barrage"}) {
		t.Errorf("the list given was changed to %q", names(h.list))
	}

	dir = t.TempDir()
	(state{Fav: []string{"putt", "rustwake"}}).save(dir)
	h = &house{home: []Row{{Name: "rustwake", Ready: true}}, listErr: fetch.ErrUnreachable}
	tr = open(t, h, dir, 80, 24, True)
	tr.until("the line", shows("The arcade did not answer."))
	if got := load(dir).Fav; !slices.Equal(got, []string{"putt", "rustwake"}) {
		t.Errorf("with no list, kept the favourites %q", got)
	}
}

func names(rows []Row) []string {
	var names []string
	for _, r := range rows {
		names = append(names, r.Name)
	}
	return names
}

// F on Games marks the game faced as a favourite, with a * by its name, and again unmarks it,
// kept at once. Nothing moves, not even when the list comes in after it: the order waits for the
// next launch. F on another page marks nothing.
func TestFMarksAFavouriteAndTheOrderWaitsForTheNextLaunch(t *testing.T) {
	dir := t.TempDir()
	(state{Fav: []string{"rustwake"}}).save(dir)
	h := &house{home: []Row{{Name: "rustwake", Ready: true}}, list: three(), listed: make(chan struct{})}
	tr := open(t, h, dir, 80, 24, True)
	tr.until("the floor", shows("rustwake(6)*"))
	tr.press('f')
	if screen := tr.fb.String(); strings.Contains(screen, "rustwake(6)*") || load(dir).Fav != nil {
		t.Errorf("F kept %q and showed\n%s", load(dir).Fav, screen)
	}
	close(h.listed)
	tr.listed(3)
	if got := tr.names(); !slices.Equal(got, []string{"rustwake", "breakshot", "putt"}) || tr.faced() != "rustwake" {
		t.Errorf("after F the list came in as %q, faced %s", got, tr.faced())
	}

	tr.press('f')
	tr.press('j')
	tr.press('j')
	tr.press('F')
	if got := tr.names(); !slices.Equal(got, []string{"rustwake", "breakshot", "putt"}) || tr.faced() != "putt" {
		t.Errorf("after F the wall is %q, faced %s", got, tr.faced())
	}
	tr.until("putt's mark", shows("putt(6)*"))
	if got := load(dir).Fav; !slices.Equal(got, []string{"rustwake", "putt"}) {
		t.Errorf("kept %q", got)
	}
	tr.press('f')
	if screen := tr.fb.String(); strings.Contains(screen, "putt(6)*") || !slices.Equal(load(dir).Fav, []string{"rustwake"}) {
		t.Errorf("F again kept %q and showed\n%s", load(dir).Fav, screen)
	}
	tr.press('f')
	tr.press('2')
	tr.press('f')
	tr.press('1')
	if got := load(dir).Fav; !slices.Equal(got, []string{"rustwake", "putt"}) {
		t.Errorf("F on Today: kept %q", got)
	}

	tr = open(t, h, dir, 80, 24, True)
	tr.listed(3)
	if got := tr.names(); !slices.Equal(got, []string{"putt", "rustwake", "breakshot"}) {
		t.Errorf("the next launch in the order %q", got)
	}
}

// A favourite's * is beside its name at each size, with the longest name and its stamps in the
// narrowest column, and with no colour: the mark is a character, never a colour.
func TestAFavouritesMarkFitsBesideItsStamps(t *testing.T) {
	for _, c := range []struct {
		w, h int
		col  Colours
	}{{60, 16, True}, {80, 24, True}, {120, 40, True}, {80, 24, None}, {120, 40, None}} {
		dir := t.TempDir()
		(state{Fav: []string{"breakshot"}}).save(dir)
		h := &house{list: three(), handle: "ada", stamps: stampsOf(t, `{"has": {"breakshot": ["played", "par", "ace"]}, "yours": [{"game": "breakshot", "stamp": "played"}]}`)}
		tr := open(t, h, dir, c.w, c.h, c.col)
		screen := tr.until("the stamps", shows("●○○"))
		found := false
		for _, line := range strings.Split(screen, "\n") {
			if strings.Contains(line, "breakshot(6)*") {
				found = strings.Contains(line, "●○○")
			}
		}
		if !found || strings.Count(screen, "*") != 1 {
			t.Errorf("at %dx%d in %v wanted breakshot's mark beside its stamps, and one alone, got\n%s", c.w, c.h, c.col, screen)
		}
	}
}
