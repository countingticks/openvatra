package run

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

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
	Project(ctx context.Context, id string) (store.ProjectRow, int64, error)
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
	// Persona is a persona's text; ok false = there is none. nil = no personas.
	Persona   func(name string) (text string, ok bool)
	Now       func() time.Time // nil = time.Now
	Logger    *slog.Logger     // nil = discard
	Files     Files            // nil = no attachments: a send with any is ErrBadInput
	Search    Searcher         // nil = searching is off: a chat with the option answers as if it were off
	Index     FileIndex        // nil = files are searched by keywords only
	IndexWait time.Duration    // the most an answer waits for the index; 0 = 30 s
	Links     Linker           // nil = answers aren't matched with their files and web pages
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
	// ProjectFiles lists a project's files, newest first; a project that is gone has none.
	ProjectFiles(ctx context.Context, projectID string) ([]event.Attachment, error)
}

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
	Options   *event.ChatOptions
	Search    string // "always" = search the web for Text whatever the chat's options say; "" = as they say
	ProjectID string // a new chat's project; "" = none; with ChatID it is ErrBadInput
	Temporary bool   // the new chat is temporary; with ChatID or ProjectID it is ErrBadTemporary
}

// Ref names the run a send went to; Seq is the log position a client reads the run from.
type Ref struct {
	RunID, ChatID string
	Seq           int64
}

var (
	ErrBadInput         = errors.New("bad input")
	ErrBadTemporary     = errors.New("only a new chat outside a project can be temporary")
	ErrRunNotFound      = errors.New("run not found")
	ErrNotInterrupted   = errors.New("run is not interrupted")
	ErrChatBusy         = errors.New("chat has an active run")
	ErrNothingToCompact = errors.New("nothing to compact")
	ErrCompactPending   = errors.New("compact already pending")
	ErrBadFocus         = errors.New("bad focus")
	ErrNoVision         = errors.New("model can't see images")
)

// MaxAttachments is how many files a message can have.
const MaxAttachments = 10

const (
	maxInputRunes      = 200_000
	maxQuoteRunes      = 4_000
	maxReplyRunes      = 4_000
	maxFocusRunes      = 1_000
	defaultContextSize = 16_384
	readPage           = 1000
	waitWhy            = "another chat is answering"
)

// DefaultProfile is the profile of a chat whose first send names none.
const DefaultProfile = "chat"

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

	links linkQueue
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
	persona      string           // the text of the options' persona, read with them; "" = none
	project      store.ProjectRow // read with the options; zero = the chat is in none
	projectFiles string           // projectNames of the project's files, read with the options
}

// New returns an engine; call Recover once before serving.
func New(c Config) *Engine {
	e := &Engine{c: c, log: c.Logger, now: c.Now, workers: map[string]*worker{}, deleting: map[string]bool{},
		lives: map[string]*live{}}
	e.links.ctx, e.links.cancel = context.WithCancel(context.Background())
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
	chat, err := e.chatLocked(ctx, row.ChatID)
	if err != nil {
		return err
	}
	var unarchive []event.Payload
	if chat.ArchivedAt != 0 {
		unarchive = []event.Payload{event.ChatArchived{}}
	}
	if _, err := e.appendBatches(ctx, store.Batch{Stream: "chat:" + row.ChatID, Payloads: unarchive},
		store.Batch{Stream: "run:" + runID, Payloads: []event.Payload{event.RunResumed{ChatID: row.ChatID}}}); err != nil {
		return err
	}
	e.log.Info("run resumed", "run", runID, "chat", row.ChatID)
	e.startLocked(runID)
	return nil
}

// Recover ends every run the last core left open: one with nothing left to answer is finished, any other is marked
// interrupted. No worker starts, so no model loads at login.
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
		st, err := e.catchUp(ctx, State{}, r.ID)
		if err != nil {
			return err
		}
		if len(st.Inbox) == 0 { // it was closed during the title or the summary after its last answer
			fin := finishOf(st)
			if _, err := e.c.Log.Append(ctx, "run:"+r.ID, fin); err != nil {
				return err
			}
			e.logFinished(st, fin)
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
		p, _ = e.c.Profiles.Get(DefaultProfile)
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
// that changes what the chat's next prompt holds, or after a load, which can change the size, with no engine lock held.
// A chat deleted meanwhile publishes nothing.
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
// open for the next core's Recover. Answers not matched with their files yet stay without links.
func (e *Engine) Close() {
	e.mu.Lock()
	e.closed = true
	var done []chan struct{}
	for _, w := range e.workers {
		w.cancel()
		done = append(done, w.done)
	}
	if linking := e.links.close(); linking != nil {
		done = append(done, linking)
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
		e.writeEnd(next, finishOf(next), nil)
		e.removeLocked(w)
		return true
	}
	return false
}

// finishOf is how a run with nothing left to do ends: done, or failed with its last compact request's failure.
func finishOf(st State) event.RunFinished {
	if st.Failure != nil {
		return event.RunFinished{ChatID: st.ChatID, State: string(Failed), Error: st.Failure}
	}
	return event.RunFinished{ChatID: st.ChatID, State: string(Done)}
}

func (e *Engine) workerLive(runID string) *live {
	e.livesMu.Lock()
	defer e.livesMu.Unlock()
	return e.lives[runID]
}
