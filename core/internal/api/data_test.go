package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/countingticks/openvatra/core/internal/backup"
	"github.com/countingticks/openvatra/core/internal/datajob"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/store"
)

// dataFixture is the data routes over a real store and runner.
type dataFixture struct {
	t      *testing.T
	h      http.Handler
	jobs   *datajob.Runner
	log    event.Log
	target string // a folder a backup can go to
	logged *bytes.Buffer
}

func newDataFixture(t *testing.T) *dataFixture {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir, event.NewBus(1024))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &dataFixture{t: t, log: st.Log(), target: t.TempDir(), logged: &bytes.Buffer{}}
	logger := slog.New(slog.NewTextHandler(f.logged, nil))
	f.jobs = datajob.New(f.log, logger)
	t.Cleanup(f.jobs.Close)
	f.h = testHandler(t, Deps{Log: f.log, Data: f.jobs, Logger: logger, Backup: backup.New(backup.Config{DataDir: dir,
		Version: "1", Store: st, Logger: logger, DiskFree: func(string) (uint64, error) { return math.MaxUint64, nil }})})
	return f
}

func (f *dataFixture) backup(path string) *httptest.ResponseRecorder {
	f.t.Helper()
	return callHandler(f.h, http.MethodPost, "/api/data/backup", jsonBody(f.t, map[string]string{"path": path}))
}

// job is what GET /api/data answers, with the window's token.
func (f *dataFixture) job() *datajob.Job {
	f.t.Helper()
	rec := callWith(f.h, http.MethodGet, "/api/data", issueUI(f.t, f.h))
	var body datajob.DataBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
		f.t.Fatalf("GET /api/data = %d %s", rec.Code, rec.Body)
	}
	return body.Job
}

// block starts a job that runs until it is cancelled.
func (f *dataFixture) block() {
	f.t.Helper()
	if err := f.jobs.Start(datajob.Import, func(ctx context.Context, _ func(int64, int64)) error {
		<-ctx.Done()
		return ctx.Err()
	}); err != nil {
		f.t.Fatal(err)
	}
}

func TestABackupThroughTheRoutesAndTheEvent(t *testing.T) {
	f := newDataFixture(t)
	events := openStream(t, eventsServer(t, f.log), "stream=system", false)
	nextEvent(t, events) // hello
	if got := f.job(); got != nil {
		t.Fatalf("before the first job: %+v", got)
	}

	path := filepath.Join(f.target, "Private.ZIP")
	if rec := f.backup(path); rec.Code != http.StatusAccepted {
		t.Fatalf("POST = %d %s", rec.Code, rec.Body)
	}
	var last string
	for !strings.Contains(last, `"state":"done"`) {
		_, e := logEvent(t, nextEvent(t, events))
		last = string(e.Data)
		if e.Type != "data.changed" || strings.Contains(last, "failed") {
			t.Fatalf("event %s: %s", e.Type, last)
		}
	}
	got := f.job()
	if got == nil || got.Kind != datajob.Backup || got.State != "done" || got.Done == 0 || got.Done != got.Total {
		t.Errorf("job = %+v, want a done backup", got)
	}
	if body, _ := json.Marshal(datajob.DataBody{Job: got}); string(body) != last {
		t.Errorf("the event says %s, the route %s", last, body)
	}
	z, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	z.Close()
	if strings.Contains(f.logged.String()+last, "Private") {
		t.Errorf("the path got out: %s", f.logged)
	}
}

func TestStartBackupErrors(t *testing.T) {
	f := newDataFixture(t)
	for _, path := range []string{"", "backup.zip", `..\backup.zip`, filepath.Join(f.target, "Private.db"), f.target} {
		rec := f.backup(path)
		wantCode(t, rec, http.StatusBadRequest, "bad_request")
		if strings.Contains(rec.Body.String(), "Private") {
			t.Errorf("the answer names the path: %s", rec.Body)
		}
	}
	wantCode(t, callHandler(f.h, http.MethodPost, "/api/data/backup", `{}`), http.StatusBadRequest, "invalid_request")

	f.block()
	wantCode(t, f.backup(filepath.Join(f.target, "a.zip")), http.StatusConflict, "data_busy")

	readOnly := testHandler(t, Deps{Data: datajob.New(f.log, nil)})
	wantCode(t, callHandler(readOnly, http.MethodPost, "/api/data/backup", jsonBody(t, map[string]string{
		"path": filepath.Join(f.target, "a.zip")})), http.StatusServiceUnavailable, "chat_unavailable")
	if entries, err := os.ReadDir(f.target); err != nil || len(entries) != 0 {
		t.Errorf("the target folder has %v, %v", entries, err)
	}
}

func TestTheWindowCannotNameABackupsFile(t *testing.T) {
	f := newDataFixture(t)
	path := filepath.Join(f.target, "a.zip")
	req := httptest.NewRequest(http.MethodPost, "/api/data/backup",
		strings.NewReader(jsonBody(t, map[string]string{"path": path})))
	req.Host = "127.0.0.1:53121"
	req.Header.Set("Authorization", "Bearer "+issueUI(t, f.h))
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	wantCode(t, rec, http.StatusForbidden, "forbidden_scope")
	if got := f.job(); got != nil {
		t.Errorf("a job was started: %+v", got)
	}
}

func TestTheWindowCancelsTheJob(t *testing.T) {
	f := newDataFixture(t)
	ui := issueUI(t, f.h)
	for _, step := range []string{"running", "over"} { // the second finds nothing to cancel
		if step == "running" {
			f.block()
		}
		if rec := callWith(f.h, http.MethodDelete, "/api/data/job", ui); rec.Code != http.StatusNoContent {
			t.Fatalf("%s: DELETE = %d %s", step, rec.Code, rec.Body)
		}
		if got := f.job(); got == nil || got.State != "cancelled" || got.Error != nil {
			t.Errorf("%s: job = %+v, want it cancelled", step, got)
		}
	}
}
