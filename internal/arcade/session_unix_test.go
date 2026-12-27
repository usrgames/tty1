//go:build unix

package arcade

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Where a file has an owner's mode the session's is its owner's alone, and one others can read is
// refused, as a pipe is.
func TestASessionOthersCanReadIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tty1", "session.json")
	s := Session{Relay: "https://relay.usr.games", Handle: "mira", Token: token}
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the session file's mode = %v %v, want 0600", info.Mode().Perm(), err)
	}

	// Refused, with the session it holds handed back for tty1 logout alone.
	os.Chmod(path, 0o644)
	got, ok, err := Load(path)
	var notPrivate *NotPrivate
	if ok || got != (Session{}) || !errors.As(err, &notPrivate) || notPrivate.Session != s || !strings.Contains(err.Error(), "read by others") || !strings.HasSuffix(err.Error(), "tty1 logout ends the session it holds and removes it") {
		t.Errorf("Load of a session others can read = %+v %v %v, want it refused, the session with the refusal alone", got, ok, err)
	}
	// One that is no session tty1 wrote hands nothing back.
	os.WriteFile(path, []byte(`{"relay":"https://relay.usr.games","handle":"mira","token":"a\r\nb"}`), 0o644)
	if _, _, err := Load(path); errors.As(err, &notPrivate) || err == nil || !strings.HasSuffix(err.Error(), "can be read by others on this machine, so tty1 will not use it; remove it and sign in again") {
		t.Errorf("Load of a misshapen session others can read = %v, want it refused, with nothing for logout", err)
	}
	Save(path, s)

	// A pipe left where the session goes is refused at once, not waited on: Ctrl-C could not
	// end the wait, as tty1 catches it.
	pipe := filepath.Join(filepath.Dir(path), "pipe.json")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := make(chan error, 1)
	go func() { _, _, err := Load(pipe); loaded <- err }()
	select {
	case err := <-loaded:
		if err == nil || !strings.Contains(err.Error(), "not a plain file") {
			t.Errorf("Load of a pipe = %v, want it refused", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Load of a pipe waited on it")
	}
}
