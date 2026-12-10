package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

const me = "player@example.com"

// rich signs kyro in with tickets, and returns the world and its arcade.
func rich(t *testing.T, tickets int) (*world, *fakeArcade) {
	t.Helper()
	w, f := signedInAs(t, "kyro")
	f.set(func() { f.balance[me] = tickets })
	return w, f
}

// set changes what the fake arcade holds, between calls.
func (f *fakeArcade) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

// spends returns the calls the arcade had that redeem or choose, and forgets every call.
func (f *fakeArcade) spends() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var calls []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, "POST /v2/prizes/") || strings.HasPrefix(c, "PUT /v2/uses/") {
			calls = append(calls, c)
		}
	}
	f.calls = nil
	return calls
}

const hint = "\nTo trade tickets for a prize: tty1 redeem mark dot.\nTo use one of yours: tty1 use mark dot.\n"

func TestPrizesShowsTheCounterAndWhatIsYours(t *testing.T) {
	w, f := rich(t, 412)
	want := "You have 412 tickets.\n\n" +
		"MARKS, beside your handle\n" +
		"  dot        •     20\n" +
		"  spade      ♠     40\n" +
		"TITLES, on your profile\n" +
		"  night-owl       300\n" +
		"FELTS, for breakshot's table\n" +
		"  green          free  yours, in use\n" +
		"  blue            400\n" +
		"CUES, for breakshot\n" +
		"  maple          free  yours, in use\n" +
		"  ebony          1500\n" + hint
	if status, out, errs := w.run("prizes"); status != 0 || out != want {
		t.Errorf("prizes = %d %q, want\n%s\ngot\n%s", status, errs, want, out)
	}

	// What is yours and what is in use are marked, and a default out of use is yours all the
	// same. A kind tty1 has no heading for is headed by its name, a mark it does not print is
	// listed without one, and a prize it cannot name, or whose price is no count, is left out.
	f.set(func() {
		f.balance[me] = 1
		f.owned[me] = map[string]bool{"mark dot": true, "felt blue": true, "mark spade": true}
		f.using[me] = map[string]string{"mark": "dot", "felt": "blue"}
		f.stock = append(f.stock,
			map[string]any{"kind": "hat", "name": "top", "price": 5, "game": "rustwake"},
			map[string]any{"kind": "mark", "name": "odd", "price": 7, "shows": "\x1b[31m"},
			map[string]any{"kind": "Mark", "name": "x", "price": 7},
			map[string]any{"kind": "mark", "name": "a b", "price": 7},
			map[string]any{"kind": "mark", "name": "free", "price": 0},
			map[string]any{"kind": "mark", "name": "gift", "price": "free"},
			map[string]any{"kind": "mark", "name": "half", "price": 1.5},
			map[string]any{"kind": "mark", "name": "far", "price": 7, "game": "../x"})
	})
	want = "You have 1 ticket.\n\n" +
		"MARKS, beside your handle\n" +
		"  dot        •     20  yours, in use\n" +
		"  spade      ♠     40  yours\n" +
		"TITLES, on your profile\n" +
		"  night-owl       300\n" +
		"FELTS, for breakshot's table\n" +
		"  green          free  yours\n" +
		"  blue            400  yours, in use\n" +
		"CUES, for breakshot\n" +
		"  maple          free  yours, in use\n" +
		"  ebony          1500\n" +
		"HATS, for rustwake\n" +
		"  top               5\n" +
		"MARKS, beside your handle\n" +
		"  odd               7\n" + hint
	if status, out, errs := w.run("prizes"); status != 0 || out != want {
		t.Errorf("prizes with some redeemed = %d %q, want\n%s\ngot\n%s", status, errs, want, out)
	}

	f.set(func() { f.balance[me], f.stock = 0, nil })
	if status, out, _ := w.run("prizes"); status != 0 || out != "You have no tickets.\n\nThe counter is empty for now.\n" {
		t.Errorf("prizes with nothing on the counter = %d %q", status, out)
	}
	if status, _, _ := w.run("prizes", "mark"); status != 2 {
		t.Errorf("prizes with a word after it = %d, want 2", status)
	}
}

func TestRedeemAsksThenTradesTheTickets(t *testing.T) {
	w, f := rich(t, 412)
	w.answers("yes")
	asked := "The blue felt costs 400 of your 412 tickets.\nA prize cannot be traded back.\nType yes to go on: "
	if status, out, errs := w.run("redeem", "felt", "blue"); status != 0 || out != asked+"The blue felt is yours. 12 tickets left.\n" || errs != "" {
		t.Errorf("redeem felt blue = %d %q %q", status, out, errs)
	}
	if got := f.spends(); !slices.Equal(got, []string{"POST /v2/prizes/felt/blue"}) {
		t.Errorf("the arcade was asked %v, want the one redeem", got)
	}

	// A name of two words is one prize, and the last tickets are said as they are.
	for _, c := range []struct {
		tickets int
		args    []string
		left    string
	}{{321, []string{"title", "night", "owl"}, "The night owl title is yours. 21 tickets left.\n"}, {21, []string{"mark", "dot"}, "The dot mark is yours. 1 ticket left.\n"}, {40, []string{"mark", "spade"}, "The spade mark is yours. No tickets left.\n"}} {
		f.set(func() { f.balance[me] = c.tickets })
		w.answers("yes")
		if status, out, errs := w.run(append([]string{"redeem"}, c.args...)...); status != 0 || !strings.HasSuffix(out, "Type yes to go on: "+c.left) {
			t.Errorf("redeem %v with %d tickets = %d %q %q, want it to end %q", c.args, c.tickets, status, out, errs, c.left)
		}
	}
	if got := f.spends(); !slices.Equal(got, []string{"POST /v2/prizes/title/night-owl", "POST /v2/prizes/mark/dot", "POST /v2/prizes/mark/spade"}) {
		t.Errorf("the arcade was asked %v, want the three redeems, the title by its name", got)
	}
}

// Nothing is spent, and the arcade is not asked to spend, without the word yes, or when it is
// plain beforehand that the redeem cannot be.
func TestRedeemSpendsNothingWithoutAYes(t *testing.T) {
	w, f := rich(t, 50)
	f.set(func() { f.owned[me] = map[string]bool{"felt blue": true} })
	asked := "The dot mark costs 20 of your 50 tickets.\nA prize cannot be traded back.\nType yes to go on: "
	for _, c := range []struct {
		args    []string
		answer  string
		tickets int
		out     string
		errs    string
	}{
		{[]string{"mark", "dot"}, "no", 50, asked, "Nothing was redeemed.\n"},
		{[]string{"mark", "dot"}, "y", 50, asked, "Nothing was redeemed.\n"},
		{[]string{"mark", "dot"}, "Yes", 50, asked, "Nothing was redeemed.\n"},
		{[]string{"mark", "dot"}, "yes please", 50, asked, "Nothing was redeemed.\n"},
		{[]string{"mark", "dot"}, "", 50, asked, "Nothing was redeemed.\n"},
		{[]string{"felt", "blue"}, "yes", 500, "", "The blue felt is already yours. tty1 use felt blue puts it in use.\n"},
		{[]string{"cue", "ebony"}, "yes", 50, "", "The ebony cue costs 1500 tickets, and you have 50.\n"},
		{[]string{"mark", "spade"}, "yes", 0, "", "The spade mark costs 40 tickets, and you have none.\n"},
		{[]string{"mark", "dot"}, "yes", 19, "", "The dot mark costs 20 tickets, and you have 19.\n"},
		{[]string{"felt", "green"}, "yes", 50, "", "The green felt is the one everyone has, so there is nothing to redeem.\n"},
		{[]string{"mark", "none"}, "yes", 50, "", "The counter has no mark named none. tty1 prizes lists them.\n"},
		{[]string{"mark", "moon"}, "yes", 50, "", "The counter has no mark named moon. tty1 prizes lists them.\n"},
		{[]string{"hat", "top"}, "yes", 50, "", "The counter has no hat named top. tty1 prizes lists them.\n"},
	} {
		f.set(func() { f.balance[me] = c.tickets })
		w.answers(c.answer)
		if status, out, errs := w.run(append([]string{"redeem"}, c.args...)...); status != 1 || out != c.out || errs != c.errs {
			t.Errorf("redeem %v, answered %q with %d tickets = %d %q %q, want 1 %q %q", c.args, c.answer, c.tickets, status, out, errs, c.out, c.errs)
		}
	}
	// The input ending at the question is no yes.
	f.set(func() { f.balance[me] = 50 })
	w.app.In, w.app.prompter = strings.NewReader(""), nil
	if status, _, errs := w.run("redeem", "mark", "dot"); status != 1 || errs != "Nothing was done.\n" {
		t.Errorf("redeem with the input ended at the question = %d %q", status, errs)
	}
	if got := f.spends(); len(got) != 0 {
		t.Errorf("the arcade was asked %v, want no redeem at all", got)
	}
	if n := f.balance[me]; n != 50 {
		t.Errorf("%d tickets are left of 50, want all of them", n)
	}

	// What the arcade refuses after the yes is said as plainly: the tickets went meanwhile, or
	// the prize was redeemed from elsewhere.
	f.set(func() { f.short = true })
	w.answers("yes")
	if status, _, errs := w.run("redeem", "mark", "dot"); status != 1 || unfit(errs) != "The dot mark costs 20 tickets, and you no longer have them. Nothing was redeemed. " {
		t.Errorf("a redeem the arcade found short = %d %q", status, errs)
	}
	f.set(func() { f.short, f.stale, f.balance[me] = false, true, 500 })
	w.answers("yes")
	if status, _, errs := w.run("redeem", "felt", "blue"); status != 1 || errs != "The blue felt is already yours. tty1 use felt blue puts it in use.\n" {
		t.Errorf("a redeem of a prize redeemed meanwhile = %d %q", status, errs)
	}
	if n := f.balance[me]; n != 500 {
		t.Errorf("%d tickets are left of 500 after two refusals, want all of them", n)
	}

	for _, args := range [][]string{{"redeem"}, {"redeem", "felt"}, {"redeem", "Felt", "blue"}, {"redeem", "felt", "Blue!"}, {"redeem", "felt", "../x"}, {"use"}, {"use", "felt"}, {"use", "felt", "a/b"}} {
		if status, _, errs := w.run(args...); status != 2 || !strings.Contains(errs, "takes a kind and a name, as in: tty1 "+args[0]+" felt blue") {
			t.Errorf("%v = %d %q, want 2 and how to say it", args, status, errs)
		}
	}
	if got := f.spends(); !slices.Equal(got, []string{"POST /v2/prizes/mark/dot", "POST /v2/prizes/felt/blue"}) {
		t.Errorf("the arcade was asked %v, want only the two redeems it refused", got)
	}
}

// Once the yes is in, tty1 never says that nothing happened unless the arcade said so. A redeem
// that reached the arcade spends the tickets whether or not its answer comes back: tty1 says it
// cannot tell, and where to look. Each time here the arcade did redeem.
func TestAfterTheYesNoAnswerIsNotNothingDone(t *testing.T) {
	const cannot = " cannot say whether the tickets were spent. tty1 prizes shows whether the blue felt is yours.\n"
	for _, c := range []struct {
		what string
		lost func(w http.ResponseWriter, r *http.Request, stop func()) // what becomes of the answer
		errs string
	}{
		{"tty1 stopped while the answer was on its way", func(w http.ResponseWriter, r *http.Request, stop func()) {
			stop()
			// The answer is held back until tty1 has hung up, so that it cannot come first.
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
			}
		}, "tty1 was stopped before the arcade answered, so it" + cannot},
		{"the line cut before the answer", func(http.ResponseWriter, *http.Request, func()) {
			panic(http.ErrAbortHandler)
		}, "The arcade could not be reached, so tty1" + cannot},
		{"the page DigitalOcean's edge shows in the answer's place", func(w http.ResponseWriter, r *http.Request, stop func()) {
			w.WriteHeader(http.StatusGatewayTimeout)
			io.WriteString(w, "<!DOCTYPE html><p>Error code: 503</p>")
		}, "The arcade did not answer, so tty1" + cannot},
		{"an answer that says nothing of the tickets left", func(w http.ResponseWriter, r *http.Request, stop func()) {
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"tickets":"twelve"}`)
		}, "The arcade did not answer, so tty1" + cannot},
	} {
		w, f := rich(t, 412)
		ctx, stop := context.WithCancel(context.Background())
		f.set(func() {
			f.around = func(rw http.ResponseWriter, r *http.Request, arcade http.HandlerFunc) {
				if r.Method != http.MethodPost {
					arcade(rw, r)
					return
				}
				arcade(httptest.NewRecorder(), r) // the arcade redeems, and its answer goes nowhere
				c.lost(rw, r, stop)
			}
		})
		w.answers("yes")
		w.err.Reset()
		status := w.app.Run(ctx, []string{"redeem", "felt", "blue"})
		stop()
		if errs := w.err.String(); status != 1 || unfit(errs) != unfit(c.errs) {
			t.Errorf("%s: redeem = %d %q, want 1 %q", c.what, status, errs, c.errs)
		}
		f.set(func() {
			if !f.owned[me]["felt blue"] || f.balance[me] != 12 {
				t.Errorf("%s: the arcade holds %d tickets and the blue felt is the player's: %v; the test wants a redeem that went through", c.what, f.balance[me], f.owned[me]["felt blue"])
			}
		})
	}

	// Before the yes nothing was asked for, so stopped then, nothing was done.
	w, f := rich(t, 412)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	f.set(func() {
		f.around = func(rw http.ResponseWriter, r *http.Request, arcade http.HandlerFunc) {
			stop()
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
			}
		}
	})
	w.answers("yes")
	w.err.Reset()
	if status := w.app.Run(ctx, []string{"redeem", "felt", "blue"}); status != 1 || w.err.String() != "Nothing was done.\n" {
		t.Errorf("redeem stopped while it read the counter = %d %q, want 1 and nothing done", status, w.err.String())
	}
	if got := f.spends(); len(got) != 0 {
		t.Errorf("the arcade was asked %v, want no redeem", got)
	}
}

// The price a yes was given for is the price that is taken, or nothing is: the price shown goes
// with the redeem, and the arcade refuses one whose price is no longer the prize's.
func TestRedeemTakesThePriceItShowedOrNothing(t *testing.T) {
	w, f := rich(t, 412)
	f.set(func() {
		f.around = func(rw http.ResponseWriter, r *http.Request, arcade http.HandlerFunc) {
			if r.Method == http.MethodPost { // the stock changes while the question waits
				f.set(func() { f.stock[0] = map[string]any{"kind": "mark", "name": "dot", "price": 400, "shows": "•"} })
			}
			arcade(rw, r)
		}
	})
	w.answers("yes")
	asked := "The dot mark costs 20 of your 412 tickets.\nA prize cannot be traded back.\nType yes to go on: "
	said := "The dot mark costs a different number of tickets now, so nothing was redeemed. tty1 prizes shows what it costs.\n"
	if status, out, errs := w.run("redeem", "mark", "dot"); status != 1 || out != asked || unfit(errs) != unfit(said) {
		t.Errorf("redeem of a prize whose price changed after the question = %d %q %q, want 1 %q %q", status, out, errs, asked, said)
	}
	if got := f.spends(); !slices.Equal(got, []string{"POST /v2/prizes/mark/dot"}) {
		t.Errorf("the arcade was asked %v, want the one redeem it refused", got)
	}
	f.set(func() {
		if f.balance[me] != 412 || f.owned[me]["mark dot"] {
			t.Errorf("%d tickets are left of 412, and the dot is the player's: %v; want nothing taken", f.balance[me], f.owned[me]["mark dot"])
		}
	})
}

func TestUseSaysWhatItChanged(t *testing.T) {
	w, f := rich(t, 0)
	f.set(func() { f.owned[me] = map[string]bool{"mark dot": true, "felt blue": true, "title night-owl": true} })
	for _, c := range []struct {
		args   []string
		status int
		said   string
	}{
		{[]string{"felt", "blue"}, 0, "Your felt is blue from your next game.\n"},
		{[]string{"mark", "dot"}, 0, "Your handle shows the dot mark now.\n"},
		{[]string{"title", "night", "owl"}, 0, "Your profile shows the title night owl now.\n"},
		{[]string{"title", "night-owl"}, 0, "Your profile shows the title night owl now.\n"},
		{[]string{"cue", "maple"}, 0, "Your cue is maple from your next game.\n"},
		{[]string{"cue", "ebony"}, 1, "The ebony cue is not yours yet.\nTo trade tickets for it: tty1 redeem cue ebony.\n"},
		{[]string{"mark", "spade"}, 1, "The spade mark is not yours yet.\nTo trade tickets for it: tty1 redeem mark spade.\n"},
		{[]string{"hat", "top"}, 1, "The counter has no hat named top. tty1 prizes lists them.\n"},
		{[]string{"felt", "plaid"}, 1, "The counter has no felt named plaid. tty1 prizes lists them.\n"},
	} {
		status, out, errs := w.run(append([]string{"use"}, c.args...)...)
		if got := out + errs; status != c.status || got != c.said || c.status == 0 && errs != "" {
			t.Errorf("use %v = %d %q %q, want %d %q", c.args, status, out, errs, c.status, c.said)
		}
	}
	if got, want := f.using[me], map[string]string{"felt": "blue", "mark": "dot", "title": "night-owl", "cue": "maple"}; len(got) != len(want) || got["felt"] != "blue" || got["mark"] != "dot" || got["title"] != "night-owl" || got["cue"] != "maple" {
		t.Errorf("the arcade holds %v in use, want %v", got, want)
	}
	for _, c := range [][2]string{{"mark", "Your handle shows no mark now.\n"}, {"title", "Your profile shows no title now.\n"}} {
		if status, out, errs := w.run("use", c[0], "none"); status != 0 || out != c[1] || errs != "" || f.using[me][c[0]] != "none" {
			t.Errorf("use %s none = %d %q %q, and the arcade holds %q", c[0], status, out, errs, f.using[me][c[0]])
		}
	}
}

func TestMarksAndTitlesShowWhereAPlayerDoes(t *testing.T) {
	w, f := rich(t, 0)
	place := func(rank int, handle string, score int, mark any) map[string]any {
		p := map[string]any{"rank": rank, "handle": handle, "score": score}
		if mark != "" {
			p["mark"] = mark
		}
		return p
	}
	f.set(func() {
		f.board = map[string]any{"day": "2026-12-01", "board": []any{place(1, "ana", 9, "♠"), place(2, "kyro", 10, "★"), place(3, "bob", 14, "")}, "you": place(2, "kyro", 10, "★")}
	})
	want := "breakshot today, 2026-12-01 (UTC)\nRANK  HANDLE  SCORE\n   1  ana ♠       9\n   2  kyro ★     10  you\n   3  bob        14\n"
	if status, out, errs := w.run("scores", "breakshot"); status != 0 || out != want {
		t.Errorf("scores with marks = %d %q, want\n%s\ngot\n%s", status, errs, want, out)
	}

	// A mark tty1 does not print is no mark: a two-cell picture, an escape, two symbols, a
	// symbol outside its list, a letter, and what is no string at all. The board prints, and
	// your row is still yours.
	for _, odd := range []any{"🎱", "\x1b[2J", "♠♠", "→", "x", " ", "\u202e", 7, true, []string{"♠"}, map[string]string{"mark": "♠"}} {
		f.set(func() {
			f.board = map[string]any{"day": "2026-12-01", "board": []any{place(1, "ana", 9, odd), place(2, "kyro", 10, odd)}, "you": place(2, "kyro", 10, odd)}
		})
		want := "breakshot today, 2026-12-01 (UTC)\nRANK  HANDLE  SCORE\n   1  ana         9\n   2  kyro       10  you\n"
		if status, out, errs := w.run("scores", "breakshot"); status != 0 || out != want {
			t.Errorf("scores with the mark %#v = %d %q %q, want no mark printed", odd, status, out, errs)
		}
	}

	f.set(func() {
		f.present = []map[string]string{{"handle": "ana", "mark": "♠", "game": "breakshot", "where": "lobby"}, {"handle": "bob", "game": "breakshot", "where": "playing"}, {"handle": "cat", "mark": "🎱", "game": "breakshot", "where": "lobby"}}
	})
	if status, out, _ := w.run("who"); status != 0 || out != "ana ♠  breakshot  in the lobby\nbob    breakshot  playing\ncat    breakshot  in the lobby\n" {
		t.Errorf("who with marks = %d %q", status, out)
	}

	f.set(func() {
		f.accounts["ana@example.com"], f.marks["ana@example.com"], f.titles["ana@example.com"] = "ana", "♠", "night owl"
		f.accounts["bob@example.com"], f.titles["bob@example.com"] = "bob", "regular"
		f.accounts["cat@example.com"], f.marks["cat@example.com"], f.titles["cat@example.com"] = "cat", "🎱", "Night <b>Owl"
		f.accounts["dan@example.com"], f.titles["dan@example.com"] = "dan", "a title that runs on far longer than any title does"
	})
	for handle, want := range map[string]string{
		"ana": "ana ♠\nnight owl\nSince 2026-11-29\nNo matches played yet.\n",
		"bob": "bob\nregular\nSince 2026-11-29\nNo matches played yet.\n",
		"cat": "cat\nSince 2026-11-29\nNo matches played yet.\n",
		"dan": "dan\nSince 2026-11-29\nNo matches played yet.\n",
	} {
		if status, out, errs := w.run("profile", handle); status != 0 || out != want {
			t.Errorf("profile %s = %d %q %q, want %q", handle, status, out, errs, want)
		}
	}
}

func TestAGameIsToldWhatItsPlayerUses(t *testing.T) {
	w, f := signingIn(t)
	w.publish("tty1", "v1.0.0", rel{})
	w.publish("breakshot", "v0.1.0", rel{archive: pack(t, entry{name: "./", kind: '5'}, entry{name: "./breakshot", body: "#!/bin/sh\necho \"[$TTY1_USES]\"\n"})})
	if status, out, errs := w.run("install", "breakshot"); status != 0 {
		t.Fatalf("install = %d %s%s", status, out, errs)
	}
	w.app.Environ = []string{"TTY1_USES=felt=sand", "HOME=/home/player"}
	// Signed out, a game is told nothing, and nothing tty1 was itself given.
	if status, out, errs := w.run("run", "breakshot"); status != 0 || out != "[]\n" || errs != "" {
		t.Errorf("run signed out = %d %q %q, want nothing inherited passed on", status, out, errs)
	}

	w.answers(me, "123456", "kyro")
	w.run("login")
	if status, out, errs := w.run("run", "breakshot"); status != 0 || out != "[cue=maple,felt=green,mark=none,title=none]\n" || errs != "" {
		t.Errorf("run signed in, using nothing = %d %q %q, want each kind's default", status, out, errs)
	}
	// What the player uses, and never a pair that is not a kind and a prize's name: the game is
	// still signed in, and told the rest.
	f.set(func() {
		f.using[me] = map[string]string{"felt": "blue", "mark": "dot"}
		f.odd = map[string]any{"Bad Kind": "x", "hat": "A,B=C", "": "", "cue,felt": "sand", "trail": 3, "glow": []string{"on"}}
	})
	if status, out, errs := w.run("run", "breakshot"); status != 0 || out != "[cue=maple,felt=blue,mark=dot,title=none]\n" || errs != "" {
		t.Errorf("run signed in = %d %q %q, want what the player uses", status, out, errs)
	}
	// An arcade from before prizes says nothing of them, and the game is told nothing.
	f.set(func() { f.bare = true })
	if status, out, errs := w.run("run", "breakshot"); status != 0 || out != "[]\n" || errs != "" {
		t.Errorf("run with an arcade that names no uses = %d %q %q", status, out, errs)
	}
	f.set(func() { f.bare = false; clear(f.tokens) })
	if status, out, _ := w.run("run", "breakshot"); status != 0 || out != "[]\n" {
		t.Errorf("run with the session ended = %d %q, want nothing told", status, out)
	}
}

func TestThePrizeCounterWantsASession(t *testing.T) {
	w, f := signingIn(t)
	for _, command := range [][]string{{"prizes"}, {"redeem", "mark", "dot"}, {"use", "mark", "dot"}} {
		if status, _, errs := w.run(command...); status != 1 || errs != "No one is signed in. tty1 login signs you in.\n" {
			t.Errorf("%v signed out = %d %q", command, status, errs)
		}
	}
	w.answers(me, "123456", "kyro")
	w.run("login")
	for _, command := range [][]string{{"prizes"}, {"redeem", "mark", "dot"}, {"use", "mark", "dot"}} {
		w.answers(me, "123456")
		w.run("login")
		f.set(func() { clear(f.tokens) })
		if status, _, errs := w.run(command...); status != 1 || errs != "The session ended, so no one is signed in now. tty1 login signs you in.\n" {
			t.Errorf("%v with the session ended = %d %q", command, status, errs)
		}
		if _, ok := w.session(); ok {
			t.Errorf("%v kept a session the arcade ended", command)
		}
	}
}
