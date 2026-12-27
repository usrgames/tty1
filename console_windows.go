package main

import (
	"os"
	"os/signal"

	"golang.org/x/sys/windows"
)

// console readies the console tty1 runs in, if it does: a plain one prints a terminal's sequences
// as text until it is told to read them, and tty1 writes some outside the engine's Run, which tells
// it only for as long as it lasts. leave puts the modes of both its ends back as they were, whatever
// a game that crashed left of them.
func console() (leave func()) {
	in, out := windows.Handle(os.Stdin.Fd()), windows.Handle(os.Stdout.Fd())
	var keys, screen uint32
	keyed, shown := windows.GetConsoleMode(in, &keys) == nil, windows.GetConsoleMode(out, &screen) == nil
	if shown {
		_ = windows.SetConsoleMode(out, screen|windows.ENABLE_PROCESSED_OUTPUT|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING)
	}
	return func() {
		if keyed {
			_ = windows.SetConsoleMode(in, keys)
		}
		if shown {
			_ = windows.SetConsoleMode(out, screen)
		}
	}
}

// become runs a game and ends as it ends: Windows has no way to give a process's place away. leave
// is called before tty1 does. It returns only if the game could not start.
func become(program string, args, env []string, leave func()) error {
	// Ctrl-C goes to every program on the console, and is the game's to answer: caught, it does not
	// end tty1 first.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)
	status, err := child(program, args, env, nil)
	if err != nil {
		return err
	}
	leave()
	os.Exit(status)
	return nil
}
