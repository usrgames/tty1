package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"usr.games/tty1/internal/arcade"
)

// errStopped is a prompt left with Ctrl-C or the end of the input.
var errStopped = errors.New("Nothing was done.")

// prompter reads the answers to tty1's questions, a line at a time, while watching for Ctrl-C:
// tty1 catches it, so a question that only waited for a line could never be left.
type prompter struct {
	lines chan string // closed at the end of the input
}

// prompt returns the prompter of the app's input, made the first time it is asked for: one
// reader for every question, so that what one read ahead is there for the next.
func (a *App) prompt() *prompter {
	if a.prompter == nil {
		p, in := &prompter{lines: make(chan string)}, a.In
		go func() {
			sc := bufio.NewScanner(in)
			for sc.Scan() {
				p.lines <- sc.Text()
			}
			close(p.lines)
		}()
		a.prompter = p
	}
	return a.prompter
}

// ask asks a question and returns the answer, trimmed.
func (a *App) ask(ctx context.Context, question string) (string, error) {
	fmt.Fprint(a.Out, question+" ")
	select {
	case <-ctx.Done():
		fmt.Fprintln(a.Out)
		return "", errStopped
	case line, ok := <-a.prompt().lines:
		if !ok {
			fmt.Fprintln(a.Out)
			return "", errStopped
		}
		return strings.TrimSpace(line), nil
	}
}

// said makes the arcade's words of a refusal a sentence to print on a line of its own.
func said(err error) string {
	words := strings.TrimSpace(Clean(err.Error()))
	if words == "" {
		return "The arcade refused that, and said nothing more."
	}
	words = sentence(words)
	if !strings.HasSuffix(words, ".") {
		words += "."
	}
	return words
}

// client is the arcade's sign-in at relay, as this tty1 calls it.
func (a *App) client(relay string) arcade.Client {
	return arcade.Client{Relay: relay, Agent: a.Net.Agent}
}

// signedIn returns the session kept on this machine, refusing one made at another relay than the
// one tty1 is pointed at: its token is never sent anywhere else.
func (a *App) signedIn() (arcade.Session, bool, error) {
	s, ok, err := arcade.Load(a.Shelf.Session())
	if err != nil || !ok {
		return s, ok, err
	}
	if s.Relay != a.Relay {
		// Only the way back to the arcade itself is advised: a relay named in the file may be
		// one that someone else put there.
		if s.Relay == arcade.Relay {
			return s, ok, fmt.Errorf("Signed in as %s at %s, not at %s, which TTY1_RELAY names. Unset TTY1_RELAY to use that session.", s.Handle, s.Relay, a.Relay)
		}
		return s, ok, fmt.Errorf("Signed in as %s at %s, not at %s. A session is used only where it was made; remove %s to sign in here.", s.Handle, s.Relay, a.Relay, a.Shelf.Session())
	}
	return s, ok, nil
}

func (a *App) login(ctx context.Context) error {
	if err := arcade.Check(a.Relay); err != nil {
		return err
	}
	if s, ok, err := arcade.Load(a.Shelf.Session()); err != nil {
		return err
	} else if ok {
		return fmt.Errorf("Signed in as %s already. tty1 logout first to sign in as someone else.", s.Handle)
	}
	c := a.client(a.Relay)
	if a.Relay != arcade.Relay {
		// The email and the code go wherever TTY1_RELAY says, which a player should see.
		fmt.Fprintf(a.Out, "Signing in at %s, which TTY1_RELAY names.\n", a.Relay)
	}

	email, err := a.ask(ctx, "Email:")
	if err != nil {
		return err
	}
	if email == "" {
		return errors.New("An email is needed to sign in. Nothing was done.")
	}
	if err := c.Login(ctx, email); err != nil {
		return a.refused(err)
	}
	fmt.Fprintf(a.Out, "A code is on its way to %s. It is good for 10 minutes.\n", Clean(email))

	var signed arcade.Signed
	for {
		code, err := a.ask(ctx, "Code:")
		if err != nil {
			return err
		}
		signed, err = c.Code(ctx, email, code)
		switch arcade.Kind(err) {
		case "wrong-code", "code":
			fmt.Fprintln(a.Err, said(err))
			continue
		case "no-code":
			return fmt.Errorf("%s tty1 login asks for one.", said(err))
		}
		if err != nil {
			return a.refused(err)
		}
		break
	}

	if signed.Ticket != "" {
		ticket := signed.Ticket
		fmt.Fprintln(a.Out, "Pick a handle, the name other players see: 3 to 16 lowercase letters and digits.")
		for {
			handle, err := a.ask(ctx, "Handle:")
			if err != nil {
				return err
			}
			if !arcade.Handle(handle) {
				fmt.Fprintln(a.Err, "A handle is 3 to 16 lowercase letters and digits.")
				continue
			}
			signed, err = c.Create(ctx, ticket, handle)
			switch arcade.Kind(err) {
			case "taken", "handle":
				fmt.Fprintln(a.Err, said(err))
				continue
			case "no-ticket":
				return fmt.Errorf("%s tty1 login starts again.", said(err))
			}
			if err != nil {
				return a.refused(err)
			}
			break
		}
	}

	if err := arcade.Save(a.Shelf.Session(), arcade.Session{Relay: a.Relay, Handle: signed.Handle, Token: signed.Token}); err != nil {
		// A session nothing here remembers could never be ended from here: it is ended now.
		c.Logout(ctx, signed.Token)
		return fmt.Errorf("The session could not be kept, so tty1 signed out again: %w", err)
	}
	fmt.Fprintf(a.Out, "Signed in as %s.\n", signed.Handle)
	return nil
}

// mine returns the session of the player signed in, or why there is none to use.
func (a *App) mine() (arcade.Session, error) {
	s, ok, err := a.signedIn()
	if err == nil && !ok {
		err = errors.New("No one is signed in. tty1 login signs you in.")
	}
	return s, err
}

// answered turns what a call with the session came to into what to print, forgetting a session
// the arcade says has ended.
func (a *App) answered(err error) error {
	if arcade.Kind(err) == "session" {
		if err := arcade.Remove(a.Shelf.Session()); err != nil {
			return err
		}
		return errors.New("The session ended, so no one is signed in now. tty1 login signs you in.")
	}
	if err != nil {
		return a.refused(err)
	}
	return nil
}

func (a *App) whoami(ctx context.Context) error {
	s, err := a.mine()
	if err != nil {
		return err
	}
	handle, err := a.client(s.Relay).Whoami(ctx, s.Token)
	if err != nil {
		return a.answered(err)
	}
	fmt.Fprintln(a.Out, handle)
	return nil
}

// who prints who is in the arcade now, or, with --hide or --show, takes the player off it or puts
// them back.
func (a *App) who(ctx context.Context, flag string) error {
	s, err := a.mine()
	if err != nil {
		return err
	}
	c := a.client(s.Relay)
	if flag != "" {
		if err := c.SetHidden(ctx, s.Token, flag == "--hide"); err != nil {
			return a.answered(err)
		}
		if flag == "--hide" {
			fmt.Fprintln(a.Out, "You are hidden from tty1 who.")
		} else {
			fmt.Fprintln(a.Out, "You show in tty1 who again.")
		}
		return nil
	}
	players, err := c.Who(ctx, s.Token)
	if err != nil {
		return a.answered(err)
	}
	if len(players) == 0 {
		fmt.Fprintln(a.Out, "No one is in the arcade right now.")
		return nil
	}
	w := tabwriter.NewWriter(a.Out, 0, 0, 2, ' ', 0)
	for _, p := range players {
		where := "in the lobby"
		if p.Where == "playing" {
			where = "playing"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", p.Handle, p.Game, where)
	}
	return w.Flush()
}

// profile prints a player's profile, or with no handle the player's own, which alone shows their
// tickets.
func (a *App) profile(ctx context.Context, handle string) error {
	s, err := a.mine()
	if err != nil {
		return err
	}
	if handle == "" {
		handle = s.Handle
	}
	if !arcade.Handle(handle) {
		return errors.New("A handle is 3 to 16 lowercase letters and digits.")
	}
	p, err := a.client(s.Relay).ProfileOf(ctx, s.Token, handle)
	if err != nil {
		return a.answered(err)
	}
	fmt.Fprintln(a.Out, p.Handle)
	fmt.Fprintln(a.Out, "Since", p.Since)
	if p.Tickets != nil {
		fmt.Fprintln(a.Out, "Tickets:", *p.Tickets)
	}
	if len(p.Games) == 0 {
		// It counts matches alone, which a score of a daily rack is not.
		fmt.Fprintln(a.Out, "No matches played yet.")
	}
	for _, g := range p.Games {
		matches := "matches"
		if g.Matches == 1 {
			matches = "match"
		}
		fmt.Fprintf(a.Out, "Plays %s (%d %s)\n", g.Game, g.Matches, matches)
	}
	if p.Plan != "" {
		fmt.Fprintln(a.Out, "Plan:", Clean(p.Plan))
	}
	return nil
}

// scores prints today's board of a game, the player's own place marked, and under the best if it
// is not among them.
func (a *App) scores(ctx context.Context, game string) error {
	s, err := a.mine()
	if err != nil {
		return err
	}
	b, err := a.client(s.Relay).Scores(ctx, s.Token, game)
	if err != nil {
		return a.answered(err)
	}
	if len(b.Board) == 0 && b.You == nil {
		fmt.Fprintf(a.Out, "No scores of %s yet today (%s, UTC).\n", game, b.Day)
		return nil
	}
	// The player's row is theirs by rank, handle and score, not by rank alone (the review of M3).
	mine := func(p arcade.Placing) bool { return b.You != nil && p == *b.You }
	rows := b.Board
	if b.You != nil && !slices.ContainsFunc(rows, mine) {
		rows = append(rows, *b.You)
	}
	wide := len("HANDLE")
	for _, p := range rows {
		wide = max(wide, len(p.Handle))
	}
	fmt.Fprintf(a.Out, "%s today, %s (UTC)\n", game, b.Day)
	fmt.Fprintf(a.Out, "RANK  %-*s  SCORE\n", wide, "HANDLE")
	for _, p := range rows {
		mark := ""
		if mine(p) {
			mark = "  you"
		}
		fmt.Fprintf(a.Out, "%4d  %-*s  %5d%s\n", p.Rank, wide, p.Handle, p.Score, mark)
	}
	return nil
}

// plan prints the player's plan, or sets it to text; an empty text clears it.
func (a *App) plan(ctx context.Context, text []string) error {
	s, err := a.mine()
	if err != nil {
		return err
	}
	c := a.client(s.Relay)
	if len(text) == 0 {
		p, err := c.ProfileOf(ctx, s.Token, s.Handle)
		if err != nil {
			return a.answered(err)
		}
		if p.Plan == "" {
			fmt.Fprintln(a.Out, `You have no plan. tty1 plan "..." sets one.`)
		} else {
			fmt.Fprintln(a.Out, Clean(p.Plan))
		}
		return nil
	}
	if err := c.SetPlan(ctx, s.Token, text[0]); err != nil {
		return a.answered(err)
	}
	if strings.TrimSpace(text[0]) == "" {
		fmt.Fprintln(a.Out, "Your plan is cleared.")
	} else {
		fmt.Fprintln(a.Out, "Your plan is set.")
	}
	return nil
}

func (a *App) logout(ctx context.Context) error {
	s, ok, err := a.signedIn()
	if err != nil {
		return err
	}
	if !ok {
		fmt.Fprintln(a.Out, "No one is signed in.")
		return nil
	}
	told := a.client(s.Relay).Logout(ctx, s.Token)
	// Signed out here whatever the arcade said: the player asked for this machine to forget them.
	if err := arcade.Remove(a.Shelf.Session()); err != nil {
		return err
	}
	if told != nil && arcade.Kind(told) != "session" {
		fmt.Fprintln(a.Out, "Signed out here; the arcade could not be told, so the session ends by itself after 180 days unused.")
		return nil
	}
	fmt.Fprintln(a.Out, "Signed out.")
	return nil
}

func (a *App) deleteAccount(ctx context.Context) error {
	s, ok, err := a.signedIn()
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("No one is signed in. tty1 login signs in the account to delete.")
	}
	fmt.Fprintf(a.Out, "This deletes the account %s at once, with every session of it.\n", s.Handle)
	typed, err := a.ask(ctx, fmt.Sprintf("Type %s to go on:", s.Handle))
	if err != nil {
		return err
	}
	if typed != s.Handle {
		return errors.New("Nothing was deleted.")
	}
	err = a.client(s.Relay).Delete(ctx, s.Token)
	if arcade.Kind(err) == "session" {
		if err := arcade.Remove(a.Shelf.Session()); err != nil {
			return err
		}
		return errors.New("The session ended, so nothing was deleted. tty1 login, then tty1 account delete.")
	}
	if err != nil {
		return a.refused(err)
	}
	if err := arcade.Remove(a.Shelf.Session()); err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "The account %s is deleted.\n", s.Handle)
	return nil
}

// refused turns what a call came to into what to print, as a sentence: the arcade's own words,
// or why it could not be asked.
func (a *App) refused(err error) error {
	if errors.Is(err, context.Canceled) {
		return errStopped
	}
	return errors.New(said(err))
}

// playing asks the arcade for a token for playing, for a game about to run, if a player is signed
// in, and returns it with the relay it is good at. Not getting one is no failure: the game plays
// as a guest, and a player who expected otherwise is told why in a line.
func (a *App) playing(ctx context.Context, game string) (token, relay string) {
	s, ok, err := a.signedIn()
	if err != nil {
		fmt.Fprintln(a.Err, Clean(err.Error()))
		return "", ""
	}
	if !ok {
		return "", ""
	}
	// A game is not kept waiting long for a network that is not there.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	p, err := a.client(s.Relay).Play(ctx, s.Token)
	switch {
	case arcade.Kind(err) == "session":
		if err := arcade.Remove(a.Shelf.Session()); err != nil {
			fmt.Fprintln(a.Err, Clean(err.Error()))
		}
		fmt.Fprintf(a.Err, "Your session ended, so %s plays as a guest. tty1 login signs you in again.\n", game)
		return "", ""
	case err != nil:
		fmt.Fprintf(a.Err, "The arcade could not give %s a token for playing, so it plays as a guest: %s.\n", game, Clean(strings.TrimSuffix(err.Error(), ".")))
		return "", ""
	}
	return p.Token, s.Relay
}
