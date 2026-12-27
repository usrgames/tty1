package floor

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"glonk.dev/engine"
)

// The form the floor opens in: the word over the setting over full, off before everything,
// still for NO_COLOR and a slow link, and full only when due.
func TestTheFormIsTheWordTheSettingAndTheDay(t *testing.T) {
	today, v := "2026-12-09", "v0.10.0"
	seen := state{IntroDay: today, IntroVersion: v}
	for _, c := range []struct {
		why          string
		word         string
		s            state
		noColor, slw bool
		want         Form
	}{
		{"no file", "", state{}, false, false, Full},
		{"played today at this version", "", seen, false, false, Short},
		{"played yesterday", "", state{IntroDay: "2026-12-08", IntroVersion: v}, false, false, Full},
		{"played at another version", "", state{IntroDay: today, IntroVersion: "v0.9.0"}, false, false, Full},
		{"set full, due", "", state{Intro: "full"}, false, false, Full},
		{"set full, played", "", state{Intro: "full", IntroDay: today, IntroVersion: v}, false, false, Short},
		{"set still", "", state{Intro: "still"}, false, false, Still},
		{"set short", "", state{Intro: "short"}, false, false, Short},
		{"set off", "", state{Intro: "off"}, false, false, Off},
		{"word full over off", "full", state{Intro: "off"}, false, false, Full},
		{"word full, played", "full", seen, false, false, Short},
		{"word still over full", "still", state{Intro: "full"}, false, false, Still},
		{"word short over still", "short", state{Intro: "still"}, false, false, Short},
		{"word off over full", "off", state{Intro: "full"}, false, false, Off},
		{"an unknown word", "loud", state{Intro: "short"}, false, false, Short},
		{"an unknown word, no setting", "FULL", state{}, false, false, Full},
		{"an unknown setting", "", state{Intro: "loud"}, false, false, Full},
		{"NO_COLOR", "", state{}, true, false, Still},
		{"NO_COLOR, short", "short", state{}, true, false, Still},
		{"NO_COLOR, off", "off", state{}, true, false, Off},
		{"slow", "", state{}, false, true, Still},
		{"slow, set off", "", state{Intro: "off"}, false, true, Off},
	} {
		if got := opening(c.word, c.s, today, v, c.noColor, c.slw); got != c.want {
			t.Errorf("%s: got form %d, want %d", c.why, got, c.want)
		}
	}
}

// The day is UTC's: in a zone ahead of UTC, 23:59 and 00:01 there are one UTC day apart from
// what the clock on the wall says.
func TestTheDayIsCountedInUTC(t *testing.T) {
	dir := t.TempDir()
	ahead := time.FixedZone("ahead", 9*3600)
	night := time.Date(2026, 12, 10, 0, 1, 0, 0, ahead) // 2026-12-09 15:01 UTC
	played(dir, night, "v1")
	if got := Opening(dir, "", time.Date(2026, 12, 10, 8, 59, 0, 0, ahead), "v1", false, false); got != Short {
		t.Errorf("08:59 ahead is still 2026-12-09 in UTC: got form %d, want short", got)
	}
	if got := Opening(dir, "", time.Date(2026, 12, 10, 9, 1, 0, 0, ahead), "v1", false, false); got != Full {
		t.Errorf("09:01 ahead is 2026-12-10 in UTC: got form %d, want full", got)
	}
	played(dir, time.Date(2026, 12, 10, 23, 59, 0, 0, ahead), "v1") // 14:59 UTC
	if got := Opening(dir, "", time.Date(2026, 12, 11, 0, 1, 0, 0, ahead), "v1", false, false); got != Short {
		t.Errorf("00:01 ahead, the same UTC day as 23:59: got form %d, want short", got)
	}
}

// A broken floor.json is no file; one that cannot be written leaves every launch full, and is no
// failure. Choosing full forgets the day, and the file keeps what the floor kept before.
func TestTheFormsFileIsKeptBesideTheFloors(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "floor.json"), []byte(`{"intro": "off", `), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Opening(dir, "", day9, "v1", false, false); got != Full {
		t.Errorf("a broken file: got form %d, want full", got)
	}
	if err := Started(dir, "putt", day9); err != nil {
		t.Fatal(err)
	}
	played(dir, day9, "v1")
	choose(dir, "short")
	if s := load(dir); s.Intro != "short" || s.IntroDay != "2026-12-09" || s.IntroVersion != "v1" || s.Day != "2026-12-09" || len(s.Lit) != 1 {
		t.Errorf("wanted the setting, the day played and the lit game kept, got %+v", s)
	}
	choose(dir, "full")
	if s := load(dir); s.Intro != "full" || s.IntroDay != "" || len(s.Lit) != 1 {
		t.Errorf("choosing full keeps the setting and forgets the day, got %+v", s)
	}
	if Opening(dir, "", day9, "v1", false, false) != Full {
		t.Error("wanted full on the launch after choosing it")
	}

	if os.Geteuid() == 0 || runtime.GOOS == "windows" {
		return // root writes anywhere, and on Windows a folder has no mode against it
	}
	ro := filepath.Join(t.TempDir(), "ro")
	if err := os.Mkdir(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	played(ro, day9, "v1")
	choose(ro, "off")
	if got := Opening(ro, "", day9, "v1", false, false); got != Full {
		t.Errorf("a folder that cannot be written: got form %d, want full every time", got)
	}
}

// The day is marked when Enter starts Develop, and only then: Q on the title leaves it unmarked,
// as does a form that is not full, all the way to the floor.
func TestTheDayIsMarkedWhenEnterStartsDevelop(t *testing.T) {
	for _, c := range []struct {
		form Form
		key  engine.Key
		want string
	}{
		{Full, 'q', ""},
		{Full, engine.KeyEscape, ""},
		{Full, engine.KeyDown, ""},
		{Full, engine.KeyEnter, "2026-12-09"},
		{Full, ' ', "2026-12-09"},
		{Short, engine.KeyEnter, ""},
		{Still, engine.KeyEnter, ""},
	} {
		tr := opened(t, c.form, 80, 24, True)
		tr.press(c.key)
		if s := load(tr.f.dir); s.IntroDay != c.want || c.want != "" && s.IntroVersion != "v0.10.0" {
			t.Errorf("form %d, key %v: wanted the day %q marked, got %+v", c.form, c.key, c.want, s)
		}
		if c.want == "" && c.key == engine.KeyEnter {
			tr.after(10) // the floor
			if s := load(tr.f.dir); s.IntroDay != "" || tr.f.phase != phFloor {
				t.Errorf("form %d: wanted the floor with the day unmarked, got phase %d and %+v", c.form, tr.f.phase, s)
			}
		}
	}
}

// The You page's Intro row, a player's and a guest's: Left and Right walk full, still, short and
// off, each kept at once and said in the strip, and choosing full forgets the day it played. The
// cards after take the form the setting gives, as Opening reads it.
func TestTheIntroIsSetOnYou(t *testing.T) {
	for _, h := range []*house{aDay(), {list: three()}} {
		tr := open(t, h, t.TempDir(), 80, 24, True)
		tr.listed(3)
		played(tr.f.dir, day9, "v1")
		tr.to('6', "You", shows("Intro"))
		if h.handle != "" {
			tr.until("the plan", shows("Plan"))
		}
		tr.press(engine.KeyDown)
		tr.until("full's words", shows("The sign rises and the floor comes up out of the dark, once a"))
		for _, step := range []struct {
			k    engine.Key
			word string
			said string
			form Form // the cards' from now on
		}{
			{engine.KeyRight, "still", "The title holds still and the floor comes in whole steps.", Still},
			{engine.KeyRight, "short", "The title is there at once, and the floor soon after.", Short},
			{engine.KeyRight, "off", "No title. The floor is there at once.", Off},
			{engine.KeyRight, "off", "No title. The floor is there at once.", Off},
			{engine.KeyLeft, "short", "The title is there at once, and the floor soon after.", Short},
		} {
			tr.press(step.k)
			if s := load(tr.f.dir); s.Intro != step.word || s.IntroDay != "2026-12-09" || tr.f.form != step.form {
				t.Errorf("%v: wanted %s kept with the day and form %d, got %+v and %d", step.k, step.word, step.form, s, tr.f.form)
			}
			if screen := tr.fb.String(); !strings.Contains(screen, step.said) || !strings.Contains(screen, "←→ change") {
				t.Errorf("%v: wanted %q in the strip, got\n%s", step.k, step.said, screen)
			}
		}
		tr.press(engine.KeyLeft)
		tr.press(engine.KeyLeft)
		if s := load(tr.f.dir); s.Intro != "full" || s.IntroDay != "" || tr.f.form != Full {
			t.Errorf("wanted full kept, the day forgotten and the cards' form full, got %+v and %d", s, tr.f.form)
		}
		if tr.press(engine.KeyEnter); tr.f.field != nil || tr.f.busy {
			t.Error("Enter on the Intro row did something")
		}
		// As Opening reads it: TTY1_INTRO goes before the setting, and a slow terminal or
		// NO_COLOR holds the cards still.
		tr.f.word = "off"
		if tr.press(engine.KeyRight); tr.f.form != Off {
			t.Errorf("TTY1_INTRO=off, still set: wanted the cards' form off, got %d", tr.f.form)
		}
		tr.f.word, tr.f.slow = "", true
		if tr.press(engine.KeyLeft); tr.f.form != Still {
			t.Errorf("a slow terminal, full set: wanted the cards' form still, got %d", tr.f.form)
		}
		tr.f.slow, tr.f.colours = false, None
		tr.press(engine.KeyRight)
		if tr.press(engine.KeyRight); tr.f.form != Still {
			t.Errorf("NO_COLOR, short set: wanted the cards' form still, got %d", tr.f.form)
		}
	}
}

// An intro setting floor.json cannot keep sets the cards' form all the same, by the same rule, for
// as long as the floor is open.
func TestAnIntroSetThatCannotBeKeptSetsTheCardsAllTheSame(t *testing.T) {
	if os.Geteuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("root writes anywhere, and on Windows a folder has no mode against it")
	}
	tr := open(t, &house{list: three()}, t.TempDir(), 80, 24, True)
	tr.listed(3)
	played(tr.f.dir, day9, "v1")
	if err := os.Chmod(tr.f.dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(tr.f.dir, 0o700) })
	tr.to('6', "You", shows("Intro"))
	tr.press(engine.KeyDown)
	for _, step := range []struct {
		k    engine.Key
		form Form
	}{{engine.KeyRight, Still}, {engine.KeyRight, Short}, {engine.KeyRight, Off}, {engine.KeyLeft, Short}} {
		if tr.press(step.k); tr.f.form != step.form || load(tr.f.dir).Intro != "" {
			t.Errorf("%v: wanted the cards' form %d with nothing kept, got %d and %+v", step.k, step.form, tr.f.form, load(tr.f.dir))
		}
	}
	tr.f.slow = true
	if tr.press(engine.KeyLeft); tr.f.form != Still {
		t.Errorf("a slow terminal, still set: wanted the cards' form still, got %d", tr.f.form)
	}
	tr.f.slow, tr.f.word = false, "off"
	if tr.press(engine.KeyRight); tr.f.form != Off {
		t.Errorf("TTY1_INTRO=off, short set: wanted the cards' form off, got %d", tr.f.form)
	}
}

// s on the Intro row takes a guest to the sign-in row, with the field ready.
func TestSOnTheIntroRowGoesToTheSignIn(t *testing.T) {
	tr := open(t, &house{list: three()}, t.TempDir(), 80, 24, True)
	tr.listed(3)
	tr.to('6', "You", shows("Intro"))
	tr.press(engine.KeyDown)
	if on := tr.f.youOn(tr.f.youRows()); on != "intro" {
		t.Fatalf("wanted the Intro row, got %q", on)
	}
	tr.press('s')
	if on := tr.f.youOn(tr.f.youRows()); on != "signin" || tr.f.field == nil {
		t.Errorf("wanted the sign-in row with its field, got %q and field %v", on, tr.f.field != nil)
	}
}
