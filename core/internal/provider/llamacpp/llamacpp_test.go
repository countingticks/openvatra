package llamacpp

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/engine"
	"github.com/countingticks/openvatra/core/internal/provider"
)

// fakeInstance records what the router does to a started server.
type fakeInstance struct {
	id     string
	url    string // "" = http://<id>, a server nobody answers on
	events *eventLog
	// measured is what the server reported while it loaded; the zero value reports nothing.
	measured engine.Resources
	asked    *atomic.Int32 // counts Measured calls; nil = not counted
	// exited is closed when the server exits, by itself (exit) or when stopped; nil = it never reports an exit.
	exited   chan struct{}
	exitOnce sync.Once
	stopped  atomic.Bool // the process is gone, without exited saying so
}

// exit makes the server exit by itself.
func (f *fakeInstance) exit() {
	if f.exited != nil {
		f.exitOnce.Do(func() { close(f.exited) })
	}
}

// recorder collects what Config.Record is given.
type recorder struct {
	mu  sync.Mutex
	got []Measurement
}

func (r *recorder) record(m Measurement) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, m)
}

func (r *recorder) all() []Measurement {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.got)
}

// waitRecorded waits (with a deadline) until n measurements arrived, and returns them.
func (r *recorder) waitRecorded(t *testing.T, n int) []Measurement {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := r.all(); len(got) >= n {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("recorded %v, want %d measurements", r.all(), n)
	return nil
}

func (f *fakeInstance) Stop(time.Duration) {
	f.events.add("stop " + f.id)
	f.exit() // a real server exits when stopped
}
func (f *fakeInstance) BaseURL() string {
	if f.url != "" {
		return f.url
	}
	return "http://" + f.id
}
func (f *fakeInstance) State() engine.State {
	if f.stopped.Load() {
		return engine.StateStopped
	}
	select {
	case <-f.exited: // a nil channel never selects
		return engine.StateStopped
	default:
		return engine.StateReady
	}
}
func (f *fakeInstance) Wait() <-chan struct{} { return f.exited }
func (f *fakeInstance) Measured() (engine.Resources, bool) {
	if f.asked != nil {
		f.asked.Add(1)
	}
	return f.measured, f.measured.Known
}

// testStart records the start and runs startFn (nil: succeeds at once). Its instances exit when stopped.
func testStart(events *eventLog, startFn func(id string) func() error) func(context.Context, engine.Spec) (engine.Instance, error) {
	return startKeeping(events, startFn, nil)
}

// testStartKeep is testStart that keeps each model's latest instance in keep, so a test can make it exit.
func testStartKeep(events *eventLog, keep *instances) func(context.Context, engine.Spec) (engine.Instance, error) {
	return startKeeping(events, nil, keep)
}

func startKeeping(events *eventLog, startFn func(id string) func() error, keep *instances) func(context.Context, engine.Spec) (engine.Instance, error) {
	return func(ctx context.Context, spec engine.Spec) (engine.Instance, error) {
		events.add("start " + spec.Model)
		if startFn != nil {
			if fn := startFn(spec.Model); fn != nil {
				if err := fn(); err != nil {
					return nil, err
				}
			}
		}
		inst := &fakeInstance{id: spec.Model, events: events, exited: make(chan struct{})}
		if keep != nil {
			keep.put(inst)
		}
		return inst, nil
	}
}

// instances holds the latest started instance per model id.
type instances struct {
	mu sync.Mutex
	m  map[string]*fakeInstance
}

func (k *instances) put(f *fakeInstance) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.m == nil {
		k.m = map[string]*fakeInstance{}
	}
	k.m[f.id] = f
}

func (k *instances) get(id string) *fakeInstance {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.m[id]
}

func testPlan(id string, embedding bool) (engine.Spec, error) {
	if id == "missing" {
		return engine.Spec{}, provider.ErrUnknownModel
	}
	return engine.Spec{Model: id, Embedding: embedding}, nil
}

type eventLog struct {
	mu sync.Mutex
	l  []string
}

func (e *eventLog) add(s string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.l = append(e.l, s)
}

func (e *eventLog) get() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.l...)
}

func newTestProvider(events *eventLog, startFn func(id string) func() error) *Provider {
	return New(Config{
		Plan:           testPlan,
		Start:          testStart(events, startFn),
		EmbeddingModel: func() string { return "embed" },
		LoadTimeout:    time.Second,
	})
}

// newServerProvider is a provider whose started instances answer on urlFor(id), a test HTTP server.
func newServerProvider(events *eventLog, urlFor func(id string) string) *Provider {
	return New(Config{
		Plan: testPlan,
		Start: func(_ context.Context, spec engine.Spec) (engine.Instance, error) {
			events.add("start " + spec.Model)
			return &fakeInstance{id: spec.Model, url: urlFor(spec.Model), events: events}, nil
		},
		EmbeddingModel: func() string { return "embed" },
		LoadTimeout:    time.Second,
	})
}

// newImageProvider is newServerProvider with every model answering on url and image parts read by image.
func newImageProvider(url string, image func(context.Context, string) (string, []byte, error)) *Provider {
	p := newServerProvider(&eventLog{}, func(string) string { return url })
	p.cfg.Image = image
	return p
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestSameModelLoadsOnce(t *testing.T) {
	ev := &eventLog{}
	r := newTestProvider(ev, nil)

	for range 3 {
		url, release, err := r.Acquire(context.Background(), provider.KindChat, "a")
		if err != nil || url != "http://a" {
			t.Fatalf("Acquire = %q, %v", url, err)
		}
		release()
	}
	if got := ev.get(); !equal(got, []string{"start a"}) {
		t.Fatalf("events = %v", got)
	}
}

func TestSwapStopsOldAfterItsRequestsFinish(t *testing.T) {
	ev := &eventLog{}
	r := newTestProvider(ev, nil)

	_, releaseA, err := r.Acquire(context.Background(), provider.KindChat, "a")
	if err != nil {
		t.Fatal(err)
	}

	swapped := make(chan error, 1)
	go func() {
		_, release, err := r.Acquire(context.Background(), provider.KindChat, "b")
		if err == nil {
			release()
		}
		swapped <- err
	}()

	// "a" still has a request in flight, so it must not be stopped yet.
	select {
	case <-swapped:
		t.Fatal("swap finished while the old model was still serving")
	case <-time.After(100 * time.Millisecond):
	}
	if got := ev.get(); !equal(got, []string{"start a"}) {
		t.Fatalf("events before release = %v", got)
	}

	releaseA()
	if err := <-swapped; err != nil {
		t.Fatal(err)
	}
	if got := ev.get(); !equal(got, []string{"start a", "stop a", "start b"}) {
		t.Fatalf("events = %v", got)
	}
}

func TestRequestsWaitWhileLoading(t *testing.T) {
	ev := &eventLog{}
	gate := make(chan struct{})
	r := newTestProvider(ev, func(string) func() error {
		return func() error { <-gate; return nil }
	})

	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, release, err := r.Acquire(context.Background(), provider.KindChat, "a")
			if err == nil {
				release()
			}
			results <- err
		}()
	}
	time.Sleep(100 * time.Millisecond)
	select {
	case <-results:
		t.Fatal("a request returned before the model was ready")
	default:
	}

	close(gate)
	wg.Wait()
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if got := ev.get(); !equal(got, []string{"start a"}) {
		t.Fatalf("two waiters caused events %v, want one start", got)
	}
}

func TestCancelledWaiterDoesNotAbortTheLoad(t *testing.T) {
	ev := &eventLog{}
	gate := make(chan struct{})
	r := newTestProvider(ev, func(string) func() error {
		return func() error { <-gate; return nil }
	})

	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() {
		_, _, err := r.Acquire(ctx, provider.KindChat, "a")
		first <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}

	close(gate)
	_, release, err := r.Acquire(context.Background(), provider.KindChat, "a")
	if err != nil {
		t.Fatalf("second request failed: %v", err)
	}
	release()
}

func TestFailedLoadIsRetried(t *testing.T) {
	ev := &eventLog{}
	calls := 0
	r := newTestProvider(ev, func(string) func() error {
		return func() error {
			calls++
			if calls == 1 {
				return errors.New("boom")
			}
			return nil
		}
	})

	_, _, err := r.Acquire(context.Background(), provider.KindChat, "a")
	var le *provider.LoadError
	if !errors.As(err, &le) || !strings.HasPrefix(err.Error(), "load ") {
		t.Fatalf("first load error = %v, want a *provider.LoadError starting with \"load \"", err)
	}
	_, release, err := r.Acquire(context.Background(), provider.KindChat, "a")
	if err != nil {
		t.Fatalf("retry failed: %v", err)
	}
	release()
}

func TestUnknownModelKeepsCurrentRunning(t *testing.T) {
	ev := &eventLog{}
	r := newTestProvider(ev, nil)

	_, release, _ := r.Acquire(context.Background(), provider.KindChat, "a")
	release()
	if _, _, err := r.Acquire(context.Background(), provider.KindChat, "missing"); !errors.Is(err, provider.ErrUnknownModel) {
		t.Fatalf("err = %v, want provider.ErrUnknownModel", err)
	}
	if got := ev.get(); !equal(got, []string{"start a"}) {
		t.Fatalf("events = %v; the running model must not be stopped (and nothing started for missing)", got)
	}
}

func TestStartThatOutlastsLoadTimeoutFailsTheLoad(t *testing.T) {
	r := New(Config{
		Plan: testPlan,
		Start: func(ctx context.Context, _ engine.Spec) (engine.Instance, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
		EmbeddingModel: func() string { return "" },
		LoadTimeout:    50 * time.Millisecond,
	})
	if _, _, err := r.Acquire(context.Background(), provider.KindChat, "a"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want one wrapping context.DeadlineExceeded", err)
	}
	if snap := r.States(); len(snap) != 1 || snap[0].State != provider.StateError {
		t.Fatalf("snapshot = %v, want the model in error", snap)
	}
}

func TestEmbeddingUsesItsOwnSlotAndIgnoresBodyModel(t *testing.T) {
	ev := &eventLog{}
	r := newTestProvider(ev, nil)

	_, rc, _ := r.Acquire(context.Background(), provider.KindChat, "a")
	defer rc()
	url, re, err := r.Acquire(context.Background(), provider.KindEmbedding, "whatever")
	if err != nil || url != "http://embed" {
		t.Fatalf("Acquire = %q, %v", url, err)
	}
	re()
	if got := ev.get(); !equal(got, []string{"start a", "start embed"}) {
		t.Fatalf("events = %v; chat model must stay loaded", got)
	}
}

// recordingProvider starts every model as a fakeInstance reporting measured (started: fails when it returns an error).
func recordingProvider(rec *recorder, asked *atomic.Int32, measured engine.Resources, started error) *Provider {
	return New(Config{
		Plan: testPlan,
		Start: func(_ context.Context, spec engine.Spec) (engine.Instance, error) {
			if started != nil {
				return nil, started
			}
			return &fakeInstance{id: spec.Model, events: &eventLog{}, measured: measured, asked: asked}, nil
		},
		EmbeddingModel: func() string { return "embed" },
		LoadTimeout:    time.Second,
		Record:         rec.record,
	})
}

var measuredMemory = engine.Resources{VRAMBytes: 100, RAMBytes: 50, Known: true, Source: "measured"}

func TestLoadRecordsWhatTheServerMeasured(t *testing.T) {
	rec := &recorder{}
	r := recordingProvider(rec, nil, measuredMemory, nil)
	_, release, err := r.Acquire(context.Background(), provider.KindChat, "a")
	if err != nil {
		t.Fatal(err)
	}
	release()
	got := rec.waitRecorded(t, 1)
	if want := (Measurement{Spec: engine.Spec{Model: "a"}, Memory: measuredMemory}); len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("recorded %+v, want %+v", got, want)
	}
}

func TestStatesShowWhatTheServerMeasured(t *testing.T) {
	for name, kind := range map[string]provider.Kind{"chat": provider.KindChat, "embedding": provider.KindEmbedding} {
		t.Run(name, func(t *testing.T) {
			r := recordingProvider(&recorder{}, nil, measuredMemory, nil)
			id := "a"
			if kind == provider.KindEmbedding {
				id = "embed"
			}
			_, release, err := r.Acquire(context.Background(), kind, id)
			if err != nil {
				t.Fatal(err)
			}
			release()
			st := r.States()
			if len(st) != 1 || st[0].State != provider.StateReady || st[0].Memory == nil || *st[0].Memory != measuredMemory {
				t.Fatalf("states = %+v, want %s ready with %+v", st, id, measuredMemory)
			}
		})
	}
}

func TestStatesWithoutMeasurement(t *testing.T) {
	r := recordingProvider(&recorder{}, nil, engine.Resources{}, nil)
	_, release, err := r.Acquire(context.Background(), provider.KindChat, "a")
	if err != nil {
		t.Fatal(err)
	}
	release()
	if st := r.States(); len(st) != 1 || st[0].State != provider.StateReady || st[0].Memory != nil {
		t.Fatalf("states = %+v, want a ready with no memory", st)
	}
	r.Unload("a")
	if st := r.States(); len(st) != 0 {
		t.Fatalf("states after unload = %+v, want none", st)
	}
}

func TestLoadRecordsNothingWhenNothingWasMeasured(t *testing.T) {
	cases := map[string]struct {
		kind     provider.Kind
		measured engine.Resources
		started  error
	}{
		"nothing measured":  {provider.KindChat, engine.Resources{}, nil},
		"failed load":       {provider.KindChat, measuredMemory, errors.New("boom")},
		"an embedding load": {provider.KindEmbedding, measuredMemory, nil},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rec, asked := &recorder{}, &atomic.Int32{}
			r := recordingProvider(rec, asked, tc.measured, tc.started)
			_, release, err := r.Acquire(context.Background(), tc.kind, "a")
			if (err != nil) != (tc.started != nil) {
				t.Fatalf("Acquire: %v", err)
			}
			if err == nil {
				release()
				// Measured is asked just before Record would be called.
				deadline := time.Now().Add(2 * time.Second)
				for asked.Load() == 0 && time.Now().Before(deadline) {
					time.Sleep(5 * time.Millisecond)
				}
			}
			if got := rec.all(); len(got) != 0 {
				t.Fatalf("recorded %+v, want nothing", got)
			}
		})
	}
}

func TestLoadWithoutRecordLoadsNormally(t *testing.T) {
	r := New(Config{
		Plan: testPlan,
		Start: func(_ context.Context, spec engine.Spec) (engine.Instance, error) {
			return &fakeInstance{id: spec.Model, events: &eventLog{}, measured: measuredMemory}, nil
		},
		EmbeddingModel: func() string { return "embed" },
		LoadTimeout:    time.Second,
	})
	_, release, err := r.Acquire(context.Background(), provider.KindChat, "a")
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestNoEmbeddingModelChosen(t *testing.T) {
	r := New(Config{EmbeddingModel: func() string { return "" }})
	if _, _, err := r.Acquire(context.Background(), provider.KindEmbedding, ""); !errors.Is(err, provider.ErrNoEmbeddingModel) {
		t.Fatalf("err = %v", err)
	}
}

func TestCloseStopsEverything(t *testing.T) {
	ev := &eventLog{}
	r := newTestProvider(ev, nil)
	_, ra, _ := r.Acquire(context.Background(), provider.KindChat, "a")
	ra()
	_, re, _ := r.Acquire(context.Background(), provider.KindEmbedding, "")
	re()

	r.Close()
	got := ev.get()
	if len(got) != 4 || got[2] == got[3] {
		t.Fatalf("events = %v, want both servers stopped", got)
	}
}

func TestDescribe(t *testing.T) {
	if id := New(Config{}).Describe().ID; id != "provider.llamacpp" {
		t.Fatalf("ID = %q", id)
	}
}

func TestModels(t *testing.T) {
	want := []provider.Model{{ID: "qwen", Kind: provider.ModelChat, Vision: true}, {ID: "embed", Kind: provider.ModelEmbedding}}
	got, err := New(Config{List: func() ([]provider.Model, error) { return want, nil }}).Models(context.Background())
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Models = %v, %v; want %v", got, err, want)
	}

	boom := errors.New("no folder")
	if _, err := New(Config{List: func() ([]provider.Model, error) { return nil, boom }}).Models(context.Background()); err != boom {
		t.Fatalf("err = %v, want the List error", err)
	}

	got, err = New(Config{}).Models(context.Background())
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("nil List: Models = %#v, %v; want an empty list", got, err)
	}
}

// waitStates polls p.States until want accepts them, with a deadline.
func waitStates(t *testing.T, p *Provider, want func([]provider.ModelState) bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if want(p.States()) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("states = %+v", p.States())
}

// holds checks that ok stays true for a short while: what a background goroutine might still break.
func holds(t *testing.T, what string, ok func() bool) {
	t.Helper()
	until := time.Now().Add(50 * time.Millisecond)
	for time.Now().Before(until) {
		if !ok() {
			t.Fatalf("%s no longer holds", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// onlyReady accepts states that hold exactly id, ready, with no error.
func onlyReady(id string) func([]provider.ModelState) bool {
	return func(st []provider.ModelState) bool {
		return len(st) == 1 && st[0].ID == id && st[0].State == provider.StateReady && st[0].Error == ""
	}
}

func newKeepProvider(ev *eventLog, keep *instances, clock *fakeClock) *Provider {
	cfg := Config{
		Plan:           testPlan,
		Start:          testStartKeep(ev, keep),
		EmbeddingModel: func() string { return "embed" },
		LoadTimeout:    time.Second,
	}
	if clock != nil {
		cfg.IdleTimeout = func(string) time.Duration { return 15 * time.Minute }
		cfg.AfterFunc = clock.AfterFunc
	}
	return New(cfg)
}

func TestServerThatExitsByItselfLeavesTheSlot(t *testing.T) {
	for _, tc := range []struct {
		kind provider.Kind
		id   string
	}{{provider.KindChat, "a"}, {provider.KindEmbedding, "embed"}} {
		t.Run(tc.id, func(t *testing.T) {
			ev, keep := &eventLog{}, &instances{}
			p := newKeepProvider(ev, keep, nil)
			_, release, err := p.Acquire(context.Background(), tc.kind, tc.id)
			if err != nil {
				t.Fatal(err)
			}
			release()

			keep.get(tc.id).exit()
			waitStates(t, p, func(st []provider.ModelState) bool {
				return len(st) == 1 && st[0].ID == tc.id && st[0].State == provider.StateError && st[0].Error == crashedMessage
			})
			if got := ev.get(); !equal(got, []string{"start " + tc.id}) {
				t.Fatalf("events = %v, want no stop for a server that exited by itself", got)
			}

			_, release, err = p.Acquire(context.Background(), tc.kind, tc.id)
			if err != nil {
				t.Fatalf("reload: %v", err)
			}
			release()
			if got := ev.get(); !equal(got, []string{"start " + tc.id, "start " + tc.id}) {
				t.Fatalf("events = %v", got)
			}
			if st := p.States(); !onlyReady(tc.id)(st) {
				t.Fatalf("states = %+v, want %s ready with no error", st, tc.id)
			}
		})
	}
}

func TestIntendedStopIsNotACrash(t *testing.T) {
	cases := map[string]struct {
		stop   func(t *testing.T, p *Provider, clock *fakeClock)
		events []string
		want   func([]provider.ModelState) bool
	}{
		"unload": {
			stop:   func(_ *testing.T, p *Provider, _ *fakeClock) { p.Unload("a") },
			events: []string{"start a", "stop a"},
			want:   func(st []provider.ModelState) bool { return len(st) == 0 },
		},
		"swap": {
			stop: func(t *testing.T, p *Provider, _ *fakeClock) {
				_, release, err := p.Acquire(context.Background(), provider.KindChat, "b")
				if err != nil {
					t.Fatal(err)
				}
				release()
			},
			events: []string{"start a", "stop a", "start b"},
			want:   onlyReady("b"),
		},
		"idle unload": {
			stop:   func(_ *testing.T, _ *Provider, clock *fakeClock) { clock.Advance(15 * time.Minute) },
			events: []string{"start a", "stop a"},
			want:   func(st []provider.ModelState) bool { return len(st) == 0 },
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ev, keep, clock := &eventLog{}, &instances{}, &fakeClock{}
			p := newKeepProvider(ev, keep, clock)
			_, release, err := p.Acquire(context.Background(), provider.KindChat, "a")
			if err != nil {
				t.Fatal(err)
			}
			release()

			tc.stop(t, p, clock)
			waitFor(t, ev, tc.events...)
			<-keep.get("a").Wait() // the stop made the server exit
			waitStates(t, p, tc.want)
			holds(t, "states with no error for a", func() bool { return tc.want(p.States()) })
		})
	}
}

func TestStoppedServerWithoutExitSignalReloads(t *testing.T) {
	ev, keep := &eventLog{}, &instances{}
	p := New(Config{
		Plan: testPlan,
		Start: func(_ context.Context, spec engine.Spec) (engine.Instance, error) {
			ev.add("start " + spec.Model)
			inst := &fakeInstance{id: spec.Model, events: ev} // exited nil: no watcher
			keep.put(inst)
			return inst, nil
		},
		EmbeddingModel: func() string { return "embed" },
		LoadTimeout:    time.Second,
	})
	_, release, err := p.Acquire(context.Background(), provider.KindChat, "a")
	if err != nil {
		t.Fatal(err)
	}
	release()

	keep.get("a").stopped.Store(true)
	_, release, err = p.Acquire(context.Background(), provider.KindChat, "a")
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	release()
	if got := ev.get(); !equal(got, []string{"start a", "stop a", "start a"}) {
		t.Fatalf("events = %v", got)
	}
}

func TestRequestOnCrashedServerArmsNoIdleTimer(t *testing.T) {
	ev, keep, clock := &eventLog{}, &instances{}, &fakeClock{}
	p := newKeepProvider(ev, keep, clock)
	_, release, err := p.Acquire(context.Background(), provider.KindChat, "a")
	if err != nil {
		t.Fatal(err)
	}

	keep.get("a").exit()
	waitStates(t, p, func(st []provider.ModelState) bool {
		return len(st) == 1 && st[0].State == provider.StateError
	})
	release()
	clock.Advance(16 * time.Minute)
	holds(t, "no stop after the idle timeout", func() bool { return equal(ev.get(), []string{"start a"}) })
}

// keyProvider is a provider whose settings key is key, counting its plans; failFrom > 0 makes that plan and every
// later one fail with provider.ErrUnknownModel.
type keyProvider struct {
	*Provider
	ev    *eventLog
	key   atomic.Value
	plans atomic.Int32
}

func newKeyProvider(failFrom int32) *keyProvider {
	k := &keyProvider{ev: &eventLog{}}
	k.key.Store("one")
	k.Provider = New(Config{
		Plan: func(id string, embedding bool) (engine.Spec, error) {
			if n := k.plans.Add(1); failFrom > 0 && n >= failFrom {
				return engine.Spec{}, provider.ErrUnknownModel
			}
			return testPlan(id, embedding)
		},
		Start:          testStart(k.ev, nil),
		EmbeddingModel: func() string { return "embed" },
		LoadTimeout:    time.Second,
		Key:            func(string, bool) string { return k.key.Load().(string) },
	})
	return k
}

// use acquires id of kind and releases it at once.
func (k *keyProvider) use(t *testing.T, kind provider.Kind, id string) {
	t.Helper()
	_, release, err := k.Acquire(context.Background(), kind, id)
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestSameKeyLoadsOnce(t *testing.T) {
	k := newKeyProvider(0)
	k.use(t, provider.KindChat, "a")
	k.use(t, provider.KindChat, "a")
	if got := k.ev.get(); !equal(got, []string{"start a"}) {
		t.Fatalf("events = %v", got)
	}
}

func TestChangedKeyReloads(t *testing.T) {
	for _, tc := range []struct {
		kind provider.Kind
		id   string
	}{{provider.KindChat, "a"}, {provider.KindEmbedding, "embed"}} {
		t.Run(tc.id, func(t *testing.T) {
			k := newKeyProvider(0)
			k.use(t, tc.kind, tc.id)
			k.key.Store("two")
			k.use(t, tc.kind, tc.id)
			if got := k.ev.get(); !equal(got, []string{"start " + tc.id, "stop " + tc.id, "start " + tc.id}) {
				t.Fatalf("events = %v", got)
			}
			if n := k.plans.Load(); n != 2 {
				t.Fatalf("Plan called %d times, want 2", n)
			}
		})
	}
}

func TestChangedKeyWaitsForRequestsOnTheOldServer(t *testing.T) {
	k := newKeyProvider(0)
	_, releaseA, err := k.Acquire(context.Background(), provider.KindChat, "a")
	if err != nil {
		t.Fatal(err)
	}

	k.key.Store("two")
	reloaded := make(chan error, 1)
	go func() {
		_, release, err := k.Acquire(context.Background(), provider.KindChat, "a")
		if err == nil {
			release()
		}
		reloaded <- err
	}()

	select {
	case <-reloaded:
		t.Fatal("reload finished while the old server was still serving")
	case <-time.After(100 * time.Millisecond):
	}
	if got := k.ev.get(); !equal(got, []string{"start a"}) {
		t.Fatalf("events before release = %v", got)
	}

	releaseA()
	if err := <-reloaded; err != nil {
		t.Fatal(err)
	}
	if got := k.ev.get(); !equal(got, []string{"start a", "stop a", "start a"}) {
		t.Fatalf("events = %v", got)
	}
}

func TestChangedKeyWhosePlanFailsKeepsTheServer(t *testing.T) {
	k := newKeyProvider(2)
	k.use(t, provider.KindChat, "a")
	k.key.Store("two")
	if _, _, err := k.Acquire(context.Background(), provider.KindChat, "a"); !errors.Is(err, provider.ErrUnknownModel) {
		t.Fatalf("err = %v, want provider.ErrUnknownModel", err)
	}
	if got := k.ev.get(); !equal(got, []string{"start a"}) {
		t.Fatalf("events = %v", got)
	}
	if st := k.States(); !onlyReady("a")(st) {
		t.Fatalf("states = %+v, want a ready", st)
	}
}

func TestLoadedSpec(t *testing.T) {
	loaded := func(t *testing.T, p *Provider, id string, want bool) {
		t.Helper()
		spec, ok := p.LoadedSpec(id)
		if ok != want || (ok && spec.Model != id) {
			t.Fatalf("LoadedSpec(%q) = %+v, %v; want %v", id, spec, ok, want)
		}
	}
	t.Run("the chat model with its settings", func(t *testing.T) {
		k := newKeyProvider(0)
		loaded(t, k.Provider, "a", false)
		k.use(t, provider.KindChat, "a")
		loaded(t, k.Provider, "a", true)
		loaded(t, k.Provider, "b", false)
		k.key.Store("two")
		loaded(t, k.Provider, "a", false)
	})
	t.Run("the embedding slot never counts", func(t *testing.T) {
		k := newKeyProvider(0)
		k.use(t, provider.KindEmbedding, "embed")
		loaded(t, k.Provider, "embed", false)
	})
	t.Run("while it loads", func(t *testing.T) {
		started, gate := make(chan struct{}), make(chan struct{})
		p := newTestProvider(&eventLog{}, func(string) func() error {
			return func() error { close(started); <-gate; return nil }
		})
		done := acquireAsync(p, "a")
		<-started
		loaded(t, p, "a", true)
		close(gate)
		<-done
		loaded(t, p, "a", true)
	})
	t.Run("not after its server exited", func(t *testing.T) {
		keep := &instances{}
		p := New(Config{Plan: testPlan, Start: testStartKeep(&eventLog{}, keep), LoadTimeout: time.Second})
		_, release, err := p.Acquire(context.Background(), provider.KindChat, "a")
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		loaded(t, p, "a", true)
		keep.get("a").exit()
		loaded(t, p, "a", false)
	})
}

// blockingPlan is testPlan, except that a plan for id signals on entered and then waits until gate is closed.
type blockingPlan struct {
	id      string
	entered chan struct{}
	gate    chan struct{}
}

func newBlockingPlan(id string) *blockingPlan {
	return &blockingPlan{id: id, entered: make(chan struct{}, 8), gate: make(chan struct{})}
}

func (b *blockingPlan) plan(id string, embedding bool) (engine.Spec, error) {
	if id == b.id {
		b.entered <- struct{}{}
		<-b.gate
	}
	return testPlan(id, embedding)
}

func (b *blockingPlan) provider(events *eventLog) *Provider {
	return New(Config{
		Plan:           b.plan,
		Start:          testStart(events, nil),
		EmbeddingModel: func() string { return "embed" },
		LoadTimeout:    time.Second,
	})
}

// waitEntered waits until n plans for b.id have started.
func (b *blockingPlan) waitEntered(t *testing.T, n int) {
	t.Helper()
	for i := range n {
		select {
		case <-b.entered:
		case <-time.After(5 * time.Second):
			t.Fatalf("%d of %d plans for %s started", i, n, b.id)
		}
	}
}

// within fails the test when f doesn't return within 5 s: it would be waiting on the slot lock.
func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not return while a plan was running", what)
	}
}

// acquireAsync acquires model in the background, releases it at once, and sends the URL (or the error) on the result.
func acquireAsync(r *Provider, model string) chan string {
	out := make(chan string, 1)
	go func() {
		url, release, err := r.Acquire(context.Background(), provider.KindChat, model)
		if err != nil {
			out <- err.Error()
			return
		}
		release()
		out <- url
	}()
	return out
}

func TestPlanRunsWithoutTheSlotLock(t *testing.T) {
	ev := &eventLog{}
	b := newBlockingPlan("b")
	r := b.provider(ev)
	_, releaseA, err := r.Acquire(context.Background(), provider.KindChat, "a")
	if err != nil {
		t.Fatal(err)
	}
	releaseA()

	gotB := acquireAsync(r, "b")
	b.waitEntered(t, 1)
	within(t, "a request for the loaded model", func() {
		url, release, err := r.Acquire(context.Background(), provider.KindChat, "a")
		if err != nil || url != "http://a" {
			t.Errorf("Acquire(a) = %q, %v", url, err)
			return
		}
		release()
	})
	within(t, "Unload", func() {
		if !r.Unload("a") {
			t.Error("Unload(a) = false, want true")
		}
	})

	close(b.gate)
	if url := <-gotB; url != "http://b" {
		t.Fatalf("Acquire(b) = %q", url)
	}
	if got := ev.get(); !equal(got, []string{"start a", "stop a", "start b"}) {
		t.Fatalf("events = %v", got)
	}
}

func TestTwoPlansForOneModelLoadItOnce(t *testing.T) {
	ev := &eventLog{}
	b := newBlockingPlan("b")
	r := b.provider(ev)
	first, second := acquireAsync(r, "b"), acquireAsync(r, "b")
	b.waitEntered(t, 2)
	close(b.gate)
	for _, got := range []chan string{first, second} {
		if url := <-got; url != "http://b" {
			t.Fatalf("Acquire(b) = %q", url)
		}
	}
	if got := ev.get(); !equal(got, []string{"start b"}) {
		t.Fatalf("events = %v, want b started once", got)
	}
}

func TestALatePlanReplacesTheModelLoadedMeanwhile(t *testing.T) {
	ev := &eventLog{}
	b := newBlockingPlan("b")
	r := b.provider(ev)
	gotB := acquireAsync(r, "b")
	b.waitEntered(t, 1)
	within(t, "a request for another model", func() {
		if url := <-acquireAsync(r, "c"); url != "http://c" {
			t.Errorf("Acquire(c) = %q", url)
		}
	})

	close(b.gate)
	if url := <-gotB; url != "http://b" {
		t.Fatalf("Acquire(b) = %q", url)
	}
	if got := ev.get(); !equal(got, []string{"start c", "stop c", "start b"}) {
		t.Fatalf("events = %v", got)
	}
}
