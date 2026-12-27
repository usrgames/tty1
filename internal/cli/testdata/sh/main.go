// Command sh runs the few lines of shell the tests' programs are written in, where the system
// starts no script: on Windows a test puts the script after a copy of it, and has a program.
package main

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

func main() {
	self, err := os.Executable()
	if err != nil {
		panic(err)
	}
	whole, err := os.ReadFile(self)
	if err != nil {
		panic(err)
	}
	ok := true
	for line := range bytes.Lines(whole[bytes.LastIndex(whole, []byte("#!/bin/sh\n"))+len("#!/bin/sh\n"):]) {
		for _, command := range strings.Split(strings.TrimSpace(string(line)), " && ") {
			if ok = run(words(command)); !ok {
				break
			}
		}
	}
	if !ok {
		os.Exit(1)
	}
}

// words parts a command at its spaces, but for those in double quotes, and puts in what each
// variable holds: the program's arguments for $*.
func words(command string) (all []string) {
	for command != "" {
		var word string
		if command[0] == '"' {
			word, command, _ = strings.Cut(command[1:], `"`)
		} else {
			word, command, _ = strings.Cut(command, " ")
		}
		all = append(all, os.Expand(word, func(name string) string {
			if name == "*" {
				return strings.Join(os.Args[1:], " ")
			}
			return os.Getenv(name)
		}))
		command = strings.TrimLeft(command, " ")
	}
	return all
}

// run runs a command and says whether it did not fail.
func run(w []string) bool {
	switch {
	case len(w) == 0:
	case w[0] == "echo":
		fmt.Println(strings.Join(w[1:], " "))
	case w[0] == "test" && len(w) == 4 && w[2] == "=":
		return w[1] == w[3]
	case w[0] == "exit" && len(w) == 2:
		status, err := strconv.Atoi(w[1])
		if err != nil {
			panic(err)
		}
		os.Exit(status)
	case w[0] == ":" && len(w) == 3 && w[1] == ">":
		return os.WriteFile(w[2], nil, 0o644) == nil
	case w[0] == "exec":
		return run(w[1:])
	case w[0] == "/bin/sleep" && len(w) == 2:
		n, err := strconv.Atoi(w[1])
		if err != nil {
			panic(err)
		}
		time.Sleep(time.Duration(n) * time.Second)
	default:
		panic(fmt.Sprintf("the tests' shell does not know %q", w))
	}
	return true
}
