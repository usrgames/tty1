package floor

import "glonk.dev/engine"

// A letter is letterCols cells wide and letterRows tall. Small letters sit in the lower five rows.
const (
	letterCols = 5
	letterRows = 7
)

// letters are the studio's own drawings, a # for each lit cell, copied from the site's
// internal/brand/letters.go: letters_test.go holds the two the same.
var letters = map[rune][letterRows]string{
	' ': {".....", ".....", ".....", ".....", ".....", ".....", "....."},
	'#': {".#.#.", ".#.#.", "#####", ".#.#.", "#####", ".#.#.", ".#.#."},
	'!': {"..#..", "..#..", "..#..", "..#..", "..#..", ".....", "..#.."},
	'/': {"....#", "....#", "...#.", "..#..", ".#...", "#....", "#...."},
	'(': {"...#.", "..#..", ".#...", ".#...", ".#...", "..#..", "...#."},
	')': {".#...", "..#..", "...#.", "...#.", "...#.", "..#..", ".#..."},
	'.': {".....", ".....", ".....", ".....", ".....", ".##..", ".##.."},
	'1': {"..#..", ".##..", "..#..", "..#..", "..#..", "..#..", ".###."},
	'6': {"..##.", ".#...", "#....", "####.", "#...#", "#...#", ".###."},
	'a': {".....", ".....", ".###.", "....#", ".####", "#...#", ".####"},
	'b': {"#....", "#....", "#.##.", "##..#", "#...#", "#...#", "####."},
	'c': {".....", ".....", ".###.", "#....", "#....", "#....", ".###."},
	'd': {"....#", "....#", ".##.#", "#..##", "#...#", "#...#", ".####"},
	'e': {".....", ".....", ".###.", "#...#", "#####", "#....", ".###."},
	'f': {"..##.", ".#...", "####.", ".#...", ".#...", ".#...", ".#..."},
	'g': {".....", ".....", ".####", "#...#", ".####", "....#", ".###."},
	'h': {"#....", "#....", "#.##.", "##..#", "#...#", "#...#", "#...#"},
	'i': {"..#..", ".....", ".##..", "..#..", "..#..", "..#..", ".###."},
	'k': {"#....", "#....", "#..#.", "#.#..", "##...", "#.#..", "#..#."},
	'l': {".##..", "..#..", "..#..", "..#..", "..#..", "..#..", ".###."},
	'm': {".....", ".....", "##.#.", "#.#.#", "#.#.#", "#...#", "#...#"},
	'n': {".....", ".....", "#.##.", "##..#", "#...#", "#...#", "#...#"},
	'o': {".....", ".....", ".###.", "#...#", "#...#", "#...#", ".###."},
	'p': {".....", ".....", "####.", "#...#", "####.", "#....", "#...."},
	'r': {".....", ".....", "#.##.", "##..#", "#....", "#....", "#...."},
	's': {".....", ".....", ".####", "#....", ".###.", "....#", "####."},
	't': {".#...", ".#...", "####.", ".#...", ".#...", ".#..#", "..##."},
	'u': {".....", ".....", "#...#", "#...#", "#...#", "#..##", ".##.#"},
	'v': {".....", ".....", "#...#", "#...#", "#...#", ".#.#.", "..#.."},
	'w': {".....", ".....", "#...#", "#...#", "#.#.#", "#.#.#", ".#.#."},
	'y': {".....", ".....", "#...#", "#...#", ".####", "....#", ".###."},
}

type pt struct{ x, y int }

// lettered reports whether text is some characters, each with a drawing.
func lettered(text string) bool {
	for _, r := range text {
		if _, ok := letters[r]; !ok {
			return false
		}
	}
	return text != ""
}

// cells returns the lit cells of text and its width, one empty column between letters.
func cells(text string) ([]pt, int) {
	var on []pt
	n := 0
	for _, r := range text {
		for y, row := range letters[r] {
			for x, c := range row {
				if c == '#' {
					on = append(on, pt{n*(letterCols+1) + x, y})
				}
			}
		}
		n++
	}
	return on, max(0, n*(letterCols+1)-1)
}

// quads are the quadrant blocks by their lit corners: 1 top left, 2 top right, 4 bottom left,
// 8 bottom right.
var quads = []rune(" ▘▝▀▖▌▞▛▗▚▐▜▄▙▟█")

// quarter folds lit cells four to a terminal cell, for a window too narrow for the letters.
func quarter(on []pt) map[pt]int {
	bits := map[pt]int{}
	for _, c := range on {
		bits[pt{c.x / 2, c.y / 2}] |= 1 << (c.y%2*2 + c.x%2)
	}
	return bits
}

// drawLetters draws text's lit cells from (x, y) in one colour: whole cells, or quartered.
func drawLetters(fb *engine.FrameBuffer, x, y int, text string, quartered bool, fg engine.Color) {
	on, _ := cells(text)
	if quartered {
		for p, b := range quarter(on) {
			fb.Set(x+p.x, y+p.y, engine.Cell{Character: quads[b], Foreground: fg, Background: glass})
		}
		return
	}
	for _, c := range on {
		fb.Set(x+c.x, y+c.y, engine.Cell{Character: '█', Foreground: fg, Background: glass})
	}
}
