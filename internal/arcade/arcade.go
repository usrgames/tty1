// Package arcade is tty1's side of the arcade's sign-in: the calls of its protocol, v2, and the
// file a session is kept in. Nothing the arcade answers is taken as it comes: a refusal is its
// kind and its words, a handle is held to the arcade's shape, and a token or a ticket to the
// letters such a secret is made of, before any of it is shown, kept or sent on.
package arcade

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"time"
	"unicode/utf8"
)

// Relay is where tty1 signs in, unless it is told otherwise.
const Relay = "https://relay.usr.games"

// Why a call came to nothing, short of the arcade refusing it.
var (
	ErrUnreachable  = errors.New("the arcade could not be reached")
	ErrNotAnswering = errors.New("the arcade's sign-in is not answering; try again later")
)

// What a call may take and what an answer may weigh: sign-in's answers are a few dozen bytes.
const (
	callTime  = 30 * time.Second
	maxAnswer = 64 << 10
)

// Error is the arcade refusing a call: Kind is what went wrong, which tty1 acts on and which the
// arcade keeps as it is, and Words is what to show a player, which may change.
type Error struct {
	Kind  string
	Words string
}

func (e *Error) Error() string { return e.Words }

// Kind returns the kind of the arcade's refusal in err, or "" if err is no refusal.
func Kind(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return ""
}

// Signed is what a right code gives: a session, or for an email with no account a ticket to pick
// a handle with.
type Signed struct {
	Token  string `json:"token"`
	Handle string `json:"handle"`
	Ticket string `json:"ticket"`
}

var (
	handleShape = regexp.MustCompile(`^[a-z0-9]{3,16}$`)
	// A token and a ticket are 32 random bytes in unpadded base64url: 43 letters.
	secretShape = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	// A token for playing is its version, 40 bytes and a MAC of 32, in unpadded base64url.
	playShape = regexp.MustCompile(`^p1\.[A-Za-z0-9_-]{54}\.[A-Za-z0-9_-]{43}$`)
)

// Play is a token for playing: what a game is handed in place of the session's token, which
// opens the arcade's lobby as the player and does nothing else.
type Play struct {
	Token  string `json:"token"`
	Handle string `json:"handle"`
}

// Play asks for a token for playing, for the session of token.
func (c Client) Play(ctx context.Context, token string) (Play, error) {
	var p Play
	if err := c.call(ctx, http.MethodPost, "/v2/play", token, nil, &p); err != nil {
		return Play{}, err
	}
	if !playShape.MatchString(p.Token) || !Handle(p.Handle) {
		return Play{}, ErrNotAnswering
	}
	return p, nil
}

// Handle reports whether h has the shape the arcade gives a handle. The arcade also keeps a few
// names for itself, and says so when one is asked for.
func Handle(h string) bool { return handleShape.MatchString(h) }

// Client calls the arcade's sign-in at one relay.
type Client struct {
	Relay string       // such as https://relay.usr.games
	Agent string       // how tty1 names itself, such as tty1/v0.4.0
	HTTP  *http.Client // nil means one that follows no redirect
}

// Check says whether a relay's address is one tty1 signs in at: https, or http to this machine
// alone, for trying it out, and nothing after the host.
func Check(relay string) error {
	u, err := url.Parse(relay)
	if err != nil || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%q is not the address of a relay, such as %s", relay, Relay)
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" {
		host := u.Hostname()
		if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
			return nil
		}
	}
	return fmt.Errorf("tty1 signs in over https only, or over http to this machine: not at %s", relay)
}

// Login asks the arcade to mail a code to an email.
func (c Client) Login(ctx context.Context, email string) error {
	return c.call(ctx, http.MethodPost, "/v2/login", "", map[string]string{"email": email}, nil)
}

// Code gives a code back, for a session or a ticket.
func (c Client) Code(ctx context.Context, email, code string) (Signed, error) {
	var s Signed
	if err := c.call(ctx, http.MethodPost, "/v2/login/code", "", map[string]string{"email": email, "code": code}, &s); err != nil {
		return Signed{}, err
	}
	if s.Ticket != "" && s.Token == "" && secretShape.MatchString(s.Ticket) {
		return Signed{Ticket: s.Ticket}, nil
	}
	return session(s)
}

// Create makes the account of a ticket's email, under a handle, and gives its session.
func (c Client) Create(ctx context.Context, ticket, handle string) (Signed, error) {
	var s Signed
	if err := c.call(ctx, http.MethodPost, "/v2/account", "", map[string]string{"ticket": ticket, "handle": handle}, &s); err != nil {
		return Signed{}, err
	}
	return session(s)
}

// Whoami returns the handle of a session.
func (c Client) Whoami(ctx context.Context, token string) (string, error) {
	var a struct {
		Handle string `json:"handle"`
	}
	if err := c.call(ctx, http.MethodGet, "/v2/whoami", token, nil, &a); err != nil {
		return "", err
	}
	if !Handle(a.Handle) {
		return "", ErrNotAnswering
	}
	return a.Handle, nil
}

// Logout ends a session.
func (c Client) Logout(ctx context.Context, token string) error {
	return c.call(ctx, http.MethodPost, "/v2/logout", token, nil, nil)
}

// Delete deletes a session's account, and with it every session of it.
func (c Client) Delete(ctx context.Context, token string) error {
	return c.call(ctx, http.MethodDelete, "/v2/account", token, nil, nil)
}

// session holds an answer that is to be a session to the shape of one.
func session(s Signed) (Signed, error) {
	if !secretShape.MatchString(s.Token) || !Handle(s.Handle) {
		return Signed{}, ErrNotAnswering
	}
	return Signed{Token: s.Token, Handle: s.Handle}, nil
}

// call sends one call of the protocol and reads its answer into out, if there is one to read.
func (c Client) call(ctx context.Context, method, path, token string, in, out any) error {
	if err := Check(c.Relay); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, callTime)
	defer cancel()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.address(path), body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Agent != "" {
		req.Header.Set("User-Agent", c.Agent)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := c.HTTP
	if client == nil {
		// A redirect would carry a token, or an email, to wherever it pointed.
		client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil && ctx.Err() != context.DeadlineExceeded {
			return ctx.Err()
		}
		// Go's own error repeats the whole address; the part after it says what went wrong.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil || len(data) > maxAnswer {
		return ErrNotAnswering
	}
	if resp.StatusCode/100 != 2 {
		// A refusal of the arcade's own is JSON with a kind. Anything else, such as the page of
		// its own that DigitalOcean's edge shows in place of a 503, or a redirect, is no answer.
		var r struct {
			Error string `json:"error"`
			Kind  string `json:"kind"`
		}
		if json.Unmarshal(data, &r) != nil || r.Kind == "" || r.Error == "" {
			return ErrNotAnswering
		}
		return &Error{Kind: r.Kind, Words: r.Error}
	}
	if out != nil && json.Unmarshal(data, out) != nil {
		return ErrNotAnswering
	}
	return nil
}

func (c Client) address(path string) string {
	u, _ := url.Parse(c.Relay)
	u.Path = path
	return u.String()
}

// gameShape is a game's name, as usr.games names them.
var gameShape = regexp.MustCompile(`^[a-z][a-z0-9]{0,39}$`)

// Present is a player in the arcade now: their handle, the game, and whether in the lobby or
// playing.
type Present struct {
	Handle string `json:"handle"`
	Game   string `json:"game"`
	Where  string `json:"where"` // lobby or playing
}

// Who returns who is in the arcade now, for a session's player.
func (c Client) Who(ctx context.Context, token string) ([]Present, error) {
	var a struct {
		Players []Present `json:"players"`
	}
	if err := c.call(ctx, http.MethodGet, "/v2/who", token, nil, &a); err != nil {
		return nil, err
	}
	for _, p := range a.Players {
		if !Handle(p.Handle) || !gameShape.MatchString(p.Game) || p.Where != "lobby" && p.Where != "playing" {
			return nil, ErrNotAnswering
		}
	}
	return a.Players, nil
}

// Profile is a player's profile: the handle, since when, the games played, and the plan, and on
// the player's own profile alone their tickets.
type Profile struct {
	Handle string `json:"handle"`
	Since  string `json:"since"`
	Games  []struct {
		Game    string `json:"game"`
		Matches int    `json:"matches"`
	} `json:"games"`
	Plan    string `json:"plan"`
	Tickets *int   `json:"tickets"`
}

// dateShape is a day, as the arcade writes one.
var dateShape = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// ProfileOf returns the profile of the player of handle, for a session's player.
func (c Client) ProfileOf(ctx context.Context, token, handle string) (Profile, error) {
	var p Profile
	if err := c.call(ctx, http.MethodGet, "/v2/profile/"+url.PathEscape(handle), token, nil, &p); err != nil {
		return Profile{}, err
	}
	if !Handle(p.Handle) || !dateShape.MatchString(p.Since) || utf8.RuneCountInString(p.Plan) > 80 || p.Tickets != nil && *p.Tickets < 0 {
		return Profile{}, ErrNotAnswering
	}
	for _, g := range p.Games {
		if !gameShape.MatchString(g.Game) || g.Matches < 0 {
			return Profile{}, ErrNotAnswering
		}
	}
	return p, nil
}

// Placing is a player's place on a day's board.
type Placing struct {
	Rank   int    `json:"rank"`
	Handle string `json:"handle"`
	Score  int    `json:"score"`
}

// Board is a game's board of today: its day, the best places, and the asking player's own, if
// they have one.
type Board struct {
	Day   string    `json:"day"`
	Board []Placing `json:"board"`
	You   *Placing  `json:"you"`
}

// Scores returns today's board of a game, for a session's player.
func (c Client) Scores(ctx context.Context, token, game string) (Board, error) {
	var b Board
	if err := c.call(ctx, http.MethodGet, "/v2/scores/"+url.PathEscape(game), token, nil, &b); err != nil {
		return Board{}, err
	}
	placed := func(p Placing) bool { return Handle(p.Handle) && p.Rank >= 1 && p.Score >= 1 }
	if !dateShape.MatchString(b.Day) || b.You != nil && !placed(*b.You) {
		return Board{}, ErrNotAnswering
	}
	for _, p := range b.Board {
		if !placed(p) {
			return Board{}, ErrNotAnswering
		}
	}
	return b, nil
}

// SetPlan sets the plan of a session's player; an empty one clears it.
func (c Client) SetPlan(ctx context.Context, token, plan string) error {
	return c.call(ctx, http.MethodPut, "/v2/plan", token, map[string]string{"plan": plan}, nil)
}

// SetHidden hides a session's player from who, or shows them again.
func (c Client) SetHidden(ctx context.Context, token string, hidden bool) error {
	return c.call(ctx, http.MethodPut, "/v2/hidden", token, map[string]bool{"hidden": hidden}, nil)
}
