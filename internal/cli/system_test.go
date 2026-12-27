package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// posix says whether the tests run where a file has an owner's mode, a program can be a script and
// a process can be sent a signal: anywhere but on Windows.
const posix = runtime.GOOS != "windows"

// machine is the system the tests' tty1 is on and its releases are built for: Linux, or Windows
// where the tests are run, since it starts no program but its own.
func machine() string {
	if posix {
		return "linux"
	}
	return "windows"
}

// program returns a program that does what a script of the shell does: the script itself, or on
// Windows testdata/sh with the script after it.
func program(t *testing.T, script string) string {
	t.Helper()
	if posix || !strings.HasPrefix(script, "#!/bin/sh\n") {
		return script
	}
	sh, err := shell()
	if err != nil {
		t.Fatal(err)
	}
	return sh + script
}

var shell = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "tty1-sh-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "sh.exe")
	build := exec.Command("go", "build", "-ldflags=-s -w", "-o", file, "./testdata/sh")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		return "", err
	}
	sh, err := os.ReadFile(file)
	return string(sh), err
})

// floorAgain gives the floor time to come back after a game. On Windows what it read the keys with
// before the game still waits on a pipe, which nothing there can stop, and takes the next key: one
// is typed for it. It is not so on a console.
func floorAgain(keys *os.File) {
	time.Sleep(300 * time.Millisecond)
	if !posix {
		keys.WriteString("\x00")
	}
}

// programName matches the entry of an archive that holds its program.
var programName = regexp.MustCompile(`^(\./)?[a-z][a-z0-9]*$`)

// othersCanRead makes a file one others can read, or skips the test: Windows has no such mode, and tty1
// looks for none there.
func othersCanRead(t *testing.T, path string) {
	t.Helper()
	if !posix {
		t.Skip("a file on Windows has no mode that lets others read it")
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
}

// ownersAlone reports whether a file is its owner's alone to read, where a file has a mode.
func ownersAlone(t *testing.T, path string) bool {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return !posix || info.Mode().Perm() == 0o600
}
