// Package words is what tty1 says of the arcade in more than one place: the sentences its
// commands print that the floor's pages show too, so that the two always say the same. A command
// adds what is its own to one, such as the command that shows more.
package words

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"usr.games/tty1/internal/arcade"
)

// Signing in.
const (
	Email      = "Email:"
	Code       = "Code:"
	Handle     = "Handle:"
	CodeSent   = "A code is on its way to you. It is good for 10 minutes."
	PickHandle = "Pick a handle, the name other players see."
	HandleRule = "3 to 16 lowercase letters and digits."
	BadHandle  = "A handle is 3 to 16 lowercase letters and digits."
)

// NotTold is a session forgotten here that the arcade does not know has ended.
const NotTold = "Signed out here; the arcade could not be told,\nso the session ends by itself after 180 days unused."

// SigningAt says where the email and the code go, when TTY1_RELAY names another relay.
func SigningAt(relay string) string {
	return fmt.Sprintf("Signing in at %s, which TTY1_RELAY names.", relay)
}

// Already refuses a sign-in over a session kept here.
func Already(handle string) string {
	return fmt.Sprintf("Signed in as %s already. tty1 logout first to sign in as someone else.", handle)
}

// SignedIn says who is signed in now.
func SignedIn(handle string) string { return fmt.Sprintf("Signed in as %s.", handle) }

// A profile, a line each.
const NoMatches = "No matches played yet."

// Marked returns a handle with the mark its player uses beside it, if they use one.
func Marked(handle string, mark arcade.Symbol) string {
	if mark == "" {
		return handle
	}
	return handle + " " + string(mark)
}

// Since says since when a player has been one.
func Since(day string) string { return "Since " + day }

// Balance is the player's own tickets, which their own profile alone shows.
func Balance(n int) string { return fmt.Sprintf("Tickets: %d", n) }

// Plays says how many matches of a game a player played and won.
func Plays(game string, matches int, won arcade.Count) string {
	noun := "matches"
	if matches == 1 {
		noun = "match"
	}
	of := ""
	switch {
	case !won.Sent:
		// An arcade from before it counted wins: the line as it was.
	case won.N == 0:
		of = ", none won"
	default:
		of = fmt.Sprintf(", %d won", won.N)
	}
	return fmt.Sprintf("Plays %s (%d %s%s)", game, matches, noun, of)
}

// Plan is a player's plan on their profile; what the arcade sent is cleaned by the caller.
func Plan(plan string) string { return "Plan: " + plan }

// The plan set or cleared.
const (
	PlanSet     = "Your plan is set."
	PlanCleared = "Your plan is cleared."
)

// The week's card.
const (
	NewCard = "A new card comes each Monday."
	NoCard  = "The arcade has no card this week."
)

// CardHead is the card's first line: its week, and how many of its boxes are punched.
func CardHead(c arcade.Card) string {
	have := 0
	for _, b := range c.Boxes {
		if b.Punched {
			have++
		}
	}
	return fmt.Sprintf("This week's card, %s to %s (UTC)   %d of %d", c.Week.Format("2 Jan"), c.Until.Format("2 Jan"), have, len(c.Boxes))
}

// Pays says what a box pays, once the arcade says it pays.
func Pays(n int) string { return fmt.Sprintf("Each box pays %s, once.", Tickets(n)) }

// The prize counter.
const (
	Traded       = "A prize cannot be traded back."
	Ask          = "Type yes to go on:"
	NotRedeemed  = "Nothing was redeemed."
	EmptyCounter = "The counter is empty for now."
)

// Tickets says a count of tickets in words.
func Tickets(n int) string {
	switch n {
	case 0:
		return "no tickets"
	case 1:
		return "1 ticket"
	}
	return fmt.Sprintf("%d tickets", n)
}

// Have says how many tickets the player has.
func Have(n int) string { return fmt.Sprintf("You have %s.", Tickets(n)) }

// Prize names a prize in a sentence, as the blue felt or the night owl title.
func Prize(kind, name string) string { return strings.ReplaceAll(name, "-", " ") + " " + kind }

// shelves are the headings of the kinds of prize tty1 knows.
var shelves = map[string]string{
	"mark":  "MARKS, beside your handle",
	"title": "TITLES, on your profile",
	"felt":  "FELTS, for breakshot's table",
	"cue":   "CUES, for breakshot",
}

// Shelf is the heading of a kind of prize on the counter; a kind tty1 does not know is headed by
// its name, and the game it is for.
func Shelf(kind, game string) string {
	if head, known := shelves[kind]; known {
		return head
	}
	head := strings.ToUpper(kind) + "S"
	if game != "" {
		head += ", for " + game
	}
	return head
}

// Costs says what a prize costs of the tickets the player has, before they say yes.
func Costs(kind, name string, price, have int) string {
	return fmt.Sprintf("The %s costs %d of your %s.", Prize(kind, name), price, Tickets(have))
}

// Dear says a prize costs more than the player has.
func Dear(kind, name string, price, have int) string {
	has := "none"
	if have > 0 {
		has = fmt.Sprint(have)
	}
	return fmt.Sprintf("The %s costs %s, and you have %s.", Prize(kind, name), Tickets(price), has)
}

// Short says the player no longer had the tickets when the arcade was asked.
func Short(kind, name string, price int) string {
	return fmt.Sprintf("The %s costs %s, and you no longer have them. Nothing was redeemed.", Prize(kind, name), Tickets(price))
}

// Repriced says the prize's price changed since the player saw it.
func Repriced(kind, name string) string {
	return fmt.Sprintf("The %s costs a different number of tickets now, so nothing was redeemed.", Prize(kind, name))
}

// Owned says a prize to redeem is the player's already.
func Owned(kind, name string) string {
	return fmt.Sprintf("The %s is already yours.", Prize(kind, name))
}

// NoPrize says the counter has no such prize.
func NoPrize(kind, name string) string {
	return fmt.Sprintf("The counter has no %s named %s.", kind, name)
}

// NotYours says a prize to use is not the player's yet.
func NotYours(kind, name string) string {
	return fmt.Sprintf("The %s is not yours yet.", Prize(kind, name))
}

// Redeemed says a prize is the player's now, and what they have left.
func Redeemed(kind, name string, left int) string {
	t := Tickets(left)
	return fmt.Sprintf("The %s is yours. %s%s left.", Prize(kind, name), strings.ToUpper(t[:1]), t[1:])
}

// Using says what the player uses now of a kind.
func Using(kind, name string) string {
	spaced := strings.ReplaceAll(name, "-", " ")
	switch {
	case kind == "mark" && name == "none":
		return "Your handle shows no mark now."
	case kind == "mark":
		return fmt.Sprintf("Your handle shows the %s mark now.", spaced)
	case kind == "title" && name == "none":
		return "Your profile shows no title now."
	case kind == "title":
		return fmt.Sprintf("Your profile shows the title %s now.", spaced)
	}
	return fmt.Sprintf("Your %s is %s from your next game.", kind, spaced)
}

// What a change that came to no answer cannot say was done, for Unsure.
const (
	WhetherMailed = "a code was sent"
	WhetherCode   = "the code worked"
	WhetherPlan   = "your plan changed"
	WhetherSpent  = "the tickets were spent"
)

// WhetherCreated is whether the account a sign-in was making was made.
func WhetherCreated(handle string) string { return "the account " + handle + " was created" }

// WhetherCard is whether the card was turned on or off: state is which.
func WhetherCard(state string) string { return "your card is " + state }

// WhetherUsed is whether the prize in use of a kind changed.
func WhetherUsed(kind string) string { return "your " + kind + " changed" }

// Unsure is what to say of a call that changes something at the arcade when it came to no answer
// of the arcade's: it may have reached the arcade and been done, whether tty1 was stopped, was cut
// off, or could not read what came back. Only a refusal of the arcade's own says that nothing was
// done; with none, tty1 says it cannot say whether.
func Unsure(err error, whether string) string {
	why := "The arcade did not answer, so tty1"
	switch {
	case errors.Is(err, context.Canceled):
		why = "tty1 was stopped before the arcade answered, so it"
	case errors.Is(err, arcade.ErrUnreachable):
		why = "The arcade could not be reached, so tty1"
	}
	return fmt.Sprintf("%s cannot say whether %s.", why, whether)
}
