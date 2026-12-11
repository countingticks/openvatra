package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/countingticks/openvatra/core/internal/attachments"
	"github.com/countingticks/openvatra/core/internal/budget"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/profile"
	"github.com/countingticks/openvatra/core/internal/provider"
	"github.com/countingticks/openvatra/core/internal/sched"
	"github.com/countingticks/openvatra/core/internal/store"
)

// Views is what the engine reads from the store's views; *store.Store implements it.
type Views interface {
	Chat(ctx context.Context, id string) (store.ChatRow, int64, error)
	Transcript(ctx context.Context, chatID string) ([]store.MessageRow, []store.RunRow, int64, error)
	Run(ctx context.Context, id string) (store.RunRow, int64, error)
	OpenRuns(ctx context.Context) ([]store.RunRow, error)
	Request(ctx context.Context, requestID string) (store.RequestRef, bool, error)
}

// Writer is the store writes the engine makes beyond Log.Append; *store.Store implements it.
type Writer interface {
	AppendStreams(ctx context.Context, build func(first int64) ([]store.Batch, error)) ([]event.Event, error)
	DeleteChat(ctx context.Context, chatID string) error
}

// Config is what an Engine needs.
type Config struct {
	Log          event.Log
	Views        Views
	Writer       Writer
	Chat         provider.Chat
	Model        func(ctx context.Context, id string) (provider.Model, error) // context size; ErrUnknownModel
	Sched        sched.Scheduler
	Profiles     *profile.Registry
	Counter      provider.Counter // nil = estimate the fixed part
	Instructions func() string    // the user's global instructions; nil = none
	Now          func() time.Time // nil = time.Now
	Logger       *slog.Logger     // nil = discard
	Files        Files            // nil = no attachments: a send with any is ErrBadInput
	Search       Searcher         // nil = searching is off: a chat with the option answers as if it were off
	// DeltaTimer arms the delayed flush of a run's waiting answer text; tests pass a manual one.
	// nil = time.AfterFunc(d, f).Stop.
	DeltaTimer func(d time.Duration, f func()) (stop func() bool)
}

// Files is the attachments a send takes for its chat and a prompt reads.
type Files interface {
	// Check returns ids' metadata in order when each is pending or already the chat's; attachments.ErrNotFound otherwise.
	Check(ctx context.Context, chatID string, ids []string) ([]event.Attachment, error)
	// Claim moves the ids' files under the chat; called after the input is appended.
	Claim(ctx context.Context, chatID string, ids []string) error
	Text(ctx context.Context, id string) (string, error)
}

// missingFile is what the model reads for an attachment whose file is gone; the run goes on.
const missingFile = "(this file is no longer available)"

// Spec is one send from the user.
type Spec struct {
	ChatID string // "" = a new chat
	// Model is required for a new chat. For an existing chat it is the model to switch to: appended as chat.model when
	// it differs from the chat's model; "" = keep the chat's.
	Model string
	// Fallback is, for an existing chat with Model "", the model to switch to when the chat has no active run. chats
	// sets it only when the chat's own model is not installed. Ignored for a new chat.
	Fallback string
	Profile  string // "" = "chat"
	Text     string
	// Quotes are what the user quoted, each with an optional reply, sent above Text; nil = none. Text may be blank
	// only when a quote has a reply.
	Quotes []event.Quote
	// Attachments are attachment ids, at most 10, each once; the text may be blank when there are any.
	Attachments []string
	RequestID   string
	// Replace true: retract the chat's last turn and send its inputs again; Text, when set, replaces the last of them.
	Replace bool
	// ReplaceFrom (a run id): retract that run and every later one, then send Text as a new run. Needs Text (or attachments) and
	// ChatID; not with Replace.
	ReplaceFrom string
	// Options are a new chat's answer options; nil or the defaults append nothing.
	Options *event.ChatOptions
}

// Ref names the run a send went to; Seq is the log position a client reads the run from.
type Ref struct {
	RunID, ChatID string
	Seq           int64
}

var (
	ErrBadInput         = errors.New("bad input")
	ErrRunNotFound      = errors.New("run not found")
	ErrNotInterrupted   = errors.New("run is not interrupted")
	ErrChatBusy         = errors.New("chat has an active run")
	ErrNothingToCompact = errors.New("nothing to compact")
	ErrCompactPending   = errors.New("compact already pending")
	ErrBadFocus         = errors.New("bad focus")
	ErrNoVision         = errors.New("model can't see images")
)

const (
	maxInputRunes      = 200_000
	maxQuoteRunes      = 4_000
	maxReplyRunes      = 4_000
	maxFocusRunes      = 1_000
	maxAttachments     = 10
	defaultContextSize = 16_384
	readPage           = 1000
	defaultProfile     = "chat"
	waitWhy            = "another chat is answering"
)

// Engine is the only thing that advances runs: one worker goroutine per run that has something to do.
type Engine struct {
	c   Config
	log *slog.Logger
	now func() time.Time

	// mu is held while Start, Stop, Resume, Recover and a worker's finish read views and append, so a chat never
	// gets two runs and no input is appended to a run that is finishing. It is taken before the store's append
	// lock, never inside a projector or a bus subscriber.
	mu       sync.Mutex
	workers  map[string]*worker
	deleting map[string]bool // chat ids DeleteChat is deleting; they read as not found
	closed   bool

	livesMu sync.Mutex
	lives   map[string]*live // the answer streaming in, per run with a worker

	// ctxMu is held while one chat's context is computed and published, so the last value published read the last
	// append; taken with no other engine lock held.
	ctxMu sync.Mutex
}

type worker struct {
	runID   string
	ctx     context.Context // the step context: cancelled by Stop and Close
	cancel  context.CancelFunc
	stopped bool // guarded by Engine.mu; set by Stop before it cancels ctx
	done    chan struct{}
	live    *live

	// The fixed part's exact size, counted the first time the run asks the model and kept for the rest of it.
	fixedTokens int
	counted     bool

	// The chat's answer options, read the first time the run asks the model and kept for the rest of it, so an
	// option changed mid-run takes effect from the next run.
	optionsRead  bool
	instructions string // the user's global instructions, read with the options
	options      event.ChatOptions
}

// live is a run's answer so far. mu is held while a delta is added and published, and while Partials reads, so a
// client that subscribes and then asks for the partial sees every delta exactly once (dropping n ≤ the partial's).
type live struct {
	mu              sync.Mutex
	stream          string
	n               int // the run's delta counter, from 1; never reset within the run
	text, reasoning strings.Builder
	// reasoningFrom and reasoningTo bound the answer's thinking: the first reasoning delta to the first text delta
	// (or the last reasoning delta when no text follows).
	reasoningFrom, reasoningTo time.Time
	progressAt                 time.Time // when the last prompt.progress was published; zero = none yet

	log   event.Log
	timer func(time.Duration, func()) func() bool
	// pending is the text of one kind received but not yet published; it is also in text or reasoning.
	pending     strings.Builder
	pendingKind provider.PartKind
	stopTimer   func() bool // nil = no flush armed
	closed      bool        // the run's worker is gone: a timer firing now publishes nothing

	// looped is the kind of text ("text" or "reasoning") that ended in a loop during the current call, "" = none.
	// add cut the loop, published the rest as message.partial, called onLoop to end the call and drops its later
	// deltas. textChecked and reasoningChecked are the lengths last checked for a loop.
	looped                        string
	onLoop                        func()
	textChecked, reasoningChecked int
}

// progressEvery and progressMin throttle prompt.progress and skip prompts short enough to need none. deltaEvery is
// how long answer text may wait before it is published, so a fast model sends fewer, larger deltas.
const (
	progressEvery = 200 * time.Millisecond
	progressMin   = 1024
	deltaEvery    = 30 * time.Millisecond
)

// New returns an engine; call Recover once before serving.
func New(c Config) *Engine {
	e := &Engine{c: c, log: c.Logger, now: c.Now, workers: map[string]*worker{}, deleting: map[string]bool{},
		lives: map[string]*live{}}
	if e.log == nil {
		e.log = slog.New(slog.DiscardHandler)
	}
	if e.now == nil {
		e.now = time.Now
	}
	return e
}

// Stop cancels the run's model call and finishes it stopped, keeping any text written so far.
func (e *Engine) Stop(ctx context.Context, runID string) error {
	e.mu.Lock()
	w := e.workers[runID]
	if w == nil {
		defer e.mu.Unlock()
		row, _, err := e.c.Views.Run(ctx, runID)
		if errors.Is(err, store.ErrNotFound) {
			return ErrRunNotFound
		}
		if err != nil {
			return err
		}
		if isFinished(Status(row.State)) {
			return nil
		}
		_, err = e.c.Log.Append(ctx, "run:"+runID, event.RunFinished{ChatID: row.ChatID, State: string(Stopped)})
		if err == nil {
			e.log.Info("run finished", "run", runID, "chat", row.ChatID, "state", Stopped)
		}
		return err
	}
	w.stopped = true
	w.cancel()
	e.mu.Unlock()
	select {
	case <-w.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// DeleteChat stops the chat's active run, waits for its worker, then deletes the chat with its runs. While it does,
// the chat reads as not found. A cancelled ctx while it waits leaves the run stopped and the chat in place.
func (e *Engine) DeleteChat(ctx context.Context, chatID string) error {
	e.mu.Lock()
	chat, err := e.chatLocked(ctx, chatID)
	if err != nil {
		e.mu.Unlock()
		return err
	}
	e.deleting[chatID] = true
	var done chan struct{}
	if w := e.workers[chat.ActiveRun]; chat.ActiveRun != "" && w != nil {
		w.stopped = true
		w.cancel()
		done = w.done
	}
	e.mu.Unlock()
	unmark := func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.deleting, chatID)
	}

	// mu is not held while waiting: the worker's finish takes it.
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
		}
		if err := ctx.Err(); err != nil {
			unmark()
			return err
		}
	}
	// An interrupted run has no worker; it goes with the chat, with no run.finished first.
	err = e.c.Writer.DeleteChat(ctx, chatID)
	unmark()
	if err == nil {
		e.log.Info("chat deleted", "chat", chatID)
	}
	return err
}

// chatLocked is the chat's row, or store.ErrNotFound while DeleteChat is deleting it. The caller holds mu.
func (e *Engine) chatLocked(ctx context.Context, id string) (store.ChatRow, error) {
	if e.deleting[id] {
		return store.ChatRow{}, store.ErrNotFound
	}
	chat, _, err := e.c.Views.Chat(ctx, id)
	return chat, err
}

// Resume restarts an interrupted run, which asks again for its unanswered input.
func (e *Engine) Resume(ctx context.Context, runID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	row, _, err := e.c.Views.Run(ctx, runID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && e.deleting[row.ChatID]) {
		return ErrRunNotFound
	}
	if err != nil {
		return err
	}
	if Status(row.State) != Interrupted {
		return ErrNotInterrupted
	}
	if _, err := e.c.Log.Append(ctx, "run:"+runID, event.RunResumed{ChatID: row.ChatID}); err != nil {
		return err
	}
	e.log.Info("run resumed", "run", runID, "chat", row.ChatID)
	e.startLocked(runID)
	return nil
}

// Recover marks every run left open by the last core as interrupted. No worker starts, so no model loads at login.
func (e *Engine) Recover(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	runs, err := e.c.Views.OpenRuns(ctx)
	if err != nil {
		return err
	}
	for _, r := range runs {
		if r.Origin != "user" || e.workers[r.ID] != nil {
			continue
		}
		if _, err := e.c.Log.Append(ctx, "run:"+r.ID,
			event.RunPaused{ChatID: r.ChatID, Reason: "interrupted"}); err != nil {
			return err
		}
		e.log.Info("run interrupted", "run", r.ID, "chat", r.ChatID)
	}
	return nil
}

// Partials is one message.partial per run whose answer is streaming and whose stream f matches.
func (e *Engine) Partials(f event.Filter) []event.Event {
	e.livesMu.Lock()
	lives := make([]*live, 0, len(e.lives))
	for _, l := range e.lives {
		if f.Match(l.stream) {
			lives = append(lives, l)
		}
	}
	e.livesMu.Unlock()

	out := []event.Event{}
	for _, l := range lives {
		l.mu.Lock()
		// Waiting text goes out first, so the partial's n covers it and a subscriber drops that delta.
		l.flushLocked()
		// An answer just completed has an empty buffer: there is nothing to show until its next delta.
		if l.n > 0 && (l.text.Len() > 0 || l.reasoning.Len() > 0) {
			out = append(out, event.New(l.stream,
				event.MessagePartial{Text: l.text.String(), Reasoning: l.reasoning.String(), N: l.n}, e.now()))
		}
		l.mu.Unlock()
	}
	return out
}

// ContextUse is the size of the chat's next prompt, where its tokens go, and its model's context size.
type ContextUse struct {
	Used, Size int
	Parts      budget.Parts
}

// ContextUse is how many tokens the chat's next prompt is expected to take, and its model's context size.
//
// Every input is counted, queued ones included, and the fixed part is estimated: counting it would load the model.
// A model no longer installed gives size 0.
func (e *Engine) ContextUse(ctx context.Context, chatID string) (ContextUse, error) {
	var size int
	chat, _, err := e.c.Views.Chat(ctx, chatID)
	if err != nil {
		return ContextUse{}, err
	}
	p, ok := e.c.Profiles.Get(chat.Profile)
	if !ok {
		p, _ = e.c.Profiles.Get(defaultProfile)
	}
	window := defaultContextSize
	vision := false // an unknown model sees nothing
	model, err := e.c.Model(ctx, chat.Model)
	var refused *provider.RefusedError
	switch {
	case errors.Is(err, provider.ErrUnknownModel), errors.As(err, &refused):
	case err != nil:
		return ContextUse{}, err
	default:
		if model.Context != 0 {
			window = model.Context
		}
		size = window
		vision = model.Vision
	}
	in, err := e.input(ctx, State{ChatID: chatID, Model: chat.Model}, p.SystemPrompt(e.now()))
	if err != nil {
		return ContextUse{}, err
	}
	in.Vision = vision
	plan := budget.Assemble(in, budget.NewWindow(window))
	return ContextUse{Used: plan.Tokens, Size: size, Parts: plan.Parts}, nil
}

// PublishContext publishes the chat's ContextUse as a retained chat.context. A caller calls it right after an append
// that changes what the chat's next prompt holds, with no engine lock held. A chat deleted meanwhile publishes nothing.
func (e *Engine) PublishContext(ctx context.Context, chatID string) {
	e.ctxMu.Lock()
	defer e.ctxMu.Unlock()
	use, err := e.ContextUse(context.WithoutCancel(ctx), chatID)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			e.log.Warn("chat context", "chat", chatID, "err", err)
		}
		return
	}
	e.c.Log.Publish("chat:"+chatID, event.ChatContext{ChatID: chatID, Used: use.Used, Size: use.Size,
		Parts: event.ChatContextParts{System: use.Parts.System, Messages: use.Parts.Messages,
			MessageCount: use.Parts.MessageCount, Search: use.Parts.Search, Files: use.Parts.Files}})
}

// Close cancels every worker's step without writing events and waits for the workers to exit; their runs stay
// open for the next core's Recover.
func (e *Engine) Close() {
	e.mu.Lock()
	e.closed = true
	var done []chan struct{}
	for _, w := range e.workers {
		w.cancel()
		done = append(done, w.done)
	}
	e.mu.Unlock()
	for _, d := range done {
		<-d
	}
}

func isFinished(s Status) bool { return s == Done || s == Stopped || s == Failed }

// startLocked starts the run's worker unless one is running. The caller holds mu.
func (e *Engine) startLocked(runID string) {
	if e.closed || e.workers[runID] != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	timer := e.c.DeltaTimer
	if timer == nil {
		timer = func(d time.Duration, f func()) func() bool { return time.AfterFunc(d, f).Stop }
	}
	w := &worker{runID: runID, ctx: ctx, cancel: cancel, done: make(chan struct{}),
		live: &live{stream: "run:" + runID, log: e.c.Log, timer: timer}}
	e.workers[runID] = w
	e.livesMu.Lock()
	e.lives[runID] = w.live
	e.livesMu.Unlock()
	go e.work(w)
}

// removeLocked forgets the worker. The caller holds mu.
func (e *Engine) removeLocked(w *worker) {
	delete(e.workers, w.runID)
	e.livesMu.Lock()
	delete(e.lives, w.runID)
	e.livesMu.Unlock()
	w.live.close()
	w.cancel()
}

func (e *Engine) work(w *worker) {
	defer close(w.done)
	st, err := e.catchUp(w.ctx, State{}, w.runID)
	if err != nil {
		e.exit(w, State{ID: w.runID}, nil, err)
		return
	}
	e.decideTitle(w, &st)
	for {
		if w.ctx.Err() != nil { // stopped or closed between steps
			e.exit(w, st, nil, nil)
			return
		}
		p, ok := e.c.Profiles.Get(st.Profile)
		if !ok {
			e.exit(w, st, nil, fmt.Errorf("unknown profile %q", st.Profile))
			return
		}
		var out stepOutcome
		switch Next(st, p) {
		case Summarise:
			st, out = e.summarise(w, st, p)
		case AskModel:
			st, out = e.ask(w, st, p)
		case Title: // ask titles right after the first answer; this is only reached if it could not
			st, out = e.titleStep(w, st)
		default:
			if e.settle(w, &st, p) {
				return
			}
			continue
		}
		if out.end {
			e.exit(w, st, out.partial, out.err)
			return
		}
	}
}

// settle runs when Next is Idle or Finish: under mu it reads what arrived since and, if nothing changed the
// action, finishes the run (Finish) or forgets the worker (Idle). It reports whether the worker is done.
func (e *Engine) settle(w *worker, st *State, p profile.Profile) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if w.ctx.Err() != nil { // stopped or closed while waiting for mu
		e.endLocked(w, *st, nil, nil)
		return true
	}
	next, err := e.catchUp(w.ctx, *st, w.runID)
	if err != nil {
		e.removeLocked(w)
		e.log.Error("run read failed", "run", w.runID, "err", err)
		return true
	}
	*st = next
	switch Next(next, p) {
	case Idle:
		e.removeLocked(w)
		return true
	case Finish:
		// A failed compact request with nothing behind it fails the run; anything that landed since was answered
		// first, because catchUp above made Next AskModel instead (decision 105).
		fin := event.RunFinished{ChatID: next.ChatID, State: string(Done)}
		if next.Failure != nil {
			fin.State, fin.Error = string(Failed), next.Failure
		}
		e.writeEnd(next, fin, nil)
		e.removeLocked(w)
		return true
	}
	return false
}

// stepOutcome is how an AskModel step ended when it ends the run.
type stepOutcome struct {
	end     bool
	partial *partialAnswer // text written before the step ended, if any
	err     error          // why it failed; nil with end = cancelled
}

type partialAnswer struct {
	parts []event.MessagePart
	stats event.MessageStats
}

// prepared is what a model step starts from: its lease (held until the step releases it), the model and the planned
// input with the fixed part counted.
type prepared struct {
	lease       sched.Lease
	model       provider.Model
	contextSize int
	in          budget.Input
	win         budget.Window
}

// prepare takes the lease, starts a queued run, and reads the model, the chat's options and the conversation. When
// it ends the run, the lease is already released; otherwise the caller releases it.
func (e *Engine) prepare(w *worker, st State, p profile.Profile) (State, prepared, stepOutcome) {
	lease, err := e.c.Sched.Acquire(w.ctx, sched.Request{RunID: st.ID, Model: st.Model, Class: sched.Interactive, Why: waitWhy})
	if err != nil {
		return st, prepared{}, stepOutcome{end: true} // only a cancelled ctx ends Acquire
	}
	fail := func(err error) (State, prepared, stepOutcome) {
		lease.Release()
		return st, prepared{}, stepOutcome{end: true, err: w.ctxErr(err)}
	}

	if st.Status == Queued {
		if _, err := e.c.Log.Append(w.ctx, "run:"+st.ID, event.RunStarted{ChatID: st.ChatID}); err != nil {
			return fail(err)
		}
		e.log.Info("run started", "run", st.ID, "chat", st.ChatID)
		// Read rather than fold the appended event: an input may have landed before it.
		if st, err = e.catchUp(w.ctx, st, st.ID); err != nil {
			return fail(err)
		}
	}
	model, err := e.c.Model(w.ctx, st.Model)
	if err != nil {
		return fail(err)
	}
	contextSize := model.Context
	if contextSize == 0 {
		contextSize = defaultContextSize
	}
	if !w.optionsRead {
		chat, _, err := e.c.Views.Chat(w.ctx, st.ChatID)
		if err != nil {
			return fail(err)
		}
		w.options, w.optionsRead = chat.Options, true
		if e.c.Instructions != nil {
			w.instructions = e.c.Instructions()
		}
	}
	system := fixedPrompt(p.SystemPrompt(e.now()), w.instructions, w.options.Instructions)
	e.countFixed(w, lease, st, system)
	in, err := e.input(w.ctx, st, system)
	if err != nil {
		return fail(err)
	}
	in.FixedTokens = w.fixedTokens
	in.Vision = model.Vision
	return st, prepared{lease: lease, model: model, contextSize: contextSize, in: in, win: budget.NewWindow(contextSize)}, stepOutcome{}
}

// summarise serves the compact request at the head of the inbox under a lease: it summarises everything before the
// last two turns as they stood when the request came. A failure, or nothing to summarise, ends the request, not the
// run: the loop goes on to what follows, and settle decides whether a failure fails the run (decision 49).
func (e *Engine) summarise(w *worker, st State, p profile.Profile) (State, stepOutcome) {
	st, prep, out := e.prepare(w, st, p)
	if out.end {
		return st, out
	}
	defer prep.lease.Release()

	h := st.Inbox[0]
	in := prep.in
	// Inputs received after the request are neither summarised nor turns for the cut; answers to earlier inputs are,
	// even when written after it (decision 38, generalised). Conversation puts each answer after its own input.
	for i, m := range in.Messages {
		if m.Role == "user" && m.Seq > h.Seq {
			in.Messages = in.Messages[:i]
			break
		}
	}
	var ending event.Payload
	cut, ok := budget.NowCut(in.Messages)
	if ok {
		before := budget.Assemble(in, prep.win)
		_, err := e.compact(w, prep.lease, st, in, budget.Plan{CutAt: cut, Tokens: before.Tokens}, prep.win, &h)
		if err != nil {
			if w.ctx.Err() != nil {
				return st, stepOutcome{end: true}
			}
			e.log.Warn("run compaction failed", "run", st.ID, "chat", st.ChatID, "err", err)
			ending = event.CompactionFailed{ChatID: st.ChatID, RequestSeq: h.Seq,
				Error: *failure(fmt.Errorf("%w: %w", errSummaryFailed, err))}
		}
	} else { // the chat changed under a resumed run, or the request came before enough turns
		e.log.Info("run had nothing to compact", "run", st.ID, "chat", st.ChatID)
		ending = event.CompactionSkipped{ChatID: st.ChatID, RequestSeq: h.Seq}
	}
	if ending != nil {
		if _, err := e.c.Log.Append(w.ctx, "run:"+st.ID, ending); err != nil {
			return st, stepOutcome{end: true, err: w.ctxErr(err)}
		}
	}
	next, err := e.catchUp(w.ctx, st, st.ID)
	if err != nil {
		return st, stepOutcome{end: true, err: w.ctxErr(err)}
	}
	return next, stepOutcome{}
}

// ask answers the oldest input in the inbox under a lease.
func (e *Engine) ask(w *worker, st State, p profile.Profile) (State, stepOutcome) {
	st, prep, out := e.prepare(w, st, p)
	if out.end {
		return st, out
	}
	lease, model, contextSize, in, win := prep.lease, prep.model, prep.contextSize, prep.in, prep.win
	// The search may swap the lease for a new one: release whichever the run holds at return.
	defer func() { lease.Release() }()
	var err error

	// The search runs once per input answered, before the plan; its block stays on in through a compaction.
	var found searched
	if input, ok := answering(st, in); ok && w.options.Search && e.c.Search != nil {
		var held sched.Lease
		if found, held, err = e.webSearch(w, lease, st, in, input.Seq, textOf(input.Parts), win); err != nil {
			return st, stepOutcome{end: true, err: w.ctxErr(err)}
		}
		lease = held
		in.Search = found.block
	}
	withSearch := func(parts []event.MessagePart) []event.MessagePart {
		if found.part == nil {
			return parts
		}
		return append([]event.MessagePart{*found.part}, parts...)
	}

	// Plan, compact when the plan says so, and send. After the provider says the prompt is too long, plan once more
	// as if over the trigger: that compacts if anything older is left, and otherwise the run fails.
	var (
		plan       budget.Plan
		res        provider.Result
		started    time.Time
		overflowed bool // the provider refused this step's prompt once
		compacted  bool // compacted since the last plan that was sent
	)
	for {
		plan = budget.Assemble(in, win)
		switch plan.Verdict {
		case budget.Refuse:
			return st, stepOutcome{end: true, err: plan.Err}
		case budget.Prune:
			e.log.Error("unexpected prune", "run", st.ID, "chat", st.ChatID)
			return st, stepOutcome{end: true, err: errUnexpectedPrune}
		case budget.Compact:
			if compacted { // Assemble keeps the compacted part whole, so this is a bug, not a long chat
				return st, stepOutcome{end: true, err: errContextExceeded}
			}
			if in, err = e.compact(w, lease, st, in, plan, win, nil); err != nil {
				if w.ctx.Err() != nil {
					return st, stepOutcome{end: true}
				}
				e.log.Warn("run compaction failed", "run", st.ID, "chat", st.ChatID, "err", err)
				return st, stepOutcome{end: true, err: errContextExceeded}
			}
			compacted = true
			continue
		}
		if overflowed && !compacted { // nothing older left to summarise
			return st, stepOutcome{end: true, err: errContextExceeded}
		}

		applyOptions(&plan.Request, w.options, model.Thinking)
		started = time.Now()
		res, err = e.complete(w, lease.Context(), plan.Request, st.ChatID)
		if !errors.Is(err, provider.ErrContextExceeded) || w.live.hasText() || w.ctx.Err() != nil {
			break
		}
		if overflowed {
			err = errContextExceeded
			break
		}
		overflowed, compacted, in.Force = true, false, true
	}
	// A loop is cut and asked for once more (see continueAfterLoop); a second loop ends the answer where it is cut.
	looped, cutShort := false, false
	if err == nil && w.ctx.Err() == nil && w.live.loop() != "" {
		looped = true
		e.log.Warn("answer looped", "run", st.ID, "chat", st.ChatID, "in", w.live.loop())
		res, err = e.complete(w, lease.Context(), continueAfterLoop(plan.Request, w.live.loop(), w.live.answer()), st.ChatID)
		if err == nil && w.ctx.Err() == nil && w.live.loop() != "" {
			e.log.Warn("answer looped again", "run", st.ID, "chat", st.ChatID, "in", w.live.loop())
			cutShort = true
		}
	}
	elapsed := time.Since(started)

	if w.ctx.Err() != nil || err != nil {
		// Waiting text goes out before the partial answer and run.finished, also when no partial is stored.
		w.live.flush()
		var partial *partialAnswer
		if parts := w.live.parts(); textOf(parts) != "" {
			stats := statsOf(res.Usage, plan.Tokens, parts, elapsed, contextSize, w.live.reasoningMs())
			stats.SearchTokens, stats.Looped = plan.Parts.Search, looped
			partial = &partialAnswer{parts: withSearch(parts), stats: stats}
		}
		if w.ctx.Err() != nil {
			err = nil
		}
		return st, stepOutcome{end: true, partial: partial, err: err}
	}

	parts, usage := messageParts(res.Parts), res.Usage
	if looped {
		// The answer is the cut text plus what the second call added; its counts cover the second call only.
		parts, usage = w.live.parts(), provider.Usage{FirstTokenMs: usage.FirstTokenMs}
	}
	stats := statsOf(usage, plan.Tokens, parts, elapsed, contextSize, w.live.reasoningMs())
	stats.SearchTokens, stats.Looped = plan.Parts.Search, looped
	if _, err := e.appendCompleted(w.ctx, st, withSearch(parts), cutShort, stats); err != nil {
		return st, stepOutcome{end: true, err: w.ctxErr(err)}
	}
	e.PublishContext(w.ctx, st.ChatID)
	e.log.Info("run answered", "run", st.ID, "chat", st.ChatID, "promptTokens", stats.PromptTokens,
		"answerTokens", stats.AnswerTokens, "exact", stats.Exact, "durationMs", stats.DurationMs)

	next, err := e.catchUp(w.ctx, st, st.ID)
	if err != nil {
		return st, stepOutcome{end: true, err: w.ctxErr(err)}
	}
	// The title is asked under this answer's lease, before any input queued behind it (decision 27).
	if Next(next, p) == Title {
		e.title(w, lease, next)
		next.WantTitle = false
	}
	return next, stepOutcome{}
}

// complete asks the model for the run's answer, adding to its live text; a loop found in that text ends the call.
func (e *Engine) complete(w *worker, ctx context.Context, req provider.Request, chatID string) (provider.Result, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	w.live.watch(cancel)
	return e.c.Chat.Complete(ctx, req, w.live.add(e.c.Log, e.now, chatID))
}

// continueAfterLoop is req asked again after the answer's text of kind looped and was cut, with DRY to keep the model
// from repeating itself: a text loop continues from the cut text; a thinking loop answers without thinking more.
func continueAfterLoop(req provider.Request, kind, text string) provider.Request {
	req.Sampling.DRY, req.NoThinking, req.Effort = true, true, ""
	if kind == "text" {
		// llama-server continues an assistant message that ends the conversation instead of starting a new one.
		req.Messages = append(slices.Clone(req.Messages), provider.TextMessage("assistant", text))
	}
	return req
}

// fixedPrompt is the profile's system prompt followed, when there are any, by the user's global and this chat's
// instructions (global first).
func fixedPrompt(system, global, chat string) string {
	var given []string
	for _, s := range []string{global, chat} {
		if s = strings.TrimSpace(s); s != "" {
			given = append(given, s)
		}
	}
	if len(given) == 0 {
		return system
	}
	return system + "\n\n# Instructions from the user\n" + strings.Join(given, "\n\n")
}

// presetSampling is the sampling a preset stands for; the default (and any unknown value) leaves it to the model.
func presetSampling(preset string) provider.Sampling {
	temp := func(v float64) *float64 { return &v }
	switch preset {
	case "precise":
		return provider.Sampling{Temperature: temp(0.3)}
	case "creative":
		return provider.Sampling{Temperature: temp(1.0), TopP: temp(0.95)}
	}
	return provider.Sampling{}
}

// applyOptions sets what the chat's options decide on an answer request: whether the model thinks (only a model that
// can switch it off is asked to), how hard (only a model that takes an effort, only while it thinks, and at a level
// the model takes) and how it samples.
func applyOptions(req *provider.Request, o event.ChatOptions, t provider.Thinking) {
	req.NoThinking = !o.Thinking && t.Mode == provider.ThinkingToggle
	req.Effort = ""
	if !req.NoThinking {
		req.Effort = t.EffortFor(o.Effort)
	}
	req.Sampling = presetSampling(o.Preset)
}

// decideTitle sets st.WantTitle once, when the worker starts: a run titles its chat when its profile asks for
// titles, it is the chat's first run, it has no answer yet and the user has not named the chat. A run resumed after
// its answer gets no title.
func (e *Engine) decideTitle(w *worker, st *State) {
	p, ok := e.c.Profiles.Get(st.Profile)
	if !ok || !p.Title || st.Answers > 0 {
		return
	}
	want, err := e.firstUntitledRun(w.ctx, *st)
	if err != nil {
		if w.ctx.Err() == nil {
			e.log.Warn("run title check failed", "run", st.ID, "chat", st.ChatID, "err", err)
		}
		return
	}
	st.WantTitle = want
}

// firstUntitledRun reports whether st is its chat's first run and the chat's title is not the user's.
func (e *Engine) firstUntitledRun(ctx context.Context, st State) (bool, error) {
	chat, _, err := e.c.Views.Chat(ctx, st.ChatID)
	if err != nil || chat.TitleSource == "user" {
		return false, err
	}
	_, runs, _, err := e.c.Views.Transcript(ctx, st.ChatID)
	if err != nil {
		return false, err
	}
	return len(runs) > 0 && runs[0].ID == st.ID, nil
}

// titleStep asks for the title under a lease of its own.
func (e *Engine) titleStep(w *worker, st State) (State, stepOutcome) {
	lease, err := e.c.Sched.Acquire(w.ctx, sched.Request{RunID: st.ID, Model: st.Model, Class: sched.Interactive, Why: waitWhy})
	if err != nil {
		return st, stepOutcome{end: true} // only a cancelled ctx ends Acquire
	}
	defer lease.Release()
	e.title(w, lease, st)
	st.WantTitle = false
	return st, stepOutcome{}
}

var (
	errEmptyTitle = errors.New("empty title")
	errUserTitled = errors.New("the user named the chat")
)

// title asks the model for a short title from the run's first input and stores it as the chat's auto title.
// Nothing streams. On any failure nothing is written and the title cut from the first message stays.
func (e *Engine) title(w *worker, lease sched.Lease, st State) {
	title, err := e.askTitle(w, lease, st)
	if err == nil && title == "" {
		err = errEmptyTitle
	}
	if err == nil {
		_, err = e.c.Log.Append(w.ctx, "chat:"+st.ChatID, event.ChatTitled{Title: title, Source: "auto"})
	}
	switch {
	case errors.Is(err, errUserTitled):
	case err != nil:
		e.log.Warn("chat title not made", "run", st.ID, "chat", st.ChatID, "err", err)
	default:
		e.log.Info("chat titled", "run", st.ID, "chat", st.ChatID)
	}
}

func (e *Engine) askTitle(w *worker, lease sched.Lease, st State) (string, error) {
	// Checked again here: the user may have renamed the chat while its first answer was being written.
	chat, _, err := e.c.Views.Chat(w.ctx, st.ChatID)
	if err != nil {
		return "", err
	}
	if chat.TitleSource == "user" {
		return "", errUserTitled
	}
	msgs, _, _, err := e.c.Views.Transcript(w.ctx, st.ChatID)
	if err != nil {
		return "", err
	}
	first := ""
	for _, m := range msgs { // by seq: the run's first user row is its first input
		if m.RunID == st.ID && m.Role == "user" {
			var parts []event.MessagePart
			if err := json.Unmarshal(m.Parts, &parts); err != nil {
				return "", fmt.Errorf("message %d: %w", m.Seq, err)
			}
			first = textOf(parts)
			for _, q := range event.QuotesOf(parts) {
				if first == "" {
					first = q.Reply // a message of only replied quotes is titled from its first reply
				}
			}
			if files := event.AttachmentsOf(parts); first == "" && len(files) > 0 {
				first = files[0].Name // a message of only files is titled from its first file
			}
			break
		}
	}
	if first == "" {
		return "", errors.New("no first input")
	}
	ctx, cancel := context.WithTimeout(lease.Context(), titleTimeout)
	defer cancel()
	res, err := e.c.Chat.Complete(ctx, provider.Request{
		Model: st.Model,
		Messages: []provider.Message{
			provider.TextMessage("system", titlePrompt),
			provider.TextMessage("user", firstRunes(first, titleInputRunes)),
		},
		MaxOut:     titleMaxOut,
		NoThinking: true,
	}, func(provider.Delta) {})
	if err == nil {
		err = ctx.Err() // a cancelled or timed-out call returns what it had without an error
	}
	if err != nil {
		return "", err
	}
	return cleanTitle(textOf(messageParts(res.Parts))), nil
}

// ctxErr hides an error caused by the step being cancelled: the run then ends as stopped or closed, not failed.
func (w *worker) ctxErr(err error) error {
	if w.ctx.Err() != nil {
		return nil
	}
	return err
}

var (
	errContextExceeded = errors.New("context exceeded after compaction")
	errUnexpectedPrune = errors.New("unexpected prune")
	errSummaryFailed   = errors.New("summary failed")
)

// compactionProfile is the profile whose prompt summarises a chat's older turns.
const compactionProfile = "compaction"

// perMessageTokens is budget's allowance for the role markers around one message; the compaction call's system
// message costs its estimate plus this.
const perMessageTokens = 8

// compact summarises the messages before plan.CutAt, oldest piece first, each piece's summary carried into the next,
// and records the result as compaction.completed. It streams nothing: the summary is not an answer. It returns the
// input with the new summary and only the kept messages; on any error nothing is written. req is the compact
// request it serves, nil for an automatic compaction.
func (e *Engine) compact(w *worker, lease sched.Lease, st State, in budget.Input, plan budget.Plan,
	win budget.Window, req *InboxItem) (budget.Input, error) {
	var requestSeq int64
	focus := ""
	if req != nil {
		requestSeq, focus = req.Seq, req.Focus
	}
	p, ok := e.c.Profiles.Get(compactionProfile)
	if !ok {
		return in, fmt.Errorf("no %q profile", compactionProfile)
	}
	system := p.SystemPrompt(e.now())
	cut := len(in.Messages)
	for i, m := range in.Messages {
		if m.Seq == plan.CutAt {
			cut = i
			break
		}
	}
	pieces := budget.Pieces(in.Messages[:cut], win, budget.EstimateTokens(system)+perMessageTokens)
	if len(pieces) == 0 {
		return in, errors.New("nothing to summarise")
	}
	summary := ""
	if in.Summary != nil {
		summary = in.Summary.Text
	}
	for i, piece := range pieces {
		res, err := e.c.Chat.Complete(lease.Context(), budget.CompactRequest(st.Model, system, summary, focus, piece, win),
			func(provider.Delta) {})
		if err != nil {
			return in, fmt.Errorf("piece %d: %w", i+1, err)
		}
		if err := w.ctx.Err(); err != nil {
			return in, err
		}
		summary = strings.TrimSpace(textOf(messageParts(res.Parts)))
		if summary == "" {
			return in, fmt.Errorf("piece %d: empty summary", i+1)
		}
	}

	out := in
	out.Force = false
	out.Messages = in.Messages[cut:]
	out.Known = budget.Known{} // in.Known is the last exact answer: it stays only if it was kept
	for _, m := range out.Messages {
		if m.Seq == in.Known.Seq {
			out.Known = in.Known
		}
	}
	// Until the event is appended its seq is unknown; any seq after the messages' plans the same.
	out.Summary = &budget.Summary{Text: summary, FirstKeptSeq: plan.CutAt, Seq: math.MaxInt64}
	after := budget.Assemble(out, win).Tokens
	events, err := e.c.Log.Append(w.ctx, "run:"+st.ID, event.CompactionCompleted{
		ChatID: st.ChatID, Summary: summary, FirstKeptSeq: plan.CutAt, TokensBefore: plan.Tokens, TokensAfter: after,
		RequestSeq: requestSeq, Focus: focus,
	})
	if err != nil {
		return in, err
	}
	out.Summary.Seq = events[0].Seq
	e.PublishContext(w.ctx, st.ChatID)
	e.log.Info("run compacted", "run", st.ID, "chat", st.ChatID, "tokensBefore", plan.Tokens, "tokensAfter", after,
		"pieces", len(pieces))
	return out, nil
}

// countFixed counts the fixed part once per run. Without a counter, or when counting fails, it stays 0 and the
// budget estimates it.
func (e *Engine) countFixed(w *worker, lease sched.Lease, st State, system string) {
	if w.counted {
		return
	}
	w.counted = true
	if e.c.Counter == nil {
		return
	}
	n, err := e.c.Counter.Count(lease.Context(), st.Model, system)
	if err != nil {
		if w.ctx.Err() == nil {
			e.log.Warn("fixed part not counted", "run", st.ID, "chat", st.ChatID, "err", err)
		}
		return
	}
	w.fixedTokens = n
}

// appendCompleted stores the answer and empties the live buffer in one step under the live lock, so Partials never
// returns text that is also in a stored message.
func (e *Engine) appendCompleted(ctx context.Context, st State, parts []event.MessagePart, partial bool,
	stats event.MessageStats) ([]event.Event, error) {
	w := e.workerLive(st.ID)
	if w != nil {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.flushLocked() // the last delta is published before the message that completes it
	}
	events, err := e.c.Log.Append(ctx, "run:"+st.ID, event.MessageCompleted{
		ChatID: st.ChatID, Parts: parts, Partial: partial, Model: st.Model, Stats: stats,
	})
	if err == nil && w != nil {
		w.text.Reset()
		w.reasoning.Reset()
		w.reasoningFrom, w.reasoningTo = time.Time{}, time.Time{}
	}
	return events, err
}

func (e *Engine) workerLive(runID string) *live {
	e.livesMu.Lock()
	defer e.livesMu.Unlock()
	return e.lives[runID]
}

// exit ends the worker after a step that ended the run: Close writes nothing, Stop finishes stopped, an error
// finishes failed. Partial text is stored first in the last two cases.
func (e *Engine) exit(w *worker, st State, partial *partialAnswer, err error) {
	e.mu.Lock()
	wrote := e.endLocked(w, st, partial, err)
	e.mu.Unlock()
	if wrote {
		e.PublishContext(context.Background(), st.ChatID)
	}
}

// endLocked finishes the run stopped or failed and forgets the worker; it reports whether it wrote any of the end.
func (e *Engine) endLocked(w *worker, st State, partial *partialAnswer, err error) bool {
	defer e.removeLocked(w)
	if st.ChatID == "" {
		e.log.Error("run could not be read", "run", w.runID, "err", err)
		return false
	}
	switch {
	case w.stopped:
		return e.writeEnd(st, event.RunFinished{ChatID: st.ChatID, State: string(Stopped)}, partial)
	case err != nil:
		runErr := failure(err)
		e.log.Warn("run step failed", "run", st.ID, "chat", st.ChatID, "code", runErr.Code, "err", err)
		return e.writeEnd(st, event.RunFinished{ChatID: st.ChatID, State: string(Failed), Error: runErr}, partial)
	default:
		// Close: the run stays open for Recover.
		return false
	}
}

// writeEnd appends the partial answer, if any, then run.finished, and reports whether either landed. The caller
// holds mu.
func (e *Engine) writeEnd(st State, fin event.RunFinished, partial *partialAnswer) bool {
	ctx := context.Background() // the step context is cancelled by now; these writes must still land
	wrote := false
	if partial != nil {
		if _, err := e.appendCompleted(ctx, st, partial.parts, true, partial.stats); err != nil {
			e.log.Error("run partial answer not stored", "run", st.ID, "err", err)
		} else {
			wrote = true
		}
	}
	if _, err := e.c.Log.Append(ctx, "run:"+st.ID, fin); err != nil {
		e.log.Error("run finish not stored", "run", st.ID, "err", err)
		return wrote
	}
	code := ""
	if fin.Error != nil {
		code = fin.Error.Code
	}
	e.log.Info("run finished", "run", st.ID, "chat", st.ChatID, "state", fin.State, "code", code)
	return true
}

func failure(err error) *event.RunError {
	var load *provider.LoadError
	var refused *provider.RefusedError
	switch {
	case errors.As(err, &refused):
		return &event.RunError{Code: "model_load_failed", Message: refused.Reason}
	case errors.Is(err, provider.ErrUnknownModel):
		return &event.RunError{Code: "model_not_found", Message: "This model is no longer in the models folder."}
	case errors.As(err, &load):
		return &event.RunError{Code: "model_load_failed", Message: "The model failed to load. Check its settings."}
	case errors.Is(err, budget.ErrContextTooSmall):
		return &event.RunError{Code: "context_too_small",
			Message: "This model's context is too small to chat. Pick a larger context in model settings."}
	case errors.Is(err, budget.ErrMessageTooLong):
		return &event.RunError{Code: "message_too_long", Message: "This message is too long for this model."}
	case errors.Is(err, errContextExceeded):
		return &event.RunError{Code: "context_exceeded",
			Message: "This chat is too long for this model, even after summarising."}
	case errors.Is(err, errSummaryFailed):
		return &event.RunError{Code: "summary_failed", Message: "The earlier messages couldn't be summarised."}
	}
	return &event.RunError{Code: "backend_failed", Message: "The model stopped answering."}
}

// catchUp folds the run's events after st.LastSeq, a page at a time.
func (e *Engine) catchUp(ctx context.Context, st State, runID string) (State, error) {
	f := event.Filter{Streams: []string{"run:" + runID}}
	for {
		events, err := e.c.Log.Read(ctx, st.LastSeq, f, readPage)
		if err != nil {
			return st, err
		}
		for _, ev := range events {
			st = Fold(st, ev)
		}
		if len(events) < readPage {
			return st, nil
		}
	}
}

// input is what the budget plans the chat's next prompt from: the latest summary and the conversation from its
// first kept message on, up to and including the oldest input of st still unanswered (every input when st.ID is "").
// FixedTokens is left 0 for the caller.
func (e *Engine) input(ctx context.Context, st State, system string) (budget.Input, error) {
	in := budget.Input{Model: st.Model, CacheKey: st.ChatID, Fixed: system}
	msgs, _, _, err := e.c.Views.Transcript(ctx, st.ChatID)
	if err != nil {
		return in, err
	}
	var latest *store.MessageRow
	for i, m := range msgs {
		// A retracted run's summary no longer applies; the one before it, if any, does.
		if m.Role == "summary" && !m.Retracted && (latest == nil || m.Seq > latest.Seq) {
			latest = &msgs[i]
		}
	}
	if latest != nil {
		sum, err := e.summary(*latest)
		if err != nil {
			return in, err
		}
		in.Summary = &sum
	}

	var rows []store.MessageRow
	for _, m := range Conversation(msgs, st.ID) {
		if m.Role != "summary" && m.Role != "compact" { // neither is a message the model sees
			rows = append(rows, m)
		}
	}
	if in.Summary != nil {
		for i, m := range rows {
			if m.Seq == in.Summary.FirstKeptSeq {
				rows = rows[i:]
				break
			}
		}
	}
	for _, m := range rows {
		var parts []event.MessagePart
		if err := json.Unmarshal(m.Parts, &parts); err != nil {
			return in, fmt.Errorf("message %d: %w", m.Seq, err)
		}
		msg := budget.Message{Seq: m.Seq, Role: m.Role, Parts: parts, Failed: m.Failed, Retracted: m.Retracted}
		if m.Role == "user" && !m.Retracted {
			if msg.Files, msg.Images, err = e.files(ctx, parts); err != nil {
				return in, err
			}
		}
		in.Messages = append(in.Messages, msg)
		if m.Role == "assistant" && !m.Failed && !m.Retracted {
			if k, ok := known(m); ok {
				in.Known = k
			}
		}
	}
	return in, nil
}

// files reads the text attachments of a user message, a file that is gone sent as missingFile, and lists its
// images; their bytes are read by the provider when it sends them.
func (e *Engine) files(ctx context.Context, parts []event.MessagePart) ([]budget.File, []budget.Image, error) {
	var out []budget.File
	var images []budget.Image
	for _, a := range event.AttachmentsOf(parts) {
		if a.Kind == "image" {
			images = append(images, budget.Image{ID: a.ID, Name: a.Name})
			continue
		}
		if a.Kind != "text" {
			continue
		}
		text := missingFile
		if e.c.Files != nil {
			t, err := e.c.Files.Text(ctx, a.ID)
			switch {
			case err == nil:
				text = t
			case !errors.Is(err, attachments.ErrNotFound):
				return nil, nil, err
			}
		}
		out = append(out, budget.File{Name: a.Name, Text: text})
	}
	return out, images, nil
}

// summary reads a summary row: its parts hold the text, its stats the first kept message.
func (e *Engine) summary(row store.MessageRow) (budget.Summary, error) {
	var parts []event.MessagePart
	if err := json.Unmarshal(row.Parts, &parts); err != nil {
		return budget.Summary{}, fmt.Errorf("summary %d: %w", row.Seq, err)
	}
	var stats struct {
		FirstKeptSeq int64 `json:"firstKeptSeq"`
	}
	if err := json.Unmarshal(row.Stats, &stats); err != nil {
		return budget.Summary{}, fmt.Errorf("summary %d: %w", row.Seq, err)
	}
	return budget.Summary{Text: textOf(parts), FirstKeptSeq: stats.FirstKeptSeq, Seq: row.Seq}, nil
}

// known is the exact prompt size an answer reports, if it does, less its web results block, which the next prompt
// doesn't send.
func known(m store.MessageRow) (budget.Known, bool) {
	var s event.MessageStats
	if len(m.Stats) == 0 || json.Unmarshal(m.Stats, &s) != nil || !s.Exact {
		return budget.Known{}, false
	}
	return budget.Known{PromptTokens: max(s.PromptTokens-s.SearchTokens, 0), Seq: m.Seq}, true
}

// Conversation puts msgs (by seq) in the order the model reads them, ending with the input runID answers now (every
// message when runID is "": the order a person reads the chat in).
//
// A run answers its inputs one at a time and in order (Steps: 1), so its n-th answer belongs to its n-th input. By
// seq, an input sent mid-answer lands before that answer; here each answer follows its own input instead. The
// input being answered is the run's first one without an answer; the inputs queued behind it are left out. Runs of
// one chat never overlap, so each run's messages stay together.
func Conversation(msgs []store.MessageRow, runID string) []store.MessageRow {
	var order []string
	byRun := map[string][]store.MessageRow{}
	for _, m := range msgs {
		if _, ok := byRun[m.RunID]; !ok {
			order = append(order, m.RunID)
		}
		byRun[m.RunID] = append(byRun[m.RunID], m)
	}
	out := make([]store.MessageRow, 0, len(msgs))
	for _, id := range order {
		var inputs, answers, other []store.MessageRow
		for _, m := range byRun[id] {
			switch m.Role {
			case "user":
				inputs = append(inputs, m)
			case "assistant":
				answers = append(answers, m)
			default:
				other = append(other, m) // summaries: input reads the latest one apart
			}
		}
		out = append(out, other...)
		for i, in := range inputs {
			out = append(out, in)
			if i < len(answers) {
				out = append(out, answers[i])
			} else if id == runID {
				return out // the input to answer now: the ones behind it wait their turn
			}
		}
		if len(answers) > len(inputs) {
			out = append(out, answers[len(inputs):]...)
		}
	}
	return out
}

// textOf joins the text parts; reasoning is never sent back to the model.
func textOf(parts []event.MessagePart) string {
	var b strings.Builder
	for _, p := range parts {
		if p.Kind == "text" {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// messageParts keeps the text and reasoning of a provider's answer, in its order.
func messageParts(parts []provider.Part) []event.MessagePart {
	out := []event.MessagePart{}
	for _, p := range parts {
		switch p.Kind {
		case provider.PartText:
			out = append(out, event.MessagePart{Kind: "text", Text: p.Text})
		case provider.PartReasoning:
			out = append(out, event.MessagePart{Kind: "reasoning", Text: p.Text})
		}
	}
	return out
}

// statsOf is the provider's usage plus the step's timing; without exact counts both are estimated.
func statsOf(u provider.Usage, promptEstimate int, parts []event.MessagePart, elapsed time.Duration,
	contextSize int, reasoningMs int64) event.MessageStats {
	s := event.MessageStats{
		PromptTokens: u.PromptTokens, AnswerTokens: u.AnswerTokens, Exact: u.Exact,
		TokensPerSecond: u.TokensPerSecond, FirstTokenMs: u.FirstTokenMs, ReasoningMs: reasoningMs,
		DurationMs: elapsed.Milliseconds(), ContextSize: contextSize,
	}
	if !u.Exact {
		s.PromptTokens = promptEstimate
		s.AnswerTokens = 0
		for _, p := range parts {
			s.AnswerTokens += budget.EstimateTokens(p.Text)
		}
	}
	return s
}

// add keeps the delta's text and publishes it, all under the live lock. The first reasoning and the first text
// token go out at once; the rest waits in pending and goes out together at most deltaEvery later.
func (l *live) add(log event.Log, now func() time.Time, chatID string) func(provider.Delta) {
	return func(d provider.Delta) {
		if pr := d.Progress; pr != nil {
			total, processed := pr.Total-pr.Cached, max(0, pr.Processed-pr.Cached)
			if total < progressMin {
				return
			}
			l.mu.Lock()
			defer l.mu.Unlock()
			// The last, 100 % report may be dropped: the first token replaces the line anyway.
			if t := now(); l.progressAt.IsZero() || t.Sub(l.progressAt) >= progressEvery {
				l.progressAt = t
				log.Publish(l.stream, event.PromptProgress{ChatID: chatID, Processed: processed, Total: total})
			}
			return
		}
		if d.Text == "" || (d.Kind != provider.PartText && d.Kind != provider.PartReasoning) {
			return
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.looped != "" {
			return // the call is being cancelled; what it still sends is more of the loop
		}
		var first bool
		if d.Kind == provider.PartText {
			first = l.text.Len() == 0
			if first && !l.reasoningFrom.IsZero() {
				l.reasoningTo = now()
			}
			l.text.WriteString(d.Text)
		} else {
			first = l.reasoning.Len() == 0
			if l.text.Len() == 0 {
				if l.reasoningFrom.IsZero() {
					l.reasoningFrom = now()
				}
				l.reasoningTo = now()
			}
			l.reasoning.WriteString(d.Text)
		}
		if l.cutLoopLocked(d.Kind) {
			return
		}
		if first || (l.pending.Len() > 0 && l.pendingKind != d.Kind) {
			l.flushLocked() // waiting text of the other kind keeps its place before this one
		}
		l.pending.WriteString(d.Text)
		l.pendingKind = d.Kind
		if first {
			l.flushLocked()
			return
		}
		if l.stopTimer == nil {
			l.stopTimer = l.timer(deltaEvery, func() {
				l.mu.Lock()
				defer l.mu.Unlock()
				if l.closed {
					return
				}
				l.stopTimer = nil
				l.flushLocked()
			})
		}
	}
}

// flushLocked publishes the waiting text as one delta with the next n and disarms the timer. The caller holds mu.
func (l *live) flushLocked() {
	if l.pending.Len() == 0 {
		return
	}
	l.n++
	if l.pendingKind == provider.PartText {
		l.log.Publish(l.stream, event.MessageDelta{Text: l.pending.String(), N: l.n})
	} else {
		l.log.Publish(l.stream, event.ReasoningDelta{Text: l.pending.String(), N: l.n})
	}
	l.pending.Reset()
	if l.stopTimer != nil {
		l.stopTimer()
		l.stopTimer = nil
	}
}

// cutLoopLocked checks the text of kind for a loop, every loopEvery bytes. On a loop it cuts the text at loopCut,
// replaces the waiting text with a message.partial of the answer so far (a client drops the deltas it already holds
// by n) and ends the call through onLoop. The caller holds mu.
func (l *live) cutLoopLocked(kind provider.PartKind) bool {
	b, checked, name := &l.text, &l.textChecked, "text"
	if kind == provider.PartReasoning {
		b, checked, name = &l.reasoning, &l.reasoningChecked, "reasoning"
	}
	if b.Len()-*checked < loopEvery {
		return false
	}
	*checked = b.Len()
	cut, ok := loopCut(b.String())
	if !ok {
		return false
	}
	kept := b.String()[:cut]
	b.Reset()
	b.WriteString(kept)
	*checked = b.Len()
	l.pending.Reset()
	if l.stopTimer != nil {
		l.stopTimer()
		l.stopTimer = nil
	}
	l.n++
	l.log.Publish(l.stream, event.MessagePartial{Text: l.text.String(), Reasoning: l.reasoning.String(), N: l.n})
	l.looped = name
	if l.onLoop != nil {
		l.onLoop()
	}
	return true
}

// watch starts a call: a loop found in it calls cancel.
func (l *live) watch(cancel func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.looped, l.onLoop = "", cancel
}

// loop is the kind of text that looped in the last call, "" = none.
func (l *live) loop() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.looped
}

// answer is the text so far, without the reasoning.
func (l *live) answer() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

func (l *live) flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.flushLocked()
}

// close drops the waiting text without publishing it: the run has finished, and no delta may follow that.
func (l *live) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopTimer != nil {
		l.stopTimer()
		l.stopTimer = nil
	}
	l.pending.Reset()
	l.closed = true
}

// reasoningMs is how long the model thought for the answer so far.
func (l *live) reasoningMs() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.reasoningFrom.IsZero() {
		return 0
	}
	return l.reasoningTo.Sub(l.reasoningFrom).Milliseconds()
}

func (l *live) hasText() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Len() > 0
}

// parts is the answer so far, reasoning first, as message.completed stores it.
func (l *live) parts() []event.MessagePart {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []event.MessagePart{}
	if l.reasoning.Len() > 0 {
		out = append(out, event.MessagePart{Kind: "reasoning", Text: l.reasoning.String()})
	}
	if l.text.Len() > 0 {
		out = append(out, event.MessagePart{Kind: "text", Text: l.text.String()})
	}
	return out
}
