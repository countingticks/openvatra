package datajob

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/countingticks/openvatra/core/internal/event"
)

// fixture is a Runner with the events it publishes and what it logs.
type fixture struct {
	*Runner
	t      *testing.T
	bus    *event.Bus
	events <-chan event.Event
	logged *bytes.Buffer
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	bus := event.NewBus(1024)
	_, events, cancel := bus.Subscribe(event.Filter{})
	t.Cleanup(cancel)
	logged := &bytes.Buffer{}
	r := New(event.MemoryLog(bus), slog.New(slog.NewTextHandler(logged, nil)))
	t.Cleanup(r.Close)
	return &fixture{Runner: r, t: t, bus: bus, events: events, logged: logged}
}

// published is the jobs of every data.changed since the last call. Call it when nothing is running or all is blocked.
func (f *fixture) published() []Job {
	f.t.Helper()
	var jobs []Job
	for {
		select {
		case e := <-f.events:
			var body DataBody
			if err := json.Unmarshal(e.Data, &body); err != nil || e.Type != "data.changed" || e.Stream != "system" || body.Job == nil {
				f.t.Fatalf("event %s on %s: %s, %v", e.Type, e.Stream, e.Data, err)
			}
			jobs = append(jobs, *body.Job)
		default:
			return jobs
		}
	}
}

// untilCancelled is a job that ends when it is cancelled.
func untilCancelled(ctx context.Context, _ func(done, total int64)) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestOneJobAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		if got := f.Body(); got.Job != nil {
			t.Fatalf("before the first job: %+v", got.Job)
		}
		release := make(chan struct{})
		if err := f.Start(Backup, func(context.Context, func(int64, int64)) error { <-release; return nil }); err != nil {
			t.Fatal(err)
		}
		second := func(context.Context, func(int64, int64)) error { t.Error("the second job ran"); return nil }
		if err := f.Start(Import, second); !errors.Is(err, ErrBusy) {
			t.Fatalf("second Start = %v, want ErrBusy", err)
		}
		if got := *f.Body().Job; got != (Job{Kind: Backup, State: StateRunning}) {
			t.Errorf("while it runs: %+v", got)
		}
		close(release)
		synctest.Wait()

		want := []Job{{Kind: Backup, State: StateRunning}, {Kind: Backup, State: StateDone}}
		if got := f.published(); !reflect.DeepEqual(got, want) {
			t.Errorf("published %+v, want %+v", got, want)
		}
		if err := f.Start(Import, func(context.Context, func(int64, int64)) error { return nil }); err != nil {
			t.Errorf("Start after the first ended = %v", err)
		}
		synctest.Wait()
		// A window that connects now is told at once.
		retained, _, cancel := f.bus.Subscribe(event.Filter{})
		defer cancel()
		if len(retained) != 1 || !strings.Contains(string(retained[0].Data), `"kind":"import","state":"done"`) {
			t.Errorf("retained = %v", retained)
		}
	})
}

func TestProgressIsPublishedAtMostFourTimesASecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		const steps = 2000 // 2 s, a report every ms
		err := f.Start(Backup, func(_ context.Context, report func(done, total int64)) error {
			for i := range int64(steps) {
				time.Sleep(time.Millisecond)
				report(i+1, steps)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Second)
		got := f.published()
		// The start, one each 250 ms, and the end.
		if len(got) != 10 {
			t.Fatalf("%d events in 2 s, want 10: %+v", len(got), got)
		}
		if got[1].Done != 250 || got[1].Total != steps || got[1].State != StateRunning {
			t.Errorf("first progress = %+v", got[1])
		}
		if want := (Job{Kind: Backup, State: StateDone, Done: steps, Total: steps}); got[9] != want {
			t.Errorf("end = %+v, want %+v", got[9], want)
		}
	})
}

func TestCancelWaitsForTheCleanUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		if err := f.Cancel(t.Context()); err != nil || f.Body().Job != nil {
			t.Fatalf("Cancel without a job = %v, job %+v", err, f.Body().Job)
		}
		cleaned := false
		var late func(done, total int64)
		err := f.Start(Backup, func(ctx context.Context, report func(done, total int64)) error {
			late = report
			<-ctx.Done()
			time.Sleep(time.Second)
			cleaned = true
			return fmt.Errorf("write: %w", ctx.Err())
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Cancel(t.Context()); err != nil || !cleaned {
			t.Fatalf("Cancel = %v, cleaned %v", err, cleaned)
		}
		late(1, 2) // a report that comes after the end changes nothing
		if got := *f.Body().Job; got != (Job{Kind: Backup, State: StateCancelled}) {
			t.Errorf("job = %+v, want it cancelled without an error", got)
		}
		if f.logged.Len() != 0 {
			t.Errorf("a cancelled job is logged: %s", f.logged)
		}
		if err := f.Start(Backup, untilCancelled); err != nil {
			t.Errorf("Start after a cancel = %v", err)
		}
	})
}

func TestCloseDuringAJob(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		ended := false
		err := f.Start(Backup, func(ctx context.Context, report func(int64, int64)) error {
			defer func() { ended = true }()
			return untilCancelled(ctx, report)
		})
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
		if !ended || f.Body().Job.State != StateCancelled {
			t.Errorf("after Close: ended %v, job %+v", ended, f.Body().Job)
		}
		if err := f.Start(Backup, untilCancelled); !errors.Is(err, ErrBusy) {
			t.Errorf("Start after Close = %v, want ErrBusy", err)
		}
		f.Close() // twice is fine
	})
}

func TestAFailureTellsNoPath(t *testing.T) {
	path := &fs.PathError{Op: "open", Path: `D:\Private\diary.zip`, Err: errors.New("denied")}
	link := &os.LinkError{Op: "rename", Old: `D:\Private\a`, New: `D:\Private\b`, Err: errors.New("in use")}
	failed := event.RunError{Code: "data_failed", Message: "Something went wrong. The log has the details."}
	known := event.RunError{Code: "disk_full", Message: "Not enough space there."}
	cases := map[string]struct {
		err  error
		want event.RunError
		logs string
	}{
		"a path":              {path, failed, "open: denied"},
		"a rename":            {link, failed, "rename: in use"},
		"a wrapped path":      {fmt.Errorf("copy file: %w", path), failed, "copy file: open: denied"},
		"two joined":          {errors.Join(path, fmt.Errorf("then: %w", link)), failed, "open: denied; then: rename: in use"},
		"without a path":      {errors.New("odd"), failed, "odd"},
		"with its own code":   {&Error{Code: known.Code, Message: known.Message, Err: path}, known, "open: denied"},
		"a wrapped own code":  {fmt.Errorf("backup: %w", &Error{Code: known.Code, Message: known.Message}), known, "disk_full"},
		"cancelled by itself": {context.Canceled, failed, "context canceled"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t)
				if err := f.Start(Backup, func(context.Context, func(int64, int64)) error { return c.err }); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				job := f.Body().Job
				if job.State != StateFailed || job.Error == nil || *job.Error != c.want {
					t.Errorf("job = %+v, %+v, want failed with %+v", job, job.Error, c.want)
				}
				if !strings.Contains(f.logged.String(), c.logs) {
					t.Errorf("log = %s, want %q in it", f.logged, c.logs)
				}
				events, _ := json.Marshal(f.published())
				if all := f.logged.String() + string(events); strings.Contains(all, "Private") {
					t.Errorf("a path got out: %s", all)
				}
			})
		})
	}
}

func TestAPanicEndsTheJobAsFailed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		if err := f.Start(Import, func(context.Context, func(int64, int64)) error { panic("a chat's text") }); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		job := f.Body().Job
		if job.State != StateFailed || job.Error == nil || job.Error.Code != "data_failed" {
			t.Errorf("job = %+v, want it failed", job)
		}
		if log := f.logged.String(); !strings.Contains(log, "panicked") || strings.Contains(log, "a chat's text") {
			t.Errorf("log = %s, want the panic without its value", log)
		}
		if err := f.Start(Backup, untilCancelled); err != nil {
			t.Errorf("Start after a panic = %v", err)
		}
	})
}
