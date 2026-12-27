package arcade

import (
	"io/fs"
	"syscall"
)

// itself opens what is at a path and not what a link there names: a link is then no plain file.
const itself = syscall.FILE_FLAG_OPEN_REPARSE_POINT

// others says why a session file is not this user's alone, or nothing.
// shortcut: Windows has no owner's mode, and the user's own folder is closed to other users as it
// is. A session kept elsewhere by TTY1_HOME is as open as that folder; read the file's access list
// here if players do that on a shared PC.
func others(fs.FileInfo) string { return "" }
