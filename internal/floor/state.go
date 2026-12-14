package floor

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"glonk.dev/bitmap"

	"usr.games/tty1/internal/fetch"
)

// state is what the floor keeps between starts, in floor.json in tty1's folder: the games started
// from this tty1 on the arcade's day, the games already shown, and the release each kept picture
// came with; how the floor opens (seen.go): the intro's setting, and the day and the version of
// tty1 at which it last played in full; whether its sounds are off; and the games marked as
// favourites. day was the lit games' before the intro came, so the intro's are named apart.
type state struct {
	Day          string            `json:"day"`
	Lit          []string          `json:"lit"`
	Shown        []string          `json:"shown"`
	Pictures     map[string]string `json:"pictures"`
	Intro        string            `json:"intro,omitempty"`
	IntroDay     string            `json:"introDay,omitempty"`
	IntroVersion string            `json:"introVersion,omitempty"`
	Sound        string            `json:"sound,omitempty"` // on or off; none is on
	Fav          []string          `json:"fav,omitempty"`
}

// maxState is what floor.json may weigh: a few hundred bytes are written.
const maxState = 64 << 10

// day is the arcade's day of a moment: its date in UTC.
func day(t time.Time) string { return t.UTC().Format("2006-01-02") }

// load reads the floor's file in dir. One that cannot be read, or is not what the floor writes,
// is taken as empty: what it holds only lights the floor up.
func load(dir string) state {
	var s state
	f, err := os.Open(filepath.Join(dir, "floor.json"))
	if err != nil {
		return s
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxState+1))
	if err != nil || len(data) > maxState || json.Unmarshal(data, &s) != nil {
		return state{}
	}
	return s
}

// save writes the floor's file in dir whole: beside it, then moved over it in one step, so that
// a reader finds the old file or the new one, and a link at its place is replaced, never written
// through.
func (s state) save(dir string) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return keep(dir, "floor.json", data)
}

// keep writes data to the file name in dir, whole, as save does.
func keep(dir, name string, data []byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".floor-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(dir, name))
	}
	return err
}

// lit returns the games lit on the arcade's day of now.
func (s state) lit(now time.Time) map[string]bool {
	lit := map[string]bool{}
	if s.Day == day(now) {
		for _, name := range s.Lit {
			lit[name] = true
		}
	}
	return lit
}

// Started notes in dir that the game name was started now from this tty1, so that the floor
// lights it until the arcade's day ends (UTC). Every start goes through it, from the floor or not.
func Started(dir, name string, now time.Time) error {
	s := load(dir)
	if s.Day != day(now) {
		s.Day, s.Lit = day(now), nil
	}
	if slices.Contains(s.Lit, name) {
		return nil
	}
	s.Lit = append(s.Lit, name)
	return s.save(dir)
}

// The pictures the floor keeps are in a folder of their own in tty1's, one file a game.
func pictures(dir string) string { return filepath.Join(dir, "pictures") }

// kept returns the picture kept for a game, if one is and it still reads as a still.
func kept(dir, name string) (*bitmap.Bitmap, bool) {
	if !fetch.Name(name) {
		return nil, false
	}
	f, err := os.Open(filepath.Join(pictures(dir), name+".png"))
	if err != nil {
		return nil, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, fetch.MaxPicture+1))
	if err != nil {
		return nil, false
	}
	pic, err := decode(data)
	return pic, err == nil
}

// decodeAndKeep reads data as a still and, if it is one, keeps it for the game name. What it
// decoded is not held: the floor reads a picture again when it shows.
func decodeAndKeep(dir, name string, data []byte) error {
	if !fetch.Name(name) {
		return errNotAStill
	}
	if _, err := decode(data); err != nil {
		return err
	}
	return keep(pictures(dir), name+".png", data)
}
