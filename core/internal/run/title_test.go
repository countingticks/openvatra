package run

import (
	"strings"
	"testing"

	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/store"
)

func TestATemporaryChatGetsNoModelTitle(t *testing.T) {
	text := "tell me a story about a fox"
	keep := func(f *fixture, chatID string) {
		f.t.Helper()
		if _, err := f.store.Log().Append(bg, "chat:"+chatID, event.ChatTemporary{}); err != nil {
			f.t.Fatal(err)
		}
	}
	check := func(f *fixture, chatID string) {
		f.t.Helper()
		if n := len(f.titleRequests()); n != 0 {
			f.t.Errorf("%d title requests, want none", n)
		}
		if title, source := f.chatTitle(chatID); title != text || source != "auto" {
			f.t.Errorf("title %q (%s), want the one cut from the first message", title, source)
		}
	}

	t.Run("while it is temporary", func(t *testing.T) {
		f := newTitleFixture(t, answer("a1"), answer("Unwanted"))
		ref := f.start(Spec{Model: "m1", Text: text, RequestID: "r1", Temporary: true})
		f.finished(ref.RunID)
		check(f, ref.ChatID)
	})

	t.Run("nor when it is kept while its first answer is written, or after", func(t *testing.T) {
		f := newTitleFixture(t, answer("a1"), answer("a2"), answer("Unwanted"))
		release := f.model.holdCall(1)
		ref := f.start(Spec{Model: "m1", Text: text, RequestID: "r1", Temporary: true})
		f.entered()
		keep(f, ref.ChatID)
		release()
		f.finished(ref.RunID)
		f.say(ref.ChatID, "go on")
		check(f, ref.ChatID)
	})

	t.Run("nor when it is kept before its first run is resumed", func(t *testing.T) {
		f := newTitleFixture(t, answer("Unwanted"))
		f.model.holdCall(1)
		ref := f.start(Spec{Model: "m1", Text: text, RequestID: "r1", Temporary: true})
		f.entered()
		f.eng.Close()
		keep(f, ref.ChatID)
		f.newEngine(answer("a1"), answer("Unwanted"))
		if err := f.eng.Recover(bg); err != nil {
			t.Fatal(err)
		}
		if err := f.eng.Resume(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
		f.finished(ref.RunID)
		check(f, ref.ChatID)
	})
}

func TestCleanTitle(t *testing.T) {
	long := strings.Repeat("word ", 19) + "words" // 100 runes
	cases := []struct {
		name, in, want string
	}{
		{"plain", "Trip to Cluj", "Trip to Cluj"},
		{"quotes and a trailing period", `"Trip to Cluj."`, "Trip to Cluj"},
		{"curly quotes and emphasis", "**“Trip to Cluj”**", "Trip to Cluj"},
		{"backticks", "`Trip to Cluj`", "Trip to Cluj"},
		{"guillemets inside single quotes", "'«Voyage à Cluj»'", "Voyage à Cluj"},
		{"a Title label in any case", "TITLE: Trip to Cluj!", "Trip to Cluj"},
		{"a label then quotes", `Title: "Trip to Cluj"`, "Trip to Cluj"},
		{"first non-empty line only", "\n\n  Trip to Cluj\nA second line", "Trip to Cluj"},
		{"trailing ellipsis and colon", "Trip to Cluj…:", "Trip to Cluj"},
		{"whitespace collapsed", "Trip   to\tCluj", "Trip to Cluj"},
		{"a 100-rune title is cut", long, store.CutTitle(long)},
		{"blank", " \n\t ", ""},
		{"empty", "", ""},
		{"only quotes", `""`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cleanTitle(tc.in); got != tc.want {
				t.Fatalf("cleanTitle(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
