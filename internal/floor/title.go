package floor

import (
	"math"
	"strings"
	"time"

	"glonk.dev/engine"
)

// The title's words, and the line under the sign, which is the site's.
const (
	underSign = "An arcade in your terminal. Free play."
	pressWord = "Press"
	quitKey   = "Q"
	quitWord  = "quit"
)

// titleLay is where the title goes, from the window's size alone: the sign in the middle,
// quartered where the letters do not fit, the line under it, the prompt, and the foot.
type titleLay struct {
	sx, sy, rows int
	q            bool
	line, prompt int
	px, chipX    int
	foot         int
}

func (f *Floor) titleLay() titleLay {
	_, w := cells(signText)
	t := titleLay{rows: letterRows}
	if f.w >= w+2 {
		t.sx, t.sy = (f.w-w)/2, (f.h-letterRows-2)/2
	} else {
		t.q, t.rows = true, (letterRows+1)/2
		t.sx, t.sy = (f.w-(w+1)/2)/2, (f.h-t.rows-2)/2
	}
	t.line = t.sy + t.rows + 1
	t.prompt = t.line + 3
	if t.q || f.h < 20 {
		t.prompt = t.line + 2
	}
	n := len(pressWord) + 1 + len(chipWord)
	t.px = (f.w - n) / 2
	t.chipX = t.px + len(pressWord) + 1
	t.foot = f.h - 1 - f.margin()
	return t
}

// drawTitle draws the title e seconds into it: the sign rising in the full form, then at rest
// with the key blinking. The other forms start at rest.
func (f *Floor) drawTitle(fb *engine.FrameBuffer, e float64) {
	tl := f.titleLay()
	if e >= tDone {
		f.drawSign(fb, tl, plain, 1)
		f.drawTitleWords(fb, tl, 1, 1, f.keyLit(e))
		return
	}
	on, w := cells(signText)
	mid := float64(w-1) / 2
	// A column's height and colour: the middle first, each cell landing bright and cooling.
	heat := func(x int) (h float64, col engine.Color) {
		delay := tSpread * math.Abs(float64(x)-mid) / mid
		h, col = easeOutCubic((e-delay)/tSwell), bright
		if landed := delay + tSwell; e >= landed {
			col = f.mixV(plain, bright, math.Exp(-(e-landed)/tCool))
		}
		return h, col
	}
	if tl.q {
		// Quartered cells cannot grow in eighths: they are there from the first frame and warm.
		for p, b := range quarter(on) {
			h, col := heat(p.x * 2)
			fb.Set(tl.sx+p.x, tl.sy+p.y, engine.Cell{Character: quads[b], Foreground: f.tone(col, h), Background: glass})
		}
	} else {
		f.drawSmear(fb, tl, clamp01((e-tSmear)/0.10))
		for _, c := range on {
			h, col := heat(c.x)
			if r := lower(h); r != ' ' {
				fb.Set(tl.sx+c.x, tl.sy+c.y, engine.Cell{Character: r, Foreground: col, Background: glass})
			}
		}
	}
	f.drawTitleWords(fb, tl, smoothstep((e-tWords)/0.20), smoothstep((e-tPrompt)/0.15), true)
}

// drawSign draws the sign whole in col, with its smear at heat sm where it is in letters.
func (f *Floor) drawSign(fb *engine.FrameBuffer, tl titleLay, col engine.Color, sm float64) {
	if !tl.q {
		f.drawSmear(fb, tl, sm)
	}
	drawLetters(fb, tl.sx, tl.sy, signText, tl.q, col)
}

// drawSmear is the sign's soft left edge: a right half block beside each lit cell with none at
// its left, at heat sm.
func (f *Floor) drawSmear(fb *engine.FrameBuffer, tl titleLay, sm float64) {
	if sm <= 0 {
		return
	}
	on, _ := cells(signText)
	lit := map[pt]bool{}
	for _, c := range on {
		lit[c] = true
	}
	for _, c := range on {
		if !lit[pt{c.x - 1, c.y}] {
			fb.Set(tl.sx+c.x-1, tl.sy+c.y, engine.Cell{Character: '▐', Foreground: f.tone(smear, sm), Background: glass})
		}
	}
}

// drawTitleWords draws the line under the sign at heat words, the prompt and the foot at heat
// prompt, and the key reversed when lit, else its word bright on the glass.
func (f *Floor) drawTitleWords(fb *engine.FrameBuffer, tl titleLay, words, prompt float64, lit bool) {
	if words > 0 {
		say(fb, (f.w-len(underSign))/2, tl.line, underSign, f.tone(plain, words))
	}
	if prompt <= 0 {
		return
	}
	say(fb, tl.px, tl.prompt, pressWord, f.tone(plain, prompt))
	if lit {
		c := engine.Cell{Foreground: glass, Background: f.tone(plain, prompt)}
		if f.colours == None {
			c.Attrs = engine.Bold
		}
		for i, r := range chipWord {
			c.Character = r
			fb.Set(tl.chipX+i, tl.prompt, c)
		}
	} else {
		say(fb, tl.chipX+1, tl.prompt, strings.TrimSpace(chipWord), f.tone(bright, prompt))
	}
	x := say(fb, 1, tl.foot, quitKey, f.tone(bright, prompt))
	say(fb, x+1, tl.foot, quitWord, f.tone(dim, prompt))
}

// keyLit says whether the key shows reversed e seconds into the title: four blinks from the
// rest, then held. It never blinks in the still form or without colour.
func (f *Floor) keyLit(e float64) bool {
	if f.form == Still || f.colours == None {
		return true
	}
	k := (e - tDone) / blinkPeriod
	if k < 0 || k >= blinkTimes {
		return true
	}
	return k-math.Floor(k) < 0.5
}

// lower is the lower block of h eighths of a cell: none at 0, whole at 1.
func lower(h float64) rune {
	switch n := int(math.Round(h * 8)); {
	case n <= 0:
		return ' '
	case n >= 8:
		return '█'
	default:
		return rune(0x2580 + n)
	}
}

// keyTitle is the title's keys: Enter or Space opens the floor, Q or Esc leaves tty1, and any
// other key finishes the rise and starts the blinks again.
func (f *Floor) keyTitle(in *engine.Input, now time.Time) error {
	for _, e := range in.KeyEvents() {
		if e.Action != engine.ActionPress {
			continue
		}
		switch e.Key {
		case engine.KeyEnter, ' ':
			f.phase, f.phaseAt, f.cued = phReveal, now, 0
			f.cue("key")
			if f.form == Full {
				played(f.dir, f.now(), f.version) // a skipped Develop counts as played
			}
			return nil
		case 'q', 'Q', engine.KeyEscape:
			return engine.ErrQuit
		default:
			f.phaseAt = now.Add(-seconds(tDone))
		}
	}
	return nil
}
