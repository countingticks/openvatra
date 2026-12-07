// Package passages cuts extracted page text into heading-labelled passages, turns text into search terms and
// scores passages against a query with BM25. It uses the standard library only.
package passages

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Sizes in runes, about 100 to 400 tokens at budget's 3.5 characters per token.
const (
	target = 1000
	maxLen = 1400
	minLen = 350
)

// Passage is a stretch of a page. Heading is the heading trail where it starts ("# A › ## B"), including the
// passage's own heading line when it begins with one.
type Passage struct {
	Index         int
	Heading, Text string
}

// item is one line (or piece of a long line) on its way into a passage.
type item struct {
	text    string
	level   int // 1-6 for a heading line, else 0
	heading bool
}

// Split cuts the text of web.Extract (lines joined by "\n") into passages of about target runes.
func Split(text string) []Passage {
	var out []Passage
	var trail []trailEntry
	var lines []string
	size := 0
	heading := ""
	flush := func() {
		if len(lines) > 0 {
			out = append(out, Passage{Heading: heading, Text: strings.Join(lines, "\n")})
		}
		lines, size = nil, 0
	}
	for _, it := range items(text) {
		if it.heading {
			flush()
			for len(trail) > 0 && trail[len(trail)-1].level >= it.level {
				trail = trail[:len(trail)-1]
			}
			trail = append(trail, trailEntry{it.level, it.text})
			heading = joinTrail(trail)
		} else if n := utf8.RuneCountInString(it.text); len(lines) > 0 && size+1+n > target {
			flush()
		}
		n := utf8.RuneCountInString(it.text)
		if len(lines) > 0 {
			size++
		}
		lines = append(lines, it.text)
		size += n
	}
	flush()
	if len(out) == 0 {
		return nil
	}
	out = join(out)
	for i := range out {
		out[i].Index = i
	}
	return out
}

type trailEntry struct {
	level int
	line  string
}

func joinTrail(t []trailEntry) string {
	parts := make([]string, len(t))
	for i, e := range t {
		parts[i] = e.line
	}
	return strings.Join(parts, " › ")
}

// items trims the lines, drops empty ones and cuts the long ones.
func items(text string) []item {
	var out []item
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		level := headingLevel(line)
		for i, piece := range cut(line) {
			out = append(out, item{text: piece, level: level, heading: level > 0 && i == 0})
		}
	}
	return out
}

func headingLevel(line string) int {
	n := 0
	for n < len(line) && line[n] == '#' {
		n++
	}
	if n >= 1 && n <= 6 && n < len(line) && line[n] == ' ' {
		return n
	}
	return 0
}

// cut splits a line over maxLen at the last sentence end, else the last whitespace, else at maxLen.
func cut(line string) []string {
	r := []rune(line)
	if len(r) <= maxLen {
		return []string{line}
	}
	var out []string
	for len(r) > maxLen {
		at := cutAt(r)
		if piece := strings.TrimSpace(string(r[:at])); piece != "" {
			out = append(out, piece)
		}
		r = []rune(strings.TrimSpace(string(r[at:])))
	}
	if len(r) > 0 {
		out = append(out, string(r))
	}
	return out
}

func cutAt(r []rune) int {
	for j := maxLen - 1; j > 0; j-- {
		if (r[j] == '.' || r[j] == '!' || r[j] == '?') && unicode.IsSpace(r[j+1]) {
			return j + 1
		}
	}
	for k := maxLen; k > 0; k-- {
		if unicode.IsSpace(r[k]) {
			return k
		}
	}
	return maxLen
}

// join merges each passage under minLen into the next one with the same Heading, else the previous one.
func join(ps []Passage) []Passage {
	for changed := true; changed; {
		changed = false
		for i := range ps {
			if utf8.RuneCountInString(ps[i].Text) >= minLen {
				continue
			}
			switch {
			case i+1 < len(ps) && ps[i+1].Heading == ps[i].Heading:
				ps[i].Text += "\n" + ps[i+1].Text
				ps = append(ps[:i+1], ps[i+2:]...)
			case i > 0 && ps[i-1].Heading == ps[i].Heading:
				ps[i-1].Text += "\n" + ps[i].Text
				ps = append(ps[:i], ps[i+1:]...)
			default:
				continue
			}
			changed = true
			break
		}
	}
	return ps
}
