package cli

import (
	"maps"
	"strings"
	"testing"
)

// The week's card as the arcade deals it: its dates, how many of its boxes are punched, each box
// by game and stamp, and what a box pays, nothing until the card pays.
func TestCardShowsTheWeeksBoxesAndWhatABoxPays(t *testing.T) {
	w, f := signedInAs(t, "kyro")
	boxes := "This week's card, 7 Dec to 13 Dec (UTC)   3 of 8\n\n" +
		"●  round      played\n" +
		"●  round      par\n" +
		"○  breakshot  played\n" +
		"○  breakshot  par\n" +
		"●  ringroll   played\n" +
		"○  barrage    played\n" +
		"○  typebar    played\n" +
		"○  putt       played\n"
	for pays, want := range map[any]string{
		0:      boxes + "\nThe card pays nothing yet. A new card comes each Monday.\n",
		5:      boxes + "\nEach box pays 5 tickets, once. A new card comes each Monday.\n",
		1:      boxes + "\nEach box pays 1 ticket, once. A new card comes each Monday.\n",
		nil:    boxes, // what tty1 does not know is left out
		"five": boxes,
		-5:     boxes,
	} {
		f.set(func() { f.card["pays"] = pays })
		if status, out, errs := w.run("card"); status != 0 || out != want {
			t.Errorf("card paying %v = %d %q %q, want %q", pays, status, out, errs, want)
		}
	}
	f.set(func() { delete(f.card, "pays") })
	if _, out, _ := w.run("card"); out != boxes {
		t.Errorf("card with no pays = %q, want the boxes alone", out)
	}
}

// A week the arcade deals no card, a card the player turned off, and an arcade from before the
// card each say so in a line, and none of them is a failure.
func TestNoCardAnOffCardAndAnArcadeWithoutOneAreSaidSo(t *testing.T) {
	w, f := signedInAs(t, "kyro")
	for name, c := range map[string]struct {
		change func()
		want   string
	}{
		"no boxes":            {func() { f.card["boxes"] = []any{} }, "The arcade has no card this week.\n"},
		"off":                 {func() { f.cardOff[me] = true }, "Your card is off. tty1 card --on turns it on again.\n"},
		"off with no boxes":   {func() { f.card["boxes"], f.cardOff[me] = []any{}, true }, "Your card is off. tty1 card --on turns it on again.\n"},
		"an arcade before it": {func() { f.card = nil }, "The arcade has no card this week.\n"},
	} {
		f.set(func() {
			f.card, f.cardOff = maps.Clone(fakeCard), map[string]bool{}
			c.change()
		})
		if status, out, errs := w.run("card"); status != 0 || out != c.want || errs != "" {
			t.Errorf("card with %s = %d %q %q, want %q", name, status, out, errs, c.want)
		}
	}
}

// --off and --on set the player's choice at the arcade, with their session alone, and say what
// it does; the card shows it.
func TestCardOffAndOnSetTheChoice(t *testing.T) {
	w, f := signedInAs(t, "kyro")
	status, out, _ := w.run("card", "--off")
	if want := "Your card is off. Runs punch no boxes, and the card pays nothing.\ntty1 card --on turns it on again.\n"; status != 0 || out != want {
		t.Errorf("card --off = %d %q, want %q", status, out, want)
	}
	f.set(func() {
		if !f.cardOff[me] {
			t.Error("card --off left the card on at the arcade")
		}
	})
	if _, out, _ := w.run("card"); out != "Your card is off. tty1 card --on turns it on again.\n" {
		t.Errorf("card after --off = %q", out)
	}
	// Asked twice, it is still off: it sets the choice, it does not flip it.
	if status, _, _ := w.run("card", "--off"); status != 0 {
		t.Errorf("card --off again = %d", status)
	}
	if status, out, _ := w.run("card", "--on"); status != 0 || out != "Your card is on. It counts from your next run.\n" {
		t.Errorf("card --on = %d %q", status, out)
	}
	f.set(func() {
		if f.cardOff[me] {
			t.Error("card --on left the card off at the arcade")
		}
	})
	if _, out, _ := w.run("card"); !strings.HasPrefix(out, "This week's card") {
		t.Errorf("card after --on = %q, want the boxes", out)
	}
	if calls := f.asked("PUT /v2/card"); len(calls) != 3 {
		t.Errorf("sent %q, want three switches", calls)
	}
	for _, args := range [][]string{{"card", "--hide"}, {"card", "--off", "--on"}, {"card", "off"}} {
		if status, _, _ := w.run(args...); status != 2 {
			t.Errorf("%v = %d, want 2", args, status)
		}
	}
}
