package arcade

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Session is a player signed in: the relay that signed them in, their handle, and the token that
// stands for them there. It is kept in a file only its owner can read, and holds no email.
type Session struct {
	Relay  string `json:"relay"`
	Handle string `json:"handle"`
	Token  string `json:"token"`
}

// maxSession is what a session file may weigh: a few hundred bytes are written.
const maxSession = 4 << 10

// Load reads the session kept at path. No file there means no one is signed in, and is no error.
// A file that is not this user's, whose mode lets others read it, or that is a link or anything
// but a plain file, is refused, as ssh refuses such a key: its token may already be someone else's.
// The refusal of one that is not this user's alone is a *NotPrivate.
func Load(path string) (Session, bool, error) {
	// O_NOFOLLOW, so that what is checked below is the file at path and not one a link names;
	// O_NONBLOCK, so that a pipe left there is refused below rather than waited on for ever.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return Session{}, false, nil
	}
	if err != nil {
		return Session{}, false, fmt.Errorf("the session in %s could not be read: %w", path, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Session{}, false, err
	}
	if !info.Mode().IsRegular() {
		return Session{}, false, fmt.Errorf("%s is not a plain file, so tty1 will not use it as a session; remove it and sign in again", path)
	}
	why := ""
	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		why = "is not yours"
	} else if info.Mode().Perm()&0o077 != 0 {
		why = "can be read by others on this machine"
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSession+1))
	var s Session
	whole := len(data) <= maxSession && json.Unmarshal(data, &s) == nil && Check(s.Relay) == nil && Handle(s.Handle) && secretShape.MatchString(s.Token)
	switch {
	case why != "" && whole:
		return Session{}, false, &NotPrivate{Session: s, words: fmt.Sprintf("%s %s, so tty1 will not use it; tty1 logout ends the session it holds and removes it", path, why)}
	case why != "":
		return Session{}, false, fmt.Errorf("%s %s, so tty1 will not use it; remove it and sign in again", path, why)
	case err != nil:
		return Session{}, false, err
	case !whole:
		return Session{}, false, fmt.Errorf("%s is not a session tty1 wrote; remove it and sign in again", path)
	}
	return s, true, nil
}

// NotPrivate is Load's refusal of a session file that is not this user's alone: another's, or one
// others can read. No command uses its session but tty1 logout and tty1 uninstall, which end it at
// the arcade too.
type NotPrivate struct {
	Session Session
	words   string
}

func (e *NotPrivate) Error() string { return e.words }

// Save keeps a session at path, readable by its owner alone. It is written beside where it goes
// and moved there in one step, so that a session file is whole or not there at all.
func Save(path string, s Session) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// CreateTemp makes the file readable and writable by its owner alone.
	f, err := os.CreateTemp(dir, ".session-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Remove removes the session kept at path, if there is one.
func Remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
