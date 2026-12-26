package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/attachments"
	"github.com/countingticks/openvatra/core/internal/budget"
	"github.com/countingticks/openvatra/core/internal/chats"
	"github.com/countingticks/openvatra/core/internal/config"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/profile"
	"github.com/countingticks/openvatra/core/internal/provider"
	"github.com/countingticks/openvatra/core/internal/provider/providertest"
	"github.com/countingticks/openvatra/core/internal/run"
	"github.com/countingticks/openvatra/core/internal/sched"
	"github.com/countingticks/openvatra/core/internal/store"
)

type runsFixture struct {
	t      *testing.T
	store  *store.Store
	model  *providertest.Scripted
	engine *run.Engine
	deps   Deps
	h      http.Handler
	events <-chan event.Event
}

var chatModels = []provider.Model{{ID: "m1", Kind: provider.ModelChat, Context: 8192}}

// noTitles is the built-in profiles with chat titles off, so a scripted turn is never spent on a title.
func noTitles() *profile.Registry {
	chat, _ := profile.Builtin().Get("chat")
	chat.Title = false
	return profile.Builtin().With(chat)
}

// newRunsFixture is the full handler over a real store, engine and chats service, the model answering with turns.
// list is the installed model list.
func newRunsFixture(t *testing.T, list []provider.Model, turns ...providertest.Turn) *runsFixture {
	t.Helper()
	model := providertest.NewScripted(turns...)
	f := newRunsFixtureWith(t, list, model)
	f.model = model
	return f
}

// newRunsFixtureWith is newRunsFixture with its own chat model.
func newRunsFixtureWith(t *testing.T, list []provider.Model, model provider.Chat) *runsFixture {
	t.Helper()
	bus := event.NewBus(4096)
	st, err := store.Open(t.TempDir(), bus)
	if err != nil {
		t.Fatal(err)
	}
	_, events, cancel := bus.Subscribe(event.Filter{})
	cfg := config.New(st, slog.New(slog.DiscardHandler))
	config.Register[chats.Settings, struct{}](cfg, chats.ID, chats.DefaultSettings(), nil)
	files := attachments.New(attachments.Config{Dir: t.TempDir(), Store: st})
	eng := run.New(run.Config{
		Log: st.Log(), Views: st, Writer: st, Chat: model, Sched: sched.NewFIFO(nil), Profiles: noTitles(), Files: files,
		Model: func(_ context.Context, id string) (provider.Model, error) {
			return provider.Model{ID: id, Kind: provider.ModelChat, Context: 8192}, nil
		},
	})
	t.Cleanup(func() {
		eng.Close()
		cancel()
		st.Close()
	})
	svc := chats.New(chats.Config{Store: st, Engine: eng, Config: cfg,
		Models: func(context.Context) ([]provider.Model, error) { return list, nil }})
	deps := Deps{Chats: svc, Runs: eng, Attachments: files, Log: st.Log()}
	return &runsFixture{t: t, store: st, engine: eng, deps: deps, h: testHandler(t, deps), events: events}
}

func (f *runsFixture) call(method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	return callHandler(f.h, method, path, body)
}

func callHandler(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "127.0.0.1:53121"
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// start posts a send and decodes its 202.
func (f *runsFixture) start(body string) RunRef {
	f.t.Helper()
	rec := f.call(http.MethodPost, "/api/runs", body)
	if rec.Code != http.StatusAccepted {
		f.t.Fatalf("POST /api/runs = %d %s", rec.Code, rec.Body)
	}
	var ref RunRef
	if err := json.Unmarshal(rec.Body.Bytes(), &ref); err != nil {
		f.t.Fatal(err)
	}
	return ref
}

func (f *runsFixture) get(path string, out any) {
	f.t.Helper()
	rec := f.call(http.MethodGet, path, "")
	if rec.Code != http.StatusOK {
		f.t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
		f.t.Fatal(err)
	}
}

// waitFor reads published events until one of type typ on runID's stream arrives, for at most 5 s.
func (f *runsFixture) waitFor(typ, runID string) event.Event {
	f.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case e := <-f.events:
			if e.Type == typ && e.Stream == "run:"+runID {
				return e
			}
		case <-deadline:
			f.t.Fatalf("no %s for run %s within 5 s", typ, runID)
		}
	}
}

// answering waits until the model has been asked.
func (f *runsFixture) answering() {
	f.t.Helper()
	select {
	case <-f.model.Started():
	case <-time.After(5 * time.Second):
		f.t.Fatal("the model was not asked")
	}
}

func wantErrorCode(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status || errorBody(t, rec)["error"] != code {
		t.Errorf("got %d %s, want %d %s", rec.Code, rec.Body, status, code)
	}
}

var hiTurn = providertest.Turn{Text: []string{"h", "i"}, Usage: provider.Usage{PromptTokens: 5, AnswerTokens: 1, Exact: true}}

func TestStartRunAnswers202WithRunChatAndSeq(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn)
	ref := f.start(`{"requestId":"r1","text":"hello"}`)
	if ref.RunID == "" || ref.ChatID == "" || ref.Seq == 0 {
		t.Fatalf("ref = %+v, want a run, a chat and a seq", ref)
	}
	var body ChatBody
	f.get("/api/chats/"+ref.ChatID, &body)
	if body.Chat.Model != "m1" {
		t.Errorf("chat model = %q, want m1", body.Chat.Model)
	}
}

func TestStartRunTwiceWithOneRequestIDAnswersTheSameRun(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn, hiTurn)
	first := f.start(`{"requestId":"r1","text":"hello"}`)
	second := f.start(`{"requestId":"r1","text":"hello"}`)
	if first.RunID != second.RunID || first.ChatID != second.ChatID {
		t.Errorf("second = %+v, want %+v", second, first)
	}
}

func TestStartRunWithAQuoteListsItOnTheInput(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn)
	ref := f.start(`{"requestId":"r1","text":"why?","quotes":[{"text":"one"},{"text":"two"}]}`)
	f.waitFor("run.finished", ref.RunID)
	var tr Transcript
	f.get("/api/chats/"+ref.ChatID+"/messages", &tr)
	for _, it := range tr.Items {
		if it.Kind == "input" {
			if it.Text != "why?" || !slices.Equal(it.Quotes, []event.Quote{{Text: "one"}, {Text: "two"}}) {
				t.Errorf("input = %+v, want text why? and quotes one, two", it)
			}
			return
		}
	}
	t.Fatal("no input in the transcript")
}

func TestTranscriptListsAnInputsAttachmentsAndNoneOnAnswers(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn)
	ref := f.start(`{"requestId":"r1","text":"hello"}`)
	f.waitFor("run.finished", ref.RunID)
	file := event.Attachment{ID: "a1", Kind: "text", Name: "notes.md", Size: 10, Mime: "text/markdown", Tokens: 4}
	if _, err := f.store.Log().Append(context.Background(), "run:"+ref.RunID,
		event.InputReceived{ChatID: ref.ChatID, Text: "see file", Attachments: []event.Attachment{file}, RequestID: "r2"}); err != nil {
		t.Fatal(err)
	}

	var tr Transcript
	f.get("/api/chats/"+ref.ChatID+"/messages", &tr)
	var inputs, answers int
	for _, it := range tr.Items {
		switch it.Kind {
		case "input":
			inputs++
			if it.Text == "see file" && !slices.Equal(it.Attachments, []event.Attachment{file}) {
				t.Errorf("attachments = %+v, want %+v", it.Attachments, file)
			}
			if it.Text == "hello" && it.Attachments != nil {
				t.Errorf("first input attachments = %+v, want none", it.Attachments)
			}
		case "answer":
			answers++
			if it.Attachments != nil {
				t.Errorf("answer attachments = %+v, want none", it.Attachments)
			}
		}
	}
	if inputs != 2 || answers != 1 {
		t.Errorf("items = %+v, want two inputs and an answer", tr.Items)
	}
}

func TestTranscriptMovesAnAnswersSearchPartToSearch(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn)
	ref := f.start(`{"requestId":"r1","text":"hello"}`)
	f.waitFor("run.finished", ref.RunID)
	ws := event.WebSearch{Queries: []string{"q"}, Sources: []event.SearchSource{{N: 1, Title: "T", URL: "https://t.example/", Snippet: "s", Fetched: true}}}
	if _, err := f.store.Log().Append(context.Background(), "run:"+ref.RunID,
		event.InputReceived{ChatID: ref.ChatID, Text: "search it", RequestID: "r2"},
		event.MessageCompleted{ChatID: ref.ChatID, Model: "m1", Parts: []event.MessagePart{
			{Kind: "search", Search: &ws}, {Kind: "text", Text: "found [1]"}}}); err != nil {
		t.Fatal(err)
	}

	var tr Transcript
	f.get("/api/chats/"+ref.ChatID+"/messages", &tr)
	var answers []TranscriptItem
	for _, it := range tr.Items {
		if it.Kind == "answer" {
			answers = append(answers, it)
		}
	}
	if len(answers) != 2 {
		t.Fatalf("answers = %+v", answers)
	}
	if answers[0].Search != nil {
		t.Errorf("an answer without a search part has search %+v", answers[0].Search)
	}
	got := answers[1]
	if got.Search == nil || !slices.Equal(got.Search.Queries, ws.Queries) || !slices.Equal(got.Search.Sources, ws.Sources) {
		t.Errorf("search = %+v, want %+v", got.Search, ws)
	}
	if want := []event.MessagePart{{Kind: "text", Text: "found [1]"}}; !slices.Equal(got.Parts, want) {
		t.Errorf("parts = %+v, want %+v", got.Parts, want)
	}
}

func TestTranscriptListsAnAnswersLinks(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn)
	ref := f.start(`{"requestId":"r1","text":"hello"}`)
	answered := f.waitFor("message.completed", ref.RunID)
	f.waitFor("run.finished", ref.RunID)
	link := event.AnswerLink{From: 0, To: 2, AttachmentID: "a1", Page: 3, At: 5, Len: 7, Text: "a passage"}
	toSource := event.AnswerLink{From: 0, To: 2, Source: 3, Text: "a passage"}

	for _, c := range []struct {
		name  string
		event []event.AnswerLink // nil = none is written
		want  []event.AnswerLink // nil = the field is not there
	}{
		{"before the event", nil, nil},
		{"with a match", []event.AnswerLink{link}, []event.AnswerLink{link}},
		{"with a web source", []event.AnswerLink{toSource}, []event.AnswerLink{toSource}},
		{"without a match", []event.AnswerLink{}, nil},
	} {
		if c.event != nil {
			if _, err := f.store.Log().Append(context.Background(), "run:"+ref.RunID,
				event.AnswerLinked{ChatID: ref.ChatID, Seq: answered.Seq, Links: c.event}); err != nil {
				t.Fatal(err)
			}
		}
		var tr struct{ Items []map[string]json.RawMessage }
		f.get("/api/chats/"+ref.ChatID+"/messages", &tr)
		if len(tr.Items) != 2 {
			t.Fatalf("%s: %d items, want 2", c.name, len(tr.Items))
		}
		if _, ok := tr.Items[0]["links"]; ok {
			t.Errorf("%s: the question has links", c.name)
		}
		raw, ok := tr.Items[1]["links"]
		if ok != (c.want != nil) {
			t.Fatalf("%s: the answer's links = %s, want %+v", c.name, raw, c.want)
		}
		if ok {
			var got []event.AnswerLink
			if err := json.Unmarshal(raw, &got); err != nil || !slices.Equal(got, c.want) {
				t.Errorf("%s: links = %s, %v; want %+v", c.name, raw, err, c.want)
			}
			if want := `[{"from":0,"to":2,"source":3,"text":"a passage"}]`; c.want[0].Source != 0 && string(raw) != want {
				t.Errorf("%s: links = %s, want %s", c.name, raw, want)
			}
		}
	}
}

func TestStartRunWithABlankTextAndAReplyListsTheQuoteWithItsReply(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn)
	rec := f.call(http.MethodPost, "/api/runs", `{"requestId":"r1","text":"","quotes":[{"text":"one","reply":"why?"}]}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("start = %d %s", rec.Code, rec.Body)
	}
	var ref RunRef
	if err := json.Unmarshal(rec.Body.Bytes(), &ref); err != nil {
		t.Fatal(err)
	}
	f.waitFor("run.finished", ref.RunID)
	var tr Transcript
	f.get("/api/chats/"+ref.ChatID+"/messages", &tr)
	for _, it := range tr.Items {
		if it.Kind == "input" {
			if it.Text != "" || !slices.Equal(it.Quotes, []event.Quote{{Text: "one", Reply: "why?"}}) {
				t.Errorf("input = %+v, want no text and the quote one with its reply", it)
			}
			return
		}
	}
	t.Fatal("no input in the transcript")
}

func TestStartRunAccepts7Quotes(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn)
	ref := f.start(`{"requestId":"r1","text":"hi","quotes":[{"text":"1"},{"text":"2"},{"text":"3"},{"text":"4"},{"text":"5"},{"text":"6"},{"text":"7"}]}`)
	f.waitFor("run.finished", ref.RunID)
}

func TestStartRunErrors(t *testing.T) {
	f := newRunsFixture(t, chatModels)
	wantErrorCode(t, f.call(http.MethodPost, "/api/runs", `{"requestId":"r1","text":"  "}`), 400, "bad_request")
	wantErrorCode(t, f.call(http.MethodPost, "/api/runs", `{"requestId":"r1","chatId":"nope","text":"hi"}`), 404,
		"chat_not_found")
	wantErrorCode(t, f.call(http.MethodPost, "/api/runs", `{"requestId":"r1","model":"nope","text":"hi"}`), 404,
		"model_not_found")
	for name, body := range map[string]string{
		"a quote of only spaces":           `{"requestId":"r1","text":"hi","quotes":[{"text":"   "}]}`,
		"a quote too long":                 `{"requestId":"r1","text":"hi","quotes":[{"text":"` + strings.Repeat("a", 4001) + `"}]}`,
		"a quote without text":             `{"requestId":"r1","quotes":[{"text":"q"}]}`,
		"a blank text, an unreplied quote": `{"requestId":"r1","text":"","quotes":[{"text":"q"}]}`,
		"a reply too long":                 `{"requestId":"r1","text":"hi","quotes":[{"text":"q","reply":"` + strings.Repeat("a", 4001) + `"}]}`,
	} {
		t.Run(name, func(t *testing.T) { wantErrorCode(t, f.call(http.MethodPost, "/api/runs", body), 400, "bad_request") })
	}
	// The route's enum check answers before the handler, with its own code.
	t.Run("a search that is not always", func(t *testing.T) {
		rec := f.call(http.MethodPost, "/api/runs", `{"requestId":"r1","text":"hi","search":"never"}`)
		wantErrorCode(t, rec, 400, "invalid_request")
	})

	g := newRunsFixture(t, []provider.Model{{ID: "e1", Kind: provider.ModelEmbedding}})
	wantErrorCode(t, g.call(http.MethodPost, "/api/runs", `{"requestId":"r1","text":"hi"}`), 409, "no_chat_model")
}

func TestStartRunStoresTheSearchItAsksFor(t *testing.T) {
	f := newRunsFixture(t, chatModels, providertest.Turn{Text: []string{"ok"}})
	ref := f.start(`{"requestId":"r1","text":"hello","search":"always"}`)
	var got event.InputReceived
	if err := json.Unmarshal(f.waitFor("input.received", ref.RunID).Data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Search != "always" {
		t.Errorf("input.received = %+v, want search always", got)
	}
	f.waitFor("run.finished", ref.RunID)
}

func TestListChatsShowsTheActiveRunWhileItAnswers(t *testing.T) {
	f := newRunsFixture(t, chatModels, providertest.Turn{Text: []string{"so far"}, Hang: true})
	ref := f.start(`{"requestId":"r1","text":"hello"}`)
	f.answering()

	var list ChatList
	f.get("/api/chats", &list)
	if len(list.Chats) != 1 || list.Chats[0].ID != ref.ChatID || list.Chats[0].ActiveRun == nil ||
		*list.Chats[0].ActiveRun != (ActiveRun{ID: ref.RunID, State: "running"}) {
		t.Fatalf("while answering: %+v, want chat %s with run %s running", list.Chats, ref.ChatID, ref.RunID)
	}
	if list.Seq == 0 {
		t.Error("seq = 0")
	}

	if rec := f.call(http.MethodPost, "/api/runs/"+ref.RunID+"/stop", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("stop = %d %s", rec.Code, rec.Body)
	}
	var after ChatList // a fresh value: decoding into list would keep its old activeRun
	f.get("/api/chats", &after)
	if len(after.Chats) != 1 || after.Chats[0].ActiveRun != nil {
		t.Errorf("after: %+v, want the chat without an active run", after.Chats)
	}
}

func TestTranscriptIsInputThenAnswerWithStatsAndTheRun(t *testing.T) {
	// The exact prompt size is above the system prompt's estimate, so the parts add up to used.
	f := newRunsFixture(t, chatModels, providertest.Turn{Text: []string{"h", "i"}, Usage: provider.Usage{PromptTokens: 200, AnswerTokens: 1, Exact: true}})
	ref := f.start(`{"requestId":"r1","text":"hello"}`)
	f.waitFor("run.finished", ref.RunID)

	var tr Transcript
	f.get("/api/chats/"+ref.ChatID+"/messages", &tr)
	if len(tr.Items) != 2 {
		t.Fatalf("items = %+v, want input and answer", tr.Items)
	}
	in, ans := tr.Items[0], tr.Items[1]
	if in.Kind != "input" || in.Text != "hello" || in.RunID != ref.RunID {
		t.Errorf("first item = %+v, want the input", in)
	}
	if ans.Kind != "answer" || len(ans.Parts) != 1 || ans.Parts[0] != (event.MessagePart{Kind: "text", Text: "hi"}) ||
		ans.Stats == nil || ans.Stats.AnswerTokens != 1 || !ans.Stats.Exact || ans.Partial || ans.Failed {
		t.Errorf("second item = %+v (stats %+v), want the answer hi with exact stats", ans, ans.Stats)
	}
	if in.Time <= 0 || ans.Time <= 0 || in.Time > ans.Time {
		t.Errorf("times %d, %d: want both set and the input not after the answer", in.Time, ans.Time)
	}
	if in.Seq >= ans.Seq {
		t.Errorf("seqs %d, %d: want oldest first", in.Seq, ans.Seq)
	}
	if len(tr.Runs) != 1 || tr.Runs[0].ID != ref.RunID || tr.Runs[0].State != "done" || tr.ActiveRun != nil {
		t.Errorf("runs = %+v, active %+v; want one done run and none active", tr.Runs, tr.ActiveRun)
	}
	if tr.Context.Size != 8192 || tr.Context.Used <= 0 {
		t.Errorf("context = %+v, want size 8192 and some used", tr.Context)
	}
	if p := tr.Context.Parts; p.MessageCount <= 0 || p.System+p.Messages != tr.Context.Used {
		t.Errorf("parts = %+v, want messages counted and system + messages == used", p)
	}
}

func TestStopEndsStoppedAndResumeOfADoneRunIsNotInterrupted(t *testing.T) {
	f := newRunsFixture(t, chatModels, providertest.Turn{Text: []string{"so far"}, Hang: true}, hiTurn)
	hanging := f.start(`{"requestId":"r1","text":"hello"}`)
	f.answering()
	if rec := f.call(http.MethodPost, "/api/runs/"+hanging.RunID+"/stop", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("stop = %d %s", rec.Code, rec.Body)
	}
	var snap RunSnapshot
	f.get("/api/runs/"+hanging.RunID, &snap)
	if snap.State != "stopped" || snap.ChatID != hanging.ChatID || snap.Model != "m1" || snap.Profile != "chat" {
		t.Errorf("run = %+v, want stopped", snap)
	}

	done := f.start(`{"requestId":"r2","text":"again"}`)
	f.waitFor("run.finished", done.RunID)
	wantErrorCode(t, f.call(http.MethodPost, "/api/runs/"+done.RunID+"/resume", ""), 409, "run_not_interrupted")
	wantErrorCode(t, f.call(http.MethodPost, "/api/runs/nope/stop", ""), 404, "run_not_found")
	wantErrorCode(t, f.call(http.MethodGet, "/api/runs/nope", ""), 404, "run_not_found")
}

func TestPatchRenamesAndDeleteRemoves(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn)
	ref := f.start(`{"requestId":"r1","text":"hello"}`)
	f.waitFor("run.finished", ref.RunID)

	rec := f.call(http.MethodPatch, "/api/chats/"+ref.ChatID, `{"title":"Trip"}`)
	var body ChatBody
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Chat.Title != "Trip" {
		t.Fatalf("PATCH = %d %s, want the chat titled Trip", rec.Code, rec.Body)
	}
	wantErrorCode(t, f.call(http.MethodPatch, "/api/chats/"+ref.ChatID, `{"title":""}`), 400, "bad_request")

	if rec := f.call(http.MethodDelete, "/api/chats/"+ref.ChatID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE = %d %s", rec.Code, rec.Body)
	}
	wantErrorCode(t, f.call(http.MethodGet, "/api/chats/"+ref.ChatID, ""), 404, "chat_not_found")
}

func TestPatchArchivesAndUnarchivesAndTheListKeepsTheChat(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn)
	ref := f.start(`{"requestId":"r1","text":"hello"}`)
	f.waitFor("run.finished", ref.RunID)
	chat := "/api/chats/" + ref.ChatID

	noKeys := func(path string) {
		t.Helper()
		rec := f.call(http.MethodGet, path, "")
		if body := rec.Body.String(); rec.Code != http.StatusOK || !strings.Contains(body, ref.ChatID) ||
			strings.Contains(body, `"pinnedAt"`) || strings.Contains(body, `"archivedAt"`) {
			t.Errorf("GET %s = %d %s, want the chat with neither pinnedAt nor archivedAt", path, rec.Code, body)
		}
	}
	noKeys("/api/chats")

	rec := f.call(http.MethodPatch, chat, `{"archived":true}`)
	if body := rec.Body.String(); rec.Code != http.StatusOK || !strings.Contains(body, `"archivedAt"`) ||
		strings.Contains(body, `"pinnedAt"`) {
		t.Fatalf("PATCH archived = %d %s, want archivedAt and no pinnedAt", rec.Code, body)
	}
	for _, path := range []string{"/api/chats", "/api/chats?q=hello"} {
		var list ChatList
		f.get(path, &list)
		if len(list.Chats) != 1 || list.Chats[0].ID != ref.ChatID || list.Chats[0].ArchivedAt == 0 {
			t.Errorf("GET %s = %+v, want the chat with archivedAt", path, list.Chats)
		}
	}

	rec = f.call(http.MethodPatch, chat, `{"archived":false}`)
	if body := rec.Body.String(); rec.Code != http.StatusOK || strings.Contains(body, `"archivedAt"`) {
		t.Errorf("PATCH unarchived = %d %s, want no archivedAt", rec.Code, body)
	}
	wantErrorCode(t, f.call(http.MethodPatch, chat, `{"pinned":true,"archived":true}`), 400, "bad_request")
	noKeys("/api/chats")
}

func TestPatchMovesAChatToAProjectAndTheChatCarriesProjectID(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn)
	ref := f.start(`{"requestId":"r1","text":"hello"}`)
	f.waitFor("run.finished", ref.RunID)
	chat := "/api/chats/" + ref.ChatID
	project := store.NewID()
	if _, err := f.store.Log().Append(context.Background(), "project:"+project, event.ProjectCreated{Name: "Trip"}); err != nil {
		t.Fatal(err)
	}
	paths := []string{"/api/chats", "/api/chats?q=hello", chat}
	carries := func(want bool) {
		t.Helper()
		field := `"projectId":"` + project + `"`
		for _, path := range paths {
			rec := f.call(http.MethodGet, path, "")
			body := rec.Body.String()
			if rec.Code != http.StatusOK || !strings.Contains(body, ref.ChatID) ||
				strings.Contains(body, field) != want || (!want && strings.Contains(body, `"projectId"`)) {
				t.Errorf("GET %s = %d %s, want projectId present: %v", path, rec.Code, body, want)
			}
		}
	}
	carries(false)

	rec := f.call(http.MethodPatch, chat, `{"projectId":"`+project+`"}`)
	var body ChatBody
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Chat.ProjectID != project {
		t.Fatalf("PATCH projectId = %d %s, want the chat in the project", rec.Code, rec.Body)
	}
	carries(true)

	wantErrorCode(t, f.call(http.MethodPatch, chat, `{"projectId":"nope"}`), 404, "project_not_found")
	carries(true)

	rec = f.call(http.MethodPatch, chat, `{"projectId":""}`)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"projectId"`) {
		t.Errorf("PATCH projectId \"\" = %d %s, want no projectId", rec.Code, rec.Body)
	}
	carries(false)
}

func TestPostRunsStartsAChatInAProject(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn)
	project := store.NewID()
	if _, err := f.store.Log().Append(context.Background(), "project:"+project, event.ProjectCreated{Name: "Trip"}); err != nil {
		t.Fatal(err)
	}
	wantErrorCode(t, f.call(http.MethodPost, "/api/runs", `{"requestId":"r0","text":"hello","projectId":"nope"}`),
		404, "project_not_found")

	ref := f.start(`{"requestId":"r1","text":"hello","projectId":"` + project + `"}`)
	f.waitFor("run.finished", ref.RunID)

	var body ChatBody
	f.get("/api/chats/"+ref.ChatID, &body)
	if body.Chat.ProjectID != project {
		t.Errorf("chat = %+v, want it in the project", body.Chat)
	}
	wantErrorCode(t, f.call(http.MethodPost, "/api/runs",
		`{"requestId":"r2","chatId":"`+ref.ChatID+`","text":"more","projectId":"`+project+`"}`), 400, "bad_request")
}

func TestATemporaryChatOverTheAPI(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn, hiTurn)
	wantMessage := func(rec *httptest.ResponseRecorder, message string) {
		t.Helper()
		wantErrorCode(t, rec, 400, "bad_request")
		if got := errorBody(t, rec)["message"]; got != message {
			t.Errorf("message = %q, want %q", got, message)
		}
	}
	lists := func(chatID string, want bool) {
		t.Helper()
		for _, path := range []string{"/api/chats", "/api/chats?q=hello"} {
			rec := f.call(http.MethodGet, path, "")
			if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), chatID) != want {
				t.Errorf("GET %s = %d %s, want the chat in it: %v", path, rec.Code, rec.Body, want)
			}
		}
	}

	ref := f.start(`{"requestId":"r1","text":"hello","temporary":true}`)
	f.waitFor("run.finished", ref.RunID)
	chat := "/api/chats/" + ref.ChatID
	var body ChatBody
	f.get(chat, &body)
	if !body.Chat.Temporary {
		t.Errorf("chat = %+v, want it temporary", body.Chat)
	}
	lists(ref.ChatID, false)

	const onlyNew = "only a new chat outside a project can be temporary"
	wantMessage(f.call(http.MethodPost, "/api/runs", `{"requestId":"r2","chatId":"`+ref.ChatID+`","text":"hi","temporary":true}`), onlyNew)
	wantMessage(f.call(http.MethodPost, "/api/runs", `{"requestId":"r2","projectId":"p","text":"hi","temporary":true}`), onlyNew)
	for _, patch := range []string{`{"pinned":true}`, `{"archived":true}`, `{"projectId":"p"}`} {
		wantMessage(f.call(http.MethodPatch, chat, patch), "keep the chat first")
	}
	wantMessage(f.call(http.MethodPost, chat+"/branch", `{}`), "keep the chat first")
	wantMessage(f.call(http.MethodPatch, chat, `{"temporary":true}`), "temporary can only be false: it keeps the chat")

	rec := f.call(http.MethodPatch, chat, `{"temporary":false}`)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"temporary"`) {
		t.Errorf("PATCH temporary false = %d %s, want no temporary", rec.Code, rec.Body)
	}
	lists(ref.ChatID, true)

	second := f.start(`{"requestId":"r3","text":"hello again","temporary":true}`)
	f.waitFor("run.finished", second.RunID)
	if rec := f.call(http.MethodDelete, "/api/chats/temporary", ""); rec.Code != http.StatusNoContent {
		t.Errorf("DELETE /api/chats/temporary = %d %s, want 204", rec.Code, rec.Body)
	}
	wantErrorCode(t, f.call(http.MethodGet, "/api/chats/"+second.ChatID, ""), 404, "chat_not_found")
	lists(ref.ChatID, true)
}

func TestRunAndChatRoutesWithoutADatabaseAre503(t *testing.T) {
	h := testHandler(t, Deps{})
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/runs", `{"requestId":"r1","text":"hi"}`},
		{http.MethodGet, "/api/runs/x", ""},
		{http.MethodPost, "/api/runs/x/stop", ""},
		{http.MethodPost, "/api/runs/x/resume", ""},
		{http.MethodGet, "/api/chats", ""},
		{http.MethodGet, "/api/chats/x", ""},
		{http.MethodGet, "/api/chats/x/messages", ""},
		{http.MethodPatch, "/api/chats/x", `{"title":"t"}`},
		{http.MethodDelete, "/api/chats/x", ""},
		{http.MethodDelete, "/api/chats/temporary", ""},
		{http.MethodGet, "/api/chats/x/export", ""},
		{http.MethodPost, "/api/chats/x/branch", `{"seq":1}`},
	} {
		t.Run(c.method+" "+c.path, func(t *testing.T) {
			wantErrorCode(t, callHandler(h, c.method, c.path, c.body), 503, "chat_unavailable")
		})
	}
}

// inputs is the text of each input in the chat's transcript, in order.
func (f *runsFixture) inputs(chatID string) []string {
	f.t.Helper()
	var tr Transcript
	f.get("/api/chats/"+chatID+"/messages", &tr)
	var out []string
	for _, it := range tr.Items {
		if it.Kind == "input" {
			out = append(out, it.Text)
		}
	}
	return out
}

func TestStartRunWithReplaceLastSendsTheLastTurnAgain(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn, hiTurn, hiTurn)
	first := f.start(`{"requestId":"r1","text":"hello"}`)
	f.waitFor("run.finished", first.RunID)

	regen := f.start(`{"requestId":"r2","chatId":"` + first.ChatID + `","replace":"last"}`)
	if regen.RunID == first.RunID || regen.ChatID != first.ChatID {
		t.Fatalf("regenerate = %+v, want a new run of chat %s", regen, first.ChatID)
	}
	f.waitFor("run.finished", regen.RunID)
	if got := f.inputs(first.ChatID); len(got) != 1 || got[0] != "hello" {
		t.Errorf("inputs after regenerate = %v, want [hello]", got)
	}

	edit := f.start(`{"requestId":"r3","chatId":"` + first.ChatID + `","replace":"last","text":"hello again"}`)
	f.waitFor("run.finished", edit.RunID)
	if got := f.inputs(first.ChatID); len(got) != 1 || got[0] != "hello again" {
		t.Errorf("inputs after edit = %v, want [hello again]", got)
	}
}

func TestStartRunWithReplaceErrors(t *testing.T) {
	f := newRunsFixture(t, chatModels, providertest.Turn{Text: []string{"so far"}, Hang: true})
	ref := f.start(`{"requestId":"r1","text":"hello"}`)
	f.answering()
	wantErrorCode(t, f.call(http.MethodPost, "/api/runs", `{"requestId":"r2","chatId":"`+ref.ChatID+`","replace":"first"}`),
		400, "invalid_request")
	wantErrorCode(t, f.call(http.MethodPost, "/api/runs", `{"requestId":"r3","chatId":"`+ref.ChatID+`","replace":"last"}`),
		409, "chat_busy")
	wantErrorCode(t, f.call(http.MethodPost, "/api/runs", `{"requestId":"r4","replace":"last"}`), 400, "bad_request")
	wantErrorCode(t, f.call(http.MethodPost, "/api/runs",
		`{"requestId":"r5","chatId":"`+ref.ChatID+`","replace":"last","replaceFrom":"x","text":"t"}`), 400, "bad_request")
	wantErrorCode(t, f.call(http.MethodPost, "/api/runs",
		`{"requestId":"r6","chatId":"`+ref.ChatID+`","replaceFrom":"x"}`), 400, "bad_request")

	idle := newRunsFixture(t, chatModels, hiTurn)
	done := idle.start(`{"requestId":"r1","text":"hello"}`)
	idle.waitFor("run.finished", done.RunID)
	wantErrorCode(t, idle.call(http.MethodPost, "/api/runs",
		`{"requestId":"r2","chatId":"`+done.ChatID+`","replaceFrom":"missing","text":"t"}`), 404, "run_not_found")
}

func TestStartRunWithReplaceFromSendsTheEditedText(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn, hiTurn, hiTurn)
	first := f.start(`{"requestId":"r1","text":"hello"}`)
	f.waitFor("run.finished", first.RunID)
	second := f.start(`{"requestId":"r2","chatId":"` + first.ChatID + `","text":"again"}`)
	f.waitFor("run.finished", second.RunID)

	edit := f.start(`{"requestId":"r3","chatId":"` + first.ChatID + `","replaceFrom":"` + first.RunID + `","text":"edited"}`)
	if edit.RunID == first.RunID || edit.RunID == second.RunID {
		t.Fatalf("edit = %+v, want a new run", edit)
	}
	f.waitFor("run.finished", edit.RunID)
	if got := f.inputs(first.ChatID); len(got) != 1 || got[0] != "edited" {
		t.Errorf("inputs after edit = %v, want [edited]", got)
	}
}

func TestRewindChatAnswersTheFirstInputAndRetractsTheRest(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn, hiTurn, hiTurn)
	first := f.start(`{"requestId":"r1","text":"one"}`)
	f.waitFor("run.finished", first.RunID)
	second := f.start(`{"requestId":"r2","chatId":"` + first.ChatID + `","text":"two","quotes":[{"text":"one","reply":"why?"},{"text":"two"}]}`)
	f.waitFor("run.finished", second.RunID)
	third := f.start(`{"requestId":"r3","chatId":"` + first.ChatID + `","text":"three"}`)
	f.waitFor("run.finished", third.RunID)

	rec := f.call(http.MethodPost, "/api/chats/"+first.ChatID+"/rewind", `{"runId":"`+second.RunID+`"}`)
	var got Rewound
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("rewind = %d %s", rec.Code, rec.Body)
	}
	if got.Text != "two" || !slices.Equal(got.Quotes, []event.Quote{{Text: "one", Reply: "why?"}, {Text: "two"}}) || got.Seq <= 0 {
		t.Errorf("rewound = %+v, want text two, its quote and a seq", got)
	}
	if in := f.inputs(first.ChatID); len(in) != 1 || in[0] != "one" {
		t.Errorf("inputs after rewind = %v, want [one]", in)
	}
}

func TestRewindChatErrors(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn, providertest.Turn{Text: []string{"so far"}, Hang: true})
	first := f.start(`{"requestId":"r1","text":"one"}`)
	f.waitFor("run.finished", first.RunID)
	path := "/api/chats/" + first.ChatID + "/rewind"

	wantErrorCode(t, f.call(http.MethodPost, "/api/chats/missing/rewind", `{"runId":"`+first.RunID+`"}`), 404, "chat_not_found")
	wantErrorCode(t, f.call(http.MethodPost, path, `{"runId":""}`), 400, "bad_request")
	if rec := f.call(http.MethodPost, path, `{"runId":"`+first.RunID+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("rewind = %d %s", rec.Code, rec.Body)
	}
	wantErrorCode(t, f.call(http.MethodPost, path, `{"runId":"`+first.RunID+`"}`), 404, "run_not_found")

	f.start(`{"requestId":"r2","chatId":"` + first.ChatID + `","text":"two"}`)
	f.answering()
	wantErrorCode(t, f.call(http.MethodPost, path, `{"runId":"`+first.RunID+`"}`), 409, "chat_busy")
}

// say sends text to the chat (a new one when chatID is "") and waits for its run to finish.
func (f *runsFixture) say(chatID, text, requestID string) RunRef {
	f.t.Helper()
	body := `{"requestId":"` + requestID + `","text":"` + text + `"}`
	if chatID != "" {
		body = `{"requestId":"` + requestID + `","chatId":"` + chatID + `","text":"` + text + `"}`
	}
	ref := f.start(body)
	f.waitFor("run.finished", ref.RunID)
	return ref
}

func TestCompactChatSummarisesAllButTheLastTwoTurns(t *testing.T) {
	// Estimated answers: hiTurn's exact 5-token prompt is below the system prompt alone, so tokensBefore would be too.
	hi := providertest.Turn{Text: []string{"hi"}}
	f := newRunsFixture(t, chatModels, hi, hi, hi, hi, providertest.Turn{Text: []string{"SUMMARY"}})
	first := f.say("", "one", "r1")
	for i, text := range []string{"two", "three", "four"} {
		f.say(first.ChatID, text, fmt.Sprintf("r%d", i+2))
	}

	rec := f.call(http.MethodPost, "/api/chats/"+first.ChatID+"/compact", `{"focus":"dates"}`)
	var ref RunRef
	if rec.Code != http.StatusAccepted || json.Unmarshal(rec.Body.Bytes(), &ref) != nil {
		t.Fatalf("compact = %d %s", rec.Code, rec.Body)
	}
	if ref.RunID == "" || ref.ChatID != first.ChatID || ref.Seq == 0 {
		t.Fatalf("ref = %+v", ref)
	}
	var queued event.RunQueued
	if err := json.Unmarshal(f.waitFor("run.queued", ref.RunID).Data, &queued); err != nil || queued.Action != "compact" {
		t.Errorf("run.queued = %+v (%v), want action compact", queued, err)
	}
	f.waitFor("run.finished", ref.RunID)

	var tr Transcript
	f.get("/api/chats/"+first.ChatID+"/messages", &tr)
	var third int64
	inputs := 0
	var summary *TranscriptItem
	for i, it := range tr.Items {
		if it.Kind == "input" {
			if inputs++; inputs == 3 {
				third = it.Seq
			}
		}
		if it.Kind == "summary" {
			summary = &tr.Items[i]
		}
	}
	if summary == nil || summary.Text != "SUMMARY" || summary.TokensAfter <= 0 ||
		summary.TokensBefore <= summary.TokensAfter || summary.FirstKeptSeq != third {
		t.Fatalf("summary = %+v, want its savings and first kept seq %d", summary, third)
	}
	var compactRun *RunSnapshot
	for i, r := range tr.Runs {
		if r.ID == ref.RunID {
			compactRun = &tr.Runs[i]
		}
	}
	if compactRun == nil || compactRun.Action != "compact" {
		t.Errorf("runs = %+v, want the compact run with action compact", tr.Runs)
	}
	if summary.Focus != "dates" {
		t.Errorf("summary focus = %q, want dates", summary.Focus)
	}
	var request *TranscriptItem
	for i, it := range tr.Items {
		if it.Kind == "compact" {
			request = &tr.Items[i]
		}
	}
	if request == nil || request.Text != "dates" || request.CompactState != "done" || request.Error != nil ||
		request.RunID != ref.RunID || request.Seq >= summary.Seq {
		t.Errorf("compact item = %+v, want done with focus dates before the summary %d", request, summary.Seq)
	}
}

func TestCompactChatErrors(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn, hiTurn, hiTurn, providertest.Turn{Text: []string{"so far"}, Hang: true})
	first := f.say("", "one", "r1")
	path := "/api/chats/" + first.ChatID + "/compact"
	wantErrorCode(t, f.call(http.MethodPost, path, ""), 409, "nothing_to_compact")
	wantErrorCode(t, f.call(http.MethodPost, "/api/chats/missing/compact", ""), 404, "chat_not_found")
	wantErrorCode(t, f.call(http.MethodPost, path, `{"focus":"`+strings.Repeat("x", 1001)+`"}`), 400, "bad_request")
	f.say(first.ChatID, "two", "r2")
	f.say(first.ChatID, "three", "r3")
	answering := f.start(`{"requestId":"r4","chatId":"` + first.ChatID + `","text":"four"}`)
	for range 4 { // Started has one value per call: the three answered turns', then the one being answered
		f.answering()
	}
	rec := f.call(http.MethodPost, path, "")
	var ref RunRef
	if rec.Code != http.StatusAccepted || json.Unmarshal(rec.Body.Bytes(), &ref) != nil || ref.RunID != answering.RunID {
		t.Fatalf("compact while answering = %d %s, want 202 with run %s", rec.Code, rec.Body, answering.RunID)
	}
	wantErrorCode(t, f.call(http.MethodPost, path, ""), 409, "compact_pending")
}

// branchable is a chat with two answered turns and the seqs of its first input and first answer.
func (f *runsFixture) branchable() (chatID string, input, answer int64) {
	f.t.Helper()
	first := f.say("", "one", "r1")
	f.say(first.ChatID, "two", "r2")
	var tr Transcript
	f.get("/api/chats/"+first.ChatID+"/messages", &tr)
	return first.ChatID, tr.Items[0].Seq, tr.Items[1].Seq
}

var twoAnswers = []providertest.Turn{{Text: []string{"first answer"}}, {Text: []string{"second answer"}}}

func TestBranchChatCopiesTheChatUpToTheAnswer(t *testing.T) {
	f := newRunsFixture(t, chatModels, twoAnswers...)
	src, _, answer := f.branchable()
	var source ChatBody
	f.get("/api/chats/"+src, &source)

	rec := f.call(http.MethodPost, "/api/chats/"+src+"/branch", fmt.Sprintf(`{"seq":%d}`, answer))
	var out Branched
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.ChatID == "" ||
		out.Seq == 0 {
		t.Fatalf("branch = %d %s, want 201 {chatId, seq}", rec.Code, rec.Body)
	}

	var tr Transcript
	f.get("/api/chats/"+out.ChatID+"/messages", &tr)
	if len(tr.Items) != 2 || tr.Items[0].Kind != "input" || tr.Items[0].Text != "one" ||
		tr.Items[1].Kind != "answer" || len(tr.Items[1].Parts) == 0 || tr.Items[1].Parts[0].Text != "first answer" {
		t.Fatalf("items = %+v, want one input and its answer", tr.Items)
	}
	var body ChatBody
	f.get("/api/chats/"+out.ChatID, &body)
	from := body.Chat.BranchedFrom
	if from == nil || from.ChatID != src || from.Title == nil || *from.Title != source.Chat.Title ||
		body.Chat.TitleSource != "user" {
		t.Errorf("chat = %+v, branchedFrom %+v; want the source %s titled %q", body.Chat, from, src, source.Chat.Title)
	}
}

func TestBranchChatWithAnEmptyBodyStartsAtTheNewestAnswer(t *testing.T) {
	f := newRunsFixture(t, chatModels, twoAnswers...)
	src, _, _ := f.branchable()

	rec := f.call(http.MethodPost, "/api/chats/"+src+"/branch", `{}`)
	var out Branched
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.ChatID == "" {
		t.Fatalf("branch = %d %s, want 201 {chatId, seq}", rec.Code, rec.Body)
	}

	var tr Transcript
	f.get("/api/chats/"+out.ChatID+"/messages", &tr)
	if len(tr.Items) != 4 || tr.Items[3].Kind != "answer" || len(tr.Items[3].Parts) == 0 ||
		tr.Items[3].Parts[0].Text != "second answer" {
		t.Fatalf("items = %+v, want both turns ending with the second answer", tr.Items)
	}
}

func TestBranchedFromIsOnlyOnABranchAndItsTitleIsNullOnceTheSourceIsDeleted(t *testing.T) {
	f := newRunsFixture(t, chatModels, twoAnswers...)
	src, _, answer := f.branchable()
	rec := f.call(http.MethodPost, "/api/chats/"+src+"/branch", fmt.Sprintf(`{"seq":%d}`, answer))
	var out Branched
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("branch = %d %s", rec.Code, rec.Body)
	}

	var source struct{ Chat map[string]any }
	f.get("/api/chats/"+src, &source)
	if _, ok := source.Chat["branchedFrom"]; ok {
		t.Errorf("source chat = %v, want no branchedFrom", source.Chat)
	}
	if rec := f.call(http.MethodDelete, "/api/chats/"+src, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE = %d %s", rec.Code, rec.Body)
	}
	var branch struct{ Chat map[string]any }
	f.get("/api/chats/"+out.ChatID, &branch)
	from, _ := branch.Chat["branchedFrom"].(map[string]any)
	if title, ok := from["title"]; !ok || title != nil || from["chatId"] != src {
		t.Errorf("branchedFrom = %v, want chatId %s and title null", from, src)
	}
}

func TestChatListSaysWhichChatABranchCameFrom(t *testing.T) {
	f := newRunsFixture(t, chatModels, twoAnswers...)
	src, _, answer := f.branchable()
	rec := f.call(http.MethodPost, "/api/chats/"+src+"/branch", fmt.Sprintf(`{"seq":%d}`, answer))
	var out Branched
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("branch = %d %s", rec.Code, rec.Body)
	}
	var list struct{ Chats []map[string]any }
	f.get("/api/chats", &list)
	found := 0
	for _, c := range list.Chats {
		from, has := c["branchedFrom"].(map[string]any)
		switch c["id"] {
		case out.ChatID:
			found++
			if !has || from["chatId"] != src {
				t.Errorf("branch item = %v, want branchedFrom %s", c, src)
			}
		case src:
			found++
			if _, ok := c["branchedFrom"]; ok {
				t.Errorf("source item = %v, want no branchedFrom", c)
			}
		}
	}
	if found != 2 {
		t.Fatalf("list = %v, want both chats", list.Chats)
	}
}

func TestBranchChatErrors(t *testing.T) {
	f := newRunsFixture(t, chatModels, twoAnswers...)
	src, input, answer := f.branchable()
	path := "/api/chats/" + src + "/branch"
	wantErrorCode(t, f.call(http.MethodPost, path, fmt.Sprintf(`{"seq":%d}`, input)), 400, "bad_request")
	wantErrorCode(t, f.call(http.MethodPost, "/api/chats/missing/branch", fmt.Sprintf(`{"seq":%d}`, answer)), 404,
		"chat_not_found")
	wantErrorCode(t, f.call(http.MethodPost, "/api/chats/missing/branch", `{}`), 404, "chat_not_found")
	wantErrorCode(t, f.call(http.MethodPost, path, "not json"), 400, "invalid_request")
}

func TestAnAskRunsSnapshotHasNoAction(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn)
	ref := f.say("", "one", "r1")
	rec := f.call(http.MethodGet, "/api/runs/"+ref.RunID, "")
	var body map[string]any
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil {
		t.Fatalf("getRun = %d %s", rec.Code, rec.Body)
	}
	if _, ok := body["action"]; ok {
		t.Errorf("snapshot = %s, want no action", rec.Body)
	}
}

func TestListChatsWithQFindsMatchingChatsWithASnippet(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn, hiTurn)
	match := f.start(`{"requestId":"r1","text":"the quick brown fox"}`)
	f.waitFor("run.finished", match.RunID)
	other := f.start(`{"requestId":"r2","text":"something else"}`)
	f.waitFor("run.finished", other.RunID)

	var list ChatList
	f.get("/api/chats?q=brow", &list)
	if len(list.Chats) != 1 || list.Chats[0].ID != match.ChatID || list.Seq == 0 {
		t.Fatalf("q=brow: %+v, want only chat %s", list, match.ChatID)
	}
	var matched []string
	for _, p := range list.Chats[0].Snippet {
		if p.Match {
			matched = append(matched, p.Text)
		}
	}
	if len(matched) != 1 || matched[0] != "brown" {
		t.Errorf("snippet = %+v, want brown marked", list.Chats[0].Snippet)
	}

	rec := f.call(http.MethodGet, "/api/chats?q=", "")
	var all ChatList
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &all) != nil || len(all.Chats) != 2 {
		t.Fatalf("q= : %d %s, want both chats", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), `"snippet"`) {
		t.Errorf("a plain list carries snippets: %s", rec.Body)
	}
}

func TestChatItemsCarryTheirTitleSource(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn, hiTurn)
	renamed := f.start(`{"requestId":"r1","text":"hello"}`)
	f.waitFor("run.finished", renamed.RunID)
	fresh := f.start(`{"requestId":"r2","text":"again"}`)
	f.waitFor("run.finished", fresh.RunID)
	if rec := f.call(http.MethodPatch, "/api/chats/"+renamed.ChatID, `{"title":"Trip"}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH = %d %s", rec.Code, rec.Body)
	}

	var list ChatList
	f.get("/api/chats", &list)
	sources := map[string]string{}
	for _, c := range list.Chats {
		sources[c.ID] = c.TitleSource
	}
	if sources[renamed.ChatID] != "user" || sources[fresh.ChatID] != "auto" {
		t.Errorf("title sources = %v, want user for the renamed chat and auto for the other", sources)
	}
}

func TestExportChatIsMarkdownInReadingOrder(t *testing.T) {
	models := []provider.Model{{ID: "tiny", Kind: provider.ModelChat, Context: 8192}}
	f := newRunsFixture(t, models,
		providertest.Turn{Reasoning: []string{"secret thoughts"}, Text: []string{"first answer"}},
		providertest.Turn{Text: []string{"old answer"}},
		providertest.Turn{Text: []string{"new answer"}},
		providertest.Turn{Text: []string{"half"}, Hang: true})
	first := f.start(`{"requestId":"r1","text":"hello"}`)
	f.waitFor("run.finished", first.RunID)
	chat := first.ChatID
	second := f.start(`{"requestId":"r2","chatId":"` + chat + `","text":"second","quotes":[{"text":"one","reply":"why?"},{"text":"two"}]}`)
	f.waitFor("run.finished", second.RunID)
	regen := f.start(`{"requestId":"r3","chatId":"` + chat + `","replace":"last"}`)
	f.waitFor("run.finished", regen.RunID)
	stopped := f.start(`{"requestId":"r4","chatId":"` + chat + `","text":"third"}`)
	f.waitFor("message.delta", stopped.RunID)
	if rec := f.call(http.MethodPost, "/api/runs/"+stopped.RunID+"/stop", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("stop = %d %s", rec.Code, rec.Body)
	}

	rec := f.call(http.MethodGet, "/api/chats/"+chat+"/export", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/markdown; charset=utf-8" {
		t.Fatalf("export = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	want := "# hello\n\n## You\n\nhello\n\n## tiny\n\nfirst answer\n\n## You\n\n> one\n\nwhy?\n\n> two\n\nsecond\n\n## tiny\n\nnew answer\n\n" +
		"## You\n\nthird\n\n## tiny\n\nhalf\n\n_(stopped)_\n"
	if got := rec.Body.String(); got != want {
		t.Errorf("export =\n%s\nwant\n%s", got, want)
	}

	wantErrorCode(t, f.call(http.MethodGet, "/api/chats/nope/export", ""), 404, "chat_not_found")
}

func TestExportChatAsJSONDecodesIntoTheTranscript(t *testing.T) {
	f := newRunsFixture(t, chatModels,
		providertest.Turn{Reasoning: []string{"deep thoughts"}, Text: []string{"first"}})
	ref := f.start(`{"requestId":"r1","text":"is a<b && c>d"}`)
	answered := f.waitFor("message.completed", ref.RunID)
	f.waitFor("run.finished", ref.RunID)
	ws := event.WebSearch{Queries: []string{"q"}, Sources: []event.SearchSource{{N: 1, Title: "T", URL: "https://t.example/", Snippet: "s"}}}
	file := event.Attachment{ID: "a1", Kind: "text", Name: "notes.md", Size: 10, Mime: "text/markdown", Tokens: 4}
	if _, err := f.store.Log().Append(context.Background(), "run:"+ref.RunID,
		event.AnswerLinked{ChatID: ref.ChatID, Seq: answered.Seq, Links: []event.AnswerLink{{From: 0, To: 5, Source: 1, Text: "a passage"}}},
		event.InputReceived{ChatID: ref.ChatID, Text: "search it", Attachments: []event.Attachment{file}, RequestID: "r2"},
		event.MessageCompleted{ChatID: ref.ChatID, Model: "m1", Parts: []event.MessagePart{
			{Kind: "search", Search: &ws}, {Kind: "text", Text: "found [1]"}}},
		event.CompactionCompleted{ChatID: ref.ChatID, Summary: "the summary", FirstKeptSeq: answered.Seq, TokensBefore: 90, TokensAfter: 10}); err != nil {
		t.Fatal(err)
	}

	rec := f.call(http.MethodGet, "/api/chats/"+ref.ChatID+"/export?format=json", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("export = %d %q %s", rec.Code, rec.Header().Get("Content-Type"), rec.Body)
	}
	if body := rec.Body.String(); !strings.HasPrefix(body, "{\n  \"version\": 1,\n  \"chat\": {\n    \"id\": ") {
		t.Errorf("export is not indented by two spaces:\n%s", body)
	}
	var got ExportedChat
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	var want Transcript
	f.get("/api/chats/"+ref.ChatID+"/messages", &want)
	var chat ChatBody
	f.get("/api/chats/"+ref.ChatID, &chat)
	if got.Version != 1 || !reflect.DeepEqual(got.Chat, chat.Chat) {
		t.Errorf("version %d, chat %+v, want 1 and %+v", got.Version, got.Chat, chat.Chat)
	}
	if !reflect.DeepEqual(got.Items, want.Items) || !reflect.DeepEqual(got.Runs, want.Runs) {
		t.Errorf("items %+v runs %+v\nwant %+v %+v", got.Items, got.Runs, want.Items, want.Runs)
	}
	for _, s := range []string{"deep thoughts", "https://t.example/", "a passage", "the summary", "notes.md", "is a<b && c>d"} {
		if !strings.Contains(rec.Body.String(), s) {
			t.Errorf("export lacks %q", s)
		}
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &top); err != nil {
		t.Fatal(err)
	}
	if keys := slices.Sorted(maps.Keys(top)); !slices.Equal(keys, []string{"chat", "items", "runs", "version"}) {
		t.Errorf("fields = %v", keys)
	}
}

func TestExportChatAsJSONLeavesOutTheActiveRun(t *testing.T) {
	f := newRunsFixture(t, chatModels, providertest.Turn{Text: []string{"half"}, Hang: true})
	ref := f.start(`{"requestId":"r1","text":"hello"}`)
	f.waitFor("message.delta", ref.RunID)

	rec := f.call(http.MethodGet, "/api/chats/"+ref.ChatID+"/export?format=json", "")
	var got map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("%v: %d %s", err, rec.Code, rec.Body)
	}
	var chat map[string]json.RawMessage
	if err := json.Unmarshal(got["chat"], &chat); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"activeRun", "context"} {
		if _, ok := got[key]; ok {
			t.Errorf("the export has %s", key)
		}
		if _, ok := chat[key]; ok {
			t.Errorf("the chat has %s", key)
		}
	}
}

func TestExportChatFormats(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn)
	ref := f.start(`{"requestId":"r1","text":"hello"}`)
	f.waitFor("run.finished", ref.RunID)
	path := "/api/chats/" + ref.ChatID + "/export"

	plain := f.call(http.MethodGet, path, "")
	md := f.call(http.MethodGet, path+"?format=md", "")
	if md.Code != http.StatusOK || md.Header().Get("Content-Type") != "text/markdown; charset=utf-8" ||
		md.Body.String() != plain.Body.String() {
		t.Errorf("format=md = %d %q %q, want the same as without a format: %q", md.Code, md.Header().Get("Content-Type"), md.Body, plain.Body)
	}
	for _, format := range []string{"html", "JSON", ""} {
		wantErrorCode(t, f.call(http.MethodGet, path+"?format="+format, ""), 400, "bad_request")
	}
	wantErrorCode(t, f.call(http.MethodGet, "/api/chats/nope/export?format=json", ""), 404, "chat_not_found")
}

// twoPhase answers "ab", waits for resume, then plays its scripted turns ("c" and a hang): a stream can attach
// between the two phases.
type twoPhase struct {
	*providertest.Scripted
	firstPart chan struct{} // closed once "ab" is out
	resume    chan struct{}
}

func (p *twoPhase) Complete(ctx context.Context, req provider.Request, emit func(provider.Delta)) (provider.Result, error) {
	emit(provider.Delta{Kind: provider.PartText, Text: "a"})
	emit(provider.Delta{Kind: provider.PartText, Text: "b"})
	close(p.firstPart)
	select {
	case <-p.resume:
	case <-ctx.Done():
	}
	res, err := p.Scripted.Complete(ctx, req, emit)
	res.Parts = append([]provider.Part{{Kind: provider.PartText, Text: "ab"}}, res.Parts...)
	return res, err
}

func TestAStreamOpenedMidAnswerGetsThePartialThenHigherDeltas(t *testing.T) {
	model := &twoPhase{Scripted: providertest.NewScripted(providertest.Turn{Text: []string{"c"}, Hang: true}),
		firstPart: make(chan struct{}), resume: make(chan struct{})}
	f := newRunsFixtureWith(t, chatModels, model)
	ref := f.start(`{"requestId":"r1","text":"hello"}`)
	select {
	case <-model.firstPart:
	case <-time.After(5 * time.Second):
		t.Fatal("the model did not start answering")
	}

	// The full handler, with the gate's host and token filled in for the plain client openStream uses.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = "127.0.0.1:53121"
		r.Header.Set("Authorization", "Bearer "+testToken)
		r.URL.Path = "/api/events"
		f.h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	events := openStream(t, srv, "stream=run:"+ref.RunID, false)
	if hello := nextEvent(t, events); !strings.HasPrefix(hello, "event: hello|") {
		t.Fatalf("first frame = %q, want hello", hello)
	}
	_, e := logEvent(t, nextEvent(t, events))
	var partial event.MessagePartial
	if err := json.Unmarshal(e.Data, &partial); err != nil || e.Type != "message.partial" || partial.Text != "ab" ||
		partial.N != 2 {
		t.Fatalf("frame = %+v, want message.partial ab at n 2", e)
	}

	close(model.resume)
	// The text the partial flushed may follow it as a delta at or below its n; the client drops those.
	var delta event.MessageDelta
	for {
		_, e = logEvent(t, nextEvent(t, events))
		if err := json.Unmarshal(e.Data, &delta); err != nil || e.Type != "message.delta" {
			t.Fatalf("frame = %+v, want message.delta", e)
		}
		if delta.N > partial.N {
			break
		}
	}
	if delta.Text != "c" || delta.N != 3 {
		t.Fatalf("delta = %+v, want message.delta c at n 3", delta)
	}
}

func TestChatOptionsOverPatchAndStart(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn, hiTurn)
	ref := f.start(`{"requestId":"r1","text":"hello"}`)
	f.waitFor("run.finished", ref.RunID)

	opts := `{"thinking":false,"effort":"high","preset":"precise","instructions":"Be brief.","persona":"reviewer"}`
	rec := f.call(http.MethodPatch, "/api/chats/"+ref.ChatID, `{"options":`+opts+`}`)
	var body ChatBody
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Chat.Options == nil {
		t.Fatalf("PATCH = %d %s, want the chat with options", rec.Code, rec.Body)
	}
	want := event.ChatOptions{Thinking: false, Effort: "high", Preset: "precise", Instructions: "Be brief.", Persona: "reviewer"}
	if *body.Chat.Options != want {
		t.Errorf("PATCH options = %+v, want %+v", *body.Chat.Options, want)
	}
	f.get("/api/chats/"+ref.ChatID, &body)
	if body.Chat.Options == nil || *body.Chat.Options != want {
		t.Errorf("GET options = %+v, want %+v", body.Chat.Options, want)
	}

	var raw struct {
		Chats []map[string]any `json:"chats"`
	}
	f.get("/api/chats", &raw)
	if len(raw.Chats) != 1 {
		t.Fatalf("chats = %v", raw.Chats)
	}
	if _, has := raw.Chats[0]["options"]; has {
		t.Errorf("a list item has options: %v", raw.Chats[0])
	}

	wantErrorCode(t, f.call(http.MethodPatch, "/api/chats/"+ref.ChatID, `{"options":{"thinking":true,"effort":"extreme","preset":"default","instructions":""}}`),
		400, "invalid_request") // the schema's enum answers before the service does
	wantErrorCode(t, f.call(http.MethodPatch, "/api/chats/"+ref.ChatID,
		`{"options":{"thinking":true,"effort":"low","preset":"default","instructions":"`+strings.Repeat("x", 4001)+`"}}`),
		400, "bad_request")

	custom := `{"thinking":true,"effort":"low","preset":"custom","instructions":"","sampling":{"temperature":0.4,"topK":0,"seed":7}}`
	rec = f.call(http.MethodPatch, "/api/chats/"+ref.ChatID, `{"options":`+custom+`}`)
	wantSampling := func(where string, c *event.ChatOptions) {
		t.Helper()
		if c == nil || c.Preset != "custom" || c.Sampling == nil || c.Sampling.Temperature == nil || *c.Sampling.Temperature != 0.4 ||
			c.Sampling.TopK == nil || *c.Sampling.TopK != 0 || c.Sampling.Seed == nil || *c.Sampling.Seed != 7 || c.Sampling.TopP != nil {
			t.Errorf("%s options = %+v", where, c)
		}
	}
	var customBody ChatBody
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &customBody) != nil {
		t.Fatalf("PATCH custom = %d %s", rec.Code, rec.Body)
	}
	wantSampling("PATCH", customBody.Chat.Options)
	f.get("/api/chats/"+ref.ChatID, &customBody)
	wantSampling("GET", customBody.Chat.Options)
	rec = f.call(http.MethodPatch, "/api/chats/"+ref.ChatID,
		`{"options":{"thinking":true,"effort":"low","preset":"custom","instructions":"","sampling":{"topK":500}}}`)
	wantErrorCode(t, rec, 400, "bad_request")
	if !strings.Contains(rec.Body.String(), "options: topK must be between 0 and 200") {
		t.Errorf("body = %s", rec.Body)
	}

	second := f.start(`{"requestId":"r2","text":"new","options":` + opts + `}`)
	f.waitFor("run.finished", second.RunID)
	f.get("/api/chats/"+second.ChatID, &body)
	if body.Chat.Options == nil || *body.Chat.Options != want {
		t.Errorf("new chat options = %+v, want %+v", body.Chat.Options, want)
	}
}

// upload sends a text file to POST /api/attachments and returns its metadata.
func (f *runsFixture) upload(name, text string) event.Attachment {
	f.t.Helper()
	return uploaded(f.t, uploadTo(f.t, f.h, name, []byte(text), nil))
}

func TestStartRunWithAnUploadedFileSendsItsFencedBlockBeforeTheText(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn)
	a := f.upload("notes.md", "# Notes")
	ref := f.start(fmt.Sprintf(`{"requestId":"r1","text":"summarise","attachments":[%q]}`, a.ID))
	f.waitFor("run.finished", ref.RunID)

	reqs := f.model.Requests()
	if len(reqs) != 1 {
		t.Fatalf("%d model requests, want 1", len(reqs))
	}
	got := reqs[0].Messages[len(reqs[0].Messages)-1].Parts[0].Text
	if want := budget.FileBlock("notes.md", "# Notes") + "\n\nsummarise"; got != want {
		t.Errorf("sent = %q, want %q", got, want)
	}
	var tr Transcript
	f.get("/api/chats/"+ref.ChatID+"/messages", &tr)
	if len(tr.Items) == 0 || !slices.Equal(tr.Items[0].Attachments, []event.Attachment{a}) {
		t.Errorf("items = %+v, want the input with %+v", tr.Items, a)
	}
}

func TestStartRunWithAnUnknownAttachmentAnswers404(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn)
	rec := f.call(http.MethodPost, "/api/runs", fmt.Sprintf(`{"requestId":"r1","attachments":[%q]}`, store.NewID()))
	wantErrorCode(t, rec, http.StatusNotFound, "attachment_not_found")
}

func TestStartRunWithAnImageForATextOnlyModelIs409(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn)
	a := uploaded(t, uploadTo(t, f.h, "shot.png", testPNG(t, 10, 10), nil))
	rec := f.call(http.MethodPost, "/api/runs", fmt.Sprintf(`{"requestId":"r1","text":"look","attachments":[%q]}`, a.ID))
	wantErrorCode(t, rec, http.StatusConflict, "model_no_vision")
	if msg := errorBody(t, rec)["message"]; msg != "This model can't see images." {
		t.Errorf("message = %q", msg)
	}
}

func TestStartRunWith11AttachmentsAnswers400(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn)
	ids := make([]string, 11)
	for i := range ids {
		ids[i] = fmt.Sprintf("%q", store.NewID())
	}
	rec := f.call(http.MethodPost, "/api/runs", `{"requestId":"r1","text":"hi","attachments":[`+strings.Join(ids, ",")+`]}`)
	wantErrorCode(t, rec, http.StatusBadRequest, "bad_request")
}

func TestRewindChatAnswersTheFirstInputsAttachments(t *testing.T) {
	f := newRunsFixture(t, chatModels, hiTurn)
	a := f.upload("notes.md", "# Notes")
	ref := f.start(fmt.Sprintf(`{"requestId":"r1","attachments":[%q]}`, a.ID))
	f.waitFor("run.finished", ref.RunID)

	rec := f.call(http.MethodPost, "/api/chats/"+ref.ChatID+"/rewind", fmt.Sprintf(`{"runId":%q}`, ref.RunID))
	var out Rewound
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || !slices.Equal(out.Attachments, []event.Attachment{a}) {
		t.Errorf("rewind = %d %s, want attachments %+v", rec.Code, rec.Body, a)
	}
}
