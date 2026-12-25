//go:build linux || darwin

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The real program, in a home folder of its own and handed no other place, takes away what is under
// that home and nothing else. This one is no release, so it keeps itself.
func TestTheRealProgramUninstallsFromTheHomeItIsGiven(t *testing.T) {
	home, own := t.TempDir(), os.Getenv("HOME")
	if own == "" || !strings.HasPrefix(filepath.Base(own), "tty1-home-") {
		t.Fatalf("the tests run in the home folder %q, not in one made for them", own)
	}
	const line = "export PATH=\"$HOME/.local/bin:$PATH\" # added by tty1's installer\n"
	for _, dir := range []string{home, own} {
		for name, text := range map[string]string{".local/share/tty1/floor.json": "{}", ".zshrc": "# mine\n" + line} {
			file := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	cmd := tty1([]string{"HOME=" + home, "TTY1_RELAY=https://relay.invalid"}, "uninstall")
	cmd.Stdin = strings.NewReader("yes\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("tty1 uninstall: %v, saying %s", err, out)
	}
	if said := strings.Join(strings.Fields(string(out)), " "); !strings.Contains(said, "settings in "+home+"/.local/share/tty1 the line the installer added to "+home+"/.zshrc Type yes to go on: tty1 itself, at ") {
		t.Errorf("uninstall said %q", out)
	}
	if text, _ := os.ReadFile(filepath.Join(home, ".zshrc")); string(text) != "# mine\n" {
		t.Errorf("the startup file = %q, want it without the line", text)
	}
	if _, err := os.Lstat(filepath.Join(home, ".local", "share", "tty1")); err == nil {
		t.Error("tty1's folder is still there")
	}
	if _, err := os.Stat(os.Args[0]); err != nil {
		t.Errorf("the program that ran is gone: %v", err)
	}
	// The home of the tests themselves, which the program was not given, is as it was.
	if text, _ := os.ReadFile(filepath.Join(own, ".zshrc")); string(text) != "# mine\n"+line {
		t.Errorf("another home's startup file = %q, want it as it was", text)
	}
	if _, err := os.Lstat(filepath.Join(own, ".local", "share", "tty1", "floor.json")); err != nil {
		t.Errorf("another home's folder was touched: %v", err)
	}
}
