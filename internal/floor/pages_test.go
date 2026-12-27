package floor

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"
	"time"

	"glonk.dev/engine"

	"usr.games/tty1/internal/arcade"
	"usr.games/tty1/internal/words"
)

// aDay is a player's day at the arcade for the pages: boards, a card, a counter and a profile.
func aDay() *house {
	tickets := 120
	return &house{list: three(), handle: "ada", present: 3,
		boards: map[string]arcade.Board{
			"breakshot": {Day: "2026-12-09", Board: []arcade.Placing{{Rank: 1, Handle: "ana", Score: 12}}, You: &arcade.Placing{Rank: 3, Handle: "ada", Score: 30}},
			"rustwake":  {Day: "2026-12-09", Board: []arcade.Placing{{Rank: 1, Handle: "ada", Score: 41}}, You: &arcade.Placing{Rank: 1, Handle: "ada", Score: 41}},
		},
		card: &arcade.Card{Boxes: []arcade.Box{{Game: "breakshot", Stamp: "played", Punched: true}, {Game: "putt", Stamp: "played"}, {Game: "rustwake", Stamp: "par"}}},
		counter: arcade.Counter{Tickets: 120, Defaults: arcade.Pairs{"mark": "none", "title": "none"}, Uses: arcade.Pairs{"mark": "none", "title": "none"},
			Prizes: []arcade.Prize{{Kind: "mark", Name: "dot", Price: 20, Shows: "•"}, {Kind: "title", Name: "night-owl", Price: 300}}},
		profile: arcade.Profile{Since: "2026-11-29", Tickets: &tickets, Plan: "Sinks the eight"},
	}
}

// to presses a key and runs frames until the screen shows what ok looks for.
func (tr *trip) to(k engine.Key, what string, ok func(string) bool) string {
	tr.t.Helper()
	tr.press(k)
	return tr.until(what, ok)
}

// typed types text a frame at a time, and runs a frame after.
func (tr *trip) typed(text string) {
	tr.kb.Type(text)
	tr.frame()
}

// says is shows for a sentence the floor may have wrapped.
func says(s string) func(string) bool {
	want := strings.Join(strings.Fields(s), " ")
	return func(screen string) bool { return strings.Contains(strings.Join(strings.Fields(screen), " "), want) }
}

// head is the header row of the screen.
func head(screen string) string { return strings.Split(screen, "\n")[1] }

// Tab steps the pages and Shift+Tab steps back, round the ends; a digit jumps to its page; Esc
// goes back to Games. A held Tab arrives at nothing until it rests.
func TestTabAndTheDigitsStepThePages(t *testing.T) {
	tr := open(t, aDay(), t.TempDir(), 80, 24, True)
	tr.listed(3)
	for _, step := range []struct {
		key   engine.Key
		shift bool
		want  string
	}{
		{engine.KeyTab, false, "[Today]"}, {engine.KeyTab, false, "[Boards]"}, {engine.KeyTab, true, "[Today]"},
		{'6', false, "[You]"}, {engine.KeyTab, false, "[Games]"}, {engine.KeyTab, true, "[You]"},
		{'4', false, "[Card]"}, {engine.KeyEscape, false, "[Games]"}, {'5', false, "[Prizes]"}, {'1', false, "[Games]"},
	} {
		if step.shift {
			tr.kb.PressWith(engine.ModShift, step.key)
			tr.frame()
			tr.kb.Release(step.key)
		} else {
			tr.press(step.key)
		}
		if h := head(tr.fb.String()); !strings.Contains(h, step.want) {
			t.Errorf("after %v (shift %v), wanted %s, got %q", step.key, step.shift, step.want, h)
		}
	}

	// A Tab held down steps, and the page it is on stays dark until the Tab rests.
	tr.kb.Press(engine.KeyTab)
	tr.frame()
	tr.kb.Press(engine.KeyTab) // a repeat
	tr.frame()
	if tr.f.page != pgBoards || tr.f.pageDelay == 0 {
		t.Fatalf("wanted Boards reached by a repeat, held; got page %d, delay %v", tr.f.page, tr.f.pageDelay)
	}
	if body := strings.Join(strings.Split(tr.fb.String(), "\n")[3:20], ""); strings.TrimSpace(body) != "" {
		t.Errorf("wanted nothing of a page a held Tab passes, got\n%s", tr.fb.String())
	}
	tr.kb.Release(engine.KeyTab)
	for range 30 {
		tr.frame()
	}
	if body := strings.Join(strings.Split(tr.fb.String(), "\n")[3:20], ""); strings.TrimSpace(body) == "" {
		t.Errorf("wanted Boards once the Tab rested, got\n%s", tr.fb.String())
	}

	// Under colour the arrival is a cut: the page is whole on its first frame.
	tr = open(t, aDay(), t.TempDir(), 80, 24, None)
	tr.listed(3)
	tr.press('4')
	tr.until("the card", shows("This week's card"))
	tr.press('6')
	if !strings.Contains(tr.fb.String(), "Sign out") {
		t.Errorf("wanted You whole on its first frame without colour, got\n%s", tr.fb.String())
	}
}

// While a field has the keyboard every letter types, Q, S, the digits and h j k l too, and Tab
// steps no page; Esc takes the keyboard back, then goes to Games.
func TestAFieldKeepsEveryKeyButEsc(t *testing.T) {
	h := aDay()
	tr := open(t, h, t.TempDir(), 80, 24, True)
	tr.listed(3)
	tr.to('6', "the profile", shows("Sinks the eight"))
	tr.press(engine.KeyEnter)
	if tr.f.fieldFor != "plan" {
		t.Fatalf("wanted the plan's field, got %q", tr.f.fieldFor)
	}
	tr.typed(" q1Shjkl")
	tr.press(engine.KeyTab)
	if got := tr.f.field.Text; got != "Sinks the eight q1Shjkl" || tr.f.page != pgYou {
		t.Errorf("wanted every key typed on You, got %q on page %d", got, tr.f.page)
	}
	tr.press(engine.KeyEscape)
	if tr.f.field != nil || tr.f.page != pgYou || h.count("plan") != 0 {
		t.Errorf("wanted Esc to leave the field alone, nothing sent, got %v on page %d", h.asked, tr.f.page)
	}
	tr.press(engine.KeyEscape)
	if tr.f.page != pgGames {
		t.Errorf("wanted a second Esc to go to Games, got page %d", tr.f.page)
	}

	// Enter sends it, with the checks tty1 plan has at the arcade, and says what came of it.
	tr.press('6')
	tr.press(engine.KeyEnter)
	tr.typed(" again")
	tr.press(engine.KeyEnter)
	screen := tr.until("the plan set", shows(words.PlanSet))
	if h.times("plan Sinks the eight again") != 1 || !strings.Contains(screen, "Sinks the eight again") {
		t.Errorf("wanted the plan sent once and shown, got %v and\n%s", h.asked, screen)
	}
	h.refuse = map[string]error{"plan": &arcade.Error{Kind: "plan", Words: "A plan is one line of 80 characters at most, plain text, with no links or addresses."}}
	tr.press(engine.KeyEnter)
	tr.typed(" www.example.com")
	tr.press(engine.KeyEnter)
	tr.until("the refusal", shows("A plan is one line"))
	if tr.f.fieldFor != "plan" {
		t.Errorf("wanted the field kept after a refusal, got %q", tr.f.fieldFor)
	}
}

// A prize is redeemed on a typed yes alone, at the price the player saw, and put in use: the
// header's handle carries the mark. Anything else, or Esc, spends nothing.
func TestARedeemSpendsOnlyOnYes(t *testing.T) {
	h := aDay()
	tr := open(t, h, t.TempDir(), 120, 40, True)
	tr.listed(3)
	tr.to('5', "the counter", shows("You have 120 tickets."))
	tr.press('l') // the dot
	if screen := tr.fb.String(); !strings.Contains(screen, words.Costs("mark", "dot", 20, 120)) || !strings.Contains(screen, "redeem") {
		t.Errorf("wanted the price in tty1 redeem's sentence, got\n%s", screen)
	}
	for _, no := range []string{"no\n", "YES\n", "yes please\n", "\x1b"} {
		tr.press(engine.KeyEnter)
		if !strings.Contains(tr.fb.String(), words.Ask) {
			t.Fatalf("wanted the question, got\n%s", tr.fb.String())
		}
		if no == "\x1b" {
			tr.press(engine.KeyEscape)
		} else {
			tr.typed(no)
		}
		tr.until("nothing redeemed", shows(words.NotRedeemed))
		if h.count("redeem") != 0 || tr.f.page != pgPrizes {
			t.Fatalf("%q: wanted nothing spent and Prizes kept, got %v", no, h.asked)
		}
	}
	tr.press(engine.KeyEnter)
	tr.typed("yes\n")
	tr.until("the redeem", says(words.Redeemed("mark", "dot", 100)))
	if h.times("redeem mark dot 20") != 1 || h.times("use mark dot") != 1 {
		t.Errorf("wanted one redeem at the price seen, then the mark in use, got %v", h.asked)
	}
	screen := tr.until("the mark", func(s string) bool { return strings.Contains(head(s), "ada •") })
	if !strings.Contains(screen, "in use") {
		t.Errorf("wanted the dot in use, got\n%s", screen)
	}

	// Enter on a prize of yours uses it; the default is everyone's.
	tr.press('h')
	tr.press(engine.KeyEnter)
	tr.until("none in use", shows(words.Using("mark", "none")))
	if h.times("use mark none") != 1 {
		t.Errorf("wanted none put in use, got %v", h.asked)
	}

	// What the arcade says of a redeem is said, and nothing more is done.
	for kind, want := range map[string]string{
		"price": words.Repriced("title", "night-owl"),
		"short": words.Short("title", "night-owl", 300),
	} {
		h.mu.Lock()
		h.refuse = map[string]error{"redeem": &arcade.Error{Kind: kind, Words: "no"}}
		h.counter.Tickets = 400
		h.mu.Unlock()
		tr.f.counter.stale = true
		tr.until("the tickets", shows("You have 400 tickets."))
		tr.press('j') // the night owl
		tr.press('l')
		tr.press(engine.KeyEnter)
		tr.typed("yes\n")
		tr.until(kind, says(want))
		tr.press('k')
	}
	// With no answer, tty1 cannot say whether the tickets were spent, as tty1 redeem says.
	h.refuse = map[string]error{"redeem": arcade.ErrUnreachable}
	tr.press('j')
	tr.press(engine.KeyEnter)
	tr.typed("yes\n")
	tr.until("no answer", says("cannot say whether the tickets were spent"))
	if n := h.count("use title"); n != 0 {
		t.Errorf("wanted nothing put in use after a redeem that was not done, got %v", h.asked)
	}
}

// A guest signs in from any page with S: the email, the code, a handle the first time, then back
// where they were, signed in. A wrong code is said, and asked for again.
func TestAGuestSignsInWithS(t *testing.T) {
	for _, first := range []bool{false, true} {
		h := &house{list: three(), ticket: first, card: &arcade.Card{Boxes: []arcade.Box{{Game: "putt", Stamp: "played"}}}}
		tr := open(t, h, t.TempDir(), 80, 24, True)
		tr.listed(3)
		tr.press('4')
		if screen := tr.fb.String(); !strings.Contains(screen, cardPitch) || !strings.Contains(screen, guestLine) || !strings.HasSuffix(head(screen), "S sign in") {
			t.Errorf("wanted the card's pitch and the guest line, got\n%s", screen)
		}
		tr.press('S')
		if tr.f.page != pgYou || tr.f.fieldFor != "email" {
			t.Fatalf("wanted You with the email focused, got page %d, %q", tr.f.page, tr.f.fieldFor)
		}
		tr.typed("ada@example.com\n")
		tr.until("the code", shows(words.CodeSent))
		h.refuse = map[string]error{"code": &arcade.Error{Kind: "wrong-code", Words: "That is not the code."}}
		tr.typed("111111\n")
		tr.until("the wrong code", shows("That is not the code."))
		h.refuse = nil
		if tr.f.fieldFor != "code" {
			t.Fatalf("wanted the code asked again, got %q", tr.f.fieldFor)
		}
		tr.typed("123456\n")
		if first {
			tr.until("the handle", shows(words.PickHandle))
			tr.typed("AD\n") // a capital is no handle's: it is not typed
			tr.until("the rule", shows(words.BadHandle))
			tr.typed("ada\n")
		}
		screen := tr.until("signed in", func(string) bool { return tr.f.signedIn && tr.f.page == pgCard })
		if !strings.Contains(screen, words.SignedIn("ada")) || strings.Contains(screen, guestLine) {
			t.Errorf("first %v: wanted the card again, signed in, got\n%s", first, screen)
		}
		if first && h.times("create ada") != 1 || h.times("login ada@example.com") != 1 {
			t.Errorf("first %v: asked %v", first, h.asked)
		}
	}
}

// Esc peels one layer of a guest's sign-in: the field, then the steps so far, then Games.
func TestEscPeelsASignInALayerAtATime(t *testing.T) {
	tr := open(t, &house{list: three()}, t.TempDir(), 80, 24, True)
	tr.listed(3)
	tr.press('S')
	tr.typed("ada@example.com\n")
	tr.until("the code", shows(words.CodeSent))
	tr.press(engine.KeyEscape)
	if tr.f.field != nil || tr.f.signStep != 1 || tr.f.page != pgYou {
		t.Errorf("wanted the field left, the code still asked, got %q, step %d", tr.f.fieldFor, tr.f.signStep)
	}
	tr.press(engine.KeyEscape)
	if tr.f.signStep != 0 || tr.f.page != pgYou || strings.Contains(tr.fb.String(), words.CodeSent) {
		t.Errorf("wanted the sign-in started over, got step %d\n%s", tr.f.signStep, tr.fb.String())
	}
	tr.press(engine.KeyEscape)
	if tr.f.page != pgGames {
		t.Errorf("wanted Games, got page %d", tr.f.page)
	}
}

// A guest's pages: Today names every game and plays it, the others pitch what they hold; none asks
// the arcade anything.
func TestAGuestsPagesAskNothing(t *testing.T) {
	h := &house{list: three(), bring: func(context.Context, string, func(int64, int64)) error { return nil }}
	tr := open(t, h, t.TempDir(), 80, 24, True)
	tr.listed(3)
	for p, want := range map[engine.Key]string{'3': boardsPitch, '4': cardPitch, '5': prizesPitch, '6': signInHead} {
		tr.press(p)
		if screen := tr.fb.String(); !strings.Contains(screen, want) {
			t.Errorf("page %c: wanted %q, got\n%s", p, want, screen)
		}
	}
	tr.press('2')
	screen := tr.fb.String()
	for _, n := range []string{"breakshot(6)", "putt(6)", "rustwake(6)", guestLine} {
		if !strings.Contains(screen, n) {
			t.Errorf("wanted %q on a guest's Today, got\n%s", n, screen)
		}
	}
	for _, call := range h.asked {
		if call != "list" && !strings.HasPrefix(call, "picture") {
			t.Errorf("a guest's pages asked %q", call)
		}
	}
	tr.press(engine.KeyDown)
	tr.press(engine.KeyEnter)
	tr.started()
	if tr.f.Play() != "putt" {
		t.Errorf("wanted putt played from Today, got %q", tr.f.Play())
	}
}

// With no answer a page that needs the arcade says so; an ended session says so and makes the
// floor a guest's.
func TestNoAnswerAndAnEndedSessionAreSaid(t *testing.T) {
	h := aDay()
	h.arcade = arcade.ErrUnreachable
	tr := open(t, h, t.TempDir(), 80, 24, True)
	tr.listed(3)
	for _, p := range []engine.Key{'3', '4', '5'} {
		tr.to(p, "no answer", shows(offlineLine))
	}
	tr.to('6', "no answer", shows(offlineLine))
	if !strings.Contains(tr.fb.String(), "Sign out") {
		t.Errorf("wanted Sign out kept with no answer, got\n%s", tr.fb.String())
	}

	h = aDay()
	h.arcade = &arcade.Error{Kind: "session", Words: "Not signed in."}
	tr = open(t, h, t.TempDir(), 80, 24, True)
	tr.listed(3)
	screen := tr.until("the session ended", shows(endedLine))
	if !strings.HasSuffix(head(screen), "S sign in") {
		t.Errorf("wanted a guest's header, got\n%s", screen)
	}
}

// Today asks only for the boards of the games it shows; a board is read again at most every 30
// seconds; and no more than atOnce calls are out at a time.
func TestABoardIsReadAgainAtMostEvery30Seconds(t *testing.T) {
	h := aDay()
	tr := open(t, h, t.TempDir(), 80, 24, True)
	tr.listed(3)
	tr.to('2', "the day", shows("3 in the arcade now"))
	before, first, last := h.count("scores"), tr.f.t, 0.0
	for _, tl := range tr.f.tiles {
		first, last = min(first, tl.askedAt), max(last, tl.askedAt)
	}
	tr.f.t = first + reread - 0.5
	tr.frame()
	if n := h.count("scores"); n != before {
		t.Errorf("wanted no board read again inside 30 s, got %d calls more: %v", n-before, h.asked)
	}
	tr.f.t = last + reread
	tr.until("the boards again", func(string) bool { return h.count("scores") == 2*before })

	// Boards asks every game once, to know which have a board, and reads again only those in sight.
	h = aDay()
	h.list = nil
	for i := range 9 {
		name := []string{"breakshot", "putt", "rustwake"}[i%3] + strings.Repeat("x", i/3)
		h.list = append(h.list, Row{Name: name, Listed: true, Ready: true})
		h.boards[name] = arcade.Board{Day: "2026-12-09", Board: []arcade.Placing{{Rank: 1, Handle: "ana", Score: i + 1}}}
	}
	tr = open(t, h, t.TempDir(), 80, 24, True)
	tr.listed(9)
	gate := make(chan struct{})
	h.mu.Lock()
	h.gate = gate
	h.mu.Unlock()
	tr.press('3')
	tr.held(h, atOnce)
	for range 30 {
		tr.frame()
	}
	close(gate)
	tr.until("every board", func(string) bool { return h.count("scores") == 9 })
	for range 30 {
		tr.frame()
	}
	tr.f.t += reread
	tr.until("the boards in sight again", func(string) bool { return h.count("scores")-9 >= len(tr.f.showing) })
	for end := time.Now().Add(100 * time.Millisecond); time.Now().Before(end); time.Sleep(time.Millisecond) {
		tr.frame() // time for any more than those to be asked
	}
	if n := h.count("scores") - 9; n == 0 || n >= 9 || n != len(tr.f.showing) {
		t.Errorf("wanted the %d boards in sight read again, got %d: %v", len(tr.f.showing), n, h.asked)
	}
	if h.most != atOnce {
		t.Errorf("wanted %d questions out at most, and as many with more waiting, got %d", atOnce, h.most)
	}
}

// A tour of every page for a minute, at 80 by 24, asks the arcade well under 60 times.
func TestATourAsksWellUnder60TimesAMinute(t *testing.T) {
	h := aDay()
	tr := open(t, h, t.TempDir(), 80, 24, True)
	tr.listed(3)
	for range 6 {
		tr.press(engine.KeyTab)
		for range 600 { // ten seconds a page
			tr.frame()
		}
	}
	n := 0
	for _, call := range h.asked {
		if call != "list" && !strings.HasPrefix(call, "picture") {
			n++
		}
	}
	t.Logf("a minute's tour asked the arcade %d times: %v", n, h.asked)
	if n >= 30 {
		t.Errorf("wanted well under 60 looks a minute, got %d", n)
	}
}

// A box found punched on the way back from a game warms in; the card off says so and punches none.
func TestTheCardWarmsAPunchAndSaysWhenOff(t *testing.T) {
	h := aDay()
	tr := open(t, h, t.TempDir(), 80, 24, True)
	tr.listed(3)
	tr.to('4', "the card", shows("1 of 3"))
	h.mu.Lock()
	h.card.Boxes[1].Punched = true
	h.mu.Unlock()
	tr.f.Back("putt", nil)
	tr.until("the punch", shows("2 of 3"))
	if _, ok := tr.f.punchAt[1]; !ok || len(tr.f.punchAt) != 1 {
		t.Errorf("wanted the box found punched to warm in, and it alone, got %v", tr.f.punchAt)
	}
	for range 4 {
		tr.press('j') // the switch
	}
	tr.press('l')
	screen := tr.until("the card off", shows(cardOffLine))
	if h.times("cardoff true") != 1 || !strings.Contains(screen, "[off]") || strings.Contains(screen, "pays") {
		t.Errorf("wanted the card off once, and no pay words, got %v\n%s", h.asked, screen)
	}
}

// The floor's own words fit 78 columns, as tty1's do, and every foot fits 80.
func TestTheFloorsWordsFit78Columns(t *testing.T) {
	fset := token.NewFileSet()
	for _, file := range []string{"floor.go", "pages.go", "wall.go", "title.go", "card.go"} {
		f, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if s, err := strconv.Unquote(lit.Value); err == nil && engine.TextWidth(s) > 78 {
					t.Errorf("%s: %d columns: %q", fset.Position(lit.Pos()), engine.TextWidth(s), s)
				}
			}
			return true
		})
	}
	for _, s := range []string{fmt.Sprintf(presentLine, 99999), cardShort + "   99 of 99"} {
		if engine.TextWidth(s) > 78 {
			t.Errorf("%d columns: %q", engine.TextWidth(s), s)
		}
	}
	for _, foot := range [][][2]string{
		{{"Esc", "stop"}, kAll, kZoom, kTab, kHelp, kQuit}, {kAll, kZoom, kPlay, kTab, kHelp, kQuit},
		{kWalk, kPlay, kTab, kHelp, kQuit}, {kWalk, {"←→", "change"}, kTab, kHelp, kQuit}, {kAll, kTab, kHelp, kQuit},
	} {
		fb, _ := engine.NewFrameBuffer(200, 1)
		drawKeys(fb, 1, 0, foot)
		if w := len(strings.TrimRight(fb.String(), " \n")); w > 79 {
			t.Errorf("a foot of %d columns: %q", w, fb.String())
		}
	}
	for _, k := range keys {
		if 20+engine.TextWidth(k[1]) > 48 {
			t.Errorf("the keys panel row %q is wider than the panel", k)
		}
	}

	// What is made of a player's words keeps inside the measure too: a plan of 80 characters,
	// in words and as one, on the card and in the Plan row.
	for _, plan := range []string{strings.TrimSpace(strings.Repeat("eightball ", 8)), strings.Repeat("p", 80)} {
		for _, size := range [][2]int{{60, 16}, {80, 24}, {120, 40}} {
			h := aDay()
			h.profile.Plan = plan
			tr := open(t, h, t.TempDir(), size[0], size[1], True)
			tr.listed(3)
			screen := tr.to('6', "You", shows("Sound"))
			x0, m := tr.f.measure(78)
			card := false
			for y, line := range strings.Split(screen, "\n") {
				r := []rune(line)
				switch {
				case y == tr.f.margin():
					continue // the header spans the window
				case strings.Contains(line, "┌"):
					card = true
				case strings.Contains(line, "└"):
					card = false
				case card && (len(r) < x0+m || r[x0] != '│' || r[x0+m-1] != '│'):
					t.Errorf("%dx%d: a card row crosses its border:\n%s", size[0], size[1], screen)
				}
				if len(r) > x0+m && strings.TrimSpace(string(r[x0+m:])) != "" {
					t.Errorf("%dx%d: a row passes the measure:\n%s", size[0], size[1], screen)
				}
			}
		}
	}
}

// A board shows its best ten, and the player's own row on the tenth line when they are outside
// them.
func TestYourRowTakesTheTenthLineFromOutside(t *testing.T) {
	var board []arcade.Placing
	for i := range 12 {
		board = append(board, arcade.Placing{Rank: i + 1, Handle: fmt.Sprint("p", i), Score: 10 * (i + 1)})
	}
	in, out := board[3], arcade.Placing{Rank: 14, Handle: "ada", Score: 200}
	if rows := boardRows(tile{board: board, you: &in}, 10); len(rows) != 10 || rows[3] != in || rows[9] != board[9] {
		t.Errorf("inside the ten: got %v", rows)
	}
	if rows := boardRows(tile{board: board, you: &out}, 10); len(rows) != 10 || rows[9] != out || rows[8] != board[8] {
		t.Errorf("outside the ten: got %v", rows)
	}
	if rows := boardRows(tile{board: board[:2], you: &out}, 10); len(rows) != 3 || rows[2] != out {
		t.Errorf("a short board: got %v", rows)
	}
}

// What was asked for one player and answered after they signed out is dropped, even when another
// has signed in by then.
func TestAnAnswerForAnotherPlayerIsDropped(t *testing.T) {
	h := aDay()
	hold := make(chan struct{})
	h.mark, h.ticket, h.hold = "★", true, hold
	tr := open(t, h, t.TempDir(), 120, 40, True)
	tr.listed(3)
	tr.until("ada's profile asked", func(string) bool { return h.count("profile") == 1 })
	tr.press('6')
	tr.press(engine.KeyDown) // Intro
	tr.press(engine.KeyDown) // Sound
	tr.press(engine.KeyDown) // Sign out
	tr.press(engine.KeyEnter)
	tr.until("signed out", shows("Signed out."))
	h.mu.Lock()
	h.mark = ""
	h.mu.Unlock()
	tr.press('S')
	tr.typed("bo@example.com\n")
	tr.until("the code", shows(words.CodeSent))
	tr.typed("123456\n")
	tr.until("the handle", shows(words.PickHandle))
	tr.typed("bob\n")
	tr.until("bob's profile", func(string) bool { return tr.f.profile.ok })
	close(hold) // ada's answer comes now
	for range 60 {
		tr.frame()
	}
	if tr.f.mark != "" || tr.f.profile.v.Handle != "bob" || !strings.Contains(head(tr.fb.String()), "bob") {
		t.Errorf("wanted bob's floor alone, got mark %q, profile %q\n%s", tr.f.mark, tr.f.profile.v.Handle, tr.fb.String())
	}
}

// Boards leaves out a game with no board today, and walks over it.
func TestAGameWithNoBoardIsLeftOffBoards(t *testing.T) {
	tr := open(t, aDay(), t.TempDir(), 80, 24, True)
	tr.listed(3)
	tr.press('3')
	tr.until("the boards", func(string) bool { return len(tr.f.view()) == 2 })
	var names []string
	for _, i := range tr.f.view() {
		names = append(names, tr.f.tiles[i].Name)
	}
	if strings.Join(names, " ") != "breakshot rustwake" {
		t.Errorf("wanted breakshot and rustwake on Boards, got %v", names)
	}
	tr.press('j')
	tr.press('k')
	if at := tr.f.tiles[tr.f.sel].Name; at != "breakshot" {
		t.Errorf("wanted breakshot above rustwake on Boards, got %s", at)
	}
}

// A game that ends with another player signed in leaves that player's floor, with nothing of the
// last one's.
func TestAnotherPlayerBackFromAGameGetsTheirOwnFloor(t *testing.T) {
	h := aDay()
	h.mark = "★"
	tr := open(t, h, t.TempDir(), 120, 40, True)
	tr.listed(3)
	tr.until("ada's mark", func(s string) bool { return strings.Contains(head(s), "ada ★") })
	h.mu.Lock()
	h.handle, h.mark = "bob", ""
	h.mu.Unlock()
	tr.f.strip, tr.f.yes = "Something said to ada.", prize{kind: "mark", name: "dot", price: 20}
	tr.f.Back("putt", nil)
	if tr.f.strip != "" || tr.f.yes != (prize{}) {
		t.Errorf("wanted nothing said to or asked of ada kept, got %q, %+v", tr.f.strip, tr.f.yes)
	}
	screen := tr.until("bob's profile", func(string) bool { return h.count("profile") == 2 && tr.f.profile.ok })
	if strings.Contains(head(screen), "★") || !strings.Contains(head(screen), "bob") {
		t.Errorf("wanted bob's header, with no mark of ada's, got\n%s", screen)
	}
}

// held runs frames until n questions are out, every one waiting on the gate.
func (tr *trip) held(h *house, n int) {
	tr.t.Helper()
	tr.until(fmt.Sprint(n, " questions out"), func(string) bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.out == n
	})
}

// A yes waiting for a place is sent under the session it was given under, or not at all: with
// another player kept by the time it goes, nothing is redeemed.
func TestAChangeGoesOnlyUnderTheSeatItWasConfirmedUnder(t *testing.T) {
	h := aDay()
	tr := open(t, h, t.TempDir(), 120, 40, True)
	tr.listed(3)
	tr.to('5', "the counter", shows("You have 120 tickets."))
	gate := make(chan struct{})
	h.mu.Lock()
	h.gate = gate
	h.mu.Unlock()
	tr.f.t += reread // Today asks for every board again, the card and who: more than there are places
	tr.press('2')
	tr.held(h, atOnce)
	tr.press('5')
	tr.press('l') // the dot
	tr.press(engine.KeyEnter)
	tr.typed("yes\n")
	tr.press('1')
	tr.press(engine.KeyEnter)
	if tr.started(); tr.f.Play() == "" {
		t.Fatal("wanted a game started while the yes waits")
	}
	h.mu.Lock()
	h.handle = "bob"
	h.mu.Unlock()
	tr.f.Back(tr.f.Play(), nil)
	close(gate)
	tr.until("the yes let go", func(string) bool { return h.count("unsent redeem") == 1 })
	if n := h.count("redeem"); n != 0 {
		t.Errorf("wanted nothing redeemed under bob, got %v", h.asked)
	}
}

// A field lives only on the page that draws it: a sign-in's answer that comes once the player has
// left You moves the step on and gives no field the keys, and Q on Games quits.
func TestALateSignInAnswerFocusesNoFieldOffYou(t *testing.T) {
	h := &house{list: three()}
	tr := open(t, h, t.TempDir(), 80, 24, True)
	tr.listed(3)
	gate := make(chan struct{})
	h.gate = gate
	tr.press('S')
	tr.typed("ada@example.com\n")
	tr.held(h, 1)
	tr.press(engine.KeyEscape) // the field
	tr.press(engine.KeyEscape) // You
	if tr.f.page != pgGames {
		t.Fatalf("wanted Games, got page %d", tr.f.page)
	}
	close(gate)
	tr.until("the code's step", func(string) bool { return tr.f.signStep == 1 })
	if tr.f.field != nil {
		t.Fatalf("wanted no field on Games, got %q", tr.f.fieldFor)
	}
	tr.press('6')
	tr.press(engine.KeyEnter)
	if tr.f.fieldFor != "code" {
		t.Errorf("wanted Enter on You to take up the code, got %q", tr.f.fieldFor)
	}
	tr.press(engine.KeyEscape)
	tr.press(engine.KeyEscape)
	tr.press(engine.KeyEscape)
	if err := tr.press('q'); !errors.Is(err, engine.ErrQuit) {
		t.Errorf("wanted Q on Games to quit, got %v", err)
	}
}

// Esc in a window too small for the floor leaves the yes question, which spends nothing, and a
// field is dropped by any way off its page.
func TestTheYesIsLeftInASmallWindowAndSpendsNothing(t *testing.T) {
	h := aDay()
	tr := open(t, h, t.TempDir(), 80, 24, True)
	tr.listed(3)
	tr.to('5', "the counter", shows("You have 120 tickets."))
	tr.press('l')
	tr.press(engine.KeyEnter)
	tr.Resize(50, 14)
	tr.press(engine.KeyEscape)
	if tr.f.field != nil || tr.f.page != pgPrizes || tr.f.strip != words.NotRedeemed {
		t.Fatalf("wanted the question left on Prizes, got %q on page %d, %q", tr.f.fieldFor, tr.f.page, tr.f.strip)
	}
	tr.press(engine.KeyEscape)
	tr.Resize(80, 24)
	tr.typed("yes\n")
	for range 30 {
		tr.frame()
	}
	if n := h.count("redeem"); n != 0 || tr.f.page != pgGames {
		t.Errorf("wanted nothing redeemed and Games, got page %d, %v", tr.f.page, h.asked)
	}
	tr.f.focus("plan", "")
	tr.f.setPage(pgCard, false)
	if tr.f.field != nil {
		t.Errorf("wanted the field dropped off its page, got %q", tr.f.fieldFor)
	}
}

// A session kept here that tty1 does not use is said, and S and You refuse to sign in over it, as
// tty1 login does: nothing is asked of the arcade.
func TestASessionRefusedIsSaidAndNotSignedInOver(t *testing.T) {
	why := "Signed in as ada at https://relay.usr.games, not at http://127.0.0.1:9, which TTY1_RELAY names. Unset TTY1_RELAY to use that session."
	h := &house{list: three(), refused: why}
	tr := open(t, h, t.TempDir(), 80, 24, True)
	tr.listed(3)
	tr.until("the refusal", says(why))
	tr.press('4')
	tr.press('S')
	if tr.f.page != pgCard || tr.f.field != nil {
		t.Fatalf("wanted S refused on Card, got page %d, %q", tr.f.page, tr.f.fieldFor)
	}
	tr.until("the refusal again", says(why))
	tr.press('6')
	screen := tr.until("You", shows("Unset TTY1_RELAY to use that session."))
	tr.press(engine.KeyEnter)
	if tr.f.field != nil || strings.Contains(screen, "Email:") || strings.Contains(screen, "Enter") {
		t.Errorf("wanted no sign-in offered, got %q\n%s", tr.f.fieldFor, screen)
	}
	if n := h.count("login"); n != 0 {
		t.Errorf("wanted the arcade asked nothing, got %v", h.asked)
	}
}

// The tickets spent are said even when putting the prize in use finds the session ended.
func TestARedeemIsSaidWhenItsUseFindsTheSessionEnded(t *testing.T) {
	h := aDay()
	h.refuse = map[string]error{"use": &arcade.Error{Kind: "session", Words: "Not signed in."}}
	tr := open(t, h, t.TempDir(), 120, 40, True)
	tr.listed(3)
	tr.to('5', "the counter", shows("You have 120 tickets."))
	tr.press('l')
	tr.press(engine.KeyEnter)
	tr.typed("yes\n")
	screen := tr.until("the redeem said", says(words.Redeemed("mark", "dot", 100)))
	if !strings.Contains(strings.Join(strings.Fields(screen), " "), endedLine) || tr.f.signedIn {
		t.Errorf("wanted the session ended said too, got\n%s", screen)
	}
}

// A shelf or a row an answer took away in the same frame as a key is no crash.
func TestAKeyAfterAShorterAnswerFindsItsPlace(t *testing.T) {
	tr := open(t, aDay(), t.TempDir(), 80, 24, True)
	tr.listed(3)
	tr.to('5', "the counter", shows("You have 120 tickets."))
	tr.f.prizeSel = 99
	tr.press('l')
	tr.press(engine.KeyEnter)
	tr.press(engine.KeyEscape)
	tr.to('6', "You", shows("Sign out"))
	tr.f.youRow = "signin" // a guest's, gone
	tr.press(engine.KeyDown)
	tr.f.youRow = "signin" // a guest's, gone
	tr.press(engine.KeyEnter)
}

// The row of You the player is on stays theirs as rows come and go: a profile that comes to no
// answer takes Plan away, and one that answers brings it back, and a key meant for Sound is
// Sound's either way, not Sign out's or Intro's.
func TestTheYouRowStaysPutAsRowsComeAndGo(t *testing.T) {
	// Plan taken away: Enter on Sound signs nobody out, and Right turns the sound off.
	h := aDay()
	hold := make(chan struct{})
	h.hold, h.arcade = hold, arcade.ErrUnreachable
	tr := open(t, h, t.TempDir(), 120, 40, True)
	// The line that says so also shows once the stamps fail, which can be before the profile does.
	profileFailed := func(string) bool { return tr.f.profile.failed }
	tr.listed(3)
	tr.to('6', "You", shows("Sign out"))
	tr.press(engine.KeyDown)
	tr.press(engine.KeyDown) // Sound, under Plan and Intro
	if on := tr.f.youOn(tr.f.youRows()); on != "sound" {
		t.Fatalf("wanted the Sound row, got %q", on)
	}
	close(hold)
	tr.until("the profile to fail", profileFailed)
	tr.press(engine.KeyEnter)
	for range 30 {
		tr.frame()
	}
	if h.count("logout") != 0 || !tr.f.signedIn {
		t.Errorf("Enter on Sound once Plan went: wanted nobody signed out, got asked %v", h.asked)
	}
	tr.press(engine.KeyRight)
	if !tr.f.mute || tr.f.introSet() != "full" {
		t.Errorf("Right on Sound once Plan went: wanted the sound off, got mute %v, intro %q", tr.f.mute, tr.f.introSet())
	}

	// Plan brought back: Right on Sound turns the sound off, and leaves the intro.
	h = aDay()
	h.arcade = arcade.ErrUnreachable
	tr = open(t, h, t.TempDir(), 120, 40, True)
	tr.listed(3)
	tr.to('6', "no answer", shows(offlineLine))
	tr.until("the profile to fail", profileFailed)
	tr.press(engine.KeyDown) // Sound, under Intro
	h.mu.Lock()
	h.arcade = nil
	h.mu.Unlock()
	tr.f.t += reread
	tr.until("the profile", func(string) bool { return tr.f.profile.ok })
	if rows := tr.f.youRows(); rows[0] != "plan" {
		t.Fatalf("wanted Plan back, got %q", rows)
	}
	tr.press(engine.KeyRight)
	if !tr.f.mute || tr.f.introSet() != "full" {
		t.Errorf("Right on Sound once Plan came: wanted the sound off and the intro kept, got mute %v, intro %q", tr.f.mute, tr.f.introSet())
	}

	// On a row that went, the nearest: Plan's is Intro, and Sign out's Sound.
	h = aDay()
	hold = make(chan struct{})
	h.hold, h.arcade = hold, arcade.ErrUnreachable
	tr = open(t, h, t.TempDir(), 120, 40, True)
	tr.listed(3)
	tr.to('6', "You", shows("Sign out")) // on Plan, the first
	close(hold)
	tr.until("the profile to fail", profileFailed)
	if on := tr.f.youOn(tr.f.youRows()); on != "intro" {
		t.Errorf("on Plan as it went: wanted Intro, got %q", on)
	}
	h = aDay()
	tr = open(t, h, t.TempDir(), 120, 40, True)
	tr.listed(3)
	tr.to('6', "You", shows("Sign out"))
	for range 3 {
		tr.press(engine.KeyDown)
	}
	if on := tr.f.youOn(tr.f.youRows()); on != "signout" {
		t.Fatalf("wanted the Sign out row, got %q", on)
	}
	h.mu.Lock()
	h.arcade = &arcade.Error{Kind: "session", Words: "Not signed in."}
	h.mu.Unlock()
	tr.f.t += reread
	tr.until("a guest's floor", func(string) bool { return !tr.f.signedIn })
	if on := tr.f.youOn(tr.f.youRows()); on != "sound" {
		t.Errorf("on Sign out as the session ended: wanted Sound, got %q", on)
	}
}

// While the window is too small to show a field, the field keeps its keys: q, ?, M and a digit are
// dropped, not acted on, and the field and its text stay as they were. Esc still leaves it.
func TestAFieldKeepsItsKeysInATooSmallWindow(t *testing.T) {
	tr := open(t, aDay(), t.TempDir(), 120, 40, True)
	tr.listed(3)
	tr.to('6', "You", func(string) bool { return tr.f.profile.ok })
	tr.press(engine.KeyEnter)
	if tr.f.fieldFor != "plan" {
		t.Fatalf("wanted the plan's field, got %q", tr.f.fieldFor)
	}
	was := tr.f.field.Text
	tr.Resize(50, 10)
	for _, k := range []engine.Key{'q', '?', 'm', '2'} {
		err := tr.press(k)
		text := ""
		if tr.f.field != nil {
			text = tr.f.field.Text
		}
		if err != nil || tr.f.help || tr.f.mute || tr.f.page != pgYou || tr.f.fieldFor != "plan" || text != was {
			t.Errorf("%c in the plan's field, the window too small: wanted it dropped, got %v, help %v, mute %v, page %d, field %q with %q",
				k, err, tr.f.help, tr.f.mute, tr.f.page, tr.f.fieldFor, text)
		}
	}
	tr.press(engine.KeyEscape)
	if tr.f.field != nil {
		t.Errorf("Esc in the plan's field, the window too small: wanted the field left, got %q", tr.f.fieldFor)
	}
}

// A sign-in started on You comes back to You, whatever page an earlier one started from.
func TestASignInFromYouStaysOnYou(t *testing.T) {
	h := &house{list: three()}
	tr := open(t, h, t.TempDir(), 80, 24, True)
	tr.listed(3)
	tr.press('4')
	tr.press('S') // from Card
	tr.press(engine.KeyEscape)
	tr.press('S') // from You
	tr.typed("ada@example.com\n")
	tr.until("the code", shows(words.CodeSent))
	tr.typed("123456\n")
	tr.until("signed in", func(string) bool { return tr.f.signedIn })
	if tr.f.page != pgYou {
		t.Errorf("wanted You, got page %d", tr.f.page)
	}
}

// The keys panel offers signing in to a guest alone, and a guest's You says Enter signs in.
func TestSigningInIsOfferedToAGuestAlone(t *testing.T) {
	for _, who := range []string{"ada", ""} {
		tr := open(t, &house{list: three(), handle: who}, t.TempDir(), 80, 24, True)
		tr.listed(3)
		tr.press('?')
		if got := strings.Contains(tr.fb.String(), "sign in"); got != (who == "") {
			t.Errorf("%q: the panel offers signing in: %v\n%s", who, got, tr.fb.String())
		}
		tr.press('?')
	}
	tr := open(t, &house{list: three()}, t.TempDir(), 80, 24, True)
	tr.listed(3)
	tr.press('6')
	var foot []string
	for _, line := range strings.Split(tr.fb.String(), "\n") {
		if strings.Contains(line, "quit") {
			foot = strings.Fields(line)
		}
	}
	if len(foot) < 3 || foot[0] != "Enter" || foot[1] != "sign" || foot[2] != "in" {
		t.Errorf("wanted Enter sign in first in a guest's foot on You, got %q", foot)
	}
}

// Another terminal signing in, or out, under an open floor: the next call the floor makes is not
// sent, and the floor becomes the new player's, or a guest's, saying which in words already said
// elsewhere. A redeem not sent says nothing was redeemed.
func TestAnotherTerminalsSessionMakesTheFloorAnew(t *testing.T) {
	calls := map[string]func(tr *trip){
		"plan": func(tr *trip) {
			tr.to('6', "You", shows("Sign out"))
			tr.press(engine.KeyEnter)
			tr.typed("hello\n")
		},
		"reread": func(tr *trip) {
			tr.f.t += reread // the counter
			tr.frame()
		},
		"sign out": func(tr *trip) {
			tr.to('6', "You", shows("Sign out"))
			tr.press('j') // past Intro and Sound
			tr.press('j')
			tr.press('j')
			tr.press(engine.KeyEnter)
		},
		"redeem": func(tr *trip) {
			tr.press('l')
			tr.press(engine.KeyEnter)
			tr.typed("yes\n")
		},
	}
	for call, do := range calls {
		for _, now := range []string{"bob", ""} {
			h := aDay()
			tr := open(t, h, t.TempDir(), 120, 40, True)
			tr.listed(3)
			tr.to('5', "the counter", shows("You have 120 tickets."))
			gate := make(chan struct{}) // holds what the new floor asks, to look at it before
			h.mu.Lock()
			h.handle, h.gate = now, gate
			h.mu.Unlock()
			do(tr)
			want := endedLine
			if now != "" {
				want = words.SignedIn(now)
			}
			if call == "redeem" {
				want = words.NotRedeemed + " " + want
			}
			tr.until(call+": "+want, func(string) bool { return tr.f.said == want })
			if tr.f.signedIn != (now != "") || tr.f.handle != now {
				t.Errorf("%s, %q kept: wanted the floor %q's, got %q signed in %v", call, now, now, tr.f.handle, tr.f.signedIn)
			}
			if n := h.count("unsent"); n == 0 || h.count("plan")+h.count("logout")+h.count("redeem") != 0 {
				t.Errorf("%s, %q kept: wanted the call not sent, got %v", call, now, h.asked)
			}
			if tr.f.counter.failed || tr.f.card.failed || tr.f.who.failed || tr.f.profile.failed {
				t.Errorf("%s, %q kept: wanted nothing of the new floor's failed", call, now)
			}
			close(gate)
			if now != "" {
				tr.until(call+": bob's profile", func(string) bool { return tr.f.profile.ok })
			}
		}
	}
}

// S and Enter on You read the session kept again first: a guest signed in from another terminal
// is that player on the floor, and a session refused that was signed out there is one no longer.
func TestSAndEnterReadTheSessionKeptFirst(t *testing.T) {
	why := "Signed in as ada at https://relay.usr.games, not at http://127.0.0.1:9, which TTY1_RELAY names. Unset TTY1_RELAY to use that session."
	for _, k := range []engine.Key{'S', engine.KeyEnter} {
		h := &house{list: three()}
		tr := open(t, h, t.TempDir(), 80, 24, True)
		tr.listed(3)
		tr.press('6')
		h.mu.Lock()
		h.handle = "bob"
		h.mu.Unlock()
		tr.press(k)
		if !tr.f.signedIn || tr.f.handle != "bob" || tr.f.field != nil || tr.f.said != words.SignedIn("bob") {
			t.Errorf("%q: wanted bob's floor, got %q signed in %v, field %q, said %q", k, tr.f.handle, tr.f.signedIn, tr.f.fieldFor, tr.f.said)
		}

		h = &house{list: three(), refused: why}
		tr = open(t, h, t.TempDir(), 80, 24, True)
		tr.listed(3)
		tr.press('6')
		h.mu.Lock()
		h.refused = "" // tty1 logout, as the refusal says
		h.mu.Unlock()
		tr.press(k)
		if tr.f.fieldFor != "email" {
			t.Errorf("%q: wanted the sign-in started once the refused session is gone, got %q, said %q", k, tr.f.fieldFor, tr.f.said)
		}
	}
}

// A sign-in's answer that comes once the player has started again gives no field the keys that
// the step they are at does not draw.
func TestALateSignInAnswerFocusesOnlyItsStepsField(t *testing.T) {
	h := &house{list: three(), refuse: map[string]error{"code": &arcade.Error{Kind: "wrong-code", Words: "That code is not right."}}}
	tr := open(t, h, t.TempDir(), 80, 24, True)
	tr.listed(3)
	tr.press('S')
	tr.typed("ada@example.com\n")
	tr.until("the code", shows(words.CodeSent))
	gate := make(chan struct{})
	h.mu.Lock()
	h.gate = gate
	h.mu.Unlock()
	tr.typed("111111\n")
	tr.held(h, 1)
	tr.press(engine.KeyEscape) // the field
	tr.press(engine.KeyEscape) // the code's step: the sign-in starts again from the email
	close(gate)
	tr.until("the wrong code said", says("That code is not right."))
	if tr.f.signStep != 0 || tr.f.field != nil {
		t.Errorf("wanted no field at the email's step, got step %d, %q", tr.f.signStep, tr.f.fieldFor)
	}
}

// A shorter card puts no one on its switch who was not there.
func TestAShorterCardKeepsTheSwitchForWhoWasOnIt(t *testing.T) {
	for _, onSwitch := range []bool{false, true} {
		h := aDay()
		tr := open(t, h, t.TempDir(), 80, 24, True)
		tr.listed(3)
		tr.to('4', "the card", shows("1 of 3"))
		tr.press('j')
		tr.press('j') // rustwake's box, the last
		if onSwitch {
			tr.press('j')
		}
		h.mu.Lock()
		h.card.Boxes = h.card.Boxes[:2]
		h.mu.Unlock()
		tr.f.Back("putt", nil)
		tr.until("the shorter card", shows("1 of 2"))
		tr.press('l') // turns the card off from the switch, and is nothing on a box
		if onSwitch {
			tr.until("the card off", shows(cardOffLine))
		} else {
			tr.until("a while", func(string) bool { return true })
		}
		if want := map[bool]int{false: 1, true: 2}[onSwitch]; tr.f.cardSel != want || h.count("cardoff") != map[bool]int{false: 0, true: 1}[onSwitch] {
			t.Errorf("on the switch %v: wanted row %d, got %d and %v", onSwitch, want, tr.f.cardSel, h.asked)
		}
	}
}

// The tickets spent are said as soon as the redeem is done, while putting the prize in use is on
// its way, and still when that finds another session kept.
func TestARedeemIsSaidBeforeItsUseAnswers(t *testing.T) {
	h := aDay()
	tr := open(t, h, t.TempDir(), 120, 40, True)
	tr.listed(3)
	tr.to('5', "the counter", shows("You have 120 tickets."))
	gate := make(chan struct{})
	h.mu.Lock()
	h.gate = gate
	h.mu.Unlock()
	tr.press('l')
	tr.press(engine.KeyEnter)
	tr.typed("yes\n")
	redeemed := words.Redeemed("mark", "dot", 100)
	tr.until("the redeem said", says(redeemed))
	h.mu.Lock()
	h.handle = "bob"
	h.mu.Unlock()
	close(gate)
	want := redeemed + " " + words.SignedIn("bob")
	tr.until("the redeem said with bob's floor", func(string) bool { return tr.f.said == want })
	if h.count("use") != 0 {
		t.Errorf("wanted nothing put in use under bob, got %v", h.asked)
	}
}

// A session the arcade ended that could not be removed leaves a guest's floor, and it stays a
// guest's until another session is kept: Enter on You is no crash, and a game's end does not
// bring the ended session back. Enter that finds the floor signed in after all asks no row.
func TestASessionEndedButStillKeptStaysEnded(t *testing.T) {
	h := &house{list: three(), handle: "ada", arcade: &arcade.Error{Kind: "session", Words: "Not signed in."}}
	tr := open(t, h, t.TempDir(), 120, 40, True)
	tr.until("a guest's floor", func(string) bool { return h.count("profile") > 0 && !tr.f.signedIn })
	if tr.f.said != endedLine {
		t.Errorf("wanted the session said ended, got %q", tr.f.said)
	}
	tr.press('6')
	tr.press(engine.KeyEnter)
	tr.typed("ada@example.com\n") // a sign-in, which the session still kept refuses
	tr.until("the session said ended again", func(string) bool { return h.count("unsent login") == 1 && tr.f.said == endedLine })
	tr.press(engine.KeyEscape)
	tr.f.Back("putt", nil)
	if tr.f.signedIn {
		t.Fatal("wanted the ended session not signed in again")
	}
	h.mu.Lock()
	h.handle, h.arcade = "bob", nil
	h.mu.Unlock()
	tr.f.Back("putt", nil)
	if !tr.f.signedIn || tr.f.handle != "bob" {
		t.Errorf("wanted bob's floor once his session is kept, got %q signed in %v", tr.f.handle, tr.f.signedIn)
	}

	tr.to('6', "You", shows("Sign out"))
	tr.f.signedIn = false // as a floor that took the session for ended, its file read again finds it kept
	tr.press(engine.KeyEnter)
	if !tr.f.signedIn || tr.f.field != nil {
		t.Errorf("wanted Enter to do nothing but read the seat, got signed in %v, %q", tr.f.signedIn, tr.f.fieldFor)
	}
}

// While a sign-in's call is out, S does nothing and no second call goes, even once the floor has
// forgotten its player; its answer, coming to a floor another terminal signed in, gives no field
// the keys.
func TestASignInsCallIsOneAtATime(t *testing.T) {
	gate := make(chan struct{})
	h := &house{list: three(), gate: gate}
	tr := open(t, h, t.TempDir(), 80, 24, True)
	tr.listed(3)
	tr.press('S')
	tr.typed("ada@example.com\n")
	tr.held(h, 1)
	tr.f.forget() // as a floor made anew does, which lets go of what it was busy with
	tr.press(engine.KeyEnter)
	tr.press(engine.KeyEscape) // the field
	tr.press('S')
	if tr.f.field != nil {
		t.Errorf("wanted S to do nothing while the sign-in's call is out, got %q", tr.f.fieldFor)
	}
	h.mu.Lock()
	h.handle = "bob"
	h.mu.Unlock()
	tr.press(engine.KeyEnter) // on You: the seat is read again
	if !tr.f.signedIn {
		t.Fatal("wanted bob's floor")
	}
	close(gate)
	tr.until("the email's answer", func(string) bool { return !tr.f.signing })
	if n := h.count("login"); n != 1 || tr.f.field != nil {
		t.Errorf("wanted one login and no field on bob's floor, got %v and %q", h.asked, tr.f.fieldFor)
	}
	if err := tr.press('q'); !errors.Is(err, engine.ErrQuit) {
		t.Errorf("wanted Q to quit, got %v", err)
	}
}

// A sign-in refused because a session is kept here now makes the floor that session's player's,
// or says why the session is not used; the code it never sent is kept.
func TestASignInMeetingASessionKeptReadsTheSeat(t *testing.T) {
	why := "Signed in as ada at https://relay.usr.games, not at http://127.0.0.1:9, which TTY1_RELAY names. Unset TTY1_RELAY to use that session."
	for _, kept := range []string{"bob", "refused"} {
		h := &house{list: three()}
		tr := open(t, h, t.TempDir(), 80, 24, True)
		tr.listed(3)
		tr.press('S')
		tr.typed("ada@example.com\n")
		tr.until("the code", shows(words.CodeSent))
		h.mu.Lock()
		if kept == "bob" {
			h.handle = "bob"
		} else {
			h.refused = why
		}
		h.mu.Unlock()
		tr.typed("123456\n")
		tr.until(kept+": the code's answer", func(string) bool { return h.count("unsent code") == 1 && !tr.f.signing })
		switch {
		case kept == "bob" && (!tr.f.signedIn || tr.f.said != words.SignedIn("bob") || tr.f.field != nil):
			t.Errorf("bob: wanted his floor, got %q signed in %v, said %q, field %q", tr.f.handle, tr.f.signedIn, tr.f.said, tr.f.fieldFor)
		case kept == "refused" && (tr.f.signedIn || tr.f.said != why || tr.f.signStep != 1):
			t.Errorf("refused: wanted the refusal said and the code's step kept, got said %q, step %d", tr.f.said, tr.f.signStep)
		}
	}
}
