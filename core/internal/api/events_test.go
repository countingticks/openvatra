package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/store"
)

const testKeepalive = 50 * time.Millisecond

// storeLog opens a real SQLite log in a temporary folder.
func storeLog(t *testing.T) event.Log {
	t.Helper()
	return storeLogWithBuffer(t, 64)
}

// storeLogWithBuffer is storeLog with a chosen bus buffer per subscriber.
func storeLogWithBuffer(t *testing.T, buffer int) event.Log {
	t.Helper()
	db, err := store.Open(t.TempDir(), event.NewBus(buffer))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db.Log()
}

func appendConfig(t *testing.T, log event.Log, stream string, n int) {
	t.Helper()
	payloads := make([]event.Payload, n)
	for i := range payloads {
		payloads[i] = event.ConfigChanged{Section: "models", Rev: i + 1}
	}
	if _, err := log.Append(context.Background(), stream, payloads...); err != nil {
		t.Fatal(err)
	}
}

func publishModels(log event.Log) {
	log.Publish("system", event.ModelState{Models: json.RawMessage(`[{"id":"a"}]`)})
}

func eventsServer(t *testing.T, log event.Log) *httptest.Server {
	t.Helper()
	return eventsServerWith(t, log, nil)
}

// eventsServerWith is eventsServer with the answers streaming now coming from partials.
func eventsServerWith(t *testing.T, log event.Log, partials func(event.Filter) []event.Event) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(eventsHandler(log, partials, testKeepalive))
	t.Cleanup(srv.Close)
	return srv
}

// openStream connects to srv with query and returns its frames as they arrive, the lines of each joined by "|".
// Keepalives are dropped unless keepalives is true. The channel closes when the response ends.
func openStream(t *testing.T, srv *httptest.Server, query string, keepalives bool) <-chan string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/?"+query, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("status %d, Content-Type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	out := make(chan string, 2048)
	go func() {
		defer close(out)
		sc := bufio.NewScanner(resp.Body)
		var lines []string
		for sc.Scan() {
			if sc.Text() != "" {
				lines = append(lines, sc.Text())
				continue
			}
			frame := strings.Join(lines, "|")
			lines = nil
			if frame == ": keepalive" && !keepalives {
				continue
			}
			out <- frame
		}
	}()
	return out
}

func nextEvent(t *testing.T, events <-chan string) string {
	t.Helper()
	select {
	case e, ok := <-events:
		if !ok {
			t.Fatal("stream ended")
		}
		return e
	case <-time.After(2 * time.Second):
		t.Fatal("no event")
		return ""
	}
}

func expectNoEvent(t *testing.T, events <-chan string) {
	t.Helper()
	select {
	case e := <-events:
		t.Fatalf("unexpected event %q", e)
	case <-time.After(300 * time.Millisecond):
	}
}

func expectEnd(t *testing.T, events <-chan string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case e, ok := <-events:
			if !ok {
				return
			}
			t.Fatalf("unexpected event %q before the end", e)
		case <-deadline:
			t.Fatal("stream did not end")
		}
	}
}

func helloFrame(id string, head int64, reset bool) string {
	return fmt.Sprintf(`event: hello|data: {"log":%q,"head":%d,"reset":%t}`, id, head, reset)
}

// logEvent splits a log event frame into its "id:" value ("" when absent) and its envelope.
func logEvent(t *testing.T, frame string) (string, event.Event) {
	t.Helper()
	id := ""
	data, ok := strings.CutPrefix(frame, "data: ")
	if !ok {
		var rest string
		id, rest, _ = strings.Cut(strings.TrimPrefix(frame, "id: "), "|")
		if data, ok = strings.CutPrefix(rest, "data: "); !ok || !strings.HasPrefix(frame, "id: ") {
			t.Fatalf("not a log event: %q", frame)
		}
	}
	var e event.Event
	if err := json.Unmarshal([]byte(data), &e); err != nil {
		t.Fatalf("frame %q: %v", frame, err)
	}
	return id, e
}

// expectSeqs reads durable frames until it has seen seq to, and fails unless they are from+1…to, once each, in order.
func expectSeqs(t *testing.T, events <-chan string, from, to int64) {
	t.Helper()
	for want := from + 1; want <= to; want++ {
		id, e := logEvent(t, nextEvent(t, events))
		if e.Seq != want || id != strconv.FormatInt(want, 10) {
			t.Fatalf("got id %q seq %d, want %d", id, e.Seq, want)
		}
	}
}

func expectRetained(t *testing.T, events <-chan string) {
	t.Helper()
	id, e := logEvent(t, nextEvent(t, events))
	if id != "" || e.Seq != 0 || e.Type != "model.state" || e.Stream != "system" || string(e.Data) != `{"models":[{"id":"a"}]}` {
		t.Fatalf("retained frame: id %q, event %+v", id, e)
	}
}

func logInfo(t *testing.T, log event.Log) event.Info {
	t.Helper()
	info, err := log.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func TestEventsWithoutQueryStartLiveFromHead(t *testing.T) {
	log := storeLog(t)
	appendConfig(t, log, "system", 1)
	publishModels(log)
	events := openStream(t, eventsServer(t, log), "", false)

	info := logInfo(t, log)
	if info.ID == "" {
		t.Fatal("the store's log has no id")
	}
	if got := nextEvent(t, events); got != helloFrame(info.ID, 1, false) {
		t.Fatalf("hello = %q", got)
	}
	expectRetained(t, events)
	appendConfig(t, log, "system", 1)
	expectSeqs(t, events, 1, 2)
}

func TestEventsWritePartialsAfterRetainedValuesAndBeforeLiveEvents(t *testing.T) {
	log := storeLog(t)
	appendConfig(t, log, "system", 2)
	publishModels(log)
	var asked event.Filter
	partials := func(f event.Filter) []event.Event {
		asked = f
		return []event.Event{event.New("run:r1", event.MessagePartial{Text: "so far", N: 4}, time.Now())}
	}
	events := openStream(t, eventsServerWith(t, log, partials), "after=0", false)

	if got := nextEvent(t, events); got != helloFrame(logInfo(t, log).ID, 2, false) {
		t.Fatalf("hello = %q", got)
	}
	expectSeqs(t, events, 0, 2)
	expectRetained(t, events)
	id, e := logEvent(t, nextEvent(t, events))
	if id != "" || e.Seq != 0 || e.Type != "message.partial" || e.Stream != "run:r1" ||
		string(e.Data) != `{"text":"so far","reasoning":"","n":4}` {
		t.Fatalf("partial frame: id %q, event %+v", id, e)
	}
	if !asked.Match("system") {
		t.Errorf("partials got filter %+v, want the stream's (everything)", asked)
	}
	appendConfig(t, log, "system", 1)
	expectSeqs(t, events, 2, 3)
}

func TestEventsWithNilPartialsWriteNone(t *testing.T) {
	log := storeLog(t)
	publishModels(log)
	events := openStream(t, eventsServerWith(t, log, nil), "", false)

	if got := nextEvent(t, events); got != helloFrame(logInfo(t, log).ID, 0, false) {
		t.Fatalf("hello = %q", got)
	}
	expectRetained(t, events)
	appendConfig(t, log, "system", 1)
	expectSeqs(t, events, 0, 1)
}

func TestEventsCatchUpFromAfter(t *testing.T) {
	log := storeLog(t)
	appendConfig(t, log, "system", 3)
	publishModels(log)
	events := openStream(t, eventsServer(t, log), "after=1", false)

	if got := nextEvent(t, events); got != helloFrame(logInfo(t, log).ID, 3, false) {
		t.Fatalf("hello = %q", got)
	}
	expectSeqs(t, events, 1, 3)
	expectRetained(t, events)
	appendConfig(t, log, "system", 1)
	expectSeqs(t, events, 3, 4)
}

func TestEventsResetSkipsCatchUp(t *testing.T) {
	cases := []struct{ name, query string }{
		{"after past head", "after=9"},
		{"another log", "after=0&log=other"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			log := storeLog(t)
			appendConfig(t, log, "system", 3)
			publishModels(log)
			events := openStream(t, eventsServer(t, log), c.query, false)

			if got := nextEvent(t, events); got != helloFrame(logInfo(t, log).ID, 3, true) {
				t.Fatalf("hello = %q", got)
			}
			expectRetained(t, events) // straight after hello: no catch-up
			appendConfig(t, log, "system", 1)
			expectSeqs(t, events, 3, 4)
		})
	}
}

func TestEventsCatchUpAcrossPages(t *testing.T) {
	log := storeLog(t)
	appendConfig(t, log, "system", 1200)
	events := openStream(t, eventsServer(t, log), "after=0", false)

	nextEvent(t, events) // hello
	expectSeqs(t, events, 0, 1200)
	expectNoEvent(t, events)
}

func TestEventsTooFarBehindStartOver(t *testing.T) {
	log := storeLogWithBuffer(t, 8192)
	appendConfig(t, log, "system", 5001)
	srv := eventsServer(t, log)
	info := logInfo(t, log)

	near := openStream(t, srv, "after=1&log="+info.ID, false)
	if got := nextEvent(t, near); got != helloFrame(info.ID, 5001, false) {
		t.Fatalf("5,000 behind: hello = %q", got)
	}
	expectSeqs(t, near, 1, 5001)

	far := openStream(t, srv, "after=0&log="+info.ID, false)
	if got := nextEvent(t, far); got != helloFrame(info.ID, 5001, true) {
		t.Fatalf("5,001 behind: hello = %q", got)
	}
	appendConfig(t, log, "system", 1)
	expectSeqs(t, far, 5001, 5002) // straight after hello: no catch-up
}

func TestEventsAppendRacingTheAttachIsSentOnce(t *testing.T) {
	// Room for every append: while the handler catches up it does not drain its channel, and a full one would end
	// the stream (fell behind, tested on its own), which is not what this test is about.
	log := storeLogWithBuffer(t, 256)
	srv := eventsServer(t, log)
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 200; i++ {
			if _, err := log.Append(context.Background(), "system", event.ConfigChanged{Section: "models", Rev: i + 1}); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	events := openStream(t, srv, "after=0", false)

	nextEvent(t, events) // hello
	expectSeqs(t, events, 0, 200)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	expectNoEvent(t, events)
}

func TestEventsFilterByStream(t *testing.T) {
	log := storeLog(t)
	publishModels(log)
	events := openStream(t, eventsServer(t, log), "stream="+"chat:*", false)

	nextEvent(t, events) // hello
	appendConfig(t, log, "system", 1)
	appendConfig(t, log, "chat:a", 1)
	_, e := logEvent(t, nextEvent(t, events))
	if e.Stream != "chat:a" || e.Seq != 2 {
		t.Fatalf("first event after hello = %+v, want the chat:a append", e)
	}
	expectNoEvent(t, events)
}

func TestEventsRejectBadQueries(t *testing.T) {
	srv := eventsServer(t, storeLog(t))
	cases := []struct{ query, code string }{
		{"after=-1", "invalid_after"},
		{"after=x", "invalid_after"},
		{"after=", "invalid_after"},
		{"stream=bad%20name", "invalid_filter"},
	}
	for _, c := range cases {
		t.Run(c.query, func(t *testing.T) {
			resp, err := http.Get(srv.URL + "/?" + c.query)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var body struct {
				Error string `json:"error"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&body)
			if resp.StatusCode != http.StatusBadRequest || body.Error != c.code {
				t.Fatalf("status %d, error %q; want 400 %q", resp.StatusCode, body.Error, c.code)
			}
		})
	}
}

func TestEventsSendKeepalives(t *testing.T) {
	events := openStream(t, eventsServer(t, storeLog(t)), "", true)
	nextEvent(t, events) // hello
	select {
	case got := <-events:
		if got != ": keepalive" {
			t.Fatalf("frame = %q, want a keepalive", got)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("no keepalive within 200 ms")
	}
}

// fellBehindLog is a real log whose live channel the test closes, the way the bus does for a slow subscriber.
type fellBehindLog struct {
	event.Log
	live chan event.Event
}

func (l fellBehindLog) Subscribe(f event.Filter) ([]event.Event, <-chan event.Event, func()) {
	retained, _, cancel := l.Log.Subscribe(f)
	return retained, l.live, cancel
}

func TestEventsFellBehindEndsTheResponseAndAReconnectCatchesUp(t *testing.T) {
	log := storeLog(t)
	appendConfig(t, log, "system", 1)
	behind := fellBehindLog{Log: log, live: make(chan event.Event)}
	events := openStream(t, eventsServer(t, behind), "after=0", false)

	nextEvent(t, events) // hello
	id, _ := logEvent(t, nextEvent(t, events))
	close(behind.live)
	expectEnd(t, events)

	appendConfig(t, log, "system", 2)
	events = openStream(t, eventsServer(t, log), "after="+id, false)
	nextEvent(t, events) // hello
	expectSeqs(t, events, 1, 3)
}

// flushRecorder is a ResponseWriter that keeps what was written between flushes: each Flush sends the frames written
// since the last one, as one batch, on flushed.
type flushRecorder struct {
	mu      sync.Mutex
	header  http.Header
	buf     strings.Builder
	flushed chan []string
}

func newFlushRecorder() *flushRecorder {
	return &flushRecorder{header: http.Header{}, flushed: make(chan []string, 64)}
}

func (r *flushRecorder) Header() http.Header { return r.header }
func (r *flushRecorder) WriteHeader(int)     {}

func (r *flushRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.Write(p)
}

func (r *flushRecorder) Flush() {
	r.mu.Lock()
	defer r.mu.Unlock()
	var frames []string
	for _, f := range strings.Split(r.buf.String(), "\n\n") {
		if f != "" {
			frames = append(frames, strings.ReplaceAll(f, "\n", "|"))
		}
	}
	r.buf.Reset()
	r.flushed <- frames
}

func (r *flushRecorder) nextBatch(t *testing.T) []string {
	t.Helper()
	select {
	case b := <-r.flushed:
		return b
	case <-time.After(2 * time.Second):
		t.Fatal("no flush")
		return nil
	}
}

// deltaTexts is each frame's message.delta text and n.
func deltaTexts(t *testing.T, frames []string) []string {
	t.Helper()
	var out []string
	for _, f := range frames {
		_, e := logEvent(t, f)
		var d event.MessageDelta
		if e.Type != "message.delta" || json.Unmarshal(e.Data, &d) != nil {
			t.Fatalf("frame %q is not a message.delta", f)
		}
		out = append(out, fmt.Sprintf("%s %d", d.Text, d.N))
	}
	return out
}

func TestEventsWaitingOnTheStreamGoOutInOneFlush(t *testing.T) {
	log := storeLog(t)
	// Published while the handler writes its partials: all three wait in the channel when the live loop starts.
	partials := func(event.Filter) []event.Event {
		for n := 1; n <= 3; n++ {
			log.Publish("run:r1", event.MessageDelta{Text: fmt.Sprint("t", n), N: n})
		}
		return nil
	}
	rec := newFlushRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
		eventsHandler(log, partials, time.Hour)(rec, req)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	if hello := rec.nextBatch(t); len(hello) != 1 || !strings.HasPrefix(hello[0], "event: hello|") {
		t.Fatalf("first batch %q, want hello", hello)
	}
	if got, want := deltaTexts(t, rec.nextBatch(t)), []string{"t1 1", "t2 2", "t3 3"}; !slices.Equal(got, want) {
		t.Fatalf("waiting batch %q, want %q", got, want)
	}

	t.Run("an event that arrives alone is flushed alone", func(t *testing.T) {
		log.Publish("run:r1", event.MessageDelta{Text: "t4", N: 4})
		if got, want := deltaTexts(t, rec.nextBatch(t)), []string{"t4 4"}; !slices.Equal(got, want) {
			t.Fatalf("batch %q, want %q", got, want)
		}
	})
}

func TestEventsWithMemoryLog(t *testing.T) {
	log := event.MemoryLog(event.NewBus(16))
	publishModels(log)
	events := openStream(t, eventsServer(t, log), "", false)

	if got := nextEvent(t, events); got != `event: hello|data: {"log":"","head":0,"reset":false}` {
		t.Fatalf("hello = %q", got)
	}
	expectRetained(t, events)
}
