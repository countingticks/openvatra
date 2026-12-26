package budget

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/countingticks/openvatra/core/internal/provider"
)

func pieceLines(piece []Message) string {
	r := CompactRequest("m", "", false, "SYS", "", "", piece, NewWindow(8192))
	return r.Messages[1].Parts[0].Text
}

func TestSummaryMax(t *testing.T) {
	// min(AnswerRoom, Target/2): 8,192 → min(2048, 1536); 16,384 → min(4096, 3072)
	if got := SummaryMax(NewWindow(8192)); got != 1536 {
		t.Errorf("8192: %d", got)
	}
	if got := SummaryMax(NewWindow(16384)); got != 3072 {
		t.Errorf("16384: %d", got)
	}
}

func TestPieces(t *testing.T) {
	w := NewWindow(8192) // limit = 6144 - 20 - 3072 - 16 = 3036

	t.Run("everything fits one piece", func(t *testing.T) {
		p := Pieces(chat(3, 20), w, 20)
		if len(p) != 1 || len(p[0]) != 6 {
			t.Fatalf("pieces = %d", len(p))
		}
	})

	t.Run("no messages, no pieces", func(t *testing.T) {
		if p := Pieces(nil, w, 20); len(p) != 0 {
			t.Fatalf("pieces = %v", p)
		}
	})

	t.Run("a long history splits oldest first, each piece within budget", func(t *testing.T) {
		msgs := chat(10, 400)
		pieces := Pieces(msgs, w, 20)
		if len(pieces) < 2 {
			t.Fatalf("pieces = %d", len(pieces))
		}
		var seq int64
		for _, p := range pieces {
			cost := 0
			for _, m := range p {
				if m.Seq <= seq {
					t.Fatalf("seq %d after %d", m.Seq, seq)
				}
				seq = m.Seq
				l, _ := line(m)
				cost += EstimateTokens(l)
			}
			if cost > 3036 {
				t.Fatalf("piece costs %d", cost)
			}
		}
		if seq != 20 {
			t.Fatalf("last seq = %d", seq)
		}
	})

	// cutLine is the line of the only message of the only piece m makes.
	cutLine := func(t *testing.T, m Message) string {
		t.Helper()
		p := Pieces([]Message{m}, w, 20)
		if len(p) != 1 || len(p[0]) != 1 {
			t.Fatalf("pieces = %d", len(p))
		}
		l, _ := line(p[0][0])
		return l
	}
	mark := regexp.MustCompile(`\n\[… (\d+) characters cut …\]\n`)

	t.Run("a single message over the budget is cut in the middle and marked", func(t *testing.T) {
		text := "HEAD " + words(5000) + " TAIL"
		l := cutLine(t, msg(1, "user", text))
		marks := mark.FindAllStringSubmatch(l, -1)
		if !strings.HasPrefix(l, "User: HEAD ") || !strings.HasSuffix(l, " TAIL") || len(marks) != 1 || EstimateTokens(l) > 3036 {
			t.Fatalf("line of %d tokens, %d marks: %.40q", EstimateTokens(l), len(marks), l)
		}
		left, err := strconv.Atoi(marks[0][1])
		kept := utf8.RuneCountInString(l) - len("User: ") - utf8.RuneCountInString(marks[0][0])
		if err != nil || left+kept != utf8.RuneCountInString(text) {
			t.Fatalf("%d left out + %d kept, want %d", left, kept, utf8.RuneCountInString(text))
		}
	})

	t.Run("a cut message keeps more of its start than of its end, about 60 to 40", func(t *testing.T) {
		parts := mark.Split(cutLine(t, msg(1, "user", words(5000))), -1)
		if len(parts) != 2 {
			t.Fatalf("parts = %d", len(parts))
		}
		start, end := len(parts[0])-len("User: "), len(parts[1])
		if share := float64(start) / float64(start+end); share < 0.59 || share > 0.61 {
			t.Fatalf("start %d, end %d: share %.3f", start, end, share)
		}
	})

	t.Run("a long run of digits is cut to the budget", func(t *testing.T) {
		if l := cutLine(t, msg(1, "user", strings.Repeat("7", 9000))); EstimateTokens(l) > 3036 {
			t.Fatalf("line of %d tokens", EstimateTokens(l))
		}
	})

	t.Run("a cut message names its image once", func(t *testing.T) {
		l := cutLine(t, withImages(msg(1, "user", words(5000)), "a.png"))
		if n := strings.Count(l, "[image: a.png]"); n != 1 {
			t.Fatalf("placeholder appears %d times", n)
		}
	})

	t.Run("the text typed after a long file survives the cut", func(t *testing.T) {
		m := msg(1, "user", "what is this?")
		m.Files = []File{{Name: "notes.txt", Text: words(5000)}}
		if l := cutLine(t, m); !strings.HasSuffix(l, "what is this?") {
			t.Fatalf("line ends %q", l[len(l)-40:])
		}
	})

	t.Run("a searched file is its line, without its text", func(t *testing.T) {
		m := withFiles(msg(1, "user", "what is this?"), File{Name: "notes.txt", Text: "FILEBODY", Searched: true})
		got := pieceLines(Pieces([]Message{m}, w, 20)[0])
		if !strings.Contains(got, "User: "+searchedLine("notes.txt")+"\n\nwhat is this?\n") || strings.Contains(got, "FILEBODY") {
			t.Fatalf("piece = %q", got)
		}
	})

	t.Run("a cut message renders its attachments once and leaves the caller's message alone", func(t *testing.T) {
		long := msg(1, "user", words(5000))
		long.Files = []File{{Name: "notes.txt", Text: "FILEBODY"}}
		p := Pieces([]Message{long}, w, 20)
		if n := strings.Count(pieceLines(p[0]), "FILEBODY"); n != 1 {
			t.Fatalf("file block appears %d times", n)
		}
		if len(long.Files) != 1 {
			t.Fatalf("caller's files = %v", long.Files)
		}
	})

	t.Run("reasoning, failed and retracted messages are left out", func(t *testing.T) {
		failed := msg(3, "assistant", "FAILED")
		failed.Failed = true
		gone := msg(4, "user", "RETRACTED")
		gone.Retracted = true
		p := Pieces([]Message{msg(1, "user", "q"), reasoned(2, "a", "THOUGHTS"), failed, gone}, w, 20)
		text := pieceLines(p[0])
		if len(p[0]) != 2 || strings.Contains(text, "THOUGHTS") || strings.Contains(text, "FAILED") || strings.Contains(text, "RETRACTED") {
			t.Fatalf("text = %q", text)
		}
	})
}

func TestNowCut(t *testing.T) {
	retracted := msg(5, "user", "q3 gone")
	retracted.Retracted = true
	failed := msg(4, "assistant", "a2")
	failed.Failed = true
	cases := []struct {
		name string
		msgs []Message
		cut  int64
		ok   bool
	}{
		{"three turns", chat(3, 5), 0, false},
		{"four turns", chat(4, 5), 5, true},
		{"six turns", chat(6, 5), 9, true},
		{"a leading assistant message belongs to the first turn", append([]Message{msg(0, "assistant", "a0")}, chat(4, 5)...), 5, true},
		{"a retracted user message starts no turn", []Message{
			msg(1, "user", "q1"), msg(2, "assistant", "a1"), msg(3, "user", "q2"), msg(4, "assistant", "a2"),
			retracted, msg(6, "user", "q3"), msg(7, "assistant", "a3"),
		}, 0, false},
		{"a failed answer stays in its turn", []Message{
			msg(1, "user", "q1"), msg(2, "assistant", "a1"), msg(3, "user", "q2"), failed,
			msg(5, "user", "q3"), msg(6, "assistant", "a3"), msg(7, "user", "q4"), msg(8, "assistant", "a4"),
		}, 5, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cut, ok := NowCut(c.msgs)
			if cut != c.cut || ok != c.ok {
				t.Fatalf("NowCut = %d, %v; want %d, %v", cut, ok, c.cut, c.ok)
			}
		})
	}
}

func TestCompactRequest(t *testing.T) {
	w := NewWindow(8192)
	piece := []Message{msg(1, "user", "hi"), msg(2, "assistant", "hello"), msg(3, "tool", "result")}

	r := CompactRequest("m", "k", true, "SYS", "", "", piece, w)
	want := "Previous summary:\nnone\n\nConversation to summarise:\nUser: hi\n\nAssistant: hello\n\nTool: result\n\nWrite the new summary."
	if r.Model != "m" || !r.NoThinking || !r.Summary || r.MaxOut != SummaryMax(w) || r.CacheKey != "k" || !r.Private || len(r.Messages) != 2 ||
		r.Messages[0].Role != "system" || r.Messages[0].Parts[0].Text != "SYS" || r.Messages[1].Role != "user" ||
		r.Messages[1].Parts[0].Text != want {
		t.Fatalf("request = %+v", r)
	}

	t.Run("an image is its placeholder, never a part", func(t *testing.T) {
		shot := withImages(msg(1, "user", "look"), "a.png")
		pieces := Pieces([]Message{shot}, w, 20)
		if len(pieces) != 1 {
			t.Fatalf("pieces = %d", len(pieces))
		}
		r := CompactRequest("m", "", false, "SYS", "", "", pieces[0], w)
		for _, m := range r.Messages {
			if len(m.Parts) != 1 || m.Parts[0].Kind != provider.PartText {
				t.Fatalf("parts = %+v", m.Parts)
			}
		}
		if got := r.Messages[1].Parts[0].Text; !strings.Contains(got, "User: [image: a.png]\n\nlook") {
			t.Fatalf("user = %q", got)
		}
	})

	r = CompactRequest("m", "", false, "SYS", "OLD", "", piece, w)
	if !strings.HasPrefix(r.Messages[1].Parts[0].Text, "Previous summary:\nOLD\n\n") {
		t.Fatalf("user = %q", r.Messages[1].Parts[0].Text)
	}

	r = CompactRequest("m", "", false, "SYS", "", "dates", piece, w)
	if got := r.Messages[1].Parts[0].Text; !strings.HasSuffix(got, "Tool: result\n\nFocus the summary on: dates\n\nWrite the new summary.") {
		t.Fatalf("user = %q", got)
	}
}
