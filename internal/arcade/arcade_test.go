package arcade

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

	os.Chmod(path, 0o644)
	if _, _, err := Load(path); err == nil || !strings.Contains(err.Error(), "read by others") {
		t.Errorf("Load of a session others can read = %v, want it refused", err)
	}
	os.Chmod(path, 0o600)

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
	if err != nil || b.Day != "2026-11-30" || len(b.Board) != 1 || b.Board[0] != (Placing{1, "ana", 9}) || b.You == nil || *b.You != (Placing{14, "kyro", 25}) {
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
