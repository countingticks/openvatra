package run

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/attachments"
	"github.com/countingticks/openvatra/core/internal/budget"
	"github.com/countingticks/openvatra/core/internal/engine"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/profile"
	"github.com/countingticks/openvatra/core/internal/provider"
	"github.com/countingticks/openvatra/core/internal/provider/providertest"
	"github.com/countingticks/openvatra/core/internal/sched"
	"github.com/countingticks/openvatra/core/internal/store"
	"github.com/countingticks/openvatra/core/internal/web"
)

var update = flag.Bool("update", false, "rewrite testdata/*.jsonl")

var bg = context.Background()

// clock is the fixed time the system prompt's date comes from.
var clock = time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)

const contextSize = 8192

// gated is the scripted model with some calls held at the door until the test lets them in: a model that is slow
// to start answering. Entered receives each call's number (from 1) as it arrives.
type gated struct {
	*providertest.Scripted
	mu      sync.Mutex
	calls   int
	hold    map[int]chan struct{}
	entered chan int
}

func (g *gated) Complete(ctx context.Context, req provider.Request, emit func(provider.Delta)) (provider.Result, error) {
	g.mu.Lock()
	g.calls++
	n, gate := g.calls, g.hold[g.calls]
	g.mu.Unlock()
	g.entered <- n
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
		}
	}
	return g.Scripted.Complete(ctx, req, emit)
}

// holdCall makes call n wait until the returned func is called.
func (g *gated) holdCall(n int) func() {
	ch := make(chan struct{})
	g.mu.Lock()
	g.hold[n] = ch
	g.mu.Unlock()
	return func() { close(ch) }
}

// counter is a fake provider.Counter: it records each text it counts and answers with the estimate, or err.
type counter struct {
	mu    sync.Mutex
	texts []string
	err   error
	// onFirst runs inside the first count, as the load that counting causes would; nil = nothing.
	onFirst func()
}

func (c *counter) Count(_ context.Context, _ string, text string) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.texts = append(c.texts, text)
	if len(c.texts) == 1 && c.onFirst != nil {
		c.onFirst()
	}
	if c.err != nil {
		return 0, c.err
	}
	return budget.EstimateTokens(text), nil
}

func (c *counter) calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.texts)
}

// blockingWriter is the store as the engine's Writer; after block, DeleteChat waits until released.
type blockingWriter struct {
	*store.Store
	mu      sync.Mutex
	entered chan struct{}
	release chan struct{}
}

func (b *blockingWriter) DeleteChat(ctx context.Context, chatID string) error {
	b.mu.Lock()
	entered, release := b.entered, b.release
	b.mu.Unlock()
	if release != nil {
		entered <- struct{}{}
		<-release
	}
	return b.Store.DeleteChat(ctx, chatID)
}

// block makes the next DeleteChat calls signal entered, then wait for release before they delete.
func (b *blockingWriter) block() (entered <-chan struct{}, release func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.entered, b.release = make(chan struct{}, 8), make(chan struct{})
	ch := b.release
	return b.entered, func() { close(ch) }
}

type fixture struct {
	t            *testing.T
	store        *store.Store
	writer       *blockingWriter // the engine's Writer, over store
	bus          *event.Bus
	model        *gated
	sched        *sched.FIFO
	schedMu      sync.Mutex
	schedStates  []sched.State // every state f.sched has reported, oldest first
	modelErrs    map[string]error
	size         int // the context size the model reports, read at each call
	counter      *counter
	reqN         int // request ids say has used
	eng          *Engine
	events       <-chan event.Event
	seen         []event.Event // every event waitFor has read, in order
	step         time.Duration // when set, each call of the engine's clock moves it forward by this much
	clockMu      sync.Mutex
	ticks        time.Duration
	personas     map[string]string      // the personas' texts by name; read at each run's first answer
	profiles     *profile.Registry      // the engine's profiles: noTitles unless a test wants titles
	thinking     provider.Thinking      // what the model reports about thinking; the zero value is none
	sampling     provider.ModelSampling // the model's default sampling; the zero value is none
	instructions string                 // the user's global instructions; read at each run's first answer
	files        *fakeFiles             // the engine's Files; nil until a test sets one before newEngine
	vision       bool                   // whether the model reports it sees images, read at each call
	blind        map[string]bool        // models that never see images, whatever vision says
	search       *fakeSearch            // the engine's Searcher; nil until a test sets one before newEngine
	index        *fakeIndex             // the engine's Index; nil until a test sets one before newEngine
	indexWait    time.Duration          // the engine's IndexWait
	links        *fakeLinker            // the engine's Links; nil until a test sets one before newEngine
	logger       *slog.Logger           // the engine's logger; nil = discard
	log          event.Log              // the engine's Log; nil = f.store.Log()

	// deltaTimer is the engine's DeltaTimer; nil = the real one.
	deltaTimer func(time.Duration, func()) func() bool
}

// readLog is a Log that records the after of each Read.
type readLog struct {
	event.Log
	mu     sync.Mutex
	afters []int64
}

func (l *readLog) Read(ctx context.Context, after int64, f event.Filter, limit int) ([]event.Event, error) {
	l.mu.Lock()
	l.afters = append(l.afters, after)
	l.mu.Unlock()
	return l.Log.Read(ctx, after, f, limit)
}

// emptyReadLog is a Log that calls a func once, after the first Read that finds nothing new.
type emptyReadLog struct {
	event.Log
	mu   sync.Mutex
	call func() // nil = nothing to call
}

func (l *emptyReadLog) onEmptyRead(call func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.call = call
}

func (l *emptyReadLog) Read(ctx context.Context, after int64, f event.Filter, limit int) ([]event.Event, error) {
	events, err := l.Log.Read(ctx, after, f, limit)
	if err != nil || len(events) > 0 {
		return events, err
	}
	l.mu.Lock()
	call := l.call
	l.call = nil
	l.mu.Unlock()
	if call != nil {
		call()
	}
	return events, nil
}

// fakeSearch is a Searcher over maps of query to results or error and of URL to page; a URL without a page fails.
// With gate set, each Fetch waits for it to close (or its ctx). It records the queries and URLs it was asked for.
type fakeSearch struct {
	mu      sync.Mutex
	results map[string][]web.Result
	errs    map[string]error
	pages   map[string]web.Page
	gate    chan struct{}
	queries []string
	fetches []string
}

func (fs *fakeSearch) Search(_ context.Context, query string, n int) ([]web.Result, error) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.queries = append(fs.queries, query)
	if err := fs.errs[query]; err != nil {
		return nil, err
	}
	return fs.results[query][:min(n, len(fs.results[query]))], nil
}

func (fs *fakeSearch) Fetch(ctx context.Context, url string) (web.Page, error) {
	fs.mu.Lock()
	fs.fetches = append(fs.fetches, url)
	gate := fs.gate
	page, ok := fs.pages[url]
	fs.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return web.Page{}, ctx.Err()
		}
	}
	if !ok {
		return web.Page{}, errors.New("fetch failed")
	}
	return page, nil
}

func (fs *fakeSearch) asked() []string {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return slices.Clone(fs.queries)
}

// searchOrNil is the fixture's fake search as a Searcher, or a nil interface when there is none.
func (f *fixture) searchOrNil() Searcher {
	if f.search == nil {
		return nil
	}
	return f.search
}

// useSearch gives the engine fs as its Searcher, answering with turns.
func (f *fixture) useSearch(fs *fakeSearch, turns ...providertest.Turn) *fakeSearch {
	f.search = fs
	f.newEngine(turns...)
	return fs
}

// manualTimers is a fake Config.DeltaTimer: a timer it arms fires only when the test calls fire.
type manualTimers struct {
	mu     sync.Mutex
	timers []*manualTimer
	armed  chan time.Duration // receives each armed timer's duration, after it is recorded
}

type manualTimer struct {
	f       func()
	stopped bool
}

func (m *manualTimers) arm(d time.Duration, f func()) func() bool {
	t := &manualTimer{f: f}
	m.mu.Lock()
	m.timers = append(m.timers, t)
	m.mu.Unlock()
	m.armed <- d
	return func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		was := !t.stopped
		t.stopped = true
		return was
	}
}

// fire runs every armed timer that was not stopped, once.
func (m *manualTimers) fire() {
	m.mu.Lock()
	var due []func()
	for _, t := range m.timers {
		if !t.stopped {
			t.stopped = true
			due = append(due, t.f)
		}
	}
	m.mu.Unlock()
	for _, f := range due {
		f()
	}
}

// useManualTimers gives the engine a DeltaTimer that fires only on fire, answering with turns.
func (f *fixture) useManualTimers(turns ...providertest.Turn) *manualTimers {
	m := &manualTimers{armed: make(chan time.Duration, 64)}
	f.deltaTimer = m.arm
	f.newEngine(turns...)
	return m
}

// fakeFiles is a Files over a map of id to text, and of id to name for images; Check and Claim record their calls.
type fakeFiles struct {
	mu       sync.Mutex
	texts    map[string]string
	images   map[string]string
	checks   [][]string // the ids of each Check
	chatIDs  []string   // the chat id of each Check
	claims   [][]string // chat id first, then the ids, of each Claim
	claimErr error
	projects map[string][]string // project id to its files' ids, newest first
	listed   []string            // the project id of each ProjectFiles
}

func (ff *fakeFiles) Check(_ context.Context, chatID string, ids []string) ([]event.Attachment, error) {
	ff.mu.Lock()
	defer ff.mu.Unlock()
	ff.checks = append(ff.checks, slices.Clone(ids))
	ff.chatIDs = append(ff.chatIDs, chatID)
	out := make([]event.Attachment, 0, len(ids))
	for _, id := range ids {
		if name, ok := ff.images[id]; ok {
			out = append(out, event.Attachment{ID: id, Kind: "image", Name: name, Mime: "image/png", Size: 1, Tokens: budget.ImageTokens})
			continue
		}
		text, ok := ff.texts[id]
		if !ok {
			return nil, attachments.ErrNotFound
		}
		out = append(out, event.Attachment{ID: id, Kind: "text", Name: id + ".txt", Size: int64(len(text)), Mime: "text/plain",
			Tokens: budget.EstimateTokens(budget.FileBlock(id+".txt", text))})
	}
	return out, nil
}

func (ff *fakeFiles) Claim(_ context.Context, chatID string, ids []string) error {
	ff.mu.Lock()
	defer ff.mu.Unlock()
	ff.claims = append(ff.claims, append([]string{chatID}, ids...))
	return ff.claimErr
}

func (ff *fakeFiles) Text(_ context.Context, id string) (string, error) {
	ff.mu.Lock()
	defer ff.mu.Unlock()
	if text, ok := ff.texts[id]; ok {
		return text, nil
	}
	return "", attachments.ErrNotFound
}

func (ff *fakeFiles) ProjectFiles(_ context.Context, projectID string) ([]event.Attachment, error) {
	ff.mu.Lock()
	defer ff.mu.Unlock()
	ff.listed = append(ff.listed, projectID)
	var out []event.Attachment
	for _, id := range ff.projects[projectID] {
		out = append(out, event.Attachment{ID: id, Kind: "text", Name: id + ".txt", Mime: "text/plain"})
	}
	return out, nil
}

// newFixture is an engine over a real store in a temporary folder, answering with turns.
func newFixture(t *testing.T, turns ...providertest.Turn) *fixture {
	t.Helper()
	bus := event.NewBus(4096)
	st, err := store.Open(t.TempDir(), bus)
	if err != nil {
		t.Fatal(err)
	}
	_, events, cancel := bus.Subscribe(event.Filter{})
	f := &fixture{t: t, store: st, writer: &blockingWriter{Store: st}, bus: bus, events: events,
		modelErrs: map[string]error{}, size: contextSize, counter: &counter{}, profiles: noTitles()}
	f.eng = f.newEngine(turns...)
	t.Cleanup(func() {
		f.eng.Close()
		cancel()
		st.Close()
	})
	return f
}

// newEngine replaces the fixture's engine and model with new ones on the same store, as a restarted core would.
func (f *fixture) newEngine(turns ...providertest.Turn) *Engine {
	f.model = &gated{Scripted: providertest.NewScripted(turns...), hold: map[int]chan struct{}{}, entered: make(chan int, 64)}
	f.schedMu.Lock()
	f.schedStates = nil
	f.schedMu.Unlock()
	f.sched = sched.NewFIFO(f.recordSched)
	log := f.log
	if log == nil {
		log = f.store.Log()
	}
	f.eng = New(Config{
		Log:    log,
		Views:  f.store,
		Writer: f.writer,
		Chat:   f.model,
		Model: func(_ context.Context, id string) (provider.Model, error) {
			if err := f.modelErrs[id]; err != nil {
				return provider.Model{}, err
			}
			return provider.Model{ID: id, Kind: provider.ModelChat, Context: f.size, Thinking: f.thinking, Sampling: f.sampling,
				Vision: f.vision && !f.blind[id]}, nil
		},
		Sched:        f.sched,
		Profiles:     f.profiles,
		Counter:      f.counter,
		Instructions: func() string { return f.instructions },
		Persona: func(name string) (string, bool) {
			text, ok := f.personas[name]
			return text, ok
		},
		Files:      f.filesOrNil(),
		Search:     f.searchOrNil(),
		Index:      f.indexOrNil(),
		IndexWait:  f.indexWait,
		Links:      f.linksOrNil(),
		Logger:     f.logger,
		DeltaTimer: f.deltaTimer,
		Now: func() time.Time {
			f.clockMu.Lock()
			defer f.clockMu.Unlock()
			t := clock.Add(f.ticks)
			f.ticks += f.step
			return t
		},
	})
	return f.eng
}

// recordSched records a state the scheduler reports.
func (f *fixture) recordSched(s sched.State) {
	f.schedMu.Lock()
	defer f.schedMu.Unlock()
	f.schedStates = append(f.schedStates, s)
}

// grants counts the times runID was given the lease: the recorded states where it became the holder.
func (f *fixture) grants(runID string) int {
	f.schedMu.Lock()
	defer f.schedMu.Unlock()
	n, prev := 0, ""
	for _, s := range f.schedStates {
		if s.Holder == runID && prev != runID {
			n++
		}
		prev = s.Holder
	}
	return n
}

// projectorFunc is a func as an event.Projector.
type projectorFunc func(tx *sql.Tx, e event.Event) error

func (p projectorFunc) Apply(tx *sql.Tx, e event.Event) error { return p(tx, e) }

var errProjector = errors.New("projector failed")

// failOn makes every append that holds an event of type typ fail, rolling back its transaction, until disarm.
func (f *fixture) failOn(typ string) (disarm func()) {
	var mu sync.Mutex
	armed := true
	f.store.AddProjector(projectorFunc(func(_ *sql.Tx, e event.Event) error {
		mu.Lock()
		defer mu.Unlock()
		if armed && e.Type == typ {
			return errProjector
		}
		return nil
	}))
	return func() {
		mu.Lock()
		defer mu.Unlock()
		armed = false
	}
}

// blockOn makes every append that holds an event of type typ wait inside its transaction until release; entered
// receives once per such event as it arrives.
func (f *fixture) blockOn(typ string) (entered <-chan struct{}, release func()) {
	in, gate := make(chan struct{}, 8), make(chan struct{})
	f.store.AddProjector(projectorFunc(func(_ *sql.Tx, e event.Event) error {
		if e.Type == typ {
			select {
			case in <- struct{}{}:
			default:
			}
			<-gate
		}
		return nil
	}))
	return in, func() { close(gate) }
}

// filesOrNil is the fixture's fake files as a Files, or a nil interface when there is none.
func (f *fixture) filesOrNil() Files {
	if f.files == nil {
		return nil
	}
	return f.files
}

// useFiles gives the engine a fakeFiles over texts.
func (f *fixture) useFiles(texts map[string]string, turns ...providertest.Turn) *fakeFiles {
	f.files = &fakeFiles{texts: texts}
	f.newEngine(turns...)
	return f.files
}

// resumeWithFiles starts a chat by hand whose first input carries files, then recovers and resumes its run, so the
// engine asks the model for it; the Send path takes attachments from Spec instead (a later change).
func (f *fixture) resumeWithFiles(text string, files ...event.Attachment) Ref {
	f.t.Helper()
	chatID, runID, req := store.NewID(), store.NewID(), store.NewID()
	events := []struct {
		stream string
		ps     []event.Payload
	}{
		{"chat:" + chatID, []event.Payload{event.ChatCreated{Model: "m1", Profile: "chat"}}},
		{"run:" + runID, []event.Payload{
			event.RunQueued{ChatID: chatID, Profile: "chat", Model: "m1", Origin: "user", RequestID: req},
			event.InputReceived{ChatID: chatID, Text: text, Attachments: files, RequestID: req}}},
	}
	for _, e := range events {
		if _, err := f.store.Log().Append(bg, e.stream, e.ps...); err != nil {
			f.t.Fatal(err)
		}
	}
	if err := f.eng.Recover(bg); err != nil {
		f.t.Fatal(err)
	}
	if err := f.eng.Resume(bg, runID); err != nil {
		f.t.Fatal(err)
	}
	f.waitFor("run.finished", runID)
	return Ref{RunID: runID, ChatID: chatID}
}

// noTitles is the built-in profiles with chat titles off, so a scripted turn is never spent on a title.
func noTitles() *profile.Registry {
	chat, _ := profile.Builtin().Get("chat")
	chat.Title = false
	return profile.Builtin().With(chat)
}

// newTitleFixture is newFixture with the built-in profiles: a chat's first run asks for a title.
func newTitleFixture(t *testing.T, turns ...providertest.Turn) *fixture {
	t.Helper()
	f := newFixture(t)
	f.profiles = profile.Builtin()
	f.newEngine(turns...)
	return f
}

func (f *fixture) start(s Spec) Ref {
	f.t.Helper()
	ref, err := f.eng.Start(bg, s)
	if err != nil {
		f.t.Fatalf("Start(%+v): %v", s, err)
	}
	return ref
}

// send starts a new chat on model m1.
func (f *fixture) send(text, requestID string) Ref {
	f.t.Helper()
	return f.start(Spec{Model: "m1", Text: text, RequestID: requestID})
}

// waitFor reads published events until one of type typ on runID's stream (any stream when "") arrives, for at
// most 5 s.
func (f *fixture) waitFor(typ, runID string) event.Event {
	f.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case e, ok := <-f.events:
			if !ok {
				f.t.Fatal("event subscription fell behind")
			}
			f.seen = append(f.seen, e)
			if e.Type == typ && (runID == "" || e.Stream == "run:"+runID) {
				return e
			}
		case <-deadline:
			f.t.Fatalf("no %s for run %q within 5 s", typ, runID)
		}
	}
}

func (f *fixture) finished(runID string) event.RunFinished {
	f.t.Helper()
	return decodeAs[event.RunFinished](f.t, f.waitFor("run.finished", runID))
}

func (f *fixture) entered() int {
	f.t.Helper()
	select {
	case n := <-f.model.entered:
		return n
	case <-time.After(5 * time.Second):
		f.t.Fatal("the model was not asked")
		return 0
	}
}

// qs is quotes without replies.
func qs(texts ...string) []event.Quote {
	quotes := make([]event.Quote, len(texts))
	for i, t := range texts {
		quotes[i] = event.Quote{Text: t}
	}
	return quotes
}

func decodeAs[T any](t *testing.T, e event.Event) T {
	t.Helper()
	var p T
	if err := json.Unmarshal(e.Data, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// stored is every durable event in the log, oldest first.
func (f *fixture) stored() []event.Event {
	f.t.Helper()
	events, err := f.store.Log().Read(bg, 0, event.Filter{}, 1000)
	if err != nil {
		f.t.Fatal(err)
	}
	return events
}

func (f *fixture) storedOf(typ string) []event.Event {
	var out []event.Event
	for _, e := range f.stored() {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

// seenOf is the events of type typ that waitFor has read on runID's stream.
func (f *fixture) seenOf(typ, runID string) []event.Event {
	var out []event.Event
	for _, e := range f.seen {
		if e.Type == typ && e.Stream == "run:"+runID {
			out = append(out, e)
		}
	}
	return out
}

func (f *fixture) runState(runID string) string {
	f.t.Helper()
	row, _, err := f.store.Run(bg, runID)
	if err != nil {
		f.t.Fatal(err)
	}
	return row.State
}

// prompt is the role and parts of each message of request i (from 0) after the system prompt: text as is, an image
// as <image:REF>, concatenated.
func (f *fixture) prompt(i int) []string {
	f.t.Helper()
	reqs := f.model.Requests()
	if i >= len(reqs) {
		f.t.Fatalf("only %d requests", len(reqs))
	}
	var out []string
	for _, m := range reqs[i].Messages[1:] {
		var b strings.Builder
		for _, p := range m.Parts {
			if p.Kind == provider.PartImage {
				b.WriteString("<image:" + p.Ref + ">")
			} else {
				b.WriteString(p.Text)
			}
		}
		out = append(out, m.Role+":"+b.String())
	}
	return out
}

// golden is one line of testdata/<name>.jsonl: an event with its ids replaced by stable names.
type golden struct {
	Type   string          `json:"type"`
	Stream string          `json:"stream"`
	Data   json.RawMessage `json:"data"`
}

// checkLog writes the log to testdata/<name>.jsonl with -update, and otherwise compares the event types, streams
// and states against it.
func (f *fixture) checkLog(name string) {
	f.t.Helper()
	names := map[string]string{}
	counts := map[string]int{}
	rename := func(kind, id string) string {
		if _, ok := names[id]; !ok {
			counts[kind]++
			names[id] = fmt.Sprintf("%s%d", kind, counts[kind])
		}
		return names[id]
	}
	var got []golden
	for _, e := range f.stored() {
		kind, id, _ := strings.Cut(e.Stream, ":")
		stream := kind + ":" + rename(kind, id)
		data := string(e.Data)
		for real, stable := range names {
			data = strings.ReplaceAll(data, real, stable)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(data), &m); err != nil {
			f.t.Fatal(err)
		}
		if stats, ok := m["stats"].(map[string]any); ok {
			stats["durationMs"] = 0 // the only field that changes between runs
		}
		raw, _ := json.Marshal(m)
		got = append(got, golden{Type: e.Type, Stream: stream, Data: raw})
	}

	path := filepath.Join("testdata", name+".jsonl")
	if *update {
		var b strings.Builder
		for _, g := range got {
			line, _ := json.Marshal(g)
			b.Write(line)
			b.WriteByte('\n')
		}
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
			f.t.Fatal(err)
		}
		return
	}
	file, err := os.Open(path)
	if err != nil {
		f.t.Fatalf("%v; run go -C core test ./internal/run -update", err)
	}
	defer file.Close()
	var want []golden
	sc := bufio.NewScanner(file)
	for sc.Scan() {
		var g golden
		if err := json.Unmarshal(sc.Bytes(), &g); err != nil {
			f.t.Fatal(err)
		}
		want = append(want, g)
	}
	summary := func(gs []golden) []string {
		var out []string
		for _, g := range gs {
			var p struct {
				State string          `json:"state"`
				Error *event.RunError `json:"error"`
			}
			json.Unmarshal(g.Data, &p)
			line := g.Stream + " " + g.Type + " " + p.State
			if p.Error != nil {
				line += " " + p.Error.Code
			}
			out = append(out, strings.TrimSpace(line))
		}
		return out
	}
	if g, w := summary(got), summary(want); !slices.Equal(g, w) {
		f.t.Fatalf("log differs from %s:\ngot\n%s\nwant\n%s", path, strings.Join(g, "\n"), strings.Join(w, "\n"))
	}
}

func TestStart(t *testing.T) {
	t.Run("the answered log line says how many prompt tokens came from the cache", func(t *testing.T) {
		f := newFixture(t)
		var buf lockedBuffer
		f.logger = slog.New(slog.NewTextHandler(&buf, nil))
		f.eng = f.newEngine(providertest.Turn{Text: []string{"ok"}, Usage: provider.Usage{PromptTokens: 40, Exact: true, CachedPromptTokens: 37}})
		ref := f.send("hi", "req-1")
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		if logged := buf.String(); !strings.Contains(logged, "run answered") || !strings.Contains(logged, "cachedPromptTokens=37") {
			t.Fatalf("log:\n%s", logged)
		}
		if got := completedOf(t, f, ref.RunID).Stats.CachedPromptTokens; got != 37 {
			t.Fatalf("stats have %d cached prompt tokens, want 37", got)
		}
	})
	t.Run("send → started, deltas numbered from 1, completed with stats, finished done", func(t *testing.T) {
		usage := provider.Usage{PromptTokens: 40, AnswerTokens: 3, Exact: true, TokensPerSecond: 12.5, FirstTokenMs: 30}
		f := newFixture(t, providertest.Turn{Reasoning: []string{"think"}, Text: []string{"Hel", "lo"}, Usage: usage})
		ref := f.send("hi", "req-1")
		if fin := f.finished(ref.RunID); fin.State != "done" || fin.Error != nil {
			t.Fatalf("finished %+v", fin)
		}
		var ns []int
		var completed event.MessageCompleted
		for _, e := range f.seen {
			switch e.Type {
			case "reasoning.delta":
				ns = append(ns, decodeAs[event.ReasoningDelta](t, e).N)
			case "message.delta":
				ns = append(ns, decodeAs[event.MessageDelta](t, e).N)
			case "message.completed":
				completed = decodeAs[event.MessageCompleted](t, e)
			}
		}
		if !slices.Equal(ns, []int{1, 2, 3}) {
			t.Fatalf("delta numbers %v", ns)
		}
		wantParts := []event.MessagePart{{Kind: "reasoning", Text: "think"}, {Kind: "text", Text: "Hello"}}
		s := completed.Stats
		if !slices.Equal(completed.Parts, wantParts) || completed.Partial || completed.Model != "m1" ||
			s.PromptTokens != 40 || s.AnswerTokens != 3 || !s.Exact || s.TokensPerSecond != 12.5 ||
			s.FirstTokenMs != 30 || s.ContextSize != contextSize {
			t.Fatalf("completed %+v", completed)
		}
		reqs := f.model.Requests()
		if len(reqs) != 1 || reqs[0].Model != "m1" ||
			!strings.Contains(reqs[0].Messages[0].Parts[0].Text, "Today is Saturday, 21 November 2026.") {
			t.Fatalf("requests %+v", reqs)
		}
		if got := f.prompt(0); !slices.Equal(got, []string{"user:hi"}) {
			t.Fatalf("prompt %v", got)
		}
		if ref.Seq != f.storedOf("input.received")[0].Seq {
			t.Fatalf("Ref.Seq %d is not the input's seq", ref.Seq)
		}
		f.checkLog("send_done")
	})

	t.Run("Start rejects bad input and an unknown chat", func(t *testing.T) {
		f := newFixture(t)
		cases := []struct {
			name string
			spec Spec
			want error
		}{
			{"empty request id", Spec{Model: "m1", Text: "hi"}, ErrBadInput},
			{"empty text", Spec{Model: "m1", RequestID: "r"}, ErrBadInput},
			{"all-space text", Spec{Model: "m1", Text: " \n\t ", RequestID: "r"}, ErrBadInput},
			{"text of 200,001 runes", Spec{Model: "m1", Text: strings.Repeat("ă", 200_001), RequestID: "r"}, ErrBadInput},
			{"new chat without a model", Spec{Text: "hi", RequestID: "r"}, ErrBadInput},
			{"unknown profile", Spec{Model: "m1", Text: "hi", RequestID: "r", Profile: "nope"}, ErrBadInput},
			{"unknown chat", Spec{ChatID: "missing", Text: "hi", RequestID: "r"}, store.ErrNotFound},
			{"a search that is not always", Spec{Model: "m1", Text: "hi", RequestID: "r", Search: "never"}, ErrBadInput},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := f.eng.Start(bg, tc.spec); !errors.Is(err, tc.want) {
					t.Fatalf("err = %v, want %v", err, tc.want)
				}
				if n := len(f.stored()); n != 0 {
					t.Fatalf("%d events appended", n)
				}
			})
		}
	})

	t.Run("the same request id twice returns the first run and writes nothing", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"a"}})
		first := f.send("hi", "req-1")
		f.finished(first.RunID)
		before := len(f.stored())
		again := f.send("hi", "req-1")
		row, _, err := f.store.Run(bg, first.RunID)
		if err != nil {
			t.Fatal(err)
		}
		if again.RunID != first.RunID || again.ChatID != first.ChatID || again.Seq != row.LastSeq {
			t.Fatalf("again = %+v, first = %+v, last seq %d", again, first, row.LastSeq)
		}
		if after := len(f.stored()); after != before {
			t.Fatalf("%d events before, %d after", before, after)
		}
	})

	t.Run("a message sent mid-answer is queued and answered by the same run", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"one!"}}, providertest.Turn{Text: []string{"two!"}})
		release := f.model.holdCall(1)
		ref := f.send("one", "req-1")
		f.entered()
		second := f.start(Spec{ChatID: ref.ChatID, Text: "two", RequestID: "req-2"})
		if second.RunID != ref.RunID {
			t.Fatalf("second input went to run %s, not %s", second.RunID, ref.RunID)
		}
		release()
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		if got := f.prompt(1); !slices.Equal(got, []string{"user:one", "assistant:one!", "user:two"}) {
			t.Fatalf("second prompt %v", got)
		}
		f.checkLog("queued_input")
	})

	t.Run("a quote is trimmed, stored on the input and sent above the text", func(t *testing.T) {
		f := newFixture(t, answer("a"))
		ref := f.start(Spec{Model: "m1", Quotes: qs("  q1\nq2 ", " second "), Text: "why?", RequestID: "req-1"})
		f.finished(ref.RunID)
		if got := decodeAs[event.InputReceived](t, f.storedOf("input.received")[0]); !slices.Equal(got.Quotes, qs("q1\nq2", "second")) {
			t.Fatalf("stored quote %q", got.Quotes)
		}
		if got := f.prompt(0); !slices.Equal(got, []string{"user:> q1\n> q2\n\n> second\n\nwhy?"}) {
			t.Fatalf("prompt %q", got)
		}
	})

	t.Run("a bad quote is refused before anything is appended", func(t *testing.T) {
		f := newFixture(t, answer("a"))
		first, _ := f.say("", "q1")
		cases := []struct {
			name string
			spec Spec
		}{
			{"only spaces", Spec{ChatID: first.ChatID, Text: "t", Quotes: qs("   ")}},
			{"4,001 runes", Spec{ChatID: first.ChatID, Text: "t", Quotes: qs(strings.Repeat("ă", 4_001))}},
			{"one of two quotes blank", Spec{ChatID: first.ChatID, Text: "t", Quotes: qs("q", " ")}},
			{"a blank text with quotes but no reply", Spec{ChatID: first.ChatID, Text: " ", Quotes: qs("q")}},
			{"a reply of 4,001 runes", Spec{ChatID: first.ChatID, Text: "t", Quotes: []event.Quote{{Text: "q", Reply: strings.Repeat("ă", 4_001)}}}},
			{"replace without text", Spec{ChatID: first.ChatID, Quotes: qs("q"), Replace: true}},
			{"replace without text, even with a reply", Spec{ChatID: first.ChatID, Quotes: []event.Quote{{Text: "q", Reply: "r"}}, Replace: true}},
		}
		for i, tc := range cases {
			before := len(f.stored())
			tc.spec.RequestID = fmt.Sprintf("bad-%d", i)
			if _, err := f.eng.Start(bg, tc.spec); !errors.Is(err, ErrBadInput) {
				t.Errorf("%s: err = %v, want ErrBadInput", tc.name, err)
			}
			if after := len(f.stored()); after != before {
				t.Errorf("%s: %d events appended", tc.name, after-before)
			}
		}
		ok := f.start(Spec{ChatID: first.ChatID, Text: "t", Quotes: qs("1", "2", "3", "4", strings.Repeat("ă", 4_000)), RequestID: "ok"})
		f.finished(ok.RunID)
		long := f.start(Spec{ChatID: first.ChatID, Text: "t", Quotes: []event.Quote{{Text: "q", Reply: strings.Repeat("ă", 4_000)}}, RequestID: "ok-reply"})
		f.finished(long.RunID)
	})

	t.Run("7 quotes are accepted", func(t *testing.T) {
		f := newFixture(t, answer("a"))
		ref := f.start(Spec{Model: "m1", Text: "t", Quotes: qs("1", "2", "3", "4", "5", "6", "7"), RequestID: "req-7"})
		f.finished(ref.RunID)
	})

	t.Run("a blank text is accepted when a quote has a reply", func(t *testing.T) {
		f := newFixture(t, answer("a"))
		ref := f.start(Spec{Model: "m1", Text: " ", Quotes: []event.Quote{{Text: " q ", Reply: " why? "}, {Text: "r"}}, RequestID: "req-1"})
		f.finished(ref.RunID)
		want := []event.Quote{{Text: "q", Reply: "why?"}, {Text: "r"}}
		if got := decodeAs[event.InputReceived](t, f.storedOf("input.received")[0]); !slices.Equal(got.Quotes, want) {
			t.Fatalf("stored quotes %v", got.Quotes)
		}
		if got := f.prompt(0); !slices.Equal(got, []string{"user:> q\n\nwhy?\n\n> r"}) {
			t.Fatalf("prompt %q", got)
		}
	})

	t.Run("an input queued into a running answer keeps its quote", func(t *testing.T) {
		f := newFixture(t, answer("one!"), answer("two!"))
		release := f.model.holdCall(1)
		ref := f.send("one", "req-1")
		f.entered()
		f.start(Spec{ChatID: ref.ChatID, Text: "two", Quotes: qs("q1", "q2"), RequestID: "req-2"})
		release()
		f.finished(ref.RunID)
		inputs := f.storedOf("input.received")
		if got := decodeAs[event.InputReceived](t, inputs[1]); !slices.Equal(got.Quotes, qs("q1", "q2")) {
			t.Fatalf("queued input %+v", got)
		}
	})

	t.Run("two Starts on one chat at once make one run", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"a"}}, providertest.Turn{Text: []string{"b"}},
			providertest.Turn{Text: []string{"c"}})
		first := f.send("hi", "req-1")
		f.finished(first.RunID)
		release := f.model.holdCall(2)
		refs := make(chan Ref, 2)
		for _, req := range []string{"req-2", "req-3"} {
			go func() {
				ref, err := f.eng.Start(bg, Spec{ChatID: first.ChatID, Text: req, RequestID: req})
				if err != nil {
					t.Error(err)
				}
				refs <- ref
			}()
		}
		a, b := <-refs, <-refs
		release()
		if a.RunID != b.RunID || a.RunID == first.RunID {
			t.Fatalf("runs %s and %s", a.RunID, b.RunID)
		}
		f.finished(a.RunID)
		if n := len(f.storedOf("run.queued")); n != 2 {
			t.Fatalf("%d runs queued, want 2", n)
		}
	})
}

func TestReasoningMs(t *testing.T) {
	reasoningMs := func(f *fixture) []int64 {
		var out []int64
		for _, e := range f.storedOf("message.completed") {
			out = append(out, decodeAs[event.MessageCompleted](t, e).Stats.ReasoningMs)
		}
		return out
	}

	t.Run("an answer with reasoning then text says how long the model thought", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Reasoning: []string{"a", "b"}, Text: []string{"x"}})
		f.step = time.Millisecond
		f.finished(f.send("hi", "req-1").RunID)
		if got := reasoningMs(f); len(got) != 1 || got[0] <= 0 {
			t.Fatalf("reasoningMs %v", got)
		}
	})

	t.Run("an answer with text only has no thinking time", func(t *testing.T) {
		f := newFixture(t, answer("x"))
		f.step = time.Millisecond
		f.finished(f.send("hi", "req-1").RunID)
		if got := reasoningMs(f); !slices.Equal(got, []int64{0}) {
			t.Fatalf("reasoningMs %v", got)
		}
	})

	t.Run("the second answer of a run measures its own reasoning", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Reasoning: []string{"a", "b"}, Text: []string{"one"}}, answer("two"))
		f.step = time.Millisecond
		release := f.model.holdCall(1)
		ref := f.send("one", "req-1")
		f.entered()
		f.start(Spec{ChatID: ref.ChatID, Text: "two", RequestID: "req-2"})
		release()
		f.finished(ref.RunID)
		if got := reasoningMs(f); len(got) != 2 || got[0] <= 0 || got[1] != 0 {
			t.Fatalf("reasoningMs %v", got)
		}
	})

	t.Run("a stop after some text keeps the thinking time on the partial answer", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Reasoning: []string{"a"}, Text: []string{"par"}, Hang: true})
		f.step = time.Millisecond
		ref := f.send("hi", "req-1")
		f.waitFor("message.delta", ref.RunID)
		if err := f.eng.Stop(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
		if got := reasoningMs(f); len(got) != 1 || got[0] <= 0 {
			t.Fatalf("reasoningMs %v", got)
		}
	})

	t.Run("a stop during reasoning keeps no answer", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Reasoning: []string{"a"}, Hang: true})
		ref := f.send("hi", "req-1")
		f.waitFor("reasoning.delta", ref.RunID)
		if err := f.eng.Stop(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
		if got := reasoningMs(f); len(got) != 0 {
			t.Fatalf("reasoningMs %v", got)
		}
	})
}

func TestStop(t *testing.T) {
	t.Run("stop mid-answer keeps the partial answer and finishes stopped", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"par", "tial"}, Hang: true})
		ref := f.send("hi", "req-1")
		f.waitFor("message.delta", ref.RunID)
		f.waitFor("message.delta", ref.RunID)
		if err := f.eng.Stop(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
		completed := f.storedOf("message.completed")
		if len(completed) != 1 {
			t.Fatalf("%d answers stored", len(completed))
		}
		if p := decodeAs[event.MessageCompleted](t, completed[0]); !p.Partial || textOf(p.Parts) != "partial" {
			t.Fatalf("answer %+v", p)
		}
		if s := f.runState(ref.RunID); s != "stopped" {
			t.Fatalf("state %s", s)
		}
		if err := f.eng.Stop(bg, ref.RunID); err != nil {
			t.Fatalf("stopping a finished run: %v", err)
		}
		if err := f.eng.Stop(bg, "missing"); !errors.Is(err, ErrRunNotFound) {
			t.Fatalf("stopping an unknown run: %v", err)
		}
		f.checkLog("stop_partial")
	})

	t.Run("stop while waiting for the lease finishes stopped without asking the model", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"x"}, Hang: true})
		a := f.send("first", "req-1")
		f.waitFor("message.delta", a.RunID)
		b := f.send("second", "req-2")
		waitUntil(t, func() bool { s := f.sched.State(); return len(s.Waiting) == 1 && s.Waiting[0].RunID == b.RunID })
		if err := f.eng.Stop(bg, b.RunID); err != nil {
			t.Fatal(err)
		}
		if s := f.runState(b.RunID); s != "stopped" {
			t.Fatalf("state %s", s)
		}
		if n := len(f.model.Requests()); n != 1 {
			t.Fatalf("the model was asked %d times", n)
		}
		if err := f.eng.Stop(bg, a.RunID); err != nil {
			t.Fatal(err)
		}
	})
}

func TestFailures(t *testing.T) {
	t.Run("a provider error mid-answer keeps the partial text, marks it failed and finishes failed with backend_failed", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"half"}, Err: errors.New("connection reset")})
		ref := f.send("hi", "req-1")
		fin := f.finished(ref.RunID)
		if fin.State != "failed" || fin.Error == nil || fin.Error.Code != "backend_failed" ||
			fin.Error.Message != "The model stopped answering." {
			t.Fatalf("finished %+v", fin)
		}
		msgs, _, _, err := f.store.Transcript(bg, ref.ChatID)
		if err != nil {
			t.Fatal(err)
		}
		if len(msgs) != 2 || !msgs[1].Partial || !msgs[1].Failed || !strings.Contains(string(msgs[1].Parts), "half") {
			t.Fatalf("messages %+v", msgs)
		}
		f.checkLog("fail_midway")
	})

	t.Run("an overflow with no older turns fails with context_exceeded", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Err: provider.ErrContextExceeded})
		ref := f.send("q1", "req-1")
		fin := f.finished(ref.RunID)
		if fin.State != "failed" || fin.Error == nil || fin.Error.Code != "context_exceeded" ||
			fin.Error.Message != "This chat is too long for this model, even after summarising." {
			t.Fatalf("finished %+v", fin)
		}
		if n := len(f.model.Requests()); n != 1 {
			t.Fatalf("%d requests, want 1", n)
		}
	})

	t.Run("an unknown model fails with model_not_found; a load error with model_load_failed", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Err: &provider.LoadError{Model: "m1", Err: errors.New("exit status 1")}})
		f.modelErrs["gone"] = fmt.Errorf("lookup: %w", provider.ErrUnknownModel)
		gone := f.start(Spec{Model: "gone", Text: "hi", RequestID: "req-1"})
		if fin := f.finished(gone.RunID); fin.Error == nil || fin.Error.Code != "model_not_found" ||
			fin.Error.Message != "This model is no longer in the models folder." {
			t.Fatalf("finished %+v", fin)
		}
		if n := len(f.model.Requests()); n != 0 {
			t.Fatalf("the model was asked %d times", n)
		}
		broken := f.send("hi", "req-2")
		if fin := f.finished(broken.RunID); fin.Error == nil || fin.Error.Code != "model_load_failed" ||
			fin.Error.Message != "The model failed to load. Check its settings." {
			t.Fatalf("finished %+v", fin)
		}
	})

	t.Run("a load that failed with a reason says it", func(t *testing.T) {
		reason := "The GPU ran out of memory while loading. Try a smaller context or placement."
		f := newFixture(t, providertest.Turn{Err: &provider.LoadError{Model: "m1", Err: &engine.StartError{Reason: reason}}})
		ref := f.send("hi", "req-1")
		if fin := f.finished(ref.RunID); fin.Error == nil || fin.Error.Code != "model_load_failed" || fin.Error.Message != reason {
			t.Fatalf("finished %+v", fin)
		}
	})

	t.Run("a refused model fails with model_load_failed and its reason", func(t *testing.T) {
		reason := "Not a complete model: it holds 1 of 49 layers."
		f := newFixture(t, providertest.Turn{Err: &provider.RefusedError{Model: "m1", Reason: reason}})
		ref := f.send("hi", "req-1")
		if fin := f.finished(ref.RunID); fin.Error == nil || fin.Error.Code != "model_load_failed" || fin.Error.Message != reason {
			t.Fatalf("finished %+v", fin)
		}
	})

	t.Run("a model lookup refused fails with its reason before the model is asked", func(t *testing.T) {
		reason := "Not a complete model: it holds 1 of 49 layers."
		f := newFixture(t, answer("a"))
		f.modelErrs["m1"] = &provider.RefusedError{Model: "m1", Reason: reason}
		ref := f.send("hi", "req-1")
		if fin := f.finished(ref.RunID); fin.Error == nil || fin.Error.Code != "model_load_failed" || fin.Error.Message != reason {
			t.Fatalf("finished %+v", fin)
		}
		if n := len(f.model.Requests()); n != 0 {
			t.Fatalf("the model was asked %d times", n)
		}
	})
}

func TestBudget(t *testing.T) {
	chatPrompt := func(t *testing.T) string {
		p, ok := profile.Builtin().Get("chat")
		if !ok {
			t.Fatal("no chat profile")
		}
		return p.SystemPrompt(clock)
	}

	t.Run("the first request's system message is the chat prompt and its cache key is the chat id", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"a"}})
		ref := f.send("hi", "req-1")
		f.finished(ref.RunID)
		req := f.model.Requests()[0]
		if req.Messages[0].Role != "system" || req.Messages[0].Parts[0].Text != chatPrompt(t) || req.CacheKey != ref.ChatID {
			t.Fatalf("request %+v", req)
		}
	})

	t.Run("a run with a queued second input counts the fixed part once", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"one!"}}, providertest.Turn{Text: []string{"two!"}})
		release := f.model.holdCall(1)
		ref := f.send("one", "req-1")
		f.entered()
		f.start(Spec{ChatID: ref.ChatID, Text: "two", RequestID: "req-2"})
		release()
		f.finished(ref.RunID)
		if n := len(f.model.Requests()); n != 2 {
			t.Fatalf("%d requests, want 2", n)
		}
		if n := f.counter.calls(); n != 1 {
			t.Fatalf("counted %d times, want 1", n)
		}
		if f.counter.texts[0] != chatPrompt(t) {
			t.Fatalf("counted %q", f.counter.texts[0])
		}
	})

	t.Run("a Count error still answers with the estimate", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"a"}})
		f.counter.err = errors.New("no tokenizer")
		ref := f.send("hi", "req-1")
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
	})

	t.Run("a fixed part over half of Room fails context_too_small without asking the model", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"a"}})
		f.size = 64 // Room 48: the chat prompt's ~38 tokens are over half
		ref := f.send("hi", "req-1")
		fin := f.finished(ref.RunID)
		if fin.State != "failed" || fin.Error == nil || fin.Error.Code != "context_too_small" ||
			fin.Error.Message != "This model's context is too small to chat. Pick a larger context in model settings." {
			t.Fatalf("finished %+v", fin)
		}
		if n := len(f.model.Requests()); n != 0 {
			t.Fatalf("the model was asked %d times", n)
		}
	})

	t.Run("an input over Room minus the fixed part fails message_too_long", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"a"}})
		ref := f.send(strings.Repeat("w", 25_000), "req-1") // ~7,143 tokens; Room is 6,144
		fin := f.finished(ref.RunID)
		if fin.State != "failed" || fin.Error == nil || fin.Error.Code != "message_too_long" ||
			fin.Error.Message != "This message is too long for this model." {
			t.Fatalf("finished %+v", fin)
		}
		if n := len(f.model.Requests()); n != 0 {
			t.Fatalf("the model was asked %d times", n)
		}
	})

	t.Run("a summary is in the system message and the turns before its first kept message are not sent", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"a1"}}, providertest.Turn{Text: []string{"a2"}},
			providertest.Turn{Text: []string{"a3"}})
		first := f.send("q1", "req-1")
		f.finished(first.RunID)
		second := f.start(Spec{ChatID: first.ChatID, Text: "q2", RequestID: "req-2"})
		f.finished(second.RunID)
		kept := f.storedOf("input.received")[1].Seq
		if _, err := f.store.Log().Append(bg, "run:"+second.RunID, event.CompactionCompleted{
			ChatID: first.ChatID, Summary: "They said q1.", FirstKeptSeq: kept, TokensBefore: 100, TokensAfter: 50,
		}); err != nil {
			t.Fatal(err)
		}
		third := f.start(Spec{ChatID: first.ChatID, Text: "q3", RequestID: "req-3"})
		f.finished(third.RunID)
		req := f.model.Requests()[2]
		if want := chatPrompt(t) + "\n\nSummary of the earlier conversation:\nThey said q1."; req.Messages[0].Parts[0].Text != want {
			t.Fatalf("system %q", req.Messages[0].Parts[0].Text)
		}
		if got := f.prompt(2); !slices.Equal(got, []string{"user:q2", "assistant:a2", "user:q3"}) {
			t.Fatalf("prompt %v", got)
		}
	})
}

func TestRunUsesTheSizeTheModelLoadedWith(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error // the counter's
		want int
	}{
		{"counting loads the model at a smaller size", nil, 4096},
		{"a failing counter keeps the first lookup's size", errors.New("no tokenizer"), contextSize},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, providertest.Turn{Text: []string{"a"}})
			f.counter.err = tc.err
			f.counter.onFirst = func() { f.size = 4096 }
			ref := f.send("hi", "req-1")
			if fin := f.finished(ref.RunID); fin.State != "done" {
				t.Fatalf("finished %+v", fin)
			}
			if got := f.storedAnswers()[0].Stats.ContextSize; got != tc.want {
				t.Fatalf("stored context size = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestContextUse(t *testing.T) {
	t.Run("after an exact answer, used is its prompt tokens plus the answer's estimate; nothing is counted", func(t *testing.T) {
		usage := provider.Usage{PromptTokens: 40, AnswerTokens: 3, Exact: true}
		f := newFixture(t, providertest.Turn{Text: []string{"Hello there"}, Usage: usage})
		ref, _ := f.say("", "hi")
		calls := f.counter.calls()
		use, err := f.eng.ContextUse(bg, ref.ChatID)
		if err != nil {
			t.Fatal(err)
		}
		used, size := use.Used, use.Size
		if want := 40 + budget.EstimateTokens("Hello there") + perMessageTokens; used != want || size != contextSize {
			t.Fatalf("used %d, size %d; want %d, %d", used, size, want, contextSize)
		}
		if use.Parts.MessageCount != 2 || use.Parts.System+use.Parts.Messages != used {
			t.Fatalf("parts = %+v, used %d", use.Parts, used)
		}
		if f.counter.calls() != calls {
			t.Fatal("ContextUse called the counter")
		}
	})

	t.Run("an answer's web results are not counted in the next prompt's known size", func(t *testing.T) {
		f := newFixture(t)
		chatID, runID, req := store.NewID(), store.NewID(), store.NewID()
		stats := event.MessageStats{PromptTokens: 5000, SearchTokens: 1200, Exact: true}
		for _, e := range []struct {
			stream string
			ps     []event.Payload
		}{
			{"chat:" + chatID, []event.Payload{event.ChatCreated{Model: "m1", Profile: "chat"}}},
			{"run:" + runID, []event.Payload{
				event.RunQueued{ChatID: chatID, Profile: "chat", Model: "m1", Origin: "user", RequestID: req},
				event.InputReceived{ChatID: chatID, Text: "hi", RequestID: req},
				event.RunStarted{ChatID: chatID},
				event.MessageCompleted{ChatID: chatID, Parts: []event.MessagePart{{Kind: "text", Text: "Hello there"}}, Model: "m1", Stats: stats},
				event.RunFinished{ChatID: chatID, State: "done"}}},
		} {
			if _, err := f.store.Log().Append(bg, e.stream, e.ps...); err != nil {
				t.Fatal(err)
			}
		}
		use, err := f.eng.ContextUse(bg, chatID)
		if err != nil {
			t.Fatal(err)
		}
		if want := 3800 + budget.EstimateTokens("Hello there") + perMessageTokens; use.Used != want {
			t.Fatalf("used %d, want %d", use.Used, want)
		}
	})

	for _, c := range []struct {
		name  string
		stats event.MessageStats
		known int
	}{
		{"an answer's web results and recalled messages are not counted in the next prompt's known size",
			event.MessageStats{PromptTokens: 5000, SearchTokens: 1200, RecallTokens: 300, Exact: true}, 3500},
		{"an answer's file passages are not counted in the next prompt's known size either",
			event.MessageStats{PromptTokens: 5000, SearchTokens: 1200, RecallTokens: 300, FileTokens: 500, Exact: true}, 3000},
		{"nor are the passages of the project's files",
			event.MessageStats{PromptTokens: 5000, FileTokens: 500, ProjectTokens: 700, Exact: true}, 3800},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			chatID, runID, req := store.NewID(), store.NewID(), store.NewID()
			for _, e := range []struct {
				stream string
				ps     []event.Payload
			}{
				{"chat:" + chatID, []event.Payload{event.ChatCreated{Model: "m1", Profile: "chat"}}},
				{"run:" + runID, []event.Payload{
					event.RunQueued{ChatID: chatID, Profile: "chat", Model: "m1", Origin: "user", RequestID: req},
					event.InputReceived{ChatID: chatID, Text: "hi", RequestID: req},
					event.RunStarted{ChatID: chatID},
					event.MessageCompleted{ChatID: chatID, Parts: []event.MessagePart{{Kind: "text", Text: "Hello there"}}, Model: "m1", Stats: c.stats},
					event.RunFinished{ChatID: chatID, State: "done"}}},
			} {
				if _, err := f.store.Log().Append(bg, e.stream, e.ps...); err != nil {
					t.Fatal(err)
				}
			}
			use, err := f.eng.ContextUse(bg, chatID)
			if err != nil {
				t.Fatal(err)
			}
			if want := c.known + budget.EstimateTokens("Hello there") + perMessageTokens; use.Used != want {
				t.Fatalf("used %d, want %d", use.Used, want)
			}
		})
	}

	t.Run("a model no longer installed gives size 0", func(t *testing.T) {
		f := newFixture(t, answer("a"))
		ref, _ := f.say("", "hi")
		f.modelErrs["m1"] = provider.ErrUnknownModel
		use, err := f.eng.ContextUse(bg, ref.ChatID)
		if err != nil || use.Size != 0 || use.Used == 0 {
			t.Fatalf("use %+v, err %v", use, err)
		}
	})

	t.Run("a refused model gives size 0", func(t *testing.T) {
		f := newFixture(t, answer("a"))
		ref, _ := f.say("", "hi")
		f.modelErrs["m1"] = &provider.RefusedError{Model: "m1", Reason: "This file is not a chat model"}
		use, err := f.eng.ContextUse(bg, ref.ChatID)
		if err != nil || use.Size != 0 {
			t.Fatalf("use %+v, err %v", use, err)
		}
	})
}

// retainedContext is the bus's retained chat.context for chatID, as a client subscribing now would get it.
func (f *fixture) retainedContext(chatID string) (event.ChatContext, bool) {
	f.t.Helper()
	filter, err := event.ParseFilter("chat:" + chatID)
	if err != nil {
		f.t.Fatal(err)
	}
	retained, _, cancel := f.bus.Subscribe(filter)
	cancel()
	for _, e := range retained {
		if e.Type == "chat.context" {
			return decodeAs[event.ChatContext](f.t, e), true
		}
	}
	return event.ChatContext{}, false
}

// contextOf is ContextUse for chatID as the chat.context it publishes.
func (f *fixture) contextOf(chatID string) event.ChatContext {
	f.t.Helper()
	use, err := f.eng.ContextUse(bg, chatID)
	if err != nil {
		f.t.Fatal(err)
	}
	return event.ChatContext{ChatID: chatID, Used: use.Used, Size: use.Size, Parts: event.ChatContextParts{
		System: use.Parts.System, Messages: use.Parts.Messages, MessageCount: use.Parts.MessageCount,
		Search: use.Parts.Search, Files: use.Parts.Files}}
}

// checkContext fails unless the retained chat.context of chatID equals ContextUse, and returns it.
func (f *fixture) checkContext(chatID string) event.ChatContext {
	f.t.Helper()
	got, ok := f.retainedContext(chatID)
	if want := f.contextOf(chatID); !ok || got != want {
		f.t.Fatalf("retained %+v (%v), want %+v", got, ok, want)
	}
	return got
}

func TestChatContext(t *testing.T) {
	t.Run("an answer leaves ContextUse retained, published after its message.completed", func(t *testing.T) {
		f := newFixture(t, answer("Hello there"))
		ref, _ := f.say("", "hi")
		f.checkContext(ref.ChatID)
		completed, last := -1, -1
		for i, e := range f.seen {
			switch {
			case e.Type == "message.completed" && e.Stream == "run:"+ref.RunID:
				completed = i
			case e.Type == "chat.context" && e.Stream == "chat:"+ref.ChatID:
				last = i
			}
		}
		if completed < 0 || last < completed {
			t.Fatalf("last chat.context at %d, message.completed at %d", last, completed)
		}
	})

	t.Run("a send with an attachment is retained before the answer", func(t *testing.T) {
		f := newFixture(t)
		text := "the attached notes"
		f.useFiles(map[string]string{"f1": text}, answer("ok"))
		release := f.model.holdCall(1)
		ref := f.start(Spec{Model: "m1", Text: "hi", Attachments: []string{"f1"}, RequestID: "req-1"})
		got, ok := f.retainedContext(ref.ChatID)
		if want := budget.EstimateTokens(budget.FileBlock("f1.txt", text)); !ok || got.Parts.MessageCount != 1 ||
			got.Parts.Files != want {
			t.Fatalf("retained %+v (%v), want 1 message and %d file tokens", got, ok, want)
		}
		release()
		f.finished(ref.RunID)
	})

	t.Run("the size the model loaded with is published before the answer ends", func(t *testing.T) {
		f := newFixture(t, answer("ok"))
		f.counter.onFirst = func() { f.size = 4096 }
		ref, _ := f.say("", "hi")
		for _, e := range f.seen {
			if e.Type == "message.completed" && e.Stream == "run:"+ref.RunID {
				break
			}
			if e.Type == "chat.context" && decodeAs[event.ChatContext](t, e).Size == 4096 {
				return
			}
		}
		t.Fatal("no chat.context with the size 4096 before message.completed")
	})

	t.Run("a rewind leaves ContextUse retained", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"))
		first, _ := f.say("", "q1")
		second, _ := f.say(first.ChatID, "q2")
		if _, err := f.eng.Rewind(bg, first.ChatID, second.RunID); err != nil {
			t.Fatal(err)
		}
		if got := f.checkContext(first.ChatID); got.Parts.MessageCount != 2 {
			t.Fatalf("message count %d, want 2", got.Parts.MessageCount)
		}
	})

	t.Run("a compaction leaves ContextUse retained, below the value before it", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"), answer(long("a3", 700)), answer("SUMMARY ONE"), answer("a4"))
		f.size = 2048
		first, _ := f.say("", long("q1", 700))
		f.say(first.ChatID, long("q2", 700))
		f.say(first.ChatID, long("q3", 700))
		release := f.model.holdCall(4) // the compaction request
		fourth := f.start(Spec{ChatID: first.ChatID, Text: long("q4", 1200), RequestID: "req-4"})
		before, ok := f.retainedContext(first.ChatID)
		if !ok {
			t.Fatal("nothing retained before the compaction")
		}
		release()
		if fin := f.finished(fourth.RunID); fin.State != "done" || len(f.storedOf("compaction.completed")) != 1 {
			t.Fatalf("finished %+v", fin)
		}
		if got := f.checkContext(first.ChatID); got.Used >= before.Used {
			t.Fatalf("used %d after the compaction, %d before", got.Used, before.Used)
		}
	})

	t.Run("a failed answer leaves ContextUse retained without it", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"half"}, Err: errors.New("connection reset")})
		ref := f.send("hi", "req-1")
		if fin := f.finished(ref.RunID); fin.State != "failed" {
			t.Fatalf("finished %+v", fin)
		}
		f.waitFor("chat.context", "") // the run's end publishes after run.finished
		if got := f.checkContext(ref.ChatID); got.Parts.MessageCount != 1 {
			t.Fatalf("message count %d, want 1", got.Parts.MessageCount)
		}
	})

	t.Run("a stopped answer leaves ContextUse retained with the partial answer", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"par", "tial"}, Hang: true})
		ref := f.send("hi", "req-1")
		f.waitFor("message.delta", ref.RunID)
		f.waitFor("message.delta", ref.RunID)
		if err := f.eng.Stop(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
		if got := f.checkContext(ref.ChatID); got.Parts.MessageCount != 2 {
			t.Fatalf("message count %d, want 2", got.Parts.MessageCount)
		}
	})

	t.Run("a web-searched answer's results are not counted", func(t *testing.T) {
		f := newFixture(t)
		f.useSearch(&fakeSearch{results: map[string][]web.Result{"a": hits("q", 2)}}, answer(`["a"]`), answer("ok"))
		ref, _ := f.searchSend("hello")
		if f.storedAnswers()[0].Stats.SearchTokens == 0 {
			t.Fatal("the answer had no web results")
		}
		if got := f.checkContext(ref.ChatID); got.Parts.Search != 0 {
			t.Fatalf("search %d, want 0", got.Parts.Search)
		}
	})

	t.Run("a model no longer installed publishes size 0", func(t *testing.T) {
		f := newFixture(t, answer("a"))
		ref, _ := f.say("", "hi")
		f.modelErrs["m1"] = provider.ErrUnknownModel
		f.eng.PublishContext(bg, ref.ChatID)
		if got := f.checkContext(ref.ChatID); got.Size != 0 {
			t.Fatalf("size %d, want 0", got.Size)
		}
	})

	t.Run("a chat that does not exist publishes nothing", func(t *testing.T) {
		f := newFixture(t)
		f.eng.PublishContext(bg, "missing")
		if got, ok := f.retainedContext("missing"); ok {
			t.Fatalf("retained %+v", got)
		}
	})

	t.Run("publishes racing the answer's end leave the last value", func(t *testing.T) {
		f := newFixture(t, answer("Hello there"))
		release := f.model.holdCall(1)
		ref := f.send("hi", "req-1")
		f.entered()
		var wg sync.WaitGroup
		for range 20 {
			wg.Go(func() { f.eng.PublishContext(bg, ref.ChatID) })
		}
		release()
		f.finished(ref.RunID)
		wg.Wait()
		f.checkContext(ref.ChatID)
	})
}

func TestPrompt(t *testing.T) {
	t.Run("the prompt leaves out reasoning, failed answers and the inputs queued behind the one being answered", func(t *testing.T) {
		f := newFixture(t,
			providertest.Turn{Text: []string{"bad"}, Err: errors.New("boom")},
			providertest.Turn{Reasoning: []string{"secret"}, Text: []string{"ans1"}},
			providertest.Turn{Text: []string{"ans2"}},
			providertest.Turn{Text: []string{"ans3"}},
		)
		failed := f.send("q0", "req-0")
		f.finished(failed.RunID)
		release := f.model.holdCall(2)
		ref := f.start(Spec{ChatID: failed.ChatID, Text: "one", RequestID: "req-1"})
		f.entered()
		f.entered()
		f.start(Spec{ChatID: failed.ChatID, Text: "two", RequestID: "req-2"})
		f.start(Spec{ChatID: failed.ChatID, Text: "three", RequestID: "req-3"})
		release()
		f.finished(ref.RunID)
		want := []string{"user:q0", "user:one", "assistant:ans1", "user:two"}
		if got := f.prompt(2); !slices.Equal(got, want) {
			t.Fatalf("prompt %v, want %v", got, want)
		}
	})
}

func TestRecoverAndResume(t *testing.T) {
	// interrupted starts a run, closes the engine mid-answer and recovers in a new one answering with turns.
	interrupted := func(t *testing.T, turns ...providertest.Turn) (*fixture, Ref) {
		f := newFixture(t, providertest.Turn{Text: []string{"cut"}, Hang: true})
		ref := f.send("hi", "req-1")
		f.waitFor("message.delta", ref.RunID)
		before := len(f.stored())
		f.eng.Close()
		if after := len(f.stored()); after != before || f.runState(ref.RunID) != "running" {
			t.Fatalf("Close wrote %d events; state %s", after-before, f.runState(ref.RunID))
		}
		f.newEngine(turns...)
		if err := f.eng.Recover(bg); err != nil {
			t.Fatal(err)
		}
		return f, ref
	}

	t.Run("Close then Recover in a new engine marks the run interrupted and asks nothing", func(t *testing.T) {
		f, ref := interrupted(t)
		if s := f.runState(ref.RunID); s != "interrupted" {
			t.Fatalf("state %s", s)
		}
		if n := len(f.model.Requests()); n != 0 {
			t.Fatalf("the model was asked %d times", n)
		}
		if p := f.storedOf("run.paused"); len(p) != 1 || decodeAs[event.RunPaused](t, p[0]).Reason != "interrupted" {
			t.Fatalf("paused %+v", p)
		}
		f.checkLog("interrupted")
	})

	t.Run("Resume asks again and finishes done; Resume of a done run is ErrNotInterrupted", func(t *testing.T) {
		f, ref := interrupted(t, providertest.Turn{Text: []string{"again"}})
		if err := f.eng.Resume(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		if got := f.prompt(0); !slices.Equal(got, []string{"user:hi"}) {
			t.Fatalf("prompt %v", got)
		}
		if err := f.eng.Resume(bg, ref.RunID); !errors.Is(err, ErrNotInterrupted) {
			t.Fatalf("Resume of a done run: %v", err)
		}
		if err := f.eng.Resume(bg, "missing"); !errors.Is(err, ErrRunNotFound) {
			t.Fatalf("Resume of an unknown run: %v", err)
		}
		if a := f.storedOf("chat.archived"); len(a) != 0 {
			t.Fatalf("a chat that wasn't archived got %d chat.archived", len(a))
		}
	})

	t.Run("Recover leaves an archived chat archived and Resume unarchives it before run.resumed", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"cut"}, Hang: true})
		ref := f.send("hi", "req-1")
		f.waitFor("message.delta", ref.RunID)
		f.eng.Close()
		f.archive(ref.ChatID)
		f.newEngine(providertest.Turn{Text: []string{"again"}})
		if err := f.eng.Recover(bg); err != nil {
			t.Fatal(err)
		}
		if f.archivedAt(ref.ChatID) == 0 {
			t.Fatal("Recover unarchived the chat")
		}
		before := len(f.stored())
		if err := f.eng.Resume(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
		f.wantUnarchive(before, "run.resumed")
		f.finished(ref.RunID)
		if f.archivedAt(ref.ChatID) != 0 {
			t.Fatal("the chat is still archived")
		}
	})

	t.Run("an answered run whose last compact request failed is failed with that error after Recover", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"cut"}, Hang: true})
		ref := f.send("hi", "req-1")
		f.waitFor("message.delta", ref.RunID)
		f.eng.Close()
		requested, err := f.store.Log().Append(bg, "run:"+ref.RunID,
			event.MessageCompleted{ChatID: ref.ChatID, Parts: []event.MessagePart{{Kind: "text", Text: "a1"}}, Model: "m1"},
			event.CompactRequested{ChatID: ref.ChatID})
		if err != nil {
			t.Fatal(err)
		}
		want := event.RunError{Code: "summary_failed", Message: "The earlier messages couldn't be summarised."}
		if _, err := f.store.Log().Append(bg, "run:"+ref.RunID,
			event.CompactionFailed{ChatID: ref.ChatID, RequestSeq: requested[1].Seq, Error: want}); err != nil {
			t.Fatal(err)
		}
		f.newEngine()
		if err := f.eng.Recover(bg); err != nil {
			t.Fatal(err)
		}
		if s := f.runState(ref.RunID); s != "failed" {
			t.Fatalf("state %s", s)
		}
		fin := f.storedOf("run.finished")
		if len(fin) != 1 {
			t.Fatalf("%d run.finished stored", len(fin))
		}
		if got := decodeAs[event.RunFinished](t, fin[0]).Error; got == nil || *got != want {
			t.Fatalf("error %+v, want %+v", got, want)
		}
		if p, n := len(f.storedOf("run.paused")), len(f.model.Requests()); p != 0 || n != 0 {
			t.Fatalf("%d run.paused stored, the model was asked %d times", p, n)
		}
	})

	t.Run("a new message to an interrupted chat resumes its run", func(t *testing.T) {
		f, ref := interrupted(t, providertest.Turn{Text: []string{"a1"}}, providertest.Turn{Text: []string{"a2"}})
		more := f.start(Spec{ChatID: ref.ChatID, Text: "more", RequestID: "req-2"})
		if more.RunID != ref.RunID {
			t.Fatalf("went to run %s, not %s", more.RunID, ref.RunID)
		}
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		if a, b := f.prompt(0), f.prompt(1); !slices.Equal(a, []string{"user:hi"}) ||
			!slices.Equal(b, []string{"user:hi", "assistant:a1", "user:more"}) {
			t.Fatalf("prompts %v then %v", a, b)
		}
	})
}

func TestSharing(t *testing.T) {
	t.Run("two chats share the lease: the second starts after the first finishes", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"a"}}, providertest.Turn{Text: []string{"b"}})
		release := f.model.holdCall(1)
		a := f.send("first", "req-1")
		f.entered()
		b := f.send("second", "req-2")
		waitUntil(t, func() bool {
			s := f.sched.State()
			return s.Holder == a.RunID && len(s.Waiting) == 1 && s.Waiting[0] == sched.Waiting{RunID: b.RunID, Why: waitWhy}
		})
		release()
		f.finished(a.RunID)
		f.finished(b.RunID)
		seqOf := func(typ, runID string) int64 {
			for _, e := range f.stored() {
				if e.Type == typ && e.Stream == "run:"+runID {
					return e.Seq
				}
			}
			t.Fatalf("no %s for %s", typ, runID)
			return 0
		}
		if seqOf("run.started", b.RunID) < seqOf("message.completed", a.RunID) {
			t.Fatal("the second run started before the first answered")
		}
		if got := f.prompt(1); !slices.Equal(got, []string{"user:second"}) {
			t.Fatalf("second prompt %v", got)
		}
	})

	t.Run("Partials returns the text so far with its n; a delta at or below n is the one already included", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Reasoning: []string{"hm"}, Text: []string{"ab", "cd"}, Hang: true})
		ref := f.send("hi", "req-1")
		var deltas []event.MessageDelta
		for len(deltas) < 2 {
			deltas = append(deltas, decodeAs[event.MessageDelta](t, f.waitFor("message.delta", ref.RunID)))
		}
		parts := f.eng.Partials(event.Filter{Streams: []string{"run:*"}})
		if len(parts) != 1 || parts[0].Type != "message.partial" || parts[0].Stream != "run:"+ref.RunID {
			t.Fatalf("partials %+v", parts)
		}
		p := decodeAs[event.MessagePartial](t, parts[0])
		if p.Text != "abcd" || p.Reasoning != "hm" || p.N != 3 {
			t.Fatalf("partial %+v", p)
		}
		var included strings.Builder
		for _, d := range deltas {
			if d.N <= p.N {
				included.WriteString(d.Text)
			}
		}
		if included.String() != p.Text {
			t.Fatalf("deltas up to n make %q, partial has %q", included.String(), p.Text)
		}
		if other := f.eng.Partials(event.Filter{Streams: []string{"run:other"}}); len(other) != 0 {
			t.Fatalf("partials for another stream %+v", other)
		}
		if err := f.eng.Stop(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
		if after := f.eng.Partials(event.Filter{}); len(after) != 0 {
			t.Fatalf("partials after stop %+v", after)
		}
	})
}

// say sends text to the chat (a new one when chatID is "") and waits for its run to finish.
func (f *fixture) say(chatID, text string) (Ref, event.RunFinished) {
	f.t.Helper()
	f.reqN++
	ref := f.start(Spec{ChatID: chatID, Model: "m1", Text: text, RequestID: fmt.Sprintf("req-%d", f.reqN)})
	return ref, f.finished(ref.RunID)
}

// long is name followed by filler, n runes in all.
func long(name string, n int) string { return name + " " + strings.Repeat("w", n-len(name)-1) }

// answer is a scripted answer with text.
func answer(text string) providertest.Turn { return providertest.Turn{Text: []string{text}} }

var overflow = providertest.Turn{Err: provider.ErrContextExceeded}

// compactions is the user message of every compaction request, in order.
func (f *fixture) compactions() []string {
	var out []string
	for _, r := range f.model.Requests() {
		if r.NoThinking {
			out = append(out, r.Messages[1].Parts[0].Text)
		}
	}
	return out
}

func TestCompaction(t *testing.T) {
	// A chat on a 2,048 window (Trigger 1,229, Target 768, one compaction piece ≤ 614): two short turns, a turn
	// of two 700-rune messages and a 1,200-rune fourth input take the prompt over Trigger. The last two turns
	// alone are over Target, so exactly they are kept, and the first two fit one compaction piece.
	longChat := func(t *testing.T, more ...providertest.Turn) (*fixture, string) {
		f := newFixture(t, append([]providertest.Turn{answer("a1"), answer("a2"), answer(long("a3", 700)),
			answer("SUMMARY ONE"), answer("a4")}, more...)...)
		f.size = 2048
		first, _ := f.say("", long("q1", 700))
		f.say(first.ChatID, long("q2", 700))
		f.say(first.ChatID, long("q3", 700))
		if _, fin := f.say(first.ChatID, long("q4", 1200)); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		return f, first.ChatID
	}

	t.Run("a long chat compacts before answering and keeps the last two turns", func(t *testing.T) {
		f, chatID := longChat(t)
		reqs := f.model.Requests()
		if len(reqs) != 5 || !reqs[3].NoThinking || reqs[3].CacheKey != chatID {
			t.Fatalf("requests %+v", reqs)
		}
		comp := f.compactions()[0]
		if !strings.HasPrefix(comp, "Previous summary:\nnone\n\n") || !strings.Contains(comp, "User: q1 ") ||
			!strings.Contains(comp, "Assistant: a2") || strings.Contains(comp, "q3") {
			t.Fatalf("compaction request %q", comp)
		}
		if sys := reqs[4].Messages[0].Parts[0].Text; !strings.HasSuffix(sys, "Summary of the earlier conversation:\nSUMMARY ONE") {
			t.Fatalf("system %q", sys)
		}
		want := []string{"user:" + long("q3", 700), "assistant:" + long("a3", 700), "user:" + long("q4", 1200)}
		if got := f.prompt(4); !slices.Equal(got, want) {
			t.Fatalf("answer prompt has %d messages: %.40v", len(got), got)
		}
		done := f.storedOf("compaction.completed")
		if len(done) != 1 {
			t.Fatalf("%d compactions stored", len(done))
		}
		c := decodeAs[event.CompactionCompleted](t, done[0])
		if c.Summary != "SUMMARY ONE" || c.FirstKeptSeq != f.storedOf("input.received")[2].Seq ||
			c.TokensAfter >= c.TokensBefore || c.TokensBefore <= 1229 {
			t.Fatalf("compaction %+v", c)
		}
		f.checkLog("compact")
	})

	t.Run("no message.delta or message.partial carries the compaction's text", func(t *testing.T) {
		f, _ := longChat(t)
		for _, e := range f.seen {
			if (e.Type == "message.delta" || e.Type == "message.partial") && strings.Contains(string(e.Data), "SUMMARY") {
				t.Fatalf("%s carries the summary: %s", e.Type, e.Data)
			}
		}
	})

	t.Run("the answer after a compaction reads the summary from its row", func(t *testing.T) {
		f, chatID := longChat(t, answer("a5"))
		f.eng.Close()
		rl := &readLog{Log: f.store.Log()}
		f.log = rl
		f.eng = f.newEngine(answer("a5"))
		if _, fin := f.say(chatID, "q5"); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		reqs := f.model.Requests()
		if len(reqs) != 1 {
			t.Fatalf("%d requests", len(reqs))
		}
		if sys := reqs[0].Messages[0].Parts[0].Text; !strings.HasSuffix(sys, "Summary of the earlier conversation:\nSUMMARY ONE") {
			t.Fatalf("system %q", sys)
		}
		summarySeq := f.storedOf("compaction.completed")[0].Seq
		rl.mu.Lock()
		defer rl.mu.Unlock()
		if slices.Contains(rl.afters, summarySeq-1) {
			t.Errorf("reads after %v include the summary's %d", rl.afters, summarySeq-1)
		}
	})

	t.Run("a second compaction in a later run passes the first summary as prev", func(t *testing.T) {
		f, chatID := longChat(t, answer("a5"), answer("SUMMARY TWO A"), answer("SUMMARY TWO B"), answer("a6"))
		f.say(chatID, long("q5", 1200))
		if _, fin := f.say(chatID, long("q6", 700)); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		comps := f.compactions()
		if len(comps) < 2 || !strings.HasPrefix(comps[1], "Previous summary:\nSUMMARY ONE\n\n") {
			t.Fatalf("compactions %.60q", comps)
		}
		if n := len(f.storedOf("compaction.completed")); n != 2 {
			t.Fatalf("%d compactions stored", n)
		}
	})

	t.Run("a history too large for one compaction call is summarised in two pieces", func(t *testing.T) {
		// Two 1,200-rune answers are over one piece's 614 together; only the long fourth input goes over Trigger.
		f := newFixture(t, answer(long("a1", 1200)), answer(long("a2", 1200)), answer(long("a3", 700)),
			answer("PIECE ONE"), answer("PIECE TWO"), answer("a4"))
		f.size = 2048
		first, _ := f.say("", "q1")
		f.say(first.ChatID, "q2")
		f.say(first.ChatID, "q3")
		if n := len(f.compactions()); n != 0 {
			t.Fatalf("%d compactions before the fourth input", n)
		}
		if _, fin := f.say(first.ChatID, long("q4", 1000)); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		comps := f.compactions()
		if len(comps) != 2 || !strings.HasPrefix(comps[0], "Previous summary:\nnone\n\n") ||
			!strings.HasPrefix(comps[1], "Previous summary:\nPIECE ONE\n\n") {
			t.Fatalf("compactions %.60q", comps)
		}
		done := f.storedOf("compaction.completed")
		if len(done) != 1 || decodeAs[event.CompactionCompleted](t, done[0]).Summary != "PIECE TWO" {
			t.Fatalf("compactions stored %+v", done)
		}
	})

	// shortChat is two answered turns under Trigger by estimate but over Target (three 1,000-rune inputs make
	// 938 tokens), so a forced plan has the first turn to summarise; the third input is answered with turns.
	q := func(n int) string { return long(fmt.Sprintf("q%d", n), 1000) }
	shortChat := func(t *testing.T, turns ...providertest.Turn) (*fixture, Ref) {
		f := newFixture(t, append([]providertest.Turn{answer("a1"), answer("a2")}, turns...)...)
		f.size = 2048
		first, _ := f.say("", q(1))
		f.say(first.ChatID, q(2))
		f.reqN++
		return f, f.start(Spec{ChatID: first.ChatID, Text: q(3), RequestID: "req-3"})
	}

	t.Run("a provider overflow on a short-by-estimate chat compacts and retries once", func(t *testing.T) {
		f, ref := shortChat(t, overflow, answer("SUM"), answer("a3"))
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		if got := f.prompt(4); !slices.Equal(got, []string{"user:" + q(2), "assistant:a2", "user:" + q(3)}) {
			t.Fatalf("retry prompt has %d messages", len(got))
		}
		if !f.model.Requests()[3].NoThinking {
			t.Fatal("the overflow was not followed by a compaction")
		}
		f.checkLog("overflow_retry")
	})

	t.Run("a second overflow fails context_exceeded", func(t *testing.T) {
		f, ref := shortChat(t, overflow, answer("SUM"), overflow)
		fin := f.finished(ref.RunID)
		if fin.State != "failed" || fin.Error == nil || fin.Error.Code != "context_exceeded" {
			t.Fatalf("finished %+v", fin)
		}
		reqs := f.model.Requests()[2:]
		if len(reqs) != 3 || reqs[0].NoThinking || !reqs[1].NoThinking || reqs[2].NoThinking {
			t.Fatalf("%d requests in the run", len(reqs))
		}
		f.checkLog("overflow_fail")
	})

	t.Run("a compaction call that errors fails context_exceeded and stores no summary", func(t *testing.T) {
		f, ref := shortChat(t, overflow, providertest.Turn{Err: errors.New("connection reset")})
		fin := f.finished(ref.RunID)
		if fin.State != "failed" || fin.Error == nil || fin.Error.Code != "context_exceeded" {
			t.Fatalf("finished %+v", fin)
		}
		if n := len(f.storedOf("compaction.completed")); n != 0 {
			t.Fatalf("%d compactions stored", n)
		}
	})

	t.Run("Stop during the compaction finishes stopped with no answer and no summary", func(t *testing.T) {
		f, ref := shortChat(t, overflow, providertest.Turn{Text: []string{"SUM"}, Hang: true})
		waitUntil(t, func() bool { return len(f.model.Requests()) == 4 })
		if parts := f.eng.Partials(event.Filter{}); len(parts) != 0 {
			t.Fatalf("partials during compaction %+v", parts)
		}
		if err := f.eng.Stop(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
		if s := f.runState(ref.RunID); s != "stopped" {
			t.Fatalf("state %s", s)
		}
		if a, c := len(f.storedOf("message.completed")), len(f.storedOf("compaction.completed")); a != 2 || c != 0 {
			t.Fatalf("%d answers and %d compactions stored", a, c)
		}
	})

	t.Run("Close during the compaction, then Recover and Resume, compacts again and answers", func(t *testing.T) {
		f, ref := shortChat(t, overflow, providertest.Turn{Text: []string{"SUM"}, Hang: true})
		waitUntil(t, func() bool { return len(f.model.Requests()) == 4 })
		f.eng.Close()
		f.newEngine(overflow, answer("SUM"), answer("a3"))
		if err := f.eng.Recover(bg); err != nil {
			t.Fatal(err)
		}
		if s := f.runState(ref.RunID); s != "interrupted" {
			t.Fatalf("state %s", s)
		}
		if err := f.eng.Resume(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		reqs := f.model.Requests()
		if len(reqs) != 3 || !reqs[1].NoThinking {
			t.Fatalf("%d requests after Resume", len(reqs))
		}
		if n := len(f.storedOf("compaction.completed")); n != 1 {
			t.Fatalf("%d compactions stored", n)
		}
	})
}

func TestATemporaryChatsPromptsArePrivateUntilItIsKept(t *testing.T) {
	// TestCompaction's long chat: the fourth input compacts before its answer.
	f := newFixture(t, answer("a1"), answer("a2"), answer(long("a3", 700)), answer("SUMMARY ONE"), answer("a4"), answer("a5"))
	f.size = 2048
	chatID := store.NewID()
	if _, err := f.store.Log().Append(bg, "chat:"+chatID,
		event.ChatCreated{Model: "m1", Profile: "chat", Temporary: true}); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{long("q1", 700), long("q2", 700), long("q3", 700), long("q4", 1200)} {
		if _, fin := f.say(chatID, text); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
	}
	reqs := f.model.Requests()
	if len(reqs) != 5 || !reqs[3].Summary {
		t.Fatalf("%d requests, want 5 with the summary fourth", len(reqs))
	}
	for i, r := range reqs {
		if !r.Private || r.CacheKey != chatID {
			t.Errorf("request %d: Private %v, CacheKey %q, want true and the chat's id", i, r.Private, r.CacheKey)
		}
	}

	if _, err := f.store.Log().Append(bg, "chat:"+chatID, event.ChatTemporary{}); err != nil {
		t.Fatal(err)
	}
	f.say(chatID, "q5")
	if last := f.model.Requests()[5]; last.Private || last.CacheKey != chatID {
		t.Errorf("after it was kept: Private %v, CacheKey %q, want false and the chat's id", last.Private, last.CacheKey)
	}
}

func TestCompactionAfterTheAnswer(t *testing.T) {
	// A chat on a 2,048 window (Trigger 1,229): three 1,400-rune answers take it over only after the third, and a
	// summary of the first turn takes it back under.
	a1, a2, a3 := long("a1", 1400), long("a2", 1400), long("a3", 1400)
	// thirdTurn asks q1 and q2, then starts q3 with model call hold (0 = none) held until release. turns answer from
	// call 4 on, the summary's.
	thirdTurn := func(t *testing.T, hold int, turns ...providertest.Turn) (f *fixture, ref Ref, release func()) {
		t.Helper()
		f = newFixture(t, append([]providertest.Turn{answer(a1), answer(a2), answer(a3)}, turns...)...)
		f.size = 2048
		release = f.model.holdCall(hold)
		first, _ := f.say("", "q1")
		f.say(first.ChatID, "q2")
		return f, f.start(Spec{ChatID: first.ChatID, Text: "q3", RequestID: "req-q3"}), release
	}
	// summarising is thirdTurn with the summary's call held: q3 is answered and its summary has started.
	summarising := func(t *testing.T, turns ...providertest.Turn) (*fixture, Ref, func()) {
		t.Helper()
		f, ref, release := thirdTurn(t, 4, turns...)
		f.waitFor("compaction.started", ref.RunID)
		return f, ref, release
	}
	done := func(t *testing.T, f *fixture, ref Ref) {
		t.Helper()
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
	}
	// stored fails unless n summaries are stored.
	stored := func(t *testing.T, f *fixture, n int) {
		t.Helper()
		if got := len(f.storedOf("compaction.completed")); got != n {
			t.Fatalf("%d compactions stored, want %d", got, n)
		}
	}
	hasSummary := func(t *testing.T, f *fixture, i int, summary string) {
		t.Helper()
		if sys := f.model.Requests()[i].Messages[0].Parts[0].Text; !strings.HasSuffix(sys,
			"Summary of the earlier conversation:\n"+summary) {
			t.Fatalf("system %q", sys)
		}
	}
	afterSummary := []string{"user:q2", "assistant:" + a2, "user:q3", "assistant:" + a3, "user:q4"}

	t.Run("an answer that leaves the chat over Trigger is followed by a summary in the same run", func(t *testing.T) {
		f, ref, _ := thirdTurn(t, 0, answer("SUMMARY"))
		done(t, f, ref)
		var order []string
		for _, e := range f.seen {
			switch e.Type {
			case "message.completed", "compaction.started", "compaction.completed", "run.finished":
				if e.Stream == "run:"+ref.RunID {
					order = append(order, e.Type)
				}
			}
		}
		if want := []string{"message.completed", "compaction.started", "compaction.completed", "run.finished"}; !slices.Equal(order, want) {
			t.Fatalf("events %v, want %v", order, want)
		}
		if s := decodeAs[event.CompactionStarted](t, f.seenOf("compaction.started", ref.RunID)[0]); s.ChatID != ref.ChatID {
			t.Fatalf("started %+v", s)
		}
		stored(t, f, 1)
		c := decodeAs[event.CompactionCompleted](t, f.storedOf("compaction.completed")[0])
		if c.Summary != "SUMMARY" || c.RequestSeq != 0 || c.FirstKeptSeq != f.storedOf("input.received")[1].Seq {
			t.Fatalf("compaction %+v", c)
		}
		if n := f.grants(ref.RunID); n != 1 {
			t.Fatalf("the run was given the lease %d times", n)
		}
		f.checkContext(ref.ChatID)
	})

	t.Run("an answer that leaves the chat under Trigger is followed by nothing", func(t *testing.T) {
		f := newFixture(t, answer(a1), answer(a2))
		f.size = 2048
		first, _ := f.say("", "q1")
		second, _ := f.say(first.ChatID, "q2")
		for _, ref := range []Ref{first, second} {
			if n := len(f.seenOf("compaction.started", ref.RunID)); n != 0 {
				t.Fatalf("%d compaction.started on run %s", n, ref.RunID)
			}
		}
		if n := len(f.model.Requests()); n != 2 || len(f.compactions()) != 0 {
			t.Fatalf("%d requests, %d of them compactions", n, len(f.compactions()))
		}
	})

	t.Run("the next message is answered with the summary in one model call", func(t *testing.T) {
		f, ref, _ := thirdTurn(t, 0, answer("SUMMARY"), answer("a4"))
		done(t, f, ref)
		if _, fin := f.say(ref.ChatID, "q4"); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		if n := len(f.model.Requests()); n != 5 {
			t.Fatalf("%d requests, want 5", n)
		}
		hasSummary(t, f, 4, "SUMMARY")
		if got := f.prompt(4); !slices.Equal(got, afterSummary) {
			t.Fatalf("prompt %.40q", got)
		}
	})

	t.Run("a failed summary ends nothing and the next message compacts", func(t *testing.T) {
		f, ref, _ := thirdTurn(t, 0, providertest.Turn{Err: errors.New("connection reset")},
			answer("PIECE ONE"), answer("PIECE TWO"), answer("a4"))
		done(t, f, ref)
		stored(t, f, 0)
		if n := len(f.storedOf("compaction.failed")); n != 0 {
			t.Fatalf("%d compaction.failed stored", n)
		}
		if _, fin := f.say(ref.ChatID, "q4"); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		if n := len(f.model.Requests()); n != 7 || len(f.compactions()) != 3 {
			t.Fatalf("%d requests, %d of them compactions", n, len(f.compactions()))
		}
		stored(t, f, 1)
		hasSummary(t, f, 6, "PIECE TWO")
	})

	t.Run("Stop during the summary finishes stopped with the answers whole and no summary", func(t *testing.T) {
		f, ref, _ := summarising(t, answer("SUMMARY"))
		if err := f.eng.Stop(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
		if s := f.runState(ref.RunID); s != "stopped" {
			t.Fatalf("state %s", s)
		}
		answers := f.storedOf("message.completed")
		if len(answers) != 3 {
			t.Fatalf("%d answers stored", len(answers))
		}
		for _, a := range answers {
			if decodeAs[event.MessageCompleted](t, a).Partial {
				t.Fatalf("answer %d is partial", a.Seq)
			}
		}
		stored(t, f, 0)
	})

	t.Run("a message sent during the summary is answered after it, in the same run", func(t *testing.T) {
		f, ref, release := summarising(t, answer("SUMMARY"), answer("a4"))
		if q4 := f.start(Spec{ChatID: ref.ChatID, Text: "q4", RequestID: "req-q4"}); q4.RunID != ref.RunID {
			t.Fatalf("went to run %s, not %s", q4.RunID, ref.RunID)
		}
		release()
		done(t, f, ref)
		if comps := f.compactions(); len(comps) != 1 || strings.Contains(comps[0], "q4") {
			t.Fatalf("compactions %.60q", comps)
		}
		hasSummary(t, f, 4, "SUMMARY")
		if got := f.prompt(4); !slices.Equal(got, afterSummary) {
			t.Fatalf("prompt %.40q", got)
		}
	})

	t.Run("a message sent while the summary is being planned doesn't move the cut", func(t *testing.T) {
		f := newFixture(t)
		log := &emptyReadLog{Log: f.store.Log()}
		f.log, f.size = log, 2048
		f.newEngine(answer(a1), answer(a2), answer(a3), answer("SUMMARY"), answer("a4"))
		first, _ := f.say("", "q1")
		f.say(first.ChatID, "q2")
		sent := make(chan error, 1)
		// The run's first read that finds nothing is the one that looks for inputs before the summary.
		log.onEmptyRead(func() {
			_, err := f.eng.Start(bg, Spec{ChatID: first.ChatID, Text: "q4", RequestID: "req-q4"})
			sent <- err
		})
		ref := f.start(Spec{ChatID: first.ChatID, Text: "q3", RequestID: "req-q3"})
		done(t, f, ref)
		if err := <-sent; err != nil {
			t.Fatal(err)
		}
		stored(t, f, 1)
		c := decodeAs[event.CompactionCompleted](t, f.storedOf("compaction.completed")[0])
		if want := f.storedOf("input.received")[1].Seq; c.FirstKeptSeq != want {
			t.Fatalf("first kept %d, want %d", c.FirstKeptSeq, want)
		}
		if got := f.prompt(4); !slices.Equal(got, afterSummary) {
			t.Fatalf("prompt %.40q", got)
		}
	})

	t.Run("a message sent while the answer is written is compacted for by its own step", func(t *testing.T) {
		f, ref, release := thirdTurn(t, 3, answer("PIECE ONE"), answer("PIECE TWO"), answer("a4"))
		for f.entered() != 3 {
		}
		f.start(Spec{ChatID: ref.ChatID, Text: "q4", RequestID: "req-q4"})
		release()
		done(t, f, ref)
		if n := len(f.seenOf("compaction.started", ref.RunID)); n != 0 {
			t.Fatalf("%d compaction.started", n)
		}
		stored(t, f, 1)
		if reqs := f.model.Requests(); len(reqs) != 6 || !reqs[3].NoThinking || !reqs[4].NoThinking || reqs[5].NoThinking {
			t.Fatalf("%d requests", len(reqs))
		}
		hasSummary(t, f, 5, "PIECE TWO")
		if got := f.prompt(5); !slices.Equal(got, afterSummary[2:]) {
			t.Fatalf("prompt %.40q", got)
		}
	})

	t.Run("a compact request that comes during the summary is served after it", func(t *testing.T) {
		f, ref, release := summarising(t, answer("SUMMARY"))
		// Compact refuses a chat of three turns, so the request is written as it would be.
		request, err := f.store.Log().Append(bg, "run:"+ref.RunID, event.CompactRequested{ChatID: ref.ChatID})
		if err != nil {
			t.Fatal(err)
		}
		release()
		done(t, f, ref)
		stored(t, f, 1)
		skipped := f.storedOf("compaction.skipped")
		if len(skipped) != 1 || decodeAs[event.CompactionSkipped](t, skipped[0]).RequestSeq != request[0].Seq ||
			skipped[0].Seq < f.storedOf("compaction.completed")[0].Seq {
			t.Fatalf("skipped %+v", skipped)
		}
	})

	t.Run("Close during the summary, then Recover, finishes done with no summary", func(t *testing.T) {
		f, ref, _ := summarising(t, answer("SUMMARY"))
		f.eng.Close()
		if s := f.runState(ref.RunID); s != "running" {
			t.Fatalf("state after Close %s", s)
		}
		f.newEngine()
		if err := f.eng.Recover(bg); err != nil {
			t.Fatal(err)
		}
		if s := f.runState(ref.RunID); s != "done" {
			t.Fatalf("state after Recover %s", s)
		}
		if n := len(f.storedOf("run.paused")); n != 0 {
			t.Fatalf("%d run.paused stored", n)
		}
		stored(t, f, 0)
	})
}

func TestCompactNow(t *testing.T) {
	// fourTurns is a chat of four short answered turns; the model then answers with more.
	fourTurns := func(t *testing.T, more ...providertest.Turn) (*fixture, string) {
		f := newFixture(t, append([]providertest.Turn{answer("a1"), answer("a2"), answer("a3"), answer("a4")}, more...)...)
		first, _ := f.say("", "q1")
		for _, q := range []string{"q2", "q3", "q4"} {
			f.say(first.ChatID, q)
		}
		return f, first.ChatID
	}
	compactNow := func(f *fixture, chatID string) Ref {
		f.t.Helper()
		ref, err := f.eng.Compact(bg, chatID, "")
		if err != nil {
			f.t.Fatalf("Compact: %v", err)
		}
		return ref
	}
	// enteredCall waits until call n has reached the model (held calls included).
	enteredCall := func(f *fixture, n int) {
		f.t.Helper()
		waitUntil(f.t, func() bool {
			f.model.mu.Lock()
			defer f.model.mu.Unlock()
			return f.model.calls >= n
		})
	}
	kept := []string{"user:q3", "assistant:a3", "user:q4", "assistant:a4"}
	hasSummary := func(t *testing.T, f *fixture, i int, summary string) {
		t.Helper()
		sys := f.model.Requests()[i].Messages[0].Parts[0].Text
		if !strings.HasSuffix(sys, "Summary of the earlier conversation:\n"+summary) {
			t.Fatalf("system %q", sys)
		}
	}

	t.Run("the summary is asked for under the chat's headings", func(t *testing.T) {
		f, chatID := fourTurns(t, answer("SUMMARY"))
		f.finished(compactNow(f, chatID).RunID)
		var system string
		for _, r := range f.model.Requests() {
			if r.Summary {
				system = r.Messages[0].Parts[0].Text
			}
		}
		if !strings.Contains(system, "Goal, Facts and numbers, Decisions, Open questions, User preferences.") ||
			strings.Contains(system, "{{") {
			t.Fatalf("system %q", system)
		}
	})

	t.Run("Compact summarises the first two turns and finishes done with no answer", func(t *testing.T) {
		f, chatID := fourTurns(t, answer("SUMMARY"))
		ref := compactNow(f, chatID)
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		comps := f.compactions()
		if len(comps) != 1 {
			t.Fatalf("compactions %q", comps)
		}
		for _, want := range []string{"User: q1", "Assistant: a1", "User: q2", "Assistant: a2"} {
			if !strings.Contains(comps[0], want) {
				t.Fatalf("compaction request %q lacks %q", comps[0], want)
			}
		}
		if strings.Contains(comps[0], "q3") {
			t.Fatalf("compaction request %q has q3", comps[0])
		}
		done := f.storedOf("compaction.completed")
		if len(done) != 1 || done[0].Stream != "run:"+ref.RunID {
			t.Fatalf("compactions stored %+v", done)
		}
		c := decodeAs[event.CompactionCompleted](t, done[0])
		if c.FirstKeptSeq != f.storedOf("input.received")[2].Seq || c.TokensAfter >= c.TokensBefore {
			t.Fatalf("compaction %+v", c)
		}
		if reqs := f.storedOf("compact.requested"); len(reqs) != 1 || reqs[0].Seq != ref.Seq+1 || c.RequestSeq != reqs[0].Seq {
			t.Fatalf("requests %+v, compaction requestSeq %d", reqs, c.RequestSeq)
		}
		if n := len(f.storedOf("message.completed")); n != 4 {
			t.Fatalf("%d answers stored", n)
		}
		if queued := f.storedOf("run.queued"); ref.Seq != queued[len(queued)-1].Seq {
			t.Fatalf("Ref.Seq %d is not the run.queued seq", ref.Seq)
		}
		f.checkLog("compact_now")
	})

	t.Run("a compact row is no message: the next prompt and the context count leave it out", func(t *testing.T) {
		f, chatID := fourTurns(t, answer("a5"))
		before, err := f.eng.ContextUse(bg, chatID)
		if err != nil {
			t.Fatal(err)
		}
		// The request alone (nothing summarised yet) leaves a compact row in the transcript.
		last := f.storedOf("run.queued")
		if _, err := f.store.Log().Append(bg, last[len(last)-1].Stream, event.CompactRequested{ChatID: chatID, Focus: "dates"}); err != nil {
			t.Fatal(err)
		}
		after, err := f.eng.ContextUse(bg, chatID)
		if err != nil {
			t.Fatal(err)
		}
		if after.Parts.MessageCount != before.Parts.MessageCount || after.Used != before.Used {
			t.Fatalf("context before %+v, after %+v", before, after)
		}
		f.say(chatID, "q5")
		want := []string{"user:q1", "assistant:a1", "user:q2", "assistant:a2", "user:q3", "assistant:a3", "user:q4", "assistant:a4", "user:q5"}
		if got := f.prompt(4); !slices.Equal(got, want) {
			t.Fatalf("prompt = %q, want %q", got, want)
		}
	})

	t.Run("three turns are ErrNothingToCompact and nothing is appended", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"), answer("a3"))
		first, _ := f.say("", "q1")
		f.say(first.ChatID, "q2")
		f.say(first.ChatID, "q3")
		before := len(f.stored())
		if _, err := f.eng.Compact(bg, first.ChatID, ""); !errors.Is(err, ErrNothingToCompact) {
			t.Fatalf("err = %v, want ErrNothingToCompact", err)
		}
		if after := len(f.stored()); after != before {
			t.Fatalf("%d events appended", after-before)
		}
	})

	t.Run("after Compact now a fifth turn is not enough; a sixth compacts again from the summary", func(t *testing.T) {
		f, chatID := fourTurns(t, answer("SUMMARY"), answer("a5"), answer("a6"), answer("SUMMARY TWO"))
		f.finished(compactNow(f, chatID).RunID)
		f.say(chatID, "q5")
		if _, err := f.eng.Compact(bg, chatID, ""); !errors.Is(err, ErrNothingToCompact) {
			t.Fatalf("err = %v, want ErrNothingToCompact", err)
		}
		f.say(chatID, "q6")
		if fin := f.finished(compactNow(f, chatID).RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		comps := f.compactions()
		if len(comps) != 2 || !strings.HasPrefix(comps[1], "Previous summary:\nSUMMARY\n\n") {
			t.Fatalf("compactions %q", comps)
		}
	})

	t.Run("Compact while an answer is written joins its run and summarises after the answer", func(t *testing.T) {
		f, chatID := fourTurns(t, answer("a5"), answer("SUMMARY"))
		release := f.model.holdCall(5)
		answering := f.start(Spec{ChatID: chatID, Text: "q5", RequestID: "req-5"})
		enteredCall(f, 5)
		ref := compactNow(f, chatID)
		if ref.RunID != answering.RunID || ref.Seq != f.storedOf("compact.requested")[0].Seq {
			t.Fatalf("ref %+v, want run %s at the request's seq", ref, answering.RunID)
		}
		before := len(f.stored())
		if _, err := f.eng.Compact(bg, chatID, ""); !errors.Is(err, ErrCompactPending) {
			t.Fatalf("second Compact: err = %v, want ErrCompactPending", err)
		}
		if after := len(f.stored()); after != before {
			t.Fatalf("%d events appended", after-before)
		}
		release()
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		answers, done := f.storedOf("message.completed"), f.storedOf("compaction.completed")
		if len(answers) != 5 || len(done) != 1 || answers[4].Seq > done[0].Seq {
			t.Fatalf("%d answers, %d compactions; a5 must come first", len(answers), len(done))
		}
		comp := f.compactions()[0]
		for _, want := range []string{"User: q1", "Assistant: a1", "User: q2", "User: q3", "Assistant: a3"} {
			if !strings.Contains(comp, want) {
				t.Fatalf("compaction request %q lacks %q", comp, want)
			}
		}
		if strings.Contains(comp, "q4") {
			t.Fatalf("compaction request %q has q4", comp)
		}
	})

	t.Run("Compact after a cut-off answer stops that run and starts a compact-only run", func(t *testing.T) {
		f, chatID := fourTurns(t, providertest.Turn{Text: []string{"cut"}, Hang: true})
		cut := f.start(Spec{ChatID: chatID, Text: "q5", RequestID: "req-5"})
		f.waitFor("message.delta", cut.RunID)
		f.eng.Close()
		f.newEngine(answer("SUMMARY"))
		if err := f.eng.Recover(bg); err != nil {
			t.Fatal(err)
		}
		ref := compactNow(f, chatID)
		if ref.RunID == cut.RunID {
			t.Fatal("the request went to the cut-off run")
		}
		if s := f.runState(cut.RunID); s != "stopped" {
			t.Fatalf("cut-off run %s", s)
		}
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		for i, r := range f.model.Requests() {
			if last := r.Messages[len(r.Messages)-1]; last.Role == "user" && last.Parts[0].Text == "q5" {
				t.Fatalf("request %d answers q5 again", i)
			}
		}
		if n := len(f.compactions()); n != 1 {
			t.Fatalf("%d compaction requests", n)
		}
		stopped, queued := f.storedOf("run.finished"), f.storedOf("run.queued")
		var cutFin event.Event
		for _, e := range stopped {
			if e.Stream == "run:"+cut.RunID {
				cutFin = e
			}
		}
		if q := queued[len(queued)-1]; q.Stream != "run:"+ref.RunID || q.Seq != cutFin.Seq+1 || ref.Seq != q.Seq {
			t.Fatalf("run.finished seq %d, run.queued %+v, Ref.Seq %d", cutFin.Seq, q, ref.Seq)
		}
	})

	t.Run("Compact after a cut-off answer whose run.queued fails keeps that run interrupted", func(t *testing.T) {
		f, chatID := fourTurns(t, providertest.Turn{Text: []string{"cut"}, Hang: true})
		cut := f.start(Spec{ChatID: chatID, Text: "q5", RequestID: "req-5"})
		f.waitFor("message.delta", cut.RunID)
		f.eng.Close()
		f.newEngine(answer("SUMMARY"))
		if err := f.eng.Recover(bg); err != nil {
			t.Fatal(err)
		}
		f.failOn("run.queued")
		if _, err := f.eng.Compact(bg, chatID, ""); !errors.Is(err, errProjector) {
			t.Fatalf("err = %v, want the append's error", err)
		}
		if s := f.runState(cut.RunID); s != "interrupted" {
			t.Fatalf("cut-off run %s", s)
		}
	})

	t.Run("Compact on a cut-off run of a three-turn chat is ErrNothingToCompact and the run stays interrupted", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"), providertest.Turn{Text: []string{"cut"}, Hang: true})
		first, _ := f.say("", "q1")
		f.say(first.ChatID, "q2")
		cut := f.start(Spec{ChatID: first.ChatID, Text: "q3", RequestID: "req-3"})
		f.waitFor("message.delta", cut.RunID)
		f.eng.Close()
		f.newEngine()
		if err := f.eng.Recover(bg); err != nil {
			t.Fatal(err)
		}
		before := len(f.stored())
		if _, err := f.eng.Compact(bg, first.ChatID, ""); !errors.Is(err, ErrNothingToCompact) {
			t.Fatalf("err = %v, want ErrNothingToCompact", err)
		}
		if after := len(f.stored()); after != before {
			t.Fatalf("%d events appended", after-before)
		}
		if s := f.runState(cut.RunID); s != "interrupted" {
			t.Fatalf("state %s", s)
		}
	})

	t.Run("a focus over 1,000 runes is ErrBadFocus; a trimmed focus is stored", func(t *testing.T) {
		f, chatID := fourTurns(t, answer("SUMMARY"))
		before := len(f.stored())
		if _, err := f.eng.Compact(bg, chatID, strings.Repeat("é", 1001)); !errors.Is(err, ErrBadFocus) {
			t.Fatalf("1,001 runes: err = %v, want ErrBadFocus", err)
		}
		if after := len(f.stored()); after != before {
			t.Fatalf("%d events appended", after-before)
		}
		ref, err := f.eng.Compact(bg, chatID, "  dates  ")
		if err != nil {
			t.Fatal(err)
		}
		f.finished(ref.RunID)
		if got := decodeAs[event.CompactRequested](t, f.storedOf("compact.requested")[0]).Focus; got != "dates" {
			t.Fatalf("focus %q", got)
		}
	})

	t.Run("a focus of 1,000 runes is accepted", func(t *testing.T) {
		f, chatID := fourTurns(t, answer("SUMMARY"))
		ref, err := f.eng.Compact(bg, chatID, strings.Repeat("é", 1000))
		if err != nil {
			t.Fatal(err)
		}
		f.finished(ref.RunID)
	})

	t.Run("an unknown chat is store.ErrNotFound", func(t *testing.T) {
		f := newFixture(t)
		if _, err := f.eng.Compact(bg, "missing", ""); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("unknown chat: err = %v", err)
		}
	})

	t.Run("an input sent while compacting joins the run and is answered after the summary", func(t *testing.T) {
		f, chatID := fourTurns(t, answer("SUMMARY"), answer("a5"))
		release := f.model.holdCall(5)
		ref := compactNow(f, chatID)
		enteredCall(f, 5)
		sent := f.start(Spec{ChatID: chatID, Text: "q5", RequestID: "req-5"})
		if sent.RunID != ref.RunID {
			t.Fatalf("the input went to run %s, not the compact run %s", sent.RunID, ref.RunID)
		}
		release()
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		hasSummary(t, f, 5, "SUMMARY")
		if got := f.prompt(5); !slices.Equal(got, append(slices.Clone(kept), "user:q5")) {
			t.Fatalf("answer prompt %v", got)
		}
		if strings.Contains(f.compactions()[0], "q5") {
			t.Fatal("the input sent while compacting was summarised")
		}
	})

	t.Run("two inputs sent while compacting move no cut and are both answered after the summary", func(t *testing.T) {
		f, chatID := fourTurns(t, answer("SUMMARY"), answer("a5"), answer("a6"))
		release := f.model.holdCall(5)
		ref := compactNow(f, chatID)
		enteredCall(f, 5)
		for _, q := range []string{"q5", "q6"} {
			if sent := f.start(Spec{ChatID: chatID, Text: q, RequestID: "req-" + q}); sent.RunID != ref.RunID {
				t.Fatalf("%s went to run %s, not the compact run %s", q, sent.RunID, ref.RunID)
			}
		}
		release()
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		comp := f.compactions()[0]
		for _, want := range []string{"User: q1", "Assistant: a1", "User: q2", "Assistant: a2"} {
			if !strings.Contains(comp, want) {
				t.Fatalf("compaction request %q lacks %q", comp, want)
			}
		}
		for _, not := range []string{"q3", "q5", "q6"} {
			if strings.Contains(comp, not) {
				t.Fatalf("compaction request %q has %s", comp, not)
			}
		}
		c := decodeAs[event.CompactionCompleted](t, f.storedOf("compaction.completed")[0])
		if c.FirstKeptSeq != f.storedOf("input.received")[2].Seq {
			t.Fatalf("compaction %+v, want the cut at q3", c)
		}
		if got := f.prompt(5); !slices.Equal(got, append(slices.Clone(kept), "user:q5")) {
			t.Fatalf("first answer prompt %v", got)
		}
		if got := f.prompt(6); !slices.Equal(got, append(slices.Clone(kept), "user:q5", "assistant:a5", "user:q6")) {
			t.Fatalf("second answer prompt %v", got)
		}
	})

	t.Run("Stop during the compaction finishes stopped with no summary", func(t *testing.T) {
		f, chatID := fourTurns(t, answer("SUMMARY"))
		f.model.holdCall(5)
		ref := compactNow(f, chatID)
		enteredCall(f, 5)
		if err := f.eng.Stop(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
		if s := f.runState(ref.RunID); s != "stopped" {
			t.Fatalf("state %s", s)
		}
		if n := len(f.storedOf("compaction.completed")); n != 0 {
			t.Fatalf("%d compactions stored", n)
		}
	})

	t.Run("a compaction call that fails ends the run failed with summary_failed", func(t *testing.T) {
		f, chatID := fourTurns(t, providertest.Turn{Err: errors.New("boom")})
		fin := f.finished(compactNow(f, chatID).RunID)
		if fin.State != "failed" || fin.Error == nil || fin.Error.Code != "summary_failed" ||
			fin.Error.Message != "The earlier messages couldn't be summarised." {
			t.Fatalf("finished %+v", fin)
		}
		failed := f.storedOf("compaction.failed")
		if len(failed) != 1 {
			t.Fatalf("%d compaction.failed stored", len(failed))
		}
		if c := decodeAs[event.CompactionFailed](t, failed[0]); c.RequestSeq != f.storedOf("compact.requested")[0].Seq ||
			c.Error != *fin.Error {
			t.Fatalf("compaction.failed %+v, run error %+v", c, fin.Error)
		}
	})

	t.Run("a compaction call that fails with an input behind it answers the input and finishes done", func(t *testing.T) {
		f, chatID := fourTurns(t, providertest.Turn{Err: errors.New("boom")}, answer("a5"))
		release := f.model.holdCall(5)
		ref := compactNow(f, chatID)
		enteredCall(f, 5)
		f.start(Spec{ChatID: chatID, Text: "q5", RequestID: "req-5"})
		release()
		if fin := f.finished(ref.RunID); fin.State != "done" || fin.Error != nil {
			t.Fatalf("finished %+v", fin)
		}
		if n := len(f.storedOf("compaction.failed")); n != 1 {
			t.Fatalf("%d compaction.failed stored", n)
		}
		if got := f.prompt(5); !slices.Equal(got, []string{"user:q1", "assistant:a1", "user:q2", "assistant:a2",
			"user:q3", "assistant:a3", "user:q4", "assistant:a4", "user:q5"}) {
			t.Fatalf("answer prompt %v", got)
		}
	})

	t.Run("a request on an active run with nothing to summarise is skipped and the run answers its input", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"), answer("a3"))
		first, _ := f.say("", "q1")
		f.say(first.ChatID, "q2")
		release := f.model.holdCall(3)
		ref := f.start(Spec{ChatID: first.ChatID, Text: "q3", RequestID: "req-3"})
		enteredCall(f, 3)
		requested, err := f.store.Log().Append(bg, "run:"+ref.RunID, event.CompactRequested{ChatID: first.ChatID})
		if err != nil {
			t.Fatal(err)
		}
		release()
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		skipped := f.storedOf("compaction.skipped")
		if len(skipped) != 1 || decodeAs[event.CompactionSkipped](t, skipped[0]).RequestSeq != requested[0].Seq {
			t.Fatalf("skipped %+v", skipped)
		}
		if n, c := len(f.storedOf("message.completed")), len(f.compactions()); n != 3 || c != 0 {
			t.Fatalf("%d answers, %d compaction requests", n, c)
		}
	})

	t.Run("a request with a focus sends it in every piece and stores it on the compaction", func(t *testing.T) {
		f, chatID := fourTurns(t, answer("a5"), answer("SUMMARY"))
		release := f.model.holdCall(5)
		ref := f.start(Spec{ChatID: chatID, Text: "q5", RequestID: "req-5"})
		enteredCall(f, 5)
		requested, err := f.store.Log().Append(bg, "run:"+ref.RunID, event.CompactRequested{ChatID: chatID, Focus: "dates"})
		if err != nil {
			t.Fatal(err)
		}
		release()
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		comps := f.compactions()
		if len(comps) == 0 {
			t.Fatal("no compaction request")
		}
		for _, c := range comps {
			if !strings.HasSuffix(c, "\n\nFocus the summary on: dates\n\nWrite the new summary.") {
				t.Fatalf("compaction request %q", c)
			}
		}
		c := decodeAs[event.CompactionCompleted](t, f.storedOf("compaction.completed")[0])
		if c.Focus != "dates" || c.RequestSeq != requested[0].Seq {
			t.Fatalf("compaction %+v", c)
		}
	})

	t.Run("a request queued behind an answer summarises after it, and an input after the request waits", func(t *testing.T) {
		f, chatID := fourTurns(t, answer("a5"), answer("SUMMARY"), answer("a6"))
		release := f.model.holdCall(5)
		ref := f.start(Spec{ChatID: chatID, Text: "q5", RequestID: "req-5"})
		enteredCall(f, 5)
		if _, err := f.store.Log().Append(bg, "run:"+ref.RunID, event.CompactRequested{ChatID: chatID}); err != nil {
			t.Fatal(err)
		}
		if sent := f.start(Spec{ChatID: chatID, Text: "q6", RequestID: "req-6"}); sent.RunID != ref.RunID {
			t.Fatalf("q6 went to run %s, not %s", sent.RunID, ref.RunID)
		}
		release()
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		comp := f.compactions()[0]
		if !strings.Contains(comp, "User: q3") || strings.Contains(comp, "q4") || strings.Contains(comp, "q6") {
			t.Fatalf("compaction request %q", comp)
		}
		// a5 counts as a turn: the cut moves to q4, the last two turns being q4 and q5.
		c := decodeAs[event.CompactionCompleted](t, f.storedOf("compaction.completed")[0])
		if c.FirstKeptSeq != f.storedOf("input.received")[3].Seq {
			t.Fatalf("compaction %+v, want the cut at q4", c)
		}
		hasSummary(t, f, 6, "SUMMARY")
		if got := f.prompt(6); !slices.Equal(got, []string{"user:q4", "assistant:a4", "user:q5", "assistant:a5", "user:q6"}) {
			t.Fatalf("q6 prompt %v", got)
		}
		f.checkLog("compact_queued")
	})

	t.Run("a compact run left open by a closed engine is interrupted by Recover and Resume compacts", func(t *testing.T) {
		f, chatID := fourTurns(t, providertest.Turn{Text: []string{"SUM"}, Hang: true})
		ref := compactNow(f, chatID)
		waitUntil(t, func() bool { return len(f.model.Requests()) == 5 })
		f.eng.Close()
		f.newEngine(answer("SUMMARY"))
		if err := f.eng.Recover(bg); err != nil {
			t.Fatal(err)
		}
		if s := f.runState(ref.RunID); s != "interrupted" {
			t.Fatalf("state %s", s)
		}
		if err := f.eng.Resume(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		if done := f.storedOf("compaction.completed"); len(done) != 1 || decodeAs[event.CompactionCompleted](t, done[0]).Summary != "SUMMARY" {
			t.Fatalf("compactions stored %+v", done)
		}
	})

	t.Run("a send after Compact now has the summary and the last two turns", func(t *testing.T) {
		f, chatID := fourTurns(t, answer("SUMMARY"), answer("a5"))
		f.finished(compactNow(f, chatID).RunID)
		if _, fin := f.say(chatID, "q5"); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		hasSummary(t, f, 5, "SUMMARY")
		if got := f.prompt(5); !slices.Equal(got, append(slices.Clone(kept), "user:q5")) {
			t.Fatalf("prompt %v", got)
		}
	})

	t.Run("Rewind to the second turn retracts the compact run too: the next prompt has no summary", func(t *testing.T) {
		f, chatID := fourTurns(t, answer("SUMMARY"), answer("a5"))
		compacted := compactNow(f, chatID)
		f.finished(compacted.RunID)
		_, runs, _, err := f.store.Transcript(bg, chatID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.eng.Rewind(bg, chatID, runs[1].ID); err != nil {
			t.Fatal(err)
		}
		if got := f.retracted(chatID); !slices.Contains(got, compacted.RunID) {
			t.Fatalf("retracted %v", got)
		}
		f.say(chatID, "q5")
		if sys := f.model.Requests()[5].Messages[0].Parts[0].Text; strings.Contains(sys, "SUMMARY") {
			t.Fatalf("system %q", sys)
		}
		if got := f.prompt(5); !slices.Equal(got, []string{"user:q1", "assistant:a1", "user:q5"}) {
			t.Fatalf("prompt %v", got)
		}
	})

	t.Run("a compact run never titles the chat", func(t *testing.T) {
		f := newTitleFixture(t, answer("a1"), answer("Title"), answer("a2"), answer("a3"), answer("a4"), answer("SUMMARY"))
		first, _ := f.say("", "q1")
		for _, q := range []string{"q2", "q3", "q4"} {
			f.say(first.ChatID, q)
		}
		f.finished(compactNow(f, first.ChatID).RunID)
		if n := len(f.titleRequests()); n != 1 {
			t.Fatalf("%d title requests", n)
		}
	})
}

// titleRequests is every request that asked for a title, in order.
func (f *fixture) titleRequests() []provider.Request {
	var out []provider.Request
	for _, r := range f.model.Requests() {
		if len(r.Messages) > 0 && r.Messages[0].Parts[0].Text == titlePrompt {
			out = append(out, r)
		}
	}
	return out
}

func (f *fixture) chatTitle(chatID string) (title, source string) {
	f.t.Helper()
	chat, _, err := f.store.Chat(bg, chatID)
	if err != nil {
		f.t.Fatal(err)
	}
	return chat.Title, chat.TitleSource
}

func TestTitle(t *testing.T) {
	t.Run("a chat's first answer is followed by a title request and chat.titled auto, then run.finished done", func(t *testing.T) {
		f := newTitleFixture(t, answer("Lifetimes are scopes."), answer(`"Rust Borrow Checker Basics."`))
		ref := f.send("How does the borrow checker work?", "req-1")
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		reqs := f.model.Requests()
		if len(reqs) != 2 {
			t.Fatalf("%d requests, want 2", len(reqs))
		}
		r := reqs[1]
		if !r.NoThinking || r.MaxOut != 24 || r.Model != "m1" || len(r.Messages) != 2 ||
			r.Messages[0].Role != "system" || r.Messages[0].Parts[0].Text != titlePrompt ||
			r.Messages[1].Role != "user" || r.Messages[1].Parts[0].Text != "How does the borrow checker work?" {
			t.Fatalf("title request %+v", r)
		}
		if len(r.Schema) != 0 {
			t.Fatalf("title request has a schema: %s", r.Schema)
		}
		if title, source := f.chatTitle(ref.ChatID); title != "Rust Borrow Checker Basics" || source != "auto" {
			t.Fatalf("title %q (%s)", title, source)
		}
		for _, e := range f.seen {
			if (e.Type == "message.delta" || e.Type == "message.partial") && strings.Contains(string(e.Data), "Basics") {
				t.Fatalf("%s carries the title: %s", e.Type, e.Data)
			}
		}
		f.checkLog("title")
	})

	t.Run("a second run of the same chat makes no title request", func(t *testing.T) {
		f := newTitleFixture(t, answer("a1"), answer("Title One"), answer("a2"))
		first, _ := f.say("", "q1")
		if _, fin := f.say(first.ChatID, "q2"); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		if n := len(f.titleRequests()); n != 1 {
			t.Fatalf("%d title requests, want 1", n)
		}
	})

	t.Run("a chat renamed by the user before its first answer gets no title request", func(t *testing.T) {
		f := newTitleFixture(t, answer("a1"), answer("Unwanted"))
		release := f.model.holdCall(1)
		ref := f.send("q1", "req-1")
		f.entered()
		if _, err := f.store.Log().Append(bg, "chat:"+ref.ChatID, event.ChatTitled{Title: "Mine", Source: "user"}); err != nil {
			t.Fatal(err)
		}
		release()
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		if n := len(f.titleRequests()); n != 0 {
			t.Fatalf("%d title requests", n)
		}
		if title, source := f.chatTitle(ref.ChatID); title != "Mine" || source != "user" {
			t.Fatalf("title %q (%s)", title, source)
		}
	})

	t.Run("a failing title call leaves the cut title and the run finishes done", func(t *testing.T) {
		f := newTitleFixture(t, answer("a1"), providertest.Turn{Err: errors.New("connection reset")})
		ref := f.send("tell me a story about a fox", "req-1")
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		if title, source := f.chatTitle(ref.ChatID); title != "tell me a story about a fox" || source != "auto" {
			t.Fatalf("title %q (%s)", title, source)
		}
		if n := len(f.storedOf("chat.titled")); n != 0 {
			t.Fatalf("%d chat.titled stored", n)
		}
	})

	t.Run("a title call that never ends is cut at the timeout", func(t *testing.T) {
		old := titleTimeout
		titleTimeout = 50 * time.Millisecond
		t.Cleanup(func() { titleTimeout = old })
		f := newTitleFixture(t, answer("a1"), providertest.Turn{Text: []string{"Half"}, Hang: true})
		ref := f.send("q1", "req-1")
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		if n := len(f.storedOf("chat.titled")); n != 0 {
			t.Fatalf("%d chat.titled stored", n)
		}
		if title, _ := f.chatTitle(ref.ChatID); title != "q1" {
			t.Fatalf("title %q", title)
		}
	})

	t.Run("an input queued during the first answer is answered after the title, in the same run", func(t *testing.T) {
		f := newTitleFixture(t, answer("one!"), answer("Numbers"), answer("two!"))
		release := f.model.holdCall(1)
		ref := f.send("one", "req-1")
		f.entered()
		second := f.start(Spec{ChatID: ref.ChatID, Text: "two", RequestID: "req-2"})
		release()
		if fin := f.finished(ref.RunID); fin.State != "done" || second.RunID != ref.RunID {
			t.Fatalf("finished %+v; second run %s", fin, second.RunID)
		}
		reqs := f.model.Requests()
		if len(reqs) != 3 || reqs[0].NoThinking || !reqs[1].NoThinking || reqs[2].NoThinking {
			t.Fatalf("%d requests: %+v", len(reqs), reqs)
		}
		if got := f.prompt(2); !slices.Equal(got, []string{"user:one", "assistant:one!", "user:two"}) {
			t.Fatalf("second answer's prompt %v", got)
		}
		if title, _ := f.chatTitle(ref.ChatID); title != "Numbers" {
			t.Fatalf("title %q", title)
		}
	})

	t.Run("Stop while the title call hangs finishes stopped with the answer kept and no title", func(t *testing.T) {
		f := newTitleFixture(t, answer("a1"), providertest.Turn{Text: []string{"Half"}, Hang: true})
		ref := f.send("q1", "req-1")
		waitUntil(t, func() bool { return len(f.titleRequests()) == 1 })
		if err := f.eng.Stop(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
		if s := f.runState(ref.RunID); s != "stopped" {
			t.Fatalf("state %s", s)
		}
		completed := f.storedOf("message.completed")
		if len(completed) != 1 || decodeAs[event.MessageCompleted](t, completed[0]).Partial {
			t.Fatalf("answers %+v", completed)
		}
		if n := len(f.storedOf("chat.titled")); n != 0 {
			t.Fatalf("%d chat.titled stored", n)
		}
	})

	t.Run("Close during the title call, then Recover, finishes done with no title", func(t *testing.T) {
		f := newTitleFixture(t, answer("a1"), providertest.Turn{Text: []string{"Half"}, Hang: true})
		ref := f.send("q1", "req-1")
		waitUntil(t, func() bool { return len(f.titleRequests()) == 1 })
		f.eng.Close()
		if s := f.runState(ref.RunID); s != "running" {
			t.Fatalf("state after Close %s", s)
		}
		f.newEngine()
		if err := f.eng.Recover(bg); err != nil {
			t.Fatal(err)
		}
		if s := f.runState(ref.RunID); s != "done" {
			t.Fatalf("state after Recover %s", s)
		}
		if err := f.eng.Resume(bg, ref.RunID); !errors.Is(err, ErrNotInterrupted) {
			t.Fatalf("Resume of the finished run: %v", err)
		}
		if n := len(f.model.Requests()); n != 0 {
			t.Fatalf("the new engine asked %d times", n)
		}
		if titled, paused := len(f.storedOf("chat.titled")), len(f.storedOf("run.paused")); titled != 0 || paused != 0 {
			t.Fatalf("%d chat.titled and %d run.paused stored", titled, paused)
		}
	})
}

// replace sends Replace for the chat (edited to text when set) and waits for the new run to finish.
func (f *fixture) replace(chatID, text string) (Ref, event.RunFinished) {
	f.t.Helper()
	f.reqN++
	ref := f.start(Spec{ChatID: chatID, Text: text, RequestID: fmt.Sprintf("req-%d", f.reqN), Replace: true})
	return ref, f.finished(ref.RunID)
}

// retracted is the run ids of the chat's retracted messages, one per message, by seq.
func (f *fixture) retracted(chatID string) []string {
	f.t.Helper()
	msgs, _, _, err := f.store.Transcript(bg, chatID)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []string
	for _, m := range msgs {
		if m.Retracted {
			out = append(out, m.RunID)
		}
	}
	return out
}

func TestReplace(t *testing.T) {
	t.Run("after Compact now regenerate retracts the last turn, not the compact run, and keeps the summary", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"), answer("a3"), answer("a4"), answer("SUMMARY"), answer("a4 again"))
		first, _ := f.say("", "q1")
		f.say(first.ChatID, "q2")
		f.say(first.ChatID, "q3")
		fourth, _ := f.say(first.ChatID, "q4")
		compacted, err := f.eng.Compact(bg, first.ChatID, "")
		if err != nil {
			t.Fatal(err)
		}
		f.finished(compacted.RunID)
		if _, fin := f.replace(first.ChatID, ""); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		if got := f.retracted(first.ChatID); !slices.Equal(got, []string{fourth.RunID, fourth.RunID}) {
			t.Fatalf("retracted %v", got)
		}
		if sys := f.model.Requests()[5].Messages[0].Parts[0].Text; !strings.HasSuffix(sys, "Summary of the earlier conversation:\nSUMMARY") {
			t.Fatalf("system %q", sys)
		}
		if got := f.prompt(5); !slices.Equal(got, []string{"user:q3", "assistant:a3", "user:q4"}) {
			t.Fatalf("prompt %v", got)
		}
	})

	t.Run("regenerate retracts the last run and a new run answers the same input without the old answer", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"), answer("a2 again"))
		first, _ := f.say("", "q1")
		second, _ := f.say(first.ChatID, "q2")
		ref, fin := f.replace(first.ChatID, "")
		if fin.State != "done" || ref.RunID == second.RunID || ref.ChatID != first.ChatID {
			t.Fatalf("ref %+v, finished %+v", ref, fin)
		}
		if got := f.prompt(2); !slices.Equal(got, []string{"user:q1", "assistant:a1", "user:q2"}) {
			t.Fatalf("prompt %v", got)
		}
		if got := f.retracted(first.ChatID); !slices.Equal(got, []string{second.RunID, second.RunID}) {
			t.Fatalf("retracted %v", got)
		}
		inputs := f.storedOf("input.received")
		if ref.Seq != inputs[len(inputs)-1].Seq {
			t.Fatalf("Ref.Seq %d is not the new input's seq", ref.Seq)
		}
		f.checkLog("regenerate")
	})

	t.Run("edit sends the new text; the old input and answer are not in the prompt", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"), answer("a2 edited"))
		first, _ := f.say("", "q1")
		f.say(first.ChatID, "q2")
		if _, fin := f.replace(first.ChatID, "q2 better"); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		if got := f.prompt(2); !slices.Equal(got, []string{"user:q1", "assistant:a1", "user:q2 better"}) {
			t.Fatalf("prompt %v", got)
		}
	})

	t.Run("a last run with two inputs: regenerate sends both in order, edit replaces only the second", func(t *testing.T) {
		f := newFixture(t, answer("r1"), answer("r2"), answer("s1"), answer("s2"), answer("t1"), answer("t2"))
		release := f.model.holdCall(1)
		ref := f.send("one", "req-1")
		f.entered()
		f.start(Spec{ChatID: ref.ChatID, Text: "two", RequestID: "req-2"})
		release()
		f.finished(ref.RunID)

		regen := f.start(Spec{ChatID: ref.ChatID, RequestID: "re", Replace: true})
		f.finished(regen.RunID)
		var got []string
		for _, e := range f.storedOf("input.received") {
			if e.Stream == "run:"+regen.RunID {
				p := decodeAs[event.InputReceived](t, e)
				got = append(got, p.Text+"@"+p.RequestID)
			}
		}
		if !slices.Equal(got, []string{"one@re", "two@re:2"}) {
			t.Fatalf("regenerated inputs %v", got)
		}
		if a, b := f.prompt(2), f.prompt(3); !slices.Equal(a, []string{"user:one"}) ||
			!slices.Equal(b, []string{"user:one", "assistant:s1", "user:two"}) {
			t.Fatalf("prompts %v then %v", a, b)
		}

		edit := f.start(Spec{ChatID: ref.ChatID, Text: "TWO", RequestID: "ed", Replace: true})
		f.finished(edit.RunID)
		if got := f.prompt(5); !slices.Equal(got, []string{"user:one", "assistant:t1", "user:TWO"}) {
			t.Fatalf("edited prompt %v", got)
		}
	})

	t.Run("regenerate sends each input again with its own quote", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a1 again"))
		first := f.start(Spec{Model: "m1", Text: "why?", Quotes: qs("the part", "and this"), RequestID: "req-q"})
		f.finished(first.RunID)
		ref, _ := f.replace(first.ChatID, "")
		inputs := f.storedOf("input.received")
		got := decodeAs[event.InputReceived](t, inputs[len(inputs)-1])
		if inputs[len(inputs)-1].Stream != "run:"+ref.RunID || got.Text != "why?" || !slices.Equal(got.Quotes, qs("the part", "and this")) {
			t.Fatalf("regenerated input %+v", got)
		}
	})

	t.Run("replace with text drops the old quote unless named again", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"))
		first := f.start(Spec{Model: "m1", Text: "why?", Quotes: qs("the part"), RequestID: "req-q"})
		f.finished(first.RunID)
		f.replace(first.ChatID, "edited")
		inputs := f.storedOf("input.received")
		got := decodeAs[event.InputReceived](t, inputs[len(inputs)-1])
		if got.Text != "edited" || len(got.Quotes) != 0 {
			t.Fatalf("edited input %+v", got)
		}
	})

	// searchesOf is each stored input of runID as text@search.
	searchesOf := func(f *fixture, runID string) []string {
		var out []string
		for _, e := range f.storedOf("input.received") {
			if e.Stream == "run:"+runID {
				p := decodeAs[event.InputReceived](f.t, e)
				out = append(out, p.Text+"@"+p.Search)
			}
		}
		return out
	}

	for _, tt := range []struct{ name, first, again, text, want string }{
		{"an input that asked, written again without search, asks too", "always", "", "", "q1@always"},
		{"an input that didn't ask, written again with search, asks", "", "always", "", "q1@always"},
		{"an edited turn without search doesn't ask", "always", "", "edited", "edited@"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, answer("a1"), answer("a1 again"))
			first := f.start(Spec{Model: "m1", Text: "q1", RequestID: "req-1", Search: tt.first})
			f.finished(first.RunID)
			ref := f.start(Spec{ChatID: first.ChatID, Text: tt.text, RequestID: "re", Replace: true, Search: tt.again})
			f.finished(ref.RunID)
			if got := searchesOf(f, ref.RunID); !slices.Equal(got, []string{tt.want}) {
				t.Fatalf("inputs %v, want %v", got, tt.want)
			}
		})
	}

	for _, tt := range []struct {
		name, again string
		want        []string
	}{
		{"two inputs, the first asked, written again with search: both ask", "always",
			[]string{"one@always", "two@always"}},
		{"two inputs, the first asked, written again without search: only the first asks", "",
			[]string{"one@always", "two@"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, answer("r1"), answer("r2"), answer("s1"), answer("s2"))
			release := f.model.holdCall(1)
			ref := f.start(Spec{Model: "m1", Text: "one", RequestID: "req-1", Search: "always"})
			f.entered()
			f.start(Spec{ChatID: ref.ChatID, Text: "two", RequestID: "req-2"})
			release()
			f.finished(ref.RunID)

			regen := f.start(Spec{ChatID: ref.ChatID, RequestID: "re", Replace: true, Search: tt.again})
			f.finished(regen.RunID)
			if got := searchesOf(f, regen.RunID); !slices.Equal(got, tt.want) {
				t.Fatalf("inputs %v, want %v", got, tt.want)
			}
		})
	}

	t.Run("regenerate after a failed run asks its input again", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"half"}, Err: errors.New("connection reset")}, answer("whole"))
		first, fin := f.say("", "q1")
		if fin.State != "failed" {
			t.Fatalf("first finished %+v", fin)
		}
		if _, fin := f.replace(first.ChatID, ""); fin.State != "done" {
			t.Fatalf("retry finished %+v", fin)
		}
		if got := f.prompt(1); !slices.Equal(got, []string{"user:q1"}) {
			t.Fatalf("retry prompt %v", got)
		}
	})

	t.Run("a chat with a running or interrupted run is ErrChatBusy and nothing is appended", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"cut"}, Hang: true})
		ref := f.send("hi", "req-1")
		f.waitFor("message.delta", ref.RunID)
		check := func(state string) {
			t.Helper()
			before := len(f.stored())
			if _, err := f.eng.Start(bg, Spec{ChatID: ref.ChatID, RequestID: "re-" + state, Replace: true}); !errors.Is(err, ErrChatBusy) {
				t.Fatalf("%s: err = %v, want ErrChatBusy", state, err)
			}
			if after := len(f.stored()); after != before {
				t.Fatalf("%s: %d events appended", state, after-before)
			}
		}
		check("running")
		f.eng.Close()
		f.newEngine()
		if err := f.eng.Recover(bg); err != nil {
			t.Fatal(err)
		}
		check("interrupted")
	})

	t.Run("a chat with no messages left is ErrBadInput", func(t *testing.T) {
		f := newFixture(t, answer("a1"))
		ref, _ := f.say("", "q1")
		if _, err := f.store.Log().Append(bg, "chat:"+ref.ChatID, event.TurnRetracted{RunID: ref.RunID}); err != nil {
			t.Fatal(err)
		}
		before := len(f.stored())
		if _, err := f.eng.Start(bg, Spec{ChatID: ref.ChatID, RequestID: "re", Replace: true}); !errors.Is(err, ErrBadInput) {
			t.Fatalf("err = %v, want ErrBadInput", err)
		}
		if after := len(f.stored()); after != before {
			t.Fatalf("%d events appended", after-before)
		}
	})

	t.Run("Replace rejects a missing chat id, blank text and an unknown chat", func(t *testing.T) {
		f := newFixture(t)
		cases := []struct {
			name string
			spec Spec
			want error
		}{
			{"no chat id", Spec{RequestID: "r", Replace: true, Model: "m1"}, ErrBadInput},
			{"no request id", Spec{ChatID: "c", Replace: true}, ErrBadInput},
			{"blank text", Spec{ChatID: "c", RequestID: "r", Text: "  ", Replace: true}, ErrBadInput},
			{"text of 200,001 runes", Spec{ChatID: "c", RequestID: "r", Text: strings.Repeat("ă", 200_001), Replace: true}, ErrBadInput},
			{"unknown chat", Spec{ChatID: "missing", RequestID: "r", Replace: true}, store.ErrNotFound},
		}
		for _, tc := range cases {
			if _, err := f.eng.Start(bg, tc.spec); !errors.Is(err, tc.want) {
				t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
			}
		}
		if n := len(f.stored()); n != 0 {
			t.Fatalf("%d events appended", n)
		}
	})

	t.Run("the same request id twice returns the same run and appends nothing the second time", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a1 again"))
		first, _ := f.say("", "q1")
		spec := Spec{ChatID: first.ChatID, RequestID: "re", Replace: true}
		ref := f.start(spec)
		f.finished(ref.RunID)
		before := len(f.stored())
		again := f.start(spec)
		if again.RunID != ref.RunID || again.ChatID != ref.ChatID {
			t.Fatalf("again %+v, first %+v", again, ref)
		}
		if after := len(f.stored()); after != before {
			t.Fatalf("%d events appended", after-before)
		}
	})

	t.Run("a retracted run's compaction summary is not used; the earlier one is", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"), answer("a3"), answer("a3 again"))
		first, _ := f.say("", "q1")
		second, _ := f.say(first.ChatID, "q2")
		compact := func(runID, summary string, kept int64) {
			t.Helper()
			if _, err := f.store.Log().Append(bg, "run:"+runID, event.CompactionCompleted{
				ChatID: first.ChatID, Summary: summary, FirstKeptSeq: kept, TokensBefore: 100, TokensAfter: 50,
			}); err != nil {
				t.Fatal(err)
			}
		}
		compact(second.RunID, "EARLIER", f.storedOf("input.received")[1].Seq)
		third, _ := f.say(first.ChatID, "q3")
		compact(third.RunID, "RETRACTED", f.storedOf("input.received")[2].Seq)
		if _, fin := f.replace(first.ChatID, ""); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		if sys := f.model.Requests()[3].Messages[0].Parts[0].Text; !strings.HasSuffix(sys, "Summary of the earlier conversation:\nEARLIER") {
			t.Fatalf("system %q", sys)
		}
		if got := f.prompt(3); !slices.Equal(got, []string{"user:q2", "assistant:a2", "user:q3"}) {
			t.Fatalf("prompt %v", got)
		}
	})

	t.Run("replace from a run with two inputs sends only the edited text", func(t *testing.T) {
		f := newFixture(t, answer("r1"), answer("r2"), answer("a2"), answer("edited"))
		release := f.model.holdCall(1)
		ref := f.send("one", "one-1")
		f.entered()
		f.start(Spec{ChatID: ref.ChatID, Text: "two", RequestID: "one-2"})
		release()
		f.finished(ref.RunID)
		second, _ := f.say(ref.ChatID, "q2")

		edit := f.start(Spec{ChatID: ref.ChatID, Text: "ONE", RequestID: "ed", ReplaceFrom: ref.RunID})
		f.finished(edit.RunID)
		var got []string
		for _, e := range f.storedOf("input.received") {
			if e.Stream == "run:"+edit.RunID {
				got = append(got, decodeAs[event.InputReceived](t, e).Text)
			}
		}
		if !slices.Equal(got, []string{"ONE"}) {
			t.Fatalf("inputs %v", got)
		}
		if p := f.prompt(3); !slices.Equal(p, []string{"user:ONE"}) {
			t.Fatalf("prompt %v", p)
		}
		covered := map[string]bool{}
		for _, id := range f.retracted(ref.ChatID) {
			covered[id] = true
		}
		if len(covered) != 2 || !covered[ref.RunID] || !covered[second.RunID] {
			t.Fatalf("retracted %v", covered)
		}
	})

	t.Run("replace from with a repeated request id answers the first run and retracts once", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"), answer("edited"))
		first, _ := f.say("", "q1")
		f.say(first.ChatID, "q2")
		spec := Spec{ChatID: first.ChatID, Text: "edited", RequestID: "ed", ReplaceFrom: first.RunID}
		ref := f.start(spec)
		f.finished(ref.RunID)
		before := len(f.storedOf("turn.retracted"))
		again := f.start(spec)
		if again.RunID != ref.RunID {
			t.Fatalf("again %+v, first %+v", again, ref)
		}
		if after := len(f.storedOf("turn.retracted")); after != before {
			t.Fatalf("turn.retracted grew from %d to %d", before, after)
		}
	})

	t.Run("replace from a run sends the request's quote", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"))
		first, _ := f.say("", "q1")
		edit := f.start(Spec{ChatID: first.ChatID, Text: "edited", Quotes: qs("q1", "q2"), RequestID: "ed", ReplaceFrom: first.RunID})
		f.finished(edit.RunID)
		var got event.InputReceived
		for _, e := range f.storedOf("input.received") {
			if e.Stream == "run:"+edit.RunID {
				got = decodeAs[event.InputReceived](t, e)
			}
		}
		if got.Text != "edited" || !slices.Equal(got.Quotes, qs("q1", "q2")) {
			t.Fatalf("input %+v", got)
		}
	})

	t.Run("replace from is refused before anything is appended", func(t *testing.T) {
		f := newFixture(t, answer("a1"))
		first, _ := f.say("", "q1")
		cases := []struct {
			name string
			spec Spec
			want error
		}{
			{"with Replace", Spec{ChatID: first.ChatID, Text: "t", Replace: true, ReplaceFrom: first.RunID}, ErrBadInput},
			{"no text", Spec{ChatID: first.ChatID, ReplaceFrom: first.RunID}, ErrBadInput},
			{"blank text", Spec{ChatID: first.ChatID, Text: "  ", ReplaceFrom: first.RunID}, ErrBadInput},
			{"no chat id", Spec{Text: "t", ReplaceFrom: first.RunID, Model: "m1"}, ErrBadInput},
			{"unknown run", Spec{ChatID: first.ChatID, Text: "t", ReplaceFrom: "missing"}, ErrRunNotFound},
		}
		for i, tc := range cases {
			before := len(f.stored())
			tc.spec.RequestID = fmt.Sprintf("bad-%d", i)
			if _, err := f.eng.Start(bg, tc.spec); !errors.Is(err, tc.want) {
				t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
			}
			if after := len(f.stored()); after != before {
				t.Errorf("%s: %d events appended", tc.name, after-before)
			}
		}
	})

	t.Run("a replace whose run.queued fails keeps the last turn", func(t *testing.T) {
		f := newFixture(t, answer("a1"))
		first, _ := f.say("", "q1")
		f.failOn("run.queued")
		if _, err := f.eng.Start(bg, Spec{ChatID: first.ChatID, RequestID: "re", Replace: true}); !errors.Is(err, errProjector) {
			t.Fatalf("err = %v, want the append's error", err)
		}
		if got := f.retracted(first.ChatID); len(got) != 0 {
			t.Fatalf("retracted %v", got)
		}
	})

	t.Run("a replace from whose run.queued fails keeps the turns", func(t *testing.T) {
		f := newFixture(t, answer("a1"))
		first, _ := f.say("", "q1")
		f.failOn("run.queued")
		_, err := f.eng.Start(bg, Spec{ChatID: first.ChatID, Text: "edited", RequestID: "ed", ReplaceFrom: first.RunID})
		if !errors.Is(err, errProjector) {
			t.Fatalf("err = %v, want the append's error", err)
		}
		if got := f.retracted(first.ChatID); len(got) != 0 {
			t.Fatalf("retracted %v", got)
		}
	})

	t.Run("turn.retracted and the new run.queued have consecutive seqs", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a1 again"))
		first, _ := f.say("", "q1")
		ref, _ := f.replace(first.ChatID, "")
		retracted := f.storedOf("turn.retracted")
		var queued event.Event
		for _, e := range f.storedOf("run.queued") {
			if e.Stream == "run:"+ref.RunID {
				queued = e
			}
		}
		if len(retracted) != 1 || queued.Seq != retracted[0].Seq+1 {
			t.Fatalf("turn.retracted %+v, run.queued seq %d", retracted, queued.Seq)
		}
	})
}

func TestRewind(t *testing.T) {
	t.Run("rewinding the middle of three runs retracts it and the run after it, in order", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"), answer("a3"), answer("a4"))
		first, _ := f.say("", "q1")
		second, _ := f.say(first.ChatID, "q2")
		third, _ := f.say(first.ChatID, "q3")
		got, err := f.eng.Rewind(bg, first.ChatID, second.RunID)
		if err != nil {
			t.Fatal(err)
		}
		events := f.storedOf("turn.retracted")
		if got.Text != "q2" || got.Seq != events[len(events)-1].Seq {
			t.Fatalf("rewound %+v, last turn.retracted seq %d", got, events[len(events)-1].Seq)
		}
		var ids []string
		for _, e := range events {
			ids = append(ids, decodeAs[event.TurnRetracted](t, e).RunID)
		}
		if !slices.Equal(ids, []string{second.RunID, third.RunID}) {
			t.Fatalf("turn.retracted runs %v", ids)
		}
		covered := map[string]bool{}
		for _, id := range f.retracted(first.ChatID) {
			covered[id] = true
		}
		if len(covered) != 2 || !covered[second.RunID] || !covered[third.RunID] {
			t.Fatalf("retracted %v", covered)
		}
		f.say(first.ChatID, "q4")
		if p := f.prompt(3); !slices.Equal(p, []string{"user:q1", "assistant:a1", "user:q4"}) {
			t.Fatalf("prompt %v", p)
		}
	})

	t.Run("a run with two inputs rewinds to its first", func(t *testing.T) {
		f := newFixture(t, answer("r1"), answer("r2"))
		release := f.model.holdCall(1)
		ref := f.send("one", "req-1")
		f.entered()
		f.start(Spec{ChatID: ref.ChatID, Text: "two", RequestID: "req-2"})
		release()
		f.finished(ref.RunID)
		got, err := f.eng.Rewind(bg, ref.ChatID, ref.RunID)
		if err != nil || got.Text != "one" {
			t.Fatalf("rewound %+v, err %v", got, err)
		}
	})

	t.Run("rewind keeps the replies of the quotes", func(t *testing.T) {
		f := newFixture(t, answer("a"))
		quoted := f.start(Spec{Model: "m1", Text: "", Quotes: []event.Quote{{Text: "the part", Reply: "why?"}, {Text: "and this"}}, RequestID: "req-q"})
		f.finished(quoted.RunID)
		want := []event.Quote{{Text: "the part", Reply: "why?"}, {Text: "and this"}}
		if got, err := f.eng.Rewind(bg, quoted.ChatID, quoted.RunID); err != nil || got.Text != "" || !slices.Equal(got.Quotes, want) {
			t.Fatalf("rewound %+v, err %v", got, err)
		}
	})

	t.Run("rewind answers the run's first input's quote", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"))
		quoted := f.start(Spec{Model: "m1", Text: "q1", Quotes: qs("the part", "and this"), RequestID: "req-q"})
		f.finished(quoted.RunID)
		plain, _ := f.say(quoted.ChatID, "q2")
		if got, err := f.eng.Rewind(bg, quoted.ChatID, plain.RunID); err != nil || len(got.Quotes) != 0 {
			t.Fatalf("unquoted rewound %+v, err %v", got, err)
		}
		if got, err := f.eng.Rewind(bg, quoted.ChatID, quoted.RunID); err != nil || got.Text != "q1" || !slices.Equal(got.Quotes, qs("the part", "and this")) {
			t.Fatalf("quoted rewound %+v, err %v", got, err)
		}
	})

	t.Run("a running or interrupted chat is ErrChatBusy and nothing is appended", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"cut"}, Hang: true})
		ref := f.send("hi", "req-1")
		f.waitFor("message.delta", ref.RunID)
		check := func(state string) {
			t.Helper()
			before := len(f.stored())
			if _, err := f.eng.Rewind(bg, ref.ChatID, ref.RunID); !errors.Is(err, ErrChatBusy) {
				t.Fatalf("%s: err = %v, want ErrChatBusy", state, err)
			}
			if after := len(f.stored()); after != before {
				t.Fatalf("%s: %d events appended", state, after-before)
			}
		}
		check("running")
		f.eng.Close()
		f.newEngine()
		if err := f.eng.Recover(bg); err != nil {
			t.Fatal(err)
		}
		check("interrupted")
	})

	t.Run("a retracted run, another chat's run and an unknown id are ErrRunNotFound and nothing is appended", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"))
		first, _ := f.say("", "q1")
		other, _ := f.say("", "other")
		if _, err := f.eng.Rewind(bg, first.ChatID, first.RunID); err != nil {
			t.Fatal(err)
		}
		for name, runID := range map[string]string{"retracted": first.RunID, "another chat's": other.RunID, "unknown": "missing"} {
			before := len(f.stored())
			if _, err := f.eng.Rewind(bg, first.ChatID, runID); !errors.Is(err, ErrRunNotFound) {
				t.Errorf("%s: err = %v, want ErrRunNotFound", name, err)
			}
			if after := len(f.stored()); after != before {
				t.Errorf("%s: %d events appended", name, after-before)
			}
		}
	})

	t.Run("an unknown chat is store.ErrNotFound; an empty run id is ErrBadInput", func(t *testing.T) {
		f := newFixture(t)
		if _, err := f.eng.Rewind(bg, "missing", "r"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("unknown chat: err = %v", err)
		}
		if _, err := f.eng.Rewind(bg, "missing", ""); !errors.Is(err, ErrBadInput) {
			t.Errorf("empty run id: err = %v", err)
		}
	})
}

// waitUntil polls ok for at most 5 s.
func waitUntil(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met within 5 s")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestNewChatAppendsNonDefaultOptionsWithItsFirstEvents(t *testing.T) {
	for name, tc := range map[string]struct {
		options *event.ChatOptions
		want    []string
	}{
		"non-default": {&event.ChatOptions{Thinking: false, Effort: "high", Preset: "precise"},
			[]string{"chat.created", "chat.model", "chat.options"}},
		"defaults": {&event.ChatOptions{Thinking: true, Effort: "medium", Preset: "default"},
			[]string{"chat.created", "chat.model"}},
		"nil": {nil, []string{"chat.created", "chat.model"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, providertest.Turn{Text: []string{"hi"}})
			ref := f.start(Spec{Model: "m1", Text: "hello", RequestID: "r1", Options: tc.options})
			var types []string
			var seqs []int64
			for _, e := range f.stored() {
				if e.Stream == "chat:"+ref.ChatID {
					types = append(types, e.Type)
					seqs = append(seqs, e.Seq)
				}
			}
			if len(types) < len(tc.want) || !slices.Equal(types[:len(tc.want)], tc.want) {
				t.Fatalf("chat events = %v, want %v first", types, tc.want)
			}
			for i := 1; i < len(tc.want); i++ {
				if seqs[i] != seqs[i-1]+1 {
					t.Errorf("seqs = %v, want consecutive", seqs[:len(tc.want)])
				}
			}
			queued, input := f.storedOf("run.queued")[0], f.storedOf("input.received")[0]
			last := seqs[len(tc.want)-1]
			if queued.Seq != last+1 || input.Seq != last+2 {
				t.Errorf("run.queued %d, input.received %d, want %d and %d", queued.Seq, input.Seq, last+1, last+2)
			}
			if ref.Seq != input.Seq {
				t.Errorf("Ref.Seq %d, want the input.received seq %d", ref.Seq, input.Seq)
			}
		})
	}
}

func TestNewChatIsOneTransaction(t *testing.T) {
	t.Run("a new chat whose run.queued fails stores no chat event", func(t *testing.T) {
		f := newFixture(t, answer("a1"))
		disarm := f.failOn("run.queued")
		if _, err := f.eng.Start(bg, Spec{Model: "m1", Text: "hi", RequestID: "r1"}); !errors.Is(err, errProjector) {
			t.Fatalf("err = %v, want the append's error", err)
		}
		if n := len(f.storedOf("chat.created")); n != 0 {
			t.Fatalf("%d chat.created stored", n)
		}
		disarm()
		ref := f.send("hi", "r2")
		if fin := f.finished(ref.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
	})
}

func TestDeleteChat(t *testing.T) {
	// deleting starts DeleteChat with the writer blocked and returns once it is inside the store's delete, with the
	// chat marked; wait gives DeleteChat's result after release.
	deleting := func(f *fixture, chatID string) (release func(), wait func() error) {
		f.t.Helper()
		entered, release := f.writer.block()
		result := make(chan error, 1)
		go func() { result <- f.eng.DeleteChat(bg, chatID) }()
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			f.t.Fatal("DeleteChat did not reach the store")
		}
		return release, func() error {
			select {
			case err := <-result:
				return err
			case <-time.After(5 * time.Second):
				f.t.Fatal("DeleteChat did not return")
				return nil
			}
		}
	}

	t.Run("deleting a chat with an answer streaming finishes it stopped, then removes the chat", func(t *testing.T) {
		f := newFixture(t, answer("a1"))
		f.model.holdCall(1)
		ref := f.send("hi", "r1")
		f.entered()
		if err := f.eng.DeleteChat(bg, ref.ChatID); err != nil {
			t.Fatal(err)
		}
		f.waitFor("chat.deleted", "")
		fins := f.seenOf("run.finished", ref.RunID)
		if len(fins) != 1 || decodeAs[event.RunFinished](t, fins[0]).State != string(Stopped) {
			t.Fatalf("run.finished before chat.deleted: %+v", fins)
		}
		if _, _, err := f.store.Chat(bg, ref.ChatID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("Chat after delete = %v, want ErrNotFound", err)
		}
	})

	t.Run("a send while the chat is being deleted is not found and appends nothing", func(t *testing.T) {
		f := newFixture(t, answer("a1"))
		first, _ := f.say("", "q1")
		release, wait := deleting(f, first.ChatID)
		before := len(f.storedOf("run.queued"))
		if _, err := f.eng.Start(bg, Spec{ChatID: first.ChatID, Text: "q2", RequestID: "r2"}); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Start = %v, want ErrNotFound", err)
		}
		if after := len(f.storedOf("run.queued")); after != before {
			t.Errorf("run.queued grew from %d to %d", before, after)
		}
		release()
		if err := wait(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("Compact and Rewind during the delete are not found; a second DeleteChat is not found", func(t *testing.T) {
		f := newFixture(t, answer("a1"))
		first, _ := f.say("", "q1")
		release, wait := deleting(f, first.ChatID)
		if _, err := f.eng.Compact(bg, first.ChatID, ""); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Compact = %v, want ErrNotFound", err)
		}
		if _, err := f.eng.Rewind(bg, first.ChatID, first.RunID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Rewind = %v, want ErrNotFound", err)
		}
		if err := f.eng.DeleteChat(bg, first.ChatID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("second DeleteChat = %v, want ErrNotFound", err)
		}
		release()
		if err := wait(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("an interrupted run is deleted with its chat, and Resume during the delete is not found", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"cut"}, Hang: true})
		ref := f.send("hi", "r1")
		f.waitFor("message.delta", ref.RunID)
		f.eng.Close()
		f.newEngine()
		if err := f.eng.Recover(bg); err != nil {
			t.Fatal(err)
		}
		release, wait := deleting(f, ref.ChatID)
		if err := f.eng.Resume(bg, ref.RunID); !errors.Is(err, ErrRunNotFound) {
			t.Errorf("Resume = %v, want ErrRunNotFound", err)
		}
		release()
		if err := wait(); err != nil {
			t.Fatal(err)
		}
		f.waitFor("chat.deleted", "")
		if fins := f.seenOf("run.finished", ref.RunID); len(fins) != 0 {
			t.Fatalf("run.finished stored before chat.deleted: %+v", fins)
		}
	})

	t.Run("a cancelled wait keeps the chat", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"))
		f.model.holdCall(1)
		ref := f.send("hi", "r1")
		f.entered()
		finishing, release := f.blockOn("run.finished")
		ctx, cancel := context.WithCancel(bg)
		defer cancel()
		result := make(chan error, 1)
		go func() { result <- f.eng.DeleteChat(ctx, ref.ChatID) }()
		select {
		case <-finishing: // the worker is finishing and holds mu
		case <-time.After(5 * time.Second):
			t.Fatal("the run did not start finishing")
		}
		cancel()
		release()
		select {
		case err := <-result:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("DeleteChat = %v, want context.Canceled", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("DeleteChat did not return")
		}
		if _, _, err := f.store.Chat(bg, ref.ChatID); err != nil {
			t.Fatalf("Chat after a cancelled delete = %v", err)
		}
		next := f.start(Spec{ChatID: ref.ChatID, Text: "again", RequestID: "r2"})
		if fin := f.finished(next.RunID); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
	})

	t.Run("a chat that does not exist is not found", func(t *testing.T) {
		f := newFixture(t)
		if err := f.eng.DeleteChat(bg, "missing"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("DeleteChat = %v, want ErrNotFound", err)
		}
	})
}

// chatModels is the model of each chat.model event of the chat, in log order.
func (f *fixture) chatModels(chatID string) []string {
	f.t.Helper()
	var out []string
	for _, e := range f.storedOf("chat.model") {
		if e.Stream == "chat:"+chatID {
			out = append(out, decodeAs[event.ChatModel](f.t, e).Model)
		}
	}
	return out
}

func TestModelChangeOnSend(t *testing.T) {
	runRow := func(f *fixture, runID string) store.RunRow {
		f.t.Helper()
		row, _, err := f.store.Run(bg, runID)
		if err != nil {
			f.t.Fatal(err)
		}
		return row
	}

	t.Run("an existing chat's Model appends chat.model first and the run uses it", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"))
		first, _ := f.say("", "q1")
		ref := f.start(Spec{ChatID: first.ChatID, Model: "m2", Text: "q2", RequestID: "r2"})
		var types []string
		for _, e := range f.stored() {
			if e.Stream == "chat:"+first.ChatID {
				types = append(types, e.Type)
			}
		}
		if types[len(types)-1] != "chat.model" || !slices.Equal(f.chatModels(first.ChatID), []string{"m1", "m2"}) {
			t.Fatalf("chat events %v, models %v", types, f.chatModels(first.ChatID))
		}
		if m := runRow(f, ref.RunID).Model; m != "m2" {
			t.Fatalf("run model %q, want m2", m)
		}
	})

	t.Run("a Model sent to an active run appends chat.model with the input and the run keeps its model", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"))
		release := f.model.holdCall(1)
		ref := f.send("one", "r1")
		f.entered()
		joined := f.start(Spec{ChatID: ref.ChatID, Model: "m2", Text: "two", RequestID: "r2"})
		release()
		if joined.RunID != ref.RunID {
			t.Fatalf("joined %+v, want run %s", joined, ref.RunID)
		}
		models := f.storedOf("chat.model")
		inputs := f.storedOf("input.received")
		last, input := models[len(models)-1], inputs[len(inputs)-1]
		if decodeAs[event.ChatModel](t, last).Model != "m2" || input.Seq != last.Seq+1 || joined.Seq != input.Seq {
			t.Fatalf("chat.model %+v, input.received seq %d, Ref.Seq %d", last, input.Seq, joined.Seq)
		}
		f.finished(ref.RunID)
		if m := runRow(f, ref.RunID).Model; m != "m1" {
			t.Fatalf("run model %q, want m1", m)
		}
	})

	t.Run("a Fallback is ignored while the chat has an active run", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"))
		release := f.model.holdCall(1)
		ref := f.send("one", "r1")
		f.entered()
		joined := f.start(Spec{ChatID: ref.ChatID, Fallback: "m2", Text: "two", RequestID: "r2"})
		release()
		if joined.RunID != ref.RunID {
			t.Fatalf("joined %+v, want run %s", joined, ref.RunID)
		}
		f.finished(ref.RunID)
		if got := f.chatModels(ref.ChatID); !slices.Equal(got, []string{"m1"}) {
			t.Fatalf("chat.model events %v, want only m1", got)
		}
	})

	t.Run("Model equal to the chat's appends nothing", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"))
		first, _ := f.say("", "q1")
		ref := f.start(Spec{ChatID: first.ChatID, Model: "m1", Text: "q2", RequestID: "r2"})
		f.finished(ref.RunID)
		if got := f.chatModels(first.ChatID); !slices.Equal(got, []string{"m1"}) {
			t.Fatalf("chat.model events %v, want only m1", got)
		}
	})

	t.Run("a model change with a failing run.queued stores neither", func(t *testing.T) {
		f := newFixture(t, answer("a1"))
		first, _ := f.say("", "q1")
		before := len(f.storedOf("run.queued"))
		f.failOn("run.queued")
		_, err := f.eng.Start(bg, Spec{ChatID: first.ChatID, Model: "m2", Text: "q2", RequestID: "r2"})
		if !errors.Is(err, errProjector) {
			t.Fatalf("err = %v, want the append's error", err)
		}
		if got := f.chatModels(first.ChatID); !slices.Equal(got, []string{"m1"}) {
			t.Fatalf("chat.model events %v, want only m1", got)
		}
		if after := len(f.storedOf("run.queued")); after != before {
			t.Fatalf("run.queued grew from %d to %d", before, after)
		}
	})
}

func ptr[T any](v T) *T { return &v }

func withSampling(o event.ChatOptions, s *event.ChatSampling) event.ChatOptions {
	o.Sampling = s
	return o
}

func TestAnswerRequestsFollowTheChatsOptions(t *testing.T) {
	toggle := provider.Thinking{Mode: provider.ThinkingToggle}
	lmh := []string{"low", "medium", "high"}
	toggleEffort := provider.Thinking{Mode: provider.ThinkingToggle, Efforts: lmh}
	always := provider.Thinking{Mode: provider.ThinkingAlways, Efforts: lmh}
	bonsai := provider.Thinking{Mode: provider.ThinkingAlways, Efforts: []string{"low", "medium", "xhigh"}}
	opts := func(thinking bool, effort, preset string) event.ChatOptions {
		return event.ChatOptions{Thinking: thinking, Effort: effort, Preset: preset}
	}
	type row struct {
		name     string
		thinking provider.Thinking
		options  event.ChatOptions
		want     provider.Request // only NoThinking, Effort, MaxOut and Sampling are compared
		defaults provider.ModelSampling
	}
	type old struct {
		name     string
		thinking provider.Thinking
		options  event.ChatOptions
		want     provider.Request
	}
	existing := []old{
		{"toggle, thinking off, precise", toggle, opts(false, "medium", "precise"),
			provider.Request{NoThinking: true, Sampling: provider.Sampling{Temperature: ptr(0.3)}}},
		{"toggle with effort, thinking on", toggleEffort, opts(true, "high", "default"), provider.Request{Effort: "high"}},
		{"toggle with effort, thinking off", toggleEffort, opts(false, "high", "default"), provider.Request{NoThinking: true}},
		{"always, thinking off is ignored", always, opts(false, "low", "default"), provider.Request{Effort: "low"}},
		{"an effort the model lacks goes to the nearest, up on a tie", bonsai, opts(true, "high", "default"),
			provider.Request{Effort: "xhigh"}},
		{"above the model's top level", always, opts(true, "max", "default"), provider.Request{Effort: "high"}},
		{"no thinking, defaults", provider.Thinking{}, event.DefaultChatOptions(), provider.Request{}},
		{"creative", provider.Thinking{}, opts(true, "medium", "creative"),
			provider.Request{Sampling: provider.Sampling{Temperature: ptr(1.0), TopP: ptr(0.95)}}},
		{"custom with every field", provider.Thinking{}, withSampling(opts(true, "medium", "custom"), &event.ChatSampling{
			Temperature: ptr(0.4), TopP: ptr(0.8), MinP: ptr(0.05), TopK: ptr(40), RepeatPenalty: ptr(1.1), MaxTokens: ptr(512), Seed: ptr(int64(7))}),
			provider.Request{MaxOut: 512, Sampling: provider.Sampling{Temperature: ptr(0.4), TopP: ptr(0.8), MinP: ptr(0.05),
				TopK: ptr(40), RepeatPenalty: ptr(1.1), Seed: ptr(int64(7))}}},
		{"custom without sampling answers as default", provider.Thinking{}, opts(true, "medium", "custom"), provider.Request{}},
		{"precise ignores a stored sampling", provider.Thinking{}, withSampling(opts(true, "medium", "precise"),
			&event.ChatSampling{TopP: ptr(0.5), MaxTokens: ptr(64)}), provider.Request{Sampling: provider.Sampling{Temperature: ptr(0.3)}}},
	}
	rows := make([]row, 0, 24)
	for _, o := range existing {
		rows = append(rows, row{name: o.name, thinking: o.thinking, options: o.options, want: o.want})
	}
	four := func(temp float64, topP float64) provider.Sampling {
		return provider.Sampling{Temperature: ptr(temp), TopK: ptr(20), TopP: ptr(topP), MinP: ptr(0.0)}
	}
	qwen3 := provider.ModelSampling{Thinking: four(0.6, 0.95), NoThinking: four(0.7, 0.8)}
	rows = append(rows,
		row{"defaults: toggle model thinking on", toggle, opts(true, "medium", "default"), provider.Request{Sampling: four(0.6, 0.95)}, qwen3},
		row{"defaults: toggle model thinking off", toggle, opts(false, "medium", "default"), provider.Request{NoThinking: true, Sampling: four(0.7, 0.8)}, qwen3},
		row{"defaults: a model with no thinking", provider.Thinking{}, opts(true, "medium", "default"), provider.Request{Sampling: four(0.7, 0.8)}, qwen3},
		row{"defaults: always model, the chat's thinking off", always, opts(false, "low", "default"), provider.Request{Effort: "low", Sampling: four(0.6, 0.95)}, qwen3},
		row{"defaults: precise", toggle, opts(true, "medium", "precise"), provider.Request{Sampling: four(0.3, 0.95)}, qwen3},
		row{"defaults: creative, thinking off", toggle, opts(false, "medium", "creative"), provider.Request{NoThinking: true, Sampling: four(1.0, 0.95)}, qwen3},
		row{"defaults: custom temperature and max tokens", toggle, withSampling(opts(true, "medium", "custom"), &event.ChatSampling{Temperature: ptr(0.4), MaxTokens: ptr(512)}),
			provider.Request{MaxOut: 512, Sampling: four(0.4, 0.95)}, qwen3},
		row{"defaults: custom without sampling", toggle, opts(true, "medium", "custom"), provider.Request{Sampling: four(0.6, 0.95)}, qwen3},
	)
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, answer("a"))
			f.thinking, f.sampling = tc.thinking, tc.defaults
			o := tc.options
			ref := f.start(Spec{Model: "m1", Text: "hi", RequestID: "r1", Options: &o})
			f.finished(ref.RunID)
			got := f.model.Requests()[0]
			if got.NoThinking != tc.want.NoThinking || got.Effort != tc.want.Effort || got.MaxOut != tc.want.MaxOut ||
				!reflect.DeepEqual(got.Sampling, tc.want.Sampling) {
				t.Errorf("request = NoThinking %v, Effort %q, MaxOut %d, Sampling %+v; want %v, %q, %d, %+v", got.NoThinking, got.Effort,
					got.MaxOut, got.Sampling, tc.want.NoThinking, tc.want.Effort, tc.want.MaxOut, tc.want.Sampling)
			}
		})
	}
}

func TestAnswerCutByALengthLimitSaysWhich(t *testing.T) {
	custom := event.ChatOptions{Thinking: true, Effort: "medium", Preset: "custom", Sampling: &event.ChatSampling{MaxTokens: ptr(16)}}
	for _, tc := range []struct {
		name    string
		options event.ChatOptions
		turn    providertest.Turn
		want    bool // truncated and partial
		full    bool // the context was full
		text    string
		reason  string
	}{
		{"text cut at maxTokens", custom, providertest.Turn{Text: []string{"cut off"}, Stop: provider.StopLength}, true, false, "cut off", ""},
		{"only reasoning", custom, providertest.Turn{Reasoning: []string{"thinking on"}, Stop: provider.StopLength}, true, false, "", "thinking on"},
		{"text cut by a full context", event.DefaultChatOptions(), providertest.Turn{Text: []string{"cut off"}, Stop: provider.StopLength}, false, true, "cut off", ""},
		{"only reasoning, cut by a full context", event.DefaultChatOptions(), providertest.Turn{Reasoning: []string{"thinking on"}, Stop: provider.StopLength}, false, true, "", "thinking on"},
		{"maxTokens and a normal end", custom, providertest.Turn{Text: []string{"whole"}}, false, false, "whole", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, tc.turn)
			o := tc.options
			ref := f.start(Spec{Model: "m1", Text: "hi", RequestID: "r1", Options: &o})
			if got := f.finished(ref.RunID).State; got != "done" {
				t.Fatalf("run %s", got)
			}
			c := completedOf(t, f, ref.RunID)
			if c.Partial != tc.want || c.Stats.Truncated != tc.want || c.Stats.ContextFull != tc.full || partText(c.Parts, "text") != tc.text ||
				partText(c.Parts, "reasoning") != tc.reason {
				t.Errorf("completed partial=%t truncated=%t contextFull=%t parts %+v", c.Partial, c.Stats.Truncated, c.Stats.ContextFull, c.Parts)
			}
		})
	}
}

func TestAnswerThatLoopedAndThenReachedTheLongestLengthHasBothFlags(t *testing.T) {
	f := newFixture(t, providertest.Turn{Text: looping("Intro. ")}, providertest.Turn{Text: []string{". More"}, Stop: provider.StopLength})
	o := event.ChatOptions{Thinking: true, Effort: "medium", Preset: "custom", Sampling: &event.ChatSampling{MaxTokens: ptr(16)}}
	ref := f.start(Spec{Model: "m1", Text: "hi", RequestID: "r1", Options: &o})
	f.finished(ref.RunID)
	if c := completedOf(t, f, ref.RunID); !c.Partial || !c.Stats.Looped || !c.Stats.Truncated {
		t.Errorf("completed partial=%t looped=%t truncated=%t", c.Partial, c.Stats.Looped, c.Stats.Truncated)
	}
	if reqs := f.model.Requests(); len(reqs) < 2 || reqs[1].MaxOut != 16 {
		t.Errorf("second request %+v", reqs)
	}
}

func TestOptionsChangedMidRunApplyFromTheNextRun(t *testing.T) {
	f := newFixture(t, answer("one"), answer("two"), answer("three"))
	release := f.model.holdCall(1)
	ref := f.start(Spec{Model: "m1", Text: "one", RequestID: "r1"})
	f.entered()
	if _, err := f.store.Log().Append(bg, "chat:"+ref.ChatID, event.ChatOptions{Effort: "medium", Preset: "creative"}); err != nil {
		t.Fatal(err)
	}
	f.start(Spec{ChatID: ref.ChatID, Text: "two", RequestID: "r2"})
	release()
	f.finished(ref.RunID)
	f.say(ref.ChatID, "three")

	reqs := f.model.Requests()
	if len(reqs) != 3 {
		t.Fatalf("%d requests, want 3", len(reqs))
	}
	for i, r := range reqs[:2] {
		if r.Sampling.Temperature != nil {
			t.Errorf("request %d of the first run has Temperature %v, want none", i, *r.Sampling.Temperature)
		}
	}
	if got := reqs[2].Sampling; got.Temperature == nil || *got.Temperature != 1.0 {
		t.Errorf("the next run's sampling = %+v, want Temperature 1.0", got)
	}
}

// seedProject writes a project named Trip with instructions.
func (f *fixture) seedProject(instructions string) string {
	f.t.Helper()
	id := store.NewID()
	_, err := f.store.Log().Append(bg, "project:"+id, event.ProjectCreated{Name: "Trip"},
		event.ProjectUpdated{Name: "Trip", Instructions: instructions})
	if err != nil {
		f.t.Fatal(err)
	}
	return id
}

func TestStartingAChatInAProject(t *testing.T) {
	t.Run("the chat's first events", func(t *testing.T) {
		f := newFixture(t, answer("a"))
		project := f.seedProject("")
		options := event.DefaultChatOptions()
		options.Instructions = "Be brief."
		ref := f.start(Spec{Model: "m1", Text: "hi", RequestID: "r1", Options: &options, ProjectID: project})
		f.finished(ref.RunID)
		var got []string
		for _, e := range f.stored() {
			if e.Stream == "chat:"+ref.ChatID {
				got = append(got, e.Type)
			}
		}
		want := []string{"chat.created", "chat.model", "chat.options", "chat.project"}
		if len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
			t.Errorf("chat stream = %v, want it to start %v", got, want)
		}
	})

	t.Run("a project with a chat id", func(t *testing.T) {
		f := newFixture(t)
		_, err := f.eng.Start(bg, Spec{ChatID: "c1", ProjectID: "p1", Text: "hi", RequestID: "r1"})
		if !errors.Is(err, ErrBadInput) || len(f.stored()) != 0 {
			t.Errorf("Start = %v with %d events, want ErrBadInput and none", err, len(f.stored()))
		}
	})
}

func TestInstructionsGoIntoTheSystemPrompt(t *testing.T) {
	const heading = "\n\n# Instructions from the user\n"
	system := func(f *fixture, i int) string { return f.model.Requests()[i].Messages[0].Parts[0].Text }
	profilePrompt := func() string {
		p, _ := profile.Builtin().Get("chat")
		return p.SystemPrompt(clock)
	}
	withChat := func(text string) *event.ChatOptions {
		o := event.DefaultChatOptions()
		o.Instructions = text
		return &o
	}

	t.Run("global and chat instructions, counted once", func(t *testing.T) {
		f := newFixture(t, answer("a"))
		f.instructions = "  Use metric units.  "
		ref := f.start(Spec{Model: "m1", Text: "hi", RequestID: "r1", Options: withChat("Be brief.")})
		f.finished(ref.RunID)
		got := system(f, 0)
		if !strings.HasSuffix(got, heading+"Use metric units.\n\nBe brief.") {
			t.Errorf("system prompt = %q", got)
		}
		if len(f.counter.texts) != 1 || f.counter.texts[0] != got {
			t.Errorf("counted %q, want the system prompt once", f.counter.texts)
		}
	})

	t.Run("only chat instructions", func(t *testing.T) {
		f := newFixture(t, answer("a"))
		ref := f.start(Spec{Model: "m1", Text: "hi", RequestID: "r1", Options: withChat("Be brief.")})
		f.finished(ref.RunID)
		if got := system(f, 0); !strings.HasSuffix(got, heading+"Be brief.") || strings.Contains(got, "\n\n\n") {
			t.Errorf("system prompt = %q", got)
		}
	})

	t.Run("none", func(t *testing.T) {
		f := newFixture(t, answer("a"))
		f.instructions = " \n "
		ref := f.start(Spec{Model: "m1", Text: "hi", RequestID: "r1"})
		f.finished(ref.RunID)
		if got := system(f, 0); got != profilePrompt() {
			t.Errorf("system prompt = %q, want the profile's", got)
		}
	})

	t.Run("a change mid-run waits for the next run", func(t *testing.T) {
		f := newFixture(t, answer("one"), answer("two"), answer("three"))
		f.instructions = "Old."
		release := f.model.holdCall(1)
		ref := f.start(Spec{Model: "m1", Text: "one", RequestID: "r1"})
		f.entered()
		f.instructions = "New." // read by the engine from another goroutine only at a run's first answer
		f.start(Spec{ChatID: ref.ChatID, Text: "two", RequestID: "r2"})
		release()
		f.finished(ref.RunID)
		f.say(ref.ChatID, "three")
		for i, want := range []string{"Old.", "Old.", "New."} {
			if got := system(f, i); !strings.HasSuffix(got, heading+want) {
				t.Errorf("request %d system prompt ends %q, want %q", i, got[len(got)-12:], want)
			}
		}
	})
}

func TestAPersonasTextGoesIntoItsChatsAnswers(t *testing.T) {
	const heading = "\n\n# Instructions from the user\n"
	system := func(f *fixture, i int) string { return f.model.Requests()[i].Messages[0].Parts[0].Text }
	profilePrompt := func() string {
		p, _ := profile.Builtin().Get("chat")
		return p.SystemPrompt(clock)
	}
	as := func(persona, instructions string) *event.ChatOptions {
		o := event.DefaultChatOptions()
		o.Persona, o.Instructions = persona, instructions
		return &o
	}

	t.Run("global, project, persona and chat", func(t *testing.T) {
		f := newFixture(t, answer("a"))
		f.instructions = "Use metric units."
		f.personas = map[string]string{"guide": "You are a travel guide."}
		ref := f.start(Spec{Model: "m1", Text: "hi", RequestID: "r1", Options: as("guide", "Be brief."),
			ProjectID: f.seedProject("We are planning a trip.")})
		f.finished(ref.RunID)
		want := profilePrompt() + heading +
			"Use metric units.\n\nWe are planning a trip.\n\nYou are a travel guide.\n\nBe brief."
		if got := system(f, 0); got != want {
			t.Errorf("system prompt = %q, want %q", got, want)
		}
	})

	t.Run("a persona alone", func(t *testing.T) {
		f := newFixture(t, answer("a"))
		f.personas = map[string]string{"guide": "You are a travel guide."}
		ref := f.start(Spec{Model: "m1", Text: "hi", RequestID: "r1", Options: as("guide", "")})
		f.finished(ref.RunID)
		if got, want := system(f, 0), profilePrompt()+heading+"You are a travel guide."; got != want {
			t.Errorf("system prompt = %q, want %q", got, want)
		}
	})

	t.Run("an unknown one", func(t *testing.T) {
		f := newFixture(t, answer("a"))
		var log bytes.Buffer
		f.logger = slog.New(slog.NewTextHandler(&log, nil))
		f.newEngine(answer("a"))
		ref := f.start(Spec{Model: "m1", Text: "hi", RequestID: "r1", Options: as("gone-persona", "")})
		f.finished(ref.RunID)
		if got := system(f, 0); got != profilePrompt() {
			t.Errorf("system prompt = %q, want the profile's", got)
		}
		f.eng.Close() // the log is read once nothing writes to it
		if got := log.String(); strings.Count(got, "persona can't be used") != 1 || !strings.Contains(got, ref.RunID) ||
			strings.Contains(got, "gone-persona") {
			t.Errorf("log = %q", got)
		}
	})

	t.Run("a change mid-run waits for the next run", func(t *testing.T) {
		f := newFixture(t, answer("one"), answer("two"), answer("three"))
		f.personas = map[string]string{"guide": "Old."}
		release := f.model.holdCall(1)
		ref := f.start(Spec{Model: "m1", Text: "one", RequestID: "r1", Options: as("guide", "")})
		f.entered()
		f.personas["guide"] = "New." // read by the engine from another goroutine only at a run's first answer
		f.start(Spec{ChatID: ref.ChatID, Text: "two", RequestID: "r2"})
		release()
		f.finished(ref.RunID)
		f.say(ref.ChatID, "three")
		for i, want := range []string{"Old.", "Old.", "New."} {
			if got := system(f, i); !strings.HasSuffix(got, heading+want) {
				t.Errorf("request %d system prompt = %q, want it to end %q", i, got, want)
			}
		}
	})
}

func TestAProjectsInstructionsGoIntoItsChatsAnswers(t *testing.T) {
	const heading = "\n\n# Instructions from the user\n"
	system := func(f *fixture, i int) string { return f.model.Requests()[i].Messages[0].Parts[0].Text }
	profilePrompt := func() string {
		p, _ := profile.Builtin().Get("chat")
		return p.SystemPrompt(clock)
	}

	t.Run("global, project and chat", func(t *testing.T) {
		f := newFixture(t, answer("a"))
		f.instructions = "Use metric units."
		options := event.DefaultChatOptions()
		options.Instructions = "Be brief."
		ref := f.start(Spec{Model: "m1", Text: "hi", RequestID: "r1", Options: &options,
			ProjectID: f.seedProject("  We are planning a trip.  ")})
		f.finished(ref.RunID)
		want := profilePrompt() + heading + "Use metric units.\n\nWe are planning a trip.\n\nBe brief."
		if got := system(f, 0); got != want {
			t.Errorf("system prompt = %q, want %q", got, want)
		}
	})

	t.Run("the project's alone", func(t *testing.T) {
		f := newFixture(t, answer("a"))
		ref := f.start(Spec{Model: "m1", Text: "hi", RequestID: "r1", ProjectID: f.seedProject("We are planning a trip.")})
		f.finished(ref.RunID)
		if got, want := system(f, 0), profilePrompt()+heading+"We are planning a trip."; got != want {
			t.Errorf("system prompt = %q, want %q", got, want)
		}
	})

	t.Run("a chat without a project", func(t *testing.T) {
		f := newFixture(t, answer("a"))
		f.seedProject("We are planning a trip.")
		f.say("", "hi")
		if got := system(f, 0); got != profilePrompt() {
			t.Errorf("system prompt = %q, want the profile's", got)
		}
	})

	t.Run("instructions changed mid-run wait for the next run", func(t *testing.T) {
		f := newFixture(t, answer("one"), answer("two"), answer("three"))
		project := f.seedProject("Old.")
		release := f.model.holdCall(1)
		ref := f.start(Spec{Model: "m1", Text: "one", RequestID: "r1", ProjectID: project})
		f.entered()
		if _, err := f.store.Log().Append(bg, "project:"+project,
			event.ProjectUpdated{Name: "Trip", Instructions: "New."}); err != nil {
			t.Fatal(err)
		}
		f.start(Spec{ChatID: ref.ChatID, Text: "two", RequestID: "r2"})
		release()
		f.finished(ref.RunID)
		f.say(ref.ChatID, "three")
		for i, want := range []string{"Old.", "Old.", "New."} {
			if got := system(f, i); !strings.HasSuffix(got, heading+want) {
				t.Errorf("request %d system prompt = %q, want it to end %q", i, got, want)
			}
		}
	})

	t.Run("a project deleted before the run", func(t *testing.T) {
		f := newFixture(t, answer("one"), answer("two"))
		project := f.seedProject("We are planning a trip.")
		ref := f.start(Spec{Model: "m1", Text: "one", RequestID: "r1", ProjectID: project})
		f.finished(ref.RunID)
		if err := f.store.DeleteProject(bg, project); err != nil {
			t.Fatal(err)
		}
		if _, fin := f.say(ref.ChatID, "two"); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		if got := system(f, 1); got != profilePrompt() {
			t.Errorf("system prompt = %q, want the profile's", got)
		}
	})
}

func TestPromptProgress(t *testing.T) {
	t.Run("a long prompt publishes its progress without cached tokens", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Progress: []provider.Progress{{Processed: 1000, Total: 3000, Cached: 1000}}, Text: []string{"x"}})
		f.step = time.Second
		ref := f.send("hi", "req-1")
		f.finished(ref.RunID)
		got := f.seenOf("prompt.progress", ref.RunID)
		if len(got) == 0 {
			t.Fatal("no prompt.progress")
		}
		if p := decodeAs[event.PromptProgress](t, got[0]); p != (event.PromptProgress{ChatID: ref.ChatID, Processed: 0, Total: 2000}) {
			t.Fatalf("progress %+v", p)
		}
	})

	t.Run("short prompts publish nothing", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Progress: []provider.Progress{{Processed: 0, Total: 2000, Cached: 1000}}, Text: []string{"x"}})
		f.step = time.Second
		ref := f.send("hi", "req-1")
		f.finished(ref.RunID)
		if got := f.seenOf("prompt.progress", ref.RunID); len(got) != 0 {
			t.Fatalf("%d events", len(got))
		}
	})

	t.Run("at most one per 200 ms", func(t *testing.T) {
		var steps []provider.Progress
		for i := 0; i < 10; i++ {
			steps = append(steps, provider.Progress{Processed: i * 1000, Total: 10000})
		}
		f := newFixture(t, providertest.Turn{Progress: steps, Text: []string{"x"}})
		f.step = 50 * time.Millisecond
		ref := f.send("hi", "req-1")
		f.finished(ref.RunID)
		got := f.seenOf("prompt.progress", ref.RunID)
		if len(got) < 2 || len(got) > 4 {
			t.Fatalf("%d events, want 2 to 4", len(got))
		}
		last := -1
		for _, e := range got {
			p := decodeAs[event.PromptProgress](t, e)
			if p.Processed <= last {
				t.Fatalf("processed %d after %d", p.Processed, last)
			}
			last = p.Processed
		}
	})

	t.Run("nothing is stored", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Progress: []provider.Progress{{Total: 3000}}, Text: []string{"x"}})
		f.step = time.Second
		f.finished(f.send("hi", "req-1").RunID)
		if got := f.storedOf("prompt.progress"); len(got) != 0 {
			t.Fatalf("%d stored", len(got))
		}
	})

	t.Run("progress does not count as a delta", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Progress: []provider.Progress{{Total: 3000}}, Text: []string{"x"}})
		f.step = time.Second
		ref := f.send("hi", "req-1")
		f.finished(ref.RunID)
		got := f.seenOf("message.delta", ref.RunID)
		if len(got) != 1 || decodeAs[event.MessageDelta](t, got[0]).N != 1 {
			t.Fatalf("deltas %+v", got)
		}
	})
}

func TestTextAttachmentsReachTheModel(t *testing.T) {
	file := func(id string) event.Attachment {
		return event.Attachment{ID: id, Kind: "text", Name: id + ".txt"}
	}
	t.Run("an attachment's fenced block comes before the text", func(t *testing.T) {
		f := newFixture(t)
		f.useFiles(map[string]string{"a": "alpha"}, answer("ok"))
		f.resumeWithFiles("why?", file("a"))
		want := []string{"user:" + budget.FileBlock("a.txt", "alpha") + "\n\nwhy?"}
		if got := f.prompt(0); !slices.Equal(got, want) {
			t.Errorf("prompt = %q, want %q", got, want)
		}
	})
	t.Run("an id the files do not know is sent as missingFile", func(t *testing.T) {
		f := newFixture(t)
		f.useFiles(map[string]string{}, answer("ok"))
		f.resumeWithFiles("why?", file("gone"))
		want := []string{"user:" + budget.FileBlock("gone.txt", missingFile) + "\n\nwhy?"}
		if got := f.prompt(0); !slices.Equal(got, want) {
			t.Errorf("prompt = %q, want %q", got, want)
		}
	})
	t.Run("ContextUse counts the files under Parts.Files", func(t *testing.T) {
		f := newFixture(t)
		f.useFiles(map[string]string{"a": "alpha"}, answer("ok"))
		ref := f.resumeWithFiles("why?", file("a"))
		use, err := f.eng.ContextUse(bg, ref.ChatID)
		if err != nil {
			t.Fatal(err)
		}
		if want := budget.EstimateTokens(budget.FileBlock("a.txt", "alpha")); use.Parts.Files != want {
			t.Errorf("Parts.Files = %d, want %d (parts %+v)", use.Parts.Files, want, use.Parts)
		}
	})
}

func TestImageAttachmentsReachTheModel(t *testing.T) {
	img := event.Attachment{ID: "img1", Kind: "image", Name: "img1.png", Mime: "image/png", Size: 1, Tokens: budget.ImageTokens}
	newImageFixture := func(t *testing.T, vision bool) (*fixture, Ref) {
		t.Helper()
		f := newFixture(t)
		f.vision = vision
		f.useFiles(map[string]string{}, answer("ok"))
		return f, f.resumeWithFiles("why?", img)
	}
	t.Run("a model with vision gets the image as a part before the text", func(t *testing.T) {
		f, _ := newImageFixture(t, true)
		if got, want := f.prompt(0), []string{"user:<image:img1>why?"}; !slices.Equal(got, want) {
			t.Errorf("prompt = %q, want %q", got, want)
		}
	})
	t.Run("a model without vision gets the placeholder", func(t *testing.T) {
		f, _ := newImageFixture(t, false)
		if got, want := f.prompt(0), []string{"user:[image: img1.png]\n\nwhy?"}; !slices.Equal(got, want) {
			t.Errorf("prompt = %q, want %q", got, want)
		}
	})
	t.Run("ContextUse with vision counts the image under Parts.Files", func(t *testing.T) {
		f, ref := newImageFixture(t, true)
		use, err := f.eng.ContextUse(bg, ref.ChatID)
		if err != nil {
			t.Fatal(err)
		}
		if use.Parts.Files != budget.ImageTokens {
			t.Errorf("Parts.Files = %d, want %d (parts %+v)", use.Parts.Files, budget.ImageTokens, use.Parts)
		}
	})
}

func TestImagesNeedAVisionModel(t *testing.T) {
	newVisionFixture := func(t *testing.T, vision bool, turns ...providertest.Turn) *fixture {
		t.Helper()
		f := newFixture(t)
		f.vision = vision
		f.files = &fakeFiles{texts: map[string]string{"a": "alpha"}, images: map[string]string{"img": "shot.png", "img2": "two.png"}}
		f.newEngine(turns...)
		return f
	}
	withImage := func(s Spec) Spec {
		s.Attachments = append(s.Attachments, "img")
		return s
	}

	t.Run("a new chat with an image is refused and leaves no chat", func(t *testing.T) {
		f := newVisionFixture(t, false, answer("ok"))
		_, err := f.eng.Start(bg, withImage(Spec{Model: "m1", Text: "look", RequestID: "r1"}))
		if !errors.Is(err, ErrNoVision) {
			t.Fatalf("Start = %v, want ErrNoVision", err)
		}
		if n := len(f.stored()); n != 0 {
			t.Errorf("%d events written, want none", n)
		}
	})
	t.Run("with vision a new chat with an image is queued", func(t *testing.T) {
		f := newVisionFixture(t, true, answer("ok"))
		ref, err := f.eng.Start(bg, withImage(Spec{Model: "m1", Text: "look", RequestID: "r1"}))
		if err != nil || ref.RunID == "" {
			t.Fatalf("Start = %+v, %v", ref, err)
		}
		f.finished(ref.RunID)
	})
	t.Run("an idle chat refuses an image without appending an input", func(t *testing.T) {
		f := newVisionFixture(t, false, answer("ok"))
		first := f.send("hi", "r1")
		f.finished(first.RunID)
		_, err := f.eng.Start(bg, withImage(Spec{ChatID: first.ChatID, Text: "look", RequestID: "r2"}))
		if !errors.Is(err, ErrNoVision) {
			t.Fatalf("Start = %v, want ErrNoVision", err)
		}
		if n := len(f.storedOf("input.received")); n != 1 {
			t.Errorf("%d inputs, want only the first", n)
		}
	})
	t.Run("a send queued while a run answers is refused", func(t *testing.T) {
		f := newVisionFixture(t, false, answer("ok"))
		release := f.model.holdCall(1)
		ref := f.send("one", "r1")
		f.entered()
		_, err := f.eng.Start(bg, withImage(Spec{ChatID: ref.ChatID, Text: "two", RequestID: "r2"}))
		release()
		if !errors.Is(err, ErrNoVision) {
			t.Fatalf("Start = %v, want ErrNoVision", err)
		}
		f.finished(ref.RunID)
		if n := len(f.storedOf("input.received")); n != 1 {
			t.Errorf("%d inputs, want only the first", n)
		}
	})
	t.Run("an Edit adding an image retracts nothing", func(t *testing.T) {
		f := newVisionFixture(t, false, answer("ok"))
		first := f.send("hi", "r1")
		f.finished(first.RunID)
		_, err := f.eng.Start(bg, withImage(Spec{ChatID: first.ChatID, Text: "edited", RequestID: "ed", ReplaceFrom: first.RunID}))
		if !errors.Is(err, ErrNoVision) {
			t.Fatalf("Start = %v, want ErrNoVision", err)
		}
		if n := len(f.storedOf("turn.retracted")); n != 0 {
			t.Errorf("%d turns retracted, want none", n)
		}
	})
	t.Run("a Regenerate of a turn with an image after the model lost vision retracts nothing", func(t *testing.T) {
		f := newVisionFixture(t, true, answer("ok"))
		first := f.start(withImage(Spec{Model: "m1", Text: "look", RequestID: "r1"}))
		f.finished(first.RunID)
		f.vision = false
		_, err := f.eng.Start(bg, Spec{ChatID: first.ChatID, RequestID: "re", Replace: true})
		if !errors.Is(err, ErrNoVision) {
			t.Fatalf("Start = %v, want ErrNoVision", err)
		}
		if n := len(f.storedOf("turn.retracted")); n != 0 {
			t.Errorf("%d turns retracted, want none", n)
		}
	})
	t.Run("a Replace that edits away the image is sent", func(t *testing.T) {
		f := newVisionFixture(t, true, answer("a1"), answer("a2"))
		first := f.start(withImage(Spec{Model: "m1", Text: "look", RequestID: "r1"}))
		f.finished(first.RunID)
		f.vision = false
		if _, done := f.replace(first.ChatID, "just text"); done.State != string(Done) {
			t.Fatalf("replace finished %+v", done)
		}
	})
	t.Run("text-only sends go without vision", func(t *testing.T) {
		f := newVisionFixture(t, false, answer("ok"), answer("ok2"))
		first := f.send("hi", "r1")
		f.finished(first.RunID)
		next := f.start(Spec{ChatID: first.ChatID, Text: "file", RequestID: "r2", Attachments: []string{"a"}})
		f.finished(next.RunID)
	})
	t.Run("an image sent with a switch to a blind model is refused and stores no chat.model", func(t *testing.T) {
		f := newVisionFixture(t, true, answer("ok"))
		f.blind = map[string]bool{"m2": true}
		first := f.send("hi", "r1")
		f.finished(first.RunID)
		_, err := f.eng.Start(bg, withImage(Spec{ChatID: first.ChatID, Model: "m2", Text: "look", RequestID: "r2"}))
		if !errors.Is(err, ErrNoVision) {
			t.Fatalf("Start = %v, want ErrNoVision", err)
		}
		if got := f.chatModels(first.ChatID); !slices.Equal(got, []string{"m1"}) {
			t.Errorf("chat.model events %v, want only m1", got)
		}
	})
	t.Run("an image sent to an active run is checked against that run's model, not the new one", func(t *testing.T) {
		f := newVisionFixture(t, true, answer("ok"))
		f.blind = map[string]bool{"m1": true}
		release := f.model.holdCall(1)
		ref := f.send("one", "r1")
		f.entered()
		_, err := f.eng.Start(bg, withImage(Spec{ChatID: ref.ChatID, Model: "m2", Text: "look", RequestID: "r2"}))
		release()
		if !errors.Is(err, ErrNoVision) {
			t.Fatalf("Start = %v, want ErrNoVision", err)
		}
		f.finished(ref.RunID)
		if got := f.chatModels(ref.ChatID); !slices.Equal(got, []string{"m1"}) {
			t.Errorf("chat.model events %v, want only m1", got)
		}
	})
	t.Run("a model that can't be looked up is not refused here", func(t *testing.T) {
		f := newVisionFixture(t, false)
		f.modelErrs["m1"] = provider.ErrUnknownModel
		ref, err := f.eng.Start(bg, withImage(Spec{Model: "m1", Text: "look", RequestID: "r1"}))
		if err != nil {
			t.Fatalf("Start = %v, want queued", err)
		}
		f.finished(ref.RunID)
	})
}

func TestSendWithAttachments(t *testing.T) {
	texts := map[string]string{"a": "alpha", "b": "beta", "c": "gamma"}
	block := func(id string) string { return budget.FileBlock(id+".txt", texts[id]) }
	newFilesFixture := func(t *testing.T, turns ...providertest.Turn) (*fixture, *fakeFiles) {
		t.Helper()
		f := newFixture(t)
		ff := f.useFiles(texts, turns...)
		return f, ff
	}
	inputs := func(t *testing.T, f *fixture) []event.InputReceived {
		t.Helper()
		var out []event.InputReceived
		for _, e := range f.storedOf("input.received") {
			out = append(out, decodeAs[event.InputReceived](t, e))
		}
		return out
	}

	t.Run("blank text with attachments queues a run whose input carries their metadata, then claims them", func(t *testing.T) {
		f, ff := newFilesFixture(t, answer("ok"))
		ref := f.start(Spec{Model: "m1", RequestID: "r1", Attachments: []string{"a", "b"}})
		f.finished(ref.RunID)
		in := inputs(t, f)
		if len(in) != 1 || len(in[0].Attachments) != 2 || in[0].Attachments[0].ID != "a" || in[0].Attachments[1].Name != "b.txt" {
			t.Fatalf("inputs = %+v", in)
		}
		if want := [][]string{{ref.ChatID, "a", "b"}}; !reflect.DeepEqual(ff.claims, want) {
			t.Errorf("claims = %v, want %v", ff.claims, want)
		}
		if got, want := f.prompt(0), []string{"user:" + block("a") + "\n\n" + block("b")}; !slices.Equal(got, want) {
			t.Errorf("prompt = %q, want %q", got, want)
		}
	})

	t.Run("a new chat checks before chat.created, and a failing Check leaves no chat", func(t *testing.T) {
		f, ff := newFilesFixture(t, answer("ok"))
		_, err := f.eng.Start(bg, Spec{Model: "m1", RequestID: "r1", Attachments: []string{"missing"}})
		if !errors.Is(err, attachments.ErrNotFound) {
			t.Fatalf("Start = %v, want ErrNotFound", err)
		}
		if len(ff.chatIDs) != 1 {
			t.Fatalf("checks = %v", ff.checks)
		}
		if _, _, err := f.store.Chat(bg, ff.chatIDs[0]); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Chat = %v, want store.ErrNotFound", err)
		}
		if n := len(f.stored()); n != 0 {
			t.Errorf("%d events written, want none", n)
		}
	})

	t.Run("11 ids, a repeated id, an empty id, or no Files is ErrBadInput", func(t *testing.T) {
		f, _ := newFilesFixture(t)
		eleven := make([]string, 11)
		for i := range eleven {
			eleven[i] = fmt.Sprintf("id%d", i)
		}
		for name, ids := range map[string][]string{"11 ids": eleven, "repeated": {"a", "a"}, "empty id": {"a", ""}} {
			if _, err := f.eng.Start(bg, Spec{Model: "m1", RequestID: "r-" + name, Attachments: ids}); !errors.Is(err, ErrBadInput) {
				t.Errorf("%s: Start = %v, want ErrBadInput", name, err)
			}
		}
		bare := newFixture(t)
		if _, err := bare.eng.Start(bg, Spec{Model: "m1", RequestID: "r1", Attachments: []string{"a"}}); !errors.Is(err, ErrBadInput) {
			t.Errorf("without Files: Start = %v, want ErrBadInput", err)
		}
	})

	t.Run("a Claim error is logged and the run is still returned", func(t *testing.T) {
		f, ff := newFilesFixture(t, answer("ok"))
		ff.claimErr = errors.New("disk full")
		ref, err := f.eng.Start(bg, Spec{Model: "m1", RequestID: "r1", Attachments: []string{"a"}})
		if err != nil || ref.RunID == "" {
			t.Fatalf("Start = %+v, %v", ref, err)
		}
		f.finished(ref.RunID)
	})

	t.Run("an input queued into an active run carries its attachments", func(t *testing.T) {
		f, ff := newFilesFixture(t, answer("r1"), answer("r2"))
		release := f.model.holdCall(1)
		ref := f.send("one", "req-1")
		f.entered()
		f.start(Spec{ChatID: ref.ChatID, Text: "two", RequestID: "req-2", Attachments: []string{"c"}})
		release()
		f.finished(ref.RunID)
		in := inputs(t, f)
		if len(in) != 2 || len(in[1].Attachments) != 1 || in[1].Attachments[0].ID != "c" {
			t.Fatalf("inputs = %+v", in)
		}
		if want := [][]string{{ref.ChatID, "c"}}; !reflect.DeepEqual(ff.claims, want) {
			t.Errorf("claims = %v, want %v", ff.claims, want)
		}
	})

	t.Run("Regenerate resends the attachments without calling Check", func(t *testing.T) {
		f, ff := newFilesFixture(t, answer("a1"), answer("a2"))
		first := f.start(Spec{Model: "m1", Text: "why?", RequestID: "r1", Attachments: []string{"a"}})
		f.finished(first.RunID)
		f.replace(first.ChatID, "")
		if len(ff.checks) != 1 || len(ff.claims) != 1 {
			t.Errorf("checks %v, claims %v: want only the first send's", ff.checks, ff.claims)
		}
		want := "user:" + block("a") + "\n\nwhy?"
		if got := f.prompt(1); !slices.Equal(got, []string{want}) {
			t.Errorf("second prompt = %q, want %q", got, want)
		}
		if in := inputs(t, f); len(in) != 2 || len(in[1].Attachments) != 1 || in[1].Attachments[0].ID != "a" {
			t.Errorf("inputs = %+v", in)
		}
	})

	t.Run("Edit with new ids checks and claims them", func(t *testing.T) {
		f, ff := newFilesFixture(t, answer("a1"), answer("a2"))
		first := f.start(Spec{Model: "m1", Text: "why?", RequestID: "r1", Attachments: []string{"a"}})
		f.finished(first.RunID)
		edit := f.start(Spec{ChatID: first.ChatID, Text: "edited", RequestID: "ed", ReplaceFrom: first.RunID, Attachments: []string{"b"}})
		f.finished(edit.RunID)
		if want := [][]string{{"a"}, {"b"}}; !reflect.DeepEqual(ff.checks, want) {
			t.Errorf("checks = %v, want %v", ff.checks, want)
		}
		if want := [][]string{{first.ChatID, "a"}, {first.ChatID, "b"}}; !reflect.DeepEqual(ff.claims, want) {
			t.Errorf("claims = %v, want %v", ff.claims, want)
		}
		want := "user:" + block("b") + "\n\nedited"
		if got := f.prompt(1); !slices.Equal(got, []string{want}) {
			t.Errorf("edit prompt = %q, want %q", got, want)
		}
	})

	t.Run("Rewind returns the first input's attachments", func(t *testing.T) {
		f, _ := newFilesFixture(t, answer("a1"))
		ref := f.start(Spec{Model: "m1", RequestID: "r1", Attachments: []string{"a", "b"}})
		f.finished(ref.RunID)
		got, err := f.eng.Rewind(bg, ref.ChatID, ref.RunID)
		if err != nil || len(got.Attachments) != 2 || got.Attachments[0].ID != "a" || got.Attachments[1].ID != "b" {
			t.Fatalf("rewound %+v, err %v", got, err)
		}
	})

	t.Run("a first input of only a file is titled from its name", func(t *testing.T) {
		f := newFixture(t)
		f.profiles = profile.Builtin()
		f.files = &fakeFiles{texts: texts}
		f.newEngine(answer("a1"), answer("Quarterly numbers"))
		ref := f.start(Spec{Model: "m1", RequestID: "r1", Attachments: []string{"a"}})
		f.finished(ref.RunID)
		reqs := f.titleRequests()
		if len(reqs) != 1 || reqs[0].Messages[1].Parts[0].Text != "a.txt" {
			t.Fatalf("title requests = %+v, want one asking about a.txt", reqs)
		}
	})
}

func TestRecall(t *testing.T) {
	const (
		fact     = "The boiler serial number is KX4471, bought in Turda."
		question = "What was the boiler serial number?"
		block    = "Earlier in this conversation (use it only if it helps):\n\nUser: " + fact
	)
	// summarised is a chat whose first turn, the fact, a compaction has replaced; the model then answers with more.
	summarised := func(t *testing.T, attachment string, more ...providertest.Turn) (*fixture, string) {
		turns := append([]providertest.Turn{answer("a1"), answer("a2"), answer("a3"), answer("a4"), answer("SUMMARY")}, more...)
		f := newFixture(t)
		var files []string
		if attachment != "" {
			f.useFiles(map[string]string{"f1": attachment}, turns...)
			files = []string{"f1"}
		} else {
			f.newEngine(turns...)
		}
		first := f.start(Spec{Model: "m1", Text: fact, Attachments: files, RequestID: "req-first"})
		f.finished(first.RunID)
		for _, q := range []string{"q2", "q3", "q4"} {
			f.say(first.ChatID, q)
		}
		ref, err := f.eng.Compact(bg, first.ChatID, "")
		if err != nil {
			t.Fatal(err)
		}
		if fin := f.finished(ref.RunID); fin.State != "done" || len(f.storedOf("compaction.completed")) != 1 {
			t.Fatalf("finished %+v", fin)
		}
		return f, first.ChatID
	}

	t.Run("a question about a summarised detail is sent with the message that holds it", func(t *testing.T) {
		f, chatID := summarised(t, "", answer("ok"), answer("you're welcome"))
		f.say(chatID, question)
		if got, want := f.lastSent(5), "user:"+question+"\n\n"+block; got != want {
			t.Fatalf("sent %q, want %q", got, want)
		}
		if got, want := f.storedAnswers()[4].Stats.RecallTokens, budget.EstimateTokens(block); got != want {
			t.Fatalf("recallTokens %d, want %d", got, want)
		}
		f.checkContext(chatID)

		f.say(chatID, "thanks a lot")
		got := f.prompt(6)
		if got[len(got)-1] != "user:thanks a lot" || got[len(got)-3] != "user:"+question {
			t.Fatalf("sent %q", got)
		}
		if n := f.storedAnswers()[5].Stats.RecallTokens; n != 0 {
			t.Fatalf("recallTokens %d, want 0", n)
		}
	})

	t.Run("an attachment's text is not recalled", func(t *testing.T) {
		f, chatID := summarised(t, "boiler serial number filesecret", answer("ok"))
		f.say(chatID, question)
		// The file is searched on its own; the recalled block holds only the message's text.
		files := "From the attached files (only the parts that match, not the whole text):\n\n" +
			"[f1.txt]\nboiler serial number filesecret\n\n(1 of 1 passages of f1.txt)"
		if got, want := f.lastSent(5), "user:"+question+"\n\n"+files+"\n\n"+block; got != want {
			t.Fatalf("sent %q, want %q", got, want)
		}
	})

	t.Run("a stopped answer keeps its recalled tokens", func(t *testing.T) {
		f, chatID := summarised(t, "", providertest.Turn{Text: []string{"par", "tial"}, Hang: true})
		ref := f.start(Spec{ChatID: chatID, Text: question, RequestID: "req-ask"})
		f.waitFor("message.delta", ref.RunID)
		f.waitFor("message.delta", ref.RunID)
		if err := f.eng.Stop(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
		answers := f.storedAnswers()
		if last := answers[len(answers)-1]; !last.Partial || last.Stats.RecallTokens <= 0 {
			t.Fatalf("answer %+v", last)
		}
	})

	t.Run("compacting a chat with an unanswered question leaves recall out of tokensBefore", func(t *testing.T) {
		f, chatID := summarised(t, "", answer("a5"), providertest.Turn{Hang: true}, answer("SUMMARY TWO"))
		f.say(chatID, "q5")
		ref := f.start(Spec{ChatID: chatID, Text: question, RequestID: "req-ask"})
		waitUntil(t, func() bool { return len(f.model.Requests()) == 7 })
		if err := f.eng.Stop(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
		used := f.contextOf(chatID).Used // the question is unanswered, so this counts its recalled block
		compact, err := f.eng.Compact(bg, chatID, "")
		if err != nil {
			t.Fatal(err)
		}
		f.finished(compact.RunID)
		done := f.storedOf("compaction.completed")
		if got, want := decodeAs[event.CompactionCompleted](t, done[len(done)-1]).TokensBefore,
			used-budget.EstimateTokens(block); got != want {
			t.Fatalf("tokensBefore %d, want %d", got, want)
		}
	})

	t.Run("an answer after a compaction in its own send recalls what was just summarised", func(t *testing.T) {
		const serial = "The boiler serial number is KX4471."
		f := newFixture(t, answer(long("a1", 700)), answer("a2"), answer(long("a3", 700)), answer("SUMMARY"), answer("a4"))
		f.size = 2048
		first, _ := f.say("", serial)
		f.say(first.ChatID, long("q2", 700))
		f.say(first.ChatID, long("q3", 700))
		input := question + " " + strings.Repeat("v", 1165)
		if _, fin := f.say(first.ChatID, input); fin.State != "done" {
			t.Fatalf("finished %+v", fin)
		}
		done := f.storedOf("compaction.completed")
		if len(done) != 1 || len(f.compactions()) != 1 || len(f.model.Requests()) != 5 {
			t.Fatalf("%d compactions, %d requests", len(done), len(f.model.Requests()))
		}
		want := "user:" + input + "\n\nEarlier in this conversation (use it only if it helps):\n\nUser: " + serial
		if got := f.lastSent(4); got != want {
			t.Fatalf("sent %q", got)
		}
		stats := f.storedAnswers()[3].Stats
		if after := decodeAs[event.CompactionCompleted](t, done[0]).TokensAfter; stats.RecallTokens == 0 ||
			after != stats.PromptTokens-stats.RecallTokens {
			t.Fatalf("tokensAfter %d, stats %+v", after, stats)
		}
	})
}

// archive puts the chat in the archive.
func (f *fixture) archive(chatID string) {
	f.t.Helper()
	if _, err := f.store.Log().Append(bg, "chat:"+chatID, event.ChatArchived{Archived: true}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) archivedAt(chatID string) int64 {
	f.t.Helper()
	chat, _, err := f.store.Chat(bg, chatID)
	if err != nil {
		f.t.Fatal(err)
	}
	return chat.ArchivedAt
}

// wantUnarchive checks that the events stored after the first from of them begin with chat.archived {false} and then
// next, in this order.
func (f *fixture) wantUnarchive(from int, next ...string) []event.Event {
	f.t.Helper()
	added := f.stored()[from:]
	want := append([]string{"chat.archived"}, next...)
	var types []string
	for _, e := range added {
		types = append(types, e.Type)
	}
	if len(types) < len(want) || !slices.Equal(types[:len(want)], want) {
		f.t.Fatalf("appended %v, want %v first", types, want)
	}
	if decodeAs[event.ChatArchived](f.t, added[0]).Archived {
		f.t.Fatal("chat.archived {true}, want false")
	}
	return added
}

func TestASendTakesAChatOutOfTheArchive(t *testing.T) {
	t.Run("with a new model, chat.archived goes before chat.model and the run", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"))
		ref, _ := f.say("", "one")
		f.archive(ref.ChatID)
		before := len(f.stored())
		next := f.start(Spec{ChatID: ref.ChatID, Model: "m2", Text: "two", RequestID: "next"})
		added := f.wantUnarchive(before, "chat.model", "run.queued")
		if chat := "chat:" + ref.ChatID; added[0].Stream != chat || added[1].Stream != chat {
			t.Fatalf("streams %s, %s", added[0].Stream, added[1].Stream)
		}
		if at := f.archivedAt(ref.ChatID); at != 0 {
			t.Fatalf("ArchivedAt %d", at)
		}
		f.finished(next.RunID)
	})

	t.Run("an input to the active run comes after chat.archived and Ref.Seq is the input's", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"))
		release := f.model.holdCall(1)
		ref := f.send("one", "req-1")
		f.entered()
		f.archive(ref.ChatID)
		before := len(f.stored())
		second := f.start(Spec{ChatID: ref.ChatID, Text: "two", RequestID: "req-2"})
		added := f.wantUnarchive(before, "input.received")
		if second.RunID != ref.RunID || second.Seq != added[1].Seq {
			t.Fatalf("ref %+v, want run %s and seq %d", second, ref.RunID, added[1].Seq)
		}
		release()
		f.finished(ref.RunID)
	})

	t.Run("Regenerate", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"))
		ref, _ := f.say("", "one")
		f.archive(ref.ChatID)
		before := len(f.stored())
		f.replace(ref.ChatID, "")
		f.wantUnarchive(before, "turn.retracted", "run.queued")
		if at := f.archivedAt(ref.ChatID); at != 0 {
			t.Fatalf("ArchivedAt %d", at)
		}
	})

	t.Run("an edit", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"))
		ref, _ := f.say("", "one")
		f.archive(ref.ChatID)
		before := len(f.stored())
		edit := f.start(Spec{ChatID: ref.ChatID, ReplaceFrom: ref.RunID, Text: "edited", RequestID: "edit"})
		f.wantUnarchive(before, "turn.retracted", "run.queued")
		if at := f.archivedAt(ref.ChatID); at != 0 {
			t.Fatalf("ArchivedAt %d", at)
		}
		f.finished(edit.RunID)
	})

	t.Run("a send that fails leaves it archived", func(t *testing.T) {
		f := newFixture(t, answer("a1"))
		ref, _ := f.say("", "one")
		f.archive(ref.ChatID)
		before := len(f.stored())
		f.failOn("run.queued")
		if _, err := f.eng.Start(bg, Spec{ChatID: ref.ChatID, Text: "two", RequestID: "two"}); !errors.Is(err, errProjector) {
			t.Fatalf("Start: %v", err)
		}
		if n := len(f.stored()) - before; n != 0 || f.archivedAt(ref.ChatID) == 0 {
			t.Fatalf("%d events appended, ArchivedAt %d", n, f.archivedAt(ref.ChatID))
		}
	})

	t.Run("the same request id again appends nothing and leaves it archived", func(t *testing.T) {
		f := newFixture(t, answer("a1"))
		spec := Spec{Model: "m1", Text: "one", RequestID: "req-1"}
		ref := f.start(spec)
		f.finished(ref.RunID)
		f.archive(ref.ChatID)
		before := len(f.stored())
		spec.ChatID = ref.ChatID
		f.start(spec)
		if n := len(f.stored()) - before; n != 0 || f.archivedAt(ref.ChatID) == 0 {
			t.Fatalf("%d events appended, ArchivedAt %d", n, f.archivedAt(ref.ChatID))
		}
	})
}

func TestRewindCompactAndAFinishedAnswerLeaveAChatArchived(t *testing.T) {
	t.Run("Rewind", func(t *testing.T) {
		f := newFixture(t, answer("a1"), answer("a2"))
		first, _ := f.say("", "one")
		second, _ := f.say(first.ChatID, "two")
		f.archive(first.ChatID)
		if _, err := f.eng.Rewind(bg, first.ChatID, second.RunID); err != nil {
			t.Fatal(err)
		}
		if f.archivedAt(first.ChatID) == 0 {
			t.Fatal("unarchived")
		}
	})

	t.Run("Compact", func(t *testing.T) {
		// Compact now needs two turns before the last two.
		f := newFixture(t, answer("a1"), answer("a2"), answer("a3"), answer("a4"), answer("SUMMARY"))
		first, _ := f.say("", "one")
		f.say(first.ChatID, "two")
		f.say(first.ChatID, "three")
		f.say(first.ChatID, "four")
		f.archive(first.ChatID)
		ref, err := f.eng.Compact(bg, first.ChatID, "")
		if err != nil {
			t.Fatal(err)
		}
		f.finished(ref.RunID)
		if len(f.storedOf("compaction.completed")) != 1 || f.archivedAt(first.ChatID) == 0 {
			t.Fatalf("%d compactions, ArchivedAt %d", len(f.storedOf("compaction.completed")), f.archivedAt(first.ChatID))
		}
	})

	t.Run("an answer that ends after archiving", func(t *testing.T) {
		f := newFixture(t, answer("a1"))
		release := f.model.holdCall(1)
		ref := f.send("one", "req-1")
		f.entered()
		f.archive(ref.ChatID)
		release()
		if fin := f.finished(ref.RunID); fin.State != "done" || f.archivedAt(ref.ChatID) == 0 {
			t.Fatalf("finished %+v, ArchivedAt %d", fin, f.archivedAt(ref.ChatID))
		}
	})
}
