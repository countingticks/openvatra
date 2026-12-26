package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/countingticks/openvatra/core/internal/event"
)

const maxReadLimit = 1000

// storeLog is the store's event log. Publish and Subscribe come from the embedded MemoryLog; Append, Read and Info
// use the events table.
type storeLog struct {
	event.Log
	s *Store
}

// Log is the event log kept in this database.
func (s *Store) Log() event.Log {
	return storeLog{Log: event.MemoryLog(s.bus), s: s}
}

// AddProjector registers p to run on every appended event, inside the append's transaction, after those added
// before it.
func (s *Store) AddProjector(p event.Projector) {
	s.appendMu.Lock()
	defer s.appendMu.Unlock()
	s.projectors = append(s.projectors, p)
}

func (s *Store) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// checkDurable panics unless every payload is durable: only those are stored.
func checkDurable(payloads []event.Payload) {
	for _, p := range payloads {
		if t := p.EventType(); t.Class != event.Durable {
			panic(fmt.Sprintf("store: append of non-durable %q", t.Name))
		}
	}
}

// appendTx inserts the payloads as events on stream and runs the projectors on each. The caller holds appendMu,
// commits, and publishes the returned events only after the commit succeeds; on an error it rolls back.
func (s *Store) appendTx(ctx context.Context, tx *sql.Tx, stream string, payloads []event.Payload) ([]event.Event, error) {
	checkDurable(payloads)
	now := s.clock()
	events := make([]event.Event, 0, len(payloads))
	for _, p := range payloads {
		e := event.New(stream, p, now)
		if err := s.insertEvent(ctx, tx, &e); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, nil
}

// insertEvent stores e, gives it its seq and runs the projectors on it. The caller holds appendMu.
func (s *Store) insertEvent(ctx context.Context, tx *sql.Tx, e *event.Event) error {
	res, err := tx.ExecContext(ctx, "INSERT INTO events (time, stream, type, v, data) VALUES (?, ?, ?, ?, ?)",
		e.Time, e.Stream, e.Type, e.V, string(e.Data))
	if err != nil {
		return err
	}
	if e.Seq, err = res.LastInsertId(); err != nil {
		return err
	}
	for _, pr := range s.projectors {
		if err := pr.Apply(tx, *e); err != nil {
			return fmt.Errorf("project %s: %w", e.Type, err)
		}
	}
	return nil
}

func (l storeLog) Append(ctx context.Context, stream string, payloads ...event.Payload) ([]event.Event, error) {
	checkDurable(payloads)
	if len(payloads) == 0 {
		return nil, nil
	}
	s := l.s
	if s.readOnly != nil {
		return nil, event.ErrUnavailable
	}
	s.appendMu.Lock()
	defer s.appendMu.Unlock()
	events, err := s.commitEvents(ctx, stream, payloads)
	if err != nil {
		return nil, fmt.Errorf("event append: %w", err)
	}
	s.bus.Publish(events...)
	return events, nil
}

func (s *Store) commitEvents(ctx context.Context, stream string, payloads []event.Payload) ([]event.Event, error) {
	tx, err := s.writer().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	events, err := s.appendTx(ctx, tx, stream, payloads)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return events, nil
}

// Batch holds payloads for one stream, in order.
type Batch struct {
	Stream   string
	Payloads []event.Payload
}

// AppendStreams appends every batch in order in one transaction; build gets the seq the first event will have, so a
// payload can name the seq of an earlier one in the same call.
func (s *Store) AppendStreams(ctx context.Context, build func(first int64) ([]Batch, error)) ([]event.Event, error) {
	if s.readOnly != nil {
		return nil, event.ErrUnavailable
	}
	s.appendMu.Lock()
	defer s.appendMu.Unlock()
	tx, err := s.writer().BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("append streams: %w", err)
	}
	defer tx.Rollback()
	head, err := logHead(ctx, tx)
	if err != nil {
		return nil, fmt.Errorf("append streams: %w", err)
	}
	first := head + 1
	batches, err := build(first)
	if err != nil {
		return nil, err
	}
	var events []event.Event
	for _, b := range batches {
		if len(b.Payloads) == 0 {
			continue
		}
		got, err := s.appendTx(ctx, tx, b.Stream, b.Payloads)
		if err != nil {
			return nil, fmt.Errorf("append streams: %w", err)
		}
		for _, e := range got {
			if want := first + int64(len(events)); e.Seq != want {
				return nil, fmt.Errorf("append streams: seq %d, want %d", e.Seq, want)
			}
			events = append(events, e)
		}
	}
	if len(events) == 0 {
		return nil, nil
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("append streams: %w", err)
	}
	s.bus.Publish(events...)
	return events, nil
}

// TimedPayload is a payload with the time and the stream its event gets.
type TimedPayload struct {
	Stream  string
	Time    int64 // Unix ms
	Payload event.Payload
}

// AppendQuiet appends events with their own times in one transaction and doesn't publish them, so an import of
// thousands of chats doesn't reach the window message by message. The caller appends chats.imported once at the end,
// which makes the window read its lists again.
func (s *Store) AppendQuiet(ctx context.Context, events []TimedPayload) error {
	for _, t := range events {
		checkDurable([]event.Payload{t.Payload})
	}
	if len(events) == 0 {
		return nil
	}
	if s.readOnly != nil {
		return event.ErrUnavailable
	}
	s.appendMu.Lock()
	defer s.appendMu.Unlock()
	// A third of an import's time went to moving the write-ahead log into the database every 1,000 pages, so meanwhile
	// that waits for more. The writer is one connection; the next ordinary append works as before.
	if _, err := s.writer().ExecContext(ctx, "PRAGMA wal_autocheckpoint(16000)"); err != nil {
		return fmt.Errorf("append quietly: %w", err)
	}
	defer s.writer().ExecContext(context.WithoutCancel(ctx), "PRAGMA wal_autocheckpoint(1000)")
	tx, err := s.writer().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("append quietly: %w", err)
	}
	defer tx.Rollback()
	for _, t := range events {
		e := event.New(t.Stream, t.Payload, time.UnixMilli(t.Time))
		if err := s.insertEvent(ctx, tx, &e); err != nil {
			return fmt.Errorf("append quietly: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("append quietly: %w", err)
	}
	return nil
}

func (l storeLog) Read(ctx context.Context, after int64, f event.Filter, limit int) ([]event.Event, error) {
	if limit < 1 || limit > maxReadLimit {
		panic(fmt.Sprintf("store: Read limit %d outside 1–%d", limit, maxReadLimit))
	}
	q := "SELECT seq, time, stream, type, v, data FROM events WHERE seq > ?"
	args := []any{after}
	if len(f.Streams) > 0 {
		var conds, exact []string
		for _, item := range f.Streams {
			if kind, ok := strings.CutSuffix(item, ":*"); ok {
				// kind is [a-z]+ (ParseFilter), so it holds no LIKE wildcards.
				conds = append(conds, "stream LIKE ?")
				args = append(args, kind+":%")
			} else {
				exact = append(exact, "?")
				args = append(args, item)
			}
		}
		if len(exact) > 0 {
			conds = append(conds, "stream IN ("+strings.Join(exact, ", ")+")")
		}
		q += " AND (" + strings.Join(conds, " OR ") + ")"
	}
	q += " ORDER BY seq LIMIT ?"
	args = append(args, limit)

	rows, err := l.s.reader().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("event read: %w", err)
	}
	defer rows.Close()
	events := []event.Event{}
	for rows.Next() {
		var e event.Event
		var data string
		if err := rows.Scan(&e.Seq, &e.Time, &e.Stream, &e.Type, &e.V, &data); err != nil {
			return nil, fmt.Errorf("event read: %w", err)
		}
		e.Data = []byte(data)
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("event read: %w", err)
	}
	return events, nil
}

func (l storeLog) Info(ctx context.Context) (event.Info, error) {
	var info event.Info
	r := l.s.reader()
	if err := r.QueryRowContext(ctx, "SELECT id FROM log_info").Scan(&info.ID); err != nil {
		return event.Info{}, fmt.Errorf("event info: %w", err)
	}
	head, err := logHead(ctx, r)
	if err != nil {
		return event.Info{}, fmt.Errorf("event info: %w", err)
	}
	info.Head = head
	return info, nil
}

// queryRower is what both *sql.DB and *sql.Tx offer for a single-row query.
type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// logHead is the highest seq ever assigned, 0 for an empty log. sqlite_sequence keeps it, so trimming never lowers
// the head.
func logHead(ctx context.Context, q queryRower) (int64, error) {
	var head int64
	err := q.QueryRowContext(ctx, "SELECT seq FROM sqlite_sequence WHERE name = 'events'").Scan(&head)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	return head, nil
}

// TrimSystem deletes system events older than before and returns how many went. Other streams are never trimmed.
func (s *Store) TrimSystem(ctx context.Context, before time.Time) (int64, error) {
	if s.readOnly != nil {
		return 0, ErrReadOnly
	}
	res, err := s.writer().ExecContext(ctx, "DELETE FROM events WHERE stream = 'system' AND time < ?", before.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("trim system events: %w", err)
	}
	return res.RowsAffected()
}
