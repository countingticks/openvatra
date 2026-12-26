package store

import (
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/countingticks/openvatra/core/internal/event"
)

type fakeProjector func(tx *sql.Tx, e event.Event) error

func (f fakeProjector) Apply(tx *sql.Tx, e event.Event) error { return f(tx, e) }

type notDurable struct{}

func (notDurable) EventType() event.Type {
	return event.Type{Name: "test.ephemeral", V: 1, Class: event.Ephemeral}
}

func changed(rev int) event.ConfigChanged { return event.ConfigChanged{Section: "models", Rev: rev} }

// embeddedMigrations is the embedded migration folder cut to the first n steps (all when n < 0) plus extra steps,
// named for open(dir, bus, fsys, "m").
func embeddedMigrations(t *testing.T, n int, extra ...string) fstest.MapFS {
	t.Helper()
	steps, err := load(embedded, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	if n >= 0 {
		steps = steps[:n]
	}
	return migrations(append(steps, extra...)...)
}

func panics(f func()) (did bool) {
	defer func() { did = recover() != nil }()
	f()
	return false
}

func TestEventsMigrationAppliesOnVersion3AndKeepsConfig(t *testing.T) {
	dir := t.TempDir()
	old, err := open(dir, event.NewBus(16), embeddedMigrations(t, 3), "m")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.writer().Exec(`INSERT INTO config (section, rev, value) VALUES ('models', 2, '{"a":1}')`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s, err := Open(dir, event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, _ := s.Version(); v != 24 {
		t.Fatalf("version = %d", v)
	}
	if rev, v, err := s.ConfigGet(ctx, "models"); err != nil || rev != 2 || string(v) != `{"a":1}` {
		t.Fatalf("config lost: %d, %q, %v", rev, v, err)
	}
	if info, err := s.Log().Info(ctx); err != nil || info.Head != 0 || info.ID == "" {
		t.Fatalf("info = %+v, %v", info, err)
	}
}

func TestAppendAssignsIncreasingSeqsAndFillsTheEnvelope(t *testing.T) {
	s, _ := newEventStore(t)
	log := s.Log()
	first, err := log.Append(ctx, "system", changed(1))
	if err != nil {
		t.Fatal(err)
	}
	second, err := log.Append(ctx, "system", changed(2))
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || len(second) != 1 || second[0].Seq <= first[0].Seq || first[0].Seq < 1 {
		t.Fatalf("seqs: %+v then %+v", first, second)
	}
	base := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	e := second[0]
	if e.Time != base.Add(2*time.Second).UnixMilli() || e.Stream != "system" || e.Type != "config.changed" ||
		e.V != 1 || string(e.Data) != `{"section":"models","rev":2}` {
		t.Fatalf("event = %+v (data %s)", e, e.Data)
	}
}

func TestSubscriberGetsEventsOnlyAfterAppendReturns(t *testing.T) {
	s, bus := newEventStore(t)
	_, ch, cancel := bus.Subscribe(event.Filter{})
	defer cancel()
	applied := 0
	s.AddProjector(fakeProjector(func(*sql.Tx, event.Event) error {
		applied++
		if len(ch) != 0 {
			t.Error("event published before commit")
		}
		return nil
	}))
	events, err := s.Log().Append(ctx, "system", changed(1), changed(2))
	if err != nil {
		t.Fatal(err)
	}
	if applied != 2 {
		t.Fatalf("projector ran %d times", applied)
	}
	for _, want := range events {
		if got := <-ch; got.Seq != want.Seq {
			t.Fatalf("got seq %d, want %d", got.Seq, want.Seq)
		}
	}
}

func TestFailingProjectorRollsTheAppendBack(t *testing.T) {
	s, bus := newEventStore(t)
	_, ch, cancel := bus.Subscribe(event.Filter{})
	defer cancel()
	boom := errors.New("boom")
	s.AddProjector(fakeProjector(func(*sql.Tx, event.Event) error { return boom }))
	if _, err := s.Log().Append(ctx, "system", changed(1)); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if got, err := s.Log().Read(ctx, 0, event.Filter{}, 10); err != nil || len(got) != 0 {
		t.Fatalf("read = %+v, %v", got, err)
	}
	if len(ch) != 0 {
		t.Fatal("event published")
	}
}

func TestReadFiltersAndPages(t *testing.T) {
	s, _ := newEventStore(t)
	log := s.Log()
	for _, stream := range []string{"system", "chat:a", "chat:b", "run:x", "system"} {
		if _, err := log.Append(ctx, stream, changed(1)); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name   string
		after  int64
		filter []string
		limit  int
		want   []int64
	}{
		{"everything", 0, nil, 10, []int64{1, 2, 3, 4, 5}},
		{"after", 3, nil, 10, []int64{4, 5}},
		{"exact", 0, []string{"system", "chat:b"}, 10, []int64{1, 3, 5}},
		{"kind", 0, []string{"chat:*"}, 10, []int64{2, 3}},
		{"kind and exact", 1, []string{"chat:*", "run:x"}, 10, []int64{2, 3, 4}},
		{"limit", 1, nil, 2, []int64{2, 3}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := log.Read(ctx, tt.after, event.Filter{Streams: tt.filter}, tt.limit)
			if err != nil {
				t.Fatal(err)
			}
			seqs := []int64{}
			for _, e := range got {
				seqs = append(seqs, e.Seq)
			}
			if len(seqs) != len(tt.want) {
				t.Fatalf("seqs = %v, want %v", seqs, tt.want)
			}
			for i := range seqs {
				if seqs[i] != tt.want[i] {
					t.Fatalf("seqs = %v, want %v", seqs, tt.want)
				}
			}
		})
	}
	got, _ := log.Read(ctx, 1, event.Filter{Streams: []string{"chat:a"}}, 1)
	if e := got[0]; e.Stream != "chat:a" || e.Type != "config.changed" || e.V != 1 || e.Class() != event.Durable ||
		string(e.Data) != `{"section":"models","rev":1}` {
		t.Fatalf("read back %+v", e)
	}
}

func TestWiringBugsPanic(t *testing.T) {
	s, _ := newEventStore(t)
	log := s.Log()
	for name, f := range map[string]func(){
		"limit 0":     func() { log.Read(ctx, 0, event.Filter{}, 0) },
		"limit 1001":  func() { log.Read(ctx, 0, event.Filter{}, 1001) },
		"not durable": func() { log.Append(ctx, "system", notDurable{}) },
	} {
		if !panics(f) {
			t.Errorf("%s did not panic", name)
		}
	}
}

func TestDeletedSeqIsNeverReusedAndHeadNeverDrops(t *testing.T) {
	s, _ := newEventStore(t)
	log := s.Log()
	for rev := 1; rev <= 3; rev++ {
		must(log.Append(ctx, "system", changed(rev)))
	}
	if _, err := s.writer().Exec("DELETE FROM events WHERE seq = 3"); err != nil {
		t.Fatal(err)
	}
	if info := must(log.Info(ctx)); info.Head != 3 {
		t.Fatalf("head after delete = %d", info.Head)
	}
	if got := must(log.Append(ctx, "system", changed(4))); got[0].Seq != 4 {
		t.Fatalf("seq = %d", got[0].Seq)
	}
	if info := must(log.Info(ctx)); info.Head != 4 {
		t.Fatalf("head = %d", info.Head)
	}
}

func TestLogIDIsRandomHexAndSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	id := must(s.Log().Info(ctx)).ID
	s.Close()
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(id) {
		t.Fatalf("id = %q", id)
	}
	s, err = Open(dir, event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if again := must(s.Log().Info(ctx)).ID; again != id {
		t.Fatalf("id changed: %q then %q", id, again)
	}
}

func TestReadOnlyStoreReadsButDoesNotWrite(t *testing.T) {
	dir := t.TempDir()
	newer, err := open(dir, event.NewBus(16), embeddedMigrations(t, -1, "CREATE TABLE z(x)"), "m")
	if err != nil {
		t.Fatal(err)
	}
	must(newer.Log().Append(ctx, "system", changed(1)))
	newer.Close()

	s, err := Open(dir, event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.ReadOnly() == nil {
		t.Fatal("expected read-only")
	}
	if _, err := s.Log().Append(ctx, "system", changed(2)); !errors.Is(err, event.ErrUnavailable) {
		t.Fatalf("append err = %v", err)
	}
	built := false
	if _, err := s.AppendStreams(ctx, func(int64) ([]Batch, error) { built = true; return nil, nil }); built ||
		!errors.Is(err, event.ErrUnavailable) {
		t.Fatalf("append streams: built %v, err %v", built, err)
	}
	if err := s.AppendQuiet(ctx, quietChat("a", 1, 2, 3)); !errors.Is(err, event.ErrUnavailable) {
		t.Fatalf("append quietly: %v", err)
	}
	if got, err := s.Log().Read(ctx, 0, event.Filter{}, 10); err != nil || len(got) != 1 {
		t.Fatalf("read = %+v, %v", got, err)
	}
	if info, err := s.Log().Info(ctx); err != nil || info.Head != 1 || info.ID == "" {
		t.Fatalf("info = %+v, %v", info, err)
	}
	if n, err := s.TrimSystem(ctx, time.Now()); n != 0 || !errors.Is(err, ErrReadOnly) {
		t.Fatalf("trim = %d, %v", n, err)
	}
}

func TestAppendOfNothingUsesNoSeq(t *testing.T) {
	s, _ := newEventStore(t)
	log := s.Log()
	got, err := log.Append(ctx, "system")
	if got != nil || err != nil {
		t.Fatalf("got %+v, %v", got, err)
	}
	if info := must(log.Info(ctx)); info.Head != 0 {
		t.Fatalf("head = %d", info.Head)
	}
	if e := must(log.Append(ctx, "system", changed(1))); e[0].Seq != 1 {
		t.Fatalf("seq = %d", e[0].Seq)
	}
}

// twoBatches builds a system batch and a chat:x batch and records the first seq it was given.
func twoBatches(got *int64) func(int64) ([]Batch, error) {
	return func(first int64) ([]Batch, error) {
		*got = first
		return []Batch{
			{Stream: "system", Payloads: []event.Payload{changed(1), changed(2)}},
			{Stream: "chat:x", Payloads: []event.Payload{changed(3)}},
		}, nil
	}
}

func TestAppendStreamsStoresBatchesWithConsecutiveSeqs(t *testing.T) {
	s, _ := newEventStore(t)
	var first int64
	events := must(s.AppendStreams(ctx, twoBatches(&first)))
	wantStreams := []string{"system", "system", "chat:x"}
	if first != 1 || len(events) != len(wantStreams) {
		t.Fatalf("first %d, events %+v", first, events)
	}
	stored := must(s.Log().Read(ctx, 0, event.Filter{}, 10))
	if len(stored) != len(events) {
		t.Fatalf("stored %+v", stored)
	}
	for i, e := range events {
		if e.Seq != first+int64(i) || e.Stream != wantStreams[i] || stored[i].Seq != e.Seq ||
			stored[i].Stream != e.Stream || string(stored[i].Data) != string(e.Data) {
			t.Fatalf("event %d = %+v, stored %+v", i, e, stored[i])
		}
	}
}

func TestAppendStreamsFirstIsTheHeadPlusOne(t *testing.T) {
	s, _ := newEventStore(t)
	log := s.Log()
	for rev := 1; rev <= 3; rev++ {
		must(log.Append(ctx, "system", changed(rev)))
	}
	var first int64
	if got := must(s.AppendStreams(ctx, twoBatches(&first))); first != 4 || got[0].Seq != 4 {
		t.Fatalf("after appends: first %d, events %+v", first, got)
	}
	if _, err := s.writer().Exec("DELETE FROM events WHERE seq >= 5"); err != nil {
		t.Fatal(err)
	}
	if got := must(s.AppendStreams(ctx, twoBatches(&first))); first != 7 || got[0].Seq != 7 {
		t.Fatalf("after a deleted tail: first %d, events %+v", first, got)
	}
}

func TestAppendStreamsPublishesAfterTheCallInSeqOrder(t *testing.T) {
	s, bus := newEventStore(t)
	_, ch, cancel := bus.Subscribe(event.Filter{})
	defer cancel()
	s.AddProjector(fakeProjector(func(*sql.Tx, event.Event) error {
		if len(ch) != 0 {
			t.Error("event published before commit")
		}
		return nil
	}))
	var first int64
	events := must(s.AppendStreams(ctx, twoBatches(&first)))
	for _, want := range events {
		if got := <-ch; got.Seq != want.Seq {
			t.Fatalf("got seq %d, want %d", got.Seq, want.Seq)
		}
	}
}

func TestAppendStreamsBuildErrorWritesNothing(t *testing.T) {
	s, _ := newEventStore(t)
	boom := errors.New("boom")
	got, err := s.AppendStreams(ctx, func(int64) ([]Batch, error) { return nil, boom })
	if got != nil || err != boom {
		t.Fatalf("got %+v, %v", got, err)
	}
	if info := must(s.Log().Info(ctx)); info.Head != 0 {
		t.Fatalf("head = %d", info.Head)
	}
}

func TestAppendStreamsProjectorErrorRollsBackEveryBatch(t *testing.T) {
	s, _ := newEventStore(t)
	boom := errors.New("boom")
	s.AddProjector(fakeProjector(func(_ *sql.Tx, e event.Event) error {
		if e.Stream == "chat:x" {
			return boom
		}
		return nil
	}))
	var first int64
	if _, err := s.AppendStreams(ctx, twoBatches(&first)); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if got := must(s.Log().Read(ctx, 0, event.Filter{}, 10)); len(got) != 0 {
		t.Fatalf("stored %+v", got)
	}
}

func TestAppendStreamsOfEmptyBatchesWritesNothing(t *testing.T) {
	s, _ := newEventStore(t)
	got, err := s.AppendStreams(ctx, func(int64) ([]Batch, error) {
		return []Batch{{Stream: "system"}, {Stream: "chat:x", Payloads: []event.Payload{}}}, nil
	})
	if got != nil || err != nil {
		t.Fatalf("got %+v, %v", got, err)
	}
	if info := must(s.Log().Info(ctx)); info.Head != 0 {
		t.Fatalf("head = %d", info.Head)
	}
}

// quietChat is a finished chat of one turn, asked and answered at those times.
func quietChat(chatID string, created, asked, answered int64) []TimedPayload {
	runID := "run:" + NewID()
	return []TimedPayload{
		{"chat:" + chatID, created, event.ChatCreated{Model: "m1", Profile: "chat"}},
		{"chat:" + chatID, created, event.ChatTitled{Title: "Sourdough", Source: "user"}},
		{runID, asked, event.RunQueued{ChatID: chatID, Profile: "chat", Model: "m1", Origin: "import", RequestID: "import:" + chatID}},
		{runID, asked, event.InputReceived{ChatID: chatID, Text: "How long does it rise?", RequestID: "import:" + chatID}},
		{runID, answered, answer(chatID, "Overnight in the fridge.", false)},
		{runID, answered, event.RunFinished{ChatID: chatID, State: "done"}},
	}
}

func TestAppendQuietKeepsTheTimesFillsTheViewsAndPublishesNothing(t *testing.T) {
	s, bus := newEventStore(t)
	_, ch, cancel := bus.Subscribe(event.Filter{})
	defer cancel()
	if err := s.AppendQuiet(ctx, quietChat("a", 1000, 2000, 3000)); err != nil {
		t.Fatal(err)
	}
	c := readChat(t, s, "a")
	if c.CreatedAt != 1000 || c.UpdatedAt != 3000 || c.Title != "Sourdough" || c.ActiveRun != "" || c.LastSeq != 6 {
		t.Errorf("chat = %+v, want it made at 1000, updated at 3000 and with no open run", c)
	}
	msgs, runs, _, err := s.Transcript(ctx, "a")
	if err != nil || len(msgs) != 2 || msgs[0].CreatedAt != 2000 || msgs[1].CreatedAt != 3000 {
		t.Errorf("messages = %+v, %v", msgs, err)
	}
	if len(runs) != 1 || runs[0].Origin != "import" || runs[0].State != "done" || runs[0].CreatedAt != 2000 || runs[0].FinishedAt != 3000 {
		t.Errorf("runs = %+v", runs)
	}
	var times []int64
	for i, e := range must(s.Log().Read(ctx, 0, event.Filter{}, 10)) {
		times = append(times, e.Time)
		if e.Seq != int64(i+1) {
			t.Errorf("event %d has seq %d", i, e.Seq)
		}
	}
	if want := []int64{1000, 1000, 2000, 2000, 3000, 3000}; !slices.Equal(times, want) {
		t.Errorf("event times = %v, want %v", times, want)
	}
	if got := hitIDs(search(t, s, "fridge")); !slices.Equal(got, []string{"a"}) {
		t.Errorf("search found %v", got)
	}
	// The bus delivers before an append returns, so an event of the import would come before this one.
	last := must(s.Log().Append(ctx, "system", event.ChatsImported{Count: 1}))
	if got := <-ch; got.Seq != last[0].Seq || got.Type != "chats.imported" {
		t.Errorf("published %+v, want only chats.imported", got)
	}
}

func TestAppendQuietErrorLeavesNoRow(t *testing.T) {
	s, _ := newEventStore(t)
	boom := errors.New("boom")
	s.AddProjector(fakeProjector(func(_ *sql.Tx, e event.Event) error {
		if e.Type == "run.finished" {
			return boom
		}
		return nil
	}))
	if err := s.AppendQuiet(ctx, quietChat("a", 1000, 2000, 3000)); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	for _, table := range []string{"events", "chats", "runs", "messages", "requests", "messages_fts"} {
		if n := row(t, s, "SELECT count(*) FROM "+table); n != "[0]" {
			t.Errorf("%s has %s rows, want none", table, n)
		}
	}
}

func TestConcurrentAppendsArriveInSeqOrder(t *testing.T) {
	s, bus := newEventStore(t)
	_, ch, cancel := bus.Subscribe(event.Filter{})
	defer cancel()
	const n = 20
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			if _, err := s.Log().Append(ctx, "system", changed(i)); err != nil {
				t.Error(err)
			}
		})
	}
	deadline := time.After(10 * time.Second)
	var last int64
	for range n {
		select {
		case e, ok := <-ch:
			if !ok {
				t.Fatal("subscriber fell behind")
			}
			if e.Seq <= last {
				t.Fatalf("seq %d after %d", e.Seq, last)
			}
			last = e.Seq
		case <-deadline:
			t.Fatal("timed out waiting for events")
		}
	}
	wg.Wait()
}

func TestTrimSystemDeletesOnlyOldSystemEvents(t *testing.T) {
	s, _ := newEventStore(t)
	log := s.Log()
	base := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	at := base
	s.now = func() time.Time { return at }
	must(log.Append(ctx, "system", changed(1))) // seq 1: old, goes
	must(log.Append(ctx, "chat:a", changed(1))) // seq 2: old, but not system
	at = base.Add(40 * 24 * time.Hour)
	must(log.Append(ctx, "system", changed(2))) // seq 3: new

	if n, err := s.TrimSystem(ctx, base.Add(10*24*time.Hour)); n != 1 || err != nil {
		t.Fatalf("trim = %d, %v", n, err)
	}
	got := must(log.Read(ctx, 0, event.Filter{}, 10))
	if len(got) != 2 || got[0].Seq != 2 || got[1].Seq != 3 {
		t.Fatalf("left %+v", got)
	}
	if info := must(log.Info(ctx)); info.Head != 3 {
		t.Fatalf("head = %d", info.Head)
	}
}
