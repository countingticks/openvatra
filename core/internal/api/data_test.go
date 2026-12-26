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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/backup"
	"github.com/countingticks/openvatra/core/internal/datajob"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/importer"
	"github.com/countingticks/openvatra/core/internal/store"
)

// dataFixture is the data routes over a real store and runner.
type dataFixture struct {
	t       *testing.T
	h       http.Handler
	dir     string // the data folder
	jobs    *datajob.Runner
	backups *backup.Service
	log     event.Log
	target  string // a folder a backup can go to
	logged  *bytes.Buffer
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
	f.dir = dir
	f.backups = backup.New(backup.Config{DataDir: dir,
		Version: "1", Store: st, Logger: logger, DiskFree: func(string) (uint64, error) { return math.MaxUint64, nil }})
	f.jobs.Describe(func(b *datajob.DataBody) { b.Staged, b.Previous = f.backups.State() })
	f.h = testHandler(t, Deps{Log: f.log, Data: f.jobs, Logger: logger, Backup: f.backups,
		Import: importer.New(importer.Config{Store: st, Logger: logger})})
	return f
}

// body is what GET /api/data answers, with the window's token.
func (f *dataFixture) body() datajob.DataBody {
	f.t.Helper()
	rec := callWith(f.h, http.MethodGet, "/api/data", issueUI(f.t, f.h))
	var body datajob.DataBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
		f.t.Fatalf("GET /api/data = %d %s", rec.Code, rec.Body)
	}
	return body
}

// ended waits until the job is over.
func (f *dataFixture) ended() datajob.DataBody {
	f.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if b := f.body(); b.Job != nil && b.Job.State != datajob.StateRunning {
			return b
		}
		if time.Now().After(deadline) {
			f.t.Fatal("the job didn't end")
		}
	}
}

func (f *dataFixture) post(path, body string) *httptest.ResponseRecorder {
	return callHandler(f.h, http.MethodPost, path, body)
}

func (f *dataFixture) backup(path string) *httptest.ResponseRecorder {
	f.t.Helper()
	return callHandler(f.h, http.MethodPost, "/api/data/backup", jsonBody(f.t, map[string]string{"path": path}))
}

// job is what GET /api/data answers, with the window's token.
func (f *dataFixture) job() *datajob.Job {
	f.t.Helper()
	return f.body().Job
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

// staged makes a backup of the empty store and has it checked.
func (f *dataFixture) staged() {
	f.t.Helper()
	path := filepath.Join(f.target, "a.zip")
	if rec := f.backup(path); rec.Code != http.StatusAccepted {
		f.t.Fatalf("POST backup = %d %s", rec.Code, rec.Body)
	}
	f.ended()
	if rec := f.post("/api/data/restore", jsonBody(f.t, map[string]string{"path": path})); rec.Code != http.StatusAccepted {
		f.t.Fatalf("POST restore = %d %s", rec.Code, rec.Body)
	}
	if b := f.ended(); b.Job.Kind != datajob.Restore || b.Job.State != datajob.StateDone || b.Staged == nil {
		f.t.Fatalf("after the restore job: %+v", b)
	}
}

// replaced puts what a restore replaced into the data folder.
func (f *dataFixture) replaced() {
	f.t.Helper()
	dir := filepath.Join(f.dir, "before-restore")
	if err := os.Mkdir(dir, 0o700); err != nil {
		f.t.Fatal(err)
	}
	for name, data := range map[string]string{store.FileName: "x", "restored.json": `{"restoredAt":1}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			f.t.Fatal(err)
		}
	}
}

func TestOnlyMainRestores(t *testing.T) {
	f := newDataFixture(t)
	f.staged()
	f.replaced()
	ui := issueUI(t, f.h)
	for _, path := range []string{"/api/data/restore", "/api/data/restore/confirm", "/api/data/restore/undo"} {
		wantCode(t, callWith(f.h, http.MethodPost, path, ui), http.StatusForbidden, "forbidden_scope")
	}
	if b := f.body(); b.Staged == nil || f.jobs.Sealed() {
		t.Errorf("the window changed something: %+v", b)
	}
	// It may drop one.
	for range 2 {
		if rec := callWith(f.h, http.MethodDelete, "/api/data/staged", ui); rec.Code != http.StatusNoContent {
			t.Fatalf("DELETE staged = %d %s", rec.Code, rec.Body)
		}
		if b := f.body(); b.Staged != nil {
			t.Errorf("staged = %+v after the drop", b.Staged)
		}
	}
	wantCode(t, f.post("/api/data/restore/confirm", ""), http.StatusConflict, "nothing_staged")
}

func TestRestoreErrors(t *testing.T) {
	f := newDataFixture(t)
	path := filepath.Join(f.target, "Private.zip")
	body := jsonBody(t, map[string]string{"path": path})
	wantCode(t, f.post("/api/data/restore", `{"path":"a.zip"}`), http.StatusBadRequest, "bad_request")
	wantCode(t, f.post("/api/data/restore", `{}`), http.StatusBadRequest, "invalid_request")
	wantCode(t, f.post("/api/data/restore/confirm", ""), http.StatusConflict, "nothing_staged")
	wantCode(t, f.post("/api/data/restore/undo", ""), http.StatusConflict, "nothing_to_undo")
	if f.jobs.Sealed() {
		t.Fatal("a refused confirm stops the writes")
	}

	if err := os.WriteFile(path, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := f.post("/api/data/restore", body); rec.Code != http.StatusAccepted {
		t.Fatalf("POST = %d %s", rec.Code, rec.Body)
	}
	want := event.RunError{Code: "not_a_backup", Message: "This isn't an OpenVatra backup."}
	if b := f.ended(); b.Job.State != datajob.StateFailed || b.Job.Error == nil || *b.Job.Error != want || b.Staged != nil {
		t.Errorf("body = %+v, want the job failed with %+v", b, want)
	}

	f.staged()
	f.replaced()
	f.block()
	wantCode(t, f.post("/api/data/restore", body), http.StatusConflict, "data_busy")
	wantCode(t, f.post("/api/data/restore/confirm", ""), http.StatusConflict, "data_busy")
	wantCode(t, f.post("/api/data/restore/undo", ""), http.StatusConflict, "data_busy")

	readOnly := testHandler(t, Deps{Data: datajob.New(f.log, nil)})
	for route, body := range map[string]string{"/api/data/restore": body, "/api/data/restore/confirm": "", "/api/data/restore/undo": ""} {
		wantCode(t, callHandler(readOnly, http.MethodPost, route, body), http.StatusServiceUnavailable, "chat_unavailable")
	}
	if strings.Contains(f.logged.String(), "Private") {
		t.Errorf("the path is in the log: %s", f.logged)
	}
}

const oneConversation = `[{"id":"a","title":"Private title","create_time":1700000000,"current_node":"q","mapping":{"q":{
	"message":{"author":{"role":"user"},"content":{"content_type":"text","parts":["Private question"]}}}}}]`

func TestAnImportThroughTheRoutes(t *testing.T) {
	f := newDataFixture(t)
	path := filepath.Join(f.target, "Private.JSON")
	if err := os.WriteFile(path, []byte(oneConversation), 0o600); err != nil {
		t.Fatal(err)
	}
	events := openStream(t, eventsServer(t, f.log), "stream=system", false)
	nextEvent(t, events) // hello
	body := jsonBody(t, map[string]string{"path": path})
	for _, want := range []datajob.ImportResult{{Imported: 1}, {Existing: 1}} {
		if rec := f.post("/api/data/import", body); rec.Code != http.StatusAccepted {
			t.Fatalf("POST = %d %s", rec.Code, rec.Body)
		}
		job := f.ended().Job
		if job.Kind != datajob.Import || job.State != datajob.StateDone || job.Import == nil || *job.Import != want {
			t.Errorf("job = %+v, import %+v; want %+v", job, job.Import, want)
		}
	}
	imported, last := 0, ""
	for !strings.Contains(last, `"existing":1`) {
		_, e := logEvent(t, nextEvent(t, events))
		last = string(e.Data)
		if e.Type == "chats.imported" {
			imported++
		} else if e.Type != "data.changed" {
			t.Errorf("event %s: %s", e.Type, last)
		}
	}
	if imported != 1 {
		t.Errorf("chats.imported came %d times, want once", imported)
	}
	if strings.Contains(f.logged.String(), "Private") {
		t.Errorf("the log has more than counts: %s", f.logged)
	}
}

func TestStartImportErrors(t *testing.T) {
	f := newDataFixture(t)
	path := filepath.Join(f.target, "Private.json")
	body := jsonBody(t, map[string]string{"path": path})
	wantCode(t, callWith(f.h, http.MethodPost, "/api/data/import", issueUI(t, f.h)), http.StatusForbidden, "forbidden_scope")
	for _, bad := range []string{"a.json", filepath.Join(f.target, "Private.txt"), f.target} {
		rec := f.post("/api/data/import", jsonBody(t, map[string]string{"path": bad}))
		wantCode(t, rec, http.StatusBadRequest, "bad_request")
		if strings.Contains(rec.Body.String(), "Private") {
			t.Errorf("the answer names the path: %s", rec.Body)
		}
	}
	// Only an import takes a .json.
	for _, route := range []string{"/api/data/backup", "/api/data/restore"} {
		wantCode(t, f.post(route, body), http.StatusBadRequest, "bad_request")
	}

	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := f.post("/api/data/import", body); rec.Code != http.StatusAccepted {
		t.Fatalf("POST = %d %s", rec.Code, rec.Body)
	}
	want := event.RunError{Code: "not_an_export", Message: "This isn't an export from ChatGPT or Claude."}
	if b := f.ended(); b.Job.State != datajob.StateFailed || b.Job.Error == nil || *b.Job.Error != want {
		t.Errorf("job = %+v, want it failed with %+v", b.Job, want)
	}

	f.block()
	wantCode(t, f.post("/api/data/import", body), http.StatusConflict, "data_busy")
	readOnly := testHandler(t, Deps{Data: datajob.New(f.log, nil)})
	wantCode(t, callHandler(readOnly, http.MethodPost, "/api/data/import", body), http.StatusServiceUnavailable, "chat_unavailable")
}

func TestNothingIsWrittenAfterAConfirm(t *testing.T) {
	confirm := map[string]func(f *dataFixture) string{
		"a restore": func(f *dataFixture) string { f.staged(); return "/api/data/restore/confirm" },
		"an undo": func(f *dataFixture) string {
			f.replaced()
			return "/api/data/restore/undo"
		},
	}
	for name, prepare := range confirm {
		t.Run(name, func(t *testing.T) {
			f := newDataFixture(t)
			if rec := f.post(prepare(f), ""); rec.Code != http.StatusNoContent {
				t.Fatalf("POST = %d %s", rec.Code, rec.Body)
			}
			if _, err := os.Stat(filepath.Join(f.dir, "restore-ready", "new", store.FileName)); err != nil {
				t.Errorf("nothing waits for the next start: %v", err)
			}
			if b := f.body(); b.Staged != nil || b.Previous != nil {
				t.Errorf("body = %+v, want nothing to confirm or undo", b)
			}
			const message = `"message":"Restarting to restore a backup."`
			refused := 0
			for _, rt := range Routes(Deps{}) {
				if rt.Method == http.MethodGet || slices.Contains(writesNoData, rt.OperationID) {
					continue
				}
				refused++
				path := strings.NewReplacer("{id}", store.NewID(), "{fileId}", store.NewID(), "{name}", "x", "{provider}", "brave").Replace(rt.Path)
				rec := callHandler(f.h, rt.Method, path, "{}")
				if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"error":"restore_pending"`) ||
					!strings.Contains(rec.Body.String(), message) {
					t.Errorf("%s %s = %d %s, want restore_pending", rt.Method, path, rec.Code, rec.Body)
				}
			}
			if refused < 30 {
				t.Errorf("only %d routes write data", refused)
			}
			if err := f.jobs.Start(datajob.Import, nil); err != datajob.ErrSealed {
				t.Errorf("a job = %v, want ErrSealed", err)
			}
			if rec := callWith(f.h, http.MethodGet, "/api/version", issueUI(t, f.h)); rec.Code != http.StatusOK {
				t.Errorf("GET /api/version = %d, want it answered", rec.Code)
			}
		})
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
