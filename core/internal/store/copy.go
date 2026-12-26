package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// ErrFull is a copy that found no room on its drive.
var ErrFull = errors.New("no room left on the drive")

// notCopied empties a copy of what is not for a backup, in order. Foreign keys are on: a chat takes its runs, messages
// and requests with it, an attachment its vectors and its source.
var notCopied = []string{
	// A sent file gets its chat a moment after its message, so a copy made in between finds the chat by the message.
	`UPDATE attachments SET chat_id = (
		SELECT e.data ->> '$.chatId' FROM events e, json_each(e.data, '$.attachments') a
		WHERE e.type = 'input.received' AND a.value ->> '$.id' = attachments.id ORDER BY e.seq LIMIT 1)
		WHERE chat_id IS NULL AND project_id IS NULL AND claimed_at IS NOT NULL`,

	// Temporary chats, with everything of theirs.
	`DELETE FROM events WHERE stream IN (
		SELECT 'chat:' || id FROM chats WHERE temporary = 1
		UNION ALL SELECT 'run:' || r.id FROM runs r JOIN chats c ON c.id = r.chat_id WHERE c.temporary = 1)`,
	`DELETE FROM attachments WHERE chat_id IN (SELECT id FROM chats WHERE temporary = 1)`,
	`DELETE FROM messages_fts WHERE chat_id IN (SELECT id FROM chats WHERE temporary = 1)`,
	`DELETE FROM chats WHERE temporary = 1`,

	// Uploads that no message holds, then the files of chats and projects that are gone: a delete removes those rows
	// last, and a temporary chat's could be among them.
	`DELETE FROM attachments WHERE project_id IS NULL AND (claimed_at IS NULL OR chat_id IS NULL)`,
	// The null checks count: with no project at all, NULL NOT IN (nothing) is true.
	`DELETE FROM attachments WHERE project_id IS NOT NULL AND project_id NOT IN (SELECT id FROM projects)`,
	`DELETE FROM attachments WHERE chat_id IS NOT NULL AND chat_id NOT IN (SELECT id FROM chats)
		AND NOT EXISTS (SELECT 1 FROM events WHERE stream = 'chat:' || chat_id)`,
	`DELETE FROM rag_vectors WHERE doc_id NOT IN (SELECT id FROM attachments)`,
	// A file whose move out of pending/ isn't done, or failed, is where it belongs in the backup.
	`UPDATE attachments SET text_path = COALESCE(project_id, chat_id) || '/' || id || '.txt'
		WHERE text_path != COALESCE(project_id, chat_id) || '/' || id || '.txt'`,

	// What belongs to this PC. The search settings stay on it too, and SearXNG's address may hold a password.
	`DELETE FROM model_fit`,
	`DELETE FROM hf_picks`,
	`DELETE FROM config WHERE section = 'search'`,

	// The titles' rows are keyed by chats.rowid, which SQLite doesn't promise to keep in a VACUUM.
	`DELETE FROM messages_fts WHERE rowid < 0`,
	`INSERT INTO messages_fts (rowid, chat_id, body) SELECT -rowid, id, title FROM chats WHERE title != ''`,
}

// CopyTo writes a consistent copy of the database to path, which must not exist, without temporary chats, uploads
// that no message holds, and what belongs to this PC (model_fit, hf_picks, the search settings). Writes go on
// meanwhile. On an error nothing is left at path.
func (s *Store) CopyTo(ctx context.Context, path string) error {
	if s.readOnly != nil {
		return ErrReadOnly // a newer schema: what to leave out isn't known
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			err = fs.ErrExist
		}
		return fmt.Errorf("copy database: %w", err)
	}
	err := s.vacuumInto(ctx, path)
	if err == nil {
		err = prune(ctx, path, nil)
	}
	if err != nil {
		for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
			os.Remove(path + suffix) // best effort: the caller's folder goes too
		}
		return fmt.Errorf("copy database: %w", orFull(err))
	}
	return nil
}

// vacuumInto copies the whole database on a reader's connection, which holds up no write.
func (s *Store) vacuumInto(ctx context.Context, path string) error {
	conn, err := s.reader().Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// The copy takes this setting over. Without it, text that SQLite moved while it filled a page stays in the page's
	// free part, where no later delete reaches it.
	if _, err := conn.ExecContext(ctx, "PRAGMA secure_delete = 1"); err != nil {
		return err
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA secure_delete = 0")
	_, err = conn.ExecContext(ctx, "VACUUM INTO ?", path)
	return err
}

// prune runs notCopied and then more (nil = nothing) on the copy at path and leaves it as one file, without a log
// beside it.
func prune(ctx context.Context, path string, more func(tx *sql.Tx) error) error {
	db, err := connect(path, writing)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, statement := range notCopied {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("prune, step %d: %w", i+1, err)
		}
	}
	if more != nil {
		if err := more(tx); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := foldLog(ctx, db); err != nil {
		return err
	}
	return db.Close()
}

// foldLog moves the write-ahead log into the database file and leaves none beside it.
func foldLog(ctx context.Context, db *sql.DB) error {
	var busy, frames, moved int
	if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &frames, &moved); err != nil {
		return err
	}
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode = DELETE").Scan(&mode); err != nil {
		return err
	}
	if busy != 0 || mode != "delete" {
		return fmt.Errorf("the log could not be folded in: busy %d, journal mode %s", busy, mode)
	}
	return nil
}

// orFull is err, as ErrFull when SQLite ran out of room.
func orFull(err error) error {
	var refused *sqlite.Error
	if errors.As(err, &refused) && refused.Code()&0xff == sqlite3.SQLITE_FULL {
		return fmt.Errorf("%w: %w", ErrFull, err)
	}
	return err
}

// Size is about how many bytes a copy of the database takes.
func (s *Store) Size(ctx context.Context) (int64, error) {
	var pages, size int64
	err := s.reader().QueryRowContext(ctx, "SELECT page_count, page_size FROM pragma_page_count(), pragma_page_size()").
		Scan(&pages, &size)
	if err != nil {
		return 0, fmt.Errorf("database size: %w", err)
	}
	return pages * size, nil
}

// CopiedFile is an attachment in a copy.
type CopiedFile struct {
	ID       string
	Folder   string // its chat's or project's id: the folder its file and its text are in
	TextPath string // "<folder>/<id>.txt"; "" = no text
	Kind     string // "text" or "image"
	Size     int64  // of the file, without its text
}

// CopiedAttachments is the text path and the folder of every attachment in the copy at path, with its size.
func CopiedAttachments(ctx context.Context, path string) ([]CopiedFile, error) {
	db, err := connect(path, queryOnly)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	files, err := queryAll(ctx, db, func(r rowScanner) (CopiedFile, error) {
		var f CopiedFile
		var text sql.NullString
		err := r.Scan(&f.ID, &f.Folder, &text, &f.Kind, &f.Size)
		f.TextPath = text.String
		return f, err
	}, `SELECT id, COALESCE(project_id, chat_id), text_path, kind, size FROM attachments ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("copied attachments: %w", err)
	}
	return files, nil
}

// CopiedCounts is how many chats, as the list shows them, and projects the copy at path has.
func CopiedCounts(ctx context.Context, path string) (chats, projects int, err error) {
	db, err := connect(path, queryOnly)
	if err != nil {
		return 0, 0, err
	}
	defer db.Close()
	err = db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM chats WHERE EXISTS (SELECT 1 FROM messages WHERE chat_id = chats.id)),
		(SELECT count(*) FROM projects)`).Scan(&chats, &projects)
	if err != nil {
		return 0, 0, fmt.Errorf("copied counts: %w", err)
	}
	return chats, projects, nil
}
