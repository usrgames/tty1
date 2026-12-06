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
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Relay is where tty1 signs in, unless it is told otherwise.
const Relay = "https://relay.usr.games"

// Why a call came to nothing, short of the arcade refusing it.
var (
	ErrUnreachable  = errors.New("the arcade could not be reached")
	ErrNotAnswering = errors.New("the arcade's sign-in is not answering; try again later")
	// ErrNoCall is a 404 that is no refusal of the arcade's own: a call an arcade from before it
	// does not have. It reads as ErrNotAnswering, in its words too, to a caller that does not ask.
	ErrNoCall = fmt.Errorf("%w", ErrNotAnswering)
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

// Play is a token for playing: what a game is handed in place of the session's token. It opens
// the arcade's lobby, posts the player's runs and reads the day's board as the player, and does
// nothing else: it cannot spend tickets or change the account. Uses is the prize the player uses
// of each kind, a kind's default among them, for the game to draw.
type Play struct {
	Token  string `json:"token"`
	Handle string `json:"handle"`
	Uses   Pairs  `json:"uses"`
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
			if resp.StatusCode == http.StatusNotFound {
				return ErrNoCall
			}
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
	Mark   Symbol `json:"mark"` // the mark they use, if tty1 prints it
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

// Profile is a player's profile: the handle, the mark and the title they use, since when, the
// games played with the matches and the wins, and the plan, and on the player's own profile
// alone their tickets.
type Profile struct {
	Handle string `json:"handle"`
	Mark   Symbol `json:"mark"`
	Title  Words  `json:"title"`
	Since  string `json:"since"`
	Games  []struct {
		Game    string `json:"game"`
		Matches int    `json:"matches"`
		Won     Count  `json:"won"` // not sent by an arcade from before it counted wins
	} `json:"games"`
	Plan    string `json:"plan"`
	Tickets *int   `json:"tickets"`
}

// Count is a whole number an answer may leave out. One sent as null, or as another type than a
// whole number, reads as one not sent, as a mark of another type reads as none, and never as an
// error.
type Count struct {
	N    int
	Sent bool
}

func (c *Count) UnmarshalJSON(data []byte) error {
	var sent *int
	*c = Count{}
	if json.Unmarshal(data, &sent) == nil && sent != nil {
		*c = Count{N: *sent, Sent: true}
	}
	return nil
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
		if !gameShape.MatchString(g.Game) || g.Matches < 0 || g.Won.Sent && (g.Won.N < 0 || g.Won.N > g.Matches) {
			return Profile{}, ErrNotAnswering
		}
	}
	return p, nil
}

// Placing is a player's place on a day's board, and the mark they use, if tty1 prints it.
type Placing struct {
	Rank   int    `json:"rank"`
	Handle string `json:"handle"`
	Score  int    `json:"score"`
	Mark   Symbol `json:"mark"`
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

// Stamps are a player's stamps: which stamps each game has, and which of them are the player's.
type Stamps struct {
	has   map[string][]string
	yours map[string]map[string]bool
}

// Stamps returns the stamps of a session's player.
func (c Client) Stamps(ctx context.Context, token string) (Stamps, error) {
	var got struct {
		Has   map[string][]string `json:"has"`
		Yours []struct {
			Game  string `json:"game"`
			Stamp string `json:"stamp"`
		} `json:"yours"`
	}
	if err := c.call(ctx, http.MethodGet, "/v2/stamps", token, nil, &got); err != nil {
		return Stamps{}, err
	}
	s := Stamps{has: got.Has, yours: map[string]map[string]bool{}}
	for _, y := range got.Yours {
		if s.yours[y.Game] == nil {
			s.yours[y.Game] = map[string]bool{}
		}
		s.yours[y.Game][y.Stamp] = true
	}
	return s, nil
}

// Marks returns a game's stamps as marks, in the order played, par, ace: ● for each that is the
// player's and ○ for each not yet, of those the game has. A stamp tty1 does not know is left out,
// and nothing the arcade sent is printed but these two marks.
func (s Stamps) Marks(game string) string {
	marks := ""
	for _, stamp := range []string{"played", "par", "ace"} {
		switch {
		case !slices.Contains(s.has[game], stamp):
		case s.yours[game][stamp]:
			marks += "●"
		default:
			marks += "○"
		}
	}
	return marks
}

// Card is this week's card as its player sees it: its first and last days, what a box pays,
// whether the player turned it off, and its boxes in the arcade's order.
type Card struct {
	Week, Until time.Time
	Pays        Count // tickets a box pays; not sent, or of another type, reads as not sent
	Off         bool
	Boxes       []Box
}

// Box is a box of the card: a game, one of its stamps, and whether the player punched it.
type Box struct {
	Game    string `json:"game"`
	Stamp   string `json:"stamp"`
	Punched bool   `json:"punched"`
}

// stampShape is a stamp's name, as played or par.
var stampShape = regexp.MustCompile(`^[a-z]{1,16}$`)

// Card returns this week's card, for a session's player. A box that does not read, or whose game
// or stamp tty1 cannot name, is left out and never an error, so that the card can grow without a
// new tty1; so is an off that is no true or false, which reads as on.
func (c Client) Card(ctx context.Context, token string) (Card, error) {
	var got struct {
		Week  string            `json:"week"`
		Until string            `json:"until"`
		Pays  Count             `json:"pays"`
		Off   any               `json:"off"`
		Boxes []json.RawMessage `json:"boxes"`
	}
	if err := c.call(ctx, http.MethodGet, "/v2/card", token, nil, &got); err != nil {
		return Card{}, err
	}
	week, werr := time.Parse(time.DateOnly, got.Week)
	until, uerr := time.Parse(time.DateOnly, got.Until)
	if werr != nil || uerr != nil {
		return Card{}, ErrNotAnswering
	}
	off, _ := got.Off.(bool)
	card := Card{Week: week, Until: until, Pays: got.Pays, Off: off}
	for _, sent := range got.Boxes {
		var b Box
		if json.Unmarshal(sent, &b) != nil || !gameShape.MatchString(b.Game) || !stampShape.MatchString(b.Stamp) {
			continue
		}
		card.Boxes = append(card.Boxes, b)
	}
	return card, nil
}

// SetCardOff turns a session's player's card off, or on again.
func (c Client) SetCardOff(ctx context.Context, token string, off bool) error {
	return c.call(ctx, http.MethodPut, "/v2/card", token, map[string]bool{"off": off}, nil)
}

// SetPlan sets the plan of a session's player; an empty one clears it.
func (c Client) SetPlan(ctx context.Context, token, plan string) error {
	return c.call(ctx, http.MethodPut, "/v2/plan", token, map[string]string{"plan": plan}, nil)
}

// SetHidden hides a session's player from who, or shows them again.
func (c Client) SetHidden(ctx context.Context, token string, hidden bool) error {
	return c.call(ctx, http.MethodPut, "/v2/hidden", token, map[string]bool{"hidden": hidden}, nil)
}

// The prize counter: tickets are redeemed for prizes, and a player uses one of each kind, or the
// kind's default. What the arcade says of prizes is held to shapes as the rest is, but what tty1
// does not know is left out and never an error, so that the arcade's stock can grow without a new
// tty1: a prize or a use tty1 cannot name, a mark it does not print, a title that is not words,
// and any of them sent as another type than tty1 reads, a price in words or a mark as a number.

var (
	kindShape  = regexp.MustCompile(`^[a-z]{1,16}$`)
	prizeShape = regexp.MustCompile(`^[a-z][a-z-]{0,23}$`)
	wordsShape = regexp.MustCompile(`^[a-z][a-z ]{0,23}$`)
)

// marks are the symbols tty1 prints beside a handle: the old terminal set the arcade's marks are
// drawn from, each one cell wide. A mark outside it is printed as none, so that nothing else can
// be put beside a name, and a new mark from within it needs no new tty1.
const marks = "•♠♣♥♦♪★☼☺☻♫►◄▲▼◆◇○●■□☆"

// Mark returns s if it is a mark tty1 prints beside a handle, and nothing otherwise. It is one
// whole symbol of the list: a byte or two of one is found in the list too, and is no mark.
func Mark(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError || size != len(s) || !strings.ContainsRune(marks, r) {
		return ""
	}
	return s
}

// Symbol is a mark as an answer gives it: one tty1 prints, or none. Whatever else the arcade
// sends in a mark's place, of any type, reads as none and never as an error, so that the row or
// the profile it is on still reads.
type Symbol string

func (s *Symbol) UnmarshalJSON(data []byte) error {
	var sent string
	_ = json.Unmarshal(data, &sent) // anything but a string leaves it empty, which is no mark
	*s = Symbol(Mark(sent))
	return nil
}

// Words is a title as an answer gives it: lowercase words, or none, read as a Symbol is.
type Words string

func (w *Words) UnmarshalJSON(data []byte) error {
	var sent string
	_ = json.Unmarshal(data, &sent)
	if !wordsShape.MatchString(sent) {
		sent = ""
	}
	*w = Words(sent)
	return nil
}

// Named reports whether kind and name have the shapes of a prize's: what tty1 will put in a call.
func Named(kind, name string) bool {
	return kindShape.MatchString(kind) && prizeShape.MatchString(name)
}

// Pairs are prizes by kind, as an answer gives them: what a player uses of each kind, or each
// kind's default. A pair that is not a kind and a prize's name, of whatever type, is left out and
// never an error, and so are all of them if what was sent is no set of pairs.
type Pairs map[string]string

func (p *Pairs) UnmarshalJSON(data []byte) error {
	var sent map[string]any
	_ = json.Unmarshal(data, &sent) // anything but pairs leaves none
	*p = Pairs{}
	for kind, name := range sent {
		if name, ok := name.(string); ok && Named(kind, name) {
			(*p)[kind] = name
		}
	}
	return nil
}

// Prize is a prize on the counter: its kind and name, its price in tickets, the symbol it shows
// if it is a mark tty1 prints, the game it is for, if it is for one, and whether it is the
// asker's.
type Prize struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Price int    `json:"price"`
	Shows Symbol `json:"shows"`
	Game  string `json:"game"`
	Yours bool   `json:"yours"`
}

// Counter is the prize counter as a player sees it: their tickets, the prizes in the arcade's
// order, each kind's default, and what they use of each kind.
type Counter struct {
	Tickets  int
	Prizes   []Prize
	Defaults Pairs
	Uses     Pairs
}

// Counter returns the prize counter, for a session's player.
func (c Client) Counter(ctx context.Context, token string) (Counter, error) {
	var got struct {
		Tickets  int               `json:"tickets"`
		Prizes   []json.RawMessage `json:"prizes"`
		Defaults Pairs             `json:"defaults"`
		Uses     Pairs             `json:"uses"`
	}
	if err := c.call(ctx, http.MethodGet, "/v2/prizes", token, nil, &got); err != nil {
		return Counter{}, err
	}
	if got.Tickets < 0 {
		return Counter{}, ErrNotAnswering
	}
	out := Counter{Tickets: got.Tickets, Defaults: got.Defaults, Uses: got.Uses}
	for _, sent := range got.Prizes {
		// Read one by one: a prize that does not read, as one priced in words, is left out like
		// one tty1 cannot name, and the rest of the counter still reads.
		var p Prize
		if json.Unmarshal(sent, &p) != nil || !Named(p.Kind, p.Name) || p.Price < 1 || p.Game != "" && !gameShape.MatchString(p.Game) {
			continue
		}
		// Only a mark's symbol is printed; a title is told by its name.
		if p.Kind != "mark" {
			p.Shows = ""
		}
		out.Prizes = append(out.Prizes, p)
	}
	return out, nil
}

// noPrize is what a call for a prize tty1 cannot name comes to, as the arcade would refuse it:
// nothing but a kind and a name of their shapes goes into a call's address.
var noPrize = &Error{Kind: "no-prize", Words: "the counter has no such prize"}

// Redeem trades a session's player's tickets for a prize, and returns the tickets left. price is
// what the player was told it costs: the arcade refuses, as of kind price, a redeem whose price
// is not the prize's, so that no more is taken than a yes was given for.
func (c Client) Redeem(ctx context.Context, token, kind, name string, price int) (int, error) {
	if !Named(kind, name) {
		return 0, noPrize
	}
	var a struct {
		Tickets *int `json:"tickets"`
	}
	if err := c.call(ctx, http.MethodPost, "/v2/prizes/"+kind+"/"+name, token, map[string]int{"price": price}, &a); err != nil {
		return 0, err
	}
	if a.Tickets == nil || *a.Tickets < 0 {
		return 0, ErrNotAnswering
	}
	return *a.Tickets, nil
}

// Use has a session's player use a prize of theirs, or the default of its kind.
func (c Client) Use(ctx context.Context, token, kind, name string) error {
	if !Named(kind, name) {
		return noPrize
	}
	return c.call(ctx, http.MethodPut, "/v2/uses/"+kind, token, map[string]string{"name": name}, nil)
}
