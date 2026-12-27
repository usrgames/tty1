// Command putt is a game for the tests on Windows. It says that it is ready and how it was started,
// then waits for Ctrl-C, takes a moment over it and leaves with a status of its own.
package main

import (
	"fmt"
	"os"
	"os/signal"
	"time"
)

func main() {
	caught := make(chan os.Signal, 1)
	signal.Notify(caught, os.Interrupt)
	fmt.Printf("\r\nready %q floor=%s\r\n", os.Args[1:], os.Getenv("TTY1_FLOOR"))
	select {
	case <-caught:
		time.Sleep(300 * time.Millisecond)
		fmt.Println("putt lets go")
		os.Exit(7)
	case <-time.After(30 * time.Second):
		os.Exit(1)
	}
}
