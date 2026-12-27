package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"usr.games/tty1/internal/arcade"
)

// fakeArcade speaks sign-in's protocol, v2, as the arcade does, for one email at a time, and
// keeps what it was sent.
type fakeArcade struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	code     string            // the code it mailed last
	tries    int               // the guesses at it
	accounts map[string]string // handle by email
	tickets  map[string]string // email by ticket
	tokens   map[string]string // email by token
	made     int
	calls    []string // each call, as "METHOD /path"
	origin   bool     // whether any call named a web page
	broken   bool     // answer every call as DigitalOcean's edge does a 503

	present []map[string]string // who is in, as the arcade's who answers it
	plans   map[string]string   // plan by email
	hidden  map[string]bool     // whether hidden, by email
	played  []map[string]any    // the games of every profile
	board   map[string]any      // breakshot's board today, as the arcade's scores answers it
	boards  map[string]any      // other games' boards today, by game, as the arcade's scores answers them
	stamps  map[string]any      // the asker's stamps, as the arcade's stamps answers them; nil answers as an arcade from before stamps
	balance map[string]int      // tickets, by email
	card    map[string]any      // this week's card, as the arcade's card answers it but for off; nil answers as an arcade from before the card
	cardOff map[string]bool     // whether the card is off, by email

	stock  []map[string]any             // the prize counter's prizes
	owned  map[string]map[string]bool   // the prizes redeemed, as "kind name", by email
	using  map[string]map[string]string // the prize in use of a kind, by email
	marks  map[string]string            // the mark a profile shows, by email, as the arcade would send it
	titles map[string]string            // the title a profile shows, by email
	odd    map[string]any               // more pairs for a play's uses, as an arcade tty1 does not know might send
	short  bool                         // refuse every redeem as short of tickets
	stale  bool                         // list no prize as the asker's, as a counter read before a redeem elsewhere
	bare   bool                         // answer a play with no uses, as an arcade from before prizes

	// around, if set, is handed each call in the arcade's stead, with the arcade to pass it on
	// to: for what no arcade does on request, such as an answer that is lost on its way back.
	around func(w http.ResponseWriter, r *http.Request, arcade http.HandlerFunc)
}

func newFakeArcade(t *testing.T) *fakeArcade {
	f := &fakeArcade{t: t, accounts: map[string]string{}, tickets: map[string]string{}, tokens: map[string]string{}, plans: map[string]string{}, hidden: map[string]bool{}, played: []map[string]any{}, balance: map[string]int{},
		stock: slices.Clone(fakeStock), owned: map[string]map[string]bool{}, using: map[string]map[string]string{}, marks: map[string]string{}, titles: map[string]string{},
		boards: map[string]any{}, stamps: map[string]any{"has": fakeHas, "yours": []any{}}, card: maps.Clone(fakeCard), cardOff: map[string]bool{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		around := f.around
		f.mu.Unlock()
		if around == nil {
			around = func(w http.ResponseWriter, r *http.Request, arcade http.HandlerFunc) { arcade(w, r) }
		}
		around(w, r, f.serve)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// secret makes a token or a ticket of the arcade's shape: 43 letters.
func (f *fakeArcade) secret() string {
	f.made++
	return fmt.Sprintf("%043d", f.made)
}

func refuse(w http.ResponseWriter, status int, kind, words string) {
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": words, "kind": kind})
}

func (f *fakeArcade) serve(w http.ResponseWriter, r *http.Request) {
	if handle, ok := strings.CutPrefix(r.URL.Path, "/v2/profile/"); ok {
		r.SetPathValue("handle", handle)
	}
	if game, ok := strings.CutPrefix(r.URL.Path, "/v2/scores/"); ok {
		r.SetPathValue("game", game)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	f.origin = f.origin || r.Header.Get("Origin") != ""
	if f.broken {
		w.WriteHeader(http.StatusGatewayTimeout)
		io.WriteString(w, "<!DOCTYPE html><p>Error code: 503</p>")
		return
	}
	var in struct {
		Email, Code, Ticket, Handle, Plan, Name string
		Hidden                                  bool
		Off                                     *bool
	}
	body, _ := io.ReadAll(r.Body)
	json.Unmarshal(body, &in)
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if f.counter(w, r, token, in.Name, body) {
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "POST /v2/login":
		f.code, f.tries = "123456", 0
		w.WriteHeader(http.StatusAccepted)
	case "POST /v2/login/code":
		switch {
		case f.code == "" || f.tries >= 5:
			refuse(w, 400, "no-code", "no code is waiting for that email, or it ended; ask for a new one")
		case in.Code != f.code:
			f.tries++
			refuse(w, 400, "wrong-code", "that is not the code")
		default:
			f.code = ""
			if handle, ok := f.accounts[in.Email]; ok {
				t := f.secret()
				f.tokens[t] = in.Email
				json.NewEncoder(w).Encode(map[string]string{"token": t, "handle": handle})
				return
			}
			t := f.secret()
			f.tickets[t] = in.Email
			json.NewEncoder(w).Encode(map[string]string{"ticket": t})
		}
	case "POST /v2/account":
		email, ok := f.tickets[in.Ticket]
		taken := false
		for _, h := range f.accounts {
			taken = taken || h == in.Handle
		}
		switch {
		case !ok:
			refuse(w, 400, "no-ticket", "that sign-in ended; ask for a new code")
		case in.Handle == "root":
			refuse(w, 400, "handle", "a handle is 3 to 16 lowercase letters and digits, and not one the arcade keeps for itself")
		case taken:
			refuse(w, 409, "taken", "that handle is taken")
		default:
			delete(f.tickets, in.Ticket)
			f.accounts[email] = in.Handle
			t := f.secret()
			f.tokens[t] = email
			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(map[string]string{"token": t, "handle": in.Handle})
		}
	case "GET /v2/whoami", "POST /v2/logout", "DELETE /v2/account", "POST /v2/play", "GET /v2/who", "PUT /v2/plan", "PUT /v2/hidden", "GET /v2/profile/" + r.PathValue("handle"), "GET /v2/scores/" + r.PathValue("game"), "GET /v2/stamps", "GET /v2/card", "PUT /v2/card":
		email, ok := f.tokens[token]
		if !ok {
			refuse(w, 401, "session", "not signed in")
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v2/who":
			players := []map[string]string{}
			for _, p := range f.present {
				if !f.hidden[f.emailOf(p["handle"])] {
					players = append(players, p)
				}
			}
			json.NewEncoder(w).Encode(map[string]any{"players": players})
			return
		case "PUT /v2/plan":
			if strings.Contains(in.Plan, ".") {
				refuse(w, 400, "plan", "a plan is one line of 80 characters at most, plain text, with no links or addresses")
				return
			}
			f.plans[email] = strings.TrimSpace(in.Plan)
		case "PUT /v2/hidden":
			f.hidden[email] = in.Hidden
		case "GET /v2/card", "PUT /v2/card":
			switch {
			case f.card == nil:
				http.NotFound(w, r)
				return
			case r.Method == http.MethodGet:
				// The boxes as they stand, off or on: off stops new punches and deletes none.
				card := maps.Clone(f.card)
				card["off"] = f.cardOff[email]
				json.NewEncoder(w).Encode(card)
				return
			case in.Off == nil:
				refuse(w, 400, "request", "say off as true or false")
				return
			}
			f.cardOff[email] = *in.Off
		case "GET /v2/profile/" + r.PathValue("handle"):
			of := f.emailOf(r.PathValue("handle"))
			if of == "" {
				refuse(w, 404, "no-player", "no player has that handle")
				return
			}
			p := map[string]any{"handle": f.accounts[of], "since": "2026-11-29", "games": f.played, "plan": f.plans[of]}
			if f.marks[of] != "" {
				p["mark"] = f.marks[of]
			}
			if f.titles[of] != "" {
				p["title"] = f.titles[of]
			}
			if of == email {
				p["tickets"] = f.balance[email]
			}
			json.NewEncoder(w).Encode(p)
			return
		case "GET /v2/stamps":
			if f.stamps == nil {
				http.NotFound(w, r)
				return
			}
			json.NewEncoder(w).Encode(f.stamps)
			return
		case "GET /v2/scores/" + r.PathValue("game"):
			if board, ok := f.boards[r.PathValue("game")]; ok {
				json.NewEncoder(w).Encode(board)
				return
			}
			if r.PathValue("game") != "breakshot" {
				refuse(w, 404, "no-game", "the arcade keeps no scores of that game")
				return
			}
			board := f.board
			if board == nil {
				board = map[string]any{"day": "2026-11-30", "board": []any{}}
			}
			json.NewEncoder(w).Encode(board)
			return
		case "GET /v2/whoami":
			json.NewEncoder(w).Encode(map[string]string{"handle": f.accounts[email]})
			return
		case "POST /v2/play":
			play := map[string]any{"token": playToken, "handle": f.accounts[email]}
			if !f.bare {
				uses := maps.Clone(f.odd)
				if uses == nil {
					uses = map[string]any{}
				}
				for kind, name := range f.uses(email) {
					uses[kind] = name
				}
				play["uses"] = uses
			}
			json.NewEncoder(w).Encode(play)
			return
		case "DELETE /v2/account":
			delete(f.accounts, email)
			for t, e := range f.tokens {
				if e == email {
					delete(f.tokens, t)
				}
			}
		default:
			delete(f.tokens, token)
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

// fakeStock is the prize counter the fake arcade opens with: a few prizes of each kind, as the
// arcade answers them.
var fakeStock = []map[string]any{
	{"kind": "mark", "name": "dot", "price": 20, "shows": "•"},
	{"kind": "mark", "name": "spade", "price": 40, "shows": "♠"},
	{"kind": "title", "name": "night-owl", "price": 300, "shows": "night owl"},
	{"kind": "felt", "name": "blue", "price": 400, "game": "breakshot"},
	{"kind": "cue", "name": "ebony", "price": 1500, "game": "breakshot"},
}

// fakeHas is which stamps each game has, as the arcade's stamps answers it: three for a game with
// par and ace lines, played alone for one with none yet.
var fakeHas = map[string][]string{"breakshot": {"played", "par", "ace"}, "round": {"played", "par", "ace"}, "ringroll": {"played"}}

// fakeCard is this week's card as the arcade deals it from today's table, eight boxes, three of
// them punched, in a week that pays nothing yet.
var fakeCard = map[string]any{"week": "2026-12-07", "until": "2026-12-13", "pays": 0, "boxes": []any{
	box("round", "played", true), box("round", "par", true), box("breakshot", "played", false), box("breakshot", "par", false),
	box("ringroll", "played", true), box("barrage", "played", false), box("typebar", "played", false), box("putt", "played", false)}}

// box is a box of a card, as the arcade answers it.
func box(game, stamp string, punched bool) map[string]any {
	return map[string]any{"game": game, "stamp": stamp, "punched": punched}
}

var fakeDefaults = map[string]string{"mark": "none", "title": "none", "felt": "green", "cue": "maple"}

// uses returns what a player uses of each kind: what they chose, or the kind's default.
func (f *fakeArcade) uses(email string) map[string]string {
	uses := maps.Clone(fakeDefaults)
	maps.Copy(uses, f.using[email])
	return uses
}

// counter answers the prize counter's three calls as the arcade does, and reports whether the
// call was one of them. A redeem's body may name the price its player was shown, as the arcade's
// handler reads it: one that names another than the prize's is refused before anything else of
// the prize is looked at, and spends nothing; no body, or a price of 0 or less, names none.
func (f *fakeArcade) counter(w http.ResponseWriter, r *http.Request, token, name string, body []byte) bool {
	path := r.Method + " " + r.URL.Path
	kind, using := strings.CutPrefix(path, "PUT /v2/uses/")
	prize, redeeming := strings.CutPrefix(path, "POST /v2/prizes/")
	if path != "GET /v2/prizes" && !using && !redeeming {
		return false
	}
	email, ok := f.tokens[token]
	if !ok {
		refuse(w, 401, "session", "not signed in")
		return true
	}
	find := func(kind, name string) map[string]any {
		for _, p := range f.stock {
			if p["kind"] == kind && p["name"] == name {
				return p
			}
		}
		return nil
	}
	switch {
	case redeeming:
		kind, name, _ := strings.Cut(prize, "/")
		var shown struct {
			Price int `json:"price"`
		}
		if err := json.NewDecoder(bytes.NewReader(body)).Decode(&shown); err != nil && !errors.Is(err, io.EOF) {
			refuse(w, 400, "request", "the request is not the JSON sign-in reads")
			return true
		}
		p := find(kind, name)
		d, standard := fakeDefaults[kind]
		switch {
		case p != nil && shown.Price > 0 && shown.Price != p["price"].(int):
			refuse(w, 409, "price", "that prize costs a different number of tickets now")
		case standard && name == d:
			refuse(w, 409, "yours", "that prize is already yours") // a default is everyone's
		case p == nil:
			refuse(w, 404, "no-prize", "the counter has no such prize")
		case f.owned[email][kind+" "+name]:
			refuse(w, 409, "yours", "that prize is already yours")
		case f.short || f.balance[email] < p["price"].(int):
			refuse(w, 409, "short", "not enough tickets for that prize")
		default:
			f.balance[email] -= p["price"].(int)
			if f.owned[email] == nil {
				f.owned[email] = map[string]bool{}
			}
			f.owned[email][kind+" "+name] = true
			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(map[string]int{"tickets": f.balance[email]})
		}
	case using:
		d, known := fakeDefaults[kind]
		switch {
		case !known || name != d && find(kind, name) == nil:
			refuse(w, 404, "no-prize", "the counter has no such prize")
		case name != d && !f.owned[email][kind+" "+name]:
			refuse(w, 409, "not-yours", "that prize is not yours yet; redeem it first")
		default:
			if f.using[email] == nil {
				f.using[email] = map[string]string{}
			}
			f.using[email][kind] = name
			w.WriteHeader(http.StatusNoContent)
		}
	default:
		prizes := []map[string]any{}
		for _, p := range f.stock {
			q := maps.Clone(p)
			q["yours"] = !f.stale && f.owned[email][fmt.Sprint(p["kind"], " ", p["name"])]
			prizes = append(prizes, q)
		}
		json.NewEncoder(w).Encode(map[string]any{"tickets": f.balance[email], "prizes": prizes, "defaults": fakeDefaults, "uses": f.uses(email)})
	}
	return true
}

// playToken is the token for playing the fake arcade gives: of the arcade's shape, and the same
// for every session, so that a test can look for it.
var playToken = "p1." + strings.Repeat("a", 54) + "." + strings.Repeat("b", 43)

// signingIn returns a world whose tty1 signs in at a fake arcade.
func signingIn(t *testing.T) (*world, *fakeArcade) {
	t.Helper()
	w := newWorld(t)
	f := newFakeArcade(t)
	w.app.Relay = f.srv.URL
	return w, f
}

// answers makes these lines what tty1's questions are answered with, from now on.
func (w *world) answers(lines ...string) {
	w.app.In = strings.NewReader(strings.Join(lines, "\n") + "\n")
	w.app.prompter = nil
}

// session returns the session kept on the shelf, if there is one.
func (w *world) session() (arcade.Session, bool) {
	w.t.Helper()
	s, ok, err := arcade.Load(w.app.Shelf.Session())
	if err != nil {
		w.t.Fatal(err)
	}
	return s, ok
}

func TestANewPlayerSignsUpAndStaysSignedIn(t *testing.T) {
	w, f := signingIn(t)
	w.answers("player@example.com", "123456", "kyro")
	status, out, errs := w.run("login")
	want := "Signing in at " + f.srv.URL + ", which TTY1_RELAY names.\n" +
		"Email: A code is on its way to you. It is good for 10 minutes.\n" +
		"Code: Pick a handle, the name other players see.\n" +
		"3 to 16 lowercase letters and digits.\n" +
		"Handle: Signed in as kyro.\n"
	if status != 0 || out != want {
		t.Fatalf("login = %d\n%q\nwant\n%q\n%s", status, out, want, errs)
	}
	s, ok := w.session()
	if !ok || s.Handle != "kyro" || s.Relay != f.srv.URL {
		t.Fatalf("the session kept = %+v %v", s, ok)
	}
	data, _ := os.ReadFile(w.app.Shelf.Session())
	if strings.Contains(string(data), "example.com") {
		t.Errorf("the session file holds the email: %s", data)
	}
	if !ownersAlone(t, w.app.Shelf.Session()) {
		t.Error("the session file's mode is not 0600")
	}
	if status, out, _ := w.run("whoami"); status != 0 || out != "kyro\n" {
		t.Errorf("whoami = %d %q, want kyro", status, out)
	}
	if f.origin {
		t.Error("a call named a web page in Origin, which the arcade refuses")
	}
}

func TestAPlayerWithAnAccountIsNotAskedForAHandle(t *testing.T) {
	w, f := signingIn(t)
	f.accounts["player@example.com"] = "kyro"
	w.answers("player@example.com", "123456")
	if status, out, errs := w.run("login"); status != 0 || strings.Contains(out, "Handle:") || !strings.HasSuffix(out, "Signed in as kyro.\n") {
		t.Errorf("login = %d %q %s, want signed in with no handle asked for", status, out, errs)
	}
}

func TestAWrongCodeIsAskedForAgainUntilTheArcadeEndsIt(t *testing.T) {
	w, _ := signingIn(t)
	w.answers("player@example.com", "000000", "12345", "123456", "kyro")
	if status, _, errs := w.run("login"); status != 0 || errs != "That is not the code.\nThat is not the code.\n" {
		t.Errorf("login with two wrong codes, then the right one = %d %q", status, errs)
	}

	w, _ = signingIn(t)
	w.answers("player@example.com", "000001", "000002", "000003", "000004", "000005", "123456")
	status, _, errs := w.run("login")
	if status != 1 || !strings.HasSuffix(unfit(errs), "No code is waiting for that email, or it ended; ask for a new one. tty1 login asks for one. ") {
		t.Errorf("login with five wrong codes = %d %q, want it to stop when the arcade ends the code", status, errs)
	}
	if _, ok := w.session(); ok {
		t.Error("a session was kept from a code that ended")
	}
}

func TestAHandleTakenOrMisshapenIsAskedForAgain(t *testing.T) {
	w, f := signingIn(t)
	f.accounts["other@example.com"] = "kyro"
	w.answers("player@example.com", "123456", "Kyro!", "root", "kyro", "kyro2")
	calls := len(f.calls)
	status, out, errs := w.run("login")
	want := "A handle is 3 to 16 lowercase letters and digits.\n" +
		"A handle is 3 to 16 lowercase letters and digits, and not one the arcade keeps for itself.\n" +
		"That handle is taken.\n"
	if status != 0 || unfit(errs) != unfit(want) || !strings.HasSuffix(out, "Signed in as kyro2.\n") {
		t.Errorf("login = %d %q\nerrors %q\nwant %q", status, out, errs, want)
	}
	// Kyro! was turned away here, before the arcade was asked.
	if n := len(f.calls) - calls; n != 5 {
		t.Errorf("%d calls to the arcade, want 5: login, code, and three handles", n)
	}
}

func TestLoginWhenSignedInSaysSo(t *testing.T) {
	w, f := signingIn(t)
	w.answers("player@example.com", "123456", "kyro")
	w.run("login")
	calls := len(f.calls)
	w.answers("other@example.com")
	if status, _, errs := w.run("login"); status != 1 || errs != "Signed in as kyro already. tty1 logout first to sign in as someone else.\n" {
		t.Errorf("login again = %d %q", status, errs)
	}
	if len(f.calls) != calls {
		t.Error("login again asked the arcade for a code")
	}
}

func TestLogoutEndsTheSessionHereAndThere(t *testing.T) {
	w, f := signingIn(t)
	w.answers("player@example.com", "123456", "kyro")
	w.run("login")
	if status, out, _ := w.run("logout"); status != 0 || out != "Signed out.\n" {
		t.Errorf("logout = %d %q", status, out)
	}
	if _, ok := w.session(); ok || len(f.tokens) != 0 {
		t.Errorf("after logout: a session kept here %v, sessions at the arcade %d; want none", ok, len(f.tokens))
	}
	if status, _, errs := w.run("whoami"); status != 1 || errs != "No one is signed in. tty1 login signs you in.\n" {
		t.Errorf("whoami after logout = %d %q", status, errs)
	}
	if status, out, _ := w.run("logout"); status != 0 || out != "No one is signed in.\n" {
		t.Errorf("logout with no one signed in = %d %q", status, out)
	}
}

func TestLogoutWithTheArcadeGoneForgetsTheSessionAllTheSame(t *testing.T) {
	w, f := signingIn(t)
	w.answers("player@example.com", "123456", "kyro")
	w.run("login")
	f.srv.Close()
	if status, out, _ := w.run("logout"); status != 0 || unfit(out) != "Signed out here. The arcade could not be reached, so tty1 cannot say whether the session ended at the arcade too. If not, it ends by itself after 180 days unused. " {
		t.Errorf("logout with the arcade gone = %d %q", status, out)
	}
	if _, ok := w.session(); ok {
		t.Error("the session was kept")
	}
}

// A refusal of the arcade's own says the session was not ended there.
func TestLogoutTheArcadeRefusedSaysItCouldNotBeTold(t *testing.T) {
	w, f := signedInAs(t, "kyro")
	f.set(func() {
		f.around = func(rw http.ResponseWriter, r *http.Request, arcade http.HandlerFunc) {
			refuse(rw, http.StatusTooManyRequests, "busy", "sign-in is busy; try again in a minute")
		}
	})
	if status, out, _ := w.run("logout"); status != 0 || out != "Signed out here; the arcade could not be told,\nso the session ends by itself after 180 days unused.\n" {
		t.Errorf("logout the arcade refused = %d %q", status, out)
	}
	if _, ok := w.session(); ok || len(f.tokens) != 1 {
		t.Errorf("after a refused logout: a session kept here %v, sessions at the arcade %d; want none here and one there", ok, len(f.tokens))
	}
}

// A session file others can read is used by no command but logout, which ends it at the arcade
// too and removes it.
func TestOnlyLogoutUsesASessionOthersCanRead(t *testing.T) {
	w, f := signedInAs(t, "kyro")
	path := w.app.Shelf.Session()
	othersCanRead(t, path)
	calls := len(f.calls)
	refused := path + " can be read by others on this machine, so tty1 will not use it; tty1 logout ends the session it holds and removes it. "
	for _, command := range [][]string{{"whoami"}, {"who"}, {"profile"}, {"plan"}, {"scores", "breakshot"}, {"prizes"}, {"redeem", "mark", "dot"}, {"use", "mark", "dot"}, {"account", "delete"}, {"login"}} {
		w.answers("kyro")
		if status, _, errs := w.run(command...); status != 1 || unfit(errs) != refused {
			t.Errorf("%v = %d %q, want %q", command, status, errs, refused)
		}
	}
	if len(f.calls) != calls || len(f.tokens) != 1 {
		t.Errorf("the refused session was used: calls %v, sessions at the arcade %d", f.calls[calls:], len(f.tokens))
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("a command but logout removed the session file: %v", err)
	}

	if status, out, errs := w.run("logout"); status != 0 || out != "Signed out.\n" {
		t.Errorf("logout = %d %q %q", status, out, errs)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) || len(f.tokens) != 0 {
		t.Errorf("after logout: the file %v, sessions at the arcade %d; want neither", err, len(f.tokens))
	}
}

// With the arcade gone, a session file others can read is removed as any other is.
func TestLogoutOfASessionOthersCanReadWithTheArcadeGone(t *testing.T) {
	w, f := signedInAs(t, "kyro")
	othersCanRead(t, w.app.Shelf.Session())
	f.srv.Close()
	if status, out, _ := w.run("logout"); status != 0 || unfit(out) != "Signed out here. The arcade could not be reached, so tty1 cannot say whether the session ended at the arcade too. If not, it ends by itself after 180 days unused. " {
		t.Errorf("logout with the arcade gone = %d %q", status, out)
	}
	if _, err := os.Stat(w.app.Shelf.Session()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the session file was kept: %v", err)
	}
}

// Even from a session file others can read, the token goes only to the relay it came from.
func TestLogoutSendsASessionOthersCanReadNowhereElse(t *testing.T) {
	w, f := signingIn(t)
	if err := arcade.Save(w.app.Shelf.Session(), arcade.Session{Relay: "https://relay.example.invalid", Handle: "kyro", Token: strings.Repeat("a", 43)}); err != nil {
		t.Fatal(err)
	}
	othersCanRead(t, w.app.Shelf.Session())
	if status, _, errs := w.run("logout"); status != 1 || !strings.Contains(unfit(errs), "Signed in as kyro at https://relay.example.invalid, not at "+f.srv.URL) {
		t.Errorf("logout of a session at another relay = %d %q", status, errs)
	}
	if len(f.calls) != 0 {
		t.Errorf("the arcade was called: %v", f.calls)
	}
	if _, err := os.Stat(w.app.Shelf.Session()); err != nil {
		t.Errorf("the session file was removed: %v", err)
	}
}

func TestASessionTheArcadeEndedIsForgotten(t *testing.T) {
	w, f := signingIn(t)
	w.answers("player@example.com", "123456", "kyro")
	w.run("login")
	clear(f.tokens)
	if status, _, errs := w.run("whoami"); status != 1 || errs != "The session ended, so no one is signed in now. tty1 login signs you in.\n" {
		t.Errorf("whoami of an ended session = %d %q", status, errs)
	}
	if _, ok := w.session(); ok {
		t.Error("the ended session was kept")
	}
}

func TestAccountDeleteWantsTheHandleTyped(t *testing.T) {
	w, f := signingIn(t)
	w.answers("player@example.com", "123456", "kyro")
	w.run("login")

	w.answers("kyr")
	status, out, errs := w.run("account", "delete")
	if status != 1 || out != "This deletes the account kyro at once, with every session of it.\nType kyro to go on: " || errs != "Nothing was deleted.\n" {
		t.Errorf("account delete, the handle mistyped = %d %q %q", status, out, errs)
	}
	if _, ok := f.accounts["player@example.com"]; !ok {
		t.Fatal("the account was deleted with the handle mistyped")
	}

	w.answers("kyro")
	if status, out, errs := w.run("account", "delete"); status != 0 || !strings.HasSuffix(out, "The account kyro is deleted.\n") {
		t.Errorf("account delete = %d %q %s", status, out, errs)
	}
	if _, ok := f.accounts["player@example.com"]; ok {
		t.Error("the account is still at the arcade")
	}
	if _, ok := w.session(); ok {
		t.Error("the session of a deleted account was kept")
	}
	if status, _, _ := w.run("account"); status != 2 {
		t.Errorf("account with no delete = %d, want 2", status)
	}
}

func TestATokenGoesOnlyToTheRelayItCameFrom(t *testing.T) {
	w, f := signingIn(t)
	w.answers("player@example.com", "123456", "kyro")
	w.run("login")
	other := newFakeArcade(t)
	w.app.Relay = other.srv.URL
	for _, command := range [][]string{{"whoami"}, {"logout"}, {"account", "delete"}} {
		w.answers("kyro")
		if status, _, errs := w.run(command...); status != 1 || !strings.Contains(errs, "Signed in as kyro at "+f.srv.URL+", not at "+other.srv.URL) {
			t.Errorf("%v at another relay = %d %q", command, status, errs)
		}
	}
	if len(other.calls) != 0 {
		t.Errorf("the other relay was called: %v", other.calls)
	}
	if _, ok := w.session(); !ok {
		t.Error("the session was lost")
	}
}

func TestOnlyTheWayBackToTheArcadeIsAdvised(t *testing.T) {
	w, f := signingIn(t)
	at := func(relay string) {
		t.Helper()
		if err := arcade.Save(w.app.Shelf.Session(), arcade.Session{Relay: relay, Handle: "kyro", Token: strings.Repeat("a", 43)}); err != nil {
			t.Fatal(err)
		}
	}
	at(arcade.Relay)
	if _, _, errs := w.run("whoami"); !strings.Contains(errs, "Unset TTY1_RELAY to use that session.") {
		t.Errorf("signed in at the arcade, pointed elsewhere: %q", errs)
	}
	// A relay named in the file is never advised: someone else may have put it there.
	at("https://relay.example.com")
	w.app.Relay = arcade.Relay
	if _, _, errs := w.run("whoami"); strings.Contains(errs, "TTY1_RELAY") || !strings.Contains(unfit(errs), "remove "+w.app.Shelf.Session()) {
		t.Errorf("signed in at another relay: %q, want it to say where the session is, and no advice to go there", errs)
	}
	if len(f.calls) != 0 {
		t.Errorf("the arcade was called: %v", f.calls)
	}
}

func TestASessionThatCannotBeKeptIsEndedAtTheArcade(t *testing.T) {
	w, f := signingIn(t)
	dir := w.app.Shelf.Dir()
	if posix {
		if err := os.MkdirAll(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		os.Chmod(dir, 0o500)
		t.Cleanup(func() { os.Chmod(dir, 0o755) })
	} else {
		put(t, dir, "a file where the folder would be")
	}
	w.answers("player@example.com", "123456", "kyro")
	if status, _, errs := w.run("login"); status != 1 || !strings.HasPrefix(errs, "The session could not be kept, so tty1 signed out again") {
		t.Errorf("login with the folder unwritable = %d %q", status, errs)
	}
	if len(f.tokens) != 0 {
		t.Errorf("%d sessions left at the arcade that nothing here remembers", len(f.tokens))
	}
}

func TestTheEdgesPageIsNoAnswer(t *testing.T) {
	w, f := signingIn(t)
	f.broken = true
	w.answers("player@example.com")
	if status, _, errs := w.run("login"); status != 1 || unfit(errs) != "The arcade did not answer, so tty1 cannot say whether a code was sent. tty1 login asks for a new one. " {
		t.Errorf("login with the arcade's sign-in down = %d %q", status, errs)
	}
}

func TestCtrlCOrTheEndOfTheInputAtAQuestionStops(t *testing.T) {
	w, _ := signingIn(t)
	r, pw := io.Pipe()
	t.Cleanup(func() { pw.Close() })
	w.app.In, w.app.prompter = r, nil
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if status := w.app.Run(ctx, []string{"login"}); status != 1 || w.err.String() != "Nothing was done.\n" {
		t.Errorf("login left with Ctrl-C = %d %q", status, w.err.String())
	}
	if time.Since(start) > 5*time.Second {
		t.Error("login did not stop at Ctrl-C")
	}

	w.app.In, w.app.prompter = strings.NewReader("player@example.com\n"), nil
	if status, _, errs := w.run("login"); status != 1 || errs != "Nothing was done.\n" {
		t.Errorf("login with the input ended before the code = %d %q", status, errs)
	}
}

// Stopped at its question, account delete has asked the arcade nothing, so nothing was done.
func TestAccountDeleteStoppedAtItsQuestionDoesNothing(t *testing.T) {
	w, f := signedInAs(t, "kyro")
	r, pw := io.Pipe()
	t.Cleanup(func() { pw.Close() })
	w.app.In, w.app.prompter = r, nil
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	w.err.Reset()
	if status := w.app.Run(ctx, []string{"account", "delete"}); status != 1 || w.err.String() != "Nothing was done.\n" {
		t.Errorf("account delete left with Ctrl-C at its question = %d %q", status, w.err.String())
	}
	w.app.In, w.app.prompter = strings.NewReader(""), nil
	if status, _, errs := w.run("account", "delete"); status != 1 || errs != "Nothing was done.\n" {
		t.Errorf("account delete with the input ended at its question = %d %q", status, errs)
	}
	f.set(func() {
		if slices.Contains(f.calls, "DELETE /v2/account") || f.accounts[me] != "kyro" {
			t.Errorf("the arcade was asked %v and holds the account: %q; want no delete asked for", f.calls, f.accounts[me])
		}
	})
}

// Once a call that changes something has gone out, tty1 never says that nothing happened unless
// the arcade said so: it says it cannot tell, and names what shows what is true, which then does.
// In the first three ways the arcade did what was asked and its answer was lost; in the last two
// it never did.
func TestAfterTheCallNoAnswerIsNotNothingDone(t *testing.T) {
	type lost func(w http.ResponseWriter, r *http.Request, stop func())
	held := func(w http.ResponseWriter, r *http.Request, stop func()) {
		stop()
		// The answer is held back until tty1 has hung up, so that it cannot come first.
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	}
	cut := func(http.ResponseWriter, *http.Request, func()) { panic(http.ErrAbortHandler) }
	edge := func(w http.ResponseWriter, r *http.Request, stop func()) {
		w.WriteHeader(http.StatusGatewayTimeout)
		io.WriteString(w, "<!DOCTYPE html><p>Error code: 503</p>")
	}
	ways := []struct {
		what string
		done bool
		lost lost // nil for an arcade that is down
		why  string
	}{
		{"tty1 stopped while the answer was on its way", true, held, "tty1 was stopped before the arcade answered, so it"},
		{"the line cut before the answer", true, cut, "The arcade could not be reached, so tty1"},
		{"the page DigitalOcean's edge shows in the answer's place", true, edge, "The arcade did not answer, so tty1"},
		{"the line cut before the arcade had the call", false, cut, "The arcade could not be reached, so tty1"},
		{"the arcade down", false, nil, "The arcade could not be reached, so tty1"},
	}
	commands := []struct {
		args   []string
		before func(f *fakeArcade)
		said   string // after the why
		// shows checks that what the command pointed at says what is true, for an arcade that is up.
		shows func(w *world, done bool) error
	}{
		{[]string{"account", "delete"}, nil, " cannot say whether the account kyro was deleted. tty1 whoami shows whether it is still there.\n", func(w *world, done bool) error {
			status, out, errs := w.run("whoami")
			if done && (status != 1 || errs != "The session ended, so no one is signed in now. tty1 login signs you in.\n") || !done && (status != 0 || out != "kyro\n") {
				return fmt.Errorf("whoami = %d %q %q", status, out, errs)
			}
			return nil
		}},
		{[]string{"use", "felt", "blue"}, func(f *fakeArcade) { f.owned[me] = map[string]bool{"felt blue": true} }, " cannot say whether your felt changed. tty1 prizes shows what you use.\n", func(w *world, done bool) error {
			_, out, _ := w.run("prizes")
			if strings.Contains(out, "400  yours, in use\n") != done || !strings.Contains(out, "400  yours") {
				return fmt.Errorf("prizes = %q", out)
			}
			return nil
		}},
		{[]string{"plan", "practising the break"}, nil, " cannot say whether your plan changed. tty1 plan shows what it is now.\n", func(w *world, done bool) error {
			want := "You have no plan. tty1 plan \"...\" sets one.\n"
			if done {
				want = "practising the break\n"
			}
			if _, out, _ := w.run("plan"); out != want {
				return fmt.Errorf("plan = %q, want %q", out, want)
			}
			return nil
		}},
		{[]string{"who", "--hide"}, nil, " cannot say whether you are hidden from tty1 who. tty1 who --hide again makes sure.\n", nil},
		{[]string{"who", "--show"}, func(f *fakeArcade) { f.hidden[me] = true }, " cannot say whether you show in tty1 who. tty1 who --show again makes sure.\n", nil},
		{[]string{"card", "--off"}, nil, " cannot say whether your card is off. tty1 card --off again makes sure.\n", nil},
		{[]string{"card", "--on"}, func(f *fakeArcade) { f.cardOff[me] = true }, " cannot say whether your card is on. tty1 card --on again makes sure.\n", nil},
		{[]string{"logout"}, nil, " cannot say whether the session ended at the arcade too. If not, it ends by itself after 180 days unused.\n", nil},
	}
	for _, c := range commands {
		for _, way := range ways {
			name := strings.Join(c.args, " ") + ", " + way.what
			w, f := signedInAs(t, "kyro")
			ctx, stop := context.WithCancel(context.Background())
			f.set(func() {
				if c.before != nil {
					c.before(f)
				}
				f.around = func(rw http.ResponseWriter, r *http.Request, arcade http.HandlerFunc) {
					if r.Method == http.MethodGet {
						arcade(rw, r)
						return
					}
					if way.done {
						arcade(httptest.NewRecorder(), r) // the arcade does it, and its answer goes nowhere
					}
					way.lost(rw, r, stop)
				}
			})
			if way.lost == nil {
				f.srv.Close()
			}
			w.answers("kyro") // the handle, typed at account delete's question
			w.out.Reset()
			w.err.Reset()
			status := w.app.Run(ctx, c.args)
			stop()
			said, wantStatus, want := w.err.String(), 1, way.why+c.said
			if c.args[0] == "logout" {
				// Signed out here all the same, which is what was asked: said on the output, as done.
				said, wantStatus, want = w.out.String(), 0, "Signed out here. "+want
				if _, ok := w.session(); ok {
					t.Errorf("%s: the session was kept here", name)
				}
			}
			if status != wantStatus || unfit(said) != unfit(want) {
				t.Errorf("%s = %d %q, want %d %q", name, status, said, wantStatus, want)
			}
			if way.lost == nil {
				continue
			}
			hide := len(c.args) > 1 && c.args[1] == "--hide"
			off := len(c.args) > 1 && c.args[1] == "--off"
			f.set(func() {
				f.around = nil
				// Each who and card starts the other way round from what it asks for.
				if c.args[0] == "who" && (f.hidden[me] == hide) != way.done {
					t.Errorf("%s: the arcade holds hidden %v; the test wants the call done: %v", name, f.hidden[me], way.done)
				}
				if c.args[0] == "card" && (f.cardOff[me] == off) != way.done {
					t.Errorf("%s: the arcade holds the card off %v; the test wants the call done: %v", name, f.cardOff[me], way.done)
				}
				if c.args[0] == "logout" && (len(f.tokens) == 0) != way.done {
					t.Errorf("%s: the arcade holds %d sessions; the test wants the call done: %v", name, len(f.tokens), way.done)
				}
			})
			if c.shows != nil {
				if err := c.shows(w, way.done); err != nil {
					t.Errorf("%s, then: %v", name, err)
				}
			}
			if c.args[0] == "who" || c.args[0] == "card" {
				// Asking again makes sure, as said.
				status, _, errs := w.run(c.args...)
				f.set(func() {
					if status != 0 || f.hidden[me] != hide || f.cardOff[me] != off {
						t.Errorf("%s, then %v again = %d %q, and the arcade holds hidden %v, the card off %v", name, c.args, status, errs, f.hidden[me], f.cardOff[me])
					}
				})
			}
		}
	}
}

// stopsAt is tty1's output, which stops it as Ctrl-C does the moment it asks question.
type stopsAt struct {
	io.Writer
	question string
	stop     func()
}

func (s stopsAt) Write(p []byte) (int, error) {
	if strings.Contains(string(p), s.question) {
		s.stop()
	}
	return s.Writer.Write(p)
}

// Stopped at any of login's questions, tty1 has no call on the way and asks for nothing more, so
// nothing was done.
func TestLoginStoppedAtAQuestionDoesNothing(t *testing.T) {
	for _, c := range []struct {
		question string
		typed    []string // the answers to the questions before it
		calls    []string // what the arcade was asked before it
	}{
		{"Email:", nil, nil},
		{"Code:", []string{me}, []string{"POST /v2/login"}},
		{"Handle:", []string{me, "123456"}, []string{"POST /v2/login", "POST /v2/login/code"}},
	} {
		w, f := signingIn(t)
		r, pw := io.Pipe()
		t.Cleanup(func() { pw.Close() })
		go func() {
			for _, line := range c.typed {
				io.WriteString(pw, line+"\n")
			}
		}()
		ctx, stop := context.WithCancel(context.Background())
		w.app.In, w.app.prompter = r, nil
		w.app.Out = stopsAt{&w.out, c.question, stop}
		w.err.Reset()
		if status := w.app.Run(ctx, []string{"login"}); status != 1 || w.err.String() != "Nothing was done.\n" {
			t.Errorf("login stopped at %s = %d %q, want 1 and nothing done", c.question, status, w.err.String())
		}
		stop()
		f.set(func() {
			if !slices.Equal(f.calls, c.calls) {
				t.Errorf("login stopped at %s asked the arcade %v, want %v", c.question, f.calls, c.calls)
			}
		})
	}
}

// Once one of login's calls has gone out, tty1 never says that nothing happened unless the arcade
// said so: it says what it cannot tell, and that tty1 login starts again, which then signs the
// player in. In the first three ways the arcade did what was asked and its answer was lost; in the
// last two it never did.
func TestLoginAfterACallNoAnswerIsNotNothingDone(t *testing.T) {
	type lost func(w http.ResponseWriter, r *http.Request, stop func())
	held := func(w http.ResponseWriter, r *http.Request, stop func()) {
		stop()
		// The answer is held back until tty1 has hung up, so that it cannot come first.
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	}
	cut := func(http.ResponseWriter, *http.Request, func()) { panic(http.ErrAbortHandler) }
	edge := func(w http.ResponseWriter, r *http.Request, stop func()) {
		w.WriteHeader(http.StatusGatewayTimeout)
		io.WriteString(w, "<!DOCTYPE html><p>Error code: 503</p>")
	}
	ways := []struct {
		what string
		done bool
		lost lost // nil for an arcade that is down from the start
		why  string
	}{
		{"tty1 stopped while the answer was on its way", true, held, "tty1 was stopped before the arcade answered, so it"},
		{"the line cut before the answer", true, cut, "The arcade could not be reached, so tty1"},
		{"the page DigitalOcean's edge shows in the answer's place", true, edge, "The arcade did not answer, so tty1"},
		{"the line cut before the arcade had the call", false, cut, "The arcade could not be reached, so tty1"},
		{"the arcade down", false, nil, "The arcade could not be reached, so tty1"},
	}
	calls := []struct {
		call    string // the call whose answer is lost
		account bool   // whether the email has an account already
		said    string // after the why
		did     func(f *fakeArcade) bool
	}{
		{"POST /v2/login", false, " cannot say whether a code was sent. tty1 login asks for a new one.\n",
			func(f *fakeArcade) bool { return f.code != "" }},
		{"POST /v2/login/code", true, " cannot say whether the code worked. tty1 login asks for a new one.\n",
			func(f *fakeArcade) bool { return len(f.tokens) == 1 }}, // a session never kept here
		{"POST /v2/account", false, " cannot say whether the account kyro was created. tty1 login signs you in to it if it was.\n",
			func(f *fakeArcade) bool { return f.accounts[me] == "kyro" }},
	}
	for i, c := range calls {
		for _, way := range ways {
			if way.lost == nil && i > 0 {
				continue // an arcade down from the start never gets past the first call
			}
			name := c.call + ", " + way.what
			w, f := signingIn(t)
			ctx, stop := context.WithCancel(context.Background())
			f.set(func() {
				if c.account {
					f.accounts[me] = "kyro"
				}
				f.around = func(rw http.ResponseWriter, r *http.Request, arcade http.HandlerFunc) {
					if r.Method+" "+r.URL.Path != c.call {
						arcade(rw, r)
						return
					}
					if way.done {
						arcade(httptest.NewRecorder(), r) // the arcade does it, and its answer goes nowhere
					}
					way.lost(rw, r, stop)
				}
			})
			if way.lost == nil {
				f.srv.Close()
			}
			w.answers(me, "123456", "kyro")
			w.out.Reset()
			w.err.Reset()
			status := w.app.Run(ctx, []string{"login"})
			stop()
			if want := way.why + c.said; status != 1 || unfit(w.err.String()) != unfit(want) {
				t.Errorf("%s: login = %d %q, want 1 %q", name, status, w.err.String(), want)
			}
			if _, ok := w.session(); ok {
				t.Errorf("%s: a session was kept", name)
			}
			if way.lost == nil {
				continue
			}
			f.set(func() {
				f.around = nil
				if c.did(f) != way.done {
					t.Errorf("%s: the arcade did what was asked: %v; the test wants %v", name, c.did(f), way.done)
				}
			})
			// tty1 login, as said, signs the player in, into the account if it was created.
			w.answers(me, "123456", "kyro")
			has := c.account || c.call == "POST /v2/account" && way.done
			if status, out, errs := w.run("login"); status != 0 || !strings.HasSuffix(out, "Signed in as kyro.\n") || strings.Contains(out, "Handle:") == has {
				t.Errorf("%s, then login = %d %q %q; the account was there: %v", name, status, out, errs, has)
			}
		}
	}
}

func TestTheArcadesWordsArePrintedAsWordsOnly(t *testing.T) {
	w := newWorld(t)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		refuse(rw, 400, "email", "\x1b]0;owned\x07that is \x1b[31mnot\u202e an email")
	}))
	t.Cleanup(srv.Close)
	w.app.Relay = srv.URL
	w.answers("x")
	if status, _, errs := w.run("login"); status != 1 || !strings.Contains(errs, "an email.") || strings.ContainsAny(errs, "\x1b\x07\u202e") {
		t.Errorf("login = %d %q, want the words with nothing a terminal acts on", status, errs)
	}
}

// aGame installs rustwake, as a program that says what it was given to play with.
func aGame(t *testing.T, w *world) {
	t.Helper()
	program := "#!/bin/sh\necho \"$TTY1_PLAY $TTY1_RELAY\"\n"
	w.publish("tty1", "v1.0.0", rel{})
	w.publish("rustwake", "v0.1.0", rel{archive: pack(t, entry{name: "./", kind: '5'}, entry{name: "./rustwake", body: program})})
	if status, out, errs := w.run("install", "rustwake"); status != 0 {
		t.Fatalf("install = %d %s%s", status, out, errs)
	}
	w.app.Environ = []string{"TTY1_PLAY=inherited", "TTY1_RELAY=https://elsewhere.example", "HOME=/home/player"}
}

func TestAGameRunSignedInIsGivenATokenForPlayingAlone(t *testing.T) {
	w, f := signingIn(t)
	aGame(t, w)
	w.answers("player@example.com", "123456", "kyro")
	w.run("login")
	s, _ := w.session()
	status, out, errs := w.run("run", "rustwake")
	if status != 0 || out != playToken+" "+f.srv.URL+"\n" || errs != "" {
		t.Errorf("run signed in = %d %q %q, want the token for playing and its relay", status, out, errs)
	}
	if strings.Contains(out, s.Token) {
		t.Error("the game was given the session's token")
	}
}

func TestAGameRunSignedOutIsGivenNothingToPlayWith(t *testing.T) {
	w, _ := signingIn(t)
	aGame(t, w)
	if status, out, errs := w.run("run", "rustwake"); status != 0 || out != " \n" || errs != "" {
		t.Errorf("run signed out = %d %q %q, want nothing inherited passed on, and no note", status, out, errs)
	}
}

func TestAGameRunWithNoTokenToHavePlaysAsAGuest(t *testing.T) {
	w, f := signingIn(t)
	aGame(t, w)
	w.answers("player@example.com", "123456", "kyro")
	w.run("login")
	clear(f.tokens)
	status, out, errs := w.run("run", "rustwake")
	if status != 0 || out != " \n" || errs != "Your session ended, so rustwake plays as a guest. tty1 login signs you in again.\n" {
		t.Errorf("run with the session ended = %d %q %q", status, out, errs)
	}
	if _, ok := w.session(); ok {
		t.Error("the ended session was kept")
	}

	w.answers("player@example.com", "123456", "kyro")
	w.run("login")
	f.srv.Close()
	status, out, errs = w.run("run", "rustwake")
	if status != 0 || out != " \n" || !strings.HasPrefix(errs, "The arcade could not give rustwake a token for playing, so it plays as a guest: the arcade could not be reached") {
		t.Errorf("run with the arcade gone = %d %q %q", status, out, errs)
	}
}

// emailOf returns the email of the account with a handle, or "". It must be called with f.mu held.
func (f *fakeArcade) emailOf(handle string) string {
	for email, h := range f.accounts {
		if h == handle {
			return email
		}
	}
	return ""
}

// signedInAs returns a world signed in as handle at a fake arcade.
func signedInAs(t *testing.T, handle string) (*world, *fakeArcade) {
	t.Helper()
	w, f := signingIn(t)
	w.answers("player@example.com", "123456", handle)
	if status, _, errs := w.run("login"); status != 0 {
		t.Fatalf("login = %d %s", status, errs)
	}
	return w, f
}

func TestWhoListsThePlayersInAndHidesOnAsking(t *testing.T) {
	w, f := signedInAs(t, "kyro")
	if status, out, _ := w.run("who"); status != 0 || out != "No one is in the arcade right now.\n" {
		t.Errorf("who with nobody in = %d %q", status, out)
	}
	f.present = []map[string]string{{"handle": "ana", "game": "breakshot", "where": "lobby"}, {"handle": "kyro", "game": "breakshot", "where": "playing"}}
	if status, out, _ := w.run("who"); status != 0 || out != "ana   breakshot  in the lobby\nkyro  breakshot  playing\n" {
		t.Errorf("who = %d %q", status, out)
	}
	if status, out, _ := w.run("who", "--hide"); status != 0 || out != "You are hidden from tty1 who.\n" {
		t.Errorf("who --hide = %d %q", status, out)
	}
	if _, out, _ := w.run("who"); strings.Contains(out, "kyro") {
		t.Errorf("who after --hide = %q, want kyro left out", out)
	}
	if status, out, _ := w.run("who", "--show"); status != 0 || out != "You show in tty1 who again.\n" {
		t.Errorf("who --show = %d %q", status, out)
	}
	if status, _, _ := w.run("who", "--everyone"); status != 2 {
		t.Errorf("who --everyone = %d, want 2", status)
	}
}

func TestAProfileSaysWhatThePlayerShares(t *testing.T) {
	w, f := signedInAs(t, "kyro")
	if status, out, _ := w.run("profile", "kyro"); status != 0 || out != "kyro\nSince 2026-11-29\nTickets: 0\nNo matches played yet.\n" {
		t.Errorf("profile with no games or plan = %d %q", status, out)
	}
	f.played = []map[string]any{{"game": "breakshot", "matches": 3}, {"game": "rustwake", "matches": 1}}
	f.plans["player@example.com"] = "practising \x1b[31mthe break"
	want := "kyro\nSince 2026-11-29\nTickets: 0\nPlays breakshot (3 matches)\nPlays rustwake (1 match)\nPlan: practising [31mthe break\n"
	if status, out, _ := w.run("profile", "kyro"); status != 0 || out != want {
		t.Errorf("profile = %d %q, want %q", status, out, want)
	}
	// An arcade that counts wins says them beside the matches.
	f.plans["player@example.com"] = ""
	for _, c := range []struct {
		played []map[string]any
		want   string
	}{
		{[]map[string]any{{"game": "breakshot", "matches": 12, "won": 7}, {"game": "rustwake", "matches": 1, "won": 1}}, "Plays breakshot (12 matches, 7 won)\nPlays rustwake (1 match, 1 won)\n"},
		{[]map[string]any{{"game": "breakshot", "matches": 3, "won": 0}}, "Plays breakshot (3 matches, none won)\n"},
	} {
		f.played = c.played
		want := "kyro\nSince 2026-11-29\nTickets: 0\n" + c.want
		if status, out, _ := w.run("profile", "kyro"); status != 0 || out != want {
			t.Errorf("profile with wins = %d %q, want %q", status, out, want)
		}
	}
	if status, _, errs := w.run("profile", "nobody"); status != 1 || errs != "No player has that handle.\n" {
		t.Errorf("profile of nobody = %d %q", status, errs)
	}
	if status, _, errs := w.run("profile", "Not-One"); status != 1 || errs != "A handle is 3 to 16 lowercase letters and digits.\n" {
		t.Errorf("profile of no handle = %d %q", status, errs)
	}
}

func TestAPlanIsSetShownAndCleared(t *testing.T) {
	w, _ := signedInAs(t, "kyro")
	if _, out, _ := w.run("plan"); out != "You have no plan. tty1 plan \"...\" sets one.\n" {
		t.Errorf("plan with none = %q", out)
	}
	if status, out, _ := w.run("plan", "practising the break"); status != 0 || out != "Your plan is set.\n" {
		t.Errorf("plan set = %d %q", status, out)
	}
	if _, out, _ := w.run("plan"); out != "practising the break\n" {
		t.Errorf("plan = %q", out)
	}
	if status, _, errs := w.run("plan", "see usr.games"); status != 1 || !strings.HasPrefix(errs, "A plan is one line of 80 characters at most") {
		t.Errorf("plan with an address = %d %q", status, errs)
	}
	if status, out, _ := w.run("plan", ""); status != 0 || out != "Your plan is cleared.\n" {
		t.Errorf("plan cleared = %d %q", status, out)
	}
}

func TestYourOwnProfileAloneShowsYourTickets(t *testing.T) {
	w, f := signedInAs(t, "kyro")
	f.mu.Lock()
	f.balance["player@example.com"] = 17
	f.accounts["other@example.com"] = "ana"
	f.mu.Unlock()
	if status, out, _ := w.run("profile"); status != 0 || out != "kyro\nSince 2026-11-29\nTickets: 17\nNo matches played yet.\n" {
		t.Errorf("profile of your own = %d %q", status, out)
	}
	if status, out, _ := w.run("profile", "ana"); status != 0 || strings.Contains(out, "Tickets") {
		t.Errorf("profile of another = %d %q, want no tickets", status, out)
	}
	if status, _, _ := w.run("profile", "kyro", "ana"); status != 2 {
		t.Errorf("profile of two = %d, want 2", status)
	}
}

func TestScoresPrintsTodaysBoardAndYourPlace(t *testing.T) {
	w, f := signedInAs(t, "kyro")
	if status, out, _ := w.run("scores", "breakshot"); status != 0 || out != "No scores of breakshot yet today (2026-11-30, UTC).\n" {
		t.Errorf("scores with none = %d %q", status, out)
	}
	place := func(rank int, handle string, score int) map[string]any {
		return map[string]any{"rank": rank, "handle": handle, "score": score}
	}
	f.mu.Lock()
	f.board = map[string]any{"day": "2026-11-30", "board": []any{place(1, "ana", 9), place(2, "kyro", 10), place(3, "bob", 12)}, "you": place(2, "kyro", 10)}
	f.mu.Unlock()
	want := "breakshot today, 2026-11-30 (UTC)\nRANK  HANDLE  SCORE\n   1  ana         9\n   2  kyro       10  you\n   3  bob        12\n"
	if status, out, errs := w.run("scores", "breakshot"); status != 0 || out != want {
		t.Errorf("scores = %d %q %q, want %q", status, out, errs, want)
	}
	f.mu.Lock()
	f.board = map[string]any{"day": "2026-11-30", "board": []any{place(1, "averylonghandle1", 9)}, "you": place(14, "kyro", 125)}
	f.mu.Unlock()
	want = "breakshot today, 2026-11-30 (UTC)\nRANK  HANDLE            SCORE\n   1  averylonghandle1      9\n  14  kyro                125  you\n"
	if status, out, _ := w.run("scores", "breakshot"); status != 0 || out != want {
		t.Errorf("scores with your place under the best = %d %q, want %q", status, out, want)
	}
	f.mu.Lock()
	f.board = map[string]any{"day": "2026-11-30", "board": []any{place(1, "ana", 9), place(2, "bob", 10)}, "you": place(2, "kyro", 10)}
	f.mu.Unlock()
	want = "breakshot today, 2026-11-30 (UTC)\nRANK  HANDLE  SCORE\n   1  ana         9\n   2  bob        10\n   2  kyro       10  you\n"
	if status, out, _ := w.run("scores", "breakshot"); status != 0 || out != want {
		t.Errorf("scores with another of your rank = %d %q, want %q: your row by the whole of it", status, out, want)
	}
	if status, _, errs := w.run("scores", "rustwake"); status != 1 || errs != "The arcade keeps no scores of that game.\n" {
		t.Errorf("scores of rustwake = %d %q", status, errs)
	}
	for _, args := range [][]string{{"scores"}, {"scores", "breakshot", "rustwake"}, {"scores", "Break!"}} {
		if status, _, _ := w.run(args...); status != 2 {
			t.Errorf("%v = %d, want 2", args, status)
		}
	}
}

func TestWhoProfileAndPlanWantASession(t *testing.T) {
	w, _ := signingIn(t)
	for _, command := range [][]string{{"who"}, {"profile", "kyro"}, {"profile"}, {"plan"}, {"scores", "breakshot"}, {"card"}, {"card", "--off"}} {
		if status, _, errs := w.run(command...); status != 1 || errs != "No one is signed in. tty1 login signs you in.\n" {
			t.Errorf("%v signed out = %d %q", command, status, errs)
		}
	}
}
