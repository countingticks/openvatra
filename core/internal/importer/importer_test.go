package importer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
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
	"github.com/countingticks/openvatra/core/internal/rag"
	"github.com/countingticks/openvatra/core/internal/run"
	"github.com/countingticks/openvatra/core/internal/sched"
	"github.com/countingticks/openvatra/core/internal/store"
)

// indexed is an attachments.Index that records what it is asked to index.
type indexed struct{ docs []rag.Doc }

func (x *indexed) Ensure(doc rag.Doc)                            { x.docs = append(x.docs, doc) }
func (x *indexed) Remove([]string)                               {}
func (x *indexed) Copy(context.Context, map[string]string) error { return nil }

// fixture is a Service over a real store and real attachments.
type fixture struct {
	*Service
	t        *testing.T
	store    *store.Store
	attached *attachments.Service
	dir      string // of the attachments
	index    *indexed
	events   <-chan event.Event
	logged   *bytes.Buffer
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
	dir, index := t.TempDir(), &indexed{}
	attached := attachments.New(attachments.Config{Dir: dir, Store: st, Index: index})
	return &fixture{Service: New(Config{Store: st, Files: attached, Logger: slog.New(slog.NewTextHandler(logged, nil))}),
		t: t, store: st, attached: attached, dir: dir, index: index, events: events, logged: logged}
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

// finished waits for the run to end.
func (f *fixture) finished(runID string) {
	f.t.Helper()
	for deadline := time.After(5 * time.Second); ; {
		select {
		case e := <-f.events:
			if e.Type == "run.finished" && e.Stream == "run:"+runID {
				return
			}
		case <-deadline:
			f.t.Fatal("the answer didn't come")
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
	engine := run.New(run.Config{Log: f.store.Log(), Views: f.store, Writer: f.store, Chat: model, Sched: sched.NewFIFO(nil),
		Profiles: profile.Builtin(), Files: f.attached,
		Model: func(context.Context, string) (provider.Model, error) { return installed, nil }})
	t.Cleanup(engine.Close)
	service := chats.New(chats.Config{Store: f.store, Engine: engine, Config: cfg, Files: f.attached,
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
	f.finished(ref.RunID)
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

func TestAnImportOfHundredsOfConversations(t *testing.T) {
	const conversations = 300
	file := []string{}
	for i := range conversations {
		file = append(file, talk(fmt.Sprintf("c%d", i), fmt.Sprintf("Chat %d", i), 1600000000+1000*i, "Question", "Answer"))
	}
	f := newFixture(t)
	f.imports(f.export(file...), datajob.ImportResult{Imported: conversations})
	if n := len(f.chats()); n != conversations {
		t.Errorf("%d chats", n)
	}
}

// attachment is one of a Claude message's attachments[].
type attachment struct {
	Name    string `json:"file_name"`
	Content string `json:"extracted_content"`
}

// withFiles is the JSON of a Claude conversation: one question with attachments, and its answer.
func withFiles(id, question string, attached ...attachment) string {
	raw, err := json.Marshal(map[string]any{"uuid": id, "name": "Files " + id, "chat_messages": []any{
		map[string]any{"sender": "human", "created_at": "2023-11-14T22:13:21Z", "text": question, "attachments": attached},
		map[string]any{"sender": "assistant", "created_at": "2023-11-14T22:13:22Z", "text": "Read."},
	}})
	if err != nil {
		panic(err)
	}
	return string(raw)
}

// question is the first message of a chat: its text and its files.
func (f *fixture) question(chatID string) (string, []event.Attachment) {
	f.t.Helper()
	msgs, _, _, err := f.store.Transcript(bg, chatID)
	if err != nil {
		f.t.Fatal(err)
	}
	var parts []event.MessagePart
	if err := json.Unmarshal(msgs[0].Parts, &parts); err != nil {
		f.t.Fatal(err)
	}
	text := ""
	for _, p := range parts {
		if p.Kind == "text" {
			text = p.Text
		}
	}
	return text, event.AttachmentsOf(parts)
}

// onDisk is every file of the attachments, slash-separated.
func (f *fixture) onDisk() []string {
	f.t.Helper()
	var files []string
	err := filepath.WalkDir(f.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(f.dir, p)
		files = append(files, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return files
}

func names(as []event.Attachment) []string {
	var out []string
	for _, a := range as {
		out = append(out, a.Name)
	}
	return out
}

func TestAttachedTextsBecomeFilesOfTheChat(t *testing.T) {
	f := newFixture(t)
	long := strings.Repeat("word ", 20_000) // long enough to be indexed when a user attaches it
	f.imports(f.export(withFiles("a", "Compare them", attachment{"plan.md", "# Plan"}, attachment{"report.pdf", "The report"},
		attachment{"sheet.xlsx", "Cells"}, attachment{"", "Pasted words"}, attachment{"long.txt", long})),
		datajob.ImportResult{Imported: 1})

	chat := f.chats()[0].ID
	text, files := f.question(chat)
	if text != "Compare them" {
		t.Errorf("text = %q", text)
	}
	if want := []string{"plan.md", "report.pdf", "sheet.xlsx.txt", "file.txt", "long.txt"}; !slices.Equal(names(files), want) {
		t.Fatalf("files = %q, want %q", names(files), want)
	}
	if files[1].Mime != "application/pdf" || files[0].Mime != "text/plain; charset=utf-8" {
		t.Errorf("mimes = %q, %q", files[0].Mime, files[1].Mime)
	}
	var onDisk []string
	for i, content := range []string{"# Plan", "The report", "Cells", "Pasted words", long} {
		a := files[i]
		if got, err := f.attached.Text(bg, a.ID); err != nil || got != content {
			t.Errorf("%s: %d characters, %v", a.Name, len(got), err)
		}
		if row, err := f.store.Attachment(bg, a.ID); err != nil || row.ChatID != chat || row.ClaimedAt == 0 {
			t.Errorf("%s: row %+v, %v", a.Name, row, err)
		}
		if src, err := f.attached.Source(bg, a.ID); err != nil || src.Path != "" || src.State == "ok" {
			t.Errorf("%s: source %+v, %v; want none", a.Name, src, err)
		}
		onDisk = append(onDisk, chat+"/"+a.ID, chat+"/"+a.ID+".txt")
	}
	slices.Sort(onDisk)
	if got := f.onDisk(); !slices.Equal(got, onDisk) {
		t.Errorf("on disk = %q, want %q", got, onDisk)
	}
	if len(f.index.docs) != 0 {
		t.Errorf("the import asked to index %d files", len(f.index.docs))
	}
	if got := f.told(); !slices.Equal(got, []int{1}) {
		t.Errorf("chats.imported said %v, want 1 once", got)
	}
}

func TestAFileThatCannotBeStoredIsNamed(t *testing.T) {
	f := newFixture(t)
	f.imports(f.export(withFiles("a", "Read these",
		attachment{"empty.txt", " \n"}, attachment{"large.txt", strings.Repeat("x", attachments.MaxSize+1)},
		attachment{"wordy.md", strings.Repeat("x", attachments.MaxTextRunes+1)}, attachment{"binary.txt", "a\x00b"},
		attachment{"good.txt", "Kept"})), datajob.ImportResult{Imported: 1})

	text, files := f.question(f.chats()[0].ID)
	if want := "Read these\n\n_Not imported: empty.txt, large.txt, wordy.md, binary.txt_"; text != want {
		t.Errorf("text = %q, want %q", text, want)
	}
	if !slices.Equal(names(files), []string{"good.txt"}) || len(f.onDisk()) != 2 {
		t.Errorf("files = %q, on disk %q", names(files), f.onDisk())
	}
}

func TestAMessageTakesAsManyFilesAsASend(t *testing.T) {
	f := newFixture(t)
	var attached []attachment
	for i := range run.MaxAttachments + 2 {
		attached = append(attached, attachment{fmt.Sprintf("%d.txt", i+1), "Text"})
	}
	f.imports(f.export(withFiles("a", "All of them", attached...)), datajob.ImportResult{Imported: 1})

	text, files := f.question(f.chats()[0].ID)
	if want := "All of them\n\n_Not imported: 11.txt, 12.txt_"; text != want {
		t.Errorf("text = %q, want %q", text, want)
	}
	if len(files) != run.MaxAttachments || files[9].Name != "10.txt" || len(f.onDisk()) != 2*run.MaxAttachments {
		t.Errorf("files = %q, %d on disk", names(files), len(f.onDisk()))
	}
}

// cancelling is Files that calls cancel after its put-th Put; keep leaves the files, as a core that stopped would.
type cancelling struct {
	Files
	put    int
	cancel context.CancelFunc
	keep   bool
	ids    []string
}

func (c *cancelling) Put(ctx context.Context, u attachments.Upload) (event.Attachment, error) {
	a, err := c.Files.Put(ctx, u)
	if err == nil {
		c.ids = append(c.ids, a.ID)
		if len(c.ids) == c.put {
			c.cancel()
		}
	}
	return a, err
}

func (c *cancelling) Delete(ctx context.Context, id string) error {
	if c.keep {
		return nil
	}
	return c.Files.Delete(ctx, id)
}

func TestACancelInAConversationLeavesNothingOfIt(t *testing.T) {
	for name, put := range map[string]int{"between its files": 3, "before its transaction": 4} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			path := f.export(withFiles("a", "A", attachment{"1.txt", "One"}, attachment{"2.txt", "Two"}),
				withFiles("b", "B", attachment{"3.txt", "Three"}, attachment{"4.txt", "Four"}))
			ctx, cancel := context.WithCancel(bg)
			defer cancel()
			files := &cancelling{Files: f.attached, put: put, cancel: cancel}
			got, err := New(Config{Store: f.store, Files: files}).Import(ctx, path, noReport)
			if !errors.Is(err, context.Canceled) || got != (datajob.ImportResult{Imported: 1}) {
				t.Fatalf("Import = %+v, %v; want 1 imported and the cancel", got, err)
			}
			if !slices.Equal(f.titles(), []string{"Files a"}) || len(f.onDisk()) != 4 {
				t.Errorf("chats %v, on disk %q; want the first chat with its files", f.titles(), f.onDisk())
			}
			for _, id := range files.ids[2:] {
				if _, err := f.attached.Get(bg, id); !errors.Is(err, attachments.ErrNotFound) {
					t.Errorf("a file of the cancelled chat: %v", err)
				}
			}
			f.imports(path, datajob.ImportResult{Imported: 1, Existing: 1})
		})
	}
}

func TestTheCleanupRemovesTheFilesOfAChatThatWasNeverWritten(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	files := &cancelling{Files: f.attached, put: 1, cancel: cancel, keep: true}
	_, err := New(Config{Store: f.store, Files: files}).Import(ctx, f.export(withFiles("a", "A", attachment{"1.txt", "One"})), noReport)
	if !errors.Is(err, context.Canceled) || len(f.onDisk()) != 2 {
		t.Fatalf("Import: %v, on disk %q; want the files left", err, f.onDisk())
	}

	later := attachments.New(attachments.Config{Dir: f.dir, Store: f.store,
		Now: func() time.Time { return time.Now().Add(25 * time.Hour) }})
	if err := later.CleanPending(bg); err != nil {
		t.Fatal(err)
	}
	if got := f.onDisk(); len(got) != 0 {
		t.Errorf("on disk = %q", got)
	}
}

func TestAQuestionInAnImportedChatUsesItsFile(t *testing.T) {
	f := newFixture(t)
	cfg := config.New(f.store, slog.New(slog.DiscardHandler))
	config.Register[chats.Settings, struct{}](cfg, chats.ID, chats.DefaultSettings(), nil)
	model := providertest.NewScripted(providertest.Turn{Text: []string{"It is blue."}})
	installed := provider.Model{ID: "local", Kind: provider.ModelChat, Context: 8192}
	engine := run.New(run.Config{Log: f.store.Log(), Views: f.store, Writer: f.store, Chat: model, Sched: sched.NewFIFO(nil),
		Profiles: profile.Builtin(), Files: f.attached,
		Model: func(context.Context, string) (provider.Model, error) { return installed, nil }})
	t.Cleanup(engine.Close)
	service := chats.New(chats.Config{Store: f.store, Engine: engine, Config: cfg, Files: f.attached,
		Models: func(context.Context) ([]provider.Model, error) { return []provider.Model{installed}, nil }})
	f.imports(f.export(withFiles("a", "Remember this", attachment{"car.txt", "The car is blue."})), datajob.ImportResult{Imported: 1})
	f.told()

	ref, err := service.Send(bg, chats.SendInput{RequestID: "r1", ChatID: f.chats()[0].ID, Text: "What colour is the car?"})
	if err != nil {
		t.Fatal(err)
	}
	f.finished(ref.RunID)
	var prompt strings.Builder
	for _, m := range model.Requests()[0].Messages {
		for _, p := range m.Parts {
			prompt.WriteString(p.Text)
		}
	}
	if !strings.Contains(prompt.String(), "The car is blue.") {
		t.Errorf("prompt = %q, want the file's text", prompt.String())
	}
}
