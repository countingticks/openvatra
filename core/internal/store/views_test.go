package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/event"
)

func appendTo(t *testing.T, s *Store, stream string, ps ...event.Payload) []event.Event {
	t.Helper()
	events, err := s.Log().Append(ctx, stream, ps...)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

// newChat starts a chat whose first run is queued with text as its input; both share one request id.
func newChat(t *testing.T, s *Store, text string) (chatID, runID string) {
	t.Helper()
	chatID, runID = NewID(), NewID()
	appendTo(t, s, "chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat"})
	queueRun(t, s, chatID, runID, text)
	return chatID, runID
}

// queueRun opens run runID in chatID with text as its input.
func queueRun(t *testing.T, s *Store, chatID, runID, text string) string {
	t.Helper()
	return queueQuotedRun(t, s, chatID, runID, text)
}

// queueQuotedRun is queueRun with quotes on the input.
func queueQuotedRun(t *testing.T, s *Store, chatID, runID, text string, texts ...string) string {
	t.Helper()
	quotes := make([]event.Quote, len(texts))
	for i, q := range texts {
		quotes[i] = event.Quote{Text: q}
	}
	return queueRepliedRun(t, s, chatID, runID, text, quotes...)
}

// queueRepliedRun is queueRun with quotes, possibly with replies, on the input.
func queueRepliedRun(t *testing.T, s *Store, chatID, runID, text string, quotes ...event.Quote) string {
	t.Helper()
	req := NewID()
	appendTo(t, s, "run:"+runID,
		event.RunQueued{ChatID: chatID, Profile: "chat", Model: "m1", Origin: "user", RequestID: req},
		event.InputReceived{ChatID: chatID, Text: text, Quotes: quotes, RequestID: req})
	return req
}

func answer(chatID, text string, partial bool) event.MessageCompleted {
	return event.MessageCompleted{
		ChatID: chatID, Parts: []event.MessagePart{{Kind: "text", Text: text}}, Partial: partial, Model: "m1",
		Stats: event.MessageStats{PromptTokens: 12, AnswerTokens: 3, Exact: true},
	}
}

// tableRows runs query and prints each row as "[v1 v2 …]", with <nil> for NULL.
func tableRows(t *testing.T, s *Store, query string, args ...any) []string {
	t.Helper()
	rows, err := s.reader().Query(query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%v", vals))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// row is the one row query returns.
func row(t *testing.T, s *Store, query string, args ...any) string {
	t.Helper()
	got := tableRows(t, s, query, args...)
	if len(got) != 1 {
		t.Fatalf("%s: %d rows, want 1: %v", query, len(got), got)
	}
	return got[0]
}

var viewTables = []string{"chats", "runs", "messages", "requests", "projects"}

func TestChatWithRunAndAnswerHasOneRowPerTableAndTheCutTitle(t *testing.T) {
	s, _ := newEventStore(t)
	text := "Please explain how the Rust borrow checker decides when a reference is still alive in a loop"
	chatID, runID := newChat(t, s, text)
	appendTo(t, s, "run:"+runID, answer(chatID, "It tracks lifetimes.", false), event.RunFinished{ChatID: chatID, State: "done"})

	for table, want := range map[string]int{"chats": 1, "runs": 1, "requests": 1, "messages": 2} {
		if got := len(tableRows(t, s, "SELECT * FROM "+table)); got != want {
			t.Errorf("%s has %d rows, want %d", table, got, want)
		}
	}
	if got := row(t, s, "SELECT title, title_source, model, profile FROM chats"); got != "["+CutTitle(text)+" auto m1 chat]" {
		t.Errorf("chat = %s", got)
	}
	msgs := tableRows(t, s, "SELECT role, run_id, parts, partial, failed, retracted FROM messages ORDER BY seq")
	want := []string{
		fmt.Sprintf(`[user %s [{"kind":"text","text":%q}] 0 0 0]`, runID, text),
		fmt.Sprintf(`[assistant %s [{"kind":"text","text":"It tracks lifetimes."}] 0 0 0]`, runID),
	}
	if !slices.Equal(msgs, want) {
		t.Errorf("messages = %v\nwant %v", msgs, want)
	}
	var stats event.MessageStats
	if err := json.Unmarshal([]byte(strings.Trim(row(t, s, "SELECT stats FROM messages WHERE role = 'assistant'"), "[]")), &stats); err != nil {
		t.Fatal(err)
	}
	if stats.PromptTokens != 12 || stats.AnswerTokens != 3 || !stats.Exact {
		t.Errorf("stats = %+v", stats)
	}
}

func TestQuotedInputStoresAQuotePartBeforeTheText(t *testing.T) {
	s, _ := newEventStore(t)
	chatID := NewID()
	appendTo(t, s, "chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat"})
	queueQuotedRun(t, s, chatID, NewID(), "t", "q1 words", "q2 words")

	got := row(t, s, "SELECT parts FROM messages")
	if want := `[[{"kind":"quote","text":"q1 words"},{"kind":"quote","text":"q2 words"},{"kind":"text","text":"t"}]]`; got != want {
		t.Errorf("parts = %s, want %s", got, want)
	}
	if got := row(t, s, "SELECT title FROM chats"); got != "["+CutTitle("t")+"]" {
		t.Errorf("title = %s", got)
	}
}

func TestAMessageWithABlankTextTakesItsTitleFromTheFirstReply(t *testing.T) {
	s, _ := newEventStore(t)
	chatID := NewID()
	appendTo(t, s, "chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat"})
	queueRepliedRun(t, s, chatID, NewID(), " ", event.Quote{Text: "a"}, event.Quote{Text: "b", Reply: "first reply"},
		event.Quote{Text: "c", Reply: "second reply"})

	if got := row(t, s, "SELECT title FROM chats"); got != "["+CutTitle("first reply")+"]" {
		t.Errorf("title = %s", got)
	}
	if got := row(t, s, "SELECT parts FROM messages"); strings.Contains(got, `"kind":"text"`) {
		t.Errorf("parts = %s, want no text part", got)
	}
}

func TestSearchFindsAWordOnlyInAReply(t *testing.T) {
	s, _ := newEventStore(t)
	chatID := NewID()
	appendTo(t, s, "chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat"})
	queueRepliedRun(t, s, chatID, NewID(), "plain text", event.Quote{Text: "a quote", Reply: "a quokka appears"})
	newChat(t, s, "something else")

	if got := hitIDs(search(t, s, "quokka")); !slices.Equal(got, []string{chatID}) {
		t.Errorf("hits = %v, want [%s]", got, chatID)
	}
}

func TestSearchFindsAWordOfAQuote(t *testing.T) {
	s, _ := newEventStore(t)
	chatID := NewID()
	appendTo(t, s, "chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat"})
	queueQuotedRun(t, s, chatID, NewID(), "plain text", "first quote", "zebra crossing")
	newChat(t, s, "something else")

	if got := hitIDs(search(t, s, "zebra")); !slices.Equal(got, []string{chatID}) {
		t.Errorf("hits = %v, want [%s]", got, chatID)
	}
}

// queueFilesRun is queueRun with attachments on the input.
func queueFilesRun(t *testing.T, s *Store, chatID, text string, files ...event.Attachment) {
	t.Helper()
	req, runID := NewID(), NewID()
	appendTo(t, s, "run:"+runID,
		event.RunQueued{ChatID: chatID, Profile: "chat", Model: "m1", Origin: "user", RequestID: req},
		event.InputReceived{ChatID: chatID, Text: text, Attachments: files, RequestID: req})
}

func TestInputWithAttachmentsStoresThemBeforeTheText(t *testing.T) {
	s, _ := newEventStore(t)
	chatID := NewID()
	appendTo(t, s, "chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat"})
	queueFilesRun(t, s, chatID, "t", event.Attachment{ID: "a1", Kind: "text", Name: "a.txt"}, event.Attachment{ID: "a2", Kind: "text", Name: "b.md"})

	got := row(t, s, "SELECT parts FROM messages")
	want := `[[{"kind":"attachment","text":"","attachment":{"id":"a1","kind":"text","name":"a.txt","size":0,"mime":"","tokens":0}},` +
		`{"kind":"attachment","text":"","attachment":{"id":"a2","kind":"text","name":"b.md","size":0,"mime":"","tokens":0}},` +
		`{"kind":"text","text":"t"}]]`
	if got != want {
		t.Errorf("parts = %s, want %s", got, want)
	}
}

func TestSearchFindsAChatByAnAttachmentName(t *testing.T) {
	s, _ := newEventStore(t)
	chatID := NewID()
	appendTo(t, s, "chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat"})
	queueFilesRun(t, s, chatID, "plain text", event.Attachment{ID: "a1", Kind: "text", Name: "quarterly-zebra.csv"})
	newChat(t, s, "something else")

	if got := hitIDs(search(t, s, "zebra")); !slices.Equal(got, []string{chatID}) {
		t.Errorf("hits = %v, want [%s]", got, chatID)
	}
}

func TestAMessageOfOnlyAFileTakesItsTitleFromTheFileName(t *testing.T) {
	s, _ := newEventStore(t)
	chatID := NewID()
	appendTo(t, s, "chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat"})
	queueFilesRun(t, s, chatID, " ", event.Attachment{ID: "a1", Kind: "text", Name: "report.docx"}, event.Attachment{ID: "a2", Kind: "text", Name: "other.md"})

	if got := row(t, s, "SELECT title FROM chats"); got != "["+CutTitle("report.docx")+"]" {
		t.Errorf("title = %s", got)
	}
}

func TestAnInputClaimsItsAttachmentsOnce(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, runID := newChat(t, s, "hi")
	must(0, s.InsertAttachment(ctx, attachmentFixture("a", chatID, 1)))
	must(0, s.InsertAttachment(ctx, attachmentFixture("b", chatID, 1)))
	a := event.Attachment{ID: "a", Kind: "text", Name: "a.md"}
	b := event.Attachment{ID: "b", Kind: "text", Name: "b.md"}
	claimed := func(id string) int64 { return must(s.Attachment(ctx, id)).ClaimedAt }

	first := appendTo(t, s, "run:"+runID, event.InputReceived{ChatID: chatID, Text: "one", RequestID: NewID(),
		Attachments: []event.Attachment{a}})[0]
	if claimed("a") != first.Time || claimed("b") != 0 {
		t.Fatalf("after the first input: a %d (want %d), b %d", claimed("a"), first.Time, claimed("b"))
	}
	second := appendTo(t, s, "run:"+runID, event.InputReceived{ChatID: chatID, Text: "two", RequestID: NewID(),
		Attachments: []event.Attachment{a, b}})[0]
	if second.Time == first.Time {
		t.Fatal("both inputs have one time")
	}
	if claimed("a") != first.Time || claimed("b") != second.Time {
		t.Errorf("after the second input: a %d (want %d), b %d (want %d)", claimed("a"), first.Time, claimed("b"), second.Time)
	}
}

func TestAnInputNamingAnUnknownAttachmentStillAppends(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, runID := newChat(t, s, "hi")
	e := appendTo(t, s, "run:"+runID, event.InputReceived{ChatID: chatID, Text: "with a lost file", RequestID: NewID(),
		Attachments: []event.Attachment{{ID: "ghost", Kind: "text", Name: "ghost.md"}}})[0]
	if got := row(t, s, "SELECT count(*) FROM messages WHERE seq = ?", e.Seq); got != "[1]" {
		t.Errorf("message rows = %s", got)
	}
	if _, err := s.Attachment(ctx, "ghost"); !errors.Is(err, ErrNotFound) {
		t.Errorf("ghost: %v", err)
	}
}

func TestRunStatesFollowEventsAndChatActiveFieldsClearOnFinish(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, runID := newChat(t, s, "hi")
	states := func() string {
		return row(t, s, "SELECT r.state, c.active_run, c.active_state FROM runs r JOIN chats c ON c.id = r.chat_id")
	}
	steps := []struct {
		p    event.Payload
		want string
	}{
		{nil, "[queued " + runID + " queued]"},
		{event.RunStarted{ChatID: chatID}, "[running " + runID + " running]"},
		{event.RunPaused{ChatID: chatID, Reason: "interrupted"}, "[interrupted " + runID + " interrupted]"},
		{event.RunResumed{ChatID: chatID}, "[queued " + runID + " queued]"},
		{event.RunStarted{ChatID: chatID}, "[running " + runID + " running]"},
		{event.RunFinished{ChatID: chatID, State: "done"}, "[done <nil> <nil>]"},
	}
	for _, st := range steps {
		if st.p != nil {
			appendTo(t, s, "run:"+runID, st.p)
		}
		if got := states(); got != st.want {
			t.Fatalf("after %v: %s, want %s", st.p, got, st.want)
		}
	}
	finished := row(t, s, "SELECT finished_at IS NOT NULL, last_seq = (SELECT max(seq) FROM events) FROM runs")
	if finished != "[1 1]" {
		t.Errorf("finished_at set, last_seq = head: %s", finished)
	}
}

func TestFailedRunMarksItsPartialAnswerFailedAndStoppedDoesNot(t *testing.T) {
	s, _ := newEventStore(t)
	failedChat, failedRun := newChat(t, s, "one")
	appendTo(t, s, "run:"+failedRun, answer(failedChat, "half", true),
		event.RunFinished{ChatID: failedChat, State: "failed", Error: &event.RunError{Code: "backend_failed", Message: "it broke"}})
	stoppedChat, stoppedRun := newChat(t, s, "two")
	appendTo(t, s, "run:"+stoppedRun, answer(stoppedChat, "half", true), event.RunFinished{ChatID: stoppedChat, State: "stopped"})

	if got := row(t, s, "SELECT partial, failed FROM messages WHERE run_id = ? AND role = 'assistant'", failedRun); got != "[1 1]" {
		t.Errorf("failed run's answer = %s", got)
	}
	if got := row(t, s, "SELECT partial, failed FROM messages WHERE run_id = ? AND role = 'assistant'", stoppedRun); got != "[1 0]" {
		t.Errorf("stopped run's answer = %s", got)
	}
	if got := row(t, s, "SELECT state, error_code, error_message FROM runs WHERE id = ?", failedRun); got != "[failed backend_failed it broke]" {
		t.Errorf("failed run = %s", got)
	}
	if got := row(t, s, "SELECT state, error_code, error_message FROM runs WHERE id = ?", stoppedRun); got != "[stopped <nil> <nil>]" {
		t.Errorf("stopped run = %s", got)
	}
}

func TestFailedRunKeepsAnEarlierCompleteAnswerNotFailed(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, runID := newChat(t, s, "one")
	appendTo(t, s, "run:"+runID, answer(chatID, "full", false),
		event.RunFinished{ChatID: chatID, State: "failed", Error: &event.RunError{Code: "backend_failed", Message: "it broke"}})

	if got := row(t, s, "SELECT partial, failed FROM messages WHERE run_id = ? AND role = 'assistant'", runID); got != "[0 0]" {
		t.Errorf("complete answer of a failed run = %s", got)
	}
}

func TestUserTitleIsNotReplacedByAutoTitleAndAutoReplacesCutOne(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, _ := newChat(t, s, "hello there")
	title := func() string { return row(t, s, "SELECT title, title_source FROM chats") }
	if got := title(); got != "[hello there auto]" {
		t.Fatalf("cut title = %s", got)
	}
	steps := []struct {
		p    event.ChatTitled
		want string
	}{
		{event.ChatTitled{Title: "Greeting", Source: "auto"}, "[Greeting auto]"},
		{event.ChatTitled{Title: "Mine", Source: "user"}, "[Mine user]"},
		{event.ChatTitled{Title: "Later", Source: "auto"}, "[Mine user]"},
	}
	for _, st := range steps {
		appendTo(t, s, "chat:"+chatID, st.p)
		if got := title(); got != st.want {
			t.Errorf("after %+v: %s, want %s", st.p, got, st.want)
		}
	}
}

func TestRetractedRunsMessagesAreMarked(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, first := newChat(t, s, "one")
	appendTo(t, s, "run:"+first, answer(chatID, "a", false), event.RunFinished{ChatID: chatID, State: "done"})
	second := NewID()
	queueRun(t, s, chatID, second, "two")
	appendTo(t, s, "run:"+second, answer(chatID, "b", false), event.RunFinished{ChatID: chatID, State: "done"})

	appendTo(t, s, "chat:"+chatID, event.TurnRetracted{RunID: first})

	got := tableRows(t, s, "SELECT run_id, retracted FROM messages ORDER BY seq")
	want := []string{"[" + first + " 1]", "[" + first + " 1]", "[" + second + " 0]", "[" + second + " 0]"}
	if !slices.Equal(got, want) {
		t.Errorf("messages = %v, want %v", got, want)
	}
}

func TestInputRequestIDAndRunFirstRequestIDMapToRunOnce(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, runID := newChat(t, s, "one")
	first := strings.Fields(strings.Trim(row(t, s, "SELECT request_id FROM requests"), "[]"))[0]
	appendTo(t, s, "run:"+runID, event.InputReceived{ChatID: chatID, Text: "more", RequestID: "later-req"})

	got := tableRows(t, s, "SELECT request_id, run_id, chat_id FROM requests ORDER BY request_id = 'later-req'")
	want := []string{"[" + first + " " + runID + " " + chatID + "]", "[later-req " + runID + " " + chatID + "]"}
	if !slices.Equal(got, want) {
		t.Errorf("requests = %v, want %v", got, want)
	}
}

func TestEventsForUnknownChatChangeNothing(t *testing.T) {
	s, _ := newEventStore(t)
	appendTo(t, s, "chat:ghost", event.ChatModel{Model: "m2"}, event.ChatTitled{Title: "x", Source: "user"},
		event.TurnRetracted{RunID: "r1"})
	appendTo(t, s, "run:r1",
		event.RunQueued{ChatID: "ghost", Profile: "chat", Model: "m1", Origin: "user", RequestID: "q"},
		event.InputReceived{ChatID: "ghost", Text: "hi", RequestID: "q"},
		event.RunStarted{ChatID: "ghost"},
		answer("ghost", "a", false),
		event.AnswerLinked{ChatID: "ghost", Seq: 7, Links: []event.AnswerLink{link}},
		event.CompactionCompleted{ChatID: "ghost", Summary: "s"},
		event.RunFinished{ChatID: "ghost", State: "failed"})

	for _, table := range viewTables {
		if got := tableRows(t, s, "SELECT * FROM "+table); len(got) != 0 {
			t.Errorf("%s = %v, want empty", table, got)
		}
	}
}

// payloadOf turns a stored event back into its typed payload.
func payloadOf(t *testing.T, e event.Event) event.Payload {
	t.Helper()
	for _, p := range event.Types {
		if p.EventType().Name != e.Type {
			continue
		}
		v := reflect.New(reflect.TypeOf(p))
		if err := json.Unmarshal(e.Data, v.Interface()); err != nil {
			t.Fatal(err)
		}
		return v.Elem().Interface().(event.Payload)
	}
	t.Fatalf("unknown event type %q", e.Type)
	return nil
}

func TestViewsRebuiltByReplayEqualTheLiveOnes(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, first := newChat(t, s, "one")
	answered := appendTo(t, s, "run:"+first, event.RunStarted{ChatID: chatID}, answer(chatID, "a", false),
		event.RunFinished{ChatID: chatID, State: "done"})
	appendTo(t, s, "run:"+first, event.AnswerLinked{ChatID: chatID, Seq: answered[1].Seq, Links: []event.AnswerLink{link}})
	if got := row(t, s, "SELECT count(links) FROM messages"); got != "[1]" {
		t.Fatalf("%s messages have links, want 1", got)
	}
	appendTo(t, s, "chat:"+chatID, event.ChatTitled{Title: "T", Source: "user"}, event.ChatModel{Model: "m2"})
	second := NewID()
	queueQuotedRun(t, s, chatID, second, "two", "quoted words")
	appendTo(t, s, "run:"+second, event.RunStarted{ChatID: chatID}, event.RunPaused{ChatID: chatID, Reason: "interrupted"},
		event.RunResumed{ChatID: chatID}, event.CompactionCompleted{ChatID: chatID, Summary: "sum", FirstKeptSeq: 3},
		answer(chatID, "half", true),
		event.RunFinished{ChatID: chatID, State: "failed", Error: &event.RunError{Code: "backend_failed", Message: "x"}})
	appendTo(t, s, "chat:"+chatID, event.TurnRetracted{RunID: first})
	appendTo(t, s, "chat:"+chatID, event.ChatOptions{Thinking: false, Effort: "high", Preset: "precise", Instructions: "Be brief."})
	compacting := NewID()
	queueRun(t, s, chatID, compacting, "three")
	reqs := appendTo(t, s, "run:"+compacting, event.CompactRequested{ChatID: chatID, Focus: "dates"},
		event.CompactRequested{ChatID: chatID}, event.CompactRequested{ChatID: chatID})
	appendTo(t, s, "run:"+compacting, event.CompactionFailed{ChatID: chatID, RequestSeq: reqs[0].Seq,
		Error: event.RunError{Code: "summary_failed", Message: "x"}}, event.CompactionSkipped{ChatID: chatID, RequestSeq: reqs[1].Seq})
	another, _ := newChat(t, s, "another chat")
	appendTo(t, s, "chat:"+another, event.ChatBranched{FromChatID: chatID, FromSeq: 3})
	appendTo(t, s, "chat:"+chatID, event.ChatPinned{Pinned: true})
	appendTo(t, s, "chat:"+another, event.ChatArchived{Archived: true})
	project := NewID()
	appendTo(t, s, "project:"+project, event.ProjectCreated{Name: "Trip"},
		event.ProjectUpdated{Name: "Lisbon", Instructions: "Prices in euro."})
	appendTo(t, s, "chat:"+chatID, event.ChatProject{ProjectID: project})
	if got := row(t, s, "SELECT count(project_id) FROM chats"); got != "[1]" {
		t.Fatalf("%s chats are in a project, want 1", got)
	}

	events, err := s.Log().Read(ctx, 0, event.Filter{}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	fresh, _ := newEventStore(t)
	var at int64
	fresh.now = func() time.Time { return time.UnixMilli(at) }
	for _, e := range events {
		at = e.Time
		got := appendTo(t, fresh, e.Stream, payloadOf(t, e))
		if got[0].Seq != e.Seq {
			t.Fatalf("replayed seq %d, want %d", got[0].Seq, e.Seq)
		}
	}

	queries := []string{"SELECT rowid, chat_id, body FROM messages_fts ORDER BY 1"}
	for _, table := range viewTables {
		queries = append(queries, "SELECT * FROM "+table+" ORDER BY 1")
	}
	for _, q := range queries {
		if live, rebuilt := tableRows(t, s, q), tableRows(t, fresh, q); !slices.Equal(live, rebuilt) {
			t.Errorf("%s differs:\nlive    %v\nrebuilt %v", q, live, rebuilt)
		}
	}
	if got := len(tableRows(t, s, "SELECT rowid FROM messages_fts")); got == 0 {
		t.Error("messages_fts is empty")
	}
}

// search returns the chats SearchChats finds for q, checking its seq is the log's head.
func search(t *testing.T, s *Store, q string) []ChatHit {
	t.Helper()
	hits, seq, err := s.SearchChats(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if seq != head(t, s) {
		t.Errorf("seq = %d, want head %d", seq, head(t, s))
	}
	return hits
}

func hitIDs(hits []ChatHit) []string {
	ids := []string{}
	for _, h := range hits {
		ids = append(ids, h.Chat.ID)
	}
	return ids
}

func TestSearchFindsAWordOfAnAnswerAndMarksItInTheSnippet(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, runID := newChat(t, s, "tell me about lifetimes")
	appendTo(t, s, "run:"+runID, answer(chatID, "The borrow checker tracks every reference.", false))
	newChat(t, s, "something else entirely")

	hits := search(t, s, "borrow")
	if got := hitIDs(hits); !slices.Equal(got, []string{chatID}) {
		t.Fatalf("hits = %v, want [%s]", got, chatID)
	}
	var matched []string
	var text strings.Builder
	for _, p := range hits[0].Snippet {
		if p.Match {
			matched = append(matched, p.Text)
		}
		text.WriteString(p.Text)
	}
	if !slices.Equal(matched, []string{"borrow"}) || !strings.Contains(text.String(), "The borrow checker") {
		t.Errorf("snippet = %+v", hits[0].Snippet)
	}
}

func TestSearchScansOnlyTheBestRankedRows(t *testing.T) {
	s, _ := newEventStore(t)
	long := strings.Repeat("filler ", 199) + "zebra"
	b, _ := newChat(t, s, long)
	a, runA := newChat(t, s, "hi")
	answers := make([]event.Payload, 500)
	for i := range answers {
		answers[i] = answer(a, "zebra zebra", false)
	}
	appendTo(t, s, "run:"+runA, answers...)

	if got := hitIDs(search(t, s, "zebra")); !slices.Equal(got, []string{a}) {
		t.Errorf("hits = %v, want only [%s] (not %s)", got, a, b)
	}
}

func TestSearchGivesEachChatTheSnippetOfItsBestMessage(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, runID := newChat(t, s, "hi")
	appendTo(t, s, "run:"+runID,
		answer(chatID, "kiwi apple pear plum fig", false),
		answer(chatID, "kiwi kiwi pear plum fig", false),
		answer(chatID, "kiwi kiwi kiwi plum fig", false))

	hits := search(t, s, "kiwi")
	if got := hitIDs(hits); !slices.Equal(got, []string{chatID}) {
		t.Fatalf("hits = %v, want [%s]", got, chatID)
	}
	var text strings.Builder
	matches := 0
	for _, p := range hits[0].Snippet {
		if p.Match {
			matches++
		}
		text.WriteString(p.Text)
	}
	if text.String() != "kiwi kiwi kiwi plum fig" || matches != 3 {
		t.Errorf("snippet = %+v, want the three-kiwi answer", hits[0].Snippet)
	}
}

func TestSearchMatchesAPrefixAndAWordWithoutItsDiacritics(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, _ := newChat(t, s, "Ce cărți îmi recomanzi?")
	for _, q := range []string{"carti", "căr", "CAR", "recom"} {
		if got := hitIDs(search(t, s, q)); !slices.Equal(got, []string{chatID}) {
			t.Errorf("%q: hits = %v", q, got)
		}
	}
}

func TestSearchNeedsEveryWordAndAQueryOfOnlyPunctuationFindsNothing(t *testing.T) {
	s, _ := newEventStore(t)
	both, _ := newChat(t, s, "red apples and green pears")
	newChat(t, s, "red cars")

	if got := hitIDs(search(t, s, "red, pears!")); !slices.Equal(got, []string{both}) {
		t.Errorf("two words: %v, want [%s]", got, both)
	}
	for _, q := range []string{"", "  ", `"*-(),.`} {
		if got := search(t, s, q); len(got) != 0 {
			t.Errorf("%q: hits = %v, want none", q, hitIDs(got))
		}
	}
}

func TestSearchByTitleOnlyHasNoSnippetAndARenamedTitleNoLongerMatches(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, _ := newChat(t, s, "hello there")
	appendTo(t, s, "chat:"+chatID, event.ChatTitled{Title: "Trip to Cluj", Source: "auto"})

	hits := search(t, s, "cluj")
	if got := hitIDs(hits); !slices.Equal(got, []string{chatID}) || hits[0].Snippet != nil {
		t.Fatalf("title hit = %+v", hits)
	}
	appendTo(t, s, "chat:"+chatID, event.ChatTitled{Title: "Holiday plans", Source: "user"})
	if got := search(t, s, "cluj"); len(got) != 0 {
		t.Errorf("old title still matches: %v", hitIDs(got))
	}
	if got := hitIDs(search(t, s, "holiday")); !slices.Equal(got, []string{chatID}) {
		t.Errorf("new title: %v", got)
	}
	// An auto title the view refuses (the user's stays) is not findable either.
	appendTo(t, s, "chat:"+chatID, event.ChatTitled{Title: "Ignored words", Source: "auto"})
	if got := search(t, s, "ignored"); len(got) != 0 {
		t.Errorf("refused auto title matches: %v", hitIDs(got))
	}
}

func TestSearchLeavesOutReasoning(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, runID := newChat(t, s, "hi")
	appendTo(t, s, "run:"+runID, event.MessageCompleted{ChatID: chatID, Model: "m1", Parts: []event.MessagePart{
		{Kind: "reasoning", Text: "pondering zebras"}, {Kind: "text", Text: "Hello!"},
	}})
	if got := search(t, s, "zebras"); len(got) != 0 {
		t.Errorf("reasoning matched: %v", hitIDs(got))
	}
	if got := hitIDs(search(t, s, "hello")); !slices.Equal(got, []string{chatID}) {
		t.Errorf("answer text: %v", got)
	}
}

func TestSearchNoLongerFindsARetractedRunsMessagesButFindsAnotherRuns(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, first := newChat(t, s, "first question")
	appendTo(t, s, "run:"+first, answer(chatID, "walrus", false), event.RunFinished{ChatID: chatID, State: "done"})
	second := NewID()
	queueRun(t, s, chatID, second, "second question")
	appendTo(t, s, "run:"+second, answer(chatID, "penguin", false), event.RunFinished{ChatID: chatID, State: "done"})
	appendTo(t, s, "chat:"+chatID, event.TurnRetracted{RunID: second})

	if got := search(t, s, "penguin"); len(got) != 0 {
		t.Errorf("retracted answer matched: %v", hitIDs(got))
	}
	if got := search(t, s, "second"); len(got) != 0 {
		t.Errorf("retracted input matched: %v", hitIDs(got))
	}
	if got := hitIDs(search(t, s, "walrus")); !slices.Equal(got, []string{chatID}) {
		t.Errorf("other run: %v", got)
	}
}

func TestSearchListsNewestFirstAndNeverAChatWithNoMessages(t *testing.T) {
	s, _ := newEventStore(t)
	older, _ := newChat(t, s, "shared word one")
	newer, _ := newChat(t, s, "shared word two")
	empty := NewID()
	appendTo(t, s, "chat:"+empty, event.ChatCreated{Model: "m1", Profile: "chat"},
		event.ChatTitled{Title: "shared title", Source: "user"})

	if got := hitIDs(search(t, s, "shared")); !slices.Equal(got, []string{newer, older}) {
		t.Errorf("hits = %v, want [newer older]", got)
	}
}

func TestSearchFindsNothingOfADeletedChat(t *testing.T) {
	s, _ := newEventStore(t)
	gone, goneRun := newChat(t, s, "common unique")
	appendTo(t, s, "run:"+goneRun, answer(gone, "answer", false))
	kept, _ := newChat(t, s, "common")

	if err := s.DeleteChat(ctx, gone); err != nil {
		t.Fatal(err)
	}
	if got := search(t, s, "unique"); len(got) != 0 {
		t.Errorf("deleted chat matched: %v", hitIDs(got))
	}
	if got := hitIDs(search(t, s, "common")); !slices.Equal(got, []string{kept}) {
		t.Errorf("hits = %v", got)
	}
	if got := tableRows(t, s, "SELECT rowid FROM messages_fts WHERE chat_id = ?", gone); len(got) != 0 {
		t.Errorf("rows left: %v", got)
	}
}

func TestVersion6DatabaseWithChatsMigratesTo7AndFindsThemByTitleAndText(t *testing.T) {
	dir := t.TempDir()
	old, err := open(dir, event.NewBus(16), embeddedMigrations(t, 6), "m")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO chats (id, title, model, profile, created_at, updated_at, last_seq)
			VALUES ('c1', 'Trip to Cluj', 'm1', 'chat', 1, 1, 3)`,
		`INSERT INTO messages (seq, chat_id, run_id, role, parts, created_at)
			VALUES (1, 'c1', 'r1', 'user', '[{"kind":"text","text":"Where to eat?"}]', 1)`,
		`INSERT INTO messages (seq, chat_id, run_id, role, parts, created_at) VALUES (2, 'c1', 'r1', 'assistant',
			'[{"kind":"reasoning","text":"hmm zebras"},{"kind":"text","text":"Try the "},{"kind":"text","text":"bistro."}]', 1)`,
		`INSERT INTO messages (seq, chat_id, run_id, role, parts, retracted, created_at)
			VALUES (3, 'c1', 'r0', 'assistant', '[{"kind":"text","text":"walrus"}]', 1, 1)`,
		`INSERT INTO messages (seq, chat_id, run_id, role, parts, created_at)
			VALUES (4, 'c1', 'r1', 'summary', '[{"kind":"text","text":"penguin"}]', 1)`,
	} {
		if _, err := old.writer().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	old.Close()

	s, err := Open(dir, event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, _ := s.Version(); v != 24 {
		t.Fatalf("version = %d", v)
	}
	for q, want := range map[string]int{"cluj": 1, "eat": 1, "the bistro": 1, "zebras": 0, "walrus": 0, "penguin": 0} {
		if got := search(t, s, q); len(got) != want {
			t.Errorf("%q: %d hits, want %d", q, len(got), want)
		}
	}
	if got := search(t, s, "cluj"); len(got) == 1 && got[0].Snippet != nil {
		t.Errorf("title hit has snippet %+v", got[0].Snippet)
	}
}

func TestVersion5DatabaseWithOldChatsMigratesAndHasNoChats(t *testing.T) {
	dir := t.TempDir()
	old, err := open(dir, event.NewBus(16), embeddedMigrations(t, 5), "m")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.writer().Exec(`INSERT INTO chats (id, created_at, updated_at) VALUES ('old', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s, err := Open(dir, event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, _ := s.Version(); v != 24 {
		t.Fatalf("version = %d", v)
	}
	for _, table := range viewTables {
		if got := tableRows(t, s, "SELECT * FROM "+table); len(got) != 0 {
			t.Errorf("%s = %v, want empty", table, got)
		}
	}
}

func head(t *testing.T, s *Store) int64 {
	t.Helper()
	info, err := s.Log().Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return info.Head
}

func chatIDs(rows []ChatRow) []string {
	ids := []string{}
	for _, c := range rows {
		ids = append(ids, c.ID)
	}
	return ids
}

func TestChatsListsNewestFirstAndLeavesOutChatWithNoMessages(t *testing.T) {
	s, _ := newEventStore(t)
	older, olderRun := newChat(t, s, "older")
	newer, _ := newChat(t, s, "newer")
	appendTo(t, s, "chat:"+NewID(), event.ChatCreated{Model: "m1", Profile: "chat"})

	rows, seq, err := s.Chats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := chatIDs(rows); !slices.Equal(got, []string{newer, older}) {
		t.Errorf("chats = %v, want [newer older]", got)
	}
	if seq != head(t, s) {
		t.Errorf("seq = %d, want head %d", seq, head(t, s))
	}
	if rows[1].Title != "older" || rows[1].ActiveRun != olderRun || rows[1].ActiveState != "queued" {
		t.Errorf("older = %+v", rows[1])
	}

	appendTo(t, s, "run:"+olderRun, event.RunFinished{ChatID: older, State: "done"})
	rows, _, err = s.Chats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := chatIDs(rows); !slices.Equal(got, []string{older, newer}) {
		t.Errorf("after finishing older: %v, want [older newer]", got)
	}
}

func TestChatOptionsDefaultUntilSetAndLastOneWins(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, _ := newChat(t, s, "hi")
	c, _, err := s.Chat(ctx, chatID)
	if err != nil {
		t.Fatal(err)
	}
	if c.Options != event.DefaultChatOptions() {
		t.Fatalf("options = %+v, want the defaults", c.Options)
	}
	want := event.ChatOptions{Thinking: false, Effort: "high", Preset: "precise", Instructions: "Be brief.", Persona: "reviewer"}
	seq := appendTo(t, s, "chat:"+chatID, want)[0].Seq
	c, _, err = s.Chat(ctx, chatID)
	if err != nil {
		t.Fatal(err)
	}
	if c.Options != want || c.LastSeq != seq {
		t.Fatalf("chat = %+v, want options %+v at seq %d", c, want, seq)
	}
	second := event.ChatOptions{Thinking: true, Effort: "low", Preset: "creative"}
	appendTo(t, s, "chat:"+chatID, second)
	if c, _, _ = s.Chat(ctx, chatID); c.Options != second {
		t.Errorf("options = %+v, want %+v", c.Options, second)
	}
}

func TestBranchedChatReadsItsSourceAndKeepsTheIDAfterTheSourceIsDeleted(t *testing.T) {
	s, _ := newEventStore(t)
	source, _ := newChat(t, s, "hi")
	appendTo(t, s, "chat:"+source, event.ChatTitled{Title: "Source", Source: "user"})
	branch, _ := newChat(t, s, "hi again")
	appendTo(t, s, "chat:"+branch, event.ChatBranched{FromChatID: source, FromSeq: 3})

	c := readChat(t, s, branch)
	if c.BranchedFrom != source || c.BranchedFromTitle == nil || *c.BranchedFromTitle != "Source" {
		t.Fatalf("branch = %q, %v", c.BranchedFrom, c.BranchedFromTitle)
	}
	if c := readChat(t, s, source); c.BranchedFrom != "" || c.BranchedFromTitle != nil {
		t.Fatalf("source = %q, %v", c.BranchedFrom, c.BranchedFromTitle)
	}
	if err := s.DeleteChat(ctx, source); err != nil {
		t.Fatal(err)
	}
	if c := readChat(t, s, branch); c.BranchedFrom != source || c.BranchedFromTitle != nil {
		t.Fatalf("after delete = %q, %v", c.BranchedFrom, c.BranchedFromTitle)
	}
}

func TestChatsAndSearchSayWhichChatABranchCameFrom(t *testing.T) {
	s, _ := newEventStore(t)
	source, _ := newChat(t, s, "hi")
	appendTo(t, s, "chat:"+source, event.ChatTitled{Title: "Source", Source: "user"})
	branch, _ := newChat(t, s, "hi again")
	appendTo(t, s, "chat:"+branch, event.ChatBranched{FromChatID: source, FromSeq: 3})

	byID := func(rows []ChatRow) map[string]ChatRow {
		m := map[string]ChatRow{}
		for _, r := range rows {
			m[r.ID] = r
		}
		return m
	}
	check := func(what string, rows map[string]ChatRow) {
		t.Helper()
		b := rows[branch]
		if b.BranchedFrom != source || b.BranchedFromTitle == nil || *b.BranchedFromTitle != "Source" {
			t.Errorf("%s: branch = %q, %v", what, b.BranchedFrom, b.BranchedFromTitle)
		}
		if src, ok := rows[source]; ok && (src.BranchedFrom != "" || src.BranchedFromTitle != nil) {
			t.Errorf("%s: source = %q, %v", what, src.BranchedFrom, src.BranchedFromTitle)
		}
	}
	rows, _, err := s.Chats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	check("Chats", byID(rows))
	hits, _, err := s.SearchChats(ctx, "again")
	if err != nil || len(hits) != 1 {
		t.Fatalf("search = %v, %v", hits, err)
	}
	check("SearchChats", map[string]ChatRow{hits[0].Chat.ID: hits[0].Chat})

	if err := s.DeleteChat(ctx, source); err != nil {
		t.Fatal(err)
	}
	rows, _, err = s.Chats(ctx)
	if err != nil || len(rows) != 1 || rows[0].BranchedFrom != source || rows[0].BranchedFromTitle != nil {
		t.Fatalf("after delete = %v, %v", rows, err)
	}
}

func readChat(t *testing.T, s *Store, id string) ChatRow {
	t.Helper()
	c, _, err := s.Chat(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestMigration0011GivesEarlierChatsDefaultOptions(t *testing.T) {
	dir := t.TempDir()
	old, err := open(dir, event.NewBus(16), embeddedUpTo(t, 10), "migrations")
	if err != nil {
		t.Fatal(err)
	}
	// Only the chat: today's projector cannot queue a run before 0012's action column.
	chatID := NewID()
	appendTo(t, old, "chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat"})
	old.Close()

	s := openPicksStore(t, dir)
	defer s.Close()
	c, _, err := s.Chat(ctx, chatID)
	if err != nil {
		t.Fatal(err)
	}
	if c.Options != event.DefaultChatOptions() {
		t.Errorf("options = %+v, want the defaults", c.Options)
	}
}

func TestRunsReadBackTheirAction(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, asked := newChat(t, s, "hi")
	appendTo(t, s, "run:"+asked, answer(chatID, "a", false), event.RunFinished{ChatID: chatID, State: "done"})
	compacted := NewID()
	appendTo(t, s, "run:"+compacted, event.RunQueued{ChatID: chatID, Profile: "chat", Model: "m1", Origin: "user",
		Action: "compact", RequestID: "compact:" + compacted})

	for id, want := range map[string]string{asked: "ask", compacted: "compact"} {
		if r, _, err := s.Run(ctx, id); err != nil || r.Action != want {
			t.Errorf("Run(%s) = %+v, %v; want action %s", want, r, err, want)
		}
	}
	_, runs, _, err := s.Transcript(ctx, chatID)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 || runs[0].Action != "ask" || runs[1].Action != "compact" {
		t.Errorf("runs = %+v", runs)
	}
}

func TestCompactionCompletedKeepsItsSavingsInTheSummaryStats(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, runID := newChat(t, s, "hi")
	appendTo(t, s, "run:"+runID, event.CompactionCompleted{ChatID: chatID, Summary: "sum", FirstKeptSeq: 7,
		TokensBefore: 1800, TokensAfter: 210})
	if got := row(t, s, "SELECT stats FROM messages WHERE role = 'summary'"); got != `[{"tokensBefore":1800,"tokensAfter":210,"firstKeptSeq":7}]` {
		t.Errorf("stats = %s", got)
	}
}

// compactRows is each compact row's "seq state text", in seq order.
func compactRows(t *testing.T, s *Store) []string {
	t.Helper()
	return tableRows(t, s, `SELECT seq, json_extract(stats, '$.state'), parts FROM messages
		WHERE role = 'compact' ORDER BY seq`)
}

func TestCompactRequestedMakesAPendingRowWithItsFocusAndCompletionEndsIt(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, runID := newChat(t, s, "hi")
	updated := row(t, s, "SELECT updated_at FROM chats")
	req := appendTo(t, s, "run:"+runID, event.CompactRequested{ChatID: chatID, Focus: "dates"})[0]
	if got := compactRows(t, s); !slices.Equal(got, []string{fmt.Sprintf(`[%d pending [{"kind":"text","text":"dates"}]]`, req.Seq)}) {
		t.Fatalf("rows = %v", got)
	}
	if got := row(t, s, "SELECT updated_at FROM chats"); got != updated {
		t.Errorf("updated_at = %s, was %s", got, updated)
	}
	if hits := search(t, s, "dates"); len(hits) != 0 {
		t.Errorf("a focus is searchable: %v", hits)
	}

	appendTo(t, s, "run:"+runID, event.CompactionCompleted{ChatID: chatID, Summary: "sum", FirstKeptSeq: 7, TokensBefore: 9,
		TokensAfter: 3, RequestSeq: req.Seq, Focus: "dates"})
	if got := compactRows(t, s); !slices.Equal(got, []string{fmt.Sprintf(`[%d done [{"kind":"text","text":"dates"}]]`, req.Seq)}) {
		t.Errorf("rows = %v", got)
	}
	if got := row(t, s, "SELECT stats FROM messages WHERE role = 'summary'"); got != `[{"tokensBefore":9,"tokensAfter":3,"firstKeptSeq":7,"focus":"dates"}]` {
		t.Errorf("summary stats = %s", got)
	}
}

func TestCompactRowsEndFailedSkippedOrWithTheirRunAndAutomaticCompactionLeavesThemBe(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, runID := newChat(t, s, "hi")
	reqs := appendTo(t, s, "run:"+runID, event.CompactRequested{ChatID: chatID}, event.CompactRequested{ChatID: chatID},
		event.CompactRequested{ChatID: chatID}, event.CompactRequested{ChatID: chatID})
	appendTo(t, s, "run:"+runID,
		event.CompactionFailed{ChatID: chatID, RequestSeq: reqs[0].Seq, Error: event.RunError{Code: "summary_failed", Message: "no"}},
		event.CompactionSkipped{ChatID: chatID, RequestSeq: reqs[1].Seq},
		event.CompactionCompleted{ChatID: chatID, Summary: "s", FirstKeptSeq: 7, RequestSeq: reqs[2].Seq},
		event.CompactionSkipped{ChatID: chatID, RequestSeq: 9999},
		event.CompactionCompleted{ChatID: chatID, Summary: "auto", FirstKeptSeq: 7})
	if got := row(t, s, "SELECT stats FROM messages WHERE seq = ?", reqs[0].Seq); got != `[{"state":"failed","error":{"code":"summary_failed","message":"no"}}]` {
		t.Errorf("failed stats = %s", got)
	}
	want := []string{"skipped", "done", "pending"}
	for i, w := range want {
		if got := row(t, s, "SELECT json_extract(stats, '$.state') FROM messages WHERE seq = ?", reqs[i+1].Seq); got != "["+w+"]" {
			t.Errorf("request %d = %s, want %s", i+1, got, w)
		}
	}

	appendTo(t, s, "run:"+runID, event.RunFinished{ChatID: chatID, State: "done"})
	if got := row(t, s, "SELECT json_extract(stats, '$.state') FROM messages WHERE seq = ?", reqs[3].Seq); got != "[skipped]" {
		t.Errorf("pending row after run.finished = %s", got)
	}
	if got := row(t, s, "SELECT json_extract(stats, '$.state') FROM messages WHERE seq = ?", reqs[2].Seq); got != "[done]" {
		t.Errorf("done row after run.finished = %s", got)
	}
}

func TestMigration0012BackfillsSummaryStatsAndRunActions(t *testing.T) {
	dir := t.TempDir()
	old, err := open(dir, event.NewBus(16), embeddedUpTo(t, 11), "migrations")
	if err != nil {
		t.Fatal(err)
	}
	// Today's projector writes the action column, so the rows a core before 0012 made are written by hand.
	chatID, runID := NewID(), NewID()
	appendTo(t, old, "chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat"})
	data := `{"chatId":"` + chatID + `","summary":"sum","firstKeptSeq":7,"tokensBefore":1800,"tokensAfter":210}`
	for _, q := range []string{
		`INSERT INTO runs (id, chat_id, profile, model, state, origin, first_seq, last_seq, created_at)
			VALUES ('` + runID + `', '` + chatID + `', 'chat', 'm1', 'done', 'user', 2, 2, 1)`,
		`INSERT INTO events (seq, time, stream, type, v, data)
			VALUES (2, 1, 'run:` + runID + `', 'compaction.completed', 1, '` + data + `')`,
		`INSERT INTO messages (seq, chat_id, run_id, role, parts, created_at)
			VALUES (2, '` + chatID + `', '` + runID + `', 'summary', '[]', 1)`,
	} {
		if _, err := old.writer().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	old.Close()

	s := openPicksStore(t, dir)
	defer s.Close()
	if got := row(t, s, "SELECT stats FROM messages WHERE role = 'summary'"); got != `[{"tokensBefore":1800,"tokensAfter":210,"firstKeptSeq":7}]` {
		t.Errorf("stats = %s", got)
	}
	if r, _, err := s.Run(ctx, runID); err != nil || r.Action != "ask" {
		t.Errorf("Run = %+v, %v", r, err)
	}
}

func TestMigration0013BackfillsCompactRowsAndKeepsEarlierRows(t *testing.T) {
	dir := t.TempDir()
	old, err := open(dir, event.NewBus(16), embeddedUpTo(t, 12), "migrations")
	if err != nil {
		t.Fatal(err)
	}
	chatID := NewID()
	appendTo(t, old, "chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat"})
	done, failed, queued, asked := NewID(), NewID(), NewID(), NewID()
	data := `{"chatId":"` + chatID + `","summary":"sum","firstKeptSeq":7,"tokensBefore":1800,"tokensAfter":210}`
	run := func(id, action, state string, seq int, errCols string) string {
		return fmt.Sprintf(`INSERT INTO runs (id, chat_id, profile, model, state, origin, action, first_seq, last_seq,
			created_at, error_code, error_message) VALUES ('%s', '%s', 'chat', 'm1', '%s', 'user', '%s', %d, %d, %d, %s)`,
			id, chatID, state, action, seq, seq, seq*10, errCols)
	}
	for _, q := range []string{
		run(done, "compact", "done", 10, "NULL, NULL"),
		run(failed, "compact", "failed", 20, "'summary_failed', 'no summary'"),
		run(queued, "compact", "queued", 30, "NULL, NULL"),
		run(asked, "ask", "done", 40, "NULL, NULL"),
		`INSERT INTO events (seq, time, stream, type, v, data)
			VALUES (11, 1, 'run:` + done + `', 'compaction.completed', 1, '` + data + `')`,
		`INSERT INTO messages (seq, chat_id, run_id, role, parts, stats, created_at)
			VALUES (11, '` + chatID + `', '` + done + `', 'summary', '[]', '{"tokensBefore":1800}', 1)`,
		`INSERT INTO messages (seq, chat_id, run_id, role, parts, created_at)
			VALUES (41, '` + chatID + `', '` + asked + `', 'user', '[{"kind":"text","text":"zebra"}]', 1)`,
		`INSERT INTO messages_fts (rowid, chat_id, body) VALUES (41, '` + chatID + `', 'zebra')`,
	} {
		if _, err := old.writer().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	old.Close()

	s := openPicksStore(t, dir)
	defer s.Close()
	got := tableRows(t, s, `SELECT seq, run_id, stats, parts FROM messages WHERE role = 'compact' ORDER BY seq`)
	want := []string{
		fmt.Sprintf(`[10 %s {"state":"done"} []]`, done),
		fmt.Sprintf(`[20 %s {"state":"failed","error":{"code":"summary_failed","message":"no summary"}} []]`, failed),
		fmt.Sprintf(`[30 %s {"state":"skipped"} []]`, queued),
	}
	if !slices.Equal(got, want) {
		t.Errorf("compact rows = %v, want %v", got, want)
	}
	if got := row(t, s, "SELECT stats FROM messages WHERE role = 'summary'"); got != `[{"tokensBefore":1800}]` {
		t.Errorf("summary stats = %s", got)
	}
	if got := row(t, s, "SELECT seq FROM messages WHERE role = 'user'"); got != "[41]" {
		t.Errorf("user row = %s", got)
	}
	if hits, _, err := s.SearchChats(ctx, "zebra"); err != nil || len(hits) != 1 {
		t.Errorf("search = %v, %v", hits, err)
	}
}

var link = event.AnswerLink{From: 0, To: 1, AttachmentID: "a1", Page: 2, At: 40, Len: 90, Text: "the passage"}

// linksOf is the links column of the chat's messages, oldest first, as Transcript reads it.
func linksOf(t *testing.T, s *Store, chatID string) []json.RawMessage {
	t.Helper()
	msgs, _, _, err := s.Transcript(ctx, chatID)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]json.RawMessage, len(msgs))
	for i, m := range msgs {
		out[i] = m.Links
	}
	return out
}

func TestAnswerLinkedIsStoredOnItsAnswer(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, runID := newChat(t, s, "one")
	seq := appendTo(t, s, "run:"+runID, answer(chatID, "a", false), event.RunFinished{ChatID: chatID, State: "done"})[0].Seq
	if got := linksOf(t, s, chatID); got[0] != nil || got[1] != nil {
		t.Fatalf("links before the event = %s, want nil", got)
	}

	linked := appendTo(t, s, "run:"+runID, event.AnswerLinked{ChatID: chatID, Seq: seq, Links: []event.AnswerLink{link}})[0]
	var got []event.AnswerLink
	raw := linksOf(t, s, chatID)
	if err := json.Unmarshal(raw[1], &got); err != nil || !slices.Equal(got, []event.AnswerLink{link}) {
		t.Fatalf("links = %s, %v; want %+v", raw[1], err, link)
	}
	if raw[0] != nil {
		t.Errorf("the question has links %s", raw[0])
	}
	if c := readChat(t, s, chatID); c.LastSeq != linked.Seq || c.ActiveRun != "" {
		t.Errorf("chat = %+v, want last seq %d and no active run", c, linked.Seq)
	}

	appendTo(t, s, "run:"+runID, event.AnswerLinked{ChatID: chatID, Seq: seq, Links: []event.AnswerLink{}})
	if got := linksOf(t, s, chatID); string(got[1]) != "[]" {
		t.Errorf("links after an empty event = %s, want []", got[1])
	}
}

func TestAnswerLinkedOfNoSuchAnswerChangesNothing(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, runID := newChat(t, s, "one")
	appendTo(t, s, "run:"+runID, answer(chatID, "a", false))
	other, otherRun := newChat(t, s, "two")
	theirs := appendTo(t, s, "run:"+otherRun, answer(other, "b", false))[0].Seq
	msgs, _, _, err := s.Transcript(ctx, chatID)
	if err != nil {
		t.Fatal(err)
	}

	tables := func() (rows []string) {
		for _, table := range viewTables {
			rows = append(rows, tableRows(t, s, "SELECT * FROM "+table+" ORDER BY 1")...)
		}
		return rows
	}
	before := tables()
	for name, seq := range map[string]int64{"an unknown seq": 9999, "another chat's": theirs, "a user message's": msgs[0].Seq} {
		appendTo(t, s, "run:"+runID, event.AnswerLinked{ChatID: chatID, Seq: seq, Links: []event.AnswerLink{link}})
		if after := tables(); !slices.Equal(after, before) {
			t.Errorf("%s changed the views:\nbefore %v\nafter  %v", name, before, after)
		}
	}
}

func TestMigration0020LeavesEarlierAnswersUnmatched(t *testing.T) {
	dir := t.TempDir()
	old, err := open(dir, event.NewBus(16), embeddedUpTo(t, 19), "migrations")
	if err != nil {
		t.Fatal(err)
	}
	// Today's projector reads 0024's temporary column to index a message, so the messages are written by hand.
	chatID := NewID()
	appendTo(t, old, "chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat"})
	if _, err := old.writer().Exec(`INSERT INTO messages (seq, chat_id, run_id, role, parts, created_at)
		VALUES (2, ?, 'r1', 'user', '[]', 1), (3, ?, 'r1', 'assistant', '[]', 1)`, chatID, chatID); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := openPicksStore(t, dir)
	defer s.Close()
	if v, _ := s.Version(); v != 24 {
		t.Fatalf("version = %d", v)
	}
	if got := linksOf(t, s, chatID); len(got) != 2 || got[0] != nil || got[1] != nil {
		t.Errorf("links = %s, want two messages without", got)
	}
}

// tickClock gives each of the store's appends its own millisecond.
func tickClock(s *Store) {
	at := int64(1000)
	s.now = func() time.Time { at++; return time.UnixMilli(at) }
}

func TestPinAndArchiveEventsSetTheirTimesAndKeepUpdatedAt(t *testing.T) {
	s, _ := newEventStore(t)
	tickClock(s)
	chatID, _ := newChat(t, s, "one")
	before, _, err := s.Chat(ctx, chatID)
	if err != nil {
		t.Fatal(err)
	}
	pin, unpin := event.ChatPinned{Pinned: true}, event.ChatPinned{}
	archive, unarchive := event.ChatArchived{Archived: true}, event.ChatArchived{}
	steps := []struct {
		name             string
		event            event.Payload
		pinned, archived bool // which column holds this event's time
	}{
		{"pinned", pin, true, false},
		{"unpinned", unpin, false, false},
		{"archived", archive, false, true},
		{"unarchived", unarchive, false, false},
		{"pinned again", pin, true, false},
		{"pinned then archived", archive, false, true},
		{"archived then pinned", pin, true, false},
	}
	for _, step := range steps {
		e := appendTo(t, s, "chat:"+chatID, step.event)[0]
		c, _, err := s.Chat(ctx, chatID)
		if err != nil {
			t.Fatal(err)
		}
		var pinnedAt, archivedAt int64
		if step.pinned {
			pinnedAt = e.Time
		}
		if step.archived {
			archivedAt = e.Time
		}
		if c.PinnedAt != pinnedAt || c.ArchivedAt != archivedAt {
			t.Errorf("%s: PinnedAt %d, ArchivedAt %d, want %d, %d", step.name, c.PinnedAt, c.ArchivedAt, pinnedAt, archivedAt)
		}
		if c.UpdatedAt != before.UpdatedAt || c.LastSeq != e.Seq {
			t.Errorf("%s: UpdatedAt %d, LastSeq %d, want %d, %d", step.name, c.UpdatedAt, c.LastSeq, before.UpdatedAt, e.Seq)
		}
	}
}

func TestArchivedChatsKeepTheirPlaceInTheListAndSearch(t *testing.T) {
	s, _ := newEventStore(t)
	tickClock(s)
	oldest, _ := newChat(t, s, "first")
	middle, _ := newChat(t, s, "needle")
	newest, _ := newChat(t, s, "third")
	appendTo(t, s, "chat:"+middle, event.ChatArchived{Archived: true})

	chats, _, err := s.Chats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, c := range chats {
		ids = append(ids, c.ID)
	}
	if want := []string{newest, middle, oldest}; !slices.Equal(ids, want) {
		t.Errorf("Chats = %v, want %v", ids, want)
	}
	if hits := search(t, s, "needle"); len(hits) != 1 || hits[0].Chat.ID != middle || hits[0].Chat.ArchivedAt == 0 {
		t.Errorf("hits = %+v, want the archived chat with ArchivedAt", hits)
	}
}

func TestMigration0022LeavesEarlierChatsNeitherPinnedNorArchived(t *testing.T) {
	dir := t.TempDir()
	old, err := open(dir, event.NewBus(16), embeddedUpTo(t, 21), "migrations")
	if err != nil {
		t.Fatal(err)
	}
	// The views write no later column for this event, so the older schema takes it.
	chatID := NewID()
	appendTo(t, old, "chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat"})
	old.Close()

	s := openPicksStore(t, dir)
	defer s.Close()
	if v, _ := s.Version(); v != 24 {
		t.Fatalf("version = %d", v)
	}
	c, _, err := s.Chat(ctx, chatID)
	if err != nil {
		t.Fatal(err)
	}
	if c.PinnedAt != 0 || c.ArchivedAt != 0 {
		t.Errorf("PinnedAt %d, ArchivedAt %d, want 0, 0", c.PinnedAt, c.ArchivedAt)
	}
}

func TestMigration0023LeavesEarlierChatsWithoutAProject(t *testing.T) {
	dir := t.TempDir()
	old, err := open(dir, event.NewBus(16), embeddedUpTo(t, 22), "migrations")
	if err != nil {
		t.Fatal(err)
	}
	// The views write no later column for this event, so the older schema takes it.
	chatID := NewID()
	appendTo(t, old, "chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat"})
	old.Close()

	s := openPicksStore(t, dir)
	defer s.Close()
	if v, _ := s.Version(); v != 24 {
		t.Fatalf("version = %d", v)
	}
	c, _, err := s.Chat(ctx, chatID)
	if err != nil {
		t.Fatal(err)
	}
	if c.ProjectID != "" {
		t.Errorf("ProjectID = %q, want none", c.ProjectID)
	}
	if projects, _, err := s.Projects(ctx); err != nil || len(projects) != 0 {
		t.Errorf("projects = %+v, %v, want none", projects, err)
	}
}

func TestMigration0024LeavesEarlierChatsListedAndNotTemporary(t *testing.T) {
	dir := t.TempDir()
	old, err := open(dir, event.NewBus(16), embeddedUpTo(t, 23), "migrations")
	if err != nil {
		t.Fatal(err)
	}
	chatID := NewID()
	appendTo(t, old, "chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat"})
	for _, q := range []string{
		`INSERT INTO messages (seq, chat_id, run_id, role, parts, created_at)
			VALUES (2, '` + chatID + `', 'r1', 'user', '[{"kind":"text","text":"zebra"}]', 1)`,
		`INSERT INTO messages_fts (rowid, chat_id, body) VALUES (2, '` + chatID + `', 'zebra')`,
	} {
		if _, err := old.writer().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	old.Close()

	s := openPicksStore(t, dir)
	defer s.Close()
	if v, _ := s.Version(); v != 24 {
		t.Fatalf("version = %d", v)
	}
	if readChat(t, s, chatID).Temporary {
		t.Error("an earlier chat is temporary")
	}
	if rows, _, err := s.Chats(ctx); err != nil || !slices.Equal(chatIDs(rows), []string{chatID}) {
		t.Errorf("Chats = %v, %v, want the chat", chatIDs(rows), err)
	}
	if got := hitIDs(search(t, s, "zebra")); !slices.Equal(got, []string{chatID}) {
		t.Errorf("search = %v, want the chat", got)
	}
	if ids, err := s.TemporaryChats(ctx); err != nil || len(ids) != 0 {
		t.Errorf("TemporaryChats = %v, %v, want none", ids, err)
	}
}

// fillChat gives a new chat a run with quotes and a file, a rewound run and a user's title.
func fillChat(t *testing.T, s *Store, created event.ChatCreated) (chatID string) {
	t.Helper()
	chatID = NewID()
	appendTo(t, s, "chat:"+chatID, created)
	first, rewound := NewID(), NewID()
	appendTo(t, s, "run:"+first,
		event.RunQueued{ChatID: chatID, Profile: "chat", Model: "m1", Origin: "user", RequestID: NewID()},
		event.InputReceived{ChatID: chatID, Text: "walrus text", RequestID: NewID(),
			Quotes:      []event.Quote{{Text: "walrus quote", Reply: "walrus reply"}, {Text: "bare quote"}},
			Attachments: []event.Attachment{{ID: NewID(), Kind: "text", Name: "walrus.txt", Mime: "text/plain"}}},
		event.MessageCompleted{ChatID: chatID, Model: "m1", Parts: []event.MessagePart{
			{Kind: "reasoning", Text: "hidden"}, {Kind: "text", Text: "walrus "}, {Kind: "text", Text: "answer"}}},
		event.CompactionCompleted{ChatID: chatID, Summary: "summary", FirstKeptSeq: 3},
		event.RunFinished{ChatID: chatID, State: "done"})
	queueRun(t, s, chatID, rewound, "taken back")
	appendTo(t, s, "run:"+rewound, answer(chatID, "taken back too", false), event.RunFinished{ChatID: chatID, State: "done"})
	appendTo(t, s, "chat:"+chatID, event.TurnRetracted{RunID: rewound}, event.ChatTitled{Title: "Walrus title", Source: "user"})
	return chatID
}

func TestATemporaryChatIsNeitherListedNorSearchedButReadByID(t *testing.T) {
	s, _ := newEventStore(t)
	chatID := fillChat(t, s, event.ChatCreated{Model: "m1", Profile: "chat", Temporary: true})
	kept, _ := newChat(t, s, "another walrus")
	second := NewID()
	appendTo(t, s, "chat:"+second, event.ChatCreated{Model: "m1", Profile: "chat", Temporary: true})

	if rows, _, err := s.Chats(ctx); err != nil || !slices.Equal(chatIDs(rows), []string{kept}) {
		t.Errorf("Chats = %v, %v, want only the other chat", chatIDs(rows), err)
	}
	if got := hitIDs(search(t, s, "walrus")); !slices.Equal(got, []string{kept}) {
		t.Errorf("search = %v, want only the other chat", got)
	}
	if got := tableRows(t, s, "SELECT rowid FROM messages_fts WHERE chat_id = ?", chatID); len(got) != 0 {
		t.Errorf("messages_fts holds %v of a temporary chat", got)
	}
	if c := readChat(t, s, chatID); !c.Temporary || c.Title != "Walrus title" {
		t.Errorf("Chat = %+v, want it temporary with its title", c)
	}
	if msgs, runs, _, err := s.Transcript(ctx, chatID); err != nil || len(msgs) != 5 || len(runs) != 2 {
		t.Errorf("Transcript = %d messages, %d runs, %v, want 5 and 2", len(msgs), len(runs), err)
	}
	if ids, err := s.TemporaryChats(ctx); err != nil || !slices.Equal(ids, []string{chatID, second}) {
		t.Errorf("TemporaryChats = %v, %v, want both, oldest first", ids, err)
	}
}

func TestAKeptChatIsIndexedLikeOneThatWasNeverTemporary(t *testing.T) {
	index := func(s *Store) []string { return tableRows(t, s, "SELECT rowid, body FROM messages_fts ORDER BY rowid") }
	never, _ := newEventStore(t)
	fillChat(t, never, event.ChatCreated{Model: "m1", Profile: "chat"})
	want := index(never)
	if len(want) != 3 {
		t.Fatalf("index = %q, want the title, an input and an answer", want)
	}

	s, _ := newEventStore(t)
	chatID := fillChat(t, s, event.ChatCreated{Model: "m1", Profile: "chat", Temporary: true})
	for _, step := range []string{"kept", "kept again"} {
		appendTo(t, s, "chat:"+chatID, event.ChatTemporary{})
		if got := index(s); !slices.Equal(got, want) {
			t.Errorf("%s: index = %q\nwant %q", step, got, want)
		}
	}
	if readChat(t, s, chatID).Temporary {
		t.Error("still temporary")
	}
	if rows, _, err := s.Chats(ctx); err != nil || !slices.Equal(chatIDs(rows), []string{chatID}) {
		t.Errorf("Chats = %v, %v, want the kept chat", chatIDs(rows), err)
	}
	queueRun(t, s, chatID, NewID(), "penguin")
	if got := hitIDs(search(t, s, "penguin")); !slices.Equal(got, []string{chatID}) {
		t.Errorf("search for a later message = %v, want the chat", got)
	}
}

// filesWith is the database's files in dir that hold marker.
func filesWith(t *testing.T, dir, marker string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, FileName+"*"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no database files: %v", err)
	}
	var found []string
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			if strings.HasSuffix(p, "-shm") { // the WAL's index: locked on Windows, and it holds no page content
				continue
			}
			t.Fatal(err)
		}
		if strings.Contains(string(data), marker) {
			found = append(found, filepath.Base(p))
		}
	}
	return found
}

func TestADeletedTemporaryChatsTextIsInNoFile(t *testing.T) {
	const marker = "zanzibarmarker"
	dir := t.TempDir()
	s, err := Open(dir, event.NewBus(4096))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	chatID, other := NewID(), NewID()
	appendTo(t, s, "chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat", Temporary: true})
	appendTo(t, s, "chat:"+other, event.ChatCreated{Model: "m1", Profile: "chat"})
	// Texts from a few bytes to several pages, between another chat's, so pages are split, shared and joined again.
	for i := range 40 {
		run, otherRun := NewID(), NewID()
		queueRun(t, s, chatID, run, strings.Repeat(marker+" ", 1+i*i))
		queueRun(t, s, other, otherRun, strings.Repeat("ordinary ", 1+i*7))
		appendTo(t, s, "run:"+run, answer(chatID, strings.Repeat(marker+" ", 1+i*3), false))
		if i%10 == 0 {
			appendTo(t, s, "chat:"+chatID, event.TurnRetracted{RunID: run}, event.ChatTitled{Title: marker, Source: "user"})
		}
	}
	if got := filesWith(t, dir, marker); len(got) == 0 {
		t.Fatal("the marker is in no file before the delete, so this test sees nothing")
	}

	if err := s.DeleteChat(ctx, chatID); err != nil {
		t.Fatal(err)
	}
	if got := filesWith(t, dir, marker); len(got) != 0 {
		t.Errorf("the marker is still in %v", got)
	}
	if info, err := os.Stat(filepath.Join(dir, FileName+"-wal")); err != nil || info.Size() != 0 {
		t.Errorf("write-ahead log = %v, %v, want it empty", info, err)
	}
	if msgs, _, _, err := s.Transcript(ctx, other); err != nil || len(msgs) != 40 {
		t.Errorf("the other chat has %d messages, %v, want 40", len(msgs), err)
	}
}

func TestDeletingAnotherChatLeavesTheWriteAheadLog(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, event.NewBus(64))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	chatID, _ := newChat(t, s, "hello")
	if err := s.DeleteChat(ctx, chatID); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(dir, FileName+"-wal")); err != nil || info.Size() == 0 {
		t.Errorf("write-ahead log = %v, %v, want it not cut", info, err)
	}
}

func TestATemporaryChatIsDeletedWhileAReaderHoldsTheLog(t *testing.T) {
	s, bus := newEventStore(t)
	chatID := fillChat(t, s, event.ChatCreated{Model: "m1", Profile: "chat", Temporary: true})
	if _, err := s.writer().Exec("PRAGMA busy_timeout = 50"); err != nil { // not the 5 s a busy cut may wait
		t.Fatal(err)
	}
	tx, err := s.reader().Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow("SELECT count(*) FROM chats").Scan(&n); err != nil { // the read starts here, not at Begin
		t.Fatal(err)
	}
	_, live, cancel := bus.Subscribe(event.Filter{Streams: []string{"system"}})
	defer cancel()

	if err := s.DeleteChat(ctx, chatID); err != nil {
		t.Fatalf("DeleteChat = %v, want nil", err)
	}
	select {
	case e := <-live:
		if e.Type != "chat.deleted" {
			t.Errorf("published %s", e.Type)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no chat.deleted published")
	}
}

func TestChatTranscriptAndRunReturnErrNotFoundForUnknownIDs(t *testing.T) {
	s, _ := newEventStore(t)
	newChat(t, s, "hi")
	if _, _, err := s.Chat(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Chat: %v", err)
	}
	if _, _, _, err := s.Transcript(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Transcript: %v", err)
	}
	if _, _, err := s.Run(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Run: %v", err)
	}
}

func TestTranscriptReturnsMessagesAndRunsOldestFirstWithSeqAtOrAboveNewestMessage(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, first := newChat(t, s, "one")
	appendTo(t, s, "run:"+first, answer(chatID, "a", false), event.RunFinished{ChatID: chatID, State: "done"})
	second := NewID()
	queueRun(t, s, chatID, second, "two")
	appendTo(t, s, "run:"+second, answer(chatID, "b", true))

	msgs, runs, seq, err := s.Transcript(ctx, chatID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for i, m := range msgs {
		if i > 0 && m.Seq <= msgs[i-1].Seq {
			t.Errorf("message %d seq %d not after %d", i, m.Seq, msgs[i-1].Seq)
		}
		got = append(got, m.Role+" "+m.RunID+" "+string(m.Parts))
	}
	want := []string{
		"user " + first + ` [{"kind":"text","text":"one"}]`,
		"assistant " + first + ` [{"kind":"text","text":"a"}]`,
		"user " + second + ` [{"kind":"text","text":"two"}]`,
		"assistant " + second + ` [{"kind":"text","text":"b"}]`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("messages = %v\nwant %v", got, want)
	}
	if !msgs[3].Partial || msgs[3].Failed || msgs[3].Retracted {
		t.Errorf("last message flags = %+v", msgs[3])
	}
	if len(runs) != 2 || runs[0].ID != first || runs[1].ID != second || runs[0].State != "done" || runs[0].FinishedAt == 0 ||
		runs[1].FinishedAt != 0 {
		t.Errorf("runs = %+v", runs)
	}
	if seq < msgs[3].Seq {
		t.Errorf("seq %d below the newest message's %d", seq, msgs[3].Seq)
	}
	if r, rseq, err := s.Run(ctx, second); err != nil || r.ChatID != chatID || r.State != "queued" || rseq < r.LastSeq {
		t.Errorf("Run = %+v, %d, %v", r, rseq, err)
	}
}

func TestOpenRunsReturnsOnlyQueuedAndRunningRuns(t *testing.T) {
	s, _ := newEventStore(t)
	_, queued := newChat(t, s, "queued")
	runningChat, running := newChat(t, s, "running")
	appendTo(t, s, "run:"+running, event.RunStarted{ChatID: runningChat})
	pausedChat, paused := newChat(t, s, "paused")
	appendTo(t, s, "run:"+paused, event.RunStarted{ChatID: pausedChat}, event.RunPaused{ChatID: pausedChat, Reason: "interrupted"})
	doneChat, done := newChat(t, s, "done")
	appendTo(t, s, "run:"+done, event.RunFinished{ChatID: doneChat, State: "done"})

	rows, err := s.OpenRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rows {
		got = append(got, r.ID)
	}
	if !slices.Equal(got, []string{queued, running}) {
		t.Errorf("open runs = %v, want [queued running]", got)
	}
}

func TestRequestFindsRunByItsRequestIDAndByQueuedInputs(t *testing.T) {
	s, _ := newEventStore(t)
	chatID, runID := NewID(), NewID()
	appendTo(t, s, "chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat"})
	first := queueRun(t, s, chatID, runID, "one")
	appendTo(t, s, "run:"+runID, event.InputReceived{ChatID: chatID, Text: "more", RequestID: "req-2"})

	for _, id := range []string{first, "req-2"} {
		ref, ok, err := s.Request(ctx, id)
		if err != nil || !ok || ref != (RequestRef{RunID: runID, ChatID: chatID}) {
			t.Errorf("Request(%s) = %+v, %v, %v", id, ref, ok, err)
		}
	}
	if _, ok, err := s.Request(ctx, "unknown"); ok || err != nil {
		t.Errorf("unknown request: ok %v, err %v", ok, err)
	}
}

func TestDeleteChatRemovesItsAndItsRunsEventsAndRowsKeepsOthersAndPublishes(t *testing.T) {
	s, bus := newEventStore(t)
	gone, goneRun := newChat(t, s, "gone")
	appendTo(t, s, "run:"+goneRun, answer(gone, "a", false), event.RunFinished{ChatID: gone, State: "done"})
	goneSecond := NewID()
	queueRun(t, s, gone, goneSecond, "again")
	kept, keptRun := newChat(t, s, "kept")
	_, live, cancel := bus.Subscribe(event.Filter{Streams: []string{"system"}})
	defer cancel()

	if err := s.DeleteChat(ctx, gone); err != nil {
		t.Fatal(err)
	}

	select {
	case e := <-live:
		if e.Type != "chat.deleted" || e.Stream != "system" || string(e.Data) != `{"chatId":"`+gone+`"}` {
			t.Errorf("published %+v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no chat.deleted published")
	}
	events, err := s.Log().Read(ctx, 0, event.Filter{}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var streams []string
	for _, e := range events {
		streams = append(streams, e.Stream+" "+e.Type)
	}
	want := []string{
		"chat:" + kept + " chat.created", "run:" + keptRun + " run.queued", "run:" + keptRun + " input.received",
		"system chat.deleted",
	}
	if !slices.Equal(streams, want) {
		t.Errorf("events = %v\nwant %v", streams, want)
	}
	for table, column := range map[string]string{"chats": "id", "runs": "chat_id", "messages": "chat_id", "requests": "chat_id"} {
		if got := tableRows(t, s, "SELECT * FROM "+table+" WHERE "+column+" = ?", gone); len(got) != 0 {
			t.Errorf("%s still has %v", table, got)
		}
	}
	if got := row(t, s, "SELECT count(*) FROM runs WHERE id IN (?, ?)", goneRun, goneSecond); got != "[0]" {
		t.Errorf("gone runs left: %s", got)
	}
	if rows, _, err := s.Chats(ctx); err != nil || !slices.Equal(chatIDs(rows), []string{kept}) {
		t.Errorf("chats = %v, %v", chatIDs(rows), err)
	}
	if _, runs, _, err := s.Transcript(ctx, kept); err != nil || len(runs) != 1 {
		t.Errorf("kept transcript runs = %+v, %v", runs, err)
	}
}

func TestDeleteChatOfUnknownChatIsErrNotFoundAndAppendsNothing(t *testing.T) {
	s, _ := newEventStore(t)
	newChat(t, s, "hi")
	before := head(t, s)
	if err := s.DeleteChat(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if after := head(t, s); after != before {
		t.Errorf("head moved from %d to %d", before, after)
	}
}

func TestFinishingARunReadsOnlyItsChatsMessages(t *testing.T) {
	s, err := Open(t.TempDir(), event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.writer().Query("EXPLAIN QUERY PLAN "+skipCompact, "chat", "run")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var line string
		if err := rows.Scan(&id, &parent, &unused, &line); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, line)
	}
	if want := []string{"SEARCH messages USING INDEX messages_chat (chat_id=?)"}; !slices.Equal(plan, want) {
		t.Errorf("plan = %q, want %q", plan, want)
	}
}
