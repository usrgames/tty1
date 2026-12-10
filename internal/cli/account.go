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
		return a.changed(err, "a code was sent", "tty1 login asks for a new one.")
	}
	fmt.Fprintln(a.Out, "A code is on its way to you. It is good for 10 minutes.")

	var signed arcade.Signed
	for {
		code, err := a.ask(ctx, "Code:")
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
			return a.changed(err, "the code worked", "tty1 login asks for a new one.")
		}
		break
	}

	if signed.Ticket != "" {
		ticket := signed.Ticket
		fmt.Fprintln(a.Out, "Pick a handle, the name other players see.")
		fmt.Fprintln(a.Out, "3 to 16 lowercase letters and digits.")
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
				fmt.Fprintln(a.Err, fit(said(err)))
				continue
			case "no-ticket":
				return fmt.Errorf("%s tty1 login starts again.", said(err))
			}
			if err != nil {
				return a.changed(err, "the account "+handle+" was created", "tty1 login signs you in to it if it was.")
			}
			break
		}
	}

	if err := arcade.Save(a.Shelf.Session(), arcade.Session{Relay: a.Relay, Handle: signed.Handle, Token: signed.Token}); err != nil {
		// A session nothing here remembers could never be ended from here: it is ended now.
		c.Logout(ctx, signed.Token)
		return fmt.Errorf("The session could not be kept, so tty1 signed out again: %w.", err)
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
			// Nothing shows a player whether they are hidden, but asking again is safe: it sets
			// the choice, it does not flip it.
			whether := "you are hidden from tty1 who"
			if flag == "--show" {
				whether = "you show in tty1 who"
			}
			return a.changed(err, whether, "tty1 who "+flag+" again makes sure.")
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
		fmt.Fprintf(w, "%s\t%s\t%s\n", marked(p.Handle, p.Mark), p.Game, where)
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
	fmt.Fprintln(a.Out, marked(p.Handle, p.Mark))
	if p.Title != "" {
		fmt.Fprintln(a.Out, p.Title)
	}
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
		won := ""
		switch {
		case !g.Won.Sent:
			// An arcade from before it counted wins: the line as it was.
		case g.Won.N == 0:
			won = ", none won"
		default:
			won = fmt.Sprintf(", %d won", g.Won.N)
		}
		fmt.Fprintf(a.Out, "Plays %s (%d %s%s)\n", g.Game, g.Matches, matches, won)
	}
	if p.Plan != "" {
		fmt.Fprintln(a.Out, fit("Plan: "+Clean(p.Plan)))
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
		wide = max(wide, utf8.RuneCountInString(marked(p.Handle, p.Mark)))
	}
	fmt.Fprintf(a.Out, "%s today, %s (UTC)\n", game, b.Day)
	fmt.Fprintf(a.Out, "RANK  %-*s  SCORE\n", wide, "HANDLE")
	for _, p := range rows {
		mark := ""
		if mine(p) {
			mark = "  you"
		}
		fmt.Fprintf(a.Out, "%4d  %-*s  %5d%s\n", p.Rank, wide, marked(p.Handle, p.Mark), p.Score, mark)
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
			return a.changed(err, "your card is "+strings.TrimPrefix(flag, "--"), "tty1 card "+flag+" again makes sure.")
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
		return a.answered(err)
	case card.Off:
		fmt.Fprintln(a.Out, "Your card is off. tty1 card --on turns it on again.")
		return nil
	}
	if len(card.Boxes) == 0 {
		fmt.Fprintln(a.Out, "The arcade has no card this week.")
		return nil
	}
	have := 0
	for _, b := range card.Boxes {
		if b.Punched {
			have++
		}
	}
	fmt.Fprintf(a.Out, "This week's card, %s to %s (UTC)   %d of %d\n\n", card.Week.Format("2 Jan"), card.Until.Format("2 Jan"), have, len(card.Boxes))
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
		fmt.Fprintln(a.Out, "\nThe card pays nothing yet. A new card comes each Monday.")
	case card.Pays.Sent && card.Pays.N > 0:
		fmt.Fprintf(a.Out, "\nEach box pays %s, once. A new card comes each Monday.\n", tickets(card.Pays.N))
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
			fmt.Fprintln(a.Out, fit(Clean(p.Plan)))
		}
		return nil
	}
	if err := c.SetPlan(ctx, s.Token, text[0]); err != nil {
		return a.changed(err, "your plan changed", "tty1 plan shows what it is now.")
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
	// A session file every other command refuses, as it may be someone else's, is signed out
	// here and at the arcade all the same, and only at the relay tty1 is pointed at.
	var notPrivate *arcade.NotPrivate
	if errors.As(err, &notPrivate) {
		s, ok, err = notPrivate.Session, true, a.here(notPrivate.Session)
	}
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
	switch {
	case told == nil || arcade.Kind(told) == "session":
		fmt.Fprintln(a.Out, "Signed out.")
	case arcade.Kind(told) != "":
		fmt.Fprintln(a.Out, "Signed out here; the arcade could not be told,")
		fmt.Fprintln(a.Out, "so the session ends by itself after 180 days unused.")
	default:
		// With the session forgotten here, no command can ask the arcade about it any more.
		fmt.Fprintln(a.Out, fit("Signed out here. "+a.changed(told, "the session ended at the arcade too", "If not, it ends by itself after 180 days unused.").Error()))
	}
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
		return a.changed(err, "the account "+s.Handle+" was deleted", "tty1 whoami shows whether it is still there.")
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

// changed turns what a call that changes something at the arcade came to, when it was not done,
// into what to print. Only a refusal of the arcade's own says that nothing was done. With none,
// the call may have reached the arcade and been done, whether tty1 was stopped, cut off, or could
// not read what came back: tty1 says it cannot say whether, and look says how to find out.
func (a *App) changed(err error, whether, look string) error {
	if arcade.Kind(err) != "" {
		return a.answered(err)
	}
	why := "The arcade did not answer, so tty1"
	switch {
	case errors.Is(err, context.Canceled):
		why = "tty1 was stopped before the arcade answered, so it"
	case errors.Is(err, arcade.ErrUnreachable):
		why = "The arcade could not be reached, so tty1"
	}
	return fmt.Errorf("%s cannot say whether %s. %s", why, whether, look)
}

// playing asks the arcade for a token for playing, for a game about to run, if a player is signed
// in, and returns it with the relay it is good at and the prizes the player uses. Not getting one is no failure: the game plays
// as a guest, and a player who expected otherwise is told why in a line.
func (a *App) playing(ctx context.Context, game string) (token, relay, uses string) {
	s, ok, err := a.signedIn()
	if err != nil {
		fmt.Fprintln(a.Err, printed(err))
		return "", "", ""
	}
	if !ok {
		return "", "", ""
	}
	// A game is not kept waiting long for a network that is not there.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	p, err := a.client(s.Relay).Play(ctx, s.Token)
	switch {
	case arcade.Kind(err) == "session":
		if err := arcade.Remove(a.Shelf.Session()); err != nil {
			fmt.Fprintln(a.Err, printed(err))
		}
		fmt.Fprintf(a.Err, "Your session ended, so %s plays as a guest. tty1 login signs you in again.\n", game)
		return "", "", ""
	case err != nil:
		fmt.Fprintf(a.Err, "The arcade could not give %s a token for playing, so it plays as a guest: %s.\n", game, Clean(strings.TrimSuffix(err.Error(), ".")))
		return "", "", ""
	}
	// What the player uses of each kind, as cue=maple,felt=blue: the game draws what it knows
	// of them, and its own defaults for the rest.
	pairs := make([]string, 0, len(p.Uses))
	for kind, name := range p.Uses {
		pairs = append(pairs, kind+"="+name)
	}
	slices.Sort(pairs)
	return p.Token, s.Relay, strings.Join(pairs, ",")
}

// marked returns a handle with the mark its player uses beside it, if they use one.
func marked(handle string, mark arcade.Symbol) string {
	if mark == "" {
		return handle
	}
	return handle + " " + string(mark)
}

// kindHeads are the headings of the kinds of prize tty1 knows; another kind is headed by its name.
var kindHeads = map[string]string{
	"mark":  "MARKS, beside your handle",
	"title": "TITLES, on your profile",
	"felt":  "FELTS, for breakshot's table",
	"cue":   "CUES, for breakshot",
}

// tickets says a count of tickets in words.
func tickets(n int) string {
	switch n {
	case 0:
		return "no tickets"
	case 1:
		return "1 ticket"
	}
	return fmt.Sprintf("%d tickets", n)
}

// prizeWords names a prize in a sentence, as the blue felt or the night owl title.
func prizeWords(kind, name string) string {
	return strings.ReplaceAll(name, "-", " ") + " " + kind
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
		return a.answered(err)
	}
	fmt.Fprintf(a.Out, "You have %s.\n\n", tickets(c.Tickets))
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
			head, known := kindHeads[kind]
			if !known {
				if head = strings.ToUpper(kind) + "S"; p.Game != "" {
					head += ", for " + p.Game
				}
			}
			fmt.Fprintln(a.Out, head)
			// What everyone has of a kind, where it has a name of its own: the green felt.
			if d := c.Defaults[kind]; d != "" && d != "none" {
				row(kind, d, "", "free", true)
			}
		}
		row(p.Kind, p.Name, string(p.Shows), fmt.Sprint(p.Price), p.Yours)
	}
	if len(c.Prizes) == 0 {
		fmt.Fprintln(a.Out, "The counter is empty for now.")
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
		return a.answered(err)
	}
	what := "The " + prizeWords(kind, name)
	none := fmt.Errorf("The counter has no %s named %s. tty1 prizes lists them.", kind, name)
	yours := fmt.Errorf("%s is already yours. tty1 use %s %s puts it in use.", what, kind, name)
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
		have := "none"
		if counter.Tickets > 0 {
			have = fmt.Sprint(counter.Tickets)
		}
		return fmt.Errorf("%s costs %s, and you have %s.", what, tickets(prize.Price), have)
	}
	fmt.Fprintf(a.Out, "%s costs %d of your %s.\nA prize cannot be traded back.\n", what, prize.Price, tickets(counter.Tickets))
	typed, err := a.ask(ctx, "Type yes to go on:")
	if err != nil {
		return err
	}
	if typed != "yes" {
		return errors.New("Nothing was redeemed.")
	}
	left, err := c.Redeem(ctx, s.Token, kind, name, prize.Price)
	switch arcade.Kind(err) {
	case "yours":
		return yours
	case "no-prize":
		return none
	case "short":
		return fmt.Errorf("%s costs %s, and you no longer have them. Nothing was redeemed.", what, tickets(prize.Price))
	case "price":
		return fmt.Errorf("%s costs a different number of tickets now, so nothing was redeemed. tty1 prizes shows what it costs.", what)
	}
	if err != nil {
		return a.changed(err, "the tickets were spent", "tty1 prizes shows whether the "+prizeWords(kind, name)+" is yours.")
	}
	fmt.Fprintf(a.Out, "%s is yours. %s left.\n", what, sentence(tickets(left)))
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
		return fmt.Errorf("The %s is not yours yet. To trade tickets for it: tty1 redeem %s %s.", prizeWords(kind, name), kind, name)
	case "no-prize":
		return fmt.Errorf("The counter has no %s named %s. tty1 prizes lists them.", kind, name)
	}
	if err != nil {
		return a.changed(err, "your "+kind+" changed", "tty1 prizes shows what you use.")
	}
	words := strings.ReplaceAll(name, "-", " ")
	switch {
	case kind == "mark" && name == "none":
		fmt.Fprintln(a.Out, "Your handle shows no mark now.")
	case kind == "mark":
		fmt.Fprintf(a.Out, "Your handle shows the %s mark now.\n", words)
	case kind == "title" && name == "none":
		fmt.Fprintln(a.Out, "Your profile shows no title now.")
	case kind == "title":
		fmt.Fprintf(a.Out, "Your profile shows the title %s now.\n", words)
	default:
		fmt.Fprintf(a.Out, "Your %s is %s from your next game.\n", kind, words)
	}
	return nil
}
