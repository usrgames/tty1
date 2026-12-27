package cli

import (
	"os"
	"testing"
)

// openPty skips the test on Windows, where a console is not a pair of files.
func openPty(t *testing.T) (master, slave *os.File) {
	t.Helper()
	t.Skip("a console on Windows is not a pair of files")
	return nil, nil
}
