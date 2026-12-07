package passages_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/countingticks/openvatra/core/internal/passages"
)

// words returns n runes of "lorem " repeated, trimmed.
func words(n int) string {
	return strings.TrimSpace(string([]rune(strings.Repeat("lorem ", n/6+1))[:n]))
}

func texts(ps []passages.Passage) string {
	parts := make([]string, len(ps))
	for i, p := range ps {
		parts[i] = p.Text
	}
	return strings.Join(parts, "\n")
}

func runes(s string) int { return utf8.RuneCountInString(s) }

func TestSplitBlank(t *testing.T) {
	for _, in := range []string{"", "  \n\t\n  "} {
		if got := passages.Split(in); got != nil {
			t.Errorf("Split(%q) = %v, want nil", in, got)
		}
	}
}

func TestSplitShortTextIsOnePassage(t *testing.T) {
	got := passages.Split("hello\nworld")
	if len(got) != 1 || got[0].Heading != "" || got[0].Index != 0 || got[0].Text != "hello\nworld" {
		t.Errorf("got %+v", got)
	}
}

func TestSplitHeadingTrail(t *testing.T) {
	text := strings.Join([]string{
		"# A", words(500), "## B", words(500), "### C", words(500), "## D", words(500),
	}, "\n")
	got := passages.Split(text)
	want := []struct{ heading, start string }{
		{"# A", "# A"},
		{"# A › ## B", "## B"},
		{"# A › ## B › ### C", "### C"},
		{"# A › ## D", "## D"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d passages, want %d", len(got), len(want))
	}
	for i, w := range want {
		if got[i].Heading != w.heading || !strings.HasPrefix(got[i].Text, w.start+"\n") || got[i].Index != i {
			t.Errorf("passage %d = {%d %q %.12q}, want heading %q starting %q", i, got[i].Index, got[i].Heading, got[i].Text, w.heading, w.start)
		}
	}
}

func TestSplitFillsToTargetAndJoinsShortTail(t *testing.T) {
	lines := []string{"# H"}
	for i := 1; i <= 10; i++ {
		lines = append(lines, strings.Repeat(string(rune('a'+i-1)), 300))
	}
	input := strings.Join(lines, "\n")
	got := passages.Split(input)
	if len(got) != 3 {
		t.Fatalf("got %d passages, want 3", len(got))
	}
	for i, wantLines := range []int{4, 3, 4} {
		if n := strings.Count(got[i].Text, "\n") + 1; n != wantLines {
			t.Errorf("passage %d has %d lines, want %d", i, n, wantLines)
		}
		if got[i].Heading != "# H" {
			t.Errorf("passage %d heading %q", i, got[i].Heading)
		}
	}
	if texts(got) != input {
		t.Error("joined passages differ from the input")
	}
}

func TestSplitLongLine(t *testing.T) {
	sentence := strings.Repeat("a", 58) + ". "
	t.Run("sentence ends", func(t *testing.T) {
		input := strings.TrimSpace(strings.Repeat(sentence, 50))
		got := passages.Split(input)
		if len(got) < 2 {
			t.Fatalf("got %d passages", len(got))
		}
		for _, p := range got[:len(got)-1] {
			if !strings.HasSuffix(p.Text, ".") {
				t.Errorf("passage ends with %q", p.Text[len(p.Text)-5:])
			}
		}
		if strings.ReplaceAll(texts(got), "\n", " ") != input {
			t.Error("joined passages differ from the input")
		}
	})
	t.Run("whitespace", func(t *testing.T) {
		input := strings.TrimSpace(strings.Repeat("lorem ipsum ", 250))
		got := passages.Split(input)
		if len(got) < 2 {
			t.Fatalf("got %d passages", len(got))
		}
		for _, p := range got {
			if !strings.HasPrefix(p.Text, "lorem") && !strings.HasPrefix(p.Text, "ipsum") ||
				!strings.HasSuffix(p.Text, "lorem") && !strings.HasSuffix(p.Text, "ipsum") {
				t.Errorf("passage is not whole words: %.10q … %q", p.Text, p.Text[len(p.Text)-8:])
			}
		}
	})
	t.Run("no spaces", func(t *testing.T) {
		got := passages.Split(strings.Repeat("x", 3000))
		if len(got) != 2 || runes(got[0].Text) != 1400 || runes(got[1].Text) != 1601 {
			t.Errorf("got %d passages", len(got))
			for _, p := range got {
				t.Logf("%d runes", runes(p.Text))
			}
		}
	})
}

func TestSplitJoinsShortPassages(t *testing.T) {
	t.Run("short then long under one heading", func(t *testing.T) {
		// the 1,200-rune line cannot share a passage with the 100-rune one (1,301 > target)
		got := passages.Split(words(100) + "\n" + words(1200))
		if len(got) != 1 || !strings.HasPrefix(got[0].Text, "lorem") || runes(got[0].Text) < 1290 {
			t.Fatalf("got %d passages", len(got))
		}
	})
	t.Run("last short passage joins the one before", func(t *testing.T) {
		got := passages.Split(strings.Join([]string{"# H", words(900), words(100)}, "\n"))
		if len(got) != 1 {
			t.Fatalf("got %d passages, want 1", len(got))
		}
	})
	t.Run("never across headings", func(t *testing.T) {
		got := passages.Split("## Price\n$5\n## Notes\n" + words(600))
		if len(got) != 2 || got[0].Text != "## Price\n$5" {
			t.Errorf("got %+v", got)
		}
	})
}

func TestSplitKeepsListItemsAndTabRows(t *testing.T) {
	got := passages.Split("- a\nx\ty")
	if len(got) != 1 || got[0].Text != "- a\nx\ty" {
		t.Errorf("got %+v", got)
	}
}
