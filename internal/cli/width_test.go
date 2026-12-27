package cli

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"usr.games/tty1/internal/arcade"
	"usr.games/tty1/internal/fetch"
	"usr.games/tty1/internal/words"
)

// The longest real value of each thing a line of tty1's is made from, by the expression that
// gives it in the code. A game's and a handle's name are as long as a name may be: 16 letters. A
// new expression in a line has to be added here, so that no line goes unmeasured.
var longest = map[string]string{
	// games, and what is said of them
	"name": strings.Repeat("g", 16), "called": strings.Repeat("g", 16), "cmd": strings.Repeat("g", 16),
	"how":  "run " + strings.Repeat("g", 16),
	"game": strings.Repeat("g", 16), "p.Game": strings.Repeat("g", 16), "program": strings.Repeat("g", 16),
	"b.Game": strings.Repeat("g", 16), "b.Stamp": "played",
	// versions: a release's, and tty1's own as go install stamps it
	"newest": "v10.10.10-rc.10", "floor": "v10.10.10-rc.10", "have": "v10.10.10-rc.10",
	"current": "v10.10.10-rc.10", "m.Version": "v10.10.10-rc.10",
	"a.Version": "v0.0.0-20261209123456-abcdef123456",
	"a.OS":      "darwin", "a.Arch": "arm64",
	// where things are
	"a.Self": "/home/someone/.local/bin/tty1", "page": "/home/someone/.local/share/tty1/games/gggggggggggggggg/gggggggggggggggg.6",
	"a.Shelf.Session()": "/home/someone/.local/share/tty1/session.json", "dir": "/home/someone/.local/share/tty1",
	"file": "/home/someone/.config/fish/config.fish", "thing": "/home/someone/.local/share/tty1/games/gggggggggggggggg", "err.Error()": "read-only file system",
	"stays":   "tty1 itself, at /home/someone/.local/bin/tty1, was not installed from a release,\nso it stays. Remove it the way you got it.",
	"s.Relay": "https://relay.usr.games", "a.Relay": "https://relay.usr.games",
	// what is left to delete on Windows
	"remains": "folder", "at": `C:\Users\someone\AppData\Local\Programs\tty1\tty1.exe`,
	// what went wrong, as another package or the arcade says it
	"err":       "relay.usr.games could not be reached: dial tcp: lookup relay.usr.games: no such host",
	"unlisted":  "usr.games could not be reached: dial tcp: lookup usr.games: no such host",
	"said(err)": "No code is waiting for that email, or it ended; ask for a new one.",
	"status":    "255", // a game's exit status
	"look":      "If not, it ends by itself after 180 days unused.",
	`a.changed(told, "the session ended at the arcade too", "If not, it ends by itself after 180 days unused.").Error()`: "tty1 was stopped before the arcade answered, so it cannot say whether the session ended at the arcade too. If not, it ends by itself after 180 days unused.",
	// what tty1 logout says, the longest of its three: the logout tests hold the others word for word
	"said": "Signed out here. tty1 was stopped before the arcade answered, so it cannot say whether the session ended at the arcade too. If not, it ends by itself after 180 days unused.",
	// players
	"s.Handle": strings.Repeat("h", 16), "handle": strings.Repeat("h", 16),
	"p.Title": "corner pocket", "where": "in the lobby", "p.Plan": strings.Repeat("plan ", 16),
	// boards and the card
	"b.Day": "2026-12-09", "wide": "18", "p.Rank": "9999", "p.Score": "99999", "mark": "  you",
	// the counter
	"shows": "★", "price": "1500", "state": "  yours, in use", "kind": "title", "what": "The corner pocket title",
	"question": "Type " + strings.Repeat("h", 16) + " to go on:",
	"usage":    usage, "short": short,
	// what package words says, given the longest of what it is given
	"words.SigningAt(a.Relay)":                              words.SigningAt("https://relay.usr.games"),
	"words.SignedIn(signed.Handle)":                         words.SignedIn(strings.Repeat("h", 16)),
	"words.Already(s.Handle)":                               words.Already(strings.Repeat("h", 16)),
	"words.Already(kept.Handle)":                            words.Already(strings.Repeat("h", 16)),
	"words.Marked(p.Handle, p.Mark)":                        words.Marked(strings.Repeat("h", 16), "★"),
	"words.Since(p.Since)":                                  words.Since("2026-11-29"),
	"words.Balance(*p.Tickets)":                             words.Balance(99999),
	"words.Plays(g.Game, g.Matches, g.Won)":                 words.Plays(strings.Repeat("g", 16), 9999, arcade.Count{N: 9999, Sent: true}),
	"words.Plan(Clean(p.Plan))":                             words.Plan(strings.Repeat("plan ", 16)),
	"words.CardHead(card)":                                  words.CardHead(longCard()),
	"words.Pays(card.Pays.N)":                               words.Pays(99999),
	"words.Have(c.Tickets)":                                 words.Have(99999),
	"words.Shelf(kind, p.Game)":                             words.Shelf("felt", ""),
	"words.NoPrize(kind, name)":                             words.NoPrize("title", strings.Repeat("g", 16)),
	"words.Owned(kind, name)":                               words.Owned("title", "corner-pocket"),
	"words.Dear(kind, name, prize.Price, counter.Tickets)":  words.Dear("title", "corner-pocket", 99999, 99998),
	"words.Costs(kind, name, prize.Price, counter.Tickets)": words.Costs("title", "corner-pocket", 99999, 99999),
	"words.Short(kind, name, prize.Price)":                  words.Short("title", "corner-pocket", 99999),
	"words.Repriced(kind, name)":                            words.Repriced("title", "corner-pocket"),
	"words.Redeemed(kind, name, left)":                      words.Redeemed("title", "corner-pocket", 99999),
	"words.NotYours(kind, name)":                            words.NotYours("title", "corner-pocket"),
	"words.Using(kind, name)":                               words.Using("title", "corner-pocket"),
	"words.Unsure(err, whether)":                            words.Unsure(context.Canceled, "the session ended at the arcade too"),
}

// longCard is a card with every box punched, of the most boxes a week has.
func longCard() arcade.Card {
	boxes := make([]arcade.Box, 10)
	for i := range boxes {
		boxes[i].Punched = true
	}
	return arcade.Card{Week: time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC), Until: time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC), Boxes: boxes}
}

// The lines not measured, by their file and how their call begins, and why.
var unmeasured = []struct{ file, call, why string }{
	{"cli.go", "fmt.Fprintln(w, ", "ls's table: its rows carry the site's blurbs, which run past a line"},
	{"cli.go", "fmt.Fprintln(a.Out, strings.TrimRight(line", "ls's table, as it is printed"},
	{"doctor.go", `fmt.Fprintf(w, "%s\t%s\t%s\n", title`, "doctor's rows, held to the words of the site's /terminals"},
	{"cli.go", "fmt.Fprintln(a.Err, notice)", "the guest notice before a game, wider than a line as it always was; on a card it is wrapped to the card"},
}

// TestEveryLineFits holds every line tty1 prints to 78 columns: the help, and each line the code
// in this package writes, rendered with the longest real value of each of its parts. An error is
// measured as tty1 prints it, through printed.
func TestEveryLineFits(t *testing.T) {
	for _, line := range strings.Split(usage+short, "\n") {
		if n := utf8.RuneCountInString(line); n > width {
			t.Errorf("the help's line %q is %d columns", line, n)
		}
	}
	// A misuse is measured below as misuse prints it, through fit; these hold misuse to that.
	w := newWorld(t)
	for _, args := range [][]string{{"redeem"}, {"use", "felt"}, {"plan", "a", "b"}, {"profile", "a", "b"}} {
		_, out, errs := w.run(args...)
		for _, line := range strings.Split(out+errs, "\n") {
			if n := utf8.RuneCountInString(line); n > width {
				t.Errorf("%v: a line of %d columns: %q", args, n, line)
			}
		}
	}
	// The misuse for a name with no list is one line, for the longest name.
	w.app.Net.Site, w.app.Net.Releases = "http://127.0.0.1:9", "http://127.0.0.1:9"
	if status, _, errs := w.run(strings.Repeat("g", 16)); status != 2 || strings.Count(errs, "\n") != 2 {
		t.Errorf("a 16-letter name with no list = %d %q, want two lines: the misuse and the pointer to the help", status, errs)
	}
	measured := 0
	lines(t, func(where string, fn string, call *ast.CallExpr, render func(ast.Expr) string) {
		var said string
		switch fn {
		case "fmt.Fprintf":
			said = render(&ast.CallExpr{Fun: ast.NewIdent("fmt.Sprintf"), Args: call.Args[1:]})
		case "fmt.Fprintln", "fmt.Fprint":
			var parts []string
			for _, a := range call.Args[1:] {
				parts = append(parts, render(a))
			}
			said = strings.Join(parts, " ")
		case "a.misuse":
			said = fit(render(call.Args[0]))
		case "fmt.Errorf", "errors.New":
			said = printed(errors.New(render(call)))
		}
		measured++
		// A table's columns are parted by two spaces.
		for _, line := range strings.Split(strings.ReplaceAll(said, "\t", "  "), "\n") {
			if n := utf8.RuneCountInString(line); n > width {
				t.Errorf("%s: a line of %d columns: %q", where, n, line)
			}
		}
	})
	t.Logf("measured the help's %d lines and %d lines of the code", strings.Count(usage, "\n"), measured)
	if measured < 150 {
		t.Errorf("measured %d lines, which is fewer than the package prints: is this test still finding them?", measured)
	}
}

// TestEveryErrorIsASentence holds each error and each misuse written here to a whole sentence: it
// starts with a capital, or with a name that is lowercase by design, and ends with a full stop.
func TestEveryErrorIsASentence(t *testing.T) {
	found := 0
	lines(t, func(where string, fn string, call *ast.CallExpr, render func(ast.Expr) string) {
		if fn != "fmt.Errorf" && fn != "errors.New" && fn != "a.misuse" {
			return
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok {
			return // made of other words: they are measured where they are written
		}
		found++
		text, _ := strconv.Unquote(lit.Value)
		first, _ := utf8.DecodeRuneInString(text)
		// A sentence may start with a name: tty1's, or a game's given by a verb.
		if !unicode.IsUpper(first) && !strings.HasPrefix(text, "tty1 ") && !strings.HasPrefix(text, "%") {
			t.Errorf("%s: %q starts with neither a capital nor a name", where, text)
		}
		// Or end with what another sentence is put in: the end of a sentence that says why.
		if !strings.HasSuffix(text, ".") {
			t.Errorf("%s: %q does not end with a full stop", where, text)
		}
	})
	t.Logf("read %d errors and misuses", found)
	if found < 60 {
		t.Errorf("found %d errors, which is fewer than the package has: is this test still finding them?", found)
	}
}

// lines calls each with every call in this package's code that prints a line or makes an error,
// where it is, and a way to render an expression with the longest real values.
func lines(t *testing.T, each func(where, fn string, call *ast.CallExpr, render func(ast.Expr) string)) {
	t.Helper()
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	source := func(e ast.Expr) string {
		var b strings.Builder
		printer.Fprint(&b, fset, e)
		return b.String()
	}
	said := wordsSaid(t)
	var render func(ast.Expr) string
	render = func(e ast.Expr) string {
		switch e := e.(type) {
		case *ast.BasicLit:
			if e.Kind == token.STRING {
				s, _ := strconv.Unquote(e.Value)
				return s
			}
			return e.Value
		case *ast.BinaryExpr:
			return render(e.X) + render(e.Y)
		case *ast.CallExpr:
			switch source(e.Fun) {
			case "fmt.Sprintf", "fmt.Errorf":
				var args []any
				for _, a := range e.Args[1:] {
					// A count is given as a number, for %d and for a width as %-*s takes.
					if n, err := strconv.Atoi(render(a)); err == nil {
						args = append(args, n)
					} else {
						args = append(args, render(a))
					}
				}
				return fmt.Sprintf(strings.ReplaceAll(render(e.Args[0]), "%w", "%v"), args...)
			case "errors.New":
				return render(e.Args[0])
			case "fit":
				return fit(render(e.Args[0]))
			case "Clean":
				return Clean(render(e.Args[0]))
			case "printed":
				return printed(errors.New(render(e.Args[0])))
			}
		}
		if v, ok := longest[source(e)]; ok {
			return v
		}
		if v, ok := said[source(e)]; ok {
			return v
		}
		t.Errorf("%s: no longest value for %s: add it to longest", fset.Position(e.Pos()), source(e))
		return ""
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch f := source(call.Fun); f {
			case "fmt.Fprintf", "fmt.Fprintln", "fmt.Fprint", "a.misuse", "fmt.Errorf", "errors.New":
				for _, u := range unmeasured {
					if u.file == name && strings.HasPrefix(source(call), u.call) {
						return true
					}
				}
				each(fmt.Sprintf("%s:%d", name, fset.Position(call.Pos()).Line), f, call, render)
			}
			return true
		})
	}
}

// wordsSaid returns each sentence package words holds as a constant, by how this package names it.
func wordsSaid(t *testing.T) map[string]string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "words", "words.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	said := map[string]string{}
	for _, decl := range file.Decls {
		if g, ok := decl.(*ast.GenDecl); ok && g.Tok == token.CONST {
			for _, spec := range g.Specs {
				v := spec.(*ast.ValueSpec)
				for i, name := range v.Names {
					if lit, ok := v.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						said["words."+name.Name], _ = strconv.Unquote(lit.Value)
					}
				}
			}
		}
	}
	return said
}

func TestFitBreaksAfterASentenceThenBetweenWords(t *testing.T) {
	long := strings.Repeat("word ", 20) + "end."
	for _, tt := range []struct{ in, want string }{
		{"Short. Stays whole.", "Short. Stays whole."},
		// After the sentence that ends in time, though a word more would fit.
		{"Signed out here. " + long, "Signed out here.\n" + fit(long)},
		{long, strings.TrimSpace(strings.Repeat("word ", 15)) + "\n" + strings.Repeat("word ", 5) + "end."},
		// A word longer than a line is left whole, and what follows it goes on.
		{strings.Repeat("x", 90) + " and more.", strings.Repeat("x", 90) + " and more."},
		{"A path: " + strings.Repeat("x", 90) + " follows.", "A path:\n" + strings.Repeat("x", 90) + " follows."},
		// Lines already parted stay parted.
		{"One.\nTwo.", "One.\nTwo."},
	} {
		got := fit(tt.in)
		if got != tt.want {
			t.Errorf("fit(%q) =\n%s\nwant\n%s", tt.in, got, tt.want)
		}
		for _, line := range strings.Split(got, "\n") {
			if n := utf8.RuneCountInString(line); n > width && strings.Contains(line, " ") && !strings.HasPrefix(line, "xxx") {
				t.Errorf("fit(%q) left a line of %d columns: %q", tt.in, n, line)
			}
		}
	}
}

func TestAnErrorIsPrintedAsASentence(t *testing.T) {
	for in, want := range map[string]string{
		"the list could not be read":   "the list could not be read.",
		"The list could not be read.":  "The list could not be read.",
		"The list could not be read..": "The list could not be read.",
	} {
		if got := printed(errors.New(in)); got != want {
			t.Errorf("printed(%q) = %q, want %q", in, got, want)
		}
	}
}

// commands is the list of the names Run takes before a game's, as Run's own cases give them.
func TestCommandsAreTheNamesRunTakes(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "cli.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	taken := map[string]bool{}
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "Run" {
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if c, ok := n.(*ast.CaseClause); ok {
					for _, e := range c.List {
						// Only a case that could be a game's name: -h and --help never are.
						if lit, ok := e.(*ast.BasicLit); ok {
							if name, _ := strconv.Unquote(lit.Value); fetch.Name(name) {
								taken[name] = true
							}
						}
					}
				}
				return true
			})
		}
	}
	if len(taken) < 10 || !maps.Equal(taken, commands) {
		t.Errorf("Run takes %v before a game, and commands holds %v", slices.Sorted(maps.Keys(taken)), slices.Sorted(maps.Keys(commands)))
	}
}
