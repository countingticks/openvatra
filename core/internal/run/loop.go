package run

import (
	"strings"
	"unicode/utf8"
)

// A small model can fall into a loop, writing one block of text over and over until the context is full. The
// answer is checked every loopEvery bytes: it has looped when its end is loopCycles exact copies of one block that
// together cover at least loopSpan bytes. Only the last loopWindow bytes are read, so the check costs the same on a
// long answer, and a block longer than loopWindow/loopCycles is not seen. At most loopTries block lengths are tried
// per check, so text that almost repeats costs no more than text that does.
const (
	loopEvery  = 256
	loopCycles = 4
	loopSpan   = 2048
	loopWindow = 32 << 10
	loopNeedle = 32 // the end of the text, searched for earlier to find the block's length
	loopTries  = 64
)

// loopCut is where to cut s when it has looped: before the paragraph where its sentences started repeating (see
// repeatsFrom), or else after the first copy of the repeated block. ok is false when s has not looped.
func loopCut(s string) (cut int, ok bool) {
	if cut, ok = exactCut(s); ok {
		cut = repeatsFrom(s[:cut])
	}
	return cut, ok
}

// exactCut is where to cut s so that one copy of the block it ends repeating is kept; ok is false when s does not
// end in loopCycles copies of one block.
func exactCut(s string) (cut int, ok bool) {
	if len(s) < loopSpan {
		return 0, false
	}
	base := max(0, len(s)-loopWindow)
	t := s[base:]
	n := len(t)
	needle := t[n-loopNeedle:]
	// The nearest earlier copy of the needle gives the shortest block; a longer one is tried when it does not repeat.
	for end, try := n-1, 0; try < loopTries; try++ {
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
	return 0, false
}

// minSentence is the shortest sentence repeatsFrom compares; shorter ones ("No.", "Okay.") repeat in any text.
const minSentence = 12

// repeatsFrom is where s, the text before an exact loop, started repeating itself: a model usually repeats whole
// sentences for a while before it locks into one block, and continuing from there loops again. Walking back from the
// end over the last loopWindow bytes, it finds the earliest point after which at least half the text is sentences
// that occur twice or more, and returns the start of the paragraph holding the first repeated sentence after that
// point, so every sentence before the cut appears once. With no such sentence s is returned whole.
func repeatsFrom(s string) int {
	base := max(0, len(s)-loopWindow)
	type sentence struct {
		start, end int
		norm       string
	}
	var all []sentence
	count := map[string]int{}
	t := s[base:]
	for i := 0; i < len(t); {
		j := i
		for j < len(t) && !strings.ContainsRune(".!?\n", rune(t[j])) {
			j++
		}
		for j < len(t) && strings.ContainsRune(".!?", rune(t[j])) {
			j++
		}
		if norm := strings.ToLower(strings.Join(strings.Fields(t[i:j]), " ")); len(norm) >= minSentence {
			all = append(all, sentence{base + i, base + j, norm})
			count[norm]++
		}
		i = max(j, i+1)
	}
	from, repeated, total := len(s), 0, 0
	for k := len(all) - 1; k >= 0; k-- {
		n := all[k].end - all[k].start
		total += n
		if count[all[k].norm] > 1 {
			repeated += n
		}
		if 2*repeated >= total {
			from = all[k].start
		}
	}
	seen := map[string]bool{}
	for _, sn := range all {
		if sn.start >= from && seen[sn.norm] {
			if p := strings.LastIndex(s[:sn.start], "\n\n"); p >= 0 {
				return p + 2
			}
			return sn.start
		}
		seen[sn.norm] = true
	}
	return len(s)
}
