package importer

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// start is the create_time of the fixtures' conversations, in Unix ms.
const start = int64(1700000000000)

// chatgptFixture is the chats of a file in testdata/chatgpt, by id.
func chatgptFixture(t *testing.T, name string) map[string]Chat {
	t.Helper()
	r, err := read(filepath.Join("testdata", "chatgpt", name))
	if err != nil || r.bad != 0 {
		t.Fatalf("read %s: %d bad, %v", name, r.bad, err)
	}
	chats := map[string]Chat{}
	for _, c := range r.chats {
		if c.Source != "chatgpt" {
			t.Errorf("%s: source %q", c.ID, c.Source)
		}
		chats[c.ID] = c
	}
	return chats
}

// said is the texts of a chat's turns, a question then its answer.
func said(c Chat) []string {
	var texts []string
	for _, t := range c.Turns {
		texts = append(texts, t.Text, t.Answer)
	}
	return texts
}

func wantSaid(t *testing.T, c Chat, want ...string) {
	t.Helper()
	if got := said(c); !reflect.DeepEqual(got, want) {
		t.Errorf("%s: %q, want %q", c.ID, got, want)
	}
}

func TestTheOpenBranchIsTheConversation(t *testing.T) {
	chats := chatgptFixture(t, "branches.json")
	wantSaid(t, chats["chosen"], "Question", "Second try")
	wantSaid(t, chats["newest"], "Question", "Second try") // the leaf with the newest time
	wantSaid(t, chats["loop"], "Question", "Answer")
}

func TestWhatChatGPTDoesNotShowStaysOut(t *testing.T) {
	c := chatgptFixture(t, "hidden.json")["hidden"]
	wantSaid(t, c, "Question", "Answer")
}

func TestTheTextOfAMessage(t *testing.T) {
	c := chatgptFixture(t, "text.json")["text"]
	wantSaid(t, c,
		"Spoken words\nTyped words", "````python\nprint(\"```\")\n````",
		"Sources?", "Paris is big. A lone mark, 【kept】.",
		"A kind\nfrom later", "Its answer",
		"Odd metadata", "```\nls\n```")
}

func TestFilesAndPicturesAreNamed(t *testing.T) {
	c := chatgptFixture(t, "files.json")["files"]
	wantSaid(t, c,
		"What do you think?\n\n_Not imported: plan.pdf, 2 pictures_", "Good.",
		"_Not imported: 1 picture_", "A cat.",
		"_Not imported: notes.txt_", "Notes.")
}

func TestMessagesBecomeTurns(t *testing.T) {
	chats := chatgptFixture(t, "turns.json")
	want := Chat{Source: "chatgpt", ID: "turns", Title: "Turns", Created: start, Updated: start + 900_000, Archived: true,
		Turns: []Turn{
			{Text: "One\n\nTwo", Answer: "Let me look.\n\nThree", Model: "gpt-4o", Asked: start + 3000, Answered: start + 5000},
			{Text: "Next", Answer: "Four", Model: "gpt-default", Asked: start + 6000, Answered: start + 7000},
			{Text: "Never answered", Asked: start + 8000},
		}}
	if got := chats["turns"]; !reflect.DeepEqual(got, want) {
		t.Errorf("chat = %+v\nwant   %+v", got, want)
	}
	for _, id := range []string{"empty", "null"} {
		if c, ok := chats[id]; !ok || len(c.Turns) != 0 {
			t.Errorf("%s = %+v, %v; want it without a turn", id, c, ok)
		}
	}
}

func TestTimesNeverGoBackwards(t *testing.T) {
	before := time.Now().UnixMilli()
	chats := chatgptFixture(t, "times.json")
	times := func(c Chat) []int64 {
		out := []int64{c.Created}
		for _, t := range c.Turns {
			out = append(out, t.Asked, t.Answered)
		}
		return append(out, c.Updated)
	}
	const late = start + 5500
	if got, want := times(chats["messages"]), []int64{start + 123, start + 123, late, late, late, late, late, late}; !reflect.DeepEqual(got, want) {
		t.Errorf("messages: %v, want %v", got, want)
	}
	if got, want := times(chats["first"]), []int64{start + 10_000, start + 10_000, start + 20_000, start + 20_000}; !reflect.DeepEqual(got, want) {
		t.Errorf("first: %v, want %v", got, want)
	}
	if c := chats["now"]; c.Created < before || c.Turns[0].Asked != c.Created || c.Created > time.Now().UnixMilli() {
		t.Errorf("now: %+v, want the time of the import", c)
	}
}

func TestAConversationWithoutAnIDIsFoundByItsContent(t *testing.T) {
	id := func(conversation string) string {
		t.Helper()
		r, err := read(writeFile(t, "a.json", []byte("["+conversation+"]")))
		if err != nil || len(r.chats) != 1 {
			t.Fatalf("read %+v, %v", r, err)
		}
		return r.chats[0].ID
	}
	none := conversation("")
	first := id(none)
	if first == "" || id(none) != first || id(strings.Replace(none, "Question", "Another", 1)) == first {
		t.Errorf("id = %q, want one of the content", first)
	}
}

func TestSourceMarks(t *testing.T) {
	for in, want := range map[string]string{
		"Rain\ue200cite\ue202turn0search1\ue202turn0search2\ue201.":                       "Rain.",
		"In \ue200entity\ue202[\"city\",\"Paris\",\"capital of France\"]\ue201 it rains.": "In Paris it rains.",
		"In \ue200entity\ue202[broken\ue201 it rains.":                                    "In  it rains.",
		"See \ue200url\ue202The forecast\ue202https://example.com\ue201 today.":           "See The forecast today.",
		"See \ue200url\ue201 and \ue203that\ue204, a cut one \ue200cite\ue202turn0":       "See  and that, a cut one citeturn0",
		"As the file says【4:0†notes.txt】, and 【this】 stays.":                              "As the file says, and 【this】 stays.",
	} {
		if got := withoutSources(in); got != want {
			t.Errorf("withoutSources(%q) = %q, want %q", in, got, want)
		}
	}
}
