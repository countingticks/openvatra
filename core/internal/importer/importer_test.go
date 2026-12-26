package importer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/countingticks/openvatra/core/internal/attachments"
	"github.com/countingticks/openvatra/core/internal/chats"
	"github.com/countingticks/openvatra/core/internal/config"
	"github.com/countingticks/openvatra/core/internal/datajob"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/profile"
	"github.com/countingticks/openvatra/core/internal/provider"
	"github.com/countingticks/openvatra/core/internal/provider/providertest"
	"github.com/countingticks/openvatra/core/internal/run"
	"github.com/countingticks/openvatra/core/internal/sched"
	"github.com/countingticks/openvatra/core/internal/store"
)

// fixture is a Service over a real store.
type fixture struct {
	*Service
	t      *testing.T
	store  *store.Store
	events <-chan event.Event
	logged *bytes.Buffer
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	bus := event.NewBus(4096)
	st, err := store.Open(t.TempDir(), bus)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	_, events, cancel := bus.Subscribe(event.Filter{})
	t.Cleanup(cancel)
	logged := &bytes.Buffer{}
	return &fixture{Service: New(Config{Store: st, Logger: slog.New(slog.NewTextHandler(logged, nil))}),
		t: t, store: st, events: events, logged: logged}
}

func noReport(int64, int64) {}

// imports makes the import of path succeed with want.
func (f *fixture) imports(path string, want datajob.ImportResult) {
	f.t.Helper()
	got, err := f.Import(bg, path, noReport)
	if err != nil || got != want {
		f.t.Fatalf("Import = %+v, %v; want %+v", got, err, want)
	}
}

// chats is the chat list, newest first.
func (f *fixture) chats() []store.ChatRow {
	f.t.Helper()
	rows, _, err := f.store.Chats(bg)
	if err != nil {
		f.t.Fatal(err)
	}
	return rows
}

func (f *fixture) titles() []string {
	var titles []string
	for _, c := range f.chats() {
		titles = append(titles, c.Title)
	}
	return titles
}

// stored is the events of the log.
func (f *fixture) stored() []event.Event {
	f.t.Helper()
	events, err := f.store.Log().Read(bg, 0, event.Filter{}, 1000)
	if err != nil {
		f.t.Fatal(err)
	}
	return events
}

// told is the Count of every chats.imported published since the last call; any other event fails the test.
func (f *fixture) told() []int {
	f.t.Helper()
	var counts []int
	for {
		select {
		case e := <-f.events:
			var p event.ChatsImported
			if e.Type != "chats.imported" || e.Stream != "system" || json.Unmarshal(e.Data, &p) != nil {
				f.t.Fatalf("published %s on %s: %s", e.Type, e.Stream, e.Data)
			}
			counts = append(counts, p.Count)
		default:
			return counts
		}
	}
}

// talk is the JSON of a ChatGPT conversation: texts in turn from the user and the assistant, 10 s apart from at on.
func talk(id, title string, at int, texts ...string) string {
	mapping := map[string]any{}
	parent := ""
	for i, text := range texts {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		node := fmt.Sprintf("n%d", i)
		mapping[node] = map[string]any{"parent": parent, "message": map[string]any{
			"author": map[string]any{"role": role}, "create_time": at + 10*i,
			"content":  map[string]any{"content_type": "text", "parts": []string{text}},
			"metadata": map[string]any{"model_slug": "gpt-4o"}}}
		parent = node
	}
	raw, err := json.Marshal(map[string]any{"id": id, "title": title, "create_time": at, "current_node": parent, "mapping": mapping})
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func (f *fixture) export(conversations ...string) string {
	f.t.Helper()
	return writeFile(f.t, "conversations.json", []byte("["+strings.Join(conversations, ",")+"]"))
}

func TestAConversationIsWrittenAsAFinishedChat(t *testing.T) {
	f := newFixture(t)
	f.imports(filepath.Join("testdata", "chatgpt", "turns.json"), datajob.ImportResult{Imported: 1, Empty: 2})
	chat := f.chats()[0]
	if chat.Title != "Turns" || chat.TitleSource != "user" || chat.Model != "gpt-4o" || chat.Profile != "chat" ||
		chat.CreatedAt != start || chat.UpdatedAt != start+8000 || chat.ArchivedAt != start+900_000 || chat.ActiveRun != "" ||
		!chat.Options.Equal(event.DefaultChatOptions()) {
		t.Errorf("chat = %+v", chat)
	}

	msgs, runs, _, err := f.store.Transcript(bg, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	var gotRuns []string
	for _, r := range runs {
		gotRuns = append(gotRuns, fmt.Sprint(r.Origin, " ", r.State, " ", r.Model, " ", r.CreatedAt-start, " ", r.FinishedAt-start))
	}
	if want := []string{"import done gpt-4o 3000 5000", "import done gpt-default 6000 7000", "import stopped gpt-4o 8000 8000"}; !slices.Equal(gotRuns, want) {
		t.Errorf("runs = %q\nwant   %q", gotRuns, want)
	}
	var gotMsgs []string
	for _, m := range msgs {
		var parts []event.MessagePart
		if err := json.Unmarshal(m.Parts, &parts); err != nil || len(parts) != 1 || m.Partial || m.Failed {
			t.Fatalf("message %+v: %v", m, err)
		}
		gotMsgs = append(gotMsgs, fmt.Sprint(m.Role, " ", m.CreatedAt-start, " ", parts[0].Text))
		var stats event.MessageStats
		if m.Role == "assistant" && (json.Unmarshal(m.Stats, &stats) != nil || !reflect.DeepEqual(stats, event.MessageStats{})) {
			t.Errorf("stats = %s, want none", m.Stats)
		}
	}
	if want := []string{"user 3000 One\n\nTwo", "assistant 5000 Let me look.\n\nThree", "user 6000 Next", "assistant 7000 Four",
		"user 8000 Never answered"}; !slices.Equal(gotMsgs, want) {
		t.Errorf("messages = %q\nwant       %q", gotMsgs, want)
	}

	var types []string
	for _, e := range f.stored() {
		types = append(types, e.Type)
	}
	if want := []string{"chat.created", "chat.titled", "chat.options",
		"run.queued", "input.received", "message.completed", "run.finished",
		"run.queued", "input.received", "message.completed", "run.finished",
		"run.queued", "input.received", "run.finished",
		"chat.archived", "chats.imported"}; !slices.Equal(types, want) {
		t.Errorf("events = %v\nwant     %v", types, want)
	}
	for i, id := range []string{"import:chatgpt:turns", "import:chatgpt:turns:2", "import:chatgpt:turns:3"} {
		if ref, ok, err := f.store.Request(bg, id); err != nil || !ok || ref.RunID != runs[i].ID {
			t.Errorf("request %s = %+v, %v, %v", id, ref, ok, err)
		}
	}
	if got := f.told(); !slices.Equal(got, []int{1}) {
		t.Errorf("chats.imported said %v, want 1 once", got)
	}
}

func TestTheTitleAndModelOfAnImportedChat(t *testing.T) {
	f := newFixture(t)
	long := strings.Repeat("ăb ", 100)
	f.imports(f.export(talk("a", " \n", 1700000300, "What is a very long first message cut to when it has no title?"),
		talk("b", long, 1700000200, "Hi", "Hello"), talk("c", "Two\nlines", 1700000100, "Hi", "Hello")), datajob.ImportResult{Imported: 3})
	got := f.chats()
	if got[0].Title != "What is a very long first message cut to when it…" || got[0].TitleSource == "user" || got[0].Model != "chatgpt" {
		t.Errorf("without a title or an answer: %+v", got[0])
	}
	if n := utf8.RuneCountInString(got[1].Title); n < 199 || n > 200 || !strings.HasPrefix(long, got[1].Title) || got[1].Model != "gpt-4o" {
		t.Errorf("a long title has %d characters: %q", n, got[1].Title)
	}
	if got[2].Title != "Two lines" {
		t.Errorf("title = %q", got[2].Title)
	}
}

func TestAnImportedTextIsKeptWhole(t *testing.T) {
	f := newFixture(t)
	long := strings.Repeat("word ", 50_000) + "end" // a message box takes 200,000 characters
	f.imports(f.export(talk("a", "Long", 1700000000, long, "Read.")), datajob.ImportResult{Imported: 1})
	msgs, _, _, err := f.store.Transcript(bg, f.chats()[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var parts []event.MessagePart
	if err := json.Unmarshal(msgs[0].Parts, &parts); err != nil || len(parts) != 1 || parts[0].Text != long {
		t.Errorf("the text has %d parts, %v; want it whole", len(parts), err)
	}
}

func TestTheSameExportTwiceAddsNothing(t *testing.T) {
	f := newFixture(t)
	a, b := talk("a", "A", 1700000000, "Hi", "Hello"), talk("b", "B", 1700001000, "Hi", "Hello")
	path := f.export(a, b)
	f.imports(path, datajob.ImportResult{Imported: 2})
	f.told()
	before := len(f.stored())
	f.imports(path, datajob.ImportResult{Existing: 2})
	f.imports(f.export(talk("a", "A", 1700000000, "Hi", "Hello", "More", "Sure")), datajob.ImportResult{Existing: 1}) // it has grown
	if got := f.told(); got != nil || len(f.stored()) != before {
		t.Errorf("told %v, %d events more; want nothing written", got, len(f.stored())-before)
	}

	if err := f.store.DeleteChat(bg, f.chats()[0].ID); err != nil {
		t.Fatal(err)
	}
	f.imports(path, datajob.ImportResult{Imported: 1, Existing: 1})
	if got := f.titles(); !slices.Equal(got, []string{"B", "A"}) {
		t.Errorf("chats = %v, want the deleted one back", got)
	}
}

func TestImportedChatsAreInTheOrderOfTheirLastMessages(t *testing.T) {
	f := newFixture(t)
	f.imports(f.export(talk("a", "Middle", 1700000500, "Hi", "Hello"), talk("b", "Oldest", 1700000100, "Hi", "Hello"),
		talk("c", "Newest", 1700000490, "Hi", "Hello", "More", "Sure")), datajob.ImportResult{Imported: 3})
	if got := f.titles(); !slices.Equal(got, []string{"Newest", "Middle", "Oldest"}) {
		t.Errorf("chats = %v", got)
	}
}

func TestACancelKeepsTheChatsWrittenSoFar(t *testing.T) {
	f := newFixture(t)
	// Padding, so that the second conversation is read after the first is written.
	path := f.export(talk("a", "A", 1700000000, "Hi", "Hello")+strings.Repeat(" ", 200<<10), talk("b", "B", 1700001000, "Hi", "Hello"))
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	got, err := f.Import(ctx, path, func(int64, int64) {
		if len(f.chats()) == 1 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) || got != (datajob.ImportResult{Imported: 1}) {
		t.Fatalf("Import = %+v, %v; want 1 imported and the cancel", got, err)
	}
	if told := f.told(); !slices.Equal(told, []int{1}) || !slices.Equal(f.titles(), []string{"A"}) {
		t.Errorf("told %v, chats %v; want A", told, f.titles())
	}
	f.imports(path, datajob.ImportResult{Imported: 1, Existing: 1})
}

func TestABrokenOffExportSaysHowMuchCame(t *testing.T) {
	whole := []string{talk("a", "A", 1700000000, "Hi", "Hello"), talk("b", "B", 1700001000, "Hi", "Hello")}
	for n, want := range []string{"No chats were imported before that.", "1 chat was imported before that.", "2 chats were imported before that."} {
		f := newFixture(t)
		cut := "[" + strings.Join(append(slices.Clone(whole[:n]), `{"id":"c","mapping":{`), ",")
		got, err := f.Import(bg, writeFile(t, "a.json", []byte(cut)), noReport)
		var known *datajob.Error
		if !errors.As(err, &known) || known.Code != "export_damaged" || known.Message != "The file breaks off. "+want {
			t.Errorf("err = %v, want export_damaged: … %s", err, want)
		}
		if got != (datajob.ImportResult{Imported: n}) || len(f.chats()) != n {
			t.Errorf("result = %+v with %d chats, want %d", got, len(f.chats()), n)
		}
		if told := f.told(); n > 0 && !slices.Equal(told, []int{n}) || n == 0 && told != nil {
			t.Errorf("told %v after %d chats", told, n)
		}
	}
}

func TestTheLogHasTheCountsOnly(t *testing.T) {
	f := newFixture(t)
	f.imports(f.export(talk("secret-id", "Secret title", 1700000000, "Secret question", "Secret answer"), `{"mapping":"Secret"}`),
		datajob.ImportResult{Imported: 1, Unreadable: 1})
	got := f.logged.String()
	if !strings.Contains(got, "imported=1 existing=0 unreadable=1 empty=0") || strings.Contains(strings.ToLower(got), "secret") {
		t.Errorf("log = %s", got)
	}
}

func TestASendToAnImportedChatGoesOnWithAnInstalledModel(t *testing.T) {
	f := newFixture(t)
	cfg := config.New(f.store, slog.New(slog.DiscardHandler))
	config.Register[chats.Settings, struct{}](cfg, chats.ID, chats.DefaultSettings(), nil)
	model := providertest.NewScripted(providertest.Turn{Text: []string{"Go on."}})
	installed := provider.Model{ID: "local", Kind: provider.ModelChat, Context: 8192}
	files := attachments.New(attachments.Config{Dir: t.TempDir(), Store: f.store})
	engine := run.New(run.Config{Log: f.store.Log(), Views: f.store, Writer: f.store, Chat: model, Sched: sched.NewFIFO(nil),
		Profiles: profile.Builtin(), Files: files,
		Model: func(context.Context, string) (provider.Model, error) { return installed, nil }})
	t.Cleanup(engine.Close)
	service := chats.New(chats.Config{Store: f.store, Engine: engine, Config: cfg, Files: files,
		Models: func(context.Context) ([]provider.Model, error) { return []provider.Model{installed}, nil }})

	f.imports(f.export(talk("a", "A", 1700000000, "First question", "First answer", "Second question", "Second answer")),
		datajob.ImportResult{Imported: 1})
	if got := config.Get[chats.Settings](cfg, chats.ID); !reflect.DeepEqual(got, chats.DefaultSettings()) {
		t.Errorf("the import changed the chat settings: %+v", got)
	}
	if n := len(model.Requests()); n != 0 {
		t.Errorf("the import asked the model %d times", n)
	}

	chat := f.chats()[0].ID
	ref, err := service.Send(bg, chats.SendInput{RequestID: "r1", ChatID: chat, Text: "Third question"})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.After(5 * time.Second); ; {
		select {
		case e := <-f.events:
			if e.Type != "run.finished" || e.Stream != "run:"+ref.RunID {
				continue
			}
		case <-deadline:
			t.Fatal("the answer didn't come")
		}
		break
	}
	requests := model.Requests()
	if len(requests) != 1 || requests[0].Model != "local" {
		t.Fatalf("requests = %+v, want one to the installed model", requests)
	}
	var said []string
	for _, m := range requests[0].Messages {
		if m.Role != "system" {
			said = append(said, m.Role+": "+m.Parts[len(m.Parts)-1].Text)
		}
	}
	if want := []string{"user: First question", "assistant: First answer", "user: Second question", "assistant: Second answer",
		"user: Third question"}; !slices.Equal(said, want) {
		t.Errorf("prompt = %q, want %q", said, want)
	}
	if c, _, err := f.store.Chat(bg, chat); err != nil || c.Model != "local" || c.Title != "A" {
		t.Errorf("chat = %+v, %v", c, err)
	}
}

func TestThreeThousandConversationsInUnderAMinute(t *testing.T) {
	const conversations, messages = 3000, 20
	var file bytes.Buffer
	// The rows take most of the time, not the text: 27 s here (2026-12-26).
	text := "Some words of a message, fewer than most have."
	for i := range conversations {
		texts := make([]string, messages)
		for j := range texts {
			texts[j] = fmt.Sprintf("Message %d of %d. %s", j, i, text)
		}
		file.WriteString([]string{"[", ","}[min(i, 1)] + talk(fmt.Sprintf("c%d", i), fmt.Sprintf("Chat %d", i), 1600000000+1000*i, texts...))
	}
	file.WriteString("]")
	f := newFixture(t)
	path := writeFile(t, "conversations.json", file.Bytes())
	began := time.Now()
	f.imports(path, datajob.ImportResult{Imported: conversations})
	took := time.Since(began)
	t.Logf("%d conversations of %d messages, %d MB: %v", conversations, messages, file.Len()>>20, took)
	if took > time.Minute {
		t.Errorf("the import took %v", took)
	}
	if n := len(f.chats()); n != conversations {
		t.Errorf("%d chats", n)
	}
}
