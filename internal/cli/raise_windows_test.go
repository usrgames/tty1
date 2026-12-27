package cli

import "syscall"

// raise does nothing on Windows, which has no signals to send: a test that needs one asks posix.
func raise(syscall.Signal) {}
