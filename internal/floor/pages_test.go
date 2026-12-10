package floor

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"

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
	tr.press('3')
	tr.until("every board", func(string) bool { return h.count("scores") == 9 })
	for range 30 {
		tr.frame()
	}
	tr.f.t += reread
	for range 30 {
		tr.frame()
	}
	if n := h.count("scores") - 9; n == 0 || n >= 9 || n != len(tr.f.showing) {
		t.Errorf("wanted the %d boards in sight read again, got %d: %v", len(tr.f.showing), n, h.asked)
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
	for _, file := range []string{"floor.go", "pages.go", "wall.go"} {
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
	tr.press(engine.KeyDown)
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
	tr.f.Back("putt", nil)
	screen := tr.until("bob's profile", func(string) bool { return h.count("profile") == 2 && tr.f.profile.ok })
	if strings.Contains(head(screen), "★") || !strings.Contains(head(screen), "bob") {
		t.Errorf("wanted bob's header, with no mark of ada's, got\n%s", screen)
	}
}
