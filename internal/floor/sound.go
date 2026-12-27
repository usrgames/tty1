package floor

import (
	"errors"
	"io/fs"
	"math"
	"math/rand/v2"
	"os"
	"path"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"glonk.dev/sound"
)

// Speaker plays the floor's sounds by name: key, pad, land, go, step and zoom. Open readies the
// sound device for them the first time it is called; a sound asked for before the device is ready
// is dropped. Nil in Config plays none.
type Speaker interface {
	Open()
	Cue(name string)
}

// speaker is the floor's sounds on the machine's sound device. It has no Close: glonk.dev/sound's
// ends sound for the whole program, so the device stays open, and silent, while a game plays its
// own.
type speaker struct {
	goos   string
	getenv func(string) string
	open   func(*sound.Mixer) error
	once   sync.Once
	on     atomic.Pointer[live]
}

type live struct {
	m     *sound.Mixer
	clips map[string]*sound.Clip
}

// NewSpeaker is the floor's sounds on this machine's sound device, opened by the first Open;
// getenv reads tty1's environment.
func NewSpeaker(getenv func(string) string) Speaker {
	return &speaker{goos: runtime.GOOS, getenv: getenv, open: openDevice}
}

// Open starts opening the device the first time it is called, and returns at once: nothing waits
// on it. Where no sound would reach the player it opens none. A device that will not open is
// silence, and no error.
func (s *speaker) Open() {
	s.once.Do(func() {
		if !audible(s.goos, s.getenv) {
			return
		}
		go func() {
			m := sound.NewMixer(8)
			m.SetVolume(0.6)
			if s.open(m) != nil {
				return
			}
			s.on.Store(&live{m: m, clips: clips()})
		}()
	})
}

// audible says whether a sound played on goos reaches the player. Over SSH it would play on the far
// machine. Off macOS and Windows, oto plays through a PulseAudio server, and with none goes on to
// libasound, which writes its errors onto the floor's terminal and can hold a device a game then
// cannot open: there a sound is heard only with a server to answer.
func audible(goos string, getenv func(string) string) bool {
	if getenv("SSH_CONNECTION") != "" || getenv("SSH_TTY") != "" {
		return false
	}
	return goos == "darwin" || goos == "windows" || pulseServer(getenv)
}

// pulseServer says whether a PulseAudio server is there to answer, looked for where
// jfreymuth/pulse v0.1.3, oto's way to one, looks: the servers PULSE_SERVER names, else
// $XDG_RUNTIME_DIR/pulse/native. A server is seen by its socket's file, and nothing is connected;
// one over TCP has no file, and is taken as none.
func pulseServer(getenv func(string) string) bool {
	servers := []string{path.Join(getenv("XDG_RUNTIME_DIR"), "pulse/native")}
	if v := getenv("PULSE_SERVER"); v != "" {
		servers = strings.Fields(v)
	}
	for _, s := range servers {
		if strings.HasPrefix(s, "{") && !strings.Contains(s, "}") {
			return false // pulse reads every server before it tries one, and panics on this
		}
	}
	host, err := os.Hostname()
	if err != nil {
		return false // pulse gives up without one
	}
	for _, s := range servers {
		if rest, ok := strings.CutPrefix(s, "{"); ok {
			name, after, _ := strings.Cut(rest, "}")
			if name != "" && name != host {
				continue // pulse tries it only on the machine it names
			}
			s = after
		}
		p, unix := strings.CutPrefix(s, "unix:")
		if !unix && !strings.HasPrefix(s, "/") {
			continue // over TCP, or pulse/native with no runtime dir: taken as none
		}
		if fi, err := os.Stat(p); err == nil && fi.Mode().Type() == fs.ModeSocket {
			return true
		}
	}
	return false
}

// opener is glonk.dev/sound's Open. The test of openDevice's rule puts a stand-in here, so that a
// broken rule opens no device either.
var opener = sound.Open

var errTest = errors.New("a test opens no sound device")

// openDevice plays m on the machine's sound device. A test never opens it, so no test makes a
// sound: tty1's own tests run tty1 on a terminal.
func openDevice(m *sound.Mixer) error {
	if testing.Testing() {
		return errTest
	}
	_, err := opener(m)
	return err
}

// Cue plays a sound by its name, if the device is open; otherwise nothing.
func (s *speaker) Cue(name string) {
	if o := s.on.Load(); o != nil {
		if c := o.clips[name]; c != nil {
			o.m.PlayHere(c, 1)
		}
	}
}

// cue plays a sound of the floor's, unless its sounds are off.
func (f *Floor) cue(name string) {
	if f.speaker != nil && !f.mute {
		f.speaker.Cue(name)
	}
}

// toggleSound turns the floor's sounds off, or on again, and keeps the setting; turned on, it
// ticks as a choice does.
func (f *Floor) toggleSound() {
	f.mute = !f.mute
	hush(f.dir, f.mute)
	f.wake()
	f.cue("step") // the first time on, the device is still opening, and this may be dropped
}

// wake opens the device once the floor's sounds are on, and not before: open, it streams silence
// all the while, and that can keep the machine from sleeping.
func (f *Floor) wake() {
	if f.speaker != nil && !f.mute {
		f.speaker.Open()
	}
}

// hush keeps in dir whether the floor's sounds are off, as choose keeps the intro's setting: a
// write that fails is ignored, and the setting holds while the floor is open.
func hush(dir string, off bool) {
	s := load(dir)
	s.Sound = "on"
	if off {
		s.Sound = "off"
	}
	_ = s.save(dir)
}

// clips are the floor's sounds, each the same samples every run.
func clips() map[string]*sound.Clip {
	cs := map[string]*sound.Clip{}
	hiss := Hiss(1, 1)
	cs["key"] = Made(0.09, 0.30, func(t float64) float64 {
		return Slide(220, 110, 0.06, t)*Fade(t, 0.020) + 0.25*hiss()*Fade(t, 0.004)
	})
	cs["land"] = Made(0.25, 0.26, func(t float64) float64 {
		return Ring(880, t)*Fade(t, 0.05) + After(t, 0.05, func(t float64) float64 { return Ring(1318.5, t) * Fade(t, 0.09) })
	})
	hum := Hiss(3, 0.03)
	cs["pad"] = Made(1.00, 0.20, func(t float64) float64 {
		env := 1.0
		if t > 0.75 {
			env = Fade(t-0.75, 0.20)
		}
		v := 0.0
		for i, n := range []struct{ hz, at float64 }{{261.63, 0}, {392.00, 0.15}, {659.25, 0.30}} {
			v += smoothstep((t-n.at)/0.20) * Ring(n.hz, t)
			if i == 0 {
				v += 0.05 * smoothstep(t/0.20) * hum()
			}
		}
		return env * v
	})
	// One tick for every move, two notes to zoom.
	cs["step"] = Made(0.07, 0.10, func(t float64) float64 { return Ring(1046.5, t) * Fade(t, 0.015) })
	cs["zoom"] = Made(0.14, 0.12, func(t float64) float64 {
		return Ring(659.25, t)*Fade(t, 0.02) + After(t, 0.045, func(t float64) float64 { return Ring(783.99, t) * Fade(t, 0.03) })
	})
	cs["go"] = Made(0.25, 0.22, func(t float64) float64 {
		return Ring(392, t)*Fade(t, 0.05) + After(t, 0.06, func(t float64) float64 { return Ring(523.25, t) * Fade(t, 0.10) })
	})
	return cs
}

// The helpers below are merryround's (feel/synth.go), themselves rustwake's.

// Made returns seconds of sound whose sample at time t is wave(t), asked for in order of t,
// scaled so that its loudest sample is peak, and faded in over 2 ms and out over its last 5 ms so
// that it neither starts nor ends in a click.
func Made(seconds, peak float64, wave func(t float64) float64) *sound.Clip {
	raw := make([]float64, int(seconds*sound.Rate))
	loudest := 0.0
	for i := range raw {
		t := float64(i) / sound.Rate
		raw[i] = wave(t) * min(1, t/0.002, (seconds-t)/0.005)
		loudest = max(loudest, math.Abs(raw[i]))
	}
	samples := make([]float32, len(raw))
	for i, s := range raw {
		if loudest > 0 {
			samples[i] = float32(s * peak / loudest)
		}
	}
	return sound.NewClip(samples)
}

// Ring is a pure tone of hz at time t.
func Ring(hz, t float64) float64 { return math.Sin(2 * math.Pi * hz * t) }

// Slide is a tone whose pitch slides evenly from hz to toHz over seconds, at time t.
func Slide(hz, toHz, seconds, t float64) float64 {
	return math.Sin(2 * math.Pi * (hz*t + (toHz-hz)*t*t/(2*seconds)))
}

// Fade is 1 at first and dies away, to about a third after each tau seconds.
func Fade(t, tau float64) float64 { return math.Exp(-t / tau) }

// After is wave at t, started at the time at, and silence before it.
func After(t, at float64, wave func(t float64) float64) float64 {
	if t < at {
		return 0
	}
	return wave(t - at)
}

// Hiss returns noise, the same numbers for the same seed, a sample at each call, smoothed: 1 is
// white, and less is darker.
func Hiss(seed uint64, smooth float64) func() float64 {
	r, y := rand.New(rand.NewPCG(seed, 0)), 0.0
	return func() float64 {
		y += smooth * (2*r.Float64() - 1 - y)
		return y
	}
}
