package main

import (
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
)

// NOTICES carries the licence of every module tty1 is built from, and every archive of a release
// ships it. A module the build gains must be named there, on a line of its own, with its licence.
func TestNoticesNameEveryModuleTty1IsBuiltFrom(t *testing.T) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		t.Fatal("the test was built with no record of its modules")
	}
	notices, err := os.ReadFile("NOTICES")
	if err != nil {
		t.Fatal(err)
	}
	names := strings.Split(string(notices), "\n")
	var built []string
	for _, dep := range info.Deps {
		built = append(built, dep.Path)
		if !slices.Contains(names, dep.Path) {
			t.Errorf("NOTICES does not name %s, which tty1 is built from: add it, with its licence", dep.Path)
		}
	}
	// A list with no glonk in it is no list of what tty1 is built from, and would pass anything.
	if !slices.Contains(built, "glonk.dev") {
		t.Errorf("wanted glonk.dev among the modules the test was built from, got %v", built)
	}
}
