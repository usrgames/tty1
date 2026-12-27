// Package cli is tty1's commands: ls, install, update, run, doctor and man, and those of the arcade
// (account.go): login, logout, whoami and account delete, which sign a player in and out, and who,
// profile, scores, card, prizes, redeem, use and plan, for a player signed in; and uninstall
// (uninstall.go), which removes tty1 and what it made. The first four are a few steps over the
// packages beside this one, in an order that matters: a release is checked before anything of it is
// unpacked, unpacked before anything of it is put in place, and put in place whole.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"
	"unicode"
	"unicode/utf8"

	"glonk.dev/engine"

	"usr.games/tty1/internal/arcade"
	"usr.games/tty1/internal/fetch"
	"usr.games/tty1/internal/floor"
	"usr.games/tty1/internal/release"
	"usr.games/tty1/internal/shelf"
	"usr.games/tty1/internal/unpack"
	"usr.games/tty1/internal/version"
)

// App is tty1, with everything it touches handed to it, so that a test can hand it a shelf in a
// temporary folder, a network that is one local server, and a studio made for the test.
type App struct {
	In       io.Reader // where the answers to login's questions are read from
	Out, Err io.Writer
	Shelf    shelf.Shelf
	Net      fetch.Client
	Signers  release.Signers
	Now      func() time.Time
	OS, Arch string // what this machine is, as a release names it: darwin, linux or windows, arm64 or amd64

	Version  string // this tty1's own version
	Released bool   // whether it was built by a release, and not by `go install` or by hand
	Self     string // the file of the running program, which an update replaces

	// PathKey is where Windows keeps this user's PATH, under their own key of the registry, for
	// uninstall to take tty1's folder out of. Empty, uninstall leaves PATH alone.
	PathKey string

	// Exec starts a game in this process's place, with env as its environment, so that the game
	// has the terminal to itself. It returns only if the game could not start.
	Exec func(program string, args, env []string) error
	// Child starts a game as Exec does but as a child of tty1's, for the floor, passes it each
	// signal sent on signals, and waits for it to end. It returns the game's exit status, or minus
	// the number of the signal that ended it; its error is one the game could not be started for.
	Child func(program string, args, env []string, signals <-chan os.Signal) (status int, err error)
	// Environ is this process's environment, which a program tty1 starts is given, and in which
	// uninstall finds the player's home folder.
	Environ []string

	// Relay is where a player signs in, such as https://relay.usr.games.
	Relay string

	// Probe asks the terminal tty1 is running in what it can do, as a game would at its start.
	Probe func() (engine.Terminal, error)

	// Speaker makes what plays the floor's sounds, for the floor on a terminal; the floor opens
	// the sound device once its sounds are on. getenv reads tty1's environment. Nil plays none.
	Speaker func(getenv func(string) string) floor.Speaker

	// Manual is tty1's own manual page, as it is written in man/tty1.1.
	Manual []byte

	prompter *prompter
	progress func(done, of int64) // told how much of a download has come, if set
}

// Names no game may have: they are the studio's own programs, which install another way. The
// studio signs these with the key it signs games with, so nothing but this list keeps one from
// being installed as a game: a program of the studio's that is no game is added here.
var reserved = map[string]bool{"tty1": true, "arcade": true, "relay": true}

// commands are tty1's own commands that a game's name could also be. Run takes them before any
// game, so a game of one of these names starts by tty1 run. A test holds this to Run.
var commands = map[string]bool{
	"help": true, "version": true, "ls": true, "install": true, "update": true, "run": true,
	"man": true, "doctor": true, "login": true, "logout": true, "whoami": true, "who": true,
	"profile": true, "scores": true, "card": true, "prizes": true, "redeem": true, "use": true,
	"plan": true, "account": true, "uninstall": true,
}

// atOnce is how many games ls asks about at the same time.
const atOnce = 8

// width is the most columns a line tty1 prints may take: 80, less one at each side.
const width = 78

const usage = `tty1 is the usr.games launcher: it brings the games home,
keeps them current, and starts them.

  tty1                    open the floor: walk the games and play them
  tty1 NAME [...]         play a game, bringing it home first if need be
  tty1 ls                 list the games
  tty1 install NAME       bring a game home
  tty1 update [NAME]      bring everything up to date, or one game
  tty1 run NAME [...]     start a game, as tty1 NAME does
  tty1 doctor             say what this terminal can do
  tty1 man [NAME]         show the manual page of a game, or this program's
  tty1 login              sign in to the arcade, with a code mailed to you
  tty1 logout             sign out
  tty1 whoami             say who is signed in
  tty1 account delete     delete your account, at once
  tty1 who                who is in the arcade now; --hide keeps you off it
  tty1 profile [HANDLE]   show a player's profile, or yours with your tickets
  tty1 scores GAME        today's best of a game, and your place
  tty1 card               this week's card; --off turns it off for you
  tty1 prizes             the prize counter, and your tickets
  tty1 redeem KIND NAME   trade tickets for a prize
  tty1 use KIND NAME      use a prize of yours, or the kind's default
  tty1 plan [TEXT]        show or set your plan, one line others see
  tty1 uninstall          remove tty1 and its games from this computer
  tty1 help [all]         show the commands to start with, or every one
  tty1 --version          say which tty1 this is

A release is checked against the studio's signature
before anything of it is unpacked.
`

// short is the help shown first: the five commands a new player needs, each line as usage has it,
// and where the rest is. A test holds it to usage. tty1 help all prints usage.
const short = `  tty1                    open the floor: walk the games and play them
  tty1 NAME [...]         play a game, bringing it home first if need be
  tty1 ls                 list the games
  tty1 login              sign in to the arcade, with a code mailed to you
  tty1 update [NAME]      bring everything up to date, or one game

tty1 help all shows every command, and tty1 man shows the manual page.
`

// Run does what the command line asks and returns the status to exit with: 0 when it was done,
// 1 when it could not be, 2 when the command line was not understood.
func (a *App) Run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		fmt.Fprint(a.Out, short)
		return 0
	}
	switch cmd, rest := args[0], args[1:]; cmd {
	case "help", "-h", "--help":
		// Anything else after it is passed over, as every tty1 before this one passed over all.
		if len(rest) == 1 && rest[0] == "all" {
			fmt.Fprint(a.Out, usage)
		} else {
			fmt.Fprint(a.Out, short)
		}
		return 0
	case "version", "--version":
		fmt.Fprintln(a.Out, "tty1", a.Version)
		return 0
	case "ls":
		if len(rest) != 0 {
			return a.misuse("tty1 ls takes nothing after it.")
		}
		return a.ls(ctx)
	case "install":
		if len(rest) != 1 {
			return a.misuse("tty1 install takes one game, as in: tty1 install rustwake.")
		}
		return a.status(a.install(ctx, rest[0], false))
	case "update":
		if len(rest) > 1 {
			return a.misuse("tty1 update takes one game, or none for everything.")
		}
		return a.update(ctx, rest)
	case "run":
		if len(rest) == 0 {
			return a.misuse("tty1 run takes a game, as in: tty1 run rustwake.")
		}
		return a.run(ctx, rest[0], rest[1:])
	case "man":
		if len(rest) > 1 {
			return a.misuse("tty1 man takes one game, or none for tty1's own page.")
		}
		return a.status(a.man(rest))
	case "doctor":
		if len(rest) != 0 {
			return a.misuse("tty1 doctor takes nothing after it.")
		}
		return a.doctor()
	case "login", "logout", "whoami":
		if len(rest) != 0 {
			return a.misuse("tty1 " + cmd + " takes nothing after it.")
		}
		do := map[string]func(context.Context) error{"login": a.login, "logout": a.logout, "whoami": a.whoami}[cmd]
		return a.status(do(ctx))
	case "who":
		if len(rest) > 1 || len(rest) == 1 && rest[0] != "--hide" && rest[0] != "--show" {
			return a.misuse("tty1 who takes --hide, --show, or nothing.")
		}
		return a.status(a.who(ctx, strings.Join(rest, "")))
	case "profile":
		if len(rest) > 1 {
			return a.misuse("tty1 profile takes one handle, or none for your own, as in: tty1 profile kyro.")
		}
		return a.status(a.profile(ctx, strings.Join(rest, "")))
	case "scores":
		if len(rest) != 1 || !fetch.Name(rest[0]) {
			return a.misuse("tty1 scores takes one game, as in: tty1 scores breakshot.")
		}
		return a.status(a.scores(ctx, rest[0]))
	case "card":
		if len(rest) > 1 || len(rest) == 1 && rest[0] != "--off" && rest[0] != "--on" {
			return a.misuse("tty1 card takes --off, --on, or nothing.")
		}
		return a.status(a.card(ctx, strings.Join(rest, "")))
	case "prizes":
		if len(rest) != 0 {
			return a.misuse("tty1 prizes takes nothing after it.")
		}
		return a.status(a.prizes(ctx))
	case "redeem", "use":
		// A name of two words is one prize: night owl is night-owl.
		if len(rest) < 2 || !arcade.Named(rest[0], strings.Join(rest[1:], "-")) {
			return a.misuse("tty1 " + cmd + " takes a kind and a name, as in: tty1 " + cmd + " felt blue. tty1 prizes lists them.")
		}
		do := map[string]func(context.Context, string, string) error{"redeem": a.redeem, "use": a.use}[cmd]
		return a.status(do(ctx, rest[0], strings.Join(rest[1:], "-")))
	case "plan":
		if len(rest) > 1 {
			return a.misuse(`tty1 plan takes one line, in quotes, as in: tty1 plan "practising the break".`)
		}
		return a.status(a.plan(ctx, rest))
	case "account":
		if len(rest) != 1 || rest[0] != "delete" {
			return a.misuse("tty1 account takes delete, as in: tty1 account delete.")
		}
		return a.status(a.deleteAccount(ctx))
	case "uninstall":
		if len(rest) != 0 {
			return a.misuse("tty1 uninstall takes nothing after it.")
		}
		return a.uninstall(ctx)
	default:
		// A command's own name is taken above, so it always wins over a game's.
		if fetch.Name(cmd) {
			return a.play(ctx, cmd, rest)
		}
		return a.misuse(fmt.Sprintf("tty1 does not know %q.", cmd))
	}
}

func (a *App) misuse(what string) int {
	fmt.Fprintln(a.Err, fit(what))
	fmt.Fprintln(a.Err, "tty1 help all shows what it can do.")
	return 2
}

// status prints why something could not be done, if it could not, and returns the exit status.
func (a *App) status(err error) int {
	if err != nil {
		fmt.Fprintln(a.Err, printed(err))
		return 1
	}
	return 0
}

// printed is an error as tty1 prints it: as words, a whole sentence, in lines that fit. An error can
// carry what the network said, the name in a certificate or the address of a redirect, and it
// goes to a terminal as words, like everything else that was fetched. What another package says
// may end without a full stop, and gets one.
func printed(err error) string {
	return fit(strings.TrimRight(Clean(err.Error()), ".") + ".")
}

// fit breaks s into lines of width columns at most: after a sentence where one ends in time, else
// between words. A word longer than a line is left whole, since cutting it would change it.
func fit(s string) string {
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		for utf8.RuneCountInString(line) > width {
			cut, sentence, col := 0, 0, 0
			for i, r := range line {
				if col > width {
					break
				}
				if r == ' ' {
					cut = i
					if i > 0 && line[i-1] == '.' {
						sentence = i
					}
				}
				col++
			}
			if sentence > 0 {
				cut = sentence
			}
			if cut == 0 {
				break
			}
			lines = append(lines, line[:cut])
			line = strings.TrimLeft(line[cut:], " ")
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// installed returns the installed games whose folders have a game's name. A folder of any other
// name on the shelf was not put there by tty1, and is neither printed nor asked about.
func (a *App) installed() []string {
	var names []string
	for _, name := range a.Shelf.Installed() {
		if fetch.Name(name) {
			names = append(names, name)
		}
	}
	return names
}

// newest asks for a program's newest release and checks it. The manifest it returns is one the
// studio signed for that program, as of now, and the bytes are the manifest as it was signed.
// What it says names called, the game the program was asked for by.
func (a *App) newest(ctx context.Context, program, called string) (release.Manifest, version.V, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	raw, sig, err := a.Net.Newest(ctx, program)
	if err != nil {
		return release.Manifest{}, version.V{}, nil, err
	}
	m, err := a.Signers.Newest(raw, sig, program, a.Now())
	if err != nil {
		return release.Manifest{}, version.V{}, nil, fmt.Errorf("The newest release of %s does not check out, so nothing of it was touched: %w.", called, err)
	}
	v, err := version.Parse(m.Version)
	if err != nil {
		return release.Manifest{}, version.V{}, nil, fmt.Errorf("The newest release of %s: %w.", called, err)
	}
	return m, v, raw, nil
}

func (a *App) ls(ctx context.Context) int {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	games, all, err := a.Net.Games(ctx)
	if err != nil {
		// With no list, what is installed is still worth showing: that needs no network.
		fmt.Fprintln(a.Err, printed(fmt.Errorf("The list of games could not be read: %w.", err)))
		installed := a.installed()
		if len(installed) == 0 {
			return 1
		}
		fmt.Fprintln(a.Err, "Here is what is installed.")
		for _, name := range installed {
			games = append(games, fetch.Game{Name: name})
		}
	}
	rows, refused := usable(games, all)
	for _, name := range refused {
		fmt.Fprintln(a.Err, fit(Clean(fmt.Sprintf("The list of games has a row tty1 cannot use, %q, so it is left out.", name))))
	}
	lines, _ := a.lines(games, rows)

	// Signed in, a row also says how today goes: its best, the player's own, and their stamps.
	var session arcade.Session
	var stamps arcade.Stamps
	var today [][3]string
	if s, ok, err := a.signedIn(); err == nil && ok && len(rows) > 0 {
		session, today = s, make([][3]string, len(lines))
		// An arcade from before stamps answers with none, and that is no failure.
		stamps, _ = a.client(s.Relay).Stamps(ctx, s.Token)
	}

	// A program's newest release is asked for once, however many rows it has. All are asked
	// at once: a slow answer for one holds up none.
	first := map[string]int{}
	for i, l := range lines {
		if _, ok := first[l.Program]; !ok {
			first[l.Program] = i
		}
	}
	states := make([]string, len(lines))
	slots := make(chan struct{}, atOnce)
	var wg sync.WaitGroup
	for i, l := range lines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// A few at a time: the list decides how many games there are, and it is not trusted.
			slots <- struct{}{}
			defer func() { <-slots }()
			if first[l.Program] == i {
				states[i] = a.state(ctx, l.Program)
			}
			if today != nil {
				today[i] = a.today(ctx, session, l.Name, stamps)
			}
		}()
	}
	wg.Wait()

	// A column left empty in every row takes no room: its cells end in a vertical tab, which is
	// what the writer discards, and its heading is left empty with them. With no list, that is
	// PLAYERS; signed out, or with an arcade that answered nothing, today's.
	var table strings.Builder
	w := tabwriter.NewWriter(&table, 0, 0, 2, ' ', tabwriter.DiscardEmptyColumns)
	filled := func(cell func(fetch.Row) string) bool {
		return slices.ContainsFunc(lines, func(l fetch.Row) bool { return Clean(cell(l)) != "" })
	}
	if len(lines) > 0 {
		head := "GAME\t"
		if filled(func(l fetch.Row) string { return l.Players }) {
			head += "PLAYERS"
		}
		head += "\vHOME\t"
		for c, name := range []string{"BEST", "YOURS", "STAMPS"} {
			if slices.ContainsFunc(today, func(cells [3]string) bool { return cells[c] != "" }) {
				head += name
			}
			if today != nil {
				head += "\v"
			}
		}
		if filled(func(l fetch.Row) string { return l.Blurb }) {
			head += "ABOUT"
		}
		fmt.Fprintln(w, head)
	}
	for i, l := range lines {
		// The list is the site's word, not the studio's signature: it is printed as words only.
		line := l.Name + "(6)\t" + Clean(l.Players) + "\v" + Clean(states[first[l.Program]]) + "\t"
		if today != nil {
			line += strings.Join(today[i][:], "\v") + "\v"
		}
		fmt.Fprintln(w, line+Clean(l.Blurb))
	}
	w.Flush()
	// A row with nothing after a column is not padded out to the next.
	for line := range strings.Lines(table.String()) {
		fmt.Fprintln(a.Out, strings.TrimRight(line, " \n"))
	}
	if len(lines) == 0 {
		fmt.Fprintln(a.Out, "No games are listed yet.")
	}
	return 0
}

// lines returns a line for each row of the list, then for each program no row is of, which is
// every program of a list that gives no rows, then for each game installed that the list does not
// give. The first listed of them are the list's.
func (a *App) lines(games []fetch.Game, rows []fetch.Row) (lines []fetch.Row, listed int) {
	lines = slices.Clone(rows)
	held := map[string]bool{}
	for _, r := range rows {
		held[r.Program] = true
	}
	given := map[string]bool{}
	for _, g := range games {
		given[g.Name] = true
		if !held[g.Name] {
			lines = append(lines, fetch.Row{Name: g.Name, Program: g.Name, Players: g.Players, Blurb: g.Blurb})
		}
	}
	listed = len(lines)
	for _, name := range a.installed() {
		if !given[name] {
			lines = append(lines, fetch.Row{Name: name, Program: name, Blurb: "(no longer on the list)"})
		}
	}
	return lines, listed
}

// usable returns the rows of the site's list that tty1 can use, in the list's order, and the names
// of those it cannot. A row is a game and the program that holds it, which the list must also
// give; a game may not take the name of another program, nor of one of the studio's own.
func usable(games []fetch.Game, rows []fetch.Row) (kept []fetch.Row, refused []string) {
	programs := map[string]bool{}
	for _, g := range games {
		programs[g.Name] = true
	}
	seen := map[string]bool{}
	for _, r := range rows {
		if !fetch.Name(r.Name) || reserved[r.Name] || seen[r.Name] || !programs[r.Program] || reserved[r.Program] || r.Name != r.Program && programs[r.Name] {
			refused = append(refused, r.Name)
			continue
		}
		seen[r.Name] = true
		kept = append(kept, r)
	}
	return kept, refused
}

// today returns what a row adds for a signed-in player: today's best of its game, the player's
// own, and their stamps. What the arcade does not answer is left empty, and is no failure.
func (a *App) today(ctx context.Context, s arcade.Session, game string, stamps arcade.Stamps) [3]string {
	cells := [3]string{2: stamps.Marks(game)}
	if b, err := a.client(s.Relay).Scores(ctx, s.Token, game); err == nil {
		if len(b.Board) > 0 {
			cells[0] = fmt.Sprint(b.Board[0].Score)
		}
		if b.You != nil {
			cells[1] = fmt.Sprint(b.You.Score)
		}
	}
	return cells
}

// home returns the installed program a game's name starts, with no network: the program of that
// name, or the one whose rows, kept beside it, hold the name.
func (a *App) home(name string) (string, bool) {
	if _, ok := a.Shelf.Program(name); ok {
		return name, true
	}
	return a.Shelf.Row(name)
}

// listedHome returns the installed program a game's name starts as home does, but as the list
// says: a game the list gives as a program of its own starts that program alone, whatever rows the
// shelf kept, so that a game moved out of a program never starts the program's old copy.
func (a *App) listedHome(name string, games []fetch.Game) (string, bool) {
	program, ok := a.home(name)
	if ok && program != name && gives(games, name) {
		return "", false
	}
	return program, ok
}

// gives reports whether the list gives a game as a program of its own.
func gives(games []fetch.Game, name string) bool {
	return slices.ContainsFunc(games, func(g fetch.Game) bool { return g.Name == name })
}

// state says in a few words whether a program's games are home, and whether a newer release is
// out. It names no version: a game of a program's has the program's, which each of its rows
// would repeat.
func (a *App) state(ctx context.Context, name string) string {
	have, installed := a.Shelf.Version(name)
	_, newest, _, err := a.newest(ctx, name, name)
	switch {
	case errors.Is(err, fetch.ErrNoRelease) && installed:
		return "yes"
	case errors.Is(err, fetch.ErrNoRelease):
		return "no release yet"
	case err != nil && installed:
		return "yes, newest unknown"
	case err != nil:
		return "no, newest unknown"
	case !installed:
		return "no"
	}
	if old, perr := version.Parse(have); perr == nil && newest.Compare(old) > 0 {
		return "yes, a newer one is out"
	}
	return "yes"
}

// install brings a game's newest release home. With mustHave it is an update: a game that is
// not installed is not brought home by being asked to be kept current.
func (a *App) install(ctx context.Context, name string, mustHave bool) error {
	if err := refused(name); err != nil {
		return err // before the list is asked for
	}
	games, all, unlisted := a.games(ctx)
	return a.bring(ctx, name, mustHave, a.Out, games, all, unlisted)
}

// refused says why a name can be no game's: one that cannot be a program's, or one of the studio's
// own programs, which install another way.
func refused(name string) error {
	switch {
	case !fetch.Name(name):
		return fmt.Errorf("%q is not the name of a game. tty1 ls lists them.", name)
	case reserved[name]:
		return fmt.Errorf("%s is not a game. tty1 update keeps tty1 itself current.", name)
	}
	return nil
}

// rowWait is as long as a game home as another program's row waits on the list before its row
// starts it: the list may give it as a program of its own now, and a slow list must not hold a
// game that is home.
const rowWait = 3 * time.Second

// games reads the site's list of games, waiting no longer than a list may take.
func (a *App) games(ctx context.Context) ([]fetch.Game, []fetch.Row, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return a.Net.Games(ctx)
}

// bring brings a game's newest release home, as the list given says, or with no list, which
// unlisted says why, as the shelf does. A game of a program's brings the program, and its rows are
// kept beside it. Every line names the game asked for, never the program that holds it. What came
// of it is told to said; that a download starts is told to the player always, since it may be long.
func (a *App) bring(ctx context.Context, name string, mustHave bool, said io.Writer, games []fetch.Game, all []fetch.Row, unlisted error) error {
	if err := refused(name); err != nil {
		return err
	}
	rows, _ := usable(games, all)
	// The list says which program holds a game, and a game it gives is its own program, whatever
	// the shelf held; with no list, the rows on the shelf say.
	program := name
	if _, ok := a.Shelf.Program(name); !ok && !gives(games, name) {
		if p, ok := a.Shelf.Row(name); ok {
			program = p
		}
		for _, r := range rows {
			if r.Name == name {
				program = r.Program
			}
		}
	}
	// What the list says the program holds, or with no list what it held already.
	held := a.Shelf.Rows(program)
	if unlisted == nil {
		held = nil
		for _, r := range rows {
			if r.Program == program && r.Name != program {
				held = append(held, r.Name)
			}
		}
	}
	keep := func() error {
		if err := a.Shelf.SetRows(program, held); err != nil {
			return fmt.Errorf("tty1 could not note that %s is home: %w.", name, err)
		}
		return nil
	}

	have, installed := a.Shelf.Version(program)
	if mustHave && !installed {
		return fmt.Errorf("%s is not installed. tty1 install %s brings it home.", name, name)
	}
	m, newest, raw, err := a.newest(ctx, program, name)
	if errors.Is(err, fetch.ErrNoRelease) {
		return fmt.Errorf("%s has no release yet, so there is nothing to bring home.", name)
	}
	if err != nil {
		return err
	}
	// The release repository says which release is newest; the site's list says too, so that an
	// older release put in its place is refused on a first install as on an update.
	if unlisted != nil {
		fmt.Fprintln(a.Err, printed(fmt.Errorf("tty1 could not read the list of games, so it could not check that %s %s is the newest release: %w.", name, newest, unlisted)))
	}
	for _, g := range games {
		if floor, err := version.Parse(g.Version); g.Name == program && err == nil && newest.Compare(floor) < 0 {
			return fmt.Errorf("The newest release of %s is %s, older than the %s the list of games names: tty1 does not go back, and left it as it is.", name, newest, floor)
		}
	}
	if installed {
		old, err := version.Parse(have)
		switch {
		case err != nil:
			// What is on the shelf cannot be placed: the newest release replaces it.
		case newest.Compare(old) < 0:
			// An older release where the newest should be is what a release put back looks like.
			return fmt.Errorf("The newest release of %s is %s, older than the %s installed: tty1 does not go back, and left it as it is.", name, newest, have)
		case newest.Compare(old) == 0:
			fmt.Fprintf(said, "%s %s is already here.\n", name, have)
			return keep()
		}
	}

	// On the standard error, so that it is never part of what a game started next prints.
	fmt.Fprintf(a.Err, "Bringing %s home...\n", name)
	stage, err := a.fetch(ctx, program, name, m)
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := a.Shelf.Put(program, stage, raw); err != nil {
		return fmt.Errorf("%s %s could not be put in place: %w.", name, newest, err)
	}
	if installed {
		fmt.Fprintf(said, "%s is now %s, up from %s.\n", name, newest, Clean(have))
	} else {
		how := name
		if commands[name] {
			how = "run " + name
		}
		fmt.Fprintf(said, "%s is home. Start it with: tty1 %s\n", name, how)
	}
	return keep()
}

// fetch downloads the archive of a checked release of a program for this machine and unpacks it
// into a new folder, which it returns for the caller to put in place and to remove. The order is
// the whole point: the archive is first read to its end into a file while its size and hash are
// checked against the manifest, and only an archive that passed is unpacked. What it says names
// called, the game the program was asked for by.
func (a *App) fetch(ctx context.Context, program, called string, m release.Manifest) (string, error) {
	file, ok := m.For(a.OS, a.Arch)
	if !ok {
		return "", fmt.Errorf("%s %s has no build for %s on %s.", called, m.Version, a.OS, a.Arch)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	stage, err := a.Shelf.Stage()
	if err != nil {
		return "", err
	}
	done := false
	defer func() {
		if !done {
			os.RemoveAll(stage)
		}
	}()

	// Beside the folder, not in it: the archive is no part of what is installed.
	archive, err := os.CreateTemp(filepath.Dir(stage), "archive-")
	if err != nil {
		return "", err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()

	body, err := a.Net.File(ctx, program, m.Version, file.Name)
	if err != nil {
		return "", err
	}
	var got io.Reader = body
	if a.progress != nil {
		a.progress(0, file.Size)
		got = &told{r: body, of: file.Size, tell: a.progress}
	}
	err = m.Check(file.Name, io.TeeReader(got, archive))
	body.Close()
	if err != nil {
		return "", fmt.Errorf("%s %s was not installed: what was downloaded is not what the release names: %w.", called, m.Version, err)
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	if _, err := unpack.Into(stage, archive); err != nil {
		return "", fmt.Errorf("%s %s was not installed: %w.", called, m.Version, err)
	}
	done = true
	return stage, nil
}

func (a *App) update(ctx context.Context, rest []string) int {
	if len(rest) == 1 {
		return a.status(a.install(ctx, rest[0], true))
	}
	failed := false
	for _, name := range a.installed() {
		if a.status(a.install(ctx, name, true)) != 0 {
			failed = true
		}
	}
	if a.status(a.updateSelf(ctx)) != 0 {
		failed = true
	}
	if failed {
		return 1
	}
	return 0
}

// updateSelf replaces the running tty1 with its newest release. The new program is checked and
// unpacked like a game, written out beside the old one, run once to see that it starts, and moved
// into its place, in one step but on Windows (replace): at no moment is there half a tty1.
func (a *App) updateSelf(ctx context.Context) error {
	if !a.Released {
		// The command on a line of its own, whole, so that it can be copied as it is.
		fmt.Fprintln(a.Out, fit(fmt.Sprintf("This tty1 (%s) was not installed from a release, so it does not replace itself. Update it the way you got it, such as:", Clean(a.Version))))
		fmt.Fprintln(a.Out, "go install usr.games/tty1@latest")
		return nil
	}
	current, err := version.Parse(a.Version)
	if err != nil {
		return fmt.Errorf("tty1 cannot tell its own version, %q, so it will not replace itself.", a.Version)
	}
	m, newest, _, err := a.newest(ctx, "tty1", "tty1")
	// This tty1 came from a release, so an answer of no release at all is the answer that is wrong.
	if errors.Is(err, fetch.ErrNoRelease) {
		return errors.New("GitHub answered that tty1 has no release, though this one came from a release: tty1 left itself as it is, so try again later.")
	}
	if err != nil {
		return err
	}
	switch c := newest.Compare(current); {
	case c < 0:
		return fmt.Errorf("The newest release of tty1 is %s, older than this %s: tty1 does not go back, and left itself as it is.", newest, current)
	case c == 0:
		fmt.Fprintf(a.Out, "tty1 %s is current.\n", current)
		return nil
	}
	stage, err := a.fetch(ctx, "tty1", "tty1", m)
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	program, err := os.ReadFile(filepath.Join(stage, shelf.File("tty1")))
	if err != nil {
		return fmt.Errorf("tty1 %s was not installed: its archive holds no tty1.", newest)
	}
	// A new file of a name nobody could have guessed, never one that may already be there: a
	// link left beside tty1 would otherwise be written through, and tty1 would become that link.
	beside, err := os.CreateTemp(filepath.Dir(a.Self), shelf.File(".tty1-new-*"))
	if err != nil {
		return fmt.Errorf("tty1 could not write beside itself, at %s, so it left itself as it is: %w.", a.Self, err)
	}
	defer os.Remove(beside.Name())
	_, err = beside.Write(program)
	if cerr := beside.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(beside.Name(), 0o755)
	}
	if err == nil && !a.runs(ctx, beside.Name(), m.Version) {
		// Stopped while it ran, as by Ctrl-C, it was not found wanting: tty1 was stopped.
		if err = ctx.Err(); err == nil {
			return fmt.Errorf("tty1 %s does not run on this machine, so tty1 left itself as it is.", newest)
		}
	}
	if err == nil {
		err = replace(beside.Name(), a.Self)
	}
	// On Windows, neither the new one nor the old could be moved in.
	if _, gone := os.Lstat(a.Self); a.OS == "windows" && err != nil && errors.Is(gone, fs.ErrNotExist) {
		return fmt.Errorf("tty1 could not replace itself, and is gone from %s: %w. Install it again.", a.Self, err)
	}
	if err != nil {
		return fmt.Errorf("tty1 could not replace itself at %s, so it left itself as it is: %w.", a.Self, err)
	}
	fmt.Fprintf(a.Out, "tty1 is now %s, up from %s.\n", newest, current)
	return nil
}

// runs says whether the program at path starts on this machine within 10 seconds and says it is
// tty1 at version, asked only that. A release this machine cannot run, such as one built for a C
// library it lacks, would otherwise replace a tty1 that runs with none, and none to update with.
// It is given tty1's own environment, as it will be: what the system's loader reads is in it.
func (a *App) runs(ctx context.Context, path, version string) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Env = a.Environ
	cmd.WaitDelay = time.Second // a process it left behind holding its output does not hold tty1
	said, err := cmd.Output()
	return err == nil && slices.Contains(strings.Fields(string(said)), version)
}

// play starts a game by its name alone, as tty1 run does. It is the way in that tty1 NAME takes
// and tty1 run does not, so what plays before a game started by its name alone goes here. A word
// that names no game is a command line tty1 does not understand.
func (a *App) play(ctx context.Context, name string, args []string) int {
	program, err := a.ready(ctx, name)
	if errors.As(err, new(notAGame)) {
		return a.misuse(fmt.Sprintf("tty1 does not know %q.", name))
	}
	// With no list, a word may be a game or a slip of the fingers: it is not taken for a game.
	if errors.As(err, new(noList)) {
		return a.misuse(fmt.Sprintf("tty1 does not know %q: the list of games could not be read.", name))
	}
	if err != nil {
		return a.status(err)
	}
	// A game named with arguments starts as tty1 run starts it: what it prints, its help or a bad
	// flag, reaches the terminal as the player has it.
	if len(args) == 0 {
		t, slow, ok, end := a.carded()
		if end != 0 {
			return 128 + int(end) // as the signal would have ended tty1, with the terminal back as it was
		}
		if ok {
			return a.onCard(ctx, t, slow, name, program)
		}
	}
	return a.status(a.start(ctx, name, program, args, nil))
}

// run starts a game named after tty1 run: what plays before a game by its name alone does not.
func (a *App) run(ctx context.Context, name string, args []string) int {
	program, err := a.ready(ctx, name)
	if err != nil {
		return a.status(err)
	}
	return a.status(a.start(ctx, name, program, args, nil))
}

// notAGame is why a name starts nothing when no game has it.
type notAGame struct{ error }

// noList is why a name that is not home starts nothing when the list of games cannot be read.
type noList struct{ error }

// ready returns the installed program that starts a game, bringing it home first if it is not.
// Only a game the site's list names is brought home, so a word nothing names downloads nothing;
// with no list, nothing is brought home. A game home only as a row of another program is asked of
// the list first, which may give it as a program of its own now; with no list, or none within
// rowWait, the row starts it.
func (a *App) ready(ctx context.Context, name string) (string, error) {
	if err := refused(name); err != nil {
		return "", notAGame{err}
	}
	program, home := a.home(name)
	if home && program == name {
		return program, nil
	}
	wait, cancel := ctx, func() {}
	if home {
		wait, cancel = context.WithTimeout(ctx, rowWait)
	}
	games, all, err := a.games(wait)
	cancel()
	switch {
	case ctx.Err() != nil:
		return "", errStopped // stopped while it waited, as by Ctrl-C: nothing starts
	case home && (err != nil || !gives(games, name)):
		return program, nil
	case err != nil:
		return "", noList{fmt.Errorf("The list of games could not be read, so %s was not brought home: %w.", name, err)}
	}
	rows, _ := usable(games, all)
	if !gives(games, name) && !slices.ContainsFunc(rows, func(r fetch.Row) bool { return r.Name == name }) {
		return "", notAGame{fmt.Errorf("%q is not the name of a game. tty1 ls lists them.", name)}
	}
	// Brought home in silence but for the download: the game starts next, which says the rest.
	if err := a.bring(ctx, name, false, io.Discard, games, all, nil); err != nil {
		if !home || ctx.Err() != nil {
			return "", err
		}
		// The list moved it into a program of its own that could not come home: the list is not
		// trusted to stop a game that is home, so the row starts it, as it did before the move.
		fmt.Fprintln(a.Err, printed(err))
		fmt.Fprintf(a.Err, "The copy of %s already here starts instead.\n", name)
		return program, nil
	}
	// The list named it and it is home now, with its rows kept beside its program.
	program, _ = a.home(name)
	return program, nil
}

// start starts an installed game in tty1's place: its program, opened at the game. A game whose
// card asked for its token already is handed that one; otherwise it is asked for here, and what
// is to be said of it is printed first.
func (a *App) start(ctx context.Context, name, program string, args []string, g *grant) error {
	if program != name {
		// A game of a program's starts the program at that game. Its name goes last, since a
		// program reads its flags before it.
		args = append(slices.Clone(args), name)
	}
	path, _ := a.Shelf.Program(program)
	// A game is given a token for playing, and what its player uses, only as tty1 just had
	// them, never as it inherited them; and that it was started from the floor only by the floor.
	var env []string
	for _, kv := range a.Environ {
		if !strings.HasPrefix(kv, "TTY1_PLAY=") && !strings.HasPrefix(kv, "TTY1_RELAY=") && !strings.HasPrefix(kv, "TTY1_USES=") && !strings.HasPrefix(kv, "TTY1_FLOOR=") {
			env = append(env, kv)
		}
	}
	if g == nil {
		got := a.playing(ctx, name)
		for _, notice := range got.said {
			fmt.Fprintln(a.Err, notice)
		}
		g = &got
	}
	if g.token != "" {
		env = append(env, "TTY1_PLAY="+g.token, "TTY1_RELAY="+g.relay)
		if g.uses != "" {
			env = append(env, "TTY1_USES="+g.uses)
		}
	}
	// Lit on the floor for the rest of the arcade's day. A note that cannot be written only
	// leaves it unlit, which is no reason not to play.
	_ = floor.Started(a.Shelf.Dir(), name, a.Now())
	if err := a.Exec(path, append([]string{program}, args...), env); err != nil {
		return fmt.Errorf("%s could not be started: %w.", name, err)
	}
	return nil
}

// Clean returns s with nothing in it that could move a terminal's cursor or change its colours:
// what a server says is printed for a person, and must stay words.
func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		// Every control character, the ones above 0x7f among them, which some terminals take
		// as the start of a command just as they take ESC. And the marks that turn the
		// direction of text around, or break a line, which let words be shown as other words.
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029' {
			return -1
		}
		return r
	}, s)
}
