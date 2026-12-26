package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/api"
	"github.com/countingticks/openvatra/core/internal/attachments"
	"github.com/countingticks/openvatra/core/internal/chats"
	"github.com/countingticks/openvatra/core/internal/config"
	"github.com/countingticks/openvatra/core/internal/datajob"
	"github.com/countingticks/openvatra/core/internal/engine"
	"github.com/countingticks/openvatra/core/internal/engine/llamaserver"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/fit"
	"github.com/countingticks/openvatra/core/internal/host"
	"github.com/countingticks/openvatra/core/internal/hw"
	"github.com/countingticks/openvatra/core/internal/models"
	"github.com/countingticks/openvatra/core/internal/provider"
	"github.com/countingticks/openvatra/core/internal/provider/llamacpp"
	"github.com/countingticks/openvatra/core/internal/store"
)

// coreMainEnv makes the test binary act as core.exe: the launcher test starts it with --detach, and the launcher in
// turn starts it again as the host core.
const coreMainEnv = "OPENVATRA_CORE_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(coreMainEnv) == "1" {
		main() // exits
	}
	os.Exit(m.Run())
}

func TestWriteReadyIsOneJSONLine(t *testing.T) {
	var buf bytes.Buffer
	if err := writeReady(&buf, 53121, 4242); err != nil {
		t.Fatal(err)
	}

	var got struct {
		Event   string `json:"event"`
		Port    int    `json:"port"`
		PID     int    `json:"pid"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if got.Event != "ready" || got.Port != 53121 || got.PID != 4242 || got.Version != version {
		t.Fatalf("got %+v", got)
	}
	if bytes.Count(buf.Bytes(), []byte("\n")) != 1 {
		t.Fatalf("want exactly one line, got %q", buf.String())
	}
}

// startCore runs the real run() on a free port in a new data folder.
func startCore(t *testing.T) (host.Discovery, <-chan error) {
	t.Helper()
	return startCoreWith(t, []string{"--data-dir", t.TempDir()})
}

// startCoreWith runs the real run() with args, which must hold --data-dir, and returns what core publishes in
// core.json (polled for up to 5 s) and its exit channel.
func startCoreWith(t *testing.T, args []string) (host.Discovery, <-chan error) {
	t.Helper()
	i := slices.Index(args, "--data-dir")
	if i < 0 || i+1 >= len(args) {
		t.Fatal("startCoreWith needs --data-dir")
	}
	dir := args[i+1]
	done := make(chan error, 1)
	go func() { done <- run(args, io.Discard, io.Discard) }()
	d, err := pollDiscovery(dir, done)
	if err != nil {
		t.Fatal(err)
	}
	return d, done
}

// waitDiscovery polls dir's core.json for up to 5 s.
func waitDiscovery(t *testing.T, dir string) host.Discovery {
	t.Helper()
	d, err := pollDiscovery(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// pollDiscovery reads dir's core.json until it appears; exited, when given, ends the wait early if core stops first.
func pollDiscovery(dir string, exited <-chan error) (host.Discovery, error) {
	deadline := time.Now().Add(5 * time.Second)
	for {
		d, err := host.ReadDiscovery(dir)
		if err == nil {
			return d, nil
		}
		select {
		case runErr := <-exited:
			return d, fmt.Errorf("core exited before writing core.json: %v", runErr)
		default:
		}
		if time.Now().After(deadline) {
			return d, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// request sends one request to core with token and returns the status code.
func request(t *testing.T, method string, port int, path, token string) int {
	t.Helper()
	req, _ := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// requestJSON sends body (nil = none) as JSON to core with token, decodes the JSON answer into out (nil = skip) and
// returns the status code.
func requestJSON(t *testing.T, method string, port int, path, token string, body, out any) int {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), rd)
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("%s %s: %d, %v", method, path, resp.StatusCode, err)
		}
	}
	return resp.StatusCode
}

// shutdown sends POST /shutdown with token and fails the test unless core accepts it.
func shutdown(t *testing.T, port int, token string) {
	t.Helper()
	if code := request(t, http.MethodPost, port, "/shutdown", token); code != http.StatusAccepted {
		t.Fatalf("shutdown status = %d, want 202", code)
	}
}

func assertNoDiscovery(t *testing.T, dir string) {
	t.Helper()
	if _, err := host.ReadDiscovery(dir); !errors.Is(err, host.ErrNoDiscovery) {
		t.Fatalf("core.json is still there (read error: %v)", err)
	}
}

var hexToken = regexp.MustCompile(`^[0-9a-f]{64}$`)

func TestRunWritesCoreJSONWithItsOwnToken(t *testing.T) {
	dir := t.TempDir()
	llama, tesseract := t.TempDir(), t.TempDir()
	d, done := startCoreWith(t, []string{"--data-dir", dir, "--port", "0", "--llama-dir", llama,
		"--tesseract-dir", tesseract})
	port := d.Port
	exe, err := exePath()
	if err != nil {
		t.Fatal(err)
	}
	if d.PID != os.Getpid() || d.Port != port || d.API != 1 || d.Version != version || d.Exe != exe {
		t.Errorf("core.json = pid %d port %d api %d version %q exe %q; want pid %d port %d api 1 version %q exe %q",
			d.PID, d.Port, d.API, d.Version, d.Exe, os.Getpid(), port, version, exe)
	}
	if !hexToken.MatchString(d.Token) {
		t.Errorf("token is not 64 lowercase hex characters (length %d)", len(d.Token))
	}
	if want := []string{"--data-dir", dir, "--llama-dir", llama, "--tesseract-dir", tesseract}; !reflect.DeepEqual(d.Args, want) {
		t.Errorf("args = %v, want %v", d.Args, want)
	}
	shutdown(t, port, d.Token)
	waitExit(t, done)
	assertNoDiscovery(t, dir)
}

func TestRunNeverLogsItsToken(t *testing.T) {
	logDir := t.TempDir()
	t.Setenv(logDirEnv, logDir)
	d, done := startCoreWith(t, []string{"--data-dir", t.TempDir()})

	token := d.Token
	shutdown(t, d.Port, token)
	waitExit(t, done)
	log, err := os.ReadFile(filepath.Join(logDir, "core.log"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(log, []byte(token)) {
		t.Fatal("core.log contains the token")
	}
}

func TestHostArgs(t *testing.T) {
	want := []string{"--data-dir", "d", "--origin", "o"}
	cases := map[string]struct {
		args []string
		want []string
	}{
		"separate values": {
			[]string{"--data-dir", "d", "--port", "0", "--detach", "--parent-pid", "12", "--origin", "o"}, want},
		"= forms": {
			[]string{"--data-dir", "d", "--port=0", "--detach=true", "--parent-pid=12", "--origin", "o"}, want},
		"single dash": {
			[]string{"--data-dir", "d", "-port", "0", "-detach", "-parent-pid", "12", "--origin", "o"}, want},
		"single dash, = forms": {
			[]string{"--data-dir", "d", "-port=0", "-detach=false", "-parent-pid=12", "--origin", "o"}, want},
		"nil": {nil, []string{}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got := hostArgs(c.args)
			if got == nil || !reflect.DeepEqual(got, c.want) {
				t.Fatalf("hostArgs = %#v, want %#v", got, c.want)
			}
		})
	}
}

func TestModeFlagsAreExclusive(t *testing.T) {
	for _, pair := range [][2]string{{"--detach", "--stop"}, {"--openapi", "--stop"}, {"--openapi", "--detach"}} {
		err := run([]string{pair[0], pair[1], "--data-dir", t.TempDir()}, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), pair[0]) || !strings.Contains(err.Error(), pair[1]) {
			t.Errorf("%s %s: err = %v, want one naming both", pair[0], pair[1], err)
		}
	}
}

func TestDetachAndStopNeedADataFolder(t *testing.T) {
	for _, mode := range []string{"--detach", "--stop"} {
		err := run([]string{mode}, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "--data-dir") {
			t.Errorf("%s: err = %v, want one naming --data-dir", mode, err)
		}
	}
}

// shorten sets *v to d for the rest of the test.
func shorten(t *testing.T, v *time.Duration, d time.Duration) {
	t.Helper()
	old := *v
	*v = d
	t.Cleanup(func() { *v = old })
}

// stopToken is the token in the core.json files the --stop tests write.
const stopToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// writeStopTarget writes a core.json naming port and pid into a new data folder and returns the folder.
func writeStopTarget(t *testing.T, port, pid int) string {
	t.Helper()
	dir := t.TempDir()
	if err := host.WriteDiscovery(dir, host.Discovery{PID: pid, Port: port, Token: stopToken}); err != nil {
		t.Fatal(err)
	}
	return dir
}

// runStop runs core --stop on dir and returns its stderr and error, failing the test if stderr holds the token.
func runStop(t *testing.T, dir string) (string, error) {
	t.Helper()
	var stderr bytes.Buffer
	err := run([]string{"--stop", "--data-dir", dir}, io.Discard, &stderr)
	if strings.Contains(stderr.String(), stopToken) {
		t.Errorf("stderr contains the token: %q", stderr.String())
	}
	return stderr.String(), err
}

// serverPort is the port an httptest server listens on.
func serverPort(t *testing.T, srv *httptest.Server) int {
	t.Helper()
	port, err := strconv.Atoi(srv.URL[strings.LastIndex(srv.URL, ":")+1:])
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func TestStopWithoutACore(t *testing.T) {
	stderr, err := runStop(t, t.TempDir())
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if !strings.Contains(stderr, "no core is running") {
		t.Fatalf("stderr = %q, want it to say no core is running", stderr)
	}
}

func TestStopWithAStaleFileReturnsAtOnce(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	dir := writeStopTarget(t, port, os.Getpid()) // a live pid: waiting on it would time out

	start := time.Now()
	_, err = runStop(t, dir)
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("--stop took %v on a closed port, want no wait", took)
	}
}

func TestStopSendsTheTokenAndTreatsARefusalAsNoCore(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	dir := writeStopTarget(t, serverPort(t, srv), os.Getpid())

	if _, err := runStop(t, dir); err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if auth != "Bearer "+stopToken {
		t.Fatal("the request did not carry core.json's token")
	}
}

func TestStopWaitsOnAHungCoreAndFailsIfItStaysUp(t *testing.T) {
	shorten(t, &stopRequestTimeout, 100*time.Millisecond)
	shorten(t, &stopWait, 200*time.Millisecond)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) }) // runs first, so Close does not wait on the handler
	dir := writeStopTarget(t, serverPort(t, srv), os.Getpid())

	_, err := runStop(t, dir)
	if err == nil || !strings.Contains(err.Error(), strconv.Itoa(os.Getpid())) {
		t.Fatalf("err = %v, want one naming pid %d", err, os.Getpid())
	}
}

func TestDropFlagsKeepsFlagsItIsNotGiven(t *testing.T) {
	args := []string{"--data-dir", "d", "--port", "0", "--detach", "--parent-pid", "12", "--origin", "o"}
	got := dropFlags(args, []string{"detach"}, nil)
	want := []string{"--data-dir", "d", "--port", "0", "--parent-pid", "12", "--origin", "o"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("dropFlags = %v, want %v", got, want)
	}
}

func waitExit(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("core did not exit")
	}
}

// openStore opens the database of the core in dir, also while that core runs.
func openStore(t *testing.T, dir string) *store.Store {
	t.Helper()
	st, err := store.Open(dir, event.NewBus(64))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// seedOpenRun writes a chat whose only run has an input and no answer.
func seedOpenRun(t *testing.T, st *store.Store, temporary bool, files ...event.Attachment) (chatID, runID string) {
	t.Helper()
	chatID, runID = store.NewID(), store.NewID()
	add := func(stream string, ps ...event.Payload) {
		t.Helper()
		if _, err := st.Log().Append(context.Background(), stream, ps...); err != nil {
			t.Fatal(err)
		}
	}
	add("chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat", Temporary: temporary})
	add("run:"+runID, event.RunQueued{ChatID: chatID, Profile: "chat", Model: "m1", Origin: "user", RequestID: runID},
		event.InputReceived{ChatID: chatID, Text: "a secret plan", Attachments: files, RequestID: runID})
	return chatID, runID
}

func TestCoreDeletesTemporaryChatsWhenItStartsAndStops(t *testing.T) {
	logDir := t.TempDir()
	t.Setenv(logDirEnv, logDir)
	dir := t.TempDir()
	ctx := context.Background()

	st := openStore(t, dir)
	files := attachments.New(attachments.Config{Dir: filepath.Join(dir, "attachments"), Store: st})
	a, err := files.Put(ctx, attachments.Upload{Name: "notes.md", Data: []byte("# Notes")})
	if err != nil {
		t.Fatal(err)
	}
	left, leftRun := seedOpenRun(t, st, true, a)
	if err := files.Claim(ctx, left, []string{a.ID}); err != nil {
		t.Fatal(err)
	}
	ordinary, ordinaryRun := seedOpenRun(t, st, false)
	st.Close()

	d, done := startCoreWith(t, []string{"--data-dir", dir})
	if code := request(t, http.MethodGet, d.Port, "/api/chats/"+left, d.Token); code != http.StatusNotFound {
		t.Errorf("GET the temporary chat = %d, want 404", code)
	}
	if _, err := os.Stat(filepath.Join(dir, "attachments", left)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("its files' folder: %v, want it gone", err)
	}
	var run api.RunSnapshot
	if code := requestJSON(t, http.MethodGet, d.Port, "/api/runs/"+ordinaryRun, d.Token, nil, &run); code != http.StatusOK ||
		run.State != "interrupted" {
		t.Errorf("the ordinary chat's run = %d %+v, want it interrupted", code, run)
	}

	second := openStore(t, dir)
	atStop, _ := seedOpenRun(t, second, true)
	second.Close()
	if code := request(t, http.MethodGet, d.Port, "/api/chats/"+atStop, d.Token); code != http.StatusOK {
		t.Fatalf("GET the second temporary chat = %d, want 200", code)
	}
	shutdown(t, d.Port, d.Token)
	waitExit(t, done)

	after := openStore(t, dir)
	if ids, err := after.TemporaryChats(ctx); err != nil || len(ids) != 0 {
		t.Errorf("temporary chats after the stop = %q, %v, want none", ids, err)
	}
	if _, _, err := after.Chat(ctx, ordinary); err != nil {
		t.Errorf("the ordinary chat: %v, want it kept", err)
	}
	log, err := os.ReadFile(filepath.Join(logDir, "core.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(log, []byte(ordinaryRun)) || bytes.Contains(log, []byte(leftRun)) {
		t.Error("core.log should name the ordinary chat's run as interrupted, and not the temporary one's")
	}
	if bytes.Contains(log, []byte("secret")) {
		t.Error("core.log holds a chat's text")
	}
}

func TestCoreWritesABackup(t *testing.T) {
	dir, target := t.TempDir(), filepath.Join(t.TempDir(), "backup.zip")
	leftover := filepath.Join(dir, "backup-tmp") // of a core that was killed
	if err := os.Mkdir(leftover, 0o700); err != nil {
		t.Fatal(err)
	}
	d, done := startCoreWith(t, []string{"--data-dir", dir})
	if _, err := os.Stat(leftover); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the leftover copy: %v, want it gone", err)
	}
	if code := requestJSON(t, http.MethodPost, d.Port, "/api/data/backup", d.Token, map[string]string{"path": target},
		nil); code != http.StatusAccepted {
		t.Fatalf("POST = %d, want 202", code)
	}
	var body datajob.DataBody
	for deadline := time.Now().Add(10 * time.Second); body.Job == nil || body.Job.State == datajob.StateRunning; {
		if time.Now().After(deadline) {
			t.Fatal("the backup didn't end")
		}
		time.Sleep(10 * time.Millisecond)
		requestJSON(t, http.MethodGet, d.Port, "/api/data", d.Token, nil, &body)
	}
	if info, err := os.Stat(target); body.Job.State != datajob.StateDone || err != nil || info.Size() == 0 {
		t.Errorf("job = %+v, the file: %v", body.Job, err)
	}
	shutdown(t, d.Port, d.Token)
	waitExit(t, done)
}

// readyRestore puts a confirmed restore with the database file db into the data folder dir.
func readyRestore(t *testing.T, dir string, db []byte) {
	t.Helper()
	ready := filepath.Join(dir, "restore-ready", "new")
	for _, sub := range []string{"attachments", "prompts"} {
		if err := os.MkdirAll(filepath.Join(ready, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(ready, store.FileName), db, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCorePutsARestoreInPlaceAtItsStart(t *testing.T) {
	from := t.TempDir()
	st := openStore(t, from)
	theirs, _ := seedOpenRun(t, st, false)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := os.ReadFile(filepath.Join(from, store.FileName))
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		db       []byte
		restored bool
	}{
		"a whole backup":               {restored, true},
		"a database that doesn't open": {bytes.Repeat([]byte("not a database "), 1000), false},
		"a newer database":             {newerSchema(restored), false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			st := openStore(t, dir)
			mine, _ := seedOpenRun(t, st, false)
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
			readyRestore(t, dir, tc.db)
			if err := os.Mkdir(filepath.Join(dir, "restore-new"), 0o700); err != nil { // of a core that was killed
				t.Fatal(err)
			}
			d, done := startCoreWith(t, []string{"--data-dir", dir})
			want := map[string]int{mine: http.StatusOK, theirs: http.StatusNotFound}
			if tc.restored {
				want = map[string]int{mine: http.StatusNotFound, theirs: http.StatusOK}
			}
			for id, status := range want {
				if code := request(t, http.MethodGet, d.Port, "/api/chats/"+id, d.Token); code != status {
					t.Errorf("GET chat %s = %d, want %d (mine is %s)", id, code, status, mine)
				}
			}
			var body datajob.DataBody
			requestJSON(t, http.MethodGet, d.Port, "/api/data", d.Token, nil, &body)
			if tc.restored && (body.LastRestore != "done" || body.Previous == nil) ||
				!tc.restored && (body.LastRestore != "failed" || body.Previous != nil) {
				t.Errorf("GET /api/data = %+v", body)
			}
			for _, gone := range []string{"restore-new", "restore-ready"} {
				if _, err := os.Stat(filepath.Join(dir, gone)); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("%s: %v, want it gone", gone, err)
				}
			}
			if _, err := os.Stat(filepath.Join(dir, "before-restore", store.FileName)); err != nil {
				t.Errorf("what was replaced: %v", err)
			}
			shutdown(t, d.Port, d.Token)
			waitExit(t, done)
		})
	}
}

// newerSchema is a database file whose user_version, at byte 60 of its header, is 9999.
func newerSchema(db []byte) []byte {
	out := bytes.Clone(db)
	copy(out[60:], []byte{0, 0, 0x27, 0x0f})
	return out
}

func TestDeleteTemporaryChatsGoesOnAfterAFailure(t *testing.T) {
	ctx := context.Background()
	st := openStore(t, t.TempDir())
	dir := t.TempDir()
	files := attachments.New(attachments.Config{Dir: dir, Store: st})
	odd := "not-a-uuid" // Files.DeleteChat refuses it
	if _, err := st.Log().Append(ctx, "chat:"+odd, event.ChatCreated{Model: "m1", Profile: "chat", Temporary: true}); err != nil {
		t.Fatal(err)
	}
	next, _ := seedOpenRun(t, st, true)
	ordinary, _ := seedOpenRun(t, st, false)

	var forgotten []string
	err := deleteTemporaryChats(ctx, st, files, func(id string) { forgotten = append(forgotten, id) })
	if err == nil || !strings.Contains(err.Error(), odd) {
		t.Errorf("deleteTemporaryChats = %v, want the first chat's error", err)
	}
	if !slices.Equal(forgotten, []string{odd, next}) {
		t.Errorf("forgotten = %q, want both", forgotten)
	}
	if ids, err := st.TemporaryChats(ctx); err != nil || len(ids) != 0 {
		t.Errorf("temporary chats = %q, %v, want none", ids, err)
	}
	if _, _, err := st.Chat(ctx, ordinary); err != nil {
		t.Errorf("the ordinary chat: %v, want it kept", err)
	}
}

func TestLocalAPIFollowsTheSection(t *testing.T) {
	d, done := startCore(t)
	defer func() {
		shutdown(t, d.Port, d.Token)
		waitExit(t, done)
	}()

	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.Addr().(*net.TCPAddr).Port
	free.Close()

	put := func(enabled bool) {
		t.Helper()
		var cur struct {
			Rev int `json:"rev"`
		}
		if code := requestJSON(t, http.MethodGet, d.Port, "/api/config/api", d.Token, nil, &cur); code != http.StatusOK {
			t.Fatalf("GET /api/config/api = %d", code)
		}
		body := map[string]any{"rev": cur.Rev, "value": map[string]any{"enabled": enabled, "port": port}}
		if code := requestJSON(t, http.MethodPut, d.Port, "/api/config/api", d.Token, body, nil); code != http.StatusOK {
			t.Fatalf("PUT /api/config/api enabled %v = %d", enabled, code)
		}
	}

	put(true)
	var st api.LocalAPIStatus
	if code := requestJSON(t, http.MethodGet, d.Port, "/api/api", d.Token, nil, &st); code != http.StatusOK ||
		!st.Listening || st.Port != port {
		t.Fatalf("GET /api/api = %d %+v; want listening on %d", code, st, port)
	}
	var key api.LocalAPIKeyBody
	if code := requestJSON(t, http.MethodGet, d.Port, "/api/api/key", d.Token, nil, &key); code != http.StatusOK {
		t.Fatalf("GET /api/api/key = %d", code)
	}
	if code := request(t, http.MethodGet, port, "/v1/models", key.Key); code != http.StatusOK {
		t.Fatalf("GET /v1/models on the local port = %d; want 200", code)
	}

	put(false)
	if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second); err == nil {
		c.Close()
		t.Fatal("the local port still takes connections once the section is off")
	}
}

func TestRunStopsOnShutdownRequest(t *testing.T) {
	d, done := startCore(t)

	req, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/shutdown", d.Port), nil)
	req.Header.Set("Authorization", "Bearer "+d.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", resp.StatusCode)
	}
	waitExit(t, done)
}

func TestShutdownDoesNotWaitOnAConnectionWithoutARequest(t *testing.T) {
	d, done := startCore(t)
	// A spare connection, as Go's transport or Chromium's preconnect opens: Shutdown alone waits 5 s on it.
	spare, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", d.Port))
	if err != nil {
		t.Fatal(err)
	}
	defer spare.Close()

	shutdown(t, d.Port, d.Token)
	waitExit(t, done)
}

func TestModelArgs(t *testing.T) {
	c := llamacpp.LlamaCppSettings{Options: map[string]llamacpp.ModelOptions{"qwen": {Args: "--temp 0.7"}}}.Resolve("")
	got := modelArgs(c, "qwen")
	if want := []string{"--temp", "0.7"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %v, want %v", got, want)
	}
	if got := modelArgs(c, "other"); len(got) != 0 {
		t.Fatalf("a model without options got %v, want none", got)
	}
	// The list is a copy: writing into it must never change the config.
	got[1] = "x"
	if again := modelArgs(c, "qwen"); again[1] != "0.7" {
		t.Fatalf("config args changed: %v", again)
	}
}

// resolved builds the effective config for a test from the qwen model's argument text ("" = no options).
func resolved(qwenArgs string) llamacpp.Resolved {
	m := llamacpp.LlamaCppSettings{Options: map[string]llamacpp.ModelOptions{}}
	if qwenArgs != "" {
		m.Options["qwen"] = llamacpp.ModelOptions{Args: qwenArgs}
	}
	return m.Resolve("")
}

func TestRename(t *testing.T) {
	c := llamacpp.LlamaCppSettings{Options: map[string]llamacpp.ModelOptions{"a": {Name: "Mine"}, "b": {Args: "--jinja"}}}.Resolve("")
	got := rename(c, []models.Model{{ID: "a", Name: "Merged_Bf16"}, {ID: "b", Name: "B"}, {ID: "c", Name: "C"}})
	if got[0].Name != "Mine" || got[1].Name != "B" || got[2].Name != "C" {
		t.Fatalf("names = %q, %q, %q", got[0].Name, got[1].Name, got[2].Name)
	}
}

func TestSpecFor(t *testing.T) {
	m := models.Model{ID: "qwen", Kind: models.KindChat, Path: `D:\m\qwen.gguf`, MMProj: `D:\m\mmproj-qwen.gguf`,
		Shape: engine.Shape{FileBytes: 100, ProjectorBytes: 10, Layers: 4}}
	noProj := m.Shape
	noProj.ProjectorBytes = 0
	choice := &fit.Choice{Context: 32768, Placement: fit.PlaceLayers, Layers: 3}
	layers := engine.Placement{Kind: engine.PlaceLayers, Layers: 3}
	gpu12 := hw.Report{GPU: &hw.GPU{TotalBytes: 12 << 30}}
	cases := map[string]struct {
		c         llamacpp.Resolved
		m         models.Model
		embedding bool
		r         hw.Report
		want      engine.Spec
	}{
		"projector on by default": {resolved(""), m, false, gpu12,
			engine.Spec{Model: "qwen", Path: m.Path, Projector: m.MMProj, Context: 32768, Placement: layers, Shape: m.Shape, Speculative: "auto", UBatch: 1024}},
		"no-mmproj in args": {resolved("--no-mmproj"), m, false, gpu12,
			engine.Spec{Model: "qwen", Path: m.Path, Context: 32768, Placement: layers, Shape: noProj, Args: []string{"--no-mmproj"}, Speculative: "auto", UBatch: 1024}},
		"user's own args": {resolved("--temp 0.7"), m, false, gpu12,
			engine.Spec{Model: "qwen", Path: m.Path, Projector: m.MMProj, Context: 32768, Placement: layers, Shape: m.Shape, Args: []string{"--temp", "0.7"}, Speculative: "auto", UBatch: 1024}},
		"faster answers off": {llamacpp.LlamaCppSettings{Options: map[string]llamacpp.ModelOptions{"qwen": {Speculative: "off"}}}.Resolve(""), m, false, gpu12,
			engine.Spec{Model: "qwen", Path: m.Path, Projector: m.MMProj, Context: 32768, Placement: layers, Shape: m.Shape, Speculative: "off", UBatch: 1024}},
		"a 24 GiB GPU takes the biggest micro-batch": {resolved(""), m, false, hw.Report{GPU: &hw.GPU{TotalBytes: 24 << 30}},
			engine.Spec{Model: "qwen", Path: m.Path, Projector: m.MMProj, Context: 32768, Placement: layers, Shape: m.Shape, Speculative: "auto", UBatch: 2048}},
		"no GPU takes the smallest": {resolved(""), m, false, hw.Report{},
			engine.Spec{Model: "qwen", Path: m.Path, Projector: m.MMProj, Context: 32768, Placement: layers, Shape: m.Shape, Speculative: "auto", UBatch: 512}},
		"embedding has no context and no placement": {resolved(""), m, true, gpu12,
			engine.Spec{Model: "qwen", Path: m.Path, Embedding: true}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := specFor(tc.c, tc.m, tc.embedding, choice, tc.r)
			if len(got.Args) == 0 {
				got.Args = nil // no user args: empty and nil mean the same
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("spec = %+v, want %+v", got, tc.want)
			}
		})
	}
	t.Run("the choice's cache pair", func(t *testing.T) {
		paired := *choice
		paired.CacheK, paired.CacheV = "q8_0", "q4_0"
		if got := specFor(resolved(""), m, false, &paired, gpu12); got.CacheK != "q8_0" || got.CacheV != "q4_0" {
			t.Fatalf("spec = %+v, want q8_0/q4_0", got)
		}
	})
}

// plain is a needsFor that answers the same whatever the spec.
func plain(needs fit.Needs) needsFor { return func(engine.Spec) fit.Needs { return needs } }

func TestChoiceFor(t *testing.T) {
	shape := engine.Shape{FileBytes: 1 << 30, ProjectorBytes: 1 << 20, Layers: 32, KVHeads: 8, KeyLen: 128, ValueLen: 128,
		MaxContext: 131072}
	chat := models.Model{ID: "qwen", Kind: models.KindChat, MMProj: "mmproj.gguf", Shape: shape}
	report := hw.Report{GPU: &hw.GPU{TotalBytes: 24 << 30}, RAMBytes: 64 << 30}
	// recording is a needs func that keeps every shape it is asked about and says everything is small.
	recording := func(shapes *[]engine.Shape) fit.Needs {
		return func(s engine.Spec) engine.Resources {
			*shapes = append(*shapes, s.Shape)
			return engine.Resources{VRAMBytes: 1 << 30, Known: true, Source: "estimate"}
		}
	}
	options := func(o llamacpp.ModelOptions) llamacpp.Resolved {
		return llamacpp.LlamaCppSettings{Options: map[string]llamacpp.ModelOptions{"qwen": o}}.Resolve("")
	}

	t.Run("an embedding model has none", func(t *testing.T) {
		var shapes []engine.Shape
		embed := models.Model{ID: "qwen", Kind: models.KindEmbedding, Shape: shape}
		if got := choiceFor(options(llamacpp.ModelOptions{}), embed, report, plain(recording(&shapes)), 0, "auto", "auto", false); got != nil {
			t.Fatalf("choice = %+v, want nil", got)
		}
	})
	t.Run("a projector that is off does not count", func(t *testing.T) {
		var shapes []engine.Shape
		if got := choiceFor(options(llamacpp.ModelOptions{Args: "--no-mmproj"}), chat, report, plain(recording(&shapes)), 0, "auto", "auto", false); got == nil {
			t.Fatal("choice = nil")
		}
		for _, s := range shapes {
			if s.ProjectorBytes != 0 {
				t.Fatalf("needs saw ProjectorBytes %d, want 0", s.ProjectorBytes)
			}
		}
		shapes = nil
		choiceFor(options(llamacpp.ModelOptions{}), chat, report, plain(recording(&shapes)), 0, "auto", "auto", false)
		if len(shapes) == 0 || shapes[0].ProjectorBytes != 1<<20 {
			t.Fatalf("with the projector on, needs saw %+v", shapes)
		}
	})
	t.Run("the stored context and placement reach the choice", func(t *testing.T) {
		var shapes []engine.Shape
		c := options(llamacpp.ModelOptions{Context: new(4096), Placement: "cpu"})
		got := chosen(c, chat, report, plain(recording(&shapes)), false)
		if got == nil || got.Context != 4096 || got.Placement != fit.PlaceCPU {
			t.Fatalf("choice = %+v, want 4096 on the CPU", got)
		}
	})
}

func TestFitModel(t *testing.T) {
	shape := engine.Shape{FileBytes: 1 << 30, Layers: 32, KVHeads: 8, KeyLen: 128, ValueLen: 128, MaxContext: 131072}
	found := []models.Model{
		{ID: "qwen", Kind: models.KindChat, Shape: shape},
		{ID: "nomic", Kind: models.KindEmbedding, Shape: shape},
	}
	report := hw.Report{GPU: &hw.GPU{TotalBytes: 24 << 30}, RAMBytes: 64 << 30}
	needs := func(engine.Spec) engine.Resources {
		return engine.Resources{VRAMBytes: 1 << 30, Known: true, Source: "estimate"}
	}
	stored := llamacpp.LlamaCppSettings{Options: map[string]llamacpp.ModelOptions{
		"qwen": {Context: new(4096), Placement: "gpu"},
	}}.Resolve("")

	t.Run("an embedding model is unknown", func(t *testing.T) {
		if _, err := fitModel(stored, found, "nomic", report, plain(needs), 0, "auto", "auto", false); !errors.Is(err, provider.ErrUnknownModel) {
			t.Fatalf("err = %v, want ErrUnknownModel", err)
		}
	})
	t.Run("a missing model is unknown", func(t *testing.T) {
		if _, err := fitModel(stored, found, "nope", report, plain(needs), 0, "auto", "auto", false); !errors.Is(err, provider.ErrUnknownModel) {
			t.Fatalf("err = %v, want ErrUnknownModel", err)
		}
	})
	t.Run("the query's placement and size override the stored ones", func(t *testing.T) {
		got, err := fitModel(stored, found, "qwen", report, plain(needs), 8192, fit.PlaceCPU, "auto", false)
		if err != nil || got.Placement != fit.PlaceCPU || got.Context != 8192 {
			t.Fatalf("choice = %+v, err = %v, want 8192 on the CPU", got, err)
		}
	})
}

func TestPlanModel(t *testing.T) {
	shape := engine.Shape{FileBytes: 1 << 30, Layers: 32, KVHeads: 8, KeyLen: 128, ValueLen: 128, MaxContext: 131072}
	incomplete := "Not a complete model: it holds 1 of 49 layers."
	found := []models.Model{
		{ID: "qwen", Path: "qwen.gguf", Kind: models.KindChat, Shape: shape},
		{ID: "nomic", Path: "nomic.gguf", Kind: models.KindEmbedding},
		{ID: "broken", Path: "broken.gguf", Kind: models.KindUnreadable, Error: incomplete},
		{ID: "junk", Path: "junk.gguf", Kind: models.KindUnreadable},
	}
	report := hw.Report{GPU: &hw.GPU{TotalBytes: 24 << 30}, RAMBytes: 64 << 30}
	needs := func(engine.Spec) engine.Resources {
		return engine.Resources{VRAMBytes: 1 << 30, Known: true, Source: "estimate"}
	}
	c := llamacpp.LlamaCppSettings{}.Resolve("")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	for _, tt := range []struct {
		name      string
		id        string
		embedding bool
		reason    string
	}{
		{"an unreadable model is refused with its error", "broken", false, incomplete},
		{"an unreadable model without an error says it can't be read", "junk", false, "This file can't be read"},
		{"an embedding model asked for chat", "nomic", false, "This file is not a chat model"},
		{"a chat model asked for embeddings", "qwen", true, "This file is not an embedding model"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			spec, err := planModel(c, found, tt.id, tt.embedding, report, plain(needs), logger, false)
			var refused *provider.RefusedError
			if !errors.As(err, &refused) || refused.Reason != tt.reason || refused.Model != tt.id || spec.Path != "" {
				t.Fatalf("spec %+v, err %v; want a RefusedError %q and no spec", spec, err, tt.reason)
			}
		})
	}
	t.Run("a chat model for chat gets a spec", func(t *testing.T) {
		spec, err := planModel(c, found, "qwen", false, report, plain(needs), logger, false)
		if err != nil || spec.Path != "qwen.gguf" || spec.Embedding || spec.Context == 0 {
			t.Fatalf("spec %+v, err %v", spec, err)
		}
	})
	t.Run("an embedding model for embeddings gets a spec", func(t *testing.T) {
		spec, err := planModel(c, found, "nomic", true, report, plain(needs), logger, false)
		if err != nil || spec.Path != "nomic.gguf" || !spec.Embedding {
			t.Fatalf("spec %+v, err %v", spec, err)
		}
	})
	t.Run("the prompt cache is sized from the RAM the model leaves", func(t *testing.T) {
		r := report
		r.RAMBytes = 16 << 30
		unknownNeeds := func(engine.Spec) engine.Resources { return engine.Resources{} }
		big := []models.Model{{ID: "big", Path: "big.gguf", Kind: models.KindChat, Shape: engine.Shape{FileBytes: 8 << 30,
			Layers: 32, KVHeads: 8, KeyLen: 128, ValueLen: 128, MaxContext: 131072}}}
		for _, tc := range []struct {
			name      string
			models    []models.Model
			id        string
			embedding bool
			needs     needsFor
			want      int
		}{
			{"known needs", found, "qwen", false, plain(needs), 2867},
			{"unknown needs use the file size", big, "big", false, plain(unknownNeeds), 819},
			{"an embedding model gets none", found, "nomic", true, plain(needs), 0},
		} {
			spec, err := planModel(c, tc.models, tc.id, tc.embedding, r, tc.needs, logger, false)
			if err != nil || spec.CacheRAMMiB != tc.want {
				t.Fatalf("%s: CacheRAMMiB = %d, err %v; want %d", tc.name, spec.CacheRAMMiB, err, tc.want)
			}
		}
	})
	t.Run("threads follow the performance cores when the CPU does the work", func(t *testing.T) {
		cpuNeeds := func(engine.Spec) engine.Resources {
			return engine.Resources{VRAMBytes: 40 << 30, Known: true, Source: "estimate"}
		}
		hybrid := report
		hybrid.CPU = hw.CPU{Cores: 14, PerformanceCores: 6}
		plain8 := report
		plain8.CPU = hw.CPU{Cores: 8}
		for _, tc := range []struct {
			name           string
			r              hw.Report
			needs          needsFor
			threads, batch int
		}{
			{"cpu on a hybrid CPU", hybrid, plain(cpuNeeds), 6, 14},
			{"gpu placement", hybrid, plain(needs), 0, 0},
			{"cpu on a CPU that isn't hybrid", plain8, plain(cpuNeeds), 0, 0},
		} {
			spec, err := planModel(c, found, "qwen", false, tc.r, tc.needs, logger, false)
			if err != nil || spec.Threads != tc.threads || spec.ThreadsBatch != tc.batch {
				t.Fatalf("%s: threads %d/%d (placement %+v), err %v; want %d/%d", tc.name, spec.Threads, spec.ThreadsBatch,
					spec.Placement, err, tc.threads, tc.batch)
			}
		}
	})
	t.Run("an unknown id is unknown", func(t *testing.T) {
		if _, err := planModel(c, found, "nope", false, report, plain(needs), logger, false); !errors.Is(err, provider.ErrUnknownModel) {
			t.Fatalf("err = %v, want ErrUnknownModel", err)
		}
	})
	t.Run("the KV cache steps down to keep the model on the GPU", func(t *testing.T) {
		// fit_test's kvHeavy: on 12 GiB it misses the GPU at q8_0/q8_0 and fits at either smaller pair.
		kvHeavy := []models.Model{{ID: "heavy", Path: "heavy.gguf", Kind: models.KindChat, Shape: engine.Shape{FileBytes: 7 << 30,
			Layers: 32, KVHeads: 32, KeyLen: 256, ValueLen: 256, MaxContext: 8192}}}
		gpu12 := hw.Report{GPU: &hw.GPU{TotalBytes: 12 << 30}, RAMBytes: 64 << 30}
		userArgs := llamacpp.LlamaCppSettings{Options: map[string]llamacpp.ModelOptions{"heavy": {Args: "-ctk q8_0"}}}.Resolve("")
		chosenCache := func(kv string) llamacpp.Resolved {
			return llamacpp.LlamaCppSettings{Options: map[string]llamacpp.ModelOptions{"heavy": {KVCache: kv}}}.Resolve("")
		}
		for _, tc := range []struct {
			name  string
			c     llamacpp.Resolved
			mixed bool
			kind  engine.PlaceKind
			k, v  string
		}{
			{"a chosen q8_0 never steps down", chosenCache("q8_0"), true, engine.PlaceLayers, "q8_0", "q8_0"},
			{"a chosen q4_0", chosenCache("q4_0"), true, engine.PlaceGPU, "q4_0", "q4_0"},
			{"mixed", c, true, engine.PlaceGPU, "q8_0", "q4_0"},
			{"not mixed", c, false, engine.PlaceGPU, "q4_0", "q4_0"},
			{"a user's -ctk turns stepping off", userArgs, true, engine.PlaceLayers, "q8_0", "q8_0"},
		} {
			spec, err := planModel(tc.c, kvHeavy, "heavy", false, gpu12, plain(llamaserver.New(nil, nil).Needs), logger, tc.mixed)
			if err != nil || spec.Placement.Kind != tc.kind || spec.CacheK != tc.k || spec.CacheV != tc.v {
				t.Fatalf("%s: placement %+v at %s/%s, err %v; want kind %v at %s/%s", tc.name, spec.Placement, spec.CacheK,
					spec.CacheV, err, tc.kind, tc.k, tc.v)
			}
		}
		headroom := 8192
		roomy := llamacpp.LlamaCppSettings{VRAMHeadroomMiB: &headroom, Options: map[string]llamacpp.ModelOptions{}}.Resolve("")
		spec, err := planModel(roomy, kvHeavy, "heavy", false, gpu12, plain(llamaserver.New(nil, nil).Needs), logger, true)
		if err != nil || spec.Placement.Kind == engine.PlaceGPU {
			t.Fatalf("with 8 GiB kept free: placement %+v, err %v, want not the GPU", spec.Placement, err)
		}
	})
}

func TestExpertsMargin(t *testing.T) {
	const mib = 1 << 20
	experts := engine.Spec{Placement: engine.Placement{Kind: engine.PlaceExperts}}
	embedding := experts
	embedding.Embedding = true
	live := hw.Report{GPU: &hw.GPU{FreeBytes: 3742 * mib, OwnBytes: 7000 * mib, Live: true}}
	notLive := hw.Report{GPU: &hw.GPU{FreeBytes: 3742 * mib}}
	cases := map[string]struct {
		spec  engine.Spec
		r     hw.Report
		want  int
		calls int
	}{
		"experts on a live GPU":  {experts, live, 1086, 1},
		"the GPU placement":      {engine.Spec{}, live, 0, 0},
		"an embedding spec":      {embedding, live, 0, 0},
		"a GPU that is not live": {experts, notLive, 384, 0},
		"no GPU":                 {experts, hw.Report{}, 384, 0},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			calls := 0
			got := expertsMargin(tc.spec, tc.r, 384, func() uint64 { calls++; return 11444 * mib })
			if got != tc.want || calls != tc.calls {
				t.Fatalf("margin = %d after %d calls, want %d after %d", got, calls, tc.want, tc.calls)
			}
		})
	}
}

func TestExpertsMarginFollowsTheHeadroom(t *testing.T) {
	experts := engine.Spec{Placement: engine.Placement{Kind: engine.PlaceExperts}}
	notLive := hw.Report{GPU: &hw.GPU{FreeBytes: 3742 << 20}}
	if got := expertsMargin(experts, notLive, 0, func() uint64 { t.Fatal("engineFree called"); return 0 }); got != 1 {
		t.Fatalf("margin = %d, want 1 for a headroom of 0", got)
	}
}

func TestDefaultHeadroomMatchesTheEngine(t *testing.T) {
	if llamacpp.DefaultVRAMHeadroomMiB != llamaserver.FitMarginMiB {
		t.Fatalf("default headroom = %d MiB, want the engine's %d", llamacpp.DefaultVRAMHeadroomMiB, llamaserver.FitMarginMiB)
	}
}

func TestKVPairs(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		kvCache string
		mixed   bool
		want    []fit.CachePair
	}{
		{"no args, mixed", nil, "auto", true, []fit.CachePair{{K: "q8_0", V: "q8_0"}, {K: "q8_0", V: "q4_0"}, {K: "q4_0", V: "q4_0"}}},
		{"no args, not mixed", nil, "auto", false, []fit.CachePair{{K: "q8_0", V: "q8_0"}, {K: "q4_0", V: "q4_0"}}},
		{"a user's -ctk", []string{"-ctk", "f16"}, "auto", true, nil},
		{"a user's --cache-type-v=", []string{"--cache-type-v=q4_0"}, "auto", true, nil},
		{"f16", nil, "f16", false, []fit.CachePair{{K: "f16", V: "f16"}}},
		{"f16, mixed", nil, "f16", true, []fit.CachePair{{K: "f16", V: "f16"}}},
		{"the args win over a chosen cache", []string{"-ctk", "q8_0"}, "q4_0", true, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := kvPairs(tt.args, tt.kvCache, tt.mixed); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("kvPairs = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRunModelFunc(t *testing.T) {
	unknown := func(context.Context, string) (provider.Model, error) {
		return provider.Model{}, fmt.Errorf("lookup: %w", provider.ErrUnknownModel)
	}
	listed := []models.Model{{ID: "broken", Kind: models.KindUnreadable, Error: "Not a complete model: it holds 1 of 49 layers."}}
	list := func() ([]models.Model, error) { return listed, nil }

	t.Run("an unreadable file on disk is refused with its reason", func(t *testing.T) {
		_, err := runModelFunc(unknown, list)(context.Background(), "broken")
		var refused *provider.RefusedError
		if !errors.As(err, &refused) || refused.Reason != listed[0].Error {
			t.Fatalf("err = %v, want a RefusedError", err)
		}
	})
	t.Run("an id not on disk stays unknown", func(t *testing.T) {
		if _, err := runModelFunc(unknown, list)(context.Background(), "gone"); !errors.Is(err, provider.ErrUnknownModel) {
			t.Fatalf("err = %v, want ErrUnknownModel", err)
		}
	})
	t.Run("a failing list leaves the lookup's answer", func(t *testing.T) {
		failing := func() ([]models.Model, error) { return nil, errors.New("disk gone") }
		if _, err := runModelFunc(unknown, failing)(context.Background(), "broken"); !errors.Is(err, provider.ErrUnknownModel) {
			t.Fatalf("err = %v, want ErrUnknownModel", err)
		}
	})
	t.Run("a model the lookup knows is returned without listing", func(t *testing.T) {
		found := func(_ context.Context, id string) (provider.Model, error) {
			return provider.Model{ID: id, Kind: provider.ModelChat, Context: 4096}, nil
		}
		listed := false
		got, err := runModelFunc(found, func() ([]models.Model, error) { listed = true; return nil, nil })(context.Background(), "qwen")
		if err != nil || got.ID != "qwen" || got.Context != 4096 || listed {
			t.Fatalf("got %+v, err %v, listed %v", got, err, listed)
		}
	})
}

func TestTestCatalogFlagFailsOnMissingOrInvalidFile(t *testing.T) {
	t.Setenv(logDirEnv, t.TempDir())
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte(`[{"id":"x"}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{filepath.Join(t.TempDir(), "missing.json"), bad} {
		args := []string{"--test-catalog", file, "--data-dir", t.TempDir()}
		if err := run(args, io.Discard, io.Discard); err == nil {
			t.Fatalf("run accepted test catalog %s", file)
		}
	}
}

func TestRunCreatesTheDataFolderAndDatabase(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	d, done := startCoreWith(t, []string{"--data-dir", dir, "--llama-dir", t.TempDir()})

	if _, err := os.Stat(filepath.Join(dir, "openvatra.db")); err != nil {
		t.Fatal("database not created:", err)
	}
	shutdown(t, d.Port, d.Token)
	waitExit(t, done)
}

func TestRunIgnoresTheOldTokenVariable(t *testing.T) {
	t.Setenv("OPENVATRA_CORE_TOKEN", "tok")
	d, done := startCore(t)

	if d.Token == "tok" || !hexToken.MatchString(d.Token) {
		t.Errorf("core.json token = %q, want 64 hex characters of its own", d.Token)
	}
	shutdown(t, d.Port, d.Token)
	waitExit(t, done)
}

func TestPlainRunWritesNothingToStdout(t *testing.T) {
	var out bytes.Buffer // read only after run returns, so no lock is needed
	dir := t.TempDir()
	done := make(chan error, 1)
	go func() { done <- run([]string{"--data-dir", dir}, &out, io.Discard) }()
	d := waitDiscovery(t, dir)
	shutdown(t, d.Port, d.Token)
	waitExit(t, done)

	if out.Len() != 0 {
		t.Fatalf("stdout = %q, want nothing", out.String())
	}
}

// A models row split by config.SplitModels must decode strictly into the owners' types: Register logs and falls back
// to the defaults otherwise, so this proves the section names and the JSON config writes match theirs.
func TestSplitModelsRowsRegisterIntact(t *testing.T) {
	cases := map[string]struct {
		old, engine, provider string
		providerRev           int // 2 when UpgradeOptions rewrote the split row
	}{
		"default row": {
			`{"llamaServerPath":null,"modelsDir":null,"embeddingModel":null,"idleUnloadMinutes":15,"options":{},"engine":"bundled"}`,
			`{"path":null,"build":"auto"}`,
			`{"modelsDir":null,"embeddingModel":null,"idleUnloadMinutes":15,"options":{}}`,
			1,
		},
		"full row": {
			`{"llamaServerPath":"C:\\llama\\llama-server.exe","modelsDir":"D:\\Models","embeddingModel":"nomic",` +
				`"idleUnloadMinutes":30,"options":{"a":{"args":"-c 4096"},"b":{}},"engine":"cuda"}`,
			`{"path":"C:\\llama\\llama-server.exe","build":"cuda"}`,
			`{"modelsDir":"D:\\Models","embeddingModel":"nomic","idleUnloadMinutes":30,"options":{"a":{"context":4096},"b":{}}}`,
			2,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			st, err := store.Open(t.TempDir(), event.NewBus(16))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			if _, err := st.ConfigPut(context.Background(), "models", 0, []byte(tc.old)); err != nil {
				t.Fatal(err)
			}
			var log bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&log, nil))
			if err := config.SplitModels(context.Background(), st, logger); err != nil {
				t.Fatal(err)
			}
			if err := llamacpp.UpgradeOptions(context.Background(), st, logger); err != nil {
				t.Fatal(err)
			}
			cfg := config.New(st, logger)
			registerSections(cfg, llamaserver.Env{}, "")
			for section, want := range map[string]struct {
				rev   int
				value string
			}{llamaserver.ID: {1, tc.engine}, llamacpp.ID: {tc.providerRev, tc.provider}} {
				e, err := cfg.Section(section)
				if err != nil {
					t.Fatal(err)
				}
				if e.Rev != want.rev || string(e.Value) != want.value {
					t.Errorf("%s = rev %d, %s; want rev %d, %s", section, e.Rev, e.Value, want.rev, want.value)
				}
			}
			if strings.Contains(log.String(), "level=ERROR") {
				t.Fatalf("log = %s", log.String())
			}
		})
	}
}

func TestModelKeyFuncIncludesTheEnginePath(t *testing.T) {
	resolve := func() llamacpp.Resolved { return llamacpp.DefaultSettings().Resolve("") }
	key := func(path string) string {
		return modelKeyFunc(resolve, func() llamaserver.Build { return llamaserver.Build{Path: path} })("m", false)
	}
	if key(`C:\engines\bundled\llama-server.exe`) == key(`C:\engines\b1-cuda\llama-server.exe`) {
		t.Fatal("two builds gave the same key")
	}
}

func TestFallbackReason(t *testing.T) {
	pinned := llamaserver.Build{Path: "pinned.exe", Kind: "cuda", Tag: "b2"}
	older := llamaserver.Build{Path: "older.exe", Kind: "cuda", Tag: "b1", Older: true}
	bundled := llamaserver.Build{Path: "bundled.exe", Kind: "bundled"}
	custom := llamaserver.Build{Path: "own.exe", Kind: "custom"}
	for _, tc := range []struct {
		name          string
		wanted, inUse llamaserver.Build
		want          string
	}{
		{"pinned CUDA wanted, bundled in use", pinned, bundled,
			"The fast engine didn't start, so the compatible one is used until you quit and reopen OpenVatra."},
		{"older CUDA wanted, bundled in use", older, bundled,
			"The previous fast engine didn't start, so the compatible one is used until the update finishes."},
		{"CUDA in use", pinned, pinned, ""},
		{"bundled wanted", bundled, bundled, ""},
		{"custom", custom, custom, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := fallbackReason(tc.wanted, tc.inUse); got != tc.want {
				t.Fatalf("fallbackReason = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNotifyOnModelSections(t *testing.T) {
	st, err := store.Open(t.TempDir(), event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := config.New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	registerSections(cfg, llamaserver.Env{}, "")
	put := func(section string) {
		t.Helper()
		e, err := cfg.Section(section)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cfg.Put(section, e.Rev, e.Value); err != nil {
			t.Fatal(err)
		}
	}

	calls := 0
	cancel := notifyOnModelSections(cfg, func() { calls++ }) // Put calls subscribers on its own goroutine
	for _, section := range []string{llamaserver.ID, llamacpp.ID} {
		before := calls
		put(section)
		if calls != before+1 {
			t.Errorf("a put of %s notified %d times, want once", section, calls-before)
		}
	}
	before := calls
	put(chats.ID)
	if calls != before {
		t.Errorf("a put of %s notified %d times, want none", chats.ID, calls-before)
	}

	cancel()
	before = calls
	put(llamacpp.ID)
	if calls != before {
		t.Errorf("a put after cancel notified %d times, want none", calls-before)
	}
}

// fakeTrimmer records each cutoff and returns counts in turn (0 once they run out).
type fakeTrimmer struct {
	t       *testing.T
	cutoffs chan time.Time
	counts  []int64
}

func (f *fakeTrimmer) TrimSystem(ctx context.Context, before time.Time) (int64, error) {
	if ctx.Err() != nil {
		f.t.Error("trim called after the context ended")
	}
	f.cutoffs <- before
	var n int64
	if len(f.counts) > 0 {
		n, f.counts = f.counts[0], f.counts[1:]
	}
	return n, nil
}

func TestTrimSystemEventsRunsAtOnceThenOnSchedule(t *testing.T) {
	now := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	f := &fakeTrimmer{t: t, cutoffs: make(chan time.Time, 1000), counts: []int64{3}}
	var log bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		trimSystemEvents(ctx, f, 10*time.Millisecond, func() time.Time { return now }, slog.New(slog.NewTextHandler(&log, nil)))
		close(done)
	}()

	next := func() time.Time {
		t.Helper()
		select {
		case c := <-f.cutoffs:
			return c
		case <-time.After(5 * time.Second):
			t.Fatal("no trim")
			return time.Time{}
		}
	}
	want := now.Add(-30 * 24 * time.Hour)
	if c := next(); !c.Equal(want) {
		t.Fatalf("first cutoff = %v, want %v", c, want)
	}
	if c := next(); !c.Equal(want) {
		t.Fatalf("second cutoff = %v, want %v", c, want)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("trim loop did not stop")
	}
	if got := log.String(); strings.Count(got, "trimmed old system events") != 1 || !strings.Contains(got, "count=3") {
		t.Fatalf("log = %q", got)
	}
}

// fakeCleaner sends on calls at each CleanPending and fails its first one.
type fakeCleaner struct {
	t     *testing.T
	calls chan struct{}
	n     int
}

func (f *fakeCleaner) CleanPending(ctx context.Context) error {
	if ctx.Err() != nil {
		f.t.Error("clean called after the context ended")
	}
	f.calls <- struct{}{}
	f.n++
	if f.n == 1 {
		return errors.New("disk busy")
	}
	return nil
}

func TestCleanAttachmentsRunsAtOnceThenOnSchedule(t *testing.T) {
	f := &fakeCleaner{t: t, calls: make(chan struct{}, 1000)}
	var log bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		cleanAttachments(ctx, f, 10*time.Millisecond, slog.New(slog.NewTextHandler(&log, nil)))
		close(done)
	}()

	for i := range 2 {
		select {
		case <-f.calls:
		case <-time.After(5 * time.Second):
			t.Fatalf("no call %d", i+1)
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("clean loop did not stop")
	}
	if got := log.String(); strings.Count(got, "clean attachments") != 1 || !strings.Contains(got, "disk busy") {
		t.Fatalf("log = %q", got)
	}
}

var update = flag.Bool("update", false, "rewrite api/openapi.json")

func TestRunRequiresADataFolder(t *testing.T) {
	err := run(nil, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "--data-dir") {
		t.Fatalf("err = %v, want one naming --data-dir", err)
	}
}

func TestRunExitsWithCode3WhenTheFolderIsLocked(t *testing.T) {
	dir := t.TempDir()
	lock, err := host.Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()

	err = run([]string{"--data-dir", dir}, io.Discard, io.Discard)
	if !errors.Is(err, host.ErrRunning) {
		t.Fatalf("err = %v, want host.ErrRunning", err)
	}
	if code := exitCode(err); code != 3 {
		t.Fatalf("exit code = %d, want 3", code)
	}
	for _, name := range []string{"core.json", "openvatra.db"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("%s exists after a refused start (stat error: %v)", name, err)
		}
	}
}

func TestExitCode(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"nil", nil, 0},
		{"running, wrapped", fmt.Errorf("start: %w", host.ErrRunning), 3},
		{"other", errors.New("x"), 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := exitCode(c.err); got != c.want {
				t.Fatalf("exitCode = %d, want %d", got, c.want)
			}
		})
	}
}

const openapiFile = "api/openapi.json"

func printOpenAPI(t *testing.T, args ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := run(append([]string{"--openapi"}, args...), &buf, io.Discard); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestOpenAPIIsCurrent(t *testing.T) {
	got := printOpenAPI(t)
	if *update {
		if err := os.MkdirAll(filepath.Dir(openapiFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(openapiFile, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(openapiFile)
	if err != nil {
		t.Fatalf("%v\nrun: go -C core test . -run TestOpenAPI -update", err)
	}
	norm := func(b []byte) string { return strings.ReplaceAll(string(b), "\r\n", "\n") }
	if norm(got) != norm(want) {
		t.Error("core/api/openapi.json is stale\nrun: go -C core test . -run TestOpenAPI -update")
	}
}

func TestOpenAPIOpensNothing(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	printOpenAPI(t, "--data-dir", data)
	if _, err := os.Stat(data); !os.IsNotExist(err) {
		t.Errorf("the data folder exists after --openapi (stat error: %v)", err)
	}
}

func TestOpenAPIOutputIsADocument(t *testing.T) {
	var doc struct {
		OpenAPI string `json:"openapi"`
		Info    struct {
			Version string `json:"version"`
		} `json:"info"`
	}
	if err := json.Unmarshal(printOpenAPI(t), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.OpenAPI != "3.1.0" || doc.Info.Version != version {
		t.Errorf("openapi %q, info.version %q", doc.OpenAPI, doc.Info.Version)
	}
}

func TestOriginFlag(t *testing.T) {
	for _, bad := range []string{"http://localhost:5173/app", "http://localhost:5173/", "http://localhost:5173?q",
		"http://localhost:5173#f", "localhost:5173", "null"} {
		err := run([]string{"--origin", bad}, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "--origin") {
			t.Fatalf("--origin %s: err = %v, want one naming --origin", bad, err)
		}
	}
	args := []string{"--origin", "http://localhost:5173", "--origin", "http://127.0.0.1:5173", "--openapi"}
	if err := run(args, io.Discard, io.Discard); err != nil {
		t.Fatalf("two valid --origin values: %v", err)
	}
}

func TestHFBaseFlagMustBeLoopback(t *testing.T) {
	err := run([]string{"--data-dir", t.TempDir(), "--hf-base", "https://example.com"}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "--hf-base") {
		t.Fatalf("err = %v, want one naming --hf-base", err)
	}
}

func TestSearchBaseFlagMustBeLoopback(t *testing.T) {
	for _, base := range []string{"https://example.com", "http://10.0.0.1:80", "http://127.0.0.1:1/x"} {
		t.Run(base, func(t *testing.T) {
			err := run([]string{"--data-dir", t.TempDir(), "--search-base", base}, io.Discard, io.Discard)
			if err == nil || !strings.Contains(err.Error(), "--search-base") {
				t.Fatalf("err = %v, want one naming --search-base", err)
			}
		})
	}
}

func TestBrowserSitesFlagMustNameLoopbackServers(t *testing.T) {
	for _, sites := range []string{"site.test", "site.test=10.0.0.1:80", "=127.0.0.1:80", "site.test=127.0.0.1:0",
		"site.test=127.0.0.1:80,"} {
		t.Run(sites, func(t *testing.T) {
			err := run([]string{"--data-dir", t.TempDir(), "--browser-sites", sites}, io.Discard, io.Discard)
			if err == nil || !strings.Contains(err.Error(), "--browser-sites") {
				t.Fatalf("err = %v, want one naming --browser-sites", err)
			}
		})
	}
}

func TestCoreRelaysTheBrowsersPages(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "the page") }))
	defer site.Close()
	d, done := startCoreWith(t, []string{"--data-dir", t.TempDir(),
		"--browser-sites", fmt.Sprintf("site.test=127.0.0.1:%d", serverPort(t, site))})
	var relay api.BrowserRelay
	if code := requestJSON(t, http.MethodPost, d.Port, "/api/browser/relay", d.Token, nil, &relay); code != http.StatusOK {
		t.Fatalf("POST /api/browser/relay = %d", code)
	}
	address := fmt.Sprintf("127.0.0.1:%d", relay.Port)
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true,
		Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: address, User: url.UserPassword("any", relay.Password)})}}
	resp, err := client.Get("http://site.test/")
	if err != nil {
		t.Fatal(err)
	}
	page, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || string(page) != "the page" {
		t.Errorf("the page = %d %q, %v", resp.StatusCode, page, err)
	}

	shutdown(t, d.Port, d.Token)
	waitExit(t, done)
	if c, err := net.DialTimeout("tcp", address, 5*time.Second); err == nil {
		c.Close()
		t.Error("the relay still takes connections after core stopped")
	}
}

func TestCoreAnswersTheSearchSetup(t *testing.T) {
	d, done := startCoreWith(t, []string{"--data-dir", t.TempDir(), "--search-base", "http://127.0.0.1:1"})
	req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/search", d.Port), nil)
	req.Header.Set("Authorization", "Bearer "+d.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	err = json.NewDecoder(resp.Body).Decode(&got)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d, decode %v", resp.StatusCode, err)
	}
	if got["provider"] != "duckduckgo" || got["keySet"] != false || got["searxngUrl"] != nil || got["ready"] != true {
		t.Errorf("GET /api/search = %v, want DuckDuckGo, ready, no URL, no key", got)
	}
	shutdown(t, d.Port, d.Token)
	waitExit(t, done)
}

// unknownNeeds knows nothing about any model.
func unknownNeeds(engine.Spec) engine.Resources { return engine.Resources{} }

func TestToProviderModels(t *testing.T) {
	found := []models.Model{
		{ID: "qwen", Kind: models.KindChat, MMProj: "mmproj.gguf"},
		{ID: "broken", Kind: models.KindUnreadable},
		{ID: "embed", Kind: models.KindEmbedding, MMProj: "mmproj.gguf"},
	}
	resolve := func(m llamacpp.LlamaCppSettings) llamacpp.Resolved { return m.Resolve("") }

	t.Run("a chat model with a projector has Vision", func(t *testing.T) {
		got := toProviderModels(resolve(llamacpp.LlamaCppSettings{}), found, hw.Report{}, plain(unknownNeeds), false, nil)
		// Nothing is known about the hardware, so the chat model loads at fit's default.
		if len(got) != 2 || !reflect.DeepEqual(got[0], provider.Model{ID: "qwen", Kind: provider.ModelChat, Vision: true, Context: fit.DefaultContext}) {
			t.Fatalf("models = %+v", got)
		}
	})
	t.Run("a chat model carries its thinking caps", func(t *testing.T) {
		withThinking := []models.Model{{ID: "gpt", Kind: models.KindChat, Thinking: models.Thinking{Mode: models.ThinkingAlways, Efforts: []string{"low", "medium", "xhigh"}}}}
		got := toProviderModels(resolve(llamacpp.LlamaCppSettings{}), withThinking, hw.Report{}, plain(unknownNeeds), false, nil)
		if len(got) != 1 || !reflect.DeepEqual(got[0].Thinking, provider.Thinking{Mode: provider.ThinkingAlways, Efforts: []string{"low", "medium", "xhigh"}}) {
			t.Fatalf("models = %+v", got)
		}
	})
	t.Run("a chat model's sampling defaults come through, the user's arguments over them", func(t *testing.T) {
		fp := func(v float64) *float64 { return &v }
		ip := func(v int) *int { return &v }
		qwen3 := models.ModelSampling{
			Thinking:   models.Sampling{Temperature: fp(0.6), TopK: ip(20), TopP: fp(0.95), MinP: fp(0)},
			NoThinking: models.Sampling{Temperature: fp(0.7), TopK: ip(20), TopP: fp(0.8), MinP: fp(0)},
		}
		run := func(args string) provider.ModelSampling {
			t.Helper()
			m := []models.Model{{ID: "q", Kind: models.KindChat, Sampling: qwen3}}
			got := toProviderModels(resolve(llamacpp.LlamaCppSettings{Options: map[string]llamacpp.ModelOptions{"q": {Args: args}}}), m, hw.Report{}, plain(unknownNeeds), false, nil)
			if len(got) != 1 {
				t.Fatalf("models = %+v", got)
			}
			return got[0].Sampling
		}
		if got := run(""); *got.Thinking.Temperature != 0.6 || *got.Thinking.TopK != 20 || *got.NoThinking.TopP != 0.8 || *got.NoThinking.MinP != 0 {
			t.Fatalf("no args: %+v", got)
		}
		got := run("--temp 0.5 --top-k 10")
		if *got.Thinking.Temperature != 0.5 || *got.NoThinking.Temperature != 0.5 || *got.Thinking.TopK != 10 || *got.NoThinking.TopK != 10 || *got.Thinking.TopP != 0.95 {
			t.Fatalf("--temp 0.5 --top-k 10: %+v", got)
		}
		if got := run("--temperature 0.4 --temp 0.3"); *got.Thinking.Temperature != 0.3 {
			t.Fatalf("twice: %+v", got)
		}
		for _, args := range []string{"--temp abc", "--temp"} {
			if got := run(args); *got.Thinking.Temperature != 0.6 || *got.NoThinking.Temperature != 0.7 {
				t.Fatalf("%q: %+v", args, got)
			}
		}
	})
	t.Run("an embedding model has no sampling", func(t *testing.T) {
		m := []models.Model{{ID: "e", Kind: models.KindEmbedding, Sampling: models.ModelSampling{Thinking: models.Sampling{Temperature: new(float64)}}}}
		got := toProviderModels(resolve(llamacpp.LlamaCppSettings{}), m, hw.Report{}, plain(unknownNeeds), false, nil)
		if len(got) != 1 || !reflect.DeepEqual(got[0].Sampling, provider.ModelSampling{}) {
			t.Fatalf("models = %+v", got)
		}
	})
	t.Run("--no-mmproj takes Vision away", func(t *testing.T) {
		got := toProviderModels(resolve(llamacpp.LlamaCppSettings{Options: map[string]llamacpp.ModelOptions{"qwen": {Args: "--no-mmproj"}}}), found, hw.Report{}, plain(unknownNeeds), false, nil)
		if got[0].Vision {
			t.Fatalf("models = %+v", got)
		}
	})
	t.Run("unreadable models are left out and embedding models have no Vision", func(t *testing.T) {
		got := toProviderModels(resolve(llamacpp.LlamaCppSettings{}), found, hw.Report{}, plain(unknownNeeds), false, nil)
		if len(got) != 2 || !reflect.DeepEqual(got[1], provider.Model{ID: "embed", Kind: provider.ModelEmbedding}) {
			t.Fatalf("models = %+v", got)
		}
	})
	t.Run("a loaded model has the context it was started with", func(t *testing.T) {
		loaded := func(id string) (engine.Spec, bool) { return engine.Spec{Model: id, Context: 12288}, id == "qwen" }
		got := toProviderModels(resolve(llamacpp.LlamaCppSettings{}), found, hw.Report{}, plain(unknownNeeds), false, loaded)
		if got[0].Context != 12288 {
			t.Fatalf("models = %+v, want a context of 12288", got)
		}
	})
}

// estimateOf is a needs func with a fixed estimate of vram bytes for every spec.
func estimateOf(vram int64) fit.Needs {
	return func(engine.Spec) engine.Resources {
		return engine.Resources{VRAMBytes: vram, Known: true, Source: "estimate"}
	}
}

func TestMeasuredNeeds(t *testing.T) {
	const gib = 1 << 30
	rows := []store.ModelFit{
		{FitPlace: store.FitPlace{Context: 8192, Placement: "gpu", Speculative: "off"}, Memory: true, VRAMBytes: 3 * gib, RAMBytes: 100, TokensPerSecond: 24},
		{FitPlace: store.FitPlace{Context: 16384, Placement: "gpu", Speculative: "off"}, TokensPerSecond: 12},
		{FitPlace: store.FitPlace{Context: 8192, Placement: "layers", Layers: 12, Speculative: "off"}, Memory: true, VRAMBytes: gib, RAMBytes: 2 * gib},
		{FitPlace: store.FitPlace{Context: 65536, Placement: "experts", Speculative: "off"}, Memory: true, VRAMBytes: gib, RAMBytes: 2 * gib, GPUExpertLayers: 16},
		{FitPlace: store.FitPlace{Context: 4096, Placement: "gpu", Speculative: "ngram"}, Memory: true, VRAMBytes: 2 * gib, TokensPerSecond: 40},
		{FitPlace: store.FitPlace{Context: 2048, Placement: "gpu", Speculative: "off", CacheK: "q4_0", CacheV: "q4_0"}, Memory: true, VRAMBytes: gib},
		{FitPlace: store.FitPlace{Context: 12288, Placement: "gpu", Speculative: "ngram"}, Memory: true, VRAMBytes: 2 * gib,
			Drafted: []float64{65, 65, 65, 65, 65}, Plain: []float64{76, 76, 76, 76, 76}},
		{FitPlace: store.FitPlace{Context: 6144, Placement: "gpu", Speculative: "ngram"}, TokensPerSecond: 30,
			Drafted: []float64{65, 65, 65, 65, 65}, Plain: []float64{76, 76, 76, 76, 76}},
	}
	needs := measuredNeeds(rows, estimateOf(5*gib))
	layers := func(n int) engine.Placement { return engine.Placement{Kind: engine.PlaceLayers, Layers: n} }
	cases := map[string]struct {
		spec engine.Spec
		want engine.Resources
	}{
		"a memory row": {engine.Spec{Context: 8192},
			engine.Resources{VRAMBytes: 3 * gib, RAMBytes: 100, Known: true, Source: "measured", TokensPerSecond: 24}},
		"a speed-only row keeps the estimate and adds the speed": {engine.Spec{Context: 16384},
			engine.Resources{VRAMBytes: 5 * gib, Known: true, Source: "estimate", TokensPerSecond: 12}},
		"layers 12": {engine.Spec{Context: 8192, Placement: layers(12)},
			engine.Resources{VRAMBytes: gib, RAMBytes: 2 * gib, Known: true, Source: "measured"}},
		"layers 20 is not answered by 12": {engine.Spec{Context: 8192, Placement: layers(20)},
			engine.Resources{VRAMBytes: 5 * gib, Known: true, Source: "estimate"}},
		"expert layers come with a memory row": {engine.Spec{Context: 65536, Placement: engine.Placement{Kind: engine.PlaceExperts}},
			engine.Resources{VRAMBytes: gib, RAMBytes: 2 * gib, Known: true, Source: "measured", GPUExpertLayers: 16}},
		"no row": {engine.Spec{Context: 32768},
			engine.Resources{VRAMBytes: 5 * gib, Known: true, Source: "estimate"}},
		"an ngram row is not used with speculation off": {engine.Spec{Context: 4096},
			engine.Resources{VRAMBytes: 5 * gib, Known: true, Source: "estimate"}},
		"an ngram row is used with speculation auto": {engine.Spec{Context: 4096, Speculative: "auto"},
			engine.Resources{VRAMBytes: 2 * gib, Known: true, Source: "measured", TokensPerSecond: 40}},
		"slower with drafts, on a memory row": {engine.Spec{Context: 12288, Speculative: "auto"},
			engine.Resources{VRAMBytes: 2 * gib, Known: true, Source: "measured", SpeculationSlower: true}},
		"slower with drafts, on a speed-only row": {engine.Spec{Context: 6144, Speculative: "auto"},
			engine.Resources{VRAMBytes: 5 * gib, Known: true, Source: "estimate", TokensPerSecond: 30, SpeculationSlower: true}},
		"a q4_0 row answers a q4_0 spec": {engine.Spec{Context: 2048, CacheK: "q4_0", CacheV: "q4_0"},
			engine.Resources{VRAMBytes: gib, Known: true, Source: "measured"}},
		"a q4_0 row does not answer a spec with no pair": {engine.Spec{Context: 2048},
			engine.Resources{VRAMBytes: 5 * gib, Known: true, Source: "estimate"}},
		"a row with no pair answers a spec with none": {engine.Spec{Context: 8192, CacheK: "", CacheV: ""},
			engine.Resources{VRAMBytes: 3 * gib, RAMBytes: 100, Known: true, Source: "measured", TokensPerSecond: 24}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := needs(tc.spec); got != tc.want {
				t.Fatalf("needs = %+v, want %+v", got, tc.want)
			}
		})
	}
	t.Run("a speed-only row on an unknown estimate stays unknown", func(t *testing.T) {
		got := measuredNeeds(rows, unknownNeeds)(engine.Spec{Context: 16384})
		if got != (engine.Resources{}) {
			t.Fatalf("needs = %+v, want nothing", got)
		}
	})
}

func TestMeasuredNeedsGivesTheEstimateTheModelsArgs(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	want := []string{"-ctk", "f16"}
	var seen [][]string
	var seenSpeculative []string
	var seenUBatch []int
	rec := func(s engine.Spec) engine.Resources {
		seen = append(seen, s.Args)
		seenSpeculative = append(seenSpeculative, s.Speculative)
		seenUBatch = append(seenUBatch, s.UBatch)
		return engine.Resources{}
	}
	path := filepath.Join(t.TempDir(), "m.gguf")
	if err := os.WriteFile(path, make([]byte, 10), 0o644); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.TempDir(), event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	cases := map[string]struct {
		rows *fitRows
		path string
	}{
		"no database":          {nil, ""},
		"unreadable file":      {newFitRows(db, nil), filepath.Join(t.TempDir(), "missing.gguf")},
		"a store with no rows": {newFitRows(db, nil), path},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			seen, seenSpeculative, seenUBatch = nil, nil, nil
			spec := engine.Spec{Model: "m", Path: c.path, Args: want, Speculative: "off"}
			spec.UBatch = 2048
			measuredNeedsFor(c.rows, rec, logger)(spec)(engine.Spec{Context: 8192})
			if len(seen) != 1 || !slices.Equal(seen[0], want) {
				t.Fatalf("the estimate saw args %v, want [%v]", seen, want)
			}
			if !slices.Equal(seenSpeculative, []string{"off"}) {
				t.Fatalf("the estimate saw speculative %q, want [off]", seenSpeculative)
			}
			if !slices.Equal(seenUBatch, []int{2048}) {
				t.Fatalf("the estimate saw UBatch %v, want [2048]", seenUBatch)
			}
		})
	}
}

// measuredFixture is a chat model with a real file, an empty store, and the report of a 24 GiB GPU.
type measuredFixture struct {
	engine string // the engine build the rows see; a test changes it to start a new build
	db     *store.Store
	rows   *fitRows
	m      models.Model
	report hw.Report
	needs  needsFor
}

func newMeasuredFixture(t *testing.T, estimate fit.Needs) *measuredFixture {
	t.Helper()
	db, err := store.Open(t.TempDir(), event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	path := filepath.Join(t.TempDir(), "qwen.gguf")
	if err := os.WriteFile(path, make([]byte, 1000), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &measuredFixture{
		engine: "bundled b1",
		db:     db,
		m:      models.Model{ID: "qwen", Kind: models.KindChat, Path: path, Shape: engine.Shape{FileBytes: 1000, MaxContext: 131072}},
		report: hw.Report{GPU: &hw.GPU{TotalBytes: 24 << 30}, RAMBytes: 64 << 30},
	}
	f.rows = newFitRows(db, func() string { return f.engine })
	f.needs = measuredNeedsFor(f.rows, estimate, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return f
}

func (f *measuredFixture) record(t *testing.T, c llamacpp.Resolved, m llamacpp.Measurement) {
	t.Helper()
	if rec := recordFunc(f.db, f.rows, slog.New(slog.NewTextHandler(io.Discard, nil))); rec == nil {
		t.Fatal("recordFunc is nil with a database")
	} else {
		rec(m)
	}
}

func TestCurrentChoice(t *testing.T) {
	f := newMeasuredFixture(t, estimateOf(1<<30))
	size := 200000
	tooLong := llamacpp.LlamaCppSettings{Options: map[string]llamacpp.ModelOptions{"qwen": {Context: &size}}}.Resolve("")
	// running answers the spec c starts at 16384 on the GPU, with Speculative as given.
	running := func(c llamacpp.Resolved, speculative string) func(string) (engine.Spec, bool) {
		spec := specFor(c, f.m, false, &fit.Choice{Context: 16384, Placement: fit.PlaceGPU}, f.report)
		spec.Speculative = speculative
		return func(id string) (engine.Spec, bool) { return spec, id == "qwen" }
	}
	cases := map[string]struct {
		c       llamacpp.Resolved
		loaded  func(string) (engine.Spec, bool)
		context int
		capped  bool
		off     bool
	}{
		"nothing loaded":             {c: resolved(""), context: 131072},
		"another model is loaded":    {c: resolved(""), loaded: func(string) (engine.Spec, bool) { return engine.Spec{}, false }, context: 131072},
		"loaded at 16384":            {c: resolved(""), loaded: running(resolved(""), "auto"), context: 16384},
		"started with drafts off":    {c: resolved(""), loaded: running(resolved(""), llamaserver.ModeOff), context: 16384, off: true},
		"the user's own speculation": {c: resolved("--spec-default"), loaded: running(resolved("--spec-default"), llamaserver.ModeOff), context: 16384},
		"a stored size too long":     {c: tooLong, loaded: running(tooLong, "auto"), context: 16384, capped: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := currentChoice(tc.c, f.m, f.report, f.needs, false, tc.loaded)
			if got == nil || got.Context != tc.context || got.Placement != fit.PlaceGPU || got.Fit != fit.FitFits ||
				got.Capped != tc.capped || got.SpeculativeOff != tc.off {
				t.Fatalf("choice = %+v, want the GPU at %d, capped %v, speculation off %v", got, tc.context, tc.capped, tc.off)
			}
		})
	}
	t.Run("an embedding model has none", func(t *testing.T) {
		m := models.Model{ID: "embed", Kind: models.KindEmbedding}
		if got := currentChoice(resolved(""), m, f.report, f.needs, false, nil); got != nil {
			t.Fatalf("choice = %+v, want nil", got)
		}
	})
}

func TestChoiceShowsTheCacheItRunsWith(t *testing.T) {
	f := newMeasuredFixture(t, estimateOf(1<<30))
	found := []models.Model{f.m}
	stored := llamacpp.LlamaCppSettings{Options: map[string]llamacpp.ModelOptions{"qwen": {KVCache: "q4_0"}}}.Resolve("")
	got, err := fitModel(stored, found, "qwen", f.report, f.needs, 0, "auto", "f16", false)
	if err != nil || got.CacheK != "f16" || got.CacheV != "f16" {
		t.Fatalf("asked for f16: cache = %s/%s, err = %v, want f16/f16", got.CacheK, got.CacheV, err)
	}
	args := resolved("-ctk f16")
	got, err = fitModel(args, found, "qwen", f.report, f.needs, 0, "auto", "auto", false)
	if err != nil || got.CacheK != "f16" || got.CacheV != "q8_0" {
		t.Fatalf("fitModel with -ctk f16: cache = %s/%s, err = %v, want f16/q8_0", got.CacheK, got.CacheV, err)
	}
	spec := specFor(args, f.m, false, &fit.Choice{Context: 16384, Placement: fit.PlaceGPU}, f.report)
	loaded := func(string) (engine.Spec, bool) { return spec, true }
	cur := currentChoice(args, f.m, f.report, f.needs, false, loaded)
	if cur == nil || cur.CacheK != "f16" || cur.CacheV != "q8_0" {
		t.Fatalf("currentChoice with -ctk f16: %+v, want f16/q8_0", cur)
	}
}

func TestAutoPrefersAMeasuredSizeThatFits(t *testing.T) {
	const gib = 1 << 30
	// The estimate says nothing from 32K up fits in 24 GiB; a real load at 32K used 10 GiB.
	estimate := func(s engine.Spec) engine.Resources {
		vram := int64(gib)
		if s.Context >= 32768 {
			vram = 100 * gib
		}
		return engine.Resources{VRAMBytes: vram, Known: true, Source: "estimate"}
	}
	f := newMeasuredFixture(t, estimate)
	c := resolved("")
	got := choiceFor(c, f.m, f.report, f.needs, 0, "auto", "auto", false)
	if got == nil || got.Context != 16384 || got.Source != "estimate" {
		t.Fatalf("before a load: choice = %+v, want 16K by estimate", got)
	}
	spec := specFor(c, f.m, false, &fit.Choice{Context: 32768, Placement: fit.PlaceGPU}, f.report)
	f.record(t, c, llamacpp.Measurement{Spec: spec, Memory: engine.Resources{VRAMBytes: 10 * gib, Known: true, Source: "measured"}})
	got = choiceFor(c, f.m, f.report, f.needs, 0, "auto", "auto", false)
	if got == nil || got.Context != 32768 || got.Placement != fit.PlaceGPU || got.Source != "measured" {
		t.Fatalf("after a load: choice = %+v, want gpu at 32K, measured", got)
	}
}

func TestFitAnswersMeasuredOnlyForTheSizeLoaded(t *testing.T) {
	f := newMeasuredFixture(t, estimateOf(1<<30))
	c := resolved("")
	spec := specFor(c, f.m, false, &fit.Choice{Context: 8192, Placement: fit.PlaceGPU}, f.report)
	f.record(t, c, llamacpp.Measurement{Spec: spec, Memory: engine.Resources{VRAMBytes: 2 << 30, Known: true, Source: "measured"}})
	f.record(t, c, llamacpp.Measurement{Spec: spec, TokensPerSecond: 24})
	found := []models.Model{f.m}

	got, err := fitModel(c, found, "qwen", f.report, f.needs, 8192, fit.PlaceGPU, "auto", false)
	if err != nil || got.Source != "measured" || got.TokensPerSecond != 24 || got.VRAMBytes != 2<<30 {
		t.Fatalf("the size loaded: choice = %+v, err = %v", got, err)
	}
	got, err = fitModel(c, found, "qwen", f.report, f.needs, 16384, fit.PlaceGPU, "auto", false)
	if err != nil || got.Source != "estimate" || got.TokensPerSecond != 0 {
		t.Fatalf("another size: choice = %+v, err = %v", got, err)
	}
}

func TestFitUsesOnlyTheModesRows(t *testing.T) {
	f := newMeasuredFixture(t, estimateOf(1<<30))
	c := resolved("")
	spec := specFor(c, f.m, false, &fit.Choice{Context: 8192, Placement: fit.PlaceGPU}, f.report)
	if spec.Speculative != "auto" {
		t.Fatalf("spec speculative = %q, want auto", spec.Speculative)
	}
	f.record(t, c, llamacpp.Measurement{Spec: spec, Memory: engine.Resources{VRAMBytes: 2 << 30, Known: true, Source: "measured"}})
	f.record(t, c, llamacpp.Measurement{Spec: spec, TokensPerSecond: 24, PlainTokensPerSecond: 20})
	found := []models.Model{f.m}

	got, err := fitModel(c, found, "qwen", f.report, f.needs, 8192, fit.PlaceGPU, "auto", false)
	if err != nil || got.Source != "measured" || got.TokensPerSecond != 24 || got.VRAMBytes != 2<<30 {
		t.Fatalf("Faster answers on: choice = %+v, err = %v", got, err)
	}
	off := llamacpp.LlamaCppSettings{Options: map[string]llamacpp.ModelOptions{"qwen": {Speculative: "off"}}}.Resolve("")
	got, err = fitModel(off, found, "qwen", f.report, f.needs, 8192, fit.PlaceGPU, "auto", false)
	if err != nil || got.Source != "estimate" || got.TokensPerSecond != 0 {
		t.Fatalf("Faster answers off: choice = %+v, err = %v", got, err)
	}
}

func TestMeasurementsStopCountingWhenTheModelChanges(t *testing.T) {
	f := newMeasuredFixture(t, estimateOf(1<<30))
	c := resolved("")
	spec := specFor(c, f.m, false, &fit.Choice{Context: 8192, Placement: fit.PlaceGPU}, f.report)
	f.record(t, c, llamacpp.Measurement{Spec: spec, Memory: engine.Resources{VRAMBytes: 2 << 30, Known: true, Source: "measured"}})
	f.record(t, c, llamacpp.Measurement{Spec: spec, TokensPerSecond: 24})

	if got := choiceFor(c, f.m, f.report, f.needs, 8192, fit.PlaceGPU, "auto", false); got.Source != "measured" || got.TokensPerSecond != 24 {
		t.Fatalf("a load and then an answer: choice = %+v, want one measured choice", got)
	}
	if got := choiceFor(resolved("--jinja"), f.m, f.report, f.needs, 8192, fit.PlaceGPU, "auto", false); got.Source != "estimate" {
		t.Fatalf("other args: choice = %+v, want an estimate", got)
	}
	// The file is rewritten with another size.
	if err := os.WriteFile(f.m.Path, make([]byte, 2000), 0o644); err != nil {
		t.Fatal(err)
	}
	f.m.Shape.FileBytes = 2000
	if got := choiceFor(c, f.m, f.report, f.needs, 8192, fit.PlaceGPU, "auto", false); got.Source != "estimate" || got.TokensPerSecond != 0 {
		t.Fatalf("another file: choice = %+v, want an estimate", got)
	}
}

func TestWithoutADatabaseNothingIsRecordedOrMeasured(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if recordFunc(nil, nil, logger) != nil {
		t.Fatal("recordFunc has a function without a database")
	}
	m := models.Model{ID: "qwen", Kind: models.KindChat, Shape: engine.Shape{FileBytes: 1000, MaxContext: 131072}}
	report := hw.Report{GPU: &hw.GPU{TotalBytes: 24 << 30}, RAMBytes: 64 << 30}
	needs := measuredNeedsFor(nil, estimateOf(1<<30), logger)
	if got := choiceFor(resolved(""), m, report, needs, 8192, fit.PlaceGPU, "auto", false); got.Source != "estimate" {
		t.Fatalf("choice = %+v, want an estimate", got)
	}
}

func TestVisionOf(t *testing.T) {
	proj := `D:\m\mmproj-qwen.gguf`
	for name, tc := range map[string]struct {
		args string
		m    models.Model
		want bool
	}{
		"chat model with a projector":    {m: models.Model{ID: "qwen", Kind: models.KindChat, MMProj: proj}, want: true},
		"projector turned off by args":   {args: "--no-mmproj", m: models.Model{ID: "qwen", Kind: models.KindChat, MMProj: proj}},
		"chat model without a projector": {m: models.Model{ID: "qwen", Kind: models.KindChat}},
		"embedding model with projector": {m: models.Model{ID: "qwen", Kind: models.KindEmbedding, MMProj: proj}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := visionOf(resolved(tc.args), tc.m); got != tc.want {
				t.Fatalf("visionOf = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPrepareEngines(t *testing.T) {
	writeExe := func(t *testing.T, dir string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "llama-server.exe"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	own := filepath.Join(t.TempDir(), "my-server.exe")
	tests := []struct {
		name       string
		s          llamaserver.LlamaServerSettings
		pinned     bool
		startErr   error
		wantStarts int
		wantOlder  bool // b1-cuda still there afterwards
		wantLog    string
	}{
		{"pinned present removes the older one", llamaserver.LlamaServerSettings{Build: "cuda"}, true, nil, 0, false, ""},
		{"pinned missing with cuda queues the update", llamaserver.LlamaServerSettings{Build: "cuda"}, false, nil, 1, true, "queued the CUDA update"},
		{"pinned missing with bundled does nothing", llamaserver.LlamaServerSettings{Build: "bundled"}, false, nil, 0, true, ""},
		{"custom path does nothing", llamaserver.LlamaServerSettings{Path: &own, Build: "cuda"}, false, nil, 0, true, ""},
		{"a refused start is logged", llamaserver.LlamaServerSettings{Build: "cuda"}, false, errors.New("busy"), 1, true, "could not queue the CUDA update"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			older := filepath.Join(dir, "b1-cuda")
			writeExe(t, older)
			if tt.pinned {
				writeExe(t, filepath.Join(dir, "b2-cuda"))
			}
			env := llamaserver.Env{EnginesDir: dir, Tag: "b2", NVIDIA: func() bool { return true },
				Older: func() string { return llamaserver.NewestOlder(dir, "b2") }}
			var log bytes.Buffer
			starts := 0
			prepareEngines(tt.s, env, func() error { starts++; return tt.startErr }, slog.New(slog.NewTextHandler(&log, nil)))
			if starts != tt.wantStarts {
				t.Errorf("startEngine called %d times, want %d", starts, tt.wantStarts)
			}
			if _, err := os.Stat(older); (err == nil) != tt.wantOlder {
				t.Errorf("b1-cuda exists = %v, want %v", err == nil, tt.wantOlder)
			}
			if !strings.Contains(log.String(), tt.wantLog) {
				t.Errorf("log = %q, want %q", log.String(), tt.wantLog)
			}
		})
	}
}

func TestEngineName(t *testing.T) {
	cases := map[string]struct {
		build llamaserver.Build
		want  string
	}{
		"cuda":    {llamaserver.Build{Kind: "cuda", Tag: "b12994", Path: "c.exe"}, "cuda b12994"},
		"custom":  {llamaserver.Build{Kind: "custom", Path: `D:\ls\llama-server.exe`}, `custom D:\ls\llama-server.exe`},
		"bundled": {llamaserver.Build{Kind: "bundled", Path: "b.exe"}, "bundled b9000"},
		"none":    {llamaserver.Build{}, ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if got := engineName(c.build, "b9000"); got != c.want {
				t.Fatalf("engineName = %q, want %q", got, c.want)
			}
		})
	}
}

// sampleSlowSpeculation records five drafted answers at 65 and five plain ones at 76 tokens per second on c's spec
// at 8192 on the GPU, and returns that spec.
func sampleSlowSpeculation(t *testing.T, f *measuredFixture, c llamacpp.Resolved) engine.Spec {
	t.Helper()
	spec := specFor(c, f.m, false, &fit.Choice{Context: 8192, Placement: fit.PlaceGPU}, f.report)
	f.record(t, c, llamacpp.Measurement{Spec: spec, Memory: engine.Resources{VRAMBytes: 2 << 30, Known: true, Source: "measured"}})
	for range 5 {
		f.record(t, c, llamacpp.Measurement{Spec: spec, SampleTokensPerSecond: 65, Drafted: true})
		f.record(t, c, llamacpp.Measurement{Spec: spec, SampleTokensPerSecond: 76})
	}
	return spec
}

func TestSlowSpeculationLoadsWithoutIt(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	withOptions := func(size int, o llamacpp.ModelOptions) llamacpp.Resolved {
		o.Context, o.Placement = &size, fit.PlaceGPU
		return llamacpp.LlamaCppSettings{Options: map[string]llamacpp.ModelOptions{"qwen": o}}.Resolve("")
	}
	cases := map[string]struct {
		options     llamacpp.ModelOptions
		samples     llamacpp.ModelOptions // what the samples were recorded under
		context     int
		engineAfter string
		wantOff     bool
		wantSpec    string
	}{
		"slower with drafts": {options: llamacpp.ModelOptions{}, samples: llamacpp.ModelOptions{}, context: 8192, wantOff: true, wantSpec: "off"},
		"another size":       {options: llamacpp.ModelOptions{}, samples: llamacpp.ModelOptions{}, context: 16384, wantSpec: "auto"},
		"the user's own speculation": {options: llamacpp.ModelOptions{Args: "--spec-type ngram-simple"}, samples: llamacpp.ModelOptions{Args: "--spec-type ngram-simple"}, context: 8192,
			wantSpec: "auto"},
		"the user's off":       {options: llamacpp.ModelOptions{Speculative: "off"}, context: 8192, wantSpec: "off"},
		"another engine build": {options: llamacpp.ModelOptions{}, samples: llamacpp.ModelOptions{}, context: 8192, engineAfter: "cuda b2", wantSpec: "auto"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newMeasuredFixture(t, estimateOf(1<<30))
			c := withOptions(tc.context, tc.options)
			sampleSlowSpeculation(t, f, withOptions(8192, tc.samples))
			if tc.engineAfter != "" {
				f.engine = tc.engineAfter
				f.rows.Invalidate()
			}
			got, err := fitModel(c, []models.Model{f.m}, "qwen", f.report, f.needs, tc.context, fit.PlaceGPU, "auto", false)
			if err != nil || got.SpeculativeOff != tc.wantOff {
				t.Fatalf("choice = %+v, %v; want SpeculativeOff %v", got, err, tc.wantOff)
			}
			spec, err := planModel(c, []models.Model{f.m}, "qwen", false, f.report, f.needs, logger, false)
			if err != nil || spec.Speculative != tc.wantSpec {
				t.Fatalf("spec speculative = %q, %v; want %q", spec.Speculative, err, tc.wantSpec)
			}
		})
	}
}

func TestSlowSpeculationCollectsTooFewSamplesToTurnOff(t *testing.T) {
	f := newMeasuredFixture(t, estimateOf(1<<30))
	size := 8192
	c := llamacpp.LlamaCppSettings{Options: map[string]llamacpp.ModelOptions{
		"qwen": {Context: &size, Placement: fit.PlaceGPU}}}.Resolve("")
	spec := specFor(c, f.m, false, &fit.Choice{Context: 8192, Placement: fit.PlaceGPU}, f.report)
	f.record(t, c, llamacpp.Measurement{Spec: spec, Memory: engine.Resources{VRAMBytes: 2 << 30, Known: true, Source: "measured"}})
	for range 4 {
		f.record(t, c, llamacpp.Measurement{Spec: spec, SampleTokensPerSecond: 65, Drafted: true})
	}
	for range 5 {
		f.record(t, c, llamacpp.Measurement{Spec: spec, SampleTokensPerSecond: 76})
	}
	got, err := fitModel(c, []models.Model{f.m}, "qwen", f.report, f.needs, 8192, fit.PlaceGPU, "auto", false)
	if err != nil || got.SpeculativeOff {
		t.Fatalf("choice = %+v, %v; want speculation on with four drafted samples", got, err)
	}
	planned, err := planModel(c, []models.Model{f.m}, "qwen", false, f.report, f.needs,
		slog.New(slog.NewTextHandler(io.Discard, nil)), false)
	if err != nil || planned.Speculative != "auto" {
		t.Fatalf("spec speculative = %q, %v; want auto", planned.Speculative, err)
	}
}

func TestSlowSpeculationChoiceReadsTheOffRowsSpeed(t *testing.T) {
	f := newMeasuredFixture(t, estimateOf(1<<30))
	c := resolved("")
	spec := sampleSlowSpeculation(t, f, c)
	off := spec
	off.Speculative = "off"
	f.record(t, c, llamacpp.Measurement{Spec: off, Memory: engine.Resources{VRAMBytes: 2 << 30, Known: true, Source: "measured"}})
	f.record(t, c, llamacpp.Measurement{Spec: off, TokensPerSecond: 80})
	got, err := fitModel(c, []models.Model{f.m}, "qwen", f.report, f.needs, 8192, fit.PlaceGPU, "auto", false)
	if err != nil || !got.SpeculativeOff || got.TokensPerSecond != 80 {
		t.Fatalf("choice = %+v, %v; want speculation off at 80 tokens per second", got, err)
	}
}
