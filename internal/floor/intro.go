package floor

import (
	"time"

	"glonk.dev/engine"
)

// Seconds on the wall clock, from the phase's start. Nothing here reads the frame rate.
const (
	// The title's rise: the full form only.
	tSwell      = 0.24 // one sign cell, foot to full height in eighths: easeOutCubic
	tSpread     = 0.16 // delay at the sign's two ends, 0 at its middle column, linear between
	tCool       = 0.10 // tau: a cell lands bright and cools to plain, exponential
	tSmear      = 0.40 // the smear fades in over 0.10, linear
	tWords      = 0.45 // the line warms over 0.20, smoothstep
	tPrompt     = 0.65 // the prompt and the foot warm over 0.15, smoothstep
	tDone       = 0.80 // at rest; the blink starts
	blinkPeriod = 1.10 // the site's own: reversed the first half, plain the second
	blinkTimes  = 4    // then it holds reversed

	// Develop, from Enter.
	dCoolAt   = 0.05 // the sign's smear goes; the sign starts cooling, plain to ghost
	dCool     = 0.18 // over this long, smoothstep
	dOutAt    = 0.18 // a title cell goes to glass at dOutAt + dOut*hash(x, y)
	dOut      = 0.10
	dFloor    = 0.25 // a word starts at dFloor + its voice's delay + dGrain*hash(x, y)
	dPlain    = 0.15 // the delay of a plain word; dim and any other colour have none
	dBright   = 0.30 // the delay of a bright word
	dGrain    = 0.25
	dWarm     = 0.20 // one cell, glass to itself: smoothstep
	dPicture  = 0.95 // a picture cell starts at dPicture + dPicGrain*hash(x, y)
	dPicGrain = 0.20
	dPicWarm  = 0.15
	dCursorAt = 1.20
	dCursor   = 0.15 // smoothstep
	dEnd      = 1.35

	// The short form, and the still form's steps, from Enter.
	shortLen     = 0.35
	stillVoiced  = 0.15
	stillPicture = 0.25
	stillEnd     = 0.35
)

// developCues are Develop's sounds, at their times from Enter: one tone a voice as the three come
// up, then the cursor. Enter's own, key, is the title's; the short and still forms land as they end;
// go is the card's first frame.
var developCues = []struct {
	at   float64
	name string
}{{dFloor, "pad"}, {dCursorAt, "land"}}

// ghost is the cooled sign: half the smear's share of plain.
var ghost = engine.Mix(glass, plain, 0.12)

// The stages the floor draws its own frame at.
const (
	stDim     = iota // every voice dim, no picture, no cursor
	stVoiced         // in its voices, no picture, no cursor
	stPicture        // with the pictures
	stWhole          // with the cursor: the floor as it is
)

// revealEnd is how long the reveal of the form takes before the floor is its own.
func revealEnd(form Form) float64 {
	switch form {
	case Full:
		return dEnd
	case Short:
		return shortLen
	case Still:
		return stillEnd
	}
	return 0
}

// drawReveal draws the floor coming up e seconds after Enter, in the floor's form.
func (f *Floor) drawReveal(fb *engine.FrameBuffer, e float64) {
	switch f.form {
	case Short:
		// The title cuts to glass, and the whole floor warms as one.
		f.drawFloor(fb, stWhole)
		s := smoothstep(e / shortLen)
		for y := range fb.Height() {
			for x := range fb.Width() {
				c := fb.At(x, y)
				c.Foreground, c.Background = f.tone(c.Foreground, s), f.tone(c.Background, s)
				fb.Set(x, y, c)
			}
		}
	case Still:
		switch {
		case e < stillVoiced:
			f.drawFloor(fb, stDim)
		case e < stillPicture:
			f.drawFloor(fb, stVoiced)
		case e < stillEnd:
			f.drawFloor(fb, stPicture)
		default:
			f.drawFloor(fb, stWhole)
		}
	default:
		f.develop(fb, e, f.drawFloor)
	}
}

// layer is a frame the window's size the reveal draws a stage into, kept between frames.
func (f *Floor) layer(i int) *engine.FrameBuffer {
	if l := f.layers[i]; l == nil || l.Width() != f.w || l.Height() != f.h {
		f.layers[i], _ = engine.NewFrameBuffer(max(1, f.w), max(1, f.h))
	}
	f.layers[i].FillRect(0, 0, f.w, f.h, cell(glass))
	return f.layers[i]
}

// develop is Develop at e over a floor that draws itself at a stage: the title cools to a ghost
// and goes cell by cell, and the floor's cells come up out of the dark, the quiet words first, the
// pictures last, then the cursor. Which cells are pictures and which the cursor is read from the
// stage frames, never from where the floor puts things.
func (f *Floor) develop(fb *engine.FrameBuffer, e float64, drawStage func(*engine.FrameBuffer, int)) {
	title := f.layer(0)
	f.drawSign(title, f.titleLay(), f.mixV(plain, ghost, smoothstep((e-dCoolAt)/dCool)), boolHeat(e < dCoolAt))
	f.drawTitleWords(title, f.titleLay(), 1, 1, true)
	voiced, pictured, whole := f.layer(1), f.layer(2), f.layer(3)
	drawStage(voiced, stVoiced)
	drawStage(pictured, stPicture)
	drawStage(whole, stWhole) // last, so that what the floor keeps of its frame is the whole one's
	cs := smoothstep((e - dCursorAt) / dCursor)
	for y := range f.h {
		for x := range f.w {
			tc := title.At(x, y)
			gone := dOutAt + dOut*hash(x, y)
			if (tc.Character != ' ' || tc.Background != glass) && e < gone {
				fb.Set(x, y, tc)
				continue
			}
			v, p, w := voiced.At(x, y), pictured.At(x, y), whole.At(x, y)
			start, dur := dFloor+dGrain*hash(x, y), dWarm
			switch {
			case v != p:
				start, dur = dPicture+dPicGrain*hash(x, y), dPicWarm
			case p.Foreground == plain:
				start += dPlain
			case p.Foreground == bright:
				start += dBright
			}
			start = max(start, gone)
			c := cell(glass)
			if e >= start {
				k := smoothstep((e - start) / dur)
				c = p
				c.Foreground, c.Background = f.tone(p.Foreground, k), f.tone(p.Background, k)
			}
			if p != w {
				c = f.mixCells(c, w, cs)
			}
			fb.Set(x, y, c)
		}
	}
}

// boolHeat is 1 for true and 0 for false: the smear is there or not.
func boolHeat(on bool) float64 {
	if on {
		return 1
	}
	return 0
}

// dimAll turns every voice of a frame dim, for the still form's first step.
func dimAll(fb *engine.FrameBuffer) {
	for y := range fb.Height() {
		for x := range fb.Width() {
			c := fb.At(x, y)
			if c.Foreground != glass && !c.Foreground.IsDefault() {
				c.Foreground = dim
			}
			if c.Background != glass && !c.Background.IsDefault() {
				c.Background = dim
			}
			fb.Set(x, y, c)
		}
	}
}

// revealed ends the reveal once it has run its time, or at a key: in the full form the key is
// used up, and in the others it goes on to the floor. It says whether the frame's keys are used.
// Develop's sounds play as their times come, and the short and still forms land as they end; a
// key that ends the reveal plays none of them.
func (f *Floor) revealed(in *engine.Input, now time.Time) bool {
	e := now.Sub(f.phaseAt).Seconds()
	for ; f.form == Full && f.cued < len(developCues) && developCues[f.cued].at <= e; f.cued++ {
		f.cue(developCues[f.cued].name)
	}
	if e >= revealEnd(f.form) {
		f.phase = phFloor
		if f.form != Full {
			f.cue("land")
		}
		return false
	}
	for _, e := range in.KeyEvents() {
		if e.Action == engine.ActionPress {
			f.phase = phFloor
			return f.form == Full
		}
	}
	return true
}
