// Package llamacpp is the provider that runs GGUF models with llama-server. It keeps at most
// one chat model and one embedding model loaded: asking for another chat model
// stops the current one first, and requests for a model that is still loading
// wait instead of failing. A model nobody has used for a while is unloaded. The
// shape follows llama-swap's proxy manager, cut down to two slots.
package llamacpp

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/countingticks/openvatra/core/internal/engine"
	"github.com/countingticks/openvatra/core/internal/provider"
	"github.com/countingticks/openvatra/core/internal/seam"
)

// DefaultLoadTimeout is how long a request waits for a model to become ready.
const DefaultLoadTimeout = 3 * time.Minute

const stopGrace = 5 * time.Second

// crashedMessage is the model's error after its server exited without being asked to.
const crashedMessage = "The model stopped unexpectedly."

// Config wires the provider to the outside world.
type Config struct {
	// Plan turns a model id into what to start, or returns provider.ErrUnknownModel. Called without the slot lock,
	// before anything is stopped; two requests for the same model may both call it, and a request may find the model
	// loaded by another meanwhile and drop its spec. embedding: the request is for the embedding slot.
	Plan func(id string, embedding bool) (engine.Spec, error)
	// Start starts the planned server and returns once it is healthy. ctx carries the load timeout.
	Start func(ctx context.Context, spec engine.Spec) (engine.Instance, error)
	// EmbeddingModel returns the id of the chosen embedding model, "" if none.
	// A function because the user can change the choice while core runs. Called on every embedding request, before
	// the slot lock, so it must not do I/O.
	EmbeddingModel func() string
	// LoadTimeout bounds one model load; zero means DefaultLoadTimeout.
	LoadTimeout time.Duration
	// IdleTimeout returns how long model id may sit unused before it is unloaded;
	// zero, or a nil function, means never. A function because the user can change
	// it while core runs, and per model because each model can have its own. Called under the slot lock, so it must
	// not do I/O.
	IdleTimeout func(id string) time.Duration
	// AfterFunc runs f after d and returns a function that cancels it. Tests swap
	// in a fake clock; nil means the real one.
	AfterFunc func(d time.Duration, f func()) (stop func() bool)
	// List is what Plan can start (the models folder), for Models. nil = no models.
	List func() ([]provider.Model, error)
	// Client talks to llama-server; nil = a client with no overall timeout (an answer can take minutes).
	Client *http.Client
	// Record keeps what a load or an answer measured; nil = nothing is recorded. Called on the load's or the
	// answer's goroutine, never under a slot lock.
	Record func(Measurement)
	// ThinkingBudget is the most tokens model may think for; a nil answer = no limit, a nil function = never a limit.
	// Called once per Complete, outside the slot lock.
	ThinkingBudget func(model string) *int
	// Image reads an image part's bytes by its Ref; nil = a request with an image part fails before it is sent.
	// provider.ErrImageGone sends the image as a line saying it is no longer available.
	Image func(ctx context.Context, ref string) (mime string, data []byte, err error)
	// Key is what the user set for model id that its server starts with (its options, the models folder, the
	// resolved engine path). A change reloads the model on its next request. Read before the slot lock, so it may do
	// cheap I/O. nil means a loaded model never reloads for its settings.
	Key func(id string, embedding bool) string
	// CacheDir is the folder for saved prompt caches; "" = none are kept.
	CacheDir string
	// CacheLimit is their size limit in bytes, 0 = off; nil = 0. Read on every save and restore, so a change counts at
	// once, except that a load started while it was 0 keeps none.
	CacheLimit func() int64
	// DiskFree is the free space of dir's disk; nil = not checked.
	DiskFree func(dir string) (uint64, error)
	// EngineName is the build a load starts with; nil = "". Another build doesn't read this one's saved prompts.
	EngineName func() string
	// Logger gets the prompt cache's lines, never prompt text; nil = discard.
	Logger *slog.Logger
}

// Measurement is what one chat load or answer measured, for the spec the plan gave.
type Measurement struct {
	Spec            engine.Spec
	Memory          engine.Resources // a load: the instance's Measured(); zero for an answer
	TokensPerSecond float64          // an answer: the median of the load's last five; 0 for a load
	// PlainTokensPerSecond: an answer, the median of the load's last five answers with no drafts; 0 = none yet.
	PlainTokensPerSecond float64
	// SampleTokensPerSecond is an answer's own speed; 0 = a load, or an answer too short to count (minSampleTokens).
	SampleTokensPerSecond float64
	Drafted               bool // that answer had drafts
}

// minSampleTokens is the shortest answer whose own speed counts as a sample: a short one is mostly start-up.
const minSampleTokens = 64

// speedsKept is how many answers' speeds the median is taken over.
const speedsKept = 5

// loaded is one model's life in a slot: loading, then ready (or failed).
type loaded struct {
	id    string
	key   string // Config.Key when it was planned
	spec  engine.Spec
	inst  engine.Instance // set before ready is closed, nil when the load failed
	ready chan struct{}   // closed when loading has finished, either way
	err   error           // set before ready is closed
	// measured is what the server measured while it loaded, nil if nothing; set before ready is closed, so whoever
	// has seen ready closed reads it without a lock.
	measured *engine.Resources
	users    sync.WaitGroup
	cache    *slotCache // nil = no prompt cache on disk for this load

	speedMu sync.Mutex // its own, not the slot's: answers finish while the slot is busy
	speeds  []float64  // the last answers' speeds on this load, oldest first
	plain   []float64  // the same for answers with no drafts: the model's own speed, without speculation

	// Guarded by the slot's mutex.
	active    int         // requests currently holding this model
	idleGen   int         // bumped whenever the idle timer is armed or cancelled
	stopTimer func() bool // cancels the armed idle timer, nil if none
}

type slot struct {
	mu       sync.Mutex
	cur      *loaded
	stopping chan struct{} // closed when the last retired server has exited; nil if none
}

// The compiler checks the seams a llama.cpp provider fills.
var (
	_ provider.Provider = (*Provider)(nil)
	_ provider.Resident = (*Provider)(nil)
	_ provider.Upstream = (*Provider)(nil)
)

// Provider owns the two slots; it fills every provider capability: Provider, Chat, Embedder, Counter, Resident and
// Upstream.
type Provider struct {
	cfg   Config
	slots [2]slot // indexed by provider.Kind

	disk     *diskCache         // nil without Config.CacheDir
	slotCtx  context.Context    // bounds every save and restore; ends closeSaveTime after Close was called
	endSlots context.CancelFunc // ends slotCtx
	closing  atomic.Bool        // Close was called

	mu      sync.Mutex // guards lastErr and subs
	lastErr map[string]string
	subs    map[chan struct{}]struct{}
}

func New(cfg Config) *Provider {
	if cfg.LoadTimeout == 0 {
		cfg.LoadTimeout = DefaultLoadTimeout
	}
	if cfg.Client == nil {
		cfg.Client = &http.Client{}
	}
	if cfg.AfterFunc == nil {
		cfg.AfterFunc = func(d time.Duration, f func()) func() bool { return time.AfterFunc(d, f).Stop }
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	r := &Provider{cfg: cfg, lastErr: map[string]string{}, subs: map[chan struct{}]struct{}{}}
	r.slotCtx, r.endSlots = context.WithCancel(context.Background())
	if cfg.CacheDir != "" {
		r.disk = newDiskCache(cfg.CacheDir, r.cacheLimit, cfg.DiskFree, time.Now, cfg.Logger)
	}
	return r
}

// Describe says what this provider is.
func (r *Provider) Describe() seam.Descriptor {
	return seam.Descriptor{ID: ID, Title: "llama.cpp", Description: "Runs GGUF models on this PC with llama-server."}
}

// Models lists what Plan can start, as List reports it, each chat model with the context size it loads with.
func (r *Provider) Models(context.Context) ([]provider.Model, error) {
	if r.cfg.List == nil {
		return []provider.Model{}, nil
	}
	return r.cfg.List()
}

// Model looks model id up in List, with the context size it loads with; it starts nothing; Complete loads the
// model.
func (r *Provider) Model(ctx context.Context, id string) (provider.Model, error) {
	models, err := r.Models(ctx)
	if err != nil {
		return provider.Model{}, err
	}
	for _, m := range models {
		if m.ID == id {
			return m, nil
		}
	}
	return provider.Model{}, provider.ErrUnknownModel
}

// Acquire returns the base URL of a ready server for the request and a release
// function the caller must call when the response is fully sent. For provider.KindEmbedding
// the model argument is ignored: the chosen embedding model always serves. While prompt caches are kept on disk, a chat
// caller has the server to itself until release, because its prompt replaces the chat the slot holds.
func (r *Provider) Acquire(ctx context.Context, kind provider.Kind, model string) (baseURL string, release func(), err error) {
	l, done, err := r.acquire(ctx, kind, model)
	if err != nil {
		return "", nil, err
	}
	if err := r.beginCall(ctx, l, "", false, false); err != nil {
		done()
		return "", nil, err
	}
	var once sync.Once
	return l.inst.BaseURL(), func() {
		once.Do(func() {
			l.endProxyCall()
			done()
		})
	}, nil
}

// acquire is Acquire returning the loaded model itself.
func (r *Provider) acquire(ctx context.Context, kind provider.Kind, model string) (*loaded, func(), error) {
	if kind == provider.KindEmbedding {
		if model = r.cfg.EmbeddingModel(); model == "" {
			return nil, nil, provider.ErrNoEmbeddingModel
		}
	}
	s := &r.slots[kind]
	key := ""
	if r.cfg.Key != nil {
		key = r.cfg.Key(model, kind == provider.KindEmbedding)
	}

	// Changed settings swap like another model. A server that exited by itself counts as absent even before its
	// watcher empties the slot.
	current := func() bool { return s.serves(model, key) }
	s.mu.Lock()
	if !current() {
		// Plan without the lock (it reads the disk and the database), and before anything is stopped, so an unknown
		// id fails without unloading what is running.
		s.mu.Unlock()
		spec, err := r.cfg.Plan(model, kind == provider.KindEmbedding)
		if err != nil {
			return nil, nil, err
		}
		r.setSlotDir(&spec)
		s.mu.Lock()
		// Another request may have loaded this model meanwhile: use it and drop the spec.
		if !current() {
			next := &loaded{id: model, key: key, spec: spec, ready: make(chan struct{}), cache: newSlotCache(spec)}
			old := s.cur
			if old != nil {
				cancelIdle(old)
			}
			s.cur = next
			go r.load(s, old, next, s.stopping)
		}
	}
	l := s.cur
	// Add happens under the lock while l is current: a swap only calls Wait after
	// replacing s.cur under this same lock, so Add never races with Wait.
	l.users.Add(1)
	l.active++
	cancelIdle(l)
	s.mu.Unlock()
	r.notify()

	select {
	case <-l.ready:
	case <-ctx.Done():
		r.finish(s, l)
		return nil, nil, ctx.Err()
	}
	if l.err != nil {
		r.finish(s, l)
		return nil, nil, l.err
	}
	var once sync.Once
	return l, func() { once.Do(func() { r.finish(s, l) }) }, nil
}

// LoadedSpec is what the chat slot's server for id was started with, while it loads too; false when id isn't there,
// its server has exited, or its settings changed since: the next request then reloads it. It takes the slot's lock, so
// call it without one.
func (r *Provider) LoadedSpec(id string) (engine.Spec, bool) {
	key := ""
	if r.cfg.Key != nil {
		key = r.cfg.Key(id, false)
	}
	s := &r.slots[provider.KindChat]
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.serves(id, key) {
		return engine.Spec{}, false
	}
	return s.cur.spec, true
}

// serves reports whether the slot holds id, planned with key, and its server has not exited. The caller holds s.mu.
func (s *slot) serves(id, key string) bool {
	l := s.cur
	return l != nil && l.id == id && l.key == key && !exited(l)
}

// exited reports whether l loaded and its server has since stopped. The caller holds the slot's mutex.
func exited(l *loaded) bool {
	select {
	case <-l.ready:
	default:
		return false
	}
	return l.err == nil && l.inst.State() == engine.StateStopped
}

// watchExit empties the slot when l's server exits while l is still current, and records the crash. Every intended
// stop replaces s.cur before stopping the server, so it never counts as a crash. A crashed l is not stopped: its
// process is gone, and requests still holding it fail on their own call.
func (r *Provider) watchExit(s *slot, l *loaded) {
	<-l.inst.Wait()
	s.mu.Lock()
	crashed := s.cur == l
	if crashed {
		s.cur = nil
		cancelIdle(l)
	}
	s.mu.Unlock()
	if !crashed {
		return
	}
	r.mu.Lock()
	r.lastErr[l.id] = crashedMessage
	r.mu.Unlock()
	r.notify()
}

// finish ends one request's hold on l; when it was the last, the idle clock starts.
func (r *Provider) finish(s *slot, l *loaded) {
	s.mu.Lock()
	l.active--
	l.users.Done()
	r.armIdle(s, l)
	s.mu.Unlock()
	r.notify()
}

func cancelIdle(l *loaded) {
	l.idleGen++
	if l.stopTimer != nil {
		l.stopTimer()
		l.stopTimer = nil
	}
}

// armIdle starts the idle timer if l is loaded, unused and still current. The
// caller holds s.mu. The generation check makes a timer that already fired but
// lost the race against a new request harmless.
func (r *Provider) armIdle(s *slot, l *loaded) {
	if r.cfg.IdleTimeout == nil || l.active > 0 || s.cur != l {
		return
	}
	select {
	case <-l.ready:
	default:
		return // still loading; load() arms the timer when it is done
	}
	if l.err != nil {
		return
	}
	d := r.cfg.IdleTimeout(l.id)
	if d <= 0 {
		return
	}
	cancelIdle(l)
	gen := l.idleGen
	l.stopTimer = r.cfg.AfterFunc(d, func() {
		s.mu.Lock()
		if s.cur == l && l.idleGen == gen && l.active == 0 {
			r.retire(s)
		}
		s.mu.Unlock()
		r.notify()
	})
}

// retire empties the slot and stops its server in the background. The caller
// holds s.mu. The model counts as stopped at once; a load that follows waits on
// s.stopping, so two servers never hold the GPU together.
func (r *Provider) retire(s *slot) {
	l := s.cur
	s.cur = nil
	cancelIdle(l)
	prev := s.stopping
	done := make(chan struct{})
	s.stopping = done
	go func() {
		defer close(done)
		if prev != nil {
			<-prev
		}
		<-l.ready // a half-started server must finish (or fail) before we stop it
		l.users.Wait()
		r.stop(l)
	}()
}

// load replaces old (if any) with next. It runs on its own goroutine with its own
// timeout so that one impatient client cancelling cannot abort a load others wait for.
func (r *Provider) load(s *slot, old, next *loaded, after <-chan struct{}) {
	if after != nil {
		<-after
	}
	if old != nil {
		<-old.ready
		old.users.Wait()
		r.stop(old)
	}

	ctx, cancel := context.WithTimeout(context.Background(), r.cfg.LoadTimeout)
	inst, err := r.cfg.Start(ctx, next.spec)
	cancel()
	if err != nil {
		next.err = &provider.LoadError{Model: next.id, Err: err}
		r.mu.Lock()
		r.lastErr[next.id] = err.Error()
		r.mu.Unlock()
		// Forget the failure so the next request tries again.
		s.mu.Lock()
		if s.cur == next {
			s.cur = nil
		}
		s.mu.Unlock()
		close(next.ready)
		r.notify()
		return
	}

	next.inst = inst
	res, measured := inst.Measured()
	if measured {
		next.measured = &res
	}
	r.mu.Lock()
	delete(r.lastErr, next.id)
	r.mu.Unlock()
	close(next.ready)
	if inst.Wait() != nil { // nil: the instance cannot report its exit
		go r.watchExit(s, next)
	}
	// Every waiter may have given up while we loaded; then nobody will release.
	// A request that already finished after ready closed armed the timer; arming
	// again here would restart its countdown late.
	s.mu.Lock()
	if next.stopTimer == nil {
		r.armIdle(s, next)
	}
	s.mu.Unlock()
	r.notify()
	if measured && r.cfg.Record != nil && !next.spec.Embedding {
		r.cfg.Record(Measurement{Spec: next.spec, Memory: res})
	}
}

// recordSpeed adds one answer's speed (and, when drafted == 0, its plain speed) and records both medians. An answer of
// at least minSampleTokens tokens is also recorded as a sample of its own.
func (r *Provider) recordSpeed(l *loaded, tokensPerSecond float64, drafted, tokens int) {
	if r.cfg.Record == nil || l.spec.Embedding {
		return
	}
	l.speedMu.Lock()
	l.speeds = keepLast(l.speeds, tokensPerSecond)
	if drafted == 0 {
		l.plain = keepLast(l.plain, tokensPerSecond)
	}
	overall, plain := median(l.speeds), median(l.plain)
	l.speedMu.Unlock()
	m := Measurement{Spec: l.spec, TokensPerSecond: overall, PlainTokensPerSecond: plain}
	if tokens >= minSampleTokens {
		m.SampleTokensPerSecond, m.Drafted = tokensPerSecond, drafted > 0
	}
	r.cfg.Record(m)
}

// SpeculationSlower reports whether answers with drafts were slower than answers without: both lists hold at least
// speedsKept speeds, the median with drafts is below 0.90 of the one without, and no answer with drafts reached 1.5
// times it (one clear win means drafts pay for this model, decision 62).
func SpeculationSlower(drafted, plain []float64) bool {
	if len(drafted) < speedsKept || len(plain) < speedsKept {
		return false
	}
	base := median(plain)
	if median(drafted) >= 0.90*base {
		return false
	}
	for _, v := range drafted {
		if v >= 1.5*base {
			return false
		}
	}
	return true
}

// keepLast appends v to list, keeping the last speedsKept.
func keepLast(list []float64, v float64) []float64 {
	list = append(list, v)
	if len(list) > speedsKept {
		list = list[1:]
	}
	return list
}

// median of list; 0 when it is empty.
func median(list []float64) float64 {
	if len(list) == 0 {
		return 0
	}
	sorted := slices.Clone(list)
	slices.Sort(sorted)
	m := sorted[len(sorted)/2]
	if len(sorted)%2 == 0 {
		m = (sorted[len(sorted)/2-1] + m) / 2
	}
	return m
}

// Close stops every loaded server; call it when core shuts down. A prompt that can still be saved in closeSaveTime is.
func (r *Provider) Close() {
	r.closing.Store(true)
	time.AfterFunc(closeSaveTime, r.endSlots)
	for i := range r.slots {
		s := &r.slots[i]
		s.mu.Lock()
		if s.cur != nil {
			r.retire(s)
		}
		stopping := s.stopping
		s.mu.Unlock()
		if stopping != nil {
			<-stopping
		}
	}
}
