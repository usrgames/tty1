package arcade

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

const token = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMN_-0" // the shape of the arcade's: 43 letters

func TestARelayIsHttpsOrThisMachine(t *testing.T) {
	for relay, ok := range map[string]bool{
		"https://relay.usr.games":        true,
		"https://relay.usr.games/":       true,
		"http://127.0.0.1:8080":          true,
		"http://[::1]:8080":              true,
		"http://localhost:8080":          true,
		"http://relay.usr.games":         false,
		"http://10.0.0.2:8080":           false,
		"https://relay.usr.games/v2":     false,
		"https://me:pw@relay.usr.games":  false,
		"https://relay.usr.games/?a=b":   false,
		"relay.usr.games":                false,
		"ftp://relay.usr.games":          false,
		"":                               false,
		"http://127.0.0.1.evil.com:8080": false,
	} {
		if err := Check(relay); (err == nil) != ok {
			t.Errorf("Check(%q) = %v, want ok %v", relay, err, ok)
		}
	}
}

// answering returns a client of a relay that answers every call with status and body, and the
// requests it was sent.
func answering(t *testing.T, status int, body string) (Client, *[]*http.Request) {
	t.Helper()
	var got []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r)
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return Client{Relay: srv.URL, Agent: "tty1/test"}, &got
}

func TestARefusalIsItsKindAndItsWords(t *testing.T) {
	c, _ := answering(t, http.StatusBadRequest, `{"error":"that is not the code","kind":"wrong-code"}`)
	_, err := c.Code(t.Context(), "a@b.co", "123456")
	if Kind(err) != "wrong-code" || err.Error() != "that is not the code" {
		t.Errorf("a refusal = %v (kind %q), want the arcade's words and kind", err, Kind(err))
	}
}

func TestWhatIsNotTheArcadesAnswerIsNoAnswer(t *testing.T) {
	for name, a := range map[string]struct {
		status int
		body   string
	}{
		"the edge's page in place of a 503": {http.StatusGatewayTimeout, "<!DOCTYPE html><p>Error code: 503</p>"},
		"a refusal with no kind":            {http.StatusBadRequest, `{"error":"no"}`},
		"a redirect":                        {http.StatusFound, ""},
		"a session that is no token":        {http.StatusOK, `{"token":"x","handle":"kyro"}`},
		"a session with a bad handle":       {http.StatusOK, `{"token":"` + token + `","handle":"Kyro!"}`},
		"an answer too big":                 {http.StatusOK, `{"token":"` + strings.Repeat("a", maxAnswer) + `"}`},
	} {
		c, _ := answering(t, a.status, a.body)
		if _, err := c.Code(t.Context(), "a@b.co", "123456"); !errors.Is(err, ErrNotAnswering) {
			t.Errorf("%s: %v, want ErrNotAnswering", name, err)
		}
	}
}

func TestARedirectIsNotFollowed(t *testing.T) {
	var followed bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed = true }))
	t.Cleanup(elsewhere.Close)
	srv := httptest.NewServer(http.RedirectHandler(elsewhere.URL+"/v2/whoami", http.StatusTemporaryRedirect))
	t.Cleanup(srv.Close)
	c := Client{Relay: srv.URL}
	if _, err := c.Whoami(t.Context(), token); !errors.Is(err, ErrNotAnswering) || followed {
		t.Errorf("a redirect = %v, followed %v; want no answer, and the token kept here", err, followed)
	}
}

func TestACallIsSentAsTheArcadeReadsIt(t *testing.T) {
	c, got := answering(t, http.StatusOK, `{"handle":"kyro"}`)
	if h, err := c.Whoami(t.Context(), token); err != nil || h != "kyro" {
		t.Fatalf("Whoami = %q %v", h, err)
	}
	r := (*got)[0]
	if r.Method != "GET" || r.URL.Path != "/v2/whoami" || r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("User-Agent") != "tty1/test" || r.Header.Get("Origin") != "" {
		t.Errorf("sent %s %s with %v", r.Method, r.URL.Path, r.Header)
	}
}

func TestAnArcadeThatIsNotThereIsSaidSo(t *testing.T) {
	c, _ := answering(t, http.StatusOK, "")
	srv := httptest.NewServer(nil)
	c.Relay = srv.URL
	srv.Close()
	if err := c.Login(t.Context(), "a@b.co"); !errors.Is(err, ErrUnreachable) {
		t.Errorf("an arcade that is not there = %v, want ErrUnreachable", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := c.Login(ctx, "a@b.co"); !errors.Is(err, context.Canceled) {
		t.Errorf("a call stopped by Ctrl-C = %v, want context.Canceled", err)
	}
}

func TestASessionIsKeptForItsOwnerAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tty1", "session.json")
	if _, ok, err := Load(path); ok || err != nil {
		t.Fatalf("Load with no file = %v %v, want no one signed in", ok, err)
	}
	s := Session{Relay: "https://relay.usr.games", Handle: "kyro", Token: token}
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the session file's mode = %v %v, want 0600", info.Mode().Perm(), err)
	}
	if got, ok, err := Load(path); !ok || err != nil || got != s {
		t.Errorf("Load = %+v %v %v, want %+v", got, ok, err, s)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".session-*")); len(left) != 0 {
		t.Errorf("Save left %v beside the session", left)
	}

	// Refused, with the session it holds handed back for tty1 logout alone.
	os.Chmod(path, 0o644)
	got, ok, err := Load(path)
	var notPrivate *NotPrivate
	if ok || got != (Session{}) || !errors.As(err, &notPrivate) || notPrivate.Session != s || !strings.Contains(err.Error(), "read by others") || !strings.HasSuffix(err.Error(), "tty1 logout ends the session it holds and removes it") {
		t.Errorf("Load of a session others can read = %+v %v %v, want it refused, the session with the refusal alone", got, ok, err)
	}
	// One that is no session tty1 wrote hands nothing back.
	os.WriteFile(path, []byte(`{"relay":"https://relay.usr.games","handle":"kyro","token":"a\r\nb"}`), 0o644)
	if _, _, err := Load(path); errors.As(err, &notPrivate) || err == nil || !strings.HasSuffix(err.Error(), "can be read by others on this machine, so tty1 will not use it; remove it and sign in again") {
		t.Errorf("Load of a misshapen session others can read = %v, want it refused, with nothing for logout", err)
	}
	Save(path, s)

	// A pipe left where the session goes is refused at once, not waited on: Ctrl-C could not
	// end the wait, as tty1 catches it.
	pipe := filepath.Join(filepath.Dir(path), "pipe.json")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := make(chan error, 1)
	go func() { _, _, err := Load(pipe); loaded <- err }()
	select {
	case err := <-loaded:
		if err == nil || !strings.Contains(err.Error(), "not a plain file") {
			t.Errorf("Load of a pipe = %v, want it refused", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Load of a pipe waited on it")
	}

	link := filepath.Join(filepath.Dir(path), "link.json")
	os.Symlink(path, link)
	if _, _, err := Load(link); err == nil {
		t.Error("Load through a link: wanted it refused")
	}

	for name, body := range map[string]string{
		"not JSON":            "token=" + token,
		"another relay shape": `{"relay":"http://10.0.0.2","handle":"kyro","token":"` + token + `"}`,
		"a bad handle":        `{"relay":"https://relay.usr.games","handle":"../x","token":"` + token + `"}`,
		"a bad token":         `{"relay":"https://relay.usr.games","handle":"kyro","token":"a\r\nb"}`,
	} {
		os.WriteFile(path, []byte(body), 0o600)
		if _, _, err := Load(path); err == nil {
			t.Errorf("Load of %s: wanted it refused", name)
		}
	}

	if err := Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := Remove(path); err != nil {
		t.Errorf("Remove with nothing there = %v, want nothing to do", err)
	}
}

func TestATokenForPlayingIsHeldToItsShape(t *testing.T) {
	good := "p1." + strings.Repeat("a", 54) + "." + strings.Repeat("b", 43)
	c, got := answering(t, http.StatusOK, `{"token":"`+good+`","handle":"kyro"}`)
	if p, err := c.Play(t.Context(), token); err != nil || p.Token != good || p.Handle != "kyro" {
		t.Errorf("Play = %+v %v", p, err)
	}
	if r := (*got)[0]; r.Method != "POST" || r.URL.Path != "/v2/play" || r.Header.Get("Authorization") != "Bearer "+token {
		t.Errorf("sent %s %s with %v", r.Method, r.URL.Path, r.Header)
	}
	for _, body := range []string{`{"token":"` + token + `","handle":"kyro"}`, `{"token":"p1.x.y","handle":"kyro"}`, `{"token":"` + good + `","handle":"Kyro!"}`} {
		c, _ := answering(t, http.StatusOK, body)
		if _, err := c.Play(t.Context(), token); !errors.Is(err, ErrNotAnswering) {
			t.Errorf("Play answered %s = %v, want ErrNotAnswering", body, err)
		}
	}
}

func TestABoardIsHeldToItsShape(t *testing.T) {
	c, got := answering(t, http.StatusOK, `{"day":"2026-11-30","board":[{"rank":1,"handle":"ana","score":9}],"you":{"rank":14,"handle":"kyro","score":25}}`)
	b, err := c.Scores(t.Context(), token, "breakshot")
	if err != nil || b.Day != "2026-11-30" || len(b.Board) != 1 || b.Board[0] != (Placing{1, "ana", 9, ""}) || b.You == nil || *b.You != (Placing{14, "kyro", 25, ""}) {
		t.Errorf("Scores = %+v %v", b, err)
	}
	if r := (*got)[0]; r.Method != "GET" || r.URL.Path != "/v2/scores/breakshot" || r.Header.Get("Authorization") != "Bearer "+token {
		t.Errorf("sent %s %s with %v", r.Method, r.URL.Path, r.Header)
	}
	for _, body := range []string{
		`{"day":"today","board":[]}`,
		`{"day":"2026-11-30","board":[{"rank":1,"handle":"Ana!","score":9}]}`,
		`{"day":"2026-11-30","board":[{"rank":0,"handle":"ana","score":9}]}`,
		`{"day":"2026-11-30","board":[{"rank":1,"handle":"ana","score":0}]}`,
		`{"day":"2026-11-30","board":[],"you":{"rank":1,"handle":"kyro\u001b","score":9}}`,
	} {
		c, _ := answering(t, http.StatusOK, body)
		if _, err := c.Scores(t.Context(), token, "breakshot"); !errors.Is(err, ErrNotAnswering) {
			t.Errorf("Scores answered %s = %v, want ErrNotAnswering", body, err)
		}
	}
}

func TestTicketsAreHeldToTheirShape(t *testing.T) {
	c, _ := answering(t, http.StatusOK, `{"handle":"kyro","since":"2026-11-29","games":[],"plan":"","tickets":17}`)
	if p, err := c.ProfileOf(t.Context(), token, "kyro"); err != nil || p.Tickets == nil || *p.Tickets != 17 {
		t.Errorf("ProfileOf with tickets = %+v %v", p, err)
	}
	c, _ = answering(t, http.StatusOK, `{"handle":"kyro","since":"2026-11-29","games":[],"plan":"","tickets":-1}`)
	if _, err := c.ProfileOf(t.Context(), token, "kyro"); !errors.Is(err, ErrNotAnswering) {
		t.Errorf("ProfileOf with tickets below none = %v, want ErrNotAnswering", err)
	}
}

// A game's wins are 0 to its matches. An arcade from before it counted wins sends none, and a
// count of another type reads as none sent, as a mark of another type does.
func TestWinsAreHeldToTheirShape(t *testing.T) {
	profile := func(games string) string {
		return `{"handle":"ana","since":"2026-11-29","games":[` + games + `],"plan":"rack them"}`
	}
	for games, want := range map[string]Count{
		`{"game":"breakshot","matches":12,"won":7}`:       {7, true},
		`{"game":"breakshot","matches":12,"won":12}`:      {12, true},
		`{"game":"breakshot","matches":12,"won":0}`:       {0, true},
		`{"game":"breakshot","matches":12}`:               {},
		`{"game":"breakshot","matches":12,"won":null}`:    {},
		`{"game":"breakshot","matches":12,"won":"7"}`:     {},
		`{"game":"breakshot","matches":12,"won":7.5}`:     {},
		`{"game":"breakshot","matches":12,"won":true}`:    {},
		`{"game":"breakshot","matches":12,"won":[7]}`:     {},
		`{"game":"breakshot","matches":12,"won":{"n":7}}`: {},
	} {
		c, _ := answering(t, http.StatusOK, profile(games))
		if p, err := c.ProfileOf(t.Context(), token, "ana"); err != nil || len(p.Games) != 1 || p.Games[0].Matches != 12 || p.Games[0].Won != want || p.Plan != "rack them" {
			t.Errorf("ProfileOf with the games %s = %+v %v, want the won %+v and the rest", games, p, err, want)
		}
	}
	for _, games := range []string{
		`{"game":"breakshot","matches":12,"won":-1}`,
		`{"game":"breakshot","matches":12,"won":13}`,
		`{"game":"rustwake","matches":2,"won":1},{"game":"breakshot","matches":0,"won":1}`,
	} {
		c, _ := answering(t, http.StatusOK, profile(games))
		if _, err := c.ProfileOf(t.Context(), token, "ana"); !errors.Is(err, ErrNotAnswering) {
			t.Errorf("ProfileOf with the games %s = %v, want ErrNotAnswering", games, err)
		}
	}
}

func TestAMarkIsOneSymbolTty1Prints(t *testing.T) {
	for _, m := range []string{"•", "♠", "♣", "♥", "♦", "♪", "★", "☼", "☺", "□"} {
		if Mark(m) != m {
			t.Errorf("Mark(%q) = %q, want it printed", m, Mark(m))
		}
	}
	// Not two, not a picture two cells wide, not what a terminal acts on or turns text around
	// with, not a letter, and not a symbol outside the list.
	for _, m := range []string{"", "♠♠", "♠ ", "🎱", "\x1b", "\x1b[2J", "\u202e", "\u200b", "a", "A", "1", " ", "-", "→", "✓", "\xe2\x99"} {
		if Mark(m) != "" {
			t.Errorf("Mark(%q) = %q, want none", m, Mark(m))
		}
	}
	// Nor a part of one: every byte of every mark, alone, is in the list of them and is no mark.
	for _, m := range []string{"•", "♠", "☼", "□", "☆"} {
		for i := range len(m) {
			if part := m[i : i+1]; Mark(part) != "" {
				t.Errorf("Mark(%q), one byte of %s = %q, want none", part, m, Mark(part))
			}
		}
	}
	if Mark("\ufffd") != "" {
		t.Error("the mark Go reads a broken byte as is no mark")
	}
}

func TestThePrizeCounterIsHeldToItsShapes(t *testing.T) {
	c, got := answering(t, http.StatusOK, `{"tickets":412,"prizes":[
		{"kind":"mark","name":"dot","price":20,"shows":"•","yours":true},
		{"kind":"mark","name":"odd","price":20,"shows":"\u001b[31m"},
		{"kind":"title","name":"night-owl","price":300,"shows":"night owl"},
		{"kind":"felt","name":"blue","price":400,"game":"breakshot"},
		{"kind":"Felt","name":"blue","price":400},
		{"kind":"felt","name":"Blue","price":400},
		{"kind":"felt","name":"a/b","price":400},
		{"kind":"felt","name":"gift","price":0},
		{"kind":"felt","name":"owed","price":-5},
		{"kind":"felt","name":"far","price":400,"game":"../x"},
		{"kind":"","name":"","price":1}],
		"defaults":{"mark":"none","felt":"green","Bad":"x","cue":"A B"},
		"uses":{"mark":"dot","felt":"green","felt/x":"y","title":"\u001b"}}`)
	counter, err := c.Counter(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}
	want := []Prize{{"mark", "dot", 20, "•", "", true}, {"mark", "odd", 20, "", "", false}, {"title", "night-owl", 300, "", "", false}, {"felt", "blue", 400, "", "breakshot", false}}
	if counter.Tickets != 412 || !slices.Equal(counter.Prizes, want) {
		t.Errorf("Counter = %d tickets and %+v, want 412 and %+v: what tty1 cannot name left out, and only a mark it prints shown", counter.Tickets, counter.Prizes, want)
	}
	if fmt.Sprint(counter.Defaults) != "map[felt:green mark:none]" || fmt.Sprint(counter.Uses) != "map[felt:green mark:dot]" {
		t.Errorf("Counter's defaults = %v and uses = %v, want only pairs of a kind and a name", counter.Defaults, counter.Uses)
	}
	if r := (*got)[0]; r.Method != "GET" || r.URL.Path != "/v2/prizes" || r.Header.Get("Authorization") != "Bearer "+token {
		t.Errorf("sent %s %s with %v", r.Method, r.URL.Path, r.Header)
	}
	for _, body := range []string{`{"tickets":-1,"prizes":[]}`, `{"tickets":"many"}`, `[]`} {
		c, _ := answering(t, http.StatusOK, body)
		if _, err := c.Counter(t.Context(), token); !errors.Is(err, ErrNotAnswering) {
			t.Errorf("Counter answered %s = %v, want ErrNotAnswering", body, err)
		}
	}
}

func TestRedeemSendsThePriceShownAndUseOnlyAKindAndAName(t *testing.T) {
	c, got := answering(t, http.StatusCreated, `{"tickets":12}`)
	if left, err := c.Redeem(t.Context(), token, "felt", "blue", 400); err != nil || left != 12 {
		t.Errorf("Redeem = %d %v, want 12 left", left, err)
	}
	if r := (*got)[0]; r.Method != "POST" || r.URL.Path != "/v2/prizes/felt/blue" || r.Header.Get("Authorization") != "Bearer "+token {
		t.Errorf("sent %s %s with %v", r.Method, r.URL.Path, r.Header)
	}
	for _, body := range []string{`{}`, `{"tickets":-1}`, `{"tickets":"12"}`} {
		c, _ := answering(t, http.StatusCreated, body)
		if _, err := c.Redeem(t.Context(), token, "felt", "blue", 400); !errors.Is(err, ErrNotAnswering) {
			t.Errorf("Redeem answered %s = %v, want ErrNotAnswering", body, err)
		}
	}
	// The arcade's refusal of a price that is not the prize's is its kind, as any refusal is.
	c, _ = answering(t, http.StatusConflict, `{"error":"that prize costs a different number of tickets now","kind":"price"}`)
	if _, err := c.Redeem(t.Context(), token, "felt", "blue", 400); Kind(err) != "price" {
		t.Errorf("Redeem refused for its price = %v, want the kind price", err)
	}

	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sent = append(sent, r.Method+" "+r.URL.Path+" "+string(body))
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	c = Client{Relay: srv.URL}
	// The price the player was shown goes with the redeem, for the arcade to hold it to.
	if c.Redeem(t.Context(), token, "felt", "blue", 400); len(sent) != 1 || sent[0] != `POST /v2/prizes/felt/blue {"price":400}` {
		t.Errorf("Redeem sent %q, want the price it was given", sent)
	}
	sent = nil
	if err := c.Use(t.Context(), token, "title", "night-owl"); err != nil || len(sent) != 1 || sent[0] != `PUT /v2/uses/title {"name":"night-owl"}` {
		t.Errorf("Use = %v, and sent %q", err, sent)
	}
	// Nothing but a kind and a name of their shapes goes into a call's address.
	sent = nil
	for _, p := range [][2]string{{"felt", "../../account"}, {"felt", "a/b"}, {"../v2", "x"}, {"felt", ""}, {"", "blue"}, {"felt", "Blue"}, {"felt", "blue?x=1"}, {"felt", "a b"}, {"felt", "%2e%2e"}} {
		if _, err := c.Redeem(t.Context(), token, p[0], p[1], 400); Kind(err) != "no-prize" {
			t.Errorf("Redeem(%q, %q) = %v, want it refused as no prize", p[0], p[1], err)
		}
		if err := c.Use(t.Context(), token, p[0], p[1]); Kind(err) != "no-prize" {
			t.Errorf("Use(%q, %q) = %v, want it refused as no prize", p[0], p[1], err)
		}
	}
	if len(sent) != 0 {
		t.Errorf("calls were sent for prizes tty1 cannot name: %q", sent)
	}
}

func TestMarksTitlesAndUsesAreHeldToTheirShapes(t *testing.T) {
	good := "p1." + strings.Repeat("a", 54) + "." + strings.Repeat("b", 43)
	c, _ := answering(t, http.StatusOK, `{"token":"`+good+`","handle":"kyro","uses":{"felt":"blue","cue":"maple","Bad Kind":"x","hat":"A,B=C"}}`)
	if p, err := c.Play(t.Context(), token); err != nil || fmt.Sprint(p.Uses) != "map[cue:maple felt:blue]" {
		t.Errorf("Play's uses = %v %v, want only pairs of a kind and a name", p.Uses, err)
	}
	c, _ = answering(t, http.StatusOK, `{"token":"`+good+`","handle":"kyro"}`)
	if p, err := c.Play(t.Context(), token); err != nil || len(p.Uses) != 0 {
		t.Errorf("Play with no uses = %v %v, want none and no error: an arcade from before prizes", p.Uses, err)
	}

	for _, c := range []struct{ mark, title, wantMark, wantTitle string }{
		{"♠", "night owl", "♠", "night owl"},
		{"🎱", "Night Owl", "", ""},
		{`\u001b[2J`, `night\u001b[2J`, "", ""},
		{"", "", "", ""},
		{"★", "a title that runs on far longer than any title does", "★", ""},
		{"♠", " owl", "♠", ""},
	} {
		client, _ := answering(t, http.StatusOK, `{"handle":"ana","mark":"`+c.mark+`","title":"`+c.title+`","since":"2026-11-29","games":[],"plan":""}`)
		if p, err := client.ProfileOf(t.Context(), token, "ana"); err != nil || string(p.Mark) != c.wantMark || string(p.Title) != c.wantTitle {
			t.Errorf("ProfileOf with the mark %q and the title %q = %q, %q, %v; want %q, %q", c.mark, c.title, p.Mark, p.Title, err, c.wantMark, c.wantTitle)
		}
	}

	c, _ = answering(t, http.StatusOK, `{"players":[{"handle":"ana","mark":"♠","game":"breakshot","where":"lobby"},{"handle":"bob","mark":"🎱","game":"breakshot","where":"playing"}]}`)
	if who, err := c.Who(t.Context(), token); err != nil || len(who) != 2 || who[0].Mark != "♠" || who[1].Mark != "" {
		t.Errorf("Who = %+v %v, want the spade, and no mark for one tty1 does not print", who, err)
	}
	c, _ = answering(t, http.StatusOK, `{"day":"2026-11-30","board":[{"rank":1,"handle":"ana","score":9,"mark":"♠"},{"rank":2,"handle":"kyro","score":10,"mark":"🎱"}],"you":{"rank":2,"handle":"kyro","score":10,"mark":"🎱"}}`)
	if b, err := c.Scores(t.Context(), token, "breakshot"); err != nil || b.Board[0].Mark != "♠" || b.Board[1].Mark != "" || b.You.Mark != "" || b.Board[1] != *b.You {
		t.Errorf("Scores = %+v %v, want the spade, no mark tty1 does not print, and your row still yours", b, err)
	}
}

// One value of another type than tty1 reads is left out like anything else tty1 does not know,
// and what it was sent with still reads: a prize priced in words, a use that is a number, a mark
// or a title that is no string. What makes an answer no answer still does.
func TestAValueOfAnotherTypeIsLeftOutAndTheRestStillReads(t *testing.T) {
	c, _ := answering(t, http.StatusOK, `{"tickets":412,"prizes":[
		{"kind":"mark","name":"dot","price":20,"shows":"•"},
		{"kind":"hat","name":"top","price":"free"},
		{"kind":"hat","name":"bowler","price":1.5},
		{"kind":"hat","name":"cap","price":{"tickets":5}},
		{"kind":"hat","name":"fez","price":5,"game":7},
		{"kind":"hat","name":"tam","price":5,"yours":"yes"},
		{"kind":7,"name":"x","price":5},
		"a prize", null, 7, [],
		{"kind":"mark","name":"spade","price":40,"shows":7},
		{"kind":"felt","name":"blue","price":400,"game":"breakshot","yours":true}],
		"defaults":{"mark":"none","felt":"green","cue":7,"hat":null},
		"uses":{"mark":"dot","felt":["blue"],"cue":{"name":"maple"},"title":true}}`)
	counter, err := c.Counter(t.Context(), token)
	want := []Prize{{"mark", "dot", 20, "•", "", false}, {"mark", "spade", 40, "", "", false}, {"felt", "blue", 400, "", "breakshot", true}}
	if err != nil || counter.Tickets != 412 || !slices.Equal(counter.Prizes, want) {
		t.Errorf("Counter = %+v %v, want %+v: each prize that does not read left out, and a mark's symbol that is no string", counter, err, want)
	}
	if fmt.Sprint(counter.Defaults) != "map[felt:green mark:none]" || fmt.Sprint(counter.Uses) != "map[mark:dot]" {
		t.Errorf("Counter's defaults = %v and uses = %v, want only those that are names", counter.Defaults, counter.Uses)
	}

	good := "p1." + strings.Repeat("a", 54) + "." + strings.Repeat("b", 43)
	for uses, want := range map[string]string{
		`{"felt":"blue","cue":"maple","trail":3,"hat":null,"cap":["a"],"title":{"name":"x"}}`: "map[cue:maple felt:blue]",
		`"felt=blue"`:  "map[]",
		`["felt"]`:     "map[]",
		`7`:            "map[]",
		`null`:         "map[]",
		`{"felt":"x"}`: "map[felt:x]",
	} {
		c, _ := answering(t, http.StatusOK, `{"token":"`+good+`","handle":"kyro","uses":`+uses+`}`)
		if p, err := c.Play(t.Context(), token); err != nil || p.Token != good || fmt.Sprint(p.Uses) != want {
			t.Errorf("Play with the uses %s = %v %v, want the token and %s", uses, p.Uses, err, want)
		}
	}

	for _, odd := range []string{`7`, `true`, `null`, `1.5`, `["♠"]`, `{"mark":"♠"}`} {
		c, _ := answering(t, http.StatusOK, `{"players":[{"handle":"ana","mark":`+odd+`,"game":"breakshot","where":"lobby"},{"handle":"bob","mark":"♠","game":"breakshot","where":"playing"}]}`)
		if who, err := c.Who(t.Context(), token); err != nil || len(who) != 2 || who[0] != (Present{"ana", "", "breakshot", "lobby"}) || who[1].Mark != "♠" {
			t.Errorf("Who with the mark %s = %+v %v, want ana with no mark and bob with the spade", odd, who, err)
		}
		c, _ = answering(t, http.StatusOK, `{"day":"2026-11-30","board":[{"rank":1,"handle":"ana","score":9,"mark":"♠"},{"rank":2,"handle":"kyro","score":10,"mark":`+odd+`}],"you":{"rank":2,"handle":"kyro","score":10,"mark":`+odd+`}}`)
		if b, err := c.Scores(t.Context(), token, "breakshot"); err != nil || len(b.Board) != 2 || b.Board[0].Mark != "♠" || b.Board[1] != (Placing{2, "kyro", 10, ""}) || b.You == nil || *b.You != b.Board[1] {
			t.Errorf("Scores with the mark %s = %+v %v, want the board, kyro with no mark, and your row still yours", odd, b, err)
		}
		c, _ = answering(t, http.StatusOK, `{"handle":"ana","mark":`+odd+`,"title":`+odd+`,"since":"2026-11-29","games":[{"game":"breakshot","matches":2}],"plan":"rack them","tickets":17}`)
		if p, err := c.ProfileOf(t.Context(), token, "ana"); err != nil || p.Mark != "" || p.Title != "" || p.Handle != "ana" || len(p.Games) != 1 || p.Plan != "rack them" || p.Tickets == nil || *p.Tickets != 17 {
			t.Errorf("ProfileOf with the mark and the title %s = %+v %v, want the profile with neither", odd, p, err)
		}
	}

	// A handle, a rank or a count of another type is still no answer.
	for call, body := range map[string]string{
		"who":     `{"players":[{"handle":7,"game":"breakshot","where":"lobby"}]}`,
		"scores":  `{"day":"2026-11-30","board":[{"rank":"first","handle":"ana","score":9}]}`,
		"profile": `{"handle":"ana","since":"2026-11-29","games":[],"plan":"","tickets":"many"}`,
		"prizes":  `{"tickets":"many","prizes":[]}`,
		"play":    `{"token":7,"handle":"kyro"}`,
	} {
		c, _ := answering(t, http.StatusOK, body)
		var err error
		switch call {
		case "who":
			_, err = c.Who(t.Context(), token)
		case "scores":
			_, err = c.Scores(t.Context(), token, "breakshot")
		case "profile":
			_, err = c.ProfileOf(t.Context(), token, "ana")
		case "prizes":
			_, err = c.Counter(t.Context(), token)
		case "play":
			_, err = c.Play(t.Context(), token)
		}
		if !errors.Is(err, ErrNotAnswering) {
			t.Errorf("%s answered %s = %v, want ErrNotAnswering", call, body, err)
		}
	}
}

// A card's days are days, or it is no answer. What tty1 cannot read of the rest is left out and
// never an error: a box that does not read, or whose game or stamp it cannot name, a pays that is
// no whole number, an off that is no true or false.
func TestACardIsHeldToItsShape(t *testing.T) {
	c, got := answering(t, http.StatusOK, `{"week":"2026-12-07","until":"2026-12-13","pays":5,"off":true,"boxes":[
		{"game":"round","stamp":"played","punched":true},
		{"game":"Round!","stamp":"played"},
		{"game":"round","stamp":"par\u001b"},
		{"game":"round","stamp":7},
		{"game":"putt","stamp":"par","punched":"yes"},
		"a box", null, 7, [],
		{"game":"putt","stamp":"played"}]}`)
	card, err := c.Card(t.Context(), token)
	want := []Box{{"round", "played", true}, {"putt", "played", false}}
	if err != nil || card.Week.Format(time.DateOnly) != "2026-12-07" || card.Until.Format(time.DateOnly) != "2026-12-13" || card.Pays != (Count{5, true}) || !card.Off || !slices.Equal(card.Boxes, want) {
		t.Errorf("Card = %+v %v, want the week, 5 a box, off, and the boxes %+v", card, err, want)
	}
	if r := (*got)[0]; r.Method != "GET" || r.URL.Path != "/v2/card" || r.Header.Get("Authorization") != "Bearer "+token {
		t.Errorf("sent %s %s with %v", r.Method, r.URL.Path, r.Header)
	}
	for _, odd := range []string{`"pays":"five","off":"true"`, `"pays":1.5,"off":1`, `"pays":null,"off":null`, `"off":false`} {
		c, _ := answering(t, http.StatusOK, `{"week":"2026-12-07","until":"2026-12-13",`+odd+`,"boxes":[]}`)
		if card, err := c.Card(t.Context(), token); err != nil || card.Pays.Sent || card.Off || card.Boxes != nil {
			t.Errorf("Card with %s = %+v %v, want no pays, on, and no boxes", odd, card, err)
		}
	}
	for _, body := range []string{
		`{"week":"today","until":"2026-12-13","boxes":[]}`,
		`{"week":"2026-12-07","until":"2026-13-01","boxes":[]}`,
		`{"week":"2026-12-7","until":"2026-12-13","boxes":[]}`,
		`{"until":"2026-12-13","boxes":[]}`,
		`{"week":"2026-12-07","until":"2026-12-13","boxes":{}}`,
		`[]`,
	} {
		c, _ := answering(t, http.StatusOK, body)
		if _, err := c.Card(t.Context(), token); !errors.Is(err, ErrNotAnswering) {
			t.Errorf("Card answered %s = %v, want ErrNotAnswering", body, err)
		}
	}
}

func TestTheCardsSwitchSendsTheChoice(t *testing.T) {
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sent = append(sent, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(body))
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	c := Client{Relay: srv.URL}
	for _, off := range []bool{true, false} {
		if err := c.SetCardOff(t.Context(), token, off); err != nil {
			t.Errorf("SetCardOff(%v) = %v", off, err)
		}
	}
	if want := []string{"PUT /v2/card Bearer " + token + ` {"off":true}`, "PUT /v2/card Bearer " + token + ` {"off":false}`}; !slices.Equal(sent, want) {
		t.Errorf("sent %q, want %q", sent, want)
	}
}

// A 404 that is no refusal of the arcade's is a call an arcade from before it does not have: a
// caller may ask, and to one that does not it is no answer, in the same words. A refusal of the
// arcade's own stays its kind, and another page is no answer alone.
func TestACallTheArcadeDoesNotHaveIsToldApart(t *testing.T) {
	c, _ := answering(t, http.StatusNotFound, "404 page not found\n")
	_, err := c.Card(t.Context(), token)
	if !errors.Is(err, ErrNoCall) || !errors.Is(err, ErrNotAnswering) || err.Error() != ErrNotAnswering.Error() {
		t.Errorf("a call the arcade does not have = %v, want ErrNoCall, which is ErrNotAnswering in its words", err)
	}
	c, _ = answering(t, http.StatusNotFound, `{"error":"no player has that handle","kind":"no-player"}`)
	if _, err := c.Card(t.Context(), token); Kind(err) != "no-player" || errors.Is(err, ErrNoCall) {
		t.Errorf("a refusal of 404 = %v, want its kind", err)
	}
	c, _ = answering(t, http.StatusGatewayTimeout, "<!DOCTYPE html><p>Error code: 503</p>")
	if _, err := c.Card(t.Context(), token); !errors.Is(err, ErrNotAnswering) || errors.Is(err, ErrNoCall) {
		t.Errorf("the edge's page = %v, want ErrNotAnswering alone", err)
	}
}
