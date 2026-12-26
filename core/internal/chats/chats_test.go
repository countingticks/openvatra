package chats

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/countingticks/openvatra/core/internal/attachments"
	"github.com/countingticks/openvatra/core/internal/config"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/profile"
	"github.com/countingticks/openvatra/core/internal/provider"
	"github.com/countingticks/openvatra/core/internal/provider/providertest"
	"github.com/countingticks/openvatra/core/internal/run"
	"github.com/countingticks/openvatra/core/internal/sched"
	"github.com/countingticks/openvatra/core/internal/store"
)

var bg = context.Background()

// installed is the model list the fixtures see: an embedding model first, then two chat models.
var installed = []provider.Model{
	{ID: "e1", Kind: provider.ModelEmbedding},
	{ID: "m1", Kind: provider.ModelChat, Context: 8192},
	{ID: "m2", Kind: provider.ModelChat, Context: 8192},
}

type fixture struct {
	t      *testing.T
	store  *store.Store
	cfg    *config.Store
	model  *providertest.Scripted
	eng    *run.Engine
	svc    *Service
	files  *attachments.Service // the engine's Files, over the same store
	dir    string               // the store's folder
	events <-chan event.Event

	mu        sync.Mutex
	list      []provider.Model
	modelsErr error
}

// setModels replaces the installed models the service sees from now on.
func (f *fixture) setModels(list []provider.Model) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.list = list
}

// newFixture is a service over a real store, its config and an engine answering with turns, with list installed.
func newFixture(t *testing.T, list []provider.Model, turns ...providertest.Turn) *fixture {
	t.Helper()
	bus := event.NewBus(4096)
	dir := t.TempDir()
	st, err := store.Open(dir, bus)
	if err != nil {
		t.Fatal(err)
	}
	_, events, cancel := bus.Subscribe(event.Filter{})
	discard := slog.New(slog.DiscardHandler)
	cfg := config.New(st, discard)
	config.Register[Settings, struct{}](cfg, ID, DefaultSettings(), nil)
	model := providertest.NewScripted(turns...)
	f := &fixture{t: t, store: st, cfg: cfg, dir: dir, events: events, list: list}
	models := func(context.Context) ([]provider.Model, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.list, f.modelsErr
	}
	files := attachments.New(attachments.Config{Dir: t.TempDir(), Store: st})
	eng := run.New(run.Config{
		Log: st.Log(), Views: st, Writer: st, Chat: model, Sched: sched.NewFIFO(nil), Profiles: noTitles(), Files: files,
		// The context size is the installed model's when it sets one.
		Model: func(_ context.Context, id string) (provider.Model, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			size := 8192
			if i := slices.IndexFunc(f.list, func(m provider.Model) bool { return m.ID == id }); i >= 0 && f.list[i].Context != 0 {
				size = f.list[i].Context
			}
			return provider.Model{ID: id, Kind: provider.ModelChat, Context: size}, nil
		},
	})
	t.Cleanup(func() {
		eng.Close()
		cancel()
		st.Close()
	})
	f.model, f.eng, f.files = model, eng, files
	f.svc = New(Config{Store: st, Engine: eng, Config: cfg, Models: models, Files: files})
	return f
}

var answer = providertest.Turn{Text: []string{"hi"}}

// noTitles is the built-in profiles with chat titles off, so a scripted turn is never spent on a title.
func noTitles() *profile.Registry {
	chat, _ := profile.Builtin().Get("chat")
	chat.Title = false
	return profile.Builtin().With(chat)
}

func (f *fixture) send(in SendInput) run.Ref {
	f.t.Helper()
	ref, err := f.svc.Send(bg, in)
	if err != nil {
		f.t.Fatalf("Send(%+v): %v", in, err)
	}
	return ref
}

// waitFor reads published events until one of type typ on stream arrives, for at most 5 s, and returns every
// event read on the way, that one last.
func (f *fixture) waitFor(typ, stream string) []event.Event {
	f.t.Helper()
	var seen []event.Event
	deadline := time.After(5 * time.Second)
	for {
		select {
		case e := <-f.events:
			seen = append(seen, e)
			if e.Type == typ && e.Stream == stream {
				return seen
			}
		case <-deadline:
			f.t.Fatalf("no %s on %s within 5 s", typ, stream)
		}
	}
}

func (f *fixture) chatModel(id string) string {
	f.t.Helper()
	chat, _, err := f.svc.Get(bg, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return chat.Model
}

func (f *fixture) setLastModel(model string) {
	f.t.Helper()
	entry, err := f.cfg.Section(ID)
	if err != nil {
		f.t.Fatal(err)
	}
	value, _ := json.Marshal(Settings{LastModel: &model})
	if _, err := f.cfg.Put(ID, entry.Rev, value); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) lastModel() *string {
	return config.Get[Settings](f.cfg, ID).LastModel
}

func TestNewChatWithoutModelUsesLastModelThenFirstInstalled(t *testing.T) {
	f := newFixture(t, installed, answer, answer)
	f.setLastModel("m2")
	ref := f.send(SendInput{RequestID: "r1", Text: "hello"})
	if got := f.chatModel(ref.ChatID); got != "m2" {
		t.Errorf("with lastModel m2: chat model = %q, want m2", got)
	}

	g := newFixture(t, installed, answer)
	ref = g.send(SendInput{RequestID: "r1", Text: "hello"})
	if got := g.chatModel(ref.ChatID); got != "m1" {
		t.Errorf("without lastModel: chat model = %q, want m1 (the first chat model)", got)
	}
	if g.lastModel() != nil {
		t.Errorf("lastModel = %q, want nil: no model was named", *g.lastModel())
	}
}

func TestSendWithNoChatModelWritesNothing(t *testing.T) {
	f := newFixture(t, []provider.Model{{ID: "e1", Kind: provider.ModelEmbedding}}, answer)
	_, err := f.svc.Send(bg, SendInput{RequestID: "r1", Text: "hello"})
	if !errors.Is(err, ErrNoChatModel) {
		t.Fatalf("Send = %v, want ErrNoChatModel", err)
	}
	events, err := f.store.Log().Read(bg, 0, event.Filter{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Errorf("stored %d events, want none", len(events))
	}
}

func TestExplicitModelIsRememberedAsLastModel(t *testing.T) {
	f := newFixture(t, installed, answer, answer)
	f.send(SendInput{RequestID: "r1", Model: "m2", Text: "hello"})
	if last := f.lastModel(); last == nil || *last != "m2" {
		t.Fatalf("lastModel = %v, want m2", last)
	}
	ref := f.send(SendInput{RequestID: "r2", Text: "again"})
	if got := f.chatModel(ref.ChatID); got != "m2" {
		t.Errorf("next chat's model = %q, want m2", got)
	}
}

func TestStaleLastModelFallsBackToFirstInstalled(t *testing.T) {
	f := newFixture(t, installed, answer)
	f.setLastModel("gone")
	ref := f.send(SendInput{RequestID: "r1", Text: "hello"})
	if got := f.chatModel(ref.ChatID); got != "m1" {
		t.Errorf("chat model = %q, want m1", got)
	}
}

func TestUnknownExplicitModelIsErrUnknownModel(t *testing.T) {
	for _, model := range []string{"nope", "e1"} {
		t.Run(model, func(t *testing.T) {
			f := newFixture(t, installed, answer)
			_, err := f.svc.Send(bg, SendInput{RequestID: "r1", Model: model, Text: "hello"})
			if !errors.Is(err, provider.ErrUnknownModel) {
				t.Fatalf("Send = %v, want ErrUnknownModel", err)
			}
			if f.lastModel() != nil {
				t.Errorf("lastModel = %q, want nil", *f.lastModel())
			}
		})
	}
}

func TestChangingTheModelOnSendAppendsChatModelBeforeTheRun(t *testing.T) {
	f := newFixture(t, installed, answer, answer)
	first := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello"})
	f.waitFor("run.finished", "run:"+first.RunID)

	second := f.send(SendInput{RequestID: "r2", ChatID: first.ChatID, Model: "m2", Text: "again"})
	if second.RunID == first.RunID {
		t.Fatal("the second send went to the finished run")
	}
	events, err := f.store.Log().Read(bg, 0, event.Filter{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	var modelSeq, queuedSeq int64
	for _, e := range events {
		switch {
		case e.Type == "chat.model" && e.Stream == "chat:"+first.ChatID && string(e.Data) == `{"model":"m2"}`:
			modelSeq = e.Seq
		case e.Type == "run.queued" && e.Stream == "run:"+second.RunID:
			queuedSeq = e.Seq
		}
	}
	if modelSeq == 0 || queuedSeq == 0 || modelSeq > queuedSeq {
		t.Fatalf("chat.model m2 at seq %d, run.queued at %d: want the model first", modelSeq, queuedSeq)
	}
	row, _, err := f.store.Run(bg, second.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Model != "m2" {
		t.Errorf("run model = %q, want m2", row.Model)
	}
}

func TestReplaceNeedsAChatAndAppendsANewModelBeforeTheRun(t *testing.T) {
	f := newFixture(t, installed, answer, answer)
	for _, in := range []SendInput{
		{RequestID: "r0", Replace: true},
		{RequestID: "r0", Replace: true, Text: "hello"},
	} {
		if _, err := f.svc.Send(bg, in); !errors.Is(err, run.ErrBadInput) {
			t.Errorf("Send(%+v) = %v, want ErrBadInput", in, err)
		}
	}
	first := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello"})
	f.waitFor("run.finished", "run:"+first.RunID)

	second := f.send(SendInput{RequestID: "r2", ChatID: first.ChatID, Model: "m2", Replace: true})
	if second.RunID == first.RunID {
		t.Fatal("replace went to the old run")
	}
	f.waitFor("run.finished", "run:"+second.RunID)
	events, err := f.store.Log().Read(bg, 0, event.Filter{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, e := range events {
		switch {
		case e.Type == "chat.model" && string(e.Data) == `{"model":"m2"}`, e.Type == "turn.retracted",
			e.Type == "run.queued" && e.Stream == "run:"+second.RunID:
			order = append(order, e.Type)
		case e.Type == "input.received" && e.Stream == "run:"+second.RunID:
			var p event.InputReceived
			if err := json.Unmarshal(e.Data, &p); err != nil {
				t.Fatal(err)
			}
			order = append(order, "input "+p.Text)
		}
	}
	if want := []string{"chat.model", "turn.retracted", "run.queued", "input hello"}; !slices.Equal(order, want) {
		t.Fatalf("events %v, want %v", order, want)
	}
	if row, _, err := f.store.Run(bg, second.RunID); err != nil || row.Model != "m2" {
		t.Errorf("run = %+v, %v; want model m2", row, err)
	}
}

func TestReplaceFromIsCheckedBeforeAnythingIsWritten(t *testing.T) {
	f := newFixture(t, installed, answer)
	first := f.firstOnM1()
	before, err := f.store.Log().Read(bg, 0, event.Filter{}, 200)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []SendInput{
		{RequestID: "x", ReplaceFrom: "x", Text: "t"},
		{RequestID: "x", ChatID: first.ChatID, ReplaceFrom: first.RunID, Text: " "},
		{RequestID: "x", ChatID: first.ChatID, ReplaceFrom: first.RunID, Replace: true, Text: "t", Model: "m2"},
	} {
		if _, err := f.svc.Send(bg, in); !errors.Is(err, run.ErrBadInput) {
			t.Errorf("Send(%+v) = %v, want ErrBadInput", in, err)
		}
	}
	after, err := f.store.Log().Read(bg, 0, event.Filter{}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Errorf("%d events appended", len(after)-len(before))
	}
}

// chatModelEvents is the payloads of the chat.model events after the one that created the chat, in log order.
func (f *fixture) chatModelEvents(chatID string) []string {
	f.t.Helper()
	events, err := f.store.Log().Read(bg, 0, event.Filter{}, 200)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []string
	for _, e := range events {
		if e.Type == "chat.model" && e.Stream == "chat:"+chatID {
			out = append(out, string(e.Data))
		}
	}
	return out[1:]
}

func (f *fixture) runModel(runID string) string {
	f.t.Helper()
	row, _, err := f.store.Run(bg, runID)
	if err != nil {
		f.t.Fatal(err)
	}
	return row.Model
}

// firstOnM1 sends a first turn on m1 and waits for it to finish.
func (f *fixture) firstOnM1() run.Ref {
	f.t.Helper()
	first := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello"})
	f.waitFor("run.finished", "run:"+first.RunID)
	return first
}

func TestABadQuoteIsCheckedBeforeAnythingIsWritten(t *testing.T) {
	f := newFixture(t, installed, answer)
	first := f.firstOnM1()
	f.setModels([]provider.Model{installed[0], {ID: "m3", Kind: provider.ModelChat, Context: 8192}})
	before := f.chatModelEvents(first.ChatID)

	for name, quotes := range map[string][]event.Quote{
		"a blank quote":          {{Text: "ok"}, {Text: "  \n "}},
		"a reply of 4,001 runes": {{Text: "ok", Reply: strings.Repeat("a", 4_001)}},
	} {
		_, err := f.svc.Send(bg, SendInput{RequestID: "r2", ChatID: first.ChatID, Text: "again", Quotes: quotes})
		if !errors.Is(err, run.ErrBadInput) {
			t.Fatalf("%s: Send = %v, want ErrBadInput", name, err)
		}
	}
	if after := f.chatModelEvents(first.ChatID); len(after) != len(before) {
		t.Errorf("chat.model events grew from %d to %d", len(before), len(after))
	}
}

func TestTheModelChangeGoesWithTheSend(t *testing.T) {
	t.Run("a repeated request id with a new model appends no chat.model", func(t *testing.T) {
		f := newFixture(t, installed, answer, answer)
		first := f.firstOnM1()
		second := f.send(SendInput{RequestID: "r2", ChatID: first.ChatID, Model: "m2", Text: "again"})
		f.waitFor("run.finished", "run:"+second.RunID)
		again := f.send(SendInput{RequestID: "r2", ChatID: first.ChatID, Model: "m1", Text: "again"})
		if again.RunID != second.RunID {
			t.Fatalf("again %+v, first %+v", again, second)
		}
		if got, want := f.chatModelEvents(first.ChatID), []string{`{"model":"m2"}`}; !slices.Equal(got, want) {
			t.Fatalf("chat.model events %v, want %v", got, want)
		}
	})

	t.Run("a bad send with no chat model installed is ErrBadInput", func(t *testing.T) {
		f := newFixture(t, installed)
		f.setModels(nil)
		if _, err := f.svc.Send(bg, SendInput{RequestID: "r1", Text: "  "}); !errors.Is(err, run.ErrBadInput) {
			t.Fatalf("Send = %v, want ErrBadInput", err)
		}
	})

	t.Run("a model change and its run have consecutive seqs", func(t *testing.T) {
		f := newFixture(t, installed, answer, answer)
		first := f.firstOnM1()
		second := f.send(SendInput{RequestID: "r2", ChatID: first.ChatID, Model: "m2", Text: "again"})
		events, err := f.store.Log().Read(bg, 0, event.Filter{}, 200)
		if err != nil {
			t.Fatal(err)
		}
		var modelSeq, queuedSeq int64
		for _, e := range events {
			switch {
			case e.Type == "chat.model" && e.Stream == "chat:"+first.ChatID:
				modelSeq = e.Seq
			case e.Type == "run.queued" && e.Stream == "run:"+second.RunID:
				queuedSeq = e.Seq
			}
		}
		if queuedSeq != modelSeq+1 {
			t.Fatalf("chat.model at %d, run.queued at %d: want consecutive", modelSeq, queuedSeq)
		}
	})
}

func TestSevenQuotesAreAccepted(t *testing.T) {
	f := newFixture(t, installed, answer, answer)
	first := f.firstOnM1()
	quotes := make([]event.Quote, 7)
	for i := range quotes {
		quotes[i] = event.Quote{Text: strconv.Itoa(i + 1)}
	}

	f.send(SendInput{RequestID: "r2", ChatID: first.ChatID, Text: "again", Quotes: quotes})
}

func TestRemovedModelFallsBackOnTheNextSend(t *testing.T) {
	m3 := provider.Model{ID: "m3", Kind: provider.ModelChat, Context: 8192}
	e1 := installed[0]
	m2 := installed[2]

	t.Run("a removed model switches to lastModel when installed", func(t *testing.T) {
		f := newFixture(t, installed, answer, answer)
		first := f.firstOnM1()
		f.setModels([]provider.Model{e1, m3, m2})
		f.setLastModel("m2")

		second := f.send(SendInput{RequestID: "r2", ChatID: first.ChatID, Text: "again"})

		if got, want := f.chatModelEvents(first.ChatID), []string{`{"model":"m2"}`}; !slices.Equal(got, want) {
			t.Fatalf("chat.model events %v, want %v", got, want)
		}
		if got := f.runModel(second.RunID); got != "m2" {
			t.Errorf("run model = %q, want m2", got)
		}
		events, _ := f.store.Log().Read(bg, 0, event.Filter{}, 200)
		var modelSeq, queuedSeq int64
		for _, e := range events {
			switch {
			case e.Type == "chat.model" && e.Stream == "chat:"+first.ChatID:
				modelSeq = e.Seq
			case e.Type == "run.queued" && e.Stream == "run:"+second.RunID:
				queuedSeq = e.Seq
			}
		}
		if modelSeq == 0 || modelSeq > queuedSeq {
			t.Errorf("chat.model at %d, run.queued at %d: want the model first", modelSeq, queuedSeq)
		}
	})

	t.Run("a removed model switches to the first chat model when lastModel is gone too", func(t *testing.T) {
		f := newFixture(t, installed, answer, answer)
		first := f.firstOnM1()
		f.setModels([]provider.Model{e1, m3, m2})
		f.setLastModel("gone")

		second := f.send(SendInput{RequestID: "r2", ChatID: first.ChatID, Text: "again"})

		if got, want := f.chatModelEvents(first.ChatID), []string{`{"model":"m3"}`}; !slices.Equal(got, want) {
			t.Fatalf("chat.model events %v, want %v", got, want)
		}
		if got := f.runModel(second.RunID); got != "m3" {
			t.Errorf("run model = %q, want m3", got)
		}
		if last := f.lastModel(); last == nil || *last != "gone" {
			t.Errorf("lastModel = %v, want it untouched", last)
		}
	})

	t.Run("replace on a chat whose model is gone switches too", func(t *testing.T) {
		f := newFixture(t, installed, answer, answer)
		first := f.firstOnM1()
		f.setModels([]provider.Model{e1, m3, m2})
		f.setLastModel("m2")

		second := f.send(SendInput{RequestID: "r2", ChatID: first.ChatID, Replace: true})

		if got, want := f.chatModelEvents(first.ChatID), []string{`{"model":"m2"}`}; !slices.Equal(got, want) {
			t.Fatalf("chat.model events %v, want %v", got, want)
		}
		if got := f.runModel(second.RunID); got != "m2" {
			t.Errorf("run model = %q, want m2", got)
		}
	})

	t.Run("replace from on a chat whose model is gone switches too", func(t *testing.T) {
		f := newFixture(t, installed, answer, answer)
		first := f.firstOnM1()
		f.setModels([]provider.Model{e1, m3, m2})
		f.setLastModel("m2")

		second := f.send(SendInput{RequestID: "r2", ChatID: first.ChatID, ReplaceFrom: first.RunID, Text: "again"})

		if got, want := f.chatModelEvents(first.ChatID), []string{`{"model":"m2"}`}; !slices.Equal(got, want) {
			t.Fatalf("chat.model events %v, want %v", got, want)
		}
		if got := f.runModel(second.RunID); got != "m2" {
			t.Errorf("run model = %q, want m2", got)
		}
	})

	t.Run("with no chat model installed nothing is appended", func(t *testing.T) {
		f := newFixture(t, installed, answer, answer)
		first := f.firstOnM1()
		f.setModels([]provider.Model{e1})

		second := f.send(SendInput{RequestID: "r2", ChatID: first.ChatID, Text: "again"})

		if got := f.chatModelEvents(first.ChatID); len(got) != 0 {
			t.Errorf("chat.model events %v, want none", got)
		}
		if got := f.runModel(second.RunID); got != "m1" {
			t.Errorf("run model = %q, want m1", got)
		}
	})

	t.Run("a chat whose model is installed is not touched", func(t *testing.T) {
		f := newFixture(t, installed, answer, answer)
		first := f.firstOnM1()
		f.setLastModel("m2")

		f.send(SendInput{RequestID: "r2", ChatID: first.ChatID, Text: "again"})

		if got := f.chatModelEvents(first.ChatID); len(got) != 0 {
			t.Errorf("chat.model events %v, want none", got)
		}
	})

	t.Run("an input to an active run appends no chat.model", func(t *testing.T) {
		f := newFixture(t, installed, providertest.Turn{Hang: true})
		first := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello"})
		f.waitFor("run.started", "run:"+first.RunID)
		f.setModels([]provider.Model{e1, m2})

		second := f.send(SendInput{RequestID: "r2", ChatID: first.ChatID, Text: "more"})

		if second.RunID != first.RunID {
			t.Errorf("run = %q, want the active run %q", second.RunID, first.RunID)
		}
		if got := f.chatModelEvents(first.ChatID); len(got) != 0 {
			t.Errorf("chat.model events %v, want none", got)
		}
	})

	t.Run("a failing model list sends with the chat's model", func(t *testing.T) {
		f := newFixture(t, installed, answer, answer)
		first := f.firstOnM1()
		f.mu.Lock()
		f.modelsErr = errors.New("providers down")
		f.mu.Unlock()

		second := f.send(SendInput{RequestID: "r2", ChatID: first.ChatID, Text: "again"})

		if got := f.chatModelEvents(first.ChatID); len(got) != 0 {
			t.Errorf("chat.model events %v, want none", got)
		}
		if got := f.runModel(second.RunID); got != "m1" {
			t.Errorf("run model = %q, want m1", got)
		}
	})
}

func TestExportPutsAQueuedInputAfterTheAnswerItWasSentDuring(t *testing.T) {
	f := newFixture(t, installed, providertest.Turn{Text: []string{"so far"}, Hang: true})
	ref := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "one"})
	f.waitFor("message.delta", "run:"+ref.RunID)
	f.send(SendInput{RequestID: "r2", ChatID: ref.ChatID, Text: "two"})
	if err := f.eng.Stop(bg, ref.RunID); err != nil {
		t.Fatal(err)
	}

	got, err := f.svc.Export(bg, ref.ChatID)
	if err != nil {
		t.Fatal(err)
	}
	if want := "# one\n\n## You\n\none\n\n## m1\n\nso far\n\n_(stopped)_\n\n## You\n\ntwo\n"; got != want {
		t.Errorf("export =\n%s\nwant\n%s", got, want)
	}
	if _, err := f.svc.Export(bg, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Export(nope) = %v, want ErrNotFound", err)
	}
}

func TestUpdateRenamesAsUserAndChangesModel(t *testing.T) {
	f := newFixture(t, installed, answer)
	ref := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello"})

	title, model := "  Trip plans  ", "m2"
	chat, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Title: &title, Model: &model})
	if err != nil {
		t.Fatal(err)
	}
	if chat.Title != "Trip plans" || chat.TitleSource != "user" || chat.Model != "m2" {
		t.Errorf("chat = %q (%s) on %q, want Trip plans (user) on m2", chat.Title, chat.TitleSource, chat.Model)
	}

	for _, bad := range []string{"", "   "} {
		if _, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Title: &bad}); !errors.Is(err, run.ErrBadInput) {
			t.Errorf("Update(title %q) = %v, want ErrBadInput", bad, err)
		}
	}
	unknown := "nope"
	if _, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Model: &unknown}); !errors.Is(err, provider.ErrUnknownModel) {
		t.Errorf("Update(model nope) = %v, want ErrUnknownModel", err)
	}
	if _, _, err := f.svc.Update(bg, "missing", ChatChange{Title: &title}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Update(missing chat) = %v, want ErrNotFound", err)
	}
}

func TestUpdatePinsAndArchivesOneAtATimeAndPublishesNoContext(t *testing.T) {
	f := newFixture(t, installed, answer)
	ref := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello"})
	f.waitFor("run.finished", "run:"+ref.RunID)
	f.publishedContexts()

	yes, no := true, false
	steps := []struct {
		name             string
		change           ChatChange
		added            int // events appended
		pinned, archived bool
	}{
		{"pin", ChatChange{Pinned: &yes}, 1, true, false},
		{"pin again", ChatChange{Pinned: &yes}, 0, true, false},
		{"archive", ChatChange{Archived: &yes}, 1, false, true},
		{"pin an archived chat", ChatChange{Pinned: &yes}, 1, true, false},
		{"unpin", ChatChange{Pinned: &no}, 1, false, false},
	}
	for _, step := range steps {
		before := f.logLen()
		chat, _, err := f.svc.Update(bg, ref.ChatID, step.change)
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if n := f.logLen() - before; n != step.added {
			t.Errorf("%s: %d events appended, want %d", step.name, n, step.added)
		}
		if (chat.PinnedAt != 0) != step.pinned || (chat.ArchivedAt != 0) != step.archived {
			t.Errorf("%s: PinnedAt %d, ArchivedAt %d", step.name, chat.PinnedAt, chat.ArchivedAt)
		}
	}
	if p, a := f.countType("chat.pinned"), f.countType("chat.archived"); p != 3 || a != 1 {
		t.Errorf("%d chat.pinned and %d chat.archived, want 3 and 1", p, a)
	}

	title, before := "Trip", f.logLen()
	_, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Title: &title, Pinned: &yes, Archived: &yes})
	if !errors.Is(err, run.ErrBadInput) || f.logLen() != before {
		t.Errorf("both true = %v with %d events appended, want ErrBadInput and none", err, f.logLen()-before)
	}
	if n := f.publishedContexts(); n != 0 {
		t.Errorf("%d chat.context published, want none", n)
	}
}

func TestArchivingLeavesARunningAnswerRunning(t *testing.T) {
	f := newFixture(t, installed, providertest.Turn{Text: []string{"so far"}, Hang: true})
	ref := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello"})
	f.waitFor("message.delta", "run:"+ref.RunID)

	yes := true
	if _, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Archived: &yes}); err != nil {
		t.Fatal(err)
	}
	got, _, err := f.svc.Run(bg, ref.RunID)
	if err != nil || got.State != "running" {
		t.Errorf("run = %q, %v; want running", got.State, err)
	}
}

// seedProject writes a project named name.
func (f *fixture) seedProject(name string) string {
	f.t.Helper()
	id := store.NewID()
	f.write("project:"+id, event.ProjectCreated{Name: name})
	return id
}

func (f *fixture) chat(id string) store.ChatRow {
	f.t.Helper()
	chat, _, err := f.svc.Get(bg, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return chat
}

func TestUpdateMovesAChatToAProjectAndOut(t *testing.T) {
	f := newFixture(t, installed, answer)
	ref := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello"})
	f.waitFor("run.finished", "run:"+ref.RunID)
	trip, work := f.seedProject("Trip"), f.seedProject("Work")
	yes := true
	if _, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Pinned: &yes}); err != nil {
		t.Fatal(err)
	}
	pinnedAt := f.chat(ref.ChatID).PinnedAt
	f.publishedContexts()

	out := ""
	steps := []struct {
		name  string
		to    *string
		added int // events appended
	}{
		{"in", &trip, 1},
		{"again", &trip, 0},
		{"to another", &work, 1},
		{"out", &out, 1},
		{"out again", &out, 0},
		{"back in", &trip, 1},
	}
	for _, step := range steps {
		before := f.logLen()
		chat, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{ProjectID: step.to})
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if n := f.logLen() - before; n != step.added {
			t.Errorf("%s: %d events appended, want %d", step.name, n, step.added)
		}
		if chat.ProjectID != *step.to || chat.PinnedAt != pinnedAt || chat.ArchivedAt != 0 {
			t.Errorf("%s: chat = %+v, want project %q and the pin unchanged", step.name, chat, *step.to)
		}
	}

	title, unknown, was, before := "Renamed", "nope", f.chat(ref.ChatID).Title, f.logLen()
	_, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Title: &title, ProjectID: &unknown})
	if !errors.Is(err, ErrNoProject) || f.logLen() != before {
		t.Errorf("an unknown project = %v with %d events appended, want ErrNoProject and none", err, f.logLen()-before)
	}
	if chat := f.chat(ref.ChatID); chat.Title != was || chat.ProjectID != trip {
		t.Errorf("chat = %+v, want the title and project as they were", chat)
	}
	if n := f.publishedContexts(); n != 0 {
		t.Errorf("%d chat.context published, want none", n)
	}
}

func TestSendStartsAChatInAProject(t *testing.T) {
	f := newFixture(t, installed, answer)
	trip := f.seedProject("Trip")
	before := f.logLen()

	_, err := f.svc.Send(bg, SendInput{RequestID: "r0", Model: "m1", Text: "hello", ProjectID: "nope"})
	if !errors.Is(err, ErrNoProject) || f.logLen() != before {
		t.Errorf("an unknown project = %v with %d events appended, want ErrNoProject and none", err, f.logLen()-before)
	}

	ref := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello", ProjectID: trip})
	f.waitFor("run.finished", "run:"+ref.RunID)
	if got := f.chat(ref.ChatID).ProjectID; got != trip {
		t.Errorf("chat project = %q, want %q", got, trip)
	}
	for _, project := range []string{"nope", ""} {
		again := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello", ProjectID: project})
		if again.ChatID != ref.ChatID || again.RunID != ref.RunID {
			t.Errorf("the request again naming %q = %+v, want the first send's %+v", project, again, ref)
		}
	}
}

func TestMovingAChatLeavesARunningAnswerRunning(t *testing.T) {
	f := newFixture(t, installed, providertest.Turn{Text: []string{"so far"}, Hang: true})
	ref := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello"})
	f.waitFor("message.delta", "run:"+ref.RunID)

	id := f.seedProject("Trip")
	if chat, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{ProjectID: &id}); err != nil || chat.ProjectID != id {
		t.Fatalf("Update = %+v, %v; want the chat in the project", chat, err)
	}
	got, _, err := f.svc.Run(bg, ref.RunID)
	if err != nil || got.State != "running" {
		t.Errorf("run = %q, %v; want running", got.State, err)
	}
}

func TestDeleteStopsTheActiveRunThenRemovesTheChat(t *testing.T) {
	f := newFixture(t, installed, providertest.Turn{Text: []string{"so far"}, Hang: true})
	ref := f.send(SendInput{RequestID: "r1", Text: "hello"})
	select {
	case <-f.model.Started():
	case <-time.After(5 * time.Second):
		t.Fatal("the model was not asked")
	}

	if err := f.svc.Delete(bg, ref.ChatID); err != nil {
		t.Fatal(err)
	}
	seen := f.waitFor("chat.deleted", "system")
	stopped := false
	for _, e := range seen {
		if e.Type == "run.finished" && e.Stream == "run:"+ref.RunID {
			var fin event.RunFinished
			if err := json.Unmarshal(e.Data, &fin); err != nil {
				t.Fatal(err)
			}
			stopped = fin.State == "stopped"
		}
	}
	if !stopped {
		t.Error("the run did not finish stopped before chat.deleted")
	}
	if _, _, err := f.svc.Get(bg, ref.ChatID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Get after Delete = %v, want ErrNotFound", err)
	}
}

func TestContextOfAnUnknownChatIsErrNotFound(t *testing.T) {
	f := newFixture(t, installed)
	if _, err := f.svc.Context(bg, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v, want store.ErrNotFound", err)
	}
}

// retainedContext is the log's retained chat.context for chatID, as a client subscribing now would get it.
func (f *fixture) retainedContext(chatID string) (event.ChatContext, bool) {
	f.t.Helper()
	filter, err := event.ParseFilter("chat:" + chatID)
	if err != nil {
		f.t.Fatal(err)
	}
	retained, _, cancel := f.store.Log().Subscribe(filter)
	cancel()
	for _, e := range retained {
		if e.Type == "chat.context" {
			var c event.ChatContext
			if err := json.Unmarshal(e.Data, &c); err != nil {
				f.t.Fatal(err)
			}
			return c, true
		}
	}
	return event.ChatContext{}, false
}

// wantContext is Service.Context for chatID as the chat.context it publishes.
func (f *fixture) wantContext(chatID string) event.ChatContext {
	f.t.Helper()
	use, err := f.svc.Context(bg, chatID)
	if err != nil {
		f.t.Fatal(err)
	}
	return event.ChatContext{ChatID: chatID, Used: use.Used, Size: use.Size, Parts: event.ChatContextParts{
		System: use.Parts.System, Messages: use.Parts.Messages, MessageCount: use.Parts.MessageCount,
		Search: use.Parts.Search, Files: use.Parts.Files}}
}

// publishedContexts is how many chat.context events the fixture's subscription holds right now, read without waiting.
func (f *fixture) publishedContexts() int {
	n := 0
	for {
		select {
		case e := <-f.events:
			if e.Type == "chat.context" {
				n++
			}
		default:
			return n
		}
	}
}

func TestUpdateToAnotherModelPublishesTheChatsContext(t *testing.T) {
	f := newFixture(t, []provider.Model{{ID: "m1", Kind: provider.ModelChat, Context: 8192},
		{ID: "m2", Kind: provider.ModelChat, Context: 16384}}, answer)
	ref := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello"})
	f.waitFor("run.finished", "run:"+ref.RunID)

	model := "m2"
	if _, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Model: &model}); err != nil {
		t.Fatal(err)
	}
	got, ok := f.retainedContext(ref.ChatID)
	if want := f.wantContext(ref.ChatID); !ok || got != want || got.Size != 16384 {
		t.Errorf("retained %+v (%v), want %+v with size 16384", got, ok, want)
	}
}

func TestUpdateOfTheSameOptionsOrOnlyTheTitlePublishesNoContext(t *testing.T) {
	f := newFixture(t, installed, answer)
	ref := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello"})
	f.waitFor("run.finished", "run:"+ref.RunID)
	f.publishedContexts()

	options, title := f.chatOptions(ref.ChatID), "Trip"
	for name, c := range map[string]ChatChange{"same options": {Options: &options}, "title": {Title: &title}} {
		if _, _, err := f.svc.Update(bg, ref.ChatID, c); err != nil {
			t.Fatal(err)
		}
		if n := f.publishedContexts(); n != 0 {
			t.Errorf("%s: %d chat.context published, want none", name, n)
		}
	}
}

func TestBranchPublishesTheNewChatsContext(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	_, seqs := f.seedRun(src, "m1", runDone, seedInput(src, "one"), seedAnswer(src, "a1", false))

	id := f.branch(src, seqs[1])
	got, ok := f.retainedContext(id)
	if want := f.wantContext(id); !ok || got != want {
		t.Errorf("retained %+v (%v), want %+v", got, ok, want)
	}
}

func (f *fixture) chatOptions(chatID string) event.ChatOptions {
	f.t.Helper()
	chat, _, err := f.store.Chat(bg, chatID)
	if err != nil {
		f.t.Fatal(err)
	}
	return chat.Options
}

// logLen is how many events the log holds.
func (f *fixture) logLen() int {
	f.t.Helper()
	events, err := f.store.Log().Read(bg, 0, event.Filter{}, 1000)
	if err != nil {
		f.t.Fatal(err)
	}
	return len(events)
}

func (f *fixture) countType(typ string) int {
	f.t.Helper()
	events, err := f.store.Log().Read(bg, 0, event.Filter{}, 1000)
	if err != nil {
		f.t.Fatal(err)
	}
	n := 0
	for _, e := range events {
		if e.Type == typ {
			n++
		}
	}
	return n
}

func (f *fixture) setLastOptions(l LastOptions) {
	f.t.Helper()
	entry, err := f.cfg.Section(ID)
	if err != nil {
		f.t.Fatal(err)
	}
	value, _ := json.Marshal(Settings{LastOptions: &l})
	if _, err := f.cfg.Put(ID, entry.Rev, value); err != nil {
		f.t.Fatal(err)
	}
}

func TestUpdateWithOptionsAppendsThemOnceAndRemembersThemWithoutInstructions(t *testing.T) {
	f := newFixture(t, installed, answer)
	ref := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello"})
	f.waitFor("run.finished", "run:"+ref.RunID)

	want := event.ChatOptions{Thinking: false, Effort: "high", Preset: "precise", Instructions: "Be brief.", Search: true}
	first := f.countType("chat.options") // the first chat's own options, search on
	chat, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Options: &want})
	if err != nil {
		t.Fatal(err)
	}
	if chat.Options != want || f.countType("chat.options") != first+1 {
		t.Fatalf("options = %+v, chat.options events = %d", chat.Options, f.countType("chat.options"))
	}
	last := config.Get[Settings](f.cfg, ID).LastOptions
	if last == nil || *last != (LastOptions{Thinking: false, Effort: "high", Preset: "precise", Search: true}) {
		t.Errorf("lastOptions = %+v", last)
	}

	before := f.logLen()
	if _, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Options: &want}); err != nil {
		t.Fatal(err)
	}
	if got := f.logLen(); got != before {
		t.Errorf("the same options again grew the log from %d to %d", before, got)
	}
}

func TestUpdateWithBadOptionsAppendsNothing(t *testing.T) {
	f := newFixture(t, installed, answer)
	ref := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello"})
	f.waitFor("run.finished", "run:"+ref.RunID)
	before := f.logLen()

	good := event.DefaultChatOptions()
	for name, tc := range map[string]struct {
		mutate func(*event.ChatOptions)
		want   string
	}{
		"instructions too long": {func(o *event.ChatOptions) { o.Instructions = strings.Repeat("x", 4001) },
			"options: instructions must be at most 4,000 characters"},
		"effort extreme": {func(o *event.ChatOptions) { o.Effort = "extreme" }, "options: effort must be low, medium, high, xhigh or max"},
		"preset wild":    {func(o *event.ChatOptions) { o.Preset = "wild" }, "options: preset must be default, precise, creative or custom"},
		"persona with a space": {func(o *event.ChatOptions) { o.Persona = "code reviewer" },
			"options: persona isn't a prompt's name"},
	} {
		o := good
		tc.mutate(&o)
		if _, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Options: &o}); !errors.Is(err, ErrBadOptions) || err.Error() != tc.want {
			t.Errorf("%s: Update = %v, want %q", name, err, tc.want)
		}
	}
	ranges := []struct {
		field        string
		set          func(*event.ChatSampling, float64)
		lo, hi       float64
		below, above float64
		msg          string
	}{
		{"temperature", func(s *event.ChatSampling, v float64) { s.Temperature = &v }, 0, 2, -0.1, 2.1, "temperature must be between 0 and 2"},
		{"topP", func(s *event.ChatSampling, v float64) { s.TopP = &v }, 0, 1, -0.1, 1.1, "topP must be between 0 and 1"},
		{"minP", func(s *event.ChatSampling, v float64) { s.MinP = &v }, 0, 1, -0.1, 1.1, "minP must be between 0 and 1"},
		{"topK", func(s *event.ChatSampling, v float64) { k := int(v); s.TopK = &k }, 0, 200, -1, 201, "topK must be between 0 and 200"},
		{"repeatPenalty", func(s *event.ChatSampling, v float64) { s.RepeatPenalty = &v }, 1, 2, 0.9, 2.1, "repeatPenalty must be between 1 and 2"},
		{"maxTokens", func(s *event.ChatSampling, v float64) { k := int(v); s.MaxTokens = &k }, 16, 32768, 15, 32769, "maxTokens must be between 16 and 32768"},
		{"seed", func(s *event.ChatSampling, v float64) { k := int64(v); s.Seed = &k }, 0, 4294967295, -1, 4294967296, "seed must be between 0 and 4294967295"},
	}
	for _, tc := range ranges {
		for _, v := range []float64{tc.below, tc.above} {
			o := good
			o.Preset, o.Sampling = "custom", &event.ChatSampling{}
			tc.set(o.Sampling, v)
			_, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Options: &o})
			if !errors.Is(err, ErrBadOptions) || err.Error() != "options: "+tc.msg {
				t.Errorf("%s %v: Update = %v, want %q", tc.field, v, err, "options: "+tc.msg)
			}
		}
	}
	o := good
	o.Preset, o.Sampling = "custom", &event.ChatSampling{Temperature: ptr(3.0), TopP: ptr(2.0)}
	if _, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Options: &o}); err == nil || err.Error() != "options: temperature must be between 0 and 2" {
		t.Errorf("two fields out of range: %v, want the first", err)
	}
	if got := f.logLen(); got != before {
		t.Errorf("log grew from %d to %d", before, got)
	}

	// The ends of each range are accepted (and do append, so this comes last).
	for _, tc := range ranges {
		for _, v := range []float64{tc.lo, tc.hi} {
			o := good
			o.Preset, o.Sampling = "custom", &event.ChatSampling{}
			tc.set(o.Sampling, v)
			if _, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Options: &o}); err != nil {
				t.Errorf("%s %v: Update = %v, want it accepted", tc.field, v, err)
			}
		}
	}
}

func TestOptionsInstructionsAreStoredTrimmed(t *testing.T) {
	f := newFixture(t, installed, answer)
	ref := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello"})
	f.waitFor("run.finished", "run:"+ref.RunID)

	o := event.DefaultChatOptions()
	o.Instructions = "  Be brief.  "
	chat, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Options: &o})
	if err != nil {
		t.Fatal(err)
	}
	if chat.Options.Instructions != "Be brief." {
		t.Errorf("instructions = %q", chat.Options.Instructions)
	}
}

func TestAPersonaThatDoesntExistIsKeptAndSurvivesAModelChange(t *testing.T) {
	f := newFixture(t, installed, answer)
	ref := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello"})
	f.waitFor("run.finished", "run:"+ref.RunID)

	o := event.DefaultChatOptions()
	o.Persona = " reviewer "
	chat, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Options: &o})
	if err != nil {
		t.Fatal(err)
	}
	if chat.Options.Persona != "reviewer" {
		t.Errorf("persona = %q, want reviewer", chat.Options.Persona)
	}
	m2 := "m2"
	chat, _, err = f.svc.Update(bg, ref.ChatID, ChatChange{Model: &m2})
	if err != nil {
		t.Fatal(err)
	}
	if chat.Model != "m2" || chat.Options.Persona != "reviewer" {
		t.Errorf("after a model change: model %q, persona %q", chat.Model, chat.Options.Persona)
	}
}

func TestANewChatStartsWithoutAPersona(t *testing.T) {
	f := newFixture(t, installed, answer)
	o := event.DefaultChatOptions()
	o.Persona = "reviewer"
	first := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello", Options: &o})
	f.waitFor("run.finished", "run:"+first.RunID)
	if got := f.chatOptions(first.ChatID).Persona; got != "reviewer" {
		t.Fatalf("the first chat's persona = %q, want reviewer", got)
	}

	next := f.send(SendInput{RequestID: "r2", Model: "m1", Text: "hello"})
	if got := f.chatOptions(next.ChatID).Persona; got != "" {
		t.Errorf("a new chat's persona = %q, want none", got)
	}
	f.waitFor("run.finished", "run:"+next.RunID)
}

func TestARenamedPersonaStaysWithItsChats(t *testing.T) {
	f := newFixture(t, installed)
	seed := func(persona string, more ...event.Payload) string {
		id := f.seedChat(persona)
		f.seedRun(id, "m1", runDone, seedInput(id, "one"), seedAnswer(id, "a1", false))
		o := event.ChatOptions{Effort: "high", Preset: "precise", Persona: persona}
		f.write("chat:"+id, append([]event.Payload{o}, more...)...)
		return id
	}
	using := seed("old")
	archived := seed("old", event.ChatArchived{Archived: true})
	other := seed("other")
	temporary := store.NewID()
	f.write("chat:"+temporary, event.ChatCreated{Model: "m1", Profile: "chat", Temporary: true},
		event.ChatOptions{Effort: "high", Preset: "precise", Persona: "old"})
	updated := func() (at []int64) {
		for _, id := range []string{using, archived, other, temporary} {
			at = append(at, f.chat(id).UpdatedAt)
		}
		return at
	}
	before, events := updated(), f.countType("chat.options")
	lastOptions := config.Get[Settings](f.cfg, ID).LastOptions

	f.svc.RenamePersona(bg, "old", "new")

	if got := f.countType("chat.options") - events; got != 3 {
		t.Errorf("%d chat.options events, want 3", got)
	}
	for id, persona := range map[string]string{using: "new", archived: "new", other: "other", temporary: "new"} {
		want := event.ChatOptions{Effort: "high", Preset: "precise", Persona: persona}
		if got := f.chatOptions(id); got != want {
			t.Errorf("options = %+v, want %+v", got, want)
		}
	}
	if got := updated(); !slices.Equal(got, before) {
		t.Errorf("updatedAt = %v, want %v", got, before)
	}
	if got := config.Get[Settings](f.cfg, ID).LastOptions; got != lastOptions {
		t.Errorf("lastOptions = %+v, want it untouched", got)
	}
}

func TestASendThatAsksForASearchLeavesTheOptions(t *testing.T) {
	f := newFixture(t, installed, answer, answer)
	options := event.DefaultChatOptions() // search off
	ref := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello", Options: &options})
	f.waitFor("run.finished", "run:"+ref.RunID)
	before, last := f.chatOptions(ref.ChatID), *config.Get[Settings](f.cfg, ID).LastOptions

	again := f.send(SendInput{RequestID: "r2", ChatID: ref.ChatID, Text: "look it up", Search: "always"})
	f.waitFor("run.finished", "run:"+again.RunID)

	if got := f.chatOptions(ref.ChatID); got != before {
		t.Errorf("options = %+v, want %+v", got, before)
	}
	if got := *config.Get[Settings](f.cfg, ID).LastOptions; got != last {
		t.Errorf("lastOptions = %+v, want %+v", got, last)
	}
}

func TestNewChatSentWithOptionsStartsWithThemAndRemembersThem(t *testing.T) {
	f := newFixture(t, installed, answer)
	want := event.ChatOptions{Thinking: false, Effort: "low", Preset: "creative", Instructions: "Be brief."}
	ref := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello", Options: &want})
	if got := f.chatOptions(ref.ChatID); got != want {
		t.Errorf("options = %+v, want %+v", got, want)
	}
	last := config.Get[Settings](f.cfg, ID).LastOptions
	if last == nil || *last != (LastOptions{Thinking: false, Effort: "low", Preset: "creative"}) {
		t.Errorf("lastOptions = %+v", last)
	}

	// The first run still appends events until it finishes.
	f.waitFor("run.finished", "run:"+ref.RunID)
	bad := event.ChatOptions{Effort: "extreme", Preset: "default"}
	before := f.logLen()
	if _, err := f.svc.Send(bg, SendInput{RequestID: "r2", Text: "x", Options: &bad}); !errors.Is(err, ErrBadOptions) {
		t.Errorf("Send(bad options) = %v, want ErrBadOptions", err)
	}
	if got := f.logLen(); got != before {
		t.Errorf("a refused send grew the log from %d to %d", before, got)
	}
}

func TestStyleIsRememberedPerModel(t *testing.T) {
	f := newFixture(t, installed, answer)
	custom := event.ChatOptions{Thinking: true, Effort: "medium", Preset: "custom", Sampling: &event.ChatSampling{Temperature: ptr(0.4)}}
	ref := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello", Options: &custom})
	f.waitFor("run.finished", "run:"+ref.RunID)

	update := func(c ChatChange, want event.ChatOptions) {
		t.Helper()
		chat, _, err := f.svc.Update(bg, ref.ChatID, c)
		if err != nil {
			t.Fatal(err)
		}
		if !chat.Options.Equal(want) {
			t.Errorf("options = %+v, want %+v", chat.Options, want)
		}
	}
	m1, m2 := "m1", "m2"
	plain := event.ChatOptions{Thinking: true, Effort: "medium", Preset: "default"}
	update(ChatChange{Model: &m2}, plain) // never chosen for m2: neither the preset nor the sampling comes along
	precise := plain
	precise.Preset = "precise"
	update(ChatChange{Options: &precise}, precise)
	update(ChatChange{Model: &m1}, custom)
	update(ChatChange{Model: &m2}, precise)

	// A new chat takes its model's, whatever the last chat used.
	made := f.send(SendInput{RequestID: "r2", Model: "m1", Text: "hello"})
	if got := f.chatOptions(made.ChatID); !got.Equal(custom) {
		t.Errorf("a new chat on m1 has %+v, want %+v", got, custom)
	}
	f.waitFor("run.finished", "run:"+made.RunID)

	// A changed effort leaves the style last chosen for the model.
	update(ChatChange{Model: &m1}, custom)
	creative := plain
	creative.Preset = "creative"
	update(ChatChange{Options: &creative}, creative)
	high := custom
	high.Effort = "high"
	if _, _, err := f.svc.Update(bg, made.ChatID, ChatChange{Options: &high}); err != nil {
		t.Fatal(err)
	}
	if got := config.Get[Settings](f.cfg, ID); got.Styles["m1"].Preset != "creative" || got.Efforts["m1"] != "high" {
		t.Errorf("styles = %v, efforts = %v", got.Styles, got.Efforts)
	}
}

func TestEffortIsRememberedPerModel(t *testing.T) {
	f := newFixture(t, installed, answer)
	high := event.ChatOptions{Thinking: true, Effort: "high", Preset: "default"}
	ref := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello", Options: &high})
	f.waitFor("run.finished", "run:"+ref.RunID)

	update := func(c ChatChange, want string) {
		t.Helper()
		chat, _, err := f.svc.Update(bg, ref.ChatID, c)
		if err != nil {
			t.Fatal(err)
		}
		if chat.Options.Effort != want {
			t.Errorf("effort = %q, want %q", chat.Options.Effort, want)
		}
	}
	m1, m2 := "m1", "m2"
	update(ChatChange{Model: &m2}, "medium") // never chosen for m2
	low := high
	low.Effort = "low"
	update(ChatChange{Options: &low}, "low")
	update(ChatChange{Model: &m1}, "high")
	update(ChatChange{Model: &m2}, "low")

	// A new chat takes its model's, whatever the last chat used.
	made := f.send(SendInput{RequestID: "r2", Model: "m1", Text: "hello"})
	if got := f.chatOptions(made.ChatID).Effort; got != "high" {
		t.Errorf("a new chat on m1 has effort %q, want high", got)
	}
	f.waitFor("run.finished", "run:"+made.RunID)

	// Another option changed in a chat leaves the model's effort as it was last chosen.
	xhigh := high
	xhigh.Effort = "xhigh"
	if _, _, err := f.svc.Update(bg, made.ChatID, ChatChange{Options: &xhigh}); err != nil {
		t.Fatal(err)
	}
	update(ChatChange{Model: &m1}, "xhigh")
	update(ChatChange{Options: &high}, "high")
	xhigh.Preset = "precise"
	if _, _, err := f.svc.Update(bg, made.ChatID, ChatChange{Options: &xhigh}); err != nil {
		t.Fatal(err)
	}
	if got := config.Get[Settings](f.cfg, ID).Efforts; got["m1"] != "high" || got["m2"] != "low" {
		t.Errorf("efforts = %v", got)
	}
}

func TestNewChatWithoutOptionsStartsFromLastOptionsOrSearchesTheWeb(t *testing.T) {
	f := newFixture(t, installed, answer)
	f.setLastOptions(LastOptions{Thinking: false, Effort: "low", Preset: "creative"})
	ref := f.send(SendInput{RequestID: "r1", Text: "hello"})
	want := event.ChatOptions{Thinking: false, Effort: "medium", Preset: "default"} // effort and style are the model's
	if got := f.chatOptions(ref.ChatID); got != want {
		t.Errorf("options = %+v, want %+v", got, want)
	}

	s := newFixture(t, installed, answer)
	s.setLastOptions(LastOptions{Thinking: true, Effort: "medium", Preset: "default", Search: true})
	ref = s.send(SendInput{RequestID: "r1", Text: "hello"})
	if got := s.chatOptions(ref.ChatID); !got.Search {
		t.Errorf("options = %+v, want search from lastOptions", got)
	}

	g := newFixture(t, installed, answer)
	ref = g.send(SendInput{RequestID: "r1", Text: "hello"})
	firstChat := event.DefaultChatOptions()
	firstChat.Search = true
	if got := g.chatOptions(ref.ChatID); got != firstChat {
		t.Errorf("options = %+v, want the defaults with search on", got)
	}
}

// write appends ps to stream straight to the log.
func (f *fixture) write(stream string, ps ...event.Payload) []event.Event {
	f.t.Helper()
	events, err := f.store.Log().Append(bg, stream, ps...)
	if err != nil {
		f.t.Fatal(err)
	}
	return events
}

// seedChat writes a chat on m1 with the chat profile, titled title by the user.
func (f *fixture) seedChat(title string) string {
	f.t.Helper()
	id := store.NewID()
	f.write("chat:"+id, event.ChatCreated{Model: "m1", Profile: "chat"}, event.ChatTitled{Title: title, Source: "user"})
	return id
}

// seedRun writes a run of chatID on model: run.queued (origin user), ps, then end with its ChatID set; an end with
// no State leaves the run open. seqs[i] is ps[i]'s seq.
func (f *fixture) seedRun(chatID, model string, end event.RunFinished, ps ...event.Payload) (runID string, seqs []int64) {
	f.t.Helper()
	runID = store.NewID()
	f.write("run:"+runID, event.RunQueued{ChatID: chatID, Profile: "chat", Model: model, Origin: "user", RequestID: runID})
	for _, e := range f.write("run:"+runID, ps...) {
		seqs = append(seqs, e.Seq)
	}
	if end.State != "" {
		end.ChatID = chatID
		f.write("run:"+runID, end)
	}
	return runID, seqs
}

var (
	runDone    = event.RunFinished{State: "done"}
	runStopped = event.RunFinished{State: "stopped"}
	runFailed  = event.RunFinished{State: "failed", Error: &event.RunError{Code: "backend_failed", Message: "lost"}}
)

func seedInput(chatID, text string, quotes ...event.Quote) event.InputReceived {
	return event.InputReceived{ChatID: chatID, Text: text, Quotes: quotes, RequestID: store.NewID()}
}

func seedAnswer(chatID, text string, partial bool) event.MessageCompleted {
	return event.MessageCompleted{ChatID: chatID, Parts: []event.MessagePart{{Kind: "text", Text: text}},
		Partial: partial, Model: "m1",
		Stats: event.MessageStats{PromptTokens: 40 + len(text), AnswerTokens: 5, Exact: true, DurationMs: 900}}
}

func (f *fixture) branch(chatID string, seq int64) string {
	f.t.Helper()
	id, _, err := f.svc.Branch(bg, chatID, seq)
	if err != nil {
		f.t.Fatalf("Branch(%d): %v", seq, err)
	}
	return id
}

func (f *fixture) transcript(chatID string) ([]store.MessageRow, []store.RunRow) {
	f.t.Helper()
	msgs, runs, _, err := f.svc.Transcript(bg, chatID)
	if err != nil {
		f.t.Fatal(err)
	}
	return msgs, runs
}

// messageViews is what a branch copies of each message, with the place of its run in runs.
func messageViews(msgs []store.MessageRow, runs []store.RunRow) []string {
	var out []string
	for _, m := range msgs {
		ri := slices.IndexFunc(runs, func(r store.RunRow) bool { return r.ID == m.RunID })
		stats := string(m.Stats)
		if m.Role == "summary" {
			stats = "" // its firstKeptSeq is remapped
		}
		out = append(out, strconv.Itoa(ri)+" "+m.Role+" "+string(m.Parts)+" "+stats+" partial="+
			strconv.FormatBool(m.Partial)+" failed="+strconv.FormatBool(m.Failed)+" retracted="+
			strconv.FormatBool(m.Retracted))
	}
	return out
}

func TestBranchCopiesEachRunUpToTheAnswerAndLeavesTheSource(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	f.seedRun(src, "m1", runDone, seedInput(src, "one", event.Quote{Text: "q", Reply: "r"}), seedAnswer(src, "a1", false))
	_, seqs := f.seedRun(src, "m2", runDone, seedInput(src, "two"), seedAnswer(src, "a2", false))
	f.seedRun(src, "m1", runDone, seedInput(src, "three"), seedAnswer(src, "a3", false))
	srcMsgs, srcRuns := f.transcript(src)

	id, last, err := f.svc.Branch(bg, src, seqs[1])
	if err != nil {
		t.Fatal(err)
	}

	if info, _ := f.store.Log().Info(bg); last != info.Head {
		t.Errorf("last = %d, want the head %d", last, info.Head)
	}
	msgs, runs := f.transcript(id)
	if len(runs) != 2 {
		t.Fatalf("runs = %+v, want 2", runs)
	}
	for i, r := range runs {
		if r.Origin != "branch" || r.Model != srcRuns[i].Model || r.State != "done" || r.Action != "ask" {
			t.Errorf("run %d = %+v, want origin branch, model %s, done", i, r, srcRuns[i].Model)
		}
	}
	if got, want := messageViews(msgs, runs), messageViews(srcMsgs[:4], srcRuns); !slices.Equal(got, want) {
		t.Errorf("messages =\n%v\nwant\n%v", got, want)
	}
	afterMsgs, afterRuns := f.transcript(src)
	if !reflect.DeepEqual(afterMsgs, srcMsgs) || !reflect.DeepEqual(afterRuns, srcRuns) {
		t.Error("the source's transcript changed")
	}
}

func TestBranchIsAUserTitledCopyOfTheChatThatNamesItsSource(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	opts := event.ChatOptions{Thinking: false, Effort: "high", Preset: "precise", Instructions: "Be brief.", Persona: "reviewer"}
	f.write("chat:"+src, event.ChatModel{Model: "m2"}, opts)
	_, seqs := f.seedRun(src, "m2", runDone, seedInput(src, "one"), seedAnswer(src, "a1", false))

	id := f.branch(src, seqs[1])

	chat, _, err := f.svc.Get(bg, id)
	if err != nil {
		t.Fatal(err)
	}
	if chat.Title != "Trip (branch)" || chat.TitleSource != "user" || chat.Options != opts || chat.Model != "m2" ||
		chat.Profile != "chat" {
		t.Errorf("chat = %+v", chat)
	}
	if chat.BranchedFrom != src || chat.BranchedFromTitle == nil || *chat.BranchedFromTitle != "Trip" {
		t.Errorf("branched from %q, %v; want %q, Trip", chat.BranchedFrom, chat.BranchedFromTitle, src)
	}
	events, _ := f.store.Log().Read(bg, 0, event.Filter{Streams: []string{"chat:" + id}}, 100)
	for _, e := range events {
		if e.Type == "chat.model" {
			t.Error("the branch has a chat.model")
		}
	}
}

func TestABranchIsNeitherPinnedNorArchived(t *testing.T) {
	for name, mark := range map[string]event.Payload{
		"pinned source":   event.ChatPinned{Pinned: true},
		"archived source": event.ChatArchived{Archived: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, installed)
			src := f.seedChat("Trip")
			_, seqs := f.seedRun(src, "m1", runDone, seedInput(src, "one"), seedAnswer(src, "a1", false))
			f.write("chat:"+src, mark)
			before, _, err := f.svc.Get(bg, src)
			if err != nil {
				t.Fatal(err)
			}

			branch, _, err := f.svc.Get(bg, f.branch(src, seqs[1]))
			if err != nil {
				t.Fatal(err)
			}
			if branch.PinnedAt != 0 || branch.ArchivedAt != 0 {
				t.Errorf("branch PinnedAt %d, ArchivedAt %d, want 0, 0", branch.PinnedAt, branch.ArchivedAt)
			}
			after, _, err := f.svc.Get(bg, src)
			if err != nil {
				t.Fatal(err)
			}
			if after.PinnedAt != before.PinnedAt || after.ArchivedAt != before.ArchivedAt ||
				before.PinnedAt+before.ArchivedAt == 0 {
				t.Errorf("source PinnedAt %d, ArchivedAt %d, want %d, %d", after.PinnedAt, after.ArchivedAt,
					before.PinnedAt, before.ArchivedAt)
			}
		})
	}
}

func TestBranchOfALongTitleStaysWithin200Runes(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat(strings.Repeat("é", 200))
	_, seqs := f.seedRun(src, "m1", runDone, seedInput(src, "one"), seedAnswer(src, "a1", false))

	chat, _, _ := f.svc.Get(bg, f.branch(src, seqs[1]))

	if n := utf8.RuneCountInString(chat.Title); n != 200 || !strings.HasSuffix(chat.Title, " (branch)") {
		t.Errorf("title %q has %d runes, want 200 ending in (branch)", chat.Title, n)
	}
}

func TestBranchTitleCountsUp(t *testing.T) {
	for in, want := range map[string]string{
		"Trip":             "Trip (branch)",
		"Trip (branch)":    "Trip (branch 2)",
		"Trip (branch 2)":  "Trip (branch 3)",
		"Trip (branch 9)":  "Trip (branch 10)",
		"Trip (branch)  ":  "Trip (branch 2)",
		"Trip (branch 02)": "Trip (branch 02) (branch)",
		"Trip (branchy)":   "Trip (branchy) (branch)",
		"":                 "Branch",
		"(branch)":         "(branch) (branch)",
	} {
		if got := branchTitle(in); got != want {
			t.Errorf("branchTitle(%q) = %q, want %q", in, got, want)
		}
	}
	got := branchTitle(strings.Repeat("é", 189) + " (branch 7)")
	if n := utf8.RuneCountInString(got); n != 200 || !strings.HasSuffix(got, " (branch 8)") {
		t.Errorf("a long counted title has %d runes, ends %q", n, got[len(got)-11:])
	}
	long := branchTitle(strings.Repeat("é", 200))
	if n := utf8.RuneCountInString(long); n != 200 {
		t.Errorf("a long title has %d runes", n)
	}
}

func TestBranchingABranchCountsUpItsTitle(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	_, seqs := f.seedRun(src, "m1", runDone, seedInput(src, "one"), seedAnswer(src, "a1", false))
	first := f.branch(src, seqs[1])
	msgs, _ := f.transcript(first)

	second := f.branch(first, msgs[len(msgs)-1].Seq)

	if chat, _, err := f.svc.Get(bg, second); err != nil || chat.Title != "Trip (branch 2)" {
		t.Errorf("title = %q, %v; want Trip (branch 2)", chat.Title, err)
	}
}

func TestBranchLeavesOutARetractedRun(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	f.seedRun(src, "m1", runDone, seedInput(src, "one"), seedAnswer(src, "a1", false))
	gone, _ := f.seedRun(src, "m1", runDone, seedInput(src, "two"), seedAnswer(src, "a2", false))
	f.write("chat:"+src, event.TurnRetracted{RunID: gone})
	_, seqs := f.seedRun(src, "m1", runDone, seedInput(src, "three"), seedAnswer(src, "a3", false))

	msgs, runs := f.transcript(f.branch(src, seqs[1]))

	var texts []string
	for _, m := range msgs {
		texts = append(texts, string(m.Parts))
	}
	if len(runs) != 2 || len(msgs) != 4 || !strings.Contains(texts[2], "three") {
		t.Errorf("runs %d, messages %v; want the first and third run", len(runs), texts)
	}
}

func TestBranchCopiesStoppedAndFailedRunsWithTheirEnds(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	f.seedRun(src, "m1", runStopped, seedInput(src, "one"), seedAnswer(src, "half", true))
	f.seedRun(src, "m1", runFailed, seedInput(src, "two"), seedAnswer(src, "cut", true))
	_, seqs := f.seedRun(src, "m1", runDone, seedInput(src, "three"), seedAnswer(src, "a3", false))
	srcMsgs, srcRuns := f.transcript(src)

	msgs, runs := f.transcript(f.branch(src, seqs[1]))

	if len(runs) != 3 || runs[0].State != "stopped" || runs[1].State != "failed" ||
		runs[1].ErrorCode != "backend_failed" || runs[1].ErrorMessage != "lost" || runs[2].State != "done" {
		t.Fatalf("runs = %+v", runs)
	}
	if !msgs[3].Failed || msgs[1].Failed || !msgs[1].Partial {
		t.Errorf("stopped answer %+v, failed answer %+v", msgs[1], msgs[3])
	}
	if got, want := messageViews(msgs, runs), messageViews(srcMsgs, srcRuns); !slices.Equal(got, want) {
		t.Errorf("messages =\n%v\nwant\n%v", got, want)
	}
}

func TestBranchCopiesTheRunHoldingTheAnswerOnlyUpToItAndEndsItDone(t *testing.T) {
	for name, end := range map[string]event.RunFinished{"open": {}, "failed": runFailed} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, installed)
			src := f.seedChat("Trip")
			_, seqs := f.seedRun(src, "m1", end, seedInput(src, "one"), seedAnswer(src, "a1", false),
				seedInput(src, "two"), seedAnswer(src, "cut", true))

			msgs, runs := f.transcript(f.branch(src, seqs[1]))

			if len(runs) != 1 || runs[0].State != "done" || runs[0].ErrorCode != "" {
				t.Fatalf("runs = %+v, want one done", runs)
			}
			if len(msgs) != 2 || msgs[0].Role != "user" || msgs[1].Role != "assistant" || msgs[1].Partial {
				t.Errorf("messages = %+v, want the input and its answer", msgs)
			}
		})
	}
}

func TestBranchCopiesASummaryWithItsKeptMessageAndTheSameContext(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	f.seedRun(src, "m1", runDone, seedInput(src, "one "+strings.Repeat("word ", 200)), seedAnswer(src, "a1", false))
	_, kept := f.seedRun(src, "m1", runDone, seedInput(src, "two"), seedAnswer(src, "a2", false))
	compact := store.NewID()
	f.write("run:"+compact,
		event.RunQueued{ChatID: src, Profile: "chat", Model: "m1", Origin: "user", RequestID: compact, Action: "compact"},
		event.CompactionCompleted{ChatID: src, Summary: "they said one", FirstKeptSeq: kept[0], TokensBefore: 300,
			TokensAfter: 40},
		event.RunFinished{ChatID: src, State: "done"})
	_, seqs := f.seedRun(src, "m1", runDone, seedInput(src, "three"), seedAnswer(src, "a3", false))

	id := f.branch(src, seqs[1])

	msgs, runs := f.transcript(id)
	if len(runs) != 4 || runs[2].Action != "compact" || msgs[4].Role != "summary" {
		t.Fatalf("runs = %+v", runs)
	}
	var stats struct {
		FirstKeptSeq              int64
		TokensBefore, TokensAfter int
	}
	if err := json.Unmarshal(msgs[4].Stats, &stats); err != nil {
		t.Fatal(err)
	}
	if stats.FirstKeptSeq != msgs[2].Seq || stats.TokensBefore != 300 || stats.TokensAfter != 40 {
		t.Errorf("summary stats = %+v, want firstKeptSeq %d", stats, msgs[2].Seq)
	}
	want, err := f.svc.Context(bg, src)
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.Context(bg, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Used != want.Used || got.Parts.MessageCount != want.Parts.MessageCount || want.Parts.MessageCount != 4 {
		t.Errorf("branch context %+v, source %+v", got, want)
	}
}

func TestBranchCopiesNoCompactRowAndStillRemapsTheSummary(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	f.seedRun(src, "m1", runDone, seedInput(src, "one"), seedAnswer(src, "a1", false))
	_, kept := f.seedRun(src, "m1", runDone, seedInput(src, "two"), seedAnswer(src, "a2", false))
	compact := store.NewID()
	f.write("run:"+compact,
		event.RunQueued{ChatID: src, Profile: "chat", Model: "m1", Origin: "user", RequestID: compact, Action: "compact"})
	req := f.write("run:"+compact, event.CompactRequested{ChatID: src, Focus: "dates"})[0]
	f.write("run:"+compact,
		event.CompactionCompleted{ChatID: src, Summary: "they said one", FirstKeptSeq: kept[0], TokensBefore: 300,
			TokensAfter: 40, RequestSeq: req.Seq, Focus: "dates"},
		event.RunFinished{ChatID: src, State: "done"})
	_, seqs := f.seedRun(src, "m1", runDone, seedInput(src, "three"), seedAnswer(src, "a3", false))

	if msgs, _ := f.transcript(src); !slices.ContainsFunc(msgs, func(m store.MessageRow) bool { return m.Role == "compact" }) {
		t.Fatal("the source has no compact row")
	}
	msgs, _ := f.transcript(f.branch(src, seqs[1]))

	var roles []string
	for _, m := range msgs {
		roles = append(roles, m.Role)
	}
	if want := []string{"user", "assistant", "user", "assistant", "summary", "user", "assistant"}; !slices.Equal(roles, want) {
		t.Fatalf("roles = %v, want %v", roles, want)
	}
	var stats struct{ FirstKeptSeq int64 }
	if err := json.Unmarshal(msgs[4].Stats, &stats); err != nil {
		t.Fatal(err)
	}
	if stats.FirstKeptSeq != msgs[2].Seq {
		t.Errorf("firstKeptSeq = %d, want %d", stats.FirstKeptSeq, msgs[2].Seq)
	}
}

func TestExportLeavesOutCompactRows(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	f.seedRun(src, "m1", runDone, seedInput(src, "one"), seedAnswer(src, "a1", false))
	compact := store.NewID()
	f.write("run:"+compact,
		event.RunQueued{ChatID: src, Profile: "chat", Model: "m1", Origin: "user", RequestID: compact, Action: "compact"},
		event.CompactRequested{ChatID: src, Focus: "secretfocus"}, event.RunFinished{ChatID: src, State: "done"})

	got, err := f.svc.Export(bg, src)
	if err != nil {
		t.Fatal(err)
	}
	if want := "# Trip\n\n## You\n\none\n\n## m1\n\na1\n"; got != want {
		t.Errorf("export =\n%s\nwant\n%s", got, want)
	}
}

// searchedAnswer is seedAnswer with a search part first, as a searched answer is stored.
func searchedAnswer(chatID, text string) event.MessageCompleted {
	a := seedAnswer(chatID, text, false)
	ws := &event.WebSearch{Queries: []string{"q"}, Sources: []event.SearchSource{{N: 1, Title: "T", URL: "https://t.example/", Snippet: "s"}}}
	a.Parts = append([]event.MessagePart{{Kind: "search", Search: ws}}, a.Parts...)
	return a
}

func TestExportListsAnAnswersWebSources(t *testing.T) {
	source := func(n int, title, url string) event.SearchSource {
		return event.SearchSource{N: n, Title: title, URL: url, Snippet: "secretsnippet"}
	}
	const plain = "# Trip\n\n## You\n\none\n\n## m1\n\na1\n"
	listed := func(lines string) string { return plain + "\nSources:\n\n" + lines + "\n" }
	one := []event.SearchSource{source(1, "T", "https://t.example/")}

	for _, tt := range []struct {
		name    string
		search  *event.WebSearch // nil = the answer has no search part
		partial bool
		want    string
	}{
		{name: "no search", want: plain},
		{name: "numbered by each source's n", search: &event.WebSearch{Sources: []event.SearchSource{
			source(1, "First", "https://a.example/"), source(3, "Third", "https://c.example/")}},
			want: listed("1. [First](https://a.example/)\n3. [Third](https://c.example/)")},
		{name: "linked answer", search: &event.WebSearch{Sources: one, Linked: true},
			want: listed("1. [T](https://t.example/)")},
		{name: "brackets and backslashes in a title", search: &event.WebSearch{Sources: []event.SearchSource{
			source(1, `a [b] c\d`, "https://t.example/")}},
			want: listed(`1. [a \[b\] c\\d](https://t.example/)`)},
		{name: "title over two lines", search: &event.WebSearch{Sources: []event.SearchSource{source(1, "a\n  b", "https://t.example/")}},
			want: listed("1. [a b](https://t.example/)")},
		{name: "empty title", search: &event.WebSearch{Sources: []event.SearchSource{source(1, "", "https://t.example/[x]")}},
			want: listed(`1. [https://t.example/\[x\]](https://t.example/[x])`)},
		{name: "address with a space", search: &event.WebSearch{Sources: []event.SearchSource{source(1, "T", "https://t.example/a b")}},
			want: listed("1. [T](<https://t.example/a b>)")},
		{name: "address with an opening parenthesis", search: &event.WebSearch{Sources: []event.SearchSource{source(1, "T", "https://t.example/a(b")}},
			want: listed("1. [T](<https://t.example/a(b>)")},
		{name: "address with a closing parenthesis", search: &event.WebSearch{Sources: []event.SearchSource{source(1, "T", "https://t.example/a)b")}},
			want: listed("1. [T](<https://t.example/a)b>)")},
		{name: "after the stopped marker", search: &event.WebSearch{Sources: one}, partial: true,
			want: plain + "\n_(stopped)_\n\nSources:\n\n1. [T](https://t.example/)\n"},
		{name: "failed search", search: &event.WebSearch{Sources: one, Failed: "No network."}, want: plain},
		{name: "search without sources", search: &event.WebSearch{Queries: []string{"q"}}, want: plain},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, installed)
			chat := f.seedChat("Trip")
			answer := seedAnswer(chat, "a1", tt.partial)
			if tt.search != nil {
				answer.Parts = append([]event.MessagePart{{Kind: "search", Search: tt.search}}, answer.Parts...)
			}
			f.seedRun(chat, "m1", runDone, seedInput(chat, "one"), answer)

			if got, err := f.svc.Export(bg, chat); err != nil || got != tt.want {
				t.Errorf("export =\n%q\nwant\n%q (err %v)", got, tt.want, err)
			}
		})
	}
}

func TestBranchCopiesAnAnswersSearchPart(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	_, seqs := f.seedRun(src, "m1", runDone, seedInput(src, "one"), searchedAnswer(src, "a1"))
	srcMsgs, srcRuns := f.transcript(src)

	msgs, runs := f.transcript(f.branch(src, seqs[1]))
	if got, want := messageViews(msgs, runs), messageViews(srcMsgs, srcRuns); !slices.Equal(got, want) {
		t.Errorf("messages =\n%v\nwant\n%v", got, want)
	}
	var parts []event.MessagePart
	if err := json.Unmarshal(msgs[1].Parts, &parts); err != nil || len(parts) != 2 || parts[0].Kind != "search" ||
		parts[0].Search == nil || parts[0].Search.Sources[0].URL != "https://t.example/" {
		t.Errorf("branch answer parts = %+v (err %v)", parts, err)
	}
}

func TestBranchFromAStoppedAnswer(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	_, seqs := f.seedRun(src, "m1", runStopped, seedInput(src, "one"), seedAnswer(src, "half", true))

	msgs, runs := f.transcript(f.branch(src, seqs[1]))

	if len(runs) != 1 || runs[0].State != "done" || len(msgs) != 2 || !msgs[1].Partial || msgs[1].Failed {
		t.Errorf("runs %+v, messages %+v", runs, msgs)
	}
}

func TestBranchWithNoSeqCopiesUpToTheNewestAnswer(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	f.seedRun(src, "m1", runDone, seedInput(src, "one"), seedAnswer(src, "a1", false))
	f.seedRun(src, "m1", runDone, seedInput(src, "two"), seedAnswer(src, "a2", false))
	f.seedRun(src, "m1", runDone, seedInput(src, "three"), seedAnswer(src, "a3", false))
	srcMsgs, srcRuns := f.transcript(src)

	msgs, runs := f.transcript(f.branch(src, 0))

	if got, want := messageViews(msgs, runs), messageViews(srcMsgs, srcRuns); !slices.Equal(got, want) {
		t.Errorf("messages =\n%v\nwant\n%v", got, want)
	}
}

func TestBranchWithNoSeqSkipsAFailedAndARetractedLastAnswer(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	f.seedRun(src, "m1", runDone, seedInput(src, "one"), seedAnswer(src, "a1", false))
	gone, _ := f.seedRun(src, "m1", runDone, seedInput(src, "two"), seedAnswer(src, "a2", false))
	f.write("chat:"+src, event.TurnRetracted{RunID: gone})
	f.seedRun(src, "m1", runFailed, seedInput(src, "three"), seedAnswer(src, "cut", true))

	msgs, runs := f.transcript(f.branch(src, 0))

	if len(runs) != 1 || len(msgs) != 2 || !strings.Contains(string(msgs[1].Parts), "a1") {
		t.Errorf("runs %d, messages %+v; want the first turn only", len(runs), msgs)
	}
}

func TestBranchWithNoSeqTakesAStoppedAnswer(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	f.seedRun(src, "m1", runStopped, seedInput(src, "one"), seedAnswer(src, "half", true))

	msgs, runs := f.transcript(f.branch(src, 0))

	if len(runs) != 1 || len(msgs) != 2 || !msgs[1].Partial {
		t.Errorf("runs %+v, messages %+v", runs, msgs)
	}
}

func TestBranchWithNoSeqOnAChatWithNoAnswerWritesNothing(t *testing.T) {
	f := newFixture(t, installed)
	failedOnly := f.seedChat("Failed")
	f.seedRun(failedOnly, "m1", runFailed, seedInput(failedOnly, "one"), seedAnswer(failedOnly, "cut", true))
	empty := f.seedChat("Empty")
	before := f.logLen()

	for name, id := range map[string]string{"only a failed turn": failedOnly, "no runs": empty} {
		if _, _, err := f.svc.Branch(bg, id, 0); !errors.Is(err, ErrBadBranch) {
			t.Errorf("%s: err = %v, want ErrBadBranch", name, err)
		}
	}
	if n := f.logLen(); n != before {
		t.Errorf("log has %d events, want %d", n, before)
	}
}

func TestBranchWithNoSeqRecordsTheAnswerItPicked(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	f.seedRun(src, "m1", runDone, seedInput(src, "one"), seedAnswer(src, "a1", false))
	_, seqs := f.seedRun(src, "m1", runDone, seedInput(src, "two"), seedAnswer(src, "a2", false))

	id := f.branch(src, 0)

	events, _ := f.store.Log().Read(bg, 0, event.Filter{Streams: []string{"chat:" + id}}, 100)
	for _, e := range events {
		if e.Type != "chat.branched" {
			continue
		}
		var b event.ChatBranched
		if err := json.Unmarshal(e.Data, &b); err != nil {
			t.Fatal(err)
		}
		if b.FromSeq != seqs[1] {
			t.Errorf("fromSeq = %d, want %d", b.FromSeq, seqs[1])
		}
		return
	}
	t.Error("no chat.branched event")
}

func TestBranchFromABadSeqWritesNothing(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	_, ok := f.seedRun(src, "m1", runDone, seedInput(src, "one"), seedAnswer(src, "a1", false))
	_, failed := f.seedRun(src, "m1", runFailed, seedInput(src, "two"), seedAnswer(src, "cut", true))
	gone, retracted := f.seedRun(src, "m1", runDone, seedInput(src, "three"), seedAnswer(src, "a3", false))
	f.write("chat:"+src, event.TurnRetracted{RunID: gone})
	other := f.seedChat("Other")
	_, others := f.seedRun(other, "m1", runDone, seedInput(other, "hi"), seedAnswer(other, "hello", false))
	before := f.logLen()

	for name, seq := range map[string]int64{
		"an input": ok[0], "a failed answer": failed[1], "a retracted answer": retracted[1],
		"another chat's answer": others[1], "no message": 1_000_000,
	} {
		if _, _, err := f.svc.Branch(bg, src, seq); !errors.Is(err, ErrBadBranch) {
			t.Errorf("%s: err = %v, want ErrBadBranch", name, err)
		}
	}
	if n := f.logLen(); n != before {
		t.Errorf("log has %d events, want %d", n, before)
	}
	if _, _, err := f.svc.Branch(bg, "nope", ok[1]); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown chat: err = %v, want store.ErrNotFound", err)
	}
}

func TestBranchOutlivesItsSource(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	_, seqs := f.seedRun(src, "m1", runDone, seedInput(src, "one"), seedAnswer(src, "a1", false))
	id := f.branch(src, seqs[1])
	before, _ := f.transcript(id)

	if err := f.svc.Delete(bg, src); err != nil {
		t.Fatal(err)
	}

	if after, _ := f.transcript(id); !reflect.DeepEqual(after, before) {
		t.Errorf("transcript after the source's deletion = %+v, want %+v", after, before)
	}
	if chat, _, _ := f.svc.Get(bg, id); chat.BranchedFrom != src || chat.BranchedFromTitle != nil {
		t.Errorf("branched from %q, %v; want %q, nil", chat.BranchedFrom, chat.BranchedFromTitle, src)
	}
}

func TestRegenerateOnABranchRetractsOnlyItsLastRun(t *testing.T) {
	f := newFixture(t, installed, answer)
	src := f.seedChat("Trip")
	f.seedRun(src, "m1", runDone, seedInput(src, "one"), seedAnswer(src, "a1", false))
	_, seqs := f.seedRun(src, "m1", runDone, seedInput(src, "two"), seedAnswer(src, "a2", false))
	id := f.branch(src, seqs[1])

	ref := f.send(SendInput{ChatID: id, Replace: true, RequestID: "regen"})
	f.waitFor("run.finished", "run:"+ref.RunID)

	msgs, runs := f.transcript(id)
	if len(runs) != 3 || runs[2].ID != ref.RunID || runs[2].State != "done" {
		t.Fatalf("runs = %+v", runs)
	}
	for _, m := range msgs {
		if want := m.RunID == runs[1].ID; m.Retracted != want {
			t.Errorf("message %d of run %s: retracted %v, want %v", m.Seq, m.RunID, m.Retracted, want)
		}
	}
}

func TestSettingsValidateRefusesLongInstructionsAndBadLastOptions(t *testing.T) {
	for name, s := range map[string]Settings{
		"instructions": {Instructions: strings.Repeat("é", 4001)},
		"model effort": {Efforts: map[string]string{"m1": "extreme"}},
		"model style":  {Styles: map[string]Style{"m1": {Preset: "wild"}}},
		"style range":  {Styles: map[string]Style{"m1": {Preset: "custom", Sampling: &event.ChatSampling{TopP: ptr(1.5)}}}},
		"preset":       {LastOptions: &LastOptions{Effort: "low", Preset: "wild"}},
		"sampling":     {LastOptions: &LastOptions{Effort: "low", Preset: "custom", Sampling: &event.ChatSampling{TopP: ptr(1.5)}}},
	} {
		if s.Validate() == nil {
			t.Errorf("%s: Validate = nil, want an error", name)
		}
	}
	ok := Settings{Instructions: strings.Repeat("é", 4000), LastOptions: &LastOptions{Effort: "high", Preset: "precise"}}
	if err := ok.Validate(); err != nil {
		t.Errorf("Validate = %v", err)
	}
}

func TestSendWithAnUploadedFileAndBlankTextStartsARun(t *testing.T) {
	f := newFixture(t, installed, answer)
	a, err := f.files.Put(bg, attachments.Upload{Name: "notes.md", Data: []byte("# Notes")})
	if err != nil {
		t.Fatal(err)
	}
	ref := f.send(SendInput{RequestID: "r1", Attachments: []string{a.ID}})
	if ref.RunID == "" || ref.ChatID == "" {
		t.Fatalf("ref = %+v", ref)
	}
	if got, err := f.files.Check(bg, ref.ChatID, []string{a.ID}); err != nil || len(got) != 1 || got[0].Name != "notes.md" {
		t.Errorf("Check = %+v, %v", got, err)
	}
}

func TestSendWithAnotherChatsAttachmentIsNotFound(t *testing.T) {
	f := newFixture(t, installed, answer, answer)
	first := f.send(SendInput{RequestID: "r1", Text: "hi"})
	a, err := f.files.Put(bg, attachments.Upload{Name: "notes.md", Data: []byte("# Notes"), ChatID: first.ChatID})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Send(bg, SendInput{RequestID: "r2", Text: "hi", Attachments: []string{a.ID}})
	if !errors.Is(err, attachments.ErrNotFound) {
		t.Errorf("Send = %v, want attachments.ErrNotFound", err)
	}
}

// seedFile uploads a text file into chatID and returns its metadata.
func (f *fixture) seedFile(chatID, name, text string) event.Attachment {
	f.t.Helper()
	a, err := f.files.Put(bg, attachments.Upload{Name: name, Data: []byte(text), ChatID: chatID})
	if err != nil {
		f.t.Fatal(err)
	}
	return a
}

func seedFileInput(chatID, text string, files ...event.Attachment) event.InputReceived {
	in := seedInput(chatID, text)
	in.Attachments = files
	return in
}

// inputFiles is the attachments of the first user message of chatID.
func (f *fixture) inputFiles(chatID string) []event.Attachment {
	f.t.Helper()
	msgs, _ := f.transcript(chatID)
	for _, m := range msgs {
		if m.Role == "user" {
			var parts []event.MessagePart
			if err := json.Unmarshal(m.Parts, &parts); err != nil {
				f.t.Fatal(err)
			}
			return event.AttachmentsOf(parts)
		}
	}
	f.t.Fatal("no user message")
	return nil
}

// failingDelete is ChatFiles whose DeleteChat always fails.
type failingDelete struct{ ChatFiles }

func (failingDelete) DeleteChat(context.Context, string) error { return errors.New("disk locked") }

func TestDeleteRemovesTheChatsAttachments(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	a := f.seedFile(src, "notes.md", "# Notes")
	f.seedRun(src, "m1", runDone, seedFileInput(src, "one", a), seedAnswer(src, "a1", false))

	if err := f.svc.Delete(bg, src); err != nil {
		t.Fatal(err)
	}
	if _, err := f.files.Get(bg, a.ID); !errors.Is(err, attachments.ErrNotFound) {
		t.Errorf("Get after Delete = %v, want attachments.ErrNotFound", err)
	}
	if _, err := f.files.Text(bg, a.ID); !errors.Is(err, attachments.ErrNotFound) {
		t.Errorf("Text after Delete = %v, want attachments.ErrNotFound", err)
	}
}

func TestDeleteStillDeletesTheChatWhenItsFilesFail(t *testing.T) {
	f := newFixture(t, installed)
	f.svc = New(Config{Store: f.store, Engine: f.eng, Config: f.cfg, Files: failingDelete{f.files},
		Models: func(context.Context) ([]provider.Model, error) { return installed, nil }})
	src := f.seedChat("Trip")
	if err := f.svc.Delete(bg, src); err != nil {
		t.Fatalf("Delete = %v, want nil", err)
	}
	if _, _, err := f.svc.Get(bg, src); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Get after Delete = %v, want ErrNotFound", err)
	}
}

// countingDelete counts DeleteChat calls and deletes nothing.
type countingDelete struct {
	ChatFiles
	n *int
}

func (c countingDelete) DeleteChat(context.Context, string) error { *c.n++; return nil }

func TestDeletingAnUnknownChatIsErrNotFoundAndDeletesNoFiles(t *testing.T) {
	f := newFixture(t, installed)
	var deletes int
	f.svc = New(Config{Store: f.store, Engine: f.eng, Config: f.cfg, Files: countingDelete{f.files, &deletes},
		Models: func(context.Context) ([]provider.Model, error) { return installed, nil }})
	if err := f.svc.Delete(bg, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Delete = %v, want ErrNotFound", err)
	}
	if deletes != 0 {
		t.Errorf("Files.DeleteChat called %d times, want none", deletes)
	}
}

func TestDeleteForgetsTheChatsPromptCache(t *testing.T) {
	f := newFixture(t, installed)
	var forgotten []string
	f.svc = New(Config{Store: f.store, Engine: f.eng, Config: f.cfg, Files: f.files,
		Models:      func(context.Context) ([]provider.Model, error) { return installed, nil },
		ForgetCache: func(id string) { forgotten = append(forgotten, id) }})
	src := f.seedChat("Trip")

	if err := f.svc.Delete(bg, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Delete of an unknown chat = %v, want ErrNotFound", err)
	}
	if len(forgotten) != 0 {
		t.Fatalf("forgotten = %q after an unknown chat, want none", forgotten)
	}
	if err := f.svc.Delete(bg, src); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(forgotten, []string{src}) {
		t.Fatalf("forgotten = %q, want %q once", forgotten, src)
	}
}

func TestBranchCopiesTheAttachmentsUnderNewIDs(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	a := f.seedFile(src, "notes.md", "# Notes")
	_, seqs := f.seedRun(src, "m1", runDone, seedFileInput(src, "one", a), seedAnswer(src, "a1", false))

	id := f.branch(src, seqs[1])

	got := f.inputFiles(id)
	if len(got) != 1 || got[0].ID == a.ID || got[0].Name != a.Name || got[0].Size != a.Size || got[0].Tokens != a.Tokens {
		t.Fatalf("branch files = %+v, source %+v", got, a)
	}
	text, err := f.files.Text(bg, got[0].ID)
	if err != nil || text != "# Notes" {
		t.Errorf("copy text = %q, %v", text, err)
	}
	if err := f.svc.Delete(bg, src); err != nil {
		t.Fatal(err)
	}
	if text, err := f.files.Text(bg, got[0].ID); err != nil || text != "# Notes" {
		t.Errorf("after deleting the source, copy text = %q, %v", text, err)
	}
}

func TestBranchLeavesOutAnAttachmentWhoseRowIsGone(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	a := f.seedFile(src, "notes.md", "# Notes")
	b := f.seedFile(src, "other.md", "other")
	_, seqs := f.seedRun(src, "m1", runDone, seedFileInput(src, "one", a, b), seedAnswer(src, "a1", false))
	if err := f.store.DeleteAttachments(bg, []string{a.ID}); err != nil {
		t.Fatal(err)
	}

	id := f.branch(src, seqs[1])

	if got := f.inputFiles(id); len(got) != 1 || got[0].Name != "other.md" {
		t.Errorf("branch files = %+v, want only other.md", got)
	}
}

// seedLinks links the answer at seq with a passage of each of files, in order.
func (f *fixture) seedLinks(chatID, runID string, seq int64, files ...string) {
	f.t.Helper()
	links := []event.AnswerLink{}
	for i, id := range files {
		links = append(links, event.AnswerLink{From: i, To: i + 1, AttachmentID: id, Page: 2, At: 3, Len: 4, Text: "passage " + strconv.Itoa(i)})
	}
	f.write("run:"+runID, event.AnswerLinked{ChatID: chatID, Seq: seq, Links: links})
}

// answerLinks is the links of each answer of chatID; nil = the answer has none stored.
func (f *fixture) answerLinks(chatID string) [][]event.AnswerLink {
	f.t.Helper()
	msgs, _ := f.transcript(chatID)
	var out [][]event.AnswerLink
	for _, m := range msgs {
		if m.Role != "assistant" {
			continue
		}
		var links []event.AnswerLink
		if m.Links != nil {
			if err := json.Unmarshal(m.Links, &links); err != nil {
				f.t.Fatal(err)
			}
		}
		out = append(out, links)
	}
	return out
}

func TestBranchCopiesAnAnswersLinksWithTheCopiedFilesID(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	a, b := f.seedFile(src, "notes.md", "# Notes"), f.seedFile(src, "other.md", "other")
	run, seqs := f.seedRun(src, "m1", runDone, seedFileInput(src, "one", a, b), seedAnswer(src, "a1", false))
	f.seedLinks(src, run, seqs[1], b.ID, a.ID)
	project := f.seedProject("Trip")
	f.write("chat:"+src, event.ChatProject{ProjectID: project})

	id := f.branch(src, seqs[1])

	if got := f.chat(id).ProjectID; got != project {
		t.Errorf("branch project = %q, want the source's %q", got, project)
	}
	files := f.inputFiles(id)
	want := []event.AnswerLink{
		{From: 0, To: 1, AttachmentID: files[1].ID, Page: 2, At: 3, Len: 4, Text: "passage 0"},
		{From: 1, To: 2, AttachmentID: files[0].ID, Page: 2, At: 3, Len: 4, Text: "passage 1"},
	}
	if got := f.answerLinks(id); len(got) != 1 || !slices.Equal(got[0], want) {
		t.Fatalf("branch links = %+v, want %+v", got, want)
	}

	again := f.branch(id, 0)
	files = f.inputFiles(again)
	want[0].AttachmentID, want[1].AttachmentID = files[1].ID, files[0].ID
	if got := f.answerLinks(again); len(got) != 1 || !slices.Equal(got[0], want) {
		t.Errorf("links of the branch's branch = %+v, want %+v", got, want)
	}
}

func TestBranchWithLinksKeepsTheSummarysKeptMessage(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	a := f.seedFile(src, "notes.md", "# Notes")
	run, seqs := f.seedRun(src, "m1", runDone, seedFileInput(src, "one", a), seedAnswer(src, "a1", false))
	f.seedLinks(src, run, seqs[1], a.ID)
	_, kept := f.seedRun(src, "m1", runDone, seedInput(src, "two"), seedAnswer(src, "a2", false))
	last, seqs := f.seedRun(src, "m1", runDone, seedInput(src, "three"),
		event.CompactionCompleted{ChatID: src, Summary: "they said one", FirstKeptSeq: kept[0], TokensBefore: 300, TokensAfter: 40},
		seedAnswer(src, "a3", false))
	f.seedLinks(src, last, seqs[2], a.ID)
	project := f.seedProject("Trip")
	f.write("chat:"+src, event.ChatProject{ProjectID: project})

	id := f.branch(src, seqs[2])

	if got := f.chat(id).ProjectID; got != project {
		t.Errorf("branch project = %q, want the source's %q", got, project)
	}
	msgs, _ := f.transcript(id)
	var texts []string
	for _, m := range msgs {
		var parts []event.MessagePart
		if err := json.Unmarshal(m.Parts, &parts); err != nil {
			t.Fatal(err)
		}
		texts = append(texts, textOf(parts))
	}
	if want := []string{"one", "a1", "two", "a2", "three", "they said one", "a3"}; !slices.Equal(texts, want) {
		t.Fatalf("messages = %q, want %q", texts, want)
	}
	var stats struct{ FirstKeptSeq int64 }
	if err := json.Unmarshal(msgs[5].Stats, &stats); err != nil {
		t.Fatal(err)
	}
	if stats.FirstKeptSeq != msgs[2].Seq {
		t.Errorf("the summary keeps from %d, want %d (%q)", stats.FirstKeptSeq, msgs[2].Seq, texts[2])
	}
	if got := f.answerLinks(id); len(got[0]) != 1 || got[1] != nil || len(got[2]) != 1 {
		t.Errorf("links = %+v, want one on the first and the last answer", got)
	}
}

func TestBranchLeavesOutLinksItHasNoFileFor(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	a, gone := f.seedFile(src, "notes.md", "# Notes"), f.seedFile(src, "gone.md", "gone")
	var last int64
	for i, files := range [][]string{{gone.ID, a.ID}, {gone.ID}, {}, nil} {
		run, seqs := f.seedRun(src, "m1", runDone, seedFileInput(src, "q", a, gone), seedAnswer(src, "a"+strconv.Itoa(i), false))
		if files != nil { // nil = never matched
			f.seedLinks(src, run, seqs[1], files...)
		}
		last = seqs[1]
	}
	if err := f.store.DeleteAttachments(bg, []string{gone.ID}); err != nil {
		t.Fatal(err)
	}
	before := f.countType("answer.linked")

	id := f.branch(src, last)

	got := f.answerLinks(id)
	want := event.AnswerLink{From: 1, To: 2, AttachmentID: f.inputFiles(id)[0].ID, Page: 2, At: 3, Len: 4, Text: "passage 1"}
	if len(got) != 4 || !slices.Equal(got[0], []event.AnswerLink{want}) {
		t.Fatalf("links = %+v, want only %+v on the first answer", got, want)
	}
	if n := f.countType("answer.linked") - before; n != 1 {
		t.Errorf("the branch wrote %d answer.linked, want 1", n)
	}
}

// branchFiles is ChatFiles that counts the OfProjects calls, fails them with err when it is set, and keeps what
// CopyToChat last returned.
type branchFiles struct {
	ChatFiles
	err    error
	asked  int
	copies map[string]string
}

func (b *branchFiles) CopyToChat(ctx context.Context, ids []string, chatID string) (map[string]string, error) {
	copies, err := b.ChatFiles.CopyToChat(ctx, ids, chatID)
	b.copies = copies
	return copies, err
}

func (b *branchFiles) OfProjects(ctx context.Context, ids []string) (map[string]bool, error) {
	b.asked++
	if b.err != nil {
		return nil, b.err
	}
	return b.ChatFiles.OfProjects(ctx, ids)
}

// useBranchFiles gives the service a branchFiles whose OfProjects fails with err; nil = it answers.
func (f *fixture) useBranchFiles(err error) *branchFiles {
	b := &branchFiles{ChatFiles: f.files, err: err}
	f.svc = New(Config{Store: f.store, Engine: f.eng, Config: f.cfg, Files: b,
		Models: func(context.Context) ([]provider.Model, error) { return installed, nil }})
	return b
}

func TestBranchKeepsLinksToTheProjectsFiles(t *testing.T) {
	// seed is a chat of a project whose first answer links to a removed file of the project, an attachment, a file of
	// the project that is there, and the attachment again.
	seed := func(t *testing.T) (f *fixture, src string, law, own event.Attachment) {
		f = newFixture(t, installed)
		project := f.seedProject("Trip")
		put := func(name string) event.Attachment {
			a, err := f.files.Put(bg, attachments.Upload{Name: name, Data: []byte(name), ProjectID: project})
			if err != nil {
				t.Fatal(err)
			}
			return a
		}
		law, removed := put("law.txt"), put("removed.txt")
		src = f.seedChat("Trip")
		f.write("chat:"+src, event.ChatProject{ProjectID: project})
		own = f.seedFile(src, "notes.md", "# Notes")
		run, seqs := f.seedRun(src, "m1", runDone, seedFileInput(src, "one", own), seedAnswer(src, "a1", false))
		f.seedLinks(src, run, seqs[1], removed.ID, own.ID, law.ID, own.ID)
		if err := f.files.DeleteProjectFile(bg, project, removed.ID); err != nil {
			t.Fatal(err)
		}
		return f, src, law, own
	}

	t.Run("beside an attachment's, without a removed file's", func(t *testing.T) {
		f, src, law, _ := seed(t)
		id := f.branch(src, 0)
		copied := f.inputFiles(id)[0].ID
		want := []event.AnswerLink{
			{From: 1, To: 2, AttachmentID: copied, Page: 2, At: 3, Len: 4, Text: "passage 1"},
			{From: 2, To: 3, AttachmentID: law.ID, Page: 2, At: 3, Len: 4, Text: "passage 2"},
			{From: 3, To: 4, AttachmentID: copied, Page: 2, At: 3, Len: 4, Text: "passage 3"},
		}
		if got := f.answerLinks(id); len(got) != 1 || !slices.Equal(got[0], want) {
			t.Fatalf("branch links = %+v, want %+v", got, want)
		}
	})

	t.Run("an answer that loses its only link doesn't move the seqs of what follows", func(t *testing.T) {
		f, src, law, _ := seed(t)
		run, seqs := f.seedRun(src, "m1", runDone, seedInput(src, "two"), seedAnswer(src, "a2", false))
		f.seedLinks(src, run, seqs[1], store.NewID())
		_, kept := f.seedRun(src, "m1", runDone, seedInput(src, "three"), seedAnswer(src, "a3", false))
		last, seqs := f.seedRun(src, "m1", runDone, seedInput(src, "four"),
			event.CompactionCompleted{ChatID: src, Summary: "they said one", FirstKeptSeq: kept[0], TokensBefore: 300, TokensAfter: 40},
			seedAnswer(src, "a4", false))
		f.seedLinks(src, last, seqs[2], law.ID)

		id := f.branch(src, seqs[2])
		links := f.answerLinks(id)
		if len(links) != 4 || len(links[0]) != 3 || links[1] != nil || links[2] != nil || len(links[3]) != 1 ||
			links[3][0].AttachmentID != law.ID {
			t.Fatalf("links = %+v, want three on the first answer and the project's file on the last", links)
		}
		msgs, _ := f.transcript(id)
		var three int64
		var stats struct{ FirstKeptSeq int64 }
		for _, m := range msgs {
			if m.Role == "user" && strings.Contains(string(m.Parts), "three") {
				three = m.Seq
			}
			if m.Role == "summary" {
				if err := json.Unmarshal(m.Stats, &stats); err != nil {
					t.Fatal(err)
				}
			}
		}
		if three == 0 || stats.FirstKeptSeq != three {
			t.Errorf("the summary keeps from %d, want %d", stats.FirstKeptSeq, three)
		}
	})

	t.Run("asks only for a file that wasn't copied", func(t *testing.T) {
		f, src, _, _ := seed(t)
		files := f.useBranchFiles(nil)
		f.branch(src, 0)
		if files.asked != 1 {
			t.Errorf("%d calls, want 1", files.asked)
		}

		plain := f.seedChat("Plain")
		a := f.seedFile(plain, "notes.md", "# Notes")
		run, seqs := f.seedRun(plain, "m1", runDone, seedFileInput(plain, "one", a), seedAnswer(plain, "a1", false))
		f.seedLinks(plain, run, seqs[1], a.ID)
		f.branch(plain, seqs[1])
		if files.asked != 1 {
			t.Errorf("%d calls after a branch with only copied files, want still 1", files.asked)
		}
	})

	t.Run("an error fails the branch and removes the copies", func(t *testing.T) {
		f, src, _, own := seed(t)
		lost := errors.New("disk lost")
		files := f.useBranchFiles(lost)
		before := f.logLen()
		if id, _, err := f.svc.Branch(bg, src, 0); !errors.Is(err, lost) || id != "" {
			t.Fatalf("Branch = %q, %v, want the error", id, err)
		}
		if n := f.logLen(); n != before {
			t.Errorf("%d events, want %d as before", n, before)
		}
		if _, err := f.files.Get(bg, files.copies[own.ID]); files.copies[own.ID] == "" || !errors.Is(err, attachments.ErrNotFound) {
			t.Errorf("the copy %q: %v, want ErrNotFound", files.copies[own.ID], err)
		}
		if _, err := f.files.Text(bg, own.ID); err != nil {
			t.Errorf("the source's file: %v", err)
		}
	})
}

func TestBranchKeepsLinksToWebSources(t *testing.T) {
	toSource := event.AnswerLink{From: 0, To: 1, Source: 1, Text: "from the page"}
	t.Run("in a chat without files, also on the branch's branch", func(t *testing.T) {
		f := newFixture(t, installed)
		src := f.seedChat("Trip")
		run, seqs := f.seedRun(src, "m1", runDone, seedInput(src, "one"), searchedAnswer(src, "a1"))
		f.write("run:"+run, event.AnswerLinked{ChatID: src, Seq: seqs[1], Links: []event.AnswerLink{toSource}})

		id := f.branch(src, seqs[1])
		for name, chat := range map[string]string{"branch": id, "branch's branch": f.branch(id, 0)} {
			if got := f.answerLinks(chat); len(got) != 1 || !slices.Equal(got[0], []event.AnswerLink{toSource}) {
				t.Errorf("links of the %s = %+v, want %+v", name, got, toSource)
			}
		}
	})
	t.Run("beside a copied file and one without a copy", func(t *testing.T) {
		f := newFixture(t, installed)
		src := f.seedChat("Trip")
		a, gone := f.seedFile(src, "notes.md", "# Notes"), f.seedFile(src, "gone.md", "gone")
		run, seqs := f.seedRun(src, "m1", runDone, seedFileInput(src, "one", a, gone), searchedAnswer(src, "a1"))
		toFile := event.AnswerLink{From: 1, To: 2, AttachmentID: a.ID, At: 3, Len: 4, Text: "from the file"}
		toGone := event.AnswerLink{From: 2, To: 3, AttachmentID: gone.ID, Text: "from the lost file"}
		f.write("run:"+run, event.AnswerLinked{ChatID: src, Seq: seqs[1], Links: []event.AnswerLink{toSource, toFile, toGone}})
		if err := f.store.DeleteAttachments(bg, []string{gone.ID}); err != nil {
			t.Fatal(err)
		}

		id := f.branch(src, seqs[1])
		toFile.AttachmentID = f.inputFiles(id)[0].ID
		if got := f.answerLinks(id); len(got) != 1 || !slices.Equal(got[0], []event.AnswerLink{toSource, toFile}) {
			t.Errorf("branch links = %+v, want %+v and %+v", got, toSource, toFile)
		}
	})
}

func TestExportListsAttachmentsBeforeTheText(t *testing.T) {
	f := newFixture(t, installed)
	src := f.seedChat("Trip")
	a := f.seedFile(src, "notes.md", strings.Repeat("n", 2048))
	b := f.seedFile(src, "data.csv", "x,y")
	f.seedRun(src, "m1", runDone, seedFileInput(src, "see this", a, b), seedAnswer(src, "a1", false))

	got, err := f.svc.Export(bg, src)
	if err != nil {
		t.Fatal(err)
	}
	if want := "# Trip\n\n## You\n\nAttached: notes.md (2 KB)\nAttached: data.csv (3 B)\n\nsee this\n\n## m1\n\na1\n"; got != want {
		t.Errorf("export =\n%s\nwant\n%s", got, want)
	}
}

func TestFileSize(t *testing.T) {
	for _, tt := range []struct {
		n    int64
		want string
	}{{0, "0 B"}, {512, "512 B"}, {2048, "2 KB"}, {3_565_158, "3.4 MB"}, {2_097_152, "2 MB"}} {
		if got := fileSize(tt.n); got != tt.want {
			t.Errorf("fileSize(%d) = %q, want %q", tt.n, got, tt.want)
		}
	}
}

func ptr[T any](v T) *T { return &v }

// seedTemporary writes a temporary chat on m1 with one finished run.
func (f *fixture) seedTemporary(text string) string {
	f.t.Helper()
	id := store.NewID()
	f.write("chat:"+id, event.ChatCreated{Model: "m1", Profile: "chat", Temporary: true})
	f.seedRun(id, "m1", runDone, seedInput(id, text), seedAnswer(id, "a1", false))
	return id
}

func (f *fixture) temporaryChats() []string {
	f.t.Helper()
	ids, err := f.store.TemporaryChats(bg)
	if err != nil {
		f.t.Fatal(err)
	}
	return ids
}

func (f *fixture) asked() {
	f.t.Helper()
	select {
	case <-f.model.Started():
	case <-time.After(5 * time.Second):
		f.t.Fatal("the model was not asked")
	}
}

// failingWriter is the store, but fail can't be deleted.
type failingWriter struct {
	*store.Store
	fail string
}

func (w failingWriter) DeleteChat(ctx context.Context, id string) error {
	if id == w.fail {
		return errors.New("disk full")
	}
	return w.Store.DeleteChat(ctx, id)
}

// meetingSends is a writer and a log that hold a send back once its chat is written, until a second one is too, at
// most 300 ms: two sends that can overlap always do.
type meetingSends struct {
	*store.Store
	event.Log
	written atomic.Int32
	both    chan struct{}
}

func (m *meetingSends) AppendStreams(ctx context.Context, build func(int64) ([]store.Batch, error)) ([]event.Event, error) {
	events, err := m.Store.AppendStreams(ctx, build)
	if m.written.Add(1) == 2 {
		close(m.both)
	}
	return events, err
}

// Publish is where a send that wrote its chat comes by, without the engine's lock.
func (m *meetingSends) Publish(stream string, p event.Payload) {
	select {
	case <-m.both:
	case <-time.After(300 * time.Millisecond):
	}
	m.Log.Publish(stream, p)
}

// useWriter makes the service one whose engine writes through log and w, and returns what the service logs.
func (f *fixture) useWriter(log event.Log, w run.Writer) *strings.Builder {
	f.t.Helper()
	eng := run.New(run.Config{Log: log, Views: f.store, Writer: w, Chat: f.model,
		Sched: sched.NewFIFO(nil), Profiles: noTitles(), Files: f.files,
		Model: func(_ context.Context, id string) (provider.Model, error) {
			return provider.Model{ID: id, Kind: provider.ModelChat, Context: 8192}, nil
		}})
	f.t.Cleanup(eng.Close)
	var logged strings.Builder
	f.eng = eng
	f.svc = New(Config{Store: f.store, Engine: eng, Config: f.cfg, Files: f.files, Logger: slog.New(slog.NewTextHandler(&logged, nil)),
		Models: func(context.Context) ([]provider.Model, error) { return installed, nil }})
	return &logged
}

func TestOnlyANewChatOutsideAProjectCanBeTemporary(t *testing.T) {
	f := newFixture(t, installed)
	existing, project := f.seedChat("Trip"), f.seedProject("Trip")
	before := f.logLen()
	for name, in := range map[string]SendInput{
		"an existing chat": {RequestID: "r1", ChatID: existing, Text: "hello", Temporary: true},
		"in a project":     {RequestID: "r2", ProjectID: project, Text: "hello", Temporary: true},
	} {
		if _, err := f.svc.Send(bg, in); !errors.Is(err, run.ErrBadTemporary) {
			t.Errorf("%s: Send = %v, want ErrBadTemporary", name, err)
		}
	}
	if n := f.logLen(); n != before {
		t.Errorf("%d events written, want none", n-before)
	}
}

func TestATemporarySendDeletesTheOnesBefore(t *testing.T) {
	f := newFixture(t, installed, providertest.Turn{Text: []string{"so far"}, Hang: true}, answer, answer)
	first := f.send(SendInput{RequestID: "r1", Text: "one", Temporary: true})
	f.asked()
	second := f.send(SendInput{RequestID: "r2", Text: "two", Temporary: true})
	if got := f.temporaryChats(); !slices.Equal(got, []string{second.ChatID}) {
		t.Errorf("temporary chats = %q, want only the second", got)
	}
	if _, _, err := f.svc.Get(bg, first.ChatID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Get of the first = %v, want ErrNotFound", err)
	}
	f.waitFor("run.finished", "run:"+second.RunID)

	// A send that isn't temporary, or that fails, deletes none.
	f.send(SendInput{RequestID: "r3", Text: "three"})
	if _, err := f.svc.Send(bg, SendInput{RequestID: "r4", Text: " ", Temporary: true}); !errors.Is(err, run.ErrBadInput) {
		t.Fatalf("Send of a blank text = %v, want ErrBadInput", err)
	}
	if got := f.temporaryChats(); !slices.Equal(got, []string{second.ChatID}) {
		t.Errorf("temporary chats = %q, want the second still", got)
	}
}

func TestATemporarySendStandsWhenTheOneBeforeCantBeDeleted(t *testing.T) {
	f := newFixture(t, installed, answer)
	stuck := f.seedTemporary("a secret plan")
	log := f.useWriter(f.store.Log(), failingWriter{f.store, stuck})

	ref := f.send(SendInput{RequestID: "r1", Text: "another secret", Temporary: true})

	if got := f.temporaryChats(); !slices.Equal(got, []string{stuck, ref.ChatID}) {
		t.Errorf("temporary chats = %q, want both", got)
	}
	if got := log.String(); !strings.Contains(got, stuck) || !strings.Contains(got, "disk full") || strings.Contains(got, "secret") {
		t.Errorf("log = %q, want the failure with the chat's id and no text", got)
	}
}

func TestTwoTemporarySendsAtOnceLeaveOne(t *testing.T) {
	f := newFixture(t, installed)
	meet := &meetingSends{Store: f.store, Log: f.store.Log(), both: make(chan struct{})}
	f.useWriter(meet, meet)
	var wg sync.WaitGroup
	refs := make([]run.Ref, 2)
	for i := range refs {
		wg.Go(func() {
			ref, err := f.svc.Send(bg, SendInput{RequestID: "r" + strconv.Itoa(i), Text: "hello", Temporary: true})
			if err != nil {
				t.Errorf("Send: %v", err)
			}
			refs[i] = ref
		})
	}
	wg.Wait()
	// Each deleting the other's would leave none.
	got := f.temporaryChats()
	if len(got) != 1 || (got[0] != refs[0].ChatID && got[0] != refs[1].ChatID) {
		t.Errorf("temporary chats = %q, want one of %q and %q", got, refs[0].ChatID, refs[1].ChatID)
	}
}

func TestATemporaryChatMustBeKeptFirst(t *testing.T) {
	f := newFixture(t, installed)
	id, project := f.seedTemporary("one"), f.seedProject("Trip")
	before := f.logLen()
	for name, c := range map[string]ChatChange{
		"pinned":       {Pinned: ptr(true)},
		"unpinned":     {Pinned: ptr(false)},
		"archived":     {Archived: ptr(true)},
		"in a project": {ProjectID: &project},
		"with a title": {Title: ptr("Trip"), Pinned: ptr(true)},
	} {
		if _, _, err := f.svc.Update(bg, id, c); !errors.Is(err, ErrKeepFirst) {
			t.Errorf("%s: Update = %v, want ErrKeepFirst", name, err)
		}
	}
	if _, _, err := f.svc.Branch(bg, id, 0); !errors.Is(err, ErrKeepFirst) {
		t.Errorf("Branch = %v, want ErrKeepFirst", err)
	}
	if n := f.logLen(); n != before {
		t.Errorf("%d events written, want none", n-before)
	}

	if _, _, err := f.svc.Update(bg, id, ChatChange{Temporary: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	if chat, _, err := f.svc.Update(bg, id, ChatChange{Pinned: ptr(true), ProjectID: &project}); err != nil ||
		chat.PinnedAt == 0 || chat.ProjectID != project {
		t.Errorf("Update once kept = %+v, %v, want it pinned in the project", chat, err)
	}
	if _, _, err := f.svc.Branch(bg, id, 0); err != nil {
		t.Errorf("Branch once kept = %v", err)
	}
}

func TestATemporaryChatTakesEveryOtherChange(t *testing.T) {
	f := newFixture(t, installed, providertest.Turn{Text: []string{"a summary"}})
	id := f.seedTemporary("one")
	for _, text := range []string{"two", "three", "four"} { // a compact needs four turns
		f.seedRun(id, "m1", runDone, seedInput(id, text), seedAnswer(id, "answer to "+text, false))
	}
	last, _ := f.seedRun(id, "m1", runDone, seedInput(id, "five"), seedAnswer(id, "a5", false))

	options := event.ChatOptions{Effort: "high", Preset: "precise"}
	chat, _, err := f.svc.Update(bg, id, ChatChange{Title: ptr("Trip"), Model: ptr("m2"), Options: &options})
	if err != nil || chat.Title != "Trip" || chat.Model != "m2" || !chat.Options.Equal(options) || !chat.Temporary {
		t.Errorf("Update = %+v, %v, want the title, model and options on a chat still temporary", chat, err)
	}
	if r, err := f.eng.Rewind(bg, id, last); err != nil || r.Text != "five" {
		t.Errorf("Rewind = %+v, %v, want the last input", r, err)
	}
	if text, err := f.svc.Export(bg, id); err != nil || !strings.HasPrefix(text, "# Trip\n") || !strings.Contains(text, "answer to four") {
		t.Errorf("Export = %q, %v", text, err)
	}
	ref, err := f.eng.Compact(bg, id, "")
	if err != nil {
		t.Fatalf("Compact = %v", err)
	}
	f.waitFor("compaction.completed", "run:"+ref.RunID)
}

func TestKeepingATemporaryChat(t *testing.T) {
	f := newFixture(t, installed, providertest.Turn{Text: []string{"so far"}, Hang: true})
	ref := f.send(SendInput{RequestID: "r1", Text: "hello", Temporary: true})
	f.asked()

	if _, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Temporary: ptr(true)}); !errors.Is(err, ErrOnlyKeep) {
		t.Errorf("Update to temporary = %v, want ErrOnlyKeep", err)
	}
	if n := f.countType("chat.temporary"); n != 0 {
		t.Errorf("%d chat.temporary events, want none", n)
	}
	for _, step := range []string{"kept", "kept again"} {
		chat, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Temporary: ptr(false)})
		if err != nil || chat.Temporary || chat.Title != "hello" || chat.TitleSource != "auto" {
			t.Errorf("%s: Update = %+v, %v, want it kept with its cut title", step, chat, err)
		}
		if n := f.countType("chat.temporary"); n != 1 {
			t.Errorf("%s: %d chat.temporary events, want 1", step, n)
		}
	}
	if r, _, err := f.svc.Run(bg, ref.RunID); err != nil || r.State != "running" {
		t.Errorf("run = %q, %v, want it still answering", r.State, err)
	}
	if err := f.svc.DeleteTemporary(bg, ""); err != nil {
		t.Fatal(err)
	}
	if rows, _, err := f.svc.List(bg); err != nil || len(rows) != 1 || rows[0].ID != ref.ChatID {
		t.Errorf("List = %+v, %v, want the kept chat", rows, err)
	}
}

func TestDeleteTemporaryStopsTheAnswerAndRemovesEverything(t *testing.T) {
	f := newFixture(t, installed, providertest.Turn{Text: []string{"so far"}, Hang: true})
	var forgotten []string
	f.svc = New(Config{Store: f.store, Engine: f.eng, Config: f.cfg, Files: f.files,
		Models:      func(context.Context) ([]provider.Model, error) { return installed, nil },
		ForgetCache: func(id string) { forgotten = append(forgotten, id) }})
	ordinary := f.seedChat("Trip")
	a, err := f.files.Put(bg, attachments.Upload{Name: "zanzibarmarker.md", Data: []byte("# Notes")})
	if err != nil {
		t.Fatal(err)
	}
	ref := f.send(SendInput{RequestID: "r1", Text: "hello", Attachments: []string{a.ID}, Temporary: true})
	f.asked()

	if err := f.svc.DeleteTemporary(bg, ""); err != nil {
		t.Fatal(err)
	}

	seen := f.waitFor("chat.deleted", "system")
	if !slices.ContainsFunc(seen, func(e event.Event) bool { return e.Type == "run.finished" && e.Stream == "run:"+ref.RunID }) {
		t.Error("the answer did not finish before the delete")
	}
	if _, _, err := f.svc.Get(bg, ref.ChatID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Get = %v, want ErrNotFound", err)
	}
	if _, err := f.files.Text(bg, a.ID); !errors.Is(err, attachments.ErrNotFound) {
		t.Errorf("Text of its file = %v, want attachments.ErrNotFound", err)
	}
	if !slices.Equal(forgotten, []string{ref.ChatID}) {
		t.Errorf("forgotten = %q, want the chat", forgotten)
	}
	if _, _, err := f.svc.Get(bg, ordinary); err != nil {
		t.Errorf("Get of an ordinary chat = %v", err)
	}
	// Its files' rows go after the chat's, so their names must not stay in the write-ahead log either.
	for _, name := range []string{store.FileName, store.FileName + "-wal"} {
		data, err := os.ReadFile(filepath.Join(f.dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "zanzibarmarker") {
			t.Errorf("%s still holds the file's name", name)
		}
	}
}

func TestDeleteTemporaryGoesOnAfterAFailure(t *testing.T) {
	f := newFixture(t, installed)
	keep, stuck, last := f.seedTemporary("one"), f.seedTemporary("two"), f.seedTemporary("three")
	f.useWriter(f.store.Log(), failingWriter{f.store, stuck})

	err := f.svc.DeleteTemporary(bg, keep)
	if err == nil || !strings.Contains(err.Error(), stuck) || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("DeleteTemporary = %v, want the stuck chat's error", err)
	}
	if got := f.temporaryChats(); !slices.Equal(got, []string{keep, stuck}) {
		t.Errorf("temporary chats = %q, want %q gone", got, last)
	}
}

func TestUpdateStoresACustomSamplingAndRemembersIt(t *testing.T) {
	f := newFixture(t, installed, answer)
	ref := f.send(SendInput{RequestID: "r1", Model: "m1", Text: "hello"})
	f.waitFor("run.finished", "run:"+ref.RunID)

	custom := func() event.ChatOptions {
		return event.ChatOptions{Thinking: true, Effort: "medium", Preset: "custom",
			Sampling: &event.ChatSampling{Temperature: ptr(0.4), Seed: ptr(int64(7))}}
	}
	o := custom()
	chat, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Options: &o})
	if err != nil {
		t.Fatal(err)
	}
	if !chat.Options.Equal(custom()) {
		t.Fatalf("options = %+v, sampling %+v", chat.Options, chat.Options.Sampling)
	}
	last := config.Get[Settings](f.cfg, ID).LastOptions
	if last == nil || last.Preset != "custom" || !last.Sampling.Equal(custom().Sampling) {
		t.Fatalf("lastOptions = %+v", last)
	}

	// The same options again, as new pointers, write nothing.
	logLen := f.logLen()
	entry, err := f.cfg.Section(ID)
	if err != nil {
		t.Fatal(err)
	}
	o = custom()
	if _, _, err := f.svc.Update(bg, ref.ChatID, ChatChange{Options: &o}); err != nil {
		t.Fatal(err)
	}
	if got := f.logLen(); got != logLen {
		t.Errorf("log grew from %d to %d", logLen, got)
	}
	if again, _ := f.cfg.Section(ID); again.Rev != entry.Rev {
		t.Errorf("config rev went from %d to %d", entry.Rev, again.Rev)
	}

	// A new chat without options starts with it.
	second := f.send(SendInput{RequestID: "r2", Model: "m1", Text: "new"})
	if got := f.chatOptions(second.ChatID); got.Preset != "custom" || !got.Sampling.Equal(custom().Sampling) {
		t.Errorf("new chat options = %+v, sampling %+v", got, got.Sampling)
	}

	// Another preset keeps the values for the way back to custom.
	o = custom()
	o.Preset = "precise"
	chat, _, err = f.svc.Update(bg, ref.ChatID, ChatChange{Options: &o})
	if err != nil {
		t.Fatal(err)
	}
	if chat.Options.Preset != "precise" || !chat.Options.Sampling.Equal(custom().Sampling) {
		t.Errorf("options = %+v, sampling %+v", chat.Options, chat.Options.Sampling)
	}

	// An empty sampling is stored as none.
	o = custom()
	o.Sampling = &event.ChatSampling{}
	chat, _, err = f.svc.Update(bg, ref.ChatID, ChatChange{Options: &o})
	if err != nil {
		t.Fatal(err)
	}
	if chat.Options.Sampling != nil {
		t.Errorf("sampling = %+v, want nil", chat.Options.Sampling)
	}
}
