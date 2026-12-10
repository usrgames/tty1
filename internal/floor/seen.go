package floor

import "time"

// Form is how the floor opens on a terminal: the title and a reveal of the floor, in one of
// three forms, or neither. The zero Form is Off, the floor at once.
type Form int

const (
	// Off is no title: the floor in its first frame.
	Off Form = iota
	// Full is the sign rising on the title, then Develop: the floor up out of the dark.
	Full
	// Short is the title whole at once, then the floor warming as one.
	Short
	// Still is the title whole and held, then the floor in four whole steps.
	Still
)

// introWords are the forms by the words TTY1_INTRO and the You page's row say them, in the row's
// order.
var introWords = []string{"full", "still", "short", "off"}

var formOf = map[string]Form{"full": Full, "still": Still, "short": Short, "off": Off}

// Opening is the form the floor opens in, from TTY1_INTRO's word, what floor.json in dir keeps,
// the moment, this tty1's version, NO_COLOR and a slow link to the terminal.
func Opening(dir, word string, now time.Time, version string, noColor, slow bool) Form {
	return opening(word, load(dir), day(now), version, noColor, slow)
}

// opening is the rule: the word is TTY1_INTRO's if it is one of the four, else the setting kept,
// else full; and the full form plays only when due, on the arcade's first day it is launched, on
// a first run and after an update. Colour and time decide nothing else.
func opening(word string, s state, today, version string, noColor, slow bool) Form {
	form, ok := formOf[word]
	if !ok {
		if form, ok = formOf[s.Intro]; !ok {
			form = Full
		}
	}
	switch {
	case form == Off:
		return Off
	case noColor || slow || form == Still:
		return Still
	case form == Short:
		return Short
	case s.IntroDay != today || s.IntroVersion != version:
		return Full
	}
	return Short
}

// played notes in dir that the full form played today at version, so that the day's later
// launches are short. A note that cannot be written leaves the next launch full, which is no
// reason to stop.
func played(dir string, now time.Time, version string) {
	s := load(dir)
	s.IntroDay, s.IntroVersion = day(now), version
	_ = s.save(dir)
}

// choose keeps the intro's setting in dir. Choosing full forgets the day it last played, so that
// the next launch shows it. It returns what it kept, or tried to: a write that fails is ignored.
func choose(dir, word string) state {
	s := load(dir)
	s.Intro = word
	if word == "full" {
		s.IntroDay = ""
	}
	_ = s.save(dir)
	return s
}
