package main

import (
	"bytes"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"
)

// Nothing answers at this address: no test reaches the studio's site, releases or arcade.
var nowhere = []string{"TTY1_SITE=http://127.0.0.1:9", "TTY1_RELEASES=http://127.0.0.1:9", "TTY1_RELAY=http://127.0.0.1:9"}

// tty1 returns the real program, ready to be started with these arguments and this environment
// on top of the test's own.
func tty1(env []string, args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(append(os.Environ(), "TTY1_TEST_BE_TTY1=1"), env...)
	return cmd
}

// collect reads everything a terminal is sent, at its other end, and returns a way to see what
// has arrived so far.
func collect(master *os.File) func() string {
	var mu sync.Mutex
	var seen bytes.Buffer
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			mu.Lock()
			seen.Write(buf[:n])
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		return seen.String()
	}
}

// waitFor waits until ok says yes. What a terminal is sent arrives when it arrives, so nothing
// here is read once and trusted to be whole.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("waited 10 s for %s", what)
}
