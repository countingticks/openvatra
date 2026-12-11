package run

import (
	"strings"
	"unicode/utf8"
)

// A small model can fall into a loop, writing one block of text over and over until the context is full. The
// answer is checked every loopEvery bytes: it has looped when its end is loopCycles exact copies of one block that
// together cover at least loopSpan bytes. Only the last loopWindow bytes are read, so the check costs the same on a
// long answer, and a block longer than loopWindow/loopCycles is not seen.
const (
	loopEvery  = 256
	loopCycles = 4
	loopSpan   = 2048
	loopWindow = 16 << 10
	loopNeedle = 32 // the end of the text, searched for earlier to find the block's length
)

// loopCut is where to cut s so that one copy of the block it ends repeating is kept; ok is false when s has not
// looped.
func loopCut(s string) (cut int, ok bool) {
	if len(s) < loopSpan {
		return 0, false
	}
	base := max(0, len(s)-loopWindow)
	t := s[base:]
	n := len(t)
	needle := t[n-loopNeedle:]
	// The nearest earlier copy of the needle gives the shortest block; a longer one is tried when it does not repeat.
	for end := n - 1; ; {
		j := strings.LastIndex(t[:end], needle)
		if j < 0 {
			return 0, false
		}
		p := n - loopNeedle - j
		span := max(loopSpan, loopCycles*p)
		if span > n {
			return 0, false
		}
		if t[n-span+p:] == t[n-span:n-p] { // the last span bytes repeat every p bytes
			start := n - span
			for start > 0 && t[start-1] == t[start-1+p] {
				start--
			}
			cut = base + start + p
			for cut < len(s) && !utf8.RuneStart(s[cut]) {
				cut++
			}
			return cut, true
		}
		end = j + loopNeedle - 1
	}
}
