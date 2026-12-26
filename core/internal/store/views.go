package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/countingticks/openvatra/core/internal/event"
)

// ChatRow is one row of the chats view. Times are Unix ms; ActiveRun and ActiveState are "" when no run is open.
type ChatRow struct {
	ID, Title, TitleSource, Model, Profile string
	CreatedAt, UpdatedAt                   int64
	ActiveRun, ActiveState                 string
	LastSeq                                int64
	Options                                event.ChatOptions
	PinnedAt, ArchivedAt                   int64  // Unix ms; 0 = not pinned, not archived; never both set
	ProjectID                              string // "" = none
	Temporary                              bool   // not listed, not searched
	// Every chat read fills these two.
	BranchedFrom      string  // the source chat's id; "" = not a branch
	BranchedFromTitle *string // the source's title; nil when it was deleted or this is not a branch
}

// RunRow is one row of the runs view. FinishedAt is 0 while the run is open.
type RunRow struct {
	ID, ChatID, Profile, Model, State, Origin string
	Action                                    string // "ask" or "compact", never empty
	FirstSeq, LastSeq, CreatedAt              int64
	FinishedAt                                int64
	ErrorCode, ErrorMessage                   string
}

// MessageRow is one row of the messages view; Seq is the seq of the event that made it.
type MessageRow struct {
	Seq                        int64
	ChatID, RunID, Role        string
	Parts                      json.RawMessage
	Stats                      json.RawMessage
	Partial, Failed, Retracted bool
	CreatedAt                  int64
	Links                      json.RawMessage // an answer's []event.AnswerLink; nil = not matched with its files or web pages
}

// RequestRef is the run a client request id made or fed.
type RequestRef struct{ RunID, ChatID string }

const chatColumns = `id, title, title_source, model, profile, created_at, updated_at, COALESCE(active_run, ''),
	COALESCE(active_state, ''), last_seq, options, COALESCE(branched_from, ''),
	(SELECT title FROM chats AS src WHERE src.id = chats.branched_from),
	COALESCE(pinned_at, 0), COALESCE(archived_at, 0), COALESCE(project_id, ''), temporary`

const runColumns = `id, chat_id, profile, model, state, origin, action, first_seq, last_seq, created_at,
	COALESCE(finished_at, 0), COALESCE(error_code, ''), COALESCE(error_message, '')`

type rowScanner interface{ Scan(dest ...any) error }

func scanChat(r rowScanner) (ChatRow, error) {
	var c ChatRow
	var options string
	var from sql.NullString
	err := r.Scan(&c.ID, &c.Title, &c.TitleSource, &c.Model, &c.Profile, &c.CreatedAt, &c.UpdatedAt, &c.ActiveRun,
		&c.ActiveState, &c.LastSeq, &options, &c.BranchedFrom, &from,
		&c.PinnedAt, &c.ArchivedAt, &c.ProjectID, &c.Temporary)
	if from.Valid {
		c.BranchedFromTitle = &from.String
	}
	// '' is a chat that never had options; a column that does not decode must not fail a read.
	c.Options = event.DefaultChatOptions()
	if options != "" {
		var o event.ChatOptions
		if json.Unmarshal([]byte(options), &o) == nil {
			c.Options = o
		}
	}
	return c, err
}

func scanRun(r rowScanner) (RunRow, error) {
	var x RunRow
	err := r.Scan(&x.ID, &x.ChatID, &x.Profile, &x.Model, &x.State, &x.Origin, &x.Action, &x.FirstSeq, &x.LastSeq,
		&x.CreatedAt, &x.FinishedAt, &x.ErrorCode, &x.ErrorMessage)
	return x, err
}

// querier is what both *sql.DB and *sql.Tx offer for a many-row query.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// queryAll runs query and reads every row with scan.
func queryAll[T any](ctx context.Context, q querier, scan func(rowScanner) (T, error), query string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// readAtHead runs read in one read transaction after reading the log's head, so what read sees is current as of at
// least that seq.
func (s *Store) readAtHead(ctx context.Context, read func(tx *sql.Tx) error) (int64, error) {
	tx, err := s.reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	head, err := logHead(ctx, tx)
	if err != nil {
		return 0, err
	}
	if err := read(tx); err != nil {
		return 0, err
	}
	return head, nil
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// Chats lists the chats that have at least one message, most recently updated first; never a temporary one.
func (s *Store) Chats(ctx context.Context) (rows []ChatRow, seq int64, err error) {
	seq, err = s.readAtHead(ctx, func(tx *sql.Tx) error {
		rows, err = queryAll(ctx, tx, scanChat, `SELECT `+chatColumns+` FROM chats
			WHERE temporary = 0 AND EXISTS (SELECT 1 FROM messages WHERE chat_id = chats.id)
			ORDER BY updated_at DESC, rowid DESC`)
		return err
	})
	if err != nil {
		return nil, 0, fmt.Errorf("chats: %w", err)
	}
	return rows, seq, nil
}

// TemporaryChats is the id of every temporary chat, oldest first.
func (s *Store) TemporaryChats(ctx context.Context) ([]string, error) {
	ids, err := queryAll(ctx, s.reader(), func(r rowScanner) (string, error) {
		var id string
		err := r.Scan(&id)
		return id, err
	}, `SELECT id FROM chats WHERE temporary = 1 ORDER BY rowid`)
	if err != nil {
		return nil, fmt.Errorf("temporary chats: %w", err)
	}
	return ids, nil
}

// SnippetPart is one piece of a search snippet; Match marks the words the query found.
type SnippetPart struct {
	Text  string
	Match bool
}

// ChatHit is a chat that search found, with a snippet of its best matching message (nil when only its title
// matched).
type ChatHit struct {
	Chat    ChatRow
	Snippet []SnippetPart
}

const (
	searchTerms = 10
	searchHits  = 50
	searchScan  = 500
	matchStart  = "\x02"
	matchEnd    = "\x03"
)

// searchQuery turns what a user typed into an FTS5 query: every word as a prefix term, all required. "" when q has
// no words.
func searchQuery(q string) string {
	words := strings.FieldsFunc(q, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(words) > searchTerms {
		words = words[:searchTerms]
	}
	terms := make([]string, len(words))
	for i, w := range words {
		terms[i] = `"` + w + `"*`
	}
	return strings.Join(terms, " ")
}

// splitSnippet cuts a snippet marked with matchStart and matchEnd into parts.
func splitSnippet(s string) []SnippetPart {
	parts := []SnippetPart{}
	match := false
	for s != "" {
		marker := matchStart
		if match {
			marker = matchEnd
		}
		text, rest, found := strings.Cut(s, marker)
		if text != "" {
			parts = append(parts, SnippetPart{Text: text, Match: match})
		}
		s = rest
		if found {
			match = !match
		}
	}
	return parts
}

// SearchChats finds the chats whose title or message text holds every word of q (each as a prefix, diacritics
// ignored), most recently updated first, at most 50. Like Chats, it leaves out temporary chats and those with no
// messages.
func (s *Store) SearchChats(ctx context.Context, q string) (hits []ChatHit, seq int64, err error) {
	match := searchQuery(q)
	seq, err = s.readAtHead(ctx, func(tx *sql.Tx) error {
		hits = []ChatHit{}
		if match == "" {
			return nil
		}
		type found struct {
			chatID  string
			snippet sql.NullString
		}
		// Only the searchScan best-ranked rows count, so a common word costs a bounded scan; of those, each chat's
		// best message row makes its snippet (snippet() needs the match, hence the outer MATCH) and every chat is
		// listed once more without one, for the chats found only by their title.
		rows, err := queryAll(ctx, tx, func(r rowScanner) (found, error) {
			var f found
			err := r.Scan(&f.chatID, &f.snippet)
			return f, err
		}, `WITH top AS (
				SELECT rowid AS id, chat_id, rank AS r FROM messages_fts WHERE messages_fts MATCH ? ORDER BY rank LIMIT ?
			), best AS (
				SELECT id FROM (
					SELECT id, row_number() OVER (PARTITION BY chat_id ORDER BY r) AS n FROM top WHERE id > 0
				) WHERE n = 1
			)
			SELECT chat_id, snippet(messages_fts, 1, char(2), char(3), '…', 12) FROM messages_fts
				WHERE messages_fts MATCH ? AND rowid IN (SELECT id FROM best)
			UNION ALL
			SELECT DISTINCT chat_id, NULL FROM top`, match, searchScan, match)
		if err != nil {
			return err
		}
		snippets := map[string][]SnippetPart{}
		ids := []string{}
		for _, f := range rows {
			got, seen := snippets[f.chatID]
			if !seen {
				ids = append(ids, f.chatID)
			}
			if got == nil && f.snippet.Valid {
				got = splitSnippet(f.snippet.String)
			}
			snippets[f.chatID] = got
		}
		idList, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		chats, err := queryAll(ctx, tx, scanChat, `SELECT `+chatColumns+` FROM chats
			WHERE id IN (SELECT value FROM json_each(?)) AND temporary = 0
				AND EXISTS (SELECT 1 FROM messages WHERE chat_id = chats.id)
			ORDER BY updated_at DESC, rowid DESC LIMIT ?`, string(idList), searchHits)
		if err != nil {
			return err
		}
		for _, c := range chats {
			hits = append(hits, ChatHit{Chat: c, Snippet: snippets[c.ID]})
		}
		return nil
	})
	if err != nil {
		return nil, 0, fmt.Errorf("search chats: %w", err)
	}
	return hits, seq, nil
}

// Chat returns one chat, or ErrNotFound.
func (s *Store) Chat(ctx context.Context, id string) (ChatRow, int64, error) {
	var c ChatRow
	seq, err := s.readAtHead(ctx, func(tx *sql.Tx) (err error) {
		c, err = scanChat(tx.QueryRowContext(ctx, `SELECT `+chatColumns+` FROM chats WHERE id = ?`, id))
		return notFound(err)
	})
	return c, seq, err
}

// Transcript returns a chat's messages by seq and its runs by first seq, both oldest first, or ErrNotFound.
func (s *Store) Transcript(ctx context.Context, chatID string) (msgs []MessageRow, runs []RunRow, seq int64, err error) {
	seq, err = s.readAtHead(ctx, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM chats WHERE id = ?)`, chatID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		msgs, err = queryAll(ctx, tx, scanMessage, `SELECT seq, chat_id, run_id, role, parts, stats, partial, failed,
				retracted, created_at, links FROM messages WHERE chat_id = ? ORDER BY seq`, chatID)
		if err != nil {
			return err
		}
		runs, err = queryAll(ctx, tx, scanRun, `SELECT `+runColumns+` FROM runs WHERE chat_id = ? ORDER BY first_seq`,
			chatID)
		return err
	})
	if err != nil {
		return nil, nil, 0, err
	}
	return msgs, runs, seq, nil
}

func scanMessage(r rowScanner) (MessageRow, error) {
	var m MessageRow
	var parts, stats string
	var links sql.NullString
	err := r.Scan(&m.Seq, &m.ChatID, &m.RunID, &m.Role, &parts, &stats, &m.Partial, &m.Failed, &m.Retracted,
		&m.CreatedAt, &links)
	m.Parts, m.Stats = json.RawMessage(parts), json.RawMessage(stats)
	if links.Valid {
		m.Links = json.RawMessage(links.String)
	}
	return m, err
}

// Run returns one run, or ErrNotFound.
func (s *Store) Run(ctx context.Context, id string) (RunRow, int64, error) {
	var x RunRow
	seq, err := s.readAtHead(ctx, func(tx *sql.Tx) (err error) {
		x, err = scanRun(tx.QueryRowContext(ctx, `SELECT `+runColumns+` FROM runs WHERE id = ?`, id))
		return notFound(err)
	})
	return x, seq, err
}

// OpenRuns returns the runs that are queued or running, oldest first: the ones a starting core must pick up.
func (s *Store) OpenRuns(ctx context.Context) ([]RunRow, error) {
	return queryAll(ctx, s.reader(), scanRun, `SELECT `+runColumns+` FROM runs
		WHERE state IN ('queued', 'running') ORDER BY first_seq`)
}

// Request returns the run a client request id belongs to; ok is false for an unknown id.
func (s *Store) Request(ctx context.Context, requestID string) (ref RequestRef, ok bool, err error) {
	err = s.reader().QueryRowContext(ctx, `SELECT run_id, chat_id FROM requests WHERE request_id = ?`, requestID).
		Scan(&ref.RunID, &ref.ChatID)
	if errors.Is(err, sql.ErrNoRows) {
		return RequestRef{}, false, nil
	}
	if err != nil {
		return RequestRef{}, false, err
	}
	return ref, true, nil
}

// DeleteChat deletes a chat's events, those of its runs and its rows in every view, then appends chat.deleted on
// system, all in one transaction. A missing chat is ErrNotFound and writes nothing. After a temporary chat the
// write-ahead log is cut too, so none of its text is left in the files.
func (s *Store) DeleteChat(ctx context.Context, chatID string) error {
	if s.readOnly != nil {
		return ErrReadOnly
	}
	s.appendMu.Lock()
	defer s.appendMu.Unlock()
	tx, err := s.writer().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("delete chat: %w", err)
	}
	defer tx.Rollback()

	var temporary bool
	err = tx.QueryRowContext(ctx, `SELECT temporary FROM chats WHERE id = ?`, chatID).Scan(&temporary)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("delete chat: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM events WHERE stream = ?
		OR stream IN (SELECT 'run:' || id FROM runs WHERE chat_id = ?)`, "chat:"+chatID, chatID); err != nil {
		return fmt.Errorf("delete chat: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM messages_fts WHERE chat_id = ?`, chatID); err != nil {
		return fmt.Errorf("delete chat: %w", err)
	}
	// runs, messages and requests go with it (ON DELETE CASCADE).
	if _, err := tx.ExecContext(ctx, `DELETE FROM chats WHERE id = ?`, chatID); err != nil {
		return fmt.Errorf("delete chat: %w", err)
	}
	events, err := s.appendTx(ctx, tx, "system", []event.Payload{event.ChatDeleted{ChatID: chatID}})
	if err != nil {
		return fmt.Errorf("delete chat: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("delete chat: %w", err)
	}
	if temporary {
		s.CutWAL(ctx)
	}
	s.bus.Publish(events...)
	return nil
}

// chatViews keeps the chats, runs, messages, requests and projects tables in step with the chat, run and project
// streams. It runs inside the append's transaction, so a view is never ahead of or behind the log. An event for a
// chat, run or project that has no row (deleted, or replayed out of order) changes nothing: deleting a chat must
// never make a later append of that chat's run fail.
type chatViews struct{}

func (chatViews) Apply(tx *sql.Tx, e event.Event) error {
	kind, id, _ := strings.Cut(e.Stream, ":")
	switch kind {
	case "chat":
		return applyChatEvent(tx, id, e)
	case "run":
		return applyRunEvent(tx, id, e)
	case "project":
		return applyProjectEvent(tx, id, e)
	}
	return nil
}

func decode[T any](e event.Event) (T, error) {
	var p T
	if err := json.Unmarshal(e.Data, &p); err != nil {
		return p, fmt.Errorf("decode %s: %w", e.Type, err)
	}
	return p, nil
}

func textParts(text string) string {
	b, _ := json.Marshal([]event.MessagePart{{Kind: "text", Text: text}})
	return string(b)
}

func applyChatEvent(tx *sql.Tx, chatID string, e event.Event) error {
	var err error
	switch e.Type {
	case "chat.created":
		p, derr := decode[event.ChatCreated](e)
		if derr != nil {
			return derr
		}
		_, err = tx.Exec(`INSERT OR IGNORE INTO chats (id, model, profile, created_at, updated_at, last_seq)
			VALUES (?, ?, ?, ?, ?, ?)`, chatID, p.Model, p.Profile, e.Time, e.Time, e.Seq)
		if err == nil && p.Temporary {
			_, err = tx.Exec(`UPDATE chats SET temporary = 1 WHERE id = ?`, chatID)
		}
	case "chat.model":
		p, derr := decode[event.ChatModel](e)
		if derr != nil {
			return derr
		}
		_, err = tx.Exec(`UPDATE chats SET model = ? WHERE id = ?`, p.Model, chatID)
	case "chat.options":
		p, derr := decode[event.ChatOptions](e)
		if derr != nil {
			return derr
		}
		b, _ := json.Marshal(p)
		_, err = tx.Exec(`UPDATE chats SET options = ? WHERE id = ?`, string(b), chatID)
	case "chat.branched":
		p, derr := decode[event.ChatBranched](e)
		if derr != nil {
			return derr
		}
		_, err = tx.Exec(`UPDATE chats SET branched_from = ? WHERE id = ?`, p.FromChatID, chatID)
	case "chat.pinned":
		p, derr := decode[event.ChatPinned](e)
		if derr != nil {
			return derr
		}
		if p.Pinned {
			_, err = tx.Exec(`UPDATE chats SET pinned_at = ?, archived_at = NULL WHERE id = ?`, e.Time, chatID)
		} else {
			_, err = tx.Exec(`UPDATE chats SET pinned_at = NULL WHERE id = ?`, chatID)
		}
	case "chat.archived":
		p, derr := decode[event.ChatArchived](e)
		if derr != nil {
			return derr
		}
		if p.Archived {
			_, err = tx.Exec(`UPDATE chats SET archived_at = ?, pinned_at = NULL WHERE id = ?`, e.Time, chatID)
		} else {
			_, err = tx.Exec(`UPDATE chats SET archived_at = NULL WHERE id = ?`, chatID)
		}
	case "chat.project":
		p, derr := decode[event.ChatProject](e)
		if derr != nil {
			return derr
		}
		// The subquery gives NULL for "" and for a project that is gone, so the foreign key never fails the append.
		_, err = tx.Exec(`UPDATE chats SET project_id = (SELECT id FROM projects WHERE id = ?) WHERE id = ?`,
			p.ProjectID, chatID)
	case "chat.temporary":
		p, derr := decode[event.ChatTemporary](e)
		if derr != nil {
			return derr
		}
		if !p.Temporary {
			err = keepChat(tx, chatID)
		}
	case "chat.titled":
		p, derr := decode[event.ChatTitled](e)
		if derr != nil {
			return derr
		}
		var res sql.Result
		res, err = tx.Exec(`UPDATE chats SET title = ?, title_source = ?
			WHERE id = ? AND NOT (title_source = 'user' AND ? = 'auto')`, p.Title, p.Source, chatID, p.Source)
		if err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				err = indexTitle(tx, chatID)
			}
		}
	case "turn.retracted":
		p, derr := decode[event.TurnRetracted](e)
		if derr != nil {
			return derr
		}
		if _, err = tx.Exec(`UPDATE messages SET retracted = 1 WHERE chat_id = ? AND run_id = ?`, chatID, p.RunID); err == nil {
			_, err = tx.Exec(`DELETE FROM messages_fts WHERE rowid IN
				(SELECT seq FROM messages WHERE chat_id = ? AND run_id = ?)`, chatID, p.RunID)
		}
	default:
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE chats SET last_seq = ? WHERE id = ?`, e.Seq, chatID)
	return err
}

// runEvent is the part every run payload shares: the chat it belongs to.
type runEvent struct {
	ChatID string `json:"chatId"`
}

func applyRunEvent(tx *sql.Tx, runID string, e event.Event) error {
	switch e.Type {
	case "run.queued", "input.received", "run.started", "run.paused", "run.resumed", "run.finished",
		"message.completed", "answer.linked", "compaction.completed", "compact.requested", "compaction.failed",
		"compaction.skipped":
	default:
		return nil
	}
	head, err := decode[runEvent](e)
	if err != nil {
		return err
	}
	chatID := head.ChatID

	if e.Type == "run.queued" {
		return applyRunQueued(tx, runID, e)
	}
	var known bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM runs WHERE id = ? AND chat_id = ?)`, runID, chatID).
		Scan(&known); err != nil || !known {
		return err
	}

	switch e.Type {
	case "input.received":
		err = applyInput(tx, runID, e)
	case "run.started":
		err = setRunState(tx, runID, chatID, "running")
	case "run.paused":
		err = setRunState(tx, runID, chatID, "interrupted")
	case "run.resumed":
		err = setRunState(tx, runID, chatID, "queued")
	case "run.finished":
		err = applyRunFinished(tx, runID, e)
	case "message.completed":
		err = applyMessageCompleted(tx, runID, e)
	case "answer.linked":
		var found bool
		if found, err = applyAnswerLinked(tx, e); err == nil && !found {
			return nil
		}
	case "compaction.completed":
		var p event.CompactionCompleted
		if p, err = decode[event.CompactionCompleted](e); err == nil {
			stats, _ := json.Marshal(summaryStats{p.TokensBefore, p.TokensAfter, p.FirstKeptSeq, p.Focus})
			_, err = tx.Exec(`INSERT INTO messages (seq, chat_id, run_id, role, parts, stats, created_at)
				VALUES (?, ?, ?, 'summary', ?, ?, ?)`, e.Seq, chatID, runID, textParts(p.Summary), string(stats), e.Time)
			if err == nil && p.RequestSeq > 0 {
				err = setCompactState(tx, chatID, p.RequestSeq, compactStats{State: "done"})
			}
		}
	case "compact.requested":
		var p event.CompactRequested
		if p, err = decode[event.CompactRequested](e); err == nil {
			parts := "[]"
			if p.Focus != "" {
				parts = textParts(p.Focus)
			}
			_, err = tx.Exec(`INSERT INTO messages (seq, chat_id, run_id, role, parts, stats, created_at)
			VALUES (?, ?, ?, 'compact', ?, '{"state":"pending"}', ?)`, e.Seq, chatID, runID, parts, e.Time)
		}
	case "compaction.failed":
		var p event.CompactionFailed
		if p, err = decode[event.CompactionFailed](e); err == nil {
			err = setCompactState(tx, chatID, p.RequestSeq, compactStats{State: "failed", Error: &p.Error})
		}
	case "compaction.skipped":
		var p event.CompactionSkipped
		if p, err = decode[event.CompactionSkipped](e); err == nil {
			err = setCompactState(tx, chatID, p.RequestSeq, compactStats{State: "skipped"})
		}
	}
	if err != nil {
		return err
	}
	return touchSeq(tx, runID, chatID, e.Seq)
}

// summaryStats is a summary row's stats: what its compaction saved and where the kept part starts.
type summaryStats struct {
	TokensBefore int    `json:"tokensBefore"`
	TokensAfter  int    `json:"tokensAfter"`
	FirstKeptSeq int64  `json:"firstKeptSeq"`
	Focus        string `json:"focus,omitempty"`
}

// compactStats is a compact row's stats: how its request ended, or pending while it has not.
type compactStats struct {
	State string          `json:"state"`
	Error *event.RunError `json:"error,omitempty"`
}

// setCompactState ends the compact row a request made; an unknown request seq updates nothing.
func setCompactState(tx *sql.Tx, chatID string, requestSeq int64, s compactStats) error {
	stats, _ := json.Marshal(s)
	_, err := tx.Exec(`UPDATE messages SET stats = ? WHERE seq = ? AND chat_id = ? AND role = 'compact'`,
		string(stats), requestSeq, chatID)
	return err
}

func touchSeq(tx *sql.Tx, runID, chatID string, seq int64) error {
	if _, err := tx.Exec(`UPDATE runs SET last_seq = ? WHERE id = ?`, seq, runID); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE chats SET last_seq = ? WHERE id = ?`, seq, chatID)
	return err
}

func applyRunQueued(tx *sql.Tx, runID string, e event.Event) error {
	p, err := decode[event.RunQueued](e)
	if err != nil {
		return err
	}
	action := p.Action
	if action == "" {
		action = "ask"
	}
	res, err := tx.Exec(`INSERT OR IGNORE INTO runs (id, chat_id, profile, model, state, origin, action, first_seq,
			last_seq, created_at)
		SELECT ?, ?, ?, ?, 'queued', ?, ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM chats WHERE id = ?)`,
		runID, p.ChatID, p.Profile, p.Model, p.Origin, action, e.Seq, e.Seq, e.Time, p.ChatID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	if _, err := tx.Exec(`UPDATE chats SET active_run = ?, active_state = 'queued', last_seq = ? WHERE id = ?`,
		runID, e.Seq, p.ChatID); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT OR IGNORE INTO requests (request_id, run_id, chat_id) VALUES (?, ?, ?)`,
		p.RequestID, runID, p.ChatID)
	return err
}

// claimAttachments marks the files an input sends as claimed, in the send's own transaction, so the cleanup and
// DELETE never take a sent file; the first claim's time stays. An id with no row is skipped.
func claimAttachments(tx *sql.Tx, as []event.Attachment, at int64) error {
	if len(as) == 0 {
		return nil
	}
	ids := make([]string, len(as))
	for i, a := range as {
		ids[i] = a.ID
	}
	idList, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE attachments SET claimed_at = COALESCE(claimed_at, ?)
		WHERE id IN (SELECT value FROM json_each(?))`, at, string(idList))
	return err
}

func applyInput(tx *sql.Tx, runID string, e event.Event) error {
	p, err := decode[event.InputReceived](e)
	if err != nil {
		return err
	}
	parts := event.InputParts(p.Text, p.Quotes, p.Attachments)
	stored, _ := json.Marshal(parts)
	if _, err := tx.Exec(`INSERT INTO messages (seq, chat_id, run_id, role, parts, created_at)
		VALUES (?, ?, ?, 'user', ?, ?)`, e.Seq, p.ChatID, runID, string(stored), e.Time); err != nil {
		return err
	}
	if err := claimAttachments(tx, p.Attachments, e.Time); err != nil {
		return err
	}
	// A new run's first input repeats its run's request id, which run.queued already mapped.
	if _, err := tx.Exec(`INSERT OR IGNORE INTO requests (request_id, run_id, chat_id) VALUES (?, ?, ?)`,
		p.RequestID, runID, p.ChatID); err != nil {
		return err
	}
	title := p.Text
	for _, q := range p.Quotes {
		if strings.TrimSpace(title) == "" {
			title = q.Reply // the first non-empty reply, when the text is blank
		}
	}
	for _, a := range p.Attachments {
		if strings.TrimSpace(title) == "" {
			title = a.Name // a message of only files is titled from its first file
		}
	}
	if err := indexMessage(tx, e.Seq, p.ChatID, inputSearchText(parts)); err != nil {
		return err
	}
	res, err := tx.Exec(`UPDATE chats SET title = ? WHERE id = ? AND title = ''`, CutTitle(title), p.ChatID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		if err := indexTitle(tx, p.ChatID); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`UPDATE chats SET updated_at = ? WHERE id = ?`, e.Time, p.ChatID)
	return err
}

// inputSearchText is what search finds an input by: each quote then its reply, then the file names, then the text;
// blanks skipped. Names only: file text is never indexed.
func inputSearchText(parts []event.MessagePart) string {
	var found []string
	for _, q := range event.QuotesOf(parts) {
		found = append(found, q.Text, q.Reply)
	}
	for _, a := range event.AttachmentsOf(parts) {
		found = append(found, a.Name)
	}
	found = append(found, answerSearchText(parts))
	return strings.Join(slices.DeleteFunc(found, func(f string) bool { return strings.TrimSpace(f) == "" }), "\n\n")
}

// answerSearchText is what search finds an answer by: its text parts.
func answerSearchText(parts []event.MessagePart) string {
	var text strings.Builder
	for _, part := range parts {
		if part.Kind == "text" {
			text.WriteString(part.Text)
		}
	}
	return text.String()
}

// keepChat ends a chat's being temporary and makes it findable: its title and each message that isn't retracted. A
// chat that isn't temporary stays as it is.
func keepChat(tx *sql.Tx, chatID string) error {
	res, err := tx.Exec(`UPDATE chats SET temporary = 0 WHERE id = ? AND temporary = 1`, chatID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	if err := indexTitle(tx, chatID); err != nil {
		return err
	}
	type message struct {
		seq         int64
		role, parts string
	}
	msgs, err := queryAll(context.Background(), tx, func(r rowScanner) (message, error) {
		var m message
		err := r.Scan(&m.seq, &m.role, &m.parts)
		return m, err
	}, `SELECT seq, role, parts FROM messages
		WHERE chat_id = ? AND retracted = 0 AND role IN ('user', 'assistant') ORDER BY seq`, chatID)
	if err != nil {
		return err
	}
	for _, m := range msgs {
		var parts []event.MessagePart
		if err := json.Unmarshal([]byte(m.parts), &parts); err != nil {
			return fmt.Errorf("message %d: %w", m.seq, err)
		}
		text := answerSearchText(parts)
		if m.role == "user" {
			text = inputSearchText(parts)
		}
		if err := indexMessage(tx, m.seq, chatID, text); err != nil {
			return err
		}
	}
	return nil
}

// indexMessage makes a message's text findable by search; an empty text and a temporary chat's add nothing.
func indexMessage(tx *sql.Tx, seq int64, chatID, text string) error {
	if text == "" {
		return nil
	}
	_, err := tx.Exec(`INSERT INTO messages_fts (rowid, chat_id, body)
		SELECT ?, id, ? FROM chats WHERE id = ? AND temporary = 0`, seq, text, chatID)
	return err
}

// indexTitle replaces a chat's title row in messages_fts (rowid -chats.rowid) with its current title; a
// temporary chat gets none.
func indexTitle(tx *sql.Tx, chatID string) error {
	if _, err := tx.Exec(`DELETE FROM messages_fts WHERE rowid = -(SELECT rowid FROM chats WHERE id = ?)`, chatID); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO messages_fts (rowid, chat_id, body)
		SELECT -rowid, id, title FROM chats WHERE id = ? AND title != '' AND temporary = 0`, chatID)
	return err
}

func setRunState(tx *sql.Tx, runID, chatID, state string) error {
	if _, err := tx.Exec(`UPDATE runs SET state = ? WHERE id = ?`, state, runID); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE chats SET active_state = ? WHERE id = ? AND active_run = ?`, state, chatID, runID)
	return err
}

// skipCompact ends a run's unanswered requests to compact. It names the chat for its index: without it every finished
// run would read all messages of all chats, and an import of thousands of chats would take minutes.
const skipCompact = `UPDATE messages SET stats = '{"state":"skipped"}'
	WHERE chat_id = ? AND run_id = ? AND role = 'compact' AND json_extract(stats, '$.state') = 'pending'`

func applyRunFinished(tx *sql.Tx, runID string, e event.Event) error {
	p, err := decode[event.RunFinished](e)
	if err != nil {
		return err
	}
	var code, msg any // NULL unless the run failed with an error
	if p.Error != nil {
		code, msg = p.Error.Code, p.Error.Message
	}
	if _, err := tx.Exec(`UPDATE runs SET state = ?, finished_at = ?, error_code = ?, error_message = ? WHERE id = ?`,
		p.State, e.Time, code, msg, runID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE chats SET active_run = NULL, active_state = NULL WHERE id = ? AND active_run = ?`,
		p.ChatID, runID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE chats SET updated_at = ? WHERE id = ?`, e.Time, p.ChatID); err != nil {
		return err
	}
	// A request the run never answered is over with it.
	if _, err := tx.Exec(skipCompact, p.ChatID, runID); err != nil {
		return err
	}
	if p.State != "failed" {
		return nil
	}
	// Only the cut-off answer: an earlier input of the run may have been answered in full.
	_, err = tx.Exec(`UPDATE messages SET failed = 1 WHERE partial = 1 AND seq =
		(SELECT max(seq) FROM messages WHERE run_id = ? AND role = 'assistant')`, runID)
	return err
}

// applyAnswerLinked replaces the links of the answer the event names; false when the chat has no such answer.
func applyAnswerLinked(tx *sql.Tx, e event.Event) (bool, error) {
	p, err := decode[event.AnswerLinked](e)
	if err != nil {
		return false, err
	}
	if p.Links == nil {
		p.Links = []event.AnswerLink{}
	}
	links, err := json.Marshal(p.Links)
	if err != nil {
		return false, err
	}
	res, err := tx.Exec(`UPDATE messages SET links = ? WHERE seq = ? AND chat_id = ? AND role = 'assistant'`,
		string(links), p.Seq, p.ChatID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func applyMessageCompleted(tx *sql.Tx, runID string, e event.Event) error {
	p, err := decode[event.MessageCompleted](e)
	if err != nil {
		return err
	}
	if p.Parts == nil {
		p.Parts = []event.MessagePart{}
	}
	parts, err := json.Marshal(p.Parts)
	if err != nil {
		return err
	}
	stats, err := json.Marshal(p.Stats)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO messages (seq, chat_id, run_id, role, parts, stats, partial, created_at)
		VALUES (?, ?, ?, 'assistant', ?, ?, ?, ?)`, e.Seq, p.ChatID, runID, string(parts), string(stats), p.Partial, e.Time); err != nil {
		return err
	}
	return indexMessage(tx, e.Seq, p.ChatID, answerSearchText(p.Parts))
}
