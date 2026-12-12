package chats

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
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
	st, err := store.Open(t.TempDir(), bus)
	if err != nil {
		t.Fatal(err)
	}
	_, events, cancel := bus.Subscribe(event.Filter{})
	discard := slog.New(slog.DiscardHandler)
	cfg := config.New(st, discard)
	config.Register[Settings, struct{}](cfg, ID, DefaultSettings(), nil)
	model := providertest.NewScripted(turns...)
	f := &fixture{t: t, store: st, cfg: cfg, events: events, list: list}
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

func TestNewChatWithoutOptionsStartsFromLastOptionsOrSearchesTheWeb(t *testing.T) {
	f := newFixture(t, installed, answer)
	f.setLastOptions(LastOptions{Thinking: false, Effort: "low", Preset: "creative"})
	ref := f.send(SendInput{RequestID: "r1", Text: "hello"})
	want := event.ChatOptions{Thinking: false, Effort: "low", Preset: "creative"}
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
	opts := event.ChatOptions{Thinking: false, Effort: "high", Preset: "precise", Instructions: "Be brief."}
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

func TestExportLeavesOutAnAnswersSearchPart(t *testing.T) {
	f := newFixture(t, installed)
	plain := f.seedChat("Trip")
	f.seedRun(plain, "m1", runDone, seedInput(plain, "one"), seedAnswer(plain, "a1", false))
	searched := f.seedChat("Trip")
	f.seedRun(searched, "m1", runDone, seedInput(searched, "one"), searchedAnswer(searched, "a1"))

	want, err := f.svc.Export(bg, plain)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.svc.Export(bg, searched); err != nil || got != want {
		t.Errorf("export =\n%s\nwant\n%s (err %v)", got, want, err)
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
