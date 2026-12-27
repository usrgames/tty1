package cli

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"glonk.dev/engine"
)

// The floor asks for finer pictures in true colour alone. In 256 colours, and under NO_COLOR, it
// asks for none, whatever the terminal could show. Windows has true colour without COLORTERM.
func TestOnlyATrueColourFloorShowsPictures(t *testing.T) {
	for _, c := range []struct {
		env  []string
		want bool
	}{
		{[]string{"COLORTERM=truecolor"}, true},
		{nil, !posix},
		{[]string{"COLORTERM=truecolor", "NO_COLOR=1"}, false},
	} {
		w := newWorld(t)
		onTheFloor(t, w)
		w.app.Environ = c.env
		var term recorder
		w.app.Out = &term
		in, keys, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer keys.Close()
		var shown atomic.Int32
		status := make(chan int)
		go func() {
			status <- w.app.Floor(context.Background(), engine.Config{Width: 80, Height: 24, Input: in, Output: &term,
				Picture: func([]byte, int, int) { shown.Add(1) }})
		}()
		wait := 5 * time.Second
		if !c.want {
			wait = time.Second // the floor in true colour has them within a few frames
		}
		for deadline := time.Now().Add(wait); shown.Load() == 0 && time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		}
		keys.WriteString("q")
		if s := <-status; s != 0 {
			t.Fatalf("%v: wanted status 0 at Q, got %d: %s", c.env, s, w.err.String())
		}
		if got := shown.Load() > 0; got != c.want {
			t.Errorf("%v: wanted pictures shown %v, got %d frames with one", c.env, c.want, shown.Load())
		}
	}
}
