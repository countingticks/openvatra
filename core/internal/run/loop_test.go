package run

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLoopCut(t *testing.T) {
	block := "The E92 is also subject to various safety recalls, which required a comprehensive recall program. "
	var varied strings.Builder
	for i := range 200 {
		varied.WriteString("A sentence that says something new each time, number " + strconv.Itoa(i*i) + ". ")
	}

	t.Run("an answer that ends in copies of one block is cut after the first copy", func(t *testing.T) {
		s := "Intro text. " + strings.Repeat(block, 30)
		cut, ok := loopCut(s)
		// The repeating text starts at the ". " before the first copy, so the kept copy is that rotation of it.
		if !ok || s[:cut] != "Intro text. "+strings.TrimSuffix(block, ". ") {
			t.Fatalf("cut = %d, %t; kept %q", cut, ok, s[:cut])
		}
	})

	t.Run("a short block repeated over the span is a loop", func(t *testing.T) {
		s := "Start: " + strings.Repeat("0, ", 1000)
		cut, ok := loopCut(s)
		if !ok || s[:cut] != "Start: 0," {
			t.Fatalf("cut = %d, %t; kept %q", cut, ok, s[:cut])
		}
	})

	t.Run("text that never repeats exactly is no loop", func(t *testing.T) {
		if _, ok := loopCut(varied.String()); ok {
			t.Fatal("varied prose taken for a loop")
		}
	})

	t.Run("three copies of a long block are no loop yet", func(t *testing.T) {
		long := strings.Repeat("y", 900) + "|"
		if _, ok := loopCut(varied.String() + strings.Repeat(long, 3)); ok {
			t.Fatal("three copies taken for a loop")
		}
		if _, ok := loopCut(varied.String() + strings.Repeat(long, 4)); !ok {
			t.Fatal("four copies not taken for a loop")
		}
	})

	t.Run("a table with similar rows and a code block with repeated lines are no loop", func(t *testing.T) {
		var table strings.Builder
		table.WriteString("| n | square |\n|---|---|\n")
		for i := range 300 {
			table.WriteString("| " + strconv.Itoa(i) + " | " + strconv.Itoa(i*i) + " |\n")
		}
		if _, ok := loopCut(table.String()); ok {
			t.Fatal("table taken for a loop")
		}
		code := "```go\n" + strings.Repeat("\tx++\n", 20) + "```\n" + varied.String()
		if _, ok := loopCut(code); ok {
			t.Fatal("code taken for a loop")
		}
	})

	t.Run("a cut never splits a character", func(t *testing.T) {
		s := "é" + strings.Repeat("é and ü ", 400)
		cut, ok := loopCut(s)
		if !ok || !strings.HasPrefix(s, s[:cut]) || !utf8ValidEnd(s[:cut]) {
			t.Fatalf("cut = %d, %t", cut, ok)
		}
	})

	t.Run("a loop that repeated sentences first is cut before the paragraph where they started", func(t *testing.T) {
		intro := "The E92 coupe arrived in 2006 with a new body. Its engines ranged from four to eight cylinders.\n\n"
		drift := "The chassis is light and stiff. The chassis is light and stiff. It meets every standard.\n\n" +
			"The chassis is light and stiff. It meets every standard. It meets every standard.\n\n"
		s := intro + drift + strings.Repeat("It meets every standard. The chassis is light and stiff.\n\n", 60)
		cut, ok := loopCut(s)
		if !ok || s[:cut] != intro {
			t.Fatalf("cut = %d, %t; kept %q", cut, ok, s[:cut])
		}
	})

	t.Run("short sentences that repeat in any text do not move the cut", func(t *testing.T) {
		s := varied.String() + "No. Okay. Done.\n" + strings.Repeat("Checking the output once more for anything hidden. ", 60)
		cut, ok := loopCut(s)
		if !ok || cut < len(varied.String()) {
			t.Fatalf("cut = %d, %t, want after %d", cut, ok, len(varied.String()))
		}
	})

	t.Run("a block of several kilobytes is seen", func(t *testing.T) {
		var block strings.Builder
		for i := range 120 {
			block.WriteString("Section line " + strconv.Itoa(i) + " of a long repeated part.\n")
		}
		if block.Len() < 4096 {
			t.Fatalf("block is %d bytes", block.Len())
		}
		s := varied.String() + strings.Repeat(block.String(), 5)
		cut, ok := loopCut(s)
		if !ok || cut > len(varied.String())+block.Len() {
			t.Fatalf("cut = %d, %t", cut, ok)
		}
	})

	t.Run("text that almost repeats is checked within a few milliseconds", func(t *testing.T) {
		// Every earlier copy of the end looks like a block length; each fails, at the far end of the span.
		s := "x" + strings.Repeat("ab", 16<<10) + "c" + strings.Repeat("ab", 900)
		start := time.Now()
		for n := loopEvery; n <= len(s); n += loopEvery {
			loopCut(s[:n])
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("checking took %v", d)
		}
	})

	t.Run("text shorter than the span is no loop", func(t *testing.T) {
		if _, ok := loopCut(strings.Repeat("ab", 100)); ok {
			t.Fatal("short text taken for a loop")
		}
	})
}

func utf8ValidEnd(s string) bool { return strings.ToValidUTF8(s, "?") == s }
