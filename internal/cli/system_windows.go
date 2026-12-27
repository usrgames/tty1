package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// replace moves the new program into the running one's place. Windows lets a running program be
// renamed, and neither replaced nor deleted, so it is moved aside first, and back if the new one
// cannot be moved in. What was moved aside is left for clearOld.
func replace(program, self string) error {
	// The name is made as a file, so that it is nobody else's, and the running program takes its place.
	aside, err := os.CreateTemp(filepath.Dir(self), ".tty1-old-*.exe")
	if err != nil {
		return err
	}
	aside.Close()
	if err := os.Rename(self, aside.Name()); err != nil {
		os.Remove(aside.Name())
		return err
	}
	if err := os.Rename(program, self); err != nil {
		return errors.Join(err, os.Rename(aside.Name(), self))
	}
	return nil
}

// clearOld removes what updates and the installer left in tty1's folder: a tty1 that was moved
// aside, which could not be deleted while it ran, and a new one that was never moved in. A new one
// less than an hour old may belong to an update that is at work now. Nothing is said of one that
// will not go: the next start tries again.
func clearOld(dir string, now time.Time) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !leftover("windows", e.Name()) || e.IsDir() {
			continue
		}
		if !strings.HasPrefix(e.Name(), ".tty1-old") {
			// When it was made: what an archive holds can keep an older time of writing.
			info, err := e.Info()
			if err != nil || now.Sub(time.Unix(0, info.Sys().(*syscall.Win32FileAttributeData).CreationTime.Nanoseconds())) < time.Hour {
				continue
			}
		}
		os.Remove(filepath.Join(dir, e.Name()))
	}
}

// keepOwner has nothing to do here: no startup file is written on Windows.
func keepOwner(*os.File, fs.FileInfo) error { return nil }

// userPath reads the PATH kept in a key under the current user's as it is written, with no
// variable expanded, and splits it into the entries that do not name dir and whether any did.
func userPath(key registry.Key, dir string) (rest []string, held bool, kind uint32, err error) {
	path, kind, err := key.GetStringValue("Path")
	if err != nil {
		return nil, false, 0, err
	}
	rest = strings.Split(path, ";")
	all := len(rest)
	rest = slices.DeleteFunc(rest, func(entry string) bool { return leadsTo(entry, dir) })
	return rest, len(rest) != all, kind, nil
}

// leadsTo reports whether an entry of a PATH is dir, in whatever case, with variables or not.
func leadsTo(entry, dir string) bool {
	full, err := registry.ExpandString(entry)
	if err != nil {
		return false
	}
	full = strings.TrimRight(full, `\`)
	if strings.EqualFold(full, dir) {
		return true
	}
	// The same folder by another way there, such as a short name in it. Only a folder of the same
	// name is looked at: an entry can be on a network drive that takes a minute to say it is gone.
	if !filepath.IsAbs(full) || !strings.EqualFold(filepath.Base(full), filepath.Base(dir)) {
		return false
	}
	a, err := os.Stat(full)
	if err != nil {
		return false
	}
	b, err := os.Stat(dir)
	return err == nil && os.SameFile(a, b)
}

// onPath reports whether the PATH in a key under the current user's names dir.
func onPath(name, dir string) bool {
	key, err := registry.OpenKey(registry.CURRENT_USER, name, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	_, held, _, _ := userPath(key, dir)
	return held
}

// offPath takes dir out of the PATH in a key under the current user's, and leaves its every other
// entry, and the kind of the value, as they were. Then it tells Windows, so that new terminals see
// it.
func offPath(name, dir string) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, name, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	rest, held, kind, err := userPath(key, dir)
	if err != nil || !held {
		return err
	}
	set := key.SetStringValue
	if kind == registry.EXPAND_SZ {
		set = key.SetExpandStringValue
	}
	if err := set("Path", strings.Join(rest, ";")); err != nil {
		return err
	}
	// Every window, WM_SETTINGCHANGE, and SMTO_ABORTIFHUNG for at most a second each: one that does
	// not listen loses nothing but the news.
	what, _ := windows.UTF16PtrFromString("Environment")
	sendMessageTimeout.Call(0xffff, 0x001a, 0, uintptr(unsafe.Pointer(what)), 0x0002, 1000, 0)
	return nil
}

var sendMessageTimeout = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")
