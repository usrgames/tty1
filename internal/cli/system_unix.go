//go:build unix

package cli

import (
	"io/fs"
	"os"
	"syscall"
	"time"
)

// replace moves the new program over the running one in one step.
func replace(program, self string) error { return os.Rename(program, self) }

// keepOwner gives f the owner of the file it is to replace.
func keepOwner(f *os.File, was fs.FileInfo) error {
	owner, ok := was.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	return f.Chown(int(owner.Uid), int(owner.Gid))
}

// clearOld has nothing to do here: an update leaves nothing beside tty1 but where it was stopped, and
// uninstall takes that.
func clearOld(string, time.Time) {}

// A shell's startup file puts tty1 on the PATH here (lined, unline), and nothing else does.
func onPath(string, string) bool   { return false }
func offPath(string, string) error { return nil }
