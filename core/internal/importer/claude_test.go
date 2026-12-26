package importer

import (
	"path/filepath"
	"reflect"
	"testing"
)

// claudeFixture is the chats of a file in testdata/claude, by id.
func claudeFixture(t *testing.T, name string) map[string]Chat {
	t.Helper()
	r, err := read(filepath.Join("testdata", "claude", name))
	if err != nil || r.bad != 0 {
		t.Fatalf("read %s: %d bad, %v", name, r.bad, err)
	}
	chats := map[string]Chat{}
	for _, c := range r.chats {
		if c.Source != "claude" {
			t.Errorf("%s: source %q", c.ID, c.Source)
		}
		chats[c.ID] = c
	}
	return chats
}

func TestEverythingButTheMessagesMayBeMissing(t *testing.T) {
	chats := claudeFixture(t, "shape.json")
	want := Chat{Source: "claude", ID: "full", Title: "Everything there", Created: start, Updated: start + 10_000,
		Turns: []Turn{{Text: "Question", Answer: "Answer", Model: "claude-sonnet-5", Asked: start + 1500, Answered: start + 2000}}}
	if got := chats["full"]; !reflect.DeepEqual(got, want) {
		t.Errorf("chat = %+v\nwant   %+v", got, want)
	}
	for _, id := range []string{"bare", "odd"} {
		c := chats[id]
		wantSaid(t, c, "Question", "Answer")
		if c.Title != "" || c.Created == 0 || c.Turns[0].Asked != c.Created || c.Turns[0].Model != "" {
			t.Errorf("%s = %+v", id, c)
		}
	}
	if c, ok := chats["none"]; !ok || len(c.Turns) != 0 {
		t.Errorf("none = %+v, %v; want it without a turn", c, ok)
	}
}

func TestTheTextOfAClaudeMessage(t *testing.T) {
	wantSaid(t, claudeFixture(t, "text.json")["text"],
		"Spoken words\n\nTyped words", "Let me look.\n\n    indented code",
		"Only the message's text", "Its answer",
		"Last", "")
}

func TestTheBranchTheUserSawIsTheClaudeConversation(t *testing.T) {
	chats := claudeFixture(t, "tree.json")
	wantSaid(t, chats["leaf"], "Question", "First try")
	wantSaid(t, chats["newest"], "Edited question", "Second try") // the newest child at each step, not the newest leaf
	wantSaid(t, chats["order"], "Question", "Answer", "More", "")
	wantSaid(t, chats["loop"], "Question", "Answer")
	wantSaid(t, chats["rootless"], "Question", "Answer")
}

func TestClaudesAttachedTextsAreFiles(t *testing.T) {
	c := claudeFixture(t, "files.json")["files"]
	wantSaid(t, c,
		"Compare them\n\n_Not imported: scan.pdf, photo.png_", "Done.",
		"", "Read.",
		"_Not imported: image.png, image.png_", "Two pictures.")
	want := [][]File{{{Name: "plan.md", Text: "# Plan"}, {Name: "report.pdf", Text: "The report"}},
		{{Name: "file", Text: "Pasted words"}}, nil}
	for i, turn := range c.Turns {
		if !reflect.DeepEqual(turn.Files, want[i]) {
			t.Errorf("turn %d: files = %+v, want %+v", i, turn.Files, want[i])
		}
	}
}

func TestClaudeMessagesBecomeTurns(t *testing.T) {
	chats := claudeFixture(t, "turns.json")
	want := Chat{Source: "claude", ID: "turns", Title: "Turns", Created: start, Updated: start + 900_000,
		Turns: []Turn{
			{Text: "One\n\nTwo", Answer: "Three\n\nFour", Asked: start + 3000, Answered: start + 5000},
			{Text: "No possible time", Answer: "An earlier time", Asked: start + 5000, Answered: start + 5000},
			{Text: "Never answered", Asked: start + 8000},
		}}
	if got := chats["turns"]; !reflect.DeepEqual(got, want) {
		t.Errorf("chat = %+v\nwant   %+v", got, want)
	}
	if c, ok := chats["empty"]; !ok || len(c.Turns) != 0 {
		t.Errorf("empty = %+v, %v; want it without a turn", c, ok)
	}
}
