//go:build unix

package main

import "syscall"

// console has nothing to ready here: a terminal reads what is written to it.
func console() (leave func()) { return func() {} }

// become starts a game in this process's place: it gets the terminal, the signals and the exit
// status with no tty1 left standing between.
func become(program string, args, env []string, _ func()) error {
	return syscall.Exec(program, args, env)
}
