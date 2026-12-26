// Package datajob runs the long jobs on the user's data, one at a time, and says how far they are.
package datajob

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/countingticks/openvatra/core/internal/event"
)

// Kind is what a job does.
type Kind string

const (
	Backup  Kind = "backup"
	Restore Kind = "restore"
	Import  Kind = "import"
)

const (
	StateRunning   = "running"
	StateDone      = "done"
	StateFailed    = "failed"
	StateCancelled = "cancelled"
)

// Job is the current job, or the last one until the next starts or core stops.
type Job struct {
	Kind  Kind            `json:"kind" enum:"backup,restore,import"`
	State string          `json:"state" enum:"running,done,failed,cancelled"`
	Done  int64           `json:"done" doc:"bytes, of total"`
	Total int64           `json:"total" doc:"0 = not known yet"`
	Error *event.RunError `json:"error,omitempty"`
	// Import is set once an import has ended, however it did.
	Import *ImportResult `json:"import,omitempty" doc:"what an import that ended did, also one that was cancelled or failed"`
}

// ImportResult counts the conversations of an export by what became of them.
type ImportResult struct {
	Imported   int `json:"imported"`
	Existing   int `json:"existing" doc:"already here from an earlier import"`
	Unreadable int `json:"unreadable"`
	Empty      int `json:"empty" doc:"nothing in it that a chat could show"`
}

// Staged is what a checked backup holds.
type Staged struct {
	CreatedAt int64 `json:"createdAt" doc:"Unix ms"`
	Chats     int   `json:"chats"`
	Projects  int   `json:"projects"`
	Files     int   `json:"files"`
	Prompts   int   `json:"prompts"`
	Bytes     int64 `json:"bytes"`
}

// Previous is the data that the last restore replaced, while it is kept.
type Previous struct {
	RestoredAt int64 `json:"restoredAt" doc:"Unix ms"`
	Until      int64 `json:"until" doc:"Unix ms; deleted after it"`
}

// DataBody is the body of GET /api/data and the data of data.changed.
type DataBody struct {
	Job         *Job      `json:"job,omitempty" doc:"the current job, or the last one of this run of core; absent = none yet"`
	Staged      *Staged   `json:"staged,omitempty" doc:"a checked backup that waits for the user's confirmation"`
	Previous    *Previous `json:"previous,omitempty" doc:"what the last restore replaced; absent = nothing to undo"`
	LastRestore string    `json:"lastRestore,omitempty" enum:"done,failed" doc:"what this start of core did about a confirmed restore or undo; absent = there was none"`
}

// ErrBusy is a second job while one runs, or any job once the Runner is closed.
var ErrBusy = errors.New("another data job is running")

// ErrSealed is anything that would write the user's data once a restore waits for the next start of core.
var ErrSealed = errors.New("a restore waits for the restart")

// Error is a failure the user is told about: a stable code and a sentence. Err is its cause, for the log only.
type Error struct {
	Code, Message string
	Err           error
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }
func (e *Error) Unwrap() error { return e.Err }

const (
	codeFailed    = "data_failed"
	messageFailed = "Something went wrong. The log has the details."
)

// reportInterval keeps data.changed to 4 a second while a job runs.
const reportInterval = 250 * time.Millisecond

// Runner runs the jobs. It is safe for concurrent use.
type Runner struct {
	events   event.Log
	log      *slog.Logger
	describe func(*DataBody)

	mu     sync.Mutex
	last   *Job     // nil = none yet
	active *running // nil = none runs
	closed bool
	sealed bool
}

// running is the job that runs now.
type running struct {
	cancel context.CancelFunc
	ended  chan struct{} // closed once its work has returned and its end is published
	sent   time.Time     // when data.changed was last published
}

// New is a Runner that publishes on events; a nil log discards.
func New(events event.Log, log *slog.Logger) *Runner {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Runner{events: events, log: log}
}

// Describe sets what fills in the fields of DataBody that no job knows; before the first job. fill must not call the
// Runner.
func (r *Runner) Describe(fill func(*DataBody)) { r.describe = fill }

// Body is what GET /api/data answers now.
func (r *Runner) Body() DataBody {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.body()
}

// body is called with mu held.
func (r *Runner) body() DataBody {
	var b DataBody
	if r.last != nil {
		job := *r.last
		b.Job = &job
	}
	if r.describe != nil {
		r.describe(&b)
	}
	return b
}

// Changed publishes data.changed because something other than a job changed the body.
func (r *Runner) Changed() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.publish()
}

// Seal runs mark, which prepares the next start of core. From then on no job starts and Sealed is true, until core
// stops; when mark fails, everything is as before. It answers ErrBusy while a job runs and ErrSealed the second time.
func (r *Runner) Seal(mark func() error) error {
	r.mu.Lock()
	var err error
	switch {
	case r.sealed:
		err = ErrSealed
	case r.closed || r.active != nil:
		err = ErrBusy
	default:
		r.sealed = true // before mark, so nothing starts while it runs
	}
	r.mu.Unlock()
	if err != nil {
		return err
	}
	if err := mark(); err != nil {
		r.mu.Lock()
		r.sealed = false
		r.mu.Unlock()
		return err
	}
	r.Changed()
	return nil
}

// Sealed reports whether a restore waits for the next start of core, so that nothing may write the user's data.
func (r *Runner) Sealed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sealed
}

// Start runs work in its own goroutine, or answers ErrBusy or ErrSealed. report may be called often. data.changed is
// published at the start, at most 4 times a second while it runs, and at the end.
func (r *Runner) Start(kind Kind, work func(ctx context.Context, report func(done, total int64)) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sealed {
		return ErrSealed
	}
	if r.closed || r.active != nil {
		return ErrBusy
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &running{cancel: cancel, ended: make(chan struct{})}
	r.active = run
	r.last = &Job{Kind: kind, State: StateRunning}
	r.publishLocked()

	go func() {
		defer cancel()
		r.finish(ctx, run, r.guard(kind, func() error {
			return work(ctx, func(done, total int64) { r.report(run, done, total) })
		}))
	}()
	return nil
}

// Cancel stops the running job and waits until it has cleaned up; without one it does nothing.
func (r *Runner) Cancel(ctx context.Context) error {
	r.mu.Lock()
	run := r.active
	r.mu.Unlock()
	if run == nil {
		return nil
	}
	run.cancel()
	select {
	case <-run.ended:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close cancels and waits; for core's shutdown. No job starts after it.
func (r *Runner) Close() {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	_ = r.Cancel(context.Background()) // it only fails when its context ends
}

func (r *Runner) report(run *running, done, total int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active != run {
		return
	}
	r.last.Done, r.last.Total = done, total
	if time.Since(run.sent) >= reportInterval {
		r.publishLocked()
	}
}

// Imported sets what the running import did; its work calls it before it returns.
func (r *Runner) Imported(result ImportResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active != nil && r.last.Kind == Import {
		r.last.Import = &result
	}
}

// guard is work with a panic turned into an error, so a bug in a job doesn't stop core.
func (r *Runner) guard(kind Kind, work func() error) (err error) {
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		// The value may hold the user's text; what the runtime itself says never does.
		reason := fmt.Sprintf("%T", p)
		if e, ok := p.(runtime.Error); ok {
			reason = e.Error()
		}
		r.log.Error("a data job panicked", "kind", kind, "reason", reason, "stack", string(debug.Stack()))
		err = errPanicked
	}()
	return work()
}

var errPanicked = errors.New("the job panicked")

func (r *Runner) finish(ctx context.Context, run *running, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	job := r.last
	var known *Error
	switch {
	case err == nil:
		job.State = StateDone
	case ctx.Err() != nil && !errors.Is(err, errPanicked):
		job.State = StateCancelled
	case errors.As(err, &known):
		job.State, job.Error = StateFailed, &event.RunError{Code: known.Code, Message: known.Message}
		r.log.Warn("a data job failed", "kind", job.Kind, "code", known.Code, "err", withoutPaths(known.Err))
	default:
		job.State, job.Error = StateFailed, &event.RunError{Code: codeFailed, Message: messageFailed}
		r.log.Error("a data job failed", "kind", job.Kind, "err", withoutPaths(err))
	}
	r.active = nil
	r.publish()
	close(run.ended)
}

// publishLocked publishes the running job and notes when.
func (r *Runner) publishLocked() {
	r.active.sent = time.Now()
	r.publish()
}

// publish is called with mu held, so the events arrive in the order of what they say.
func (r *Runner) publish() {
	b := r.body()
	e := event.DataChanged{LastRestore: b.LastRestore}
	if b.Job != nil {
		e.Job = raw(b.Job)
	}
	if b.Staged != nil {
		e.Staged = raw(b.Staged)
	}
	if b.Previous != nil {
		e.Previous = raw(b.Previous)
	}
	r.events.Publish("system", e)
}

func raw(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("datajob: marshal %T: %v", v, err)) // plain fields only
	}
	return data
}

// withoutPaths is err's text without the paths that the file errors in it name: those say where the user keeps things.
func withoutPaths(err error) string {
	if err == nil {
		return ""
	}
	switch e := err.(type) {
	case *fs.PathError:
		return e.Op + ": " + withoutPaths(e.Err)
	case *os.LinkError:
		return e.Op + ": " + withoutPaths(e.Err)
	case interface{ Unwrap() []error }:
		// Also what fmt.Errorf makes of several %w; its own words are lost, not a path let through.
		var parts []string
		for _, inner := range e.Unwrap() {
			parts = append(parts, withoutPaths(inner))
		}
		return strings.Join(parts, "; ")
	}
	inner := errors.Unwrap(err)
	if inner == nil {
		return err.Error()
	}
	clean := withoutPaths(inner)
	if text := err.Error(); strings.Contains(text, inner.Error()) {
		return strings.Replace(text, inner.Error(), clean, 1)
	}
	return clean
}
