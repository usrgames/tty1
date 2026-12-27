package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"usr.games/tty1/internal/release/releasetest"
)

// TestMain lets the test binary be tty1 itself, as it does elsewhere.
func TestMain(m *testing.M) {
	if os.Getenv("TTY1_TEST_BE_TTY1") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

// build runs go build with args.
func build(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("go", append([]string{"build"}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// The real program, where the installer puts it: it says its version, lists the games, replaces
// itself while it runs, clears the old one at its next start, and uninstalls. It is built as a
// release is, but for the studio it trusts, which is one made for the test.
func TestTheRealTty1UpdatesAndUninstalls(t *testing.T) {
	studio, made := releasetest.New(t), t.TempDir()
	list, overlay := filepath.Join(made, "allowed_signers"), filepath.Join(made, "overlay.json")
	real, err := filepath.Abs(filepath.Join("internal", "release", "allowed_signers"))
	if err != nil {
		t.Fatal(err)
	}
	replace, _ := json.Marshal(map[string]map[string]string{"Replace": {real: list}})
	os.WriteFile(list, studio.List, 0o644)
	os.WriteFile(overlay, replace, 0o644)
	local, err := filepath.EvalSymlinks(t.TempDir()) // tty1 names its folder without short names
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(local, "Programs", "tty1")
	self, next := filepath.Join(bin, "tty1.exe"), filepath.Join(made, "tty1.exe")
	build(t, "-overlay", overlay, "-ldflags", "-X main.version=v0.0.1", "-o", self, ".")
	build(t, "-overlay", overlay, "-ldflags", "-X main.version=v0.0.2", "-o", next, ".")

	program, err := os.ReadFile(next)
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "./tty1.exe", Mode: 0o755, Size: int64(len(program))})
	tw.Write(program)
	tw.Close()
	gz.Close()
	manifest := fmt.Appendf(nil, `{"schema": 1, "name": "tty1", "version": "v0.0.2", "files": [{"name": "tty1_windows_amd64.tar.gz", "size": %d, "sha256": "%x", "os": "windows", "arch": "amd64"}]}`,
		archive.Len(), sha256.Sum256(archive.Bytes()))
	served := map[string][]byte{
		"/etc/games.json": []byte(`{"schema": 1, "games": [{"name": "putt", "players": "1p", "blurb": "Nine holes."}]}`),
		"/tty1/releases/latest/download/manifest.json":             manifest,
		"/tty1/releases/latest/download/manifest.json.sig":         studio.Sign(manifest),
		"/tty1/releases/download/v0.0.2/tty1_windows_amd64.tar.gz": archive.Bytes(),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body, ok := served[r.URL.Path]; ok {
			w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	run := func(in string, args ...string) string {
		t.Helper()
		cmd := exec.Command(self, args...)
		cmd.Env = append(os.Environ(), "LOCALAPPDATA="+local, "TTY1_HOME=", "XDG_DATA_HOME=", "TTY1_SITE="+srv.URL, "TTY1_RELEASES="+srv.URL, "TTY1_RELAY=http://127.0.0.1:9")
		cmd.Stdin = strings.NewReader(in)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("tty1 %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	beside := func() (names []string) {
		entries, _ := os.ReadDir(bin)
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}

	if said := run("", "--version"); said != "tty1 v0.0.1\n" {
		t.Errorf("--version = %q", said)
	}
	if said := run("", "ls"); !strings.Contains(said, "putt(6)  1p       no release yet  Nine holes.\n") {
		t.Errorf("ls = %q", said)
	}
	if said := run("", "update"); said != "tty1 is now v0.0.2, up from v0.0.1.\n" {
		t.Errorf("update = %q", said)
	}
	if left := beside(); len(left) != 2 || !strings.HasPrefix(left[0], ".tty1-old-") || !strings.HasSuffix(left[0], ".exe") || left[1] != "tty1.exe" {
		t.Errorf("beside tty1 after the update: %q", left)
	}
	if said := run("", "--version"); said != "tty1 v0.0.2\n" {
		t.Errorf("--version after the update = %q", said)
	}
	if left := beside(); !slices.Equal(left, []string{"tty1.exe"}) {
		t.Errorf("beside tty1 after its next start: %q", left)
	}

	kept := filepath.Join(local, "tty1")
	os.MkdirAll(kept, 0o755)
	os.WriteFile(filepath.Join(kept, "floor.json"), []byte("{}"), 0o644)
	path := func() (string, uint32) {
		key, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		defer key.Close()
		path, kind, _ := key.GetStringValue("Path")
		return path, kind
	}
	was, kind := path()
	if said := run("yes\n", "uninstall"); !strings.HasSuffix(said, "To finish, delete this folder:\n"+bin+"\nTo come back:\nirm https://usr.games/install.ps1 | iex\n") {
		t.Errorf("uninstall = %q", said)
	}
	if now, as := path(); now != was || as != kind {
		t.Errorf("the PATH of whoever runs the tests changed, from %q to %q", was, now)
	}
	if _, err := os.Lstat(kept); err == nil {
		t.Error("what tty1 kept is still there")
	}
	if err := os.RemoveAll(bin); err != nil { // as the player is told to
		t.Error(err)
	}
}

// The console tty1 runs in reads a terminal's sequences for as long as tty1 does, and is then as it
// was, whatever a game left it as.
func TestTheConsoleReadsSequencesAndIsPutBack(t *testing.T) {
	in, out := os.Stdin, os.Stdout
	defer func() { os.Stdin, os.Stdout = in, out }()
	for name, f := range map[string]**os.File{"CONIN$": &os.Stdin, "CONOUT$": &os.Stdout} {
		end, err := os.OpenFile(name, os.O_RDWR, 0)
		if err != nil {
			t.Fatalf("opening the console: %v", err)
		}
		defer end.Close()
		*f = end
	}
	keys, screen := windows.Handle(os.Stdin.Fd()), windows.Handle(os.Stdout.Fd())
	modes := func() (m [2]uint32) {
		for i, end := range []windows.Handle{keys, screen} {
			if err := windows.GetConsoleMode(end, &m[i]); err != nil {
				t.Fatal(err)
			}
		}
		return m
	}
	first := modes()
	defer func() {
		windows.SetConsoleMode(keys, first[0])
		windows.SetConsoleMode(screen, first[1])
	}()
	windows.SetConsoleMode(screen, windows.ENABLE_PROCESSED_OUTPUT|windows.ENABLE_WRAP_AT_EOL_OUTPUT)
	before := modes()
	leave := console()
	if now := modes(); now[0] != before[0] || now[1] != before[1]|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING {
		t.Errorf("the console's modes = %#x, were %#x", now, before)
	}
	windows.SetConsoleMode(keys, windows.ENABLE_VIRTUAL_TERMINAL_INPUT)
	windows.SetConsoleMode(screen, 0)
	if leave(); modes() != before {
		t.Errorf("the console was left as %#x, was %#x", modes(), before)
	}
}

// terminal is a terminal of the test's own with tty1 on it, 80 by 24.
type terminal struct {
	keys    *os.File
	shown   func() string
	process windows.Handle
}

// start puts tty1, which is this test binary, on a new terminal, with putt home.
func start(t *testing.T, args ...string) *terminal {
	t.Helper()
	home := t.TempDir()
	build(t, "-o", filepath.Join(home, "games", "putt", "putt.exe"), "./testdata/putt")
	if err := os.WriteFile(filepath.Join(home, "games", "putt", "manifest.json"), []byte(`{"name": "putt", "version": "v1.0.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var typed, keys, screen, drawn, console windows.Handle
	must(windows.CreatePipe(&typed, &keys, nil, 0))
	must(windows.CreatePipe(&screen, &drawn, nil, 0))
	must(windows.CreatePseudoConsole(windows.Coord{X: 80, Y: 24}, typed, drawn, 0, &console))
	windows.CloseHandle(typed)
	windows.CloseHandle(drawn)
	on, err := windows.NewProcThreadAttributeList(1)
	must(err)
	defer on.Delete()
	// The attribute is the handle itself, where others are a pointer to theirs.
	must(on.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&console)), unsafe.Sizeof(console)))
	// Told to take the standard handles given, which are none, it opens the terminal's.
	how := windows.StartupInfoEx{ProcThreadAttributeList: on.List()}
	how.Cb, how.Flags = uint32(unsafe.Sizeof(how)), windows.STARTF_USESTDHANDLES

	// A program that was told to ignore Ctrl-C, as those of a CI's runner are, tells what it starts to.
	windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler").Call(0, 0)
	self, err := os.Executable()
	must(err)
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{self}, args...)))
	must(err)
	var env []uint16
	for _, v := range append(append(os.Environ(), "TTY1_TEST_BE_TTY1=1", "TTY1_INTRO=still", "TTY1_HOME="+home), nowhere...) {
		v, err := windows.UTF16FromString(v)
		must(err)
		env = append(env, v...)
	}
	env = append(env, 0)
	var info windows.ProcessInformation
	must(windows.CreateProcess(nil, line, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_UNICODE_ENVIRONMENT, &env[0], nil, &how.StartupInfo, &info))
	windows.CloseHandle(info.Thread)
	tm := &terminal{keys: os.NewFile(uintptr(keys), "keys"), process: info.Process}
	tm.shown = collect(os.NewFile(uintptr(screen), "screen"))
	t.Cleanup(func() {
		windows.TerminateProcess(info.Process, 1)
		windows.ClosePseudoConsole(console)
		windows.CloseHandle(info.Process)
		tm.keys.Close()
		if t.Failed() {
			t.Logf("the terminal shows\n%s", look(tm.shown()))
		}
	})
	return tm
}

// ended waits for tty1 to end, and returns its status.
func (tm *terminal) ended(t *testing.T) uint32 {
	t.Helper()
	if s, err := windows.WaitForSingleObject(tm.process, 10_000); s != windows.WAIT_OBJECT_0 {
		t.Fatalf("wanted tty1 to end within 10 s: %d %v", s, err)
	}
	var status uint32
	if err := windows.GetExitCodeProcess(tm.process, &status); err != nil {
		t.Fatal(err)
	}
	return status
}

// says returns whether the terminal shows words.
func (tm *terminal) says(words string) func() bool {
	return func() bool { return strings.Contains(look(tm.shown()), words) }
}

// look is what a terminal 80 by 24 shows once it was sent all of sent. Windows sends only the cells
// that change, so words on it need not be whole in what is sent.
func look(sent string) string {
	var cells [24][80]rune
	clear := func(row []rune) {
		for x := range row {
			row[x] = ' '
		}
	}
	for y := range cells {
		clear(cells[y][:])
	}
	x, y, r := 0, 0, []rune(sent)
	for i := 0; i < len(r); i++ {
		switch c := r[i]; {
		case c == '\x1b' && i+1 < len(r) && r[i+1] == ']': // a title
			for i < len(r) && r[i] != '\a' {
				i++
			}
		case c == '\x1b' && i+1 < len(r) && r[i+1] == '[':
			from := i + 2
			for i = from; i < len(r) && (r[i] < '@' || r[i] > '~'); i++ {
			}
			if i == len(r) {
				break
			}
			n, m := 1, 1
			fmt.Sscanf(string(r[from:i]), "%d;%d", &n, &m)
			switch r[i] {
			case 'H':
				x, y = min(m, 80)-1, min(n, 24)-1
			case 'C':
				x = min(x+n, 80)
			case 'K':
				clear(cells[y][x:])
			case 'X':
				clear(cells[y][x:min(x+n, 80)])
			case 'J':
				for y := range cells {
					clear(cells[y][:])
				}
			}
		case c == '\r':
			x = 0
		case c == '\n' && y < 23:
			y++
		case c == '\n':
			copy(cells[:], cells[1:])
			clear(cells[y][:])
		case c >= ' ' && x < 80:
			cells[y][x] = c
			x++
		}
	}
	var b strings.Builder
	for _, row := range cells {
		b.WriteString(strings.TrimRight(string(row[:]), " ") + "\n")
	}
	return b.String()
}

// A game started by its name is tty1's child, on the same terminal: it has the arguments, Ctrl-C is
// its own to answer, and tty1 waits for it and leaves with its status.
func TestAGameByNameAnswersCtrlCAndTty1LeavesAsItDoes(t *testing.T) {
	for _, args := range [][]string{{"putt", "two words"}, {"run", "putt", "two words"}} {
		tm := start(t, args...)
		waitFor(t, "the game", tm.says(`ready ["two words"] floor=`))
		tm.keys.WriteString("\x03")
		if status := tm.ended(t); status != 7 {
			t.Errorf("tty1 %q: status %d, want the game's 7", args, status)
		}
		waitFor(t, "the game's last word", tm.says("putt lets go"))
	}
}

// tty1 alone opens the floor. A game started there answers Ctrl-C itself, the floor comes back when
// it ends, and Q leaves.
func TestTheFloorComesBackAfterAGame(t *testing.T) {
	tm := start(t)
	waitFor(t, "the title", tm.says("Press"))
	tm.keys.WriteString("\r")
	waitFor(t, "the floor", tm.says("putt(6)"))
	tm.keys.WriteString("\r")
	waitFor(t, "the game", tm.says("ready [] floor=1"))
	tm.keys.WriteString("\x03")
	waitFor(t, "the floor, saying how the game ended", tm.says("exit status 7"))
	tm.keys.WriteString("q")
	if status := tm.ended(t); status != 0 {
		t.Errorf("status %d at Q, want 0", status)
	}
}
