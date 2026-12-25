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
	"unicode/utf8"

	"usr.games/tty1/internal/arcade"
	"usr.games/tty1/internal/words"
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
	return s, ok, a.here(s)
}

// here refuses a session made at another relay than the one tty1 is pointed at.
func (a *App) here(s arcade.Session) error {
	if s.Relay == a.Relay {
		return nil
	}
	// Only the way back to the arcade itself is advised: a relay named in the file may be one
	// that someone else put there.
	if s.Relay == arcade.Relay {
		return fmt.Errorf("Signed in as %s at %s, not at %s, which TTY1_RELAY names. Unset TTY1_RELAY to use that session.", s.Handle, s.Relay, a.Relay)
	}
	return fmt.Errorf("Signed in as %s at %s, not at %s. A session is used only where it was made; remove %s to sign in here.", s.Handle, s.Relay, a.Relay, a.Shelf.Session())
}

func (a *App) login(ctx context.Context) error {
	if err := arcade.Check(a.Relay); err != nil {
		return err
	}
	if err := a.vacant(); err != nil {
		return err
	}
	c := a.client(a.Relay)
	if a.Relay != arcade.Relay {
		// The email and the code go wherever TTY1_RELAY says, which a player should see.
		fmt.Fprintln(a.Out, words.SigningAt(a.Relay))
	}

	email, err := a.ask(ctx, words.Email)
	if err != nil {
		return err
	}
	if email == "" {
		return errors.New("An email is needed to sign in. Nothing was done.")
	}
	if err := c.Login(ctx, email); err != nil {
		return a.changed("", err, words.WhetherMailed, "tty1 login asks for a new one.")
	}
	fmt.Fprintln(a.Out, words.CodeSent)

	var signed arcade.Signed
	for {
		code, err := a.ask(ctx, words.Code)
		if err != nil {
			return err
		}
		signed, err = c.Code(ctx, email, code)
		switch arcade.Kind(err) {
		case "wrong-code", "code":
			fmt.Fprintln(a.Err, fit(said(err)))
			continue
		case "no-code":
			return fmt.Errorf("%s tty1 login asks for one.", said(err))
		}
		if err != nil {
			// A code that worked is used up, and a session it made is never kept here.
			return a.changed("", err, words.WhetherCode, "tty1 login asks for a new one.")
		}
		break
	}

	if signed.Ticket != "" {
		ticket := signed.Ticket
		fmt.Fprintln(a.Out, words.PickHandle)
		fmt.Fprintln(a.Out, words.HandleRule)
		for {
			handle, err := a.ask(ctx, words.Handle)
			if err != nil {
				return err
			}
			if !arcade.Handle(handle) {
				fmt.Fprintln(a.Err, words.BadHandle)
				continue
			}
			signed, err = c.Create(ctx, ticket, handle)
			switch arcade.Kind(err) {
			case "taken", "handle":
				fmt.Fprintln(a.Err, fit(said(err)))
				continue
			case "no-ticket":
				return fmt.Errorf("%s tty1 login starts again.", said(err))
			}
			if err != nil {
				return a.changed("", err, words.WhetherCreated(handle), "tty1 login signs you in to it if it was.")
			}
			break
		}
	}

	if err := a.keep(ctx, c, signed); err != nil {
		return err
	}
	fmt.Fprintln(a.Out, words.SignedIn(signed.Handle))
	return nil
}

// vacant refuses a sign-in over a session kept here.
func (a *App) vacant() error {
	if s, ok, err := arcade.Load(a.Shelf.Session()); err != nil {
		return err
	} else if ok {
		return errors.New(words.Already(s.Handle))
	}
	return nil
}

// keep keeps a session a sign-in made, as tty1 login and the floor's sign-in both do.
func (a *App) keep(ctx context.Context, c arcade.Client, signed arcade.Signed) error {
	// Another terminal may have kept a session while this one signed in: it is not written over,
	// and the session made is ended rather than left with nothing here to end it.
	if err := a.vacant(); err != nil {
		c.Logout(ctx, signed.Token)
		return err
	}
	if err := arcade.Save(a.Shelf.Session(), arcade.Session{Relay: a.Relay, Handle: signed.Handle, Token: signed.Token}); err != nil {
		// A session nothing here remembers could never be ended from here: it is ended now.
		c.Logout(ctx, signed.Token)
		return fmt.Errorf("The session could not be kept, so tty1 signed out again: %w.", err)
	}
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

// answered turns what a call with the session came to into what to print, forgetting the session
// with token if the arcade says it has ended.
func (a *App) answered(token string, err error) error {
	if arcade.Kind(err) == "session" {
		if err := a.forget(token); err != nil {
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
		return a.answered(s.Token, err)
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
			// Nothing shows a player whether they are hidden, but asking again is safe: it sets
			// the choice, it does not flip it.
			whether := "you are hidden from tty1 who"
			if flag == "--show" {
				whether = "you show in tty1 who"
			}
			return a.changed(s.Token, err, whether, "tty1 who "+flag+" again makes sure.")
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
		return a.answered(s.Token, err)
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
		fmt.Fprintf(w, "%s\t%s\t%s\n", words.Marked(p.Handle, p.Mark), p.Game, where)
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
		return errors.New(words.BadHandle)
	}
	p, err := a.client(s.Relay).ProfileOf(ctx, s.Token, handle)
	if err != nil {
		return a.answered(s.Token, err)
	}
	fmt.Fprintln(a.Out, words.Marked(p.Handle, p.Mark))
	if p.Title != "" {
		fmt.Fprintln(a.Out, p.Title)
	}
	fmt.Fprintln(a.Out, words.Since(p.Since))
	if p.Tickets != nil {
		fmt.Fprintln(a.Out, words.Balance(*p.Tickets))
	}
	if len(p.Games) == 0 {
		// It counts matches alone, which a score of a daily rack is not.
		fmt.Fprintln(a.Out, words.NoMatches)
	}
	for _, g := range p.Games {
		fmt.Fprintln(a.Out, words.Plays(g.Game, g.Matches, g.Won))
	}
	if p.Plan != "" {
		fmt.Fprintln(a.Out, fit(words.Plan(Clean(p.Plan))))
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
		return a.answered(s.Token, err)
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
		wide = max(wide, utf8.RuneCountInString(words.Marked(p.Handle, p.Mark)))
	}
	fmt.Fprintf(a.Out, "%s today, %s (UTC)\n", game, b.Day)
	fmt.Fprintf(a.Out, "RANK  %-*s  SCORE\n", wide, "HANDLE")
	for _, p := range rows {
		mark := ""
		if mine(p) {
			mark = "  you"
		}
		fmt.Fprintf(a.Out, "%4d  %-*s  %5d%s\n", p.Rank, wide, words.Marked(p.Handle, p.Mark), p.Score, mark)
	}
	return nil
}

// card prints this week's card, or, with --off or --on, turns it off for the player or on again.
func (a *App) card(ctx context.Context, flag string) error {
	s, err := a.mine()
	if err != nil {
		return err
	}
	c := a.client(s.Relay)
	if flag != "" {
		if err := c.SetCardOff(ctx, s.Token, flag == "--off"); err != nil {
			// As with who, asking again is safe: it sets the choice, it does not flip it.
			return a.changed(s.Token, err, words.WhetherCard(strings.TrimPrefix(flag, "--")), "tty1 card "+flag+" again makes sure.")
		}
		if flag == "--off" {
			fmt.Fprintln(a.Out, "Your card is off. Runs punch no boxes, and the card pays nothing.")
			fmt.Fprintln(a.Out, "tty1 card --on turns it on again.")
		} else {
			fmt.Fprintln(a.Out, "Your card is on. It counts from your next run.")
		}
		return nil
	}
	card, err := c.Card(ctx, s.Token)
	switch {
	case errors.Is(err, arcade.ErrNoCall):
		// An arcade from before the card has none, and that is no failure.
	case err != nil:
		return a.answered(s.Token, err)
	case card.Off:
		fmt.Fprintln(a.Out, "Your card is off. tty1 card --on turns it on again.")
		return nil
	}
	if len(card.Boxes) == 0 {
		fmt.Fprintln(a.Out, words.NoCard)
		return nil
	}
	fmt.Fprintf(a.Out, "%s\n\n", words.CardHead(card))
	w := tabwriter.NewWriter(a.Out, 0, 0, 2, ' ', 0)
	for _, b := range card.Boxes {
		mark := "○"
		if b.Punched {
			mark = "●"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", mark, Clean(b.Game), Clean(b.Stamp))
	}
	w.Flush()
	// What a box pays, if the arcade said: nothing before the card pays.
	switch {
	case card.Pays.Sent && card.Pays.N == 0:
		fmt.Fprintln(a.Out, "\nThe card pays nothing yet. "+words.NewCard)
	case card.Pays.Sent && card.Pays.N > 0:
		fmt.Fprintf(a.Out, "\n%s %s\n", words.Pays(card.Pays.N), words.NewCard)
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
			return a.answered(s.Token, err)
		}
		if p.Plan == "" {
			fmt.Fprintln(a.Out, `You have no plan. tty1 plan "..." sets one.`)
		} else {
			fmt.Fprintln(a.Out, fit(Clean(p.Plan)))
		}
		return nil
	}
	if err := c.SetPlan(ctx, s.Token, text[0]); err != nil {
		return a.changed(s.Token, err, words.WhetherPlan, "tty1 plan shows what it is now.")
	}
	if strings.TrimSpace(text[0]) == "" {
		fmt.Fprintln(a.Out, words.PlanCleared)
	} else {
		fmt.Fprintln(a.Out, words.PlanSet)
	}
	return nil
}

// toEnd returns the session kept on this machine to sign out of, as signedIn does.
func (a *App) toEnd() (arcade.Session, bool, error) {
	s, ok, err := a.signedIn()
	// A session file every other command refuses, as it may be someone else's, is signed out
	// here and at the arcade all the same, and only at the relay tty1 is pointed at.
	var notPrivate *arcade.NotPrivate
	if errors.As(err, &notPrivate) {
		return notPrivate.Session, true, a.here(notPrivate.Session)
	}
	return s, ok, err
}

func (a *App) logout(ctx context.Context) error {
	s, ok, err := a.toEnd()
	if err != nil {
		return err
	}
	if !ok {
		fmt.Fprintln(a.Out, "No one is signed in.")
		return nil
	}
	said, err := a.signOut(ctx, s)
	if err != nil {
		return err
	}
	fmt.Fprintln(a.Out, fit(said))
	return nil
}

// signOut signs a session out here and at the arcade, as tty1 logout and the floor both do, and
// returns what to say of it.
func (a *App) signOut(ctx context.Context, s arcade.Session) (string, error) {
	told := a.client(s.Relay).Logout(ctx, s.Token)
	// Signed out here whatever the arcade said: the player asked for this machine to forget them.
	if err := a.forget(s.Token); err != nil {
		return "", err
	}
	switch {
	case told == nil || arcade.Kind(told) == "session":
		return "Signed out.", nil
	case arcade.Kind(told) != "":
		return words.NotTold, nil
	}
	// With the session forgotten here, no command can ask the arcade about it any more.
	return "Signed out here. " + a.changed(s.Token, told, "the session ended at the arcade too", "If not, it ends by itself after 180 days unused.").Error(), nil
}

// forget removes the session kept here if it is still the one with token: another terminal may
// have kept another since it was read, and that one stays.
func (a *App) forget(token string) error {
	kept, _, err := arcade.Load(a.Shelf.Session())
	var notPrivate *arcade.NotPrivate
	if errors.As(err, &notPrivate) {
		kept = notPrivate.Session
	}
	if token == "" || kept.Token != token {
		return nil
	}
	return arcade.Remove(a.Shelf.Session())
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
		if err := a.forget(s.Token); err != nil {
			return err
		}
		return errors.New("The session ended, so nothing was deleted. tty1 login, then tty1 account delete.")
	}
	if err != nil {
		return a.changed(s.Token, err, "the account "+s.Handle+" was deleted", "tty1 whoami shows whether it is still there.")
	}
	if err := a.forget(s.Token); err != nil {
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

// changed turns what a call that changes something at the arcade came to, when it was not done,
// into what to print. Only a refusal of the arcade's own says that nothing was done. With none,
// the call may have reached the arcade and been done, whether tty1 was stopped, cut off, or could
// not read what came back: tty1 says it cannot say whether, and look says how to find out.
func (a *App) changed(token string, err error, whether, look string) error {
	if arcade.Kind(err) != "" {
		return a.answered(token, err)
	}
	return errors.New(words.Unsure(err, whether) + " " + look)
}

// grant is what a game is handed to play signed in, and what is to be said before it: why it
// plays as a guest, when a player who expected otherwise is to be told.
type grant struct {
	token, relay, uses string
	said               []string
}

// playing asks the arcade for a token for playing, for a game about to run, if a player is signed
// in, and returns it with the relay it is good at and the prizes the player uses. Not getting one
// is no failure: the game plays as a guest, and a player who expected otherwise is told why in a
// line.
func (a *App) playing(ctx context.Context, game string) grant {
	s, ok, err := a.signedIn()
	if err != nil {
		return grant{said: []string{printed(err)}}
	}
	if !ok {
		return grant{}
	}
	// A game is not kept waiting long for a network that is not there.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	p, err := a.client(s.Relay).Play(ctx, s.Token)
	switch {
	case arcade.Kind(err) == "session":
		var g grant
		if err := a.forget(s.Token); err != nil {
			g.said = append(g.said, printed(err))
		}
		g.said = append(g.said, fmt.Sprintf("Your session ended, so %s plays as a guest. tty1 login signs you in again.", game))
		return g
	case err != nil:
		return grant{said: []string{fmt.Sprintf("The arcade could not give %s a token for playing, so it plays as a guest: %s.", game, Clean(strings.TrimSuffix(err.Error(), ".")))}}
	}
	// What the player uses of each kind, as cue=maple,felt=blue: the game draws what it knows
	// of them, and its own defaults for the rest.
	pairs := make([]string, 0, len(p.Uses))
	for kind, name := range p.Uses {
		pairs = append(pairs, kind+"="+name)
	}
	slices.Sort(pairs)
	return grant{token: p.Token, relay: s.Relay, uses: strings.Join(pairs, ",")}
}

// prizes prints the prize counter: the player's tickets, then every prize by kind with its price,
// and which are theirs and in use.
func (a *App) prizes(ctx context.Context) error {
	s, err := a.mine()
	if err != nil {
		return err
	}
	c, err := a.client(s.Relay).Counter(ctx, s.Token)
	if err != nil {
		return a.answered(s.Token, err)
	}
	fmt.Fprintf(a.Out, "%s\n\n", words.Have(c.Tickets))
	wide := 0
	for _, p := range c.Prizes {
		wide = max(wide, len(p.Name), len(c.Defaults[p.Kind]))
	}
	row := func(kind, name, shows, price string, yours bool) {
		if shows == "" {
			shows = " "
		}
		state := ""
		if yours {
			state = "  yours"
			if c.Uses[kind] == name {
				state += ", in use"
			}
		}
		fmt.Fprintf(a.Out, "  %-*s  %s  %5s%s\n", wide, name, shows, price, state)
	}
	kind := ""
	for _, p := range c.Prizes {
		if p.Kind != kind {
			kind = p.Kind
			fmt.Fprintln(a.Out, words.Shelf(kind, p.Game))
			// What everyone has of a kind, where it has a name of its own: the green felt.
			if d := c.Defaults[kind]; d != "" && d != "none" {
				row(kind, d, "", "free", true)
			}
		}
		row(p.Kind, p.Name, string(p.Shows), fmt.Sprint(p.Price), p.Yours)
	}
	if len(c.Prizes) == 0 {
		fmt.Fprintln(a.Out, words.EmptyCounter)
		return nil
	}
	fmt.Fprintln(a.Out, "\nTo trade tickets for a prize: tty1 redeem mark dot.")
	fmt.Fprintln(a.Out, "To use one of yours: tty1 use mark dot.")
	return nil
}

// redeem trades the player's tickets for a prize, once they have seen what it costs and said yes:
// a prize cannot be traded back. The price they saw goes with the redeem, and the arcade takes
// that price or nothing.
func (a *App) redeem(ctx context.Context, kind, name string) error {
	s, err := a.mine()
	if err != nil {
		return err
	}
	c := a.client(s.Relay)
	counter, err := c.Counter(ctx, s.Token)
	if err != nil {
		return a.answered(s.Token, err)
	}
	what := "The " + words.Prize(kind, name)
	none := fmt.Errorf("%s tty1 prizes lists them.", words.NoPrize(kind, name))
	yours := fmt.Errorf("%s tty1 use %s %s puts it in use.", words.Owned(kind, name), kind, name)
	var prize *arcade.Prize
	for i, p := range counter.Prizes {
		if p.Kind == kind && p.Name == name {
			prize = &counter.Prizes[i]
		}
	}
	switch {
	case prize == nil && name != "none" && counter.Defaults[kind] == name:
		return fmt.Errorf("%s is the one everyone has, so there is nothing to redeem.", what)
	case prize == nil:
		return none
	case prize.Yours:
		return yours
	case counter.Tickets < prize.Price:
		return errors.New(words.Dear(kind, name, prize.Price, counter.Tickets))
	}
	fmt.Fprintf(a.Out, "%s\n%s\n", words.Costs(kind, name, prize.Price, counter.Tickets), words.Traded)
	typed, err := a.ask(ctx, words.Ask)
	if err != nil {
		return err
	}
	if typed != "yes" {
		return errors.New(words.NotRedeemed)
	}
	left, err := c.Redeem(ctx, s.Token, kind, name, prize.Price)
	switch arcade.Kind(err) {
	case "yours":
		return yours
	case "no-prize":
		return none
	case "short":
		return errors.New(words.Short(kind, name, prize.Price))
	case "price":
		return fmt.Errorf("%s tty1 prizes shows what it costs.", words.Repriced(kind, name))
	}
	if err != nil {
		return a.changed(s.Token, err, words.WhetherSpent, "tty1 prizes shows whether the "+words.Prize(kind, name)+" is yours.")
	}
	fmt.Fprintln(a.Out, words.Redeemed(kind, name, left))
	return nil
}

// use has the player use a prize of theirs, or the default of its kind.
func (a *App) use(ctx context.Context, kind, name string) error {
	s, err := a.mine()
	if err != nil {
		return err
	}
	err = a.client(s.Relay).Use(ctx, s.Token, kind, name)
	switch arcade.Kind(err) {
	case "not-yours":
		return fmt.Errorf("%s To trade tickets for it: tty1 redeem %s %s.", words.NotYours(kind, name), kind, name)
	case "no-prize":
		return fmt.Errorf("%s tty1 prizes lists them.", words.NoPrize(kind, name))
	}
	if err != nil {
		return a.changed(s.Token, err, words.WhetherUsed(kind), "tty1 prizes shows what you use.")
	}
	fmt.Fprintln(a.Out, words.Using(kind, name))
	return nil
}
