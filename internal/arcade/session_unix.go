//go:build unix

package arcade

import (
	"io/fs"
	"os"
	"syscall"
)

// itself opens the file at a path and not one a link there names, which O_NOFOLLOW refuses, and does
// not wait for ever on a pipe left there, as O_NONBLOCK sees to.
const itself = syscall.O_NOFOLLOW | syscall.O_NONBLOCK

// others says why a session file is not this user's alone, or nothing.
func others(info fs.FileInfo) string {
	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return "is not yours"
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "can be read by others on this machine"
	}
	return ""
}
