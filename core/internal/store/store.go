// Package store is OpenVatra's own database (openvatra.db): SQLite through a pure-Go driver, so no C compiler is needed.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/countingticks/openvatra/core/internal/event"
	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

//go:embed migrations/*.sql
var embedded embed.FS

// FileName is the database file inside the data folder.
const FileName = "openvatra.db"

// legacyFileName is what the database was called while it held only chats.
const legacyFileName = "chats.db"

// ErrNewer is wrapped by ReadOnly's error: the database was written by a newer OpenVatra.
var ErrNewer = errors.New("database is newer than this version")

// Store owns the connections. Writes go through one connection so they never fight over SQLite's single write lock;
// reads use a small pool of their own, which WAL lets run beside the writer.
type Store struct {
	w, r      *sql.DB
	readOnly  error
	renameErr error            // why chats.db kept its old name this run; nil when nothing was wrong
	now       func() time.Time // nil = real clock; tests set it
	bus       *event.Bus
	// appendMu is held from the start of every transaction that appends events until its publish returns, so the
	// bus sees events in seq order.
	appendMu   sync.Mutex
	projectors []event.Projector // guarded by appendMu
}

// Open creates the data folder if needed, opens openvatra.db inside it (renaming an old chats.db) and brings it up to date. A database from a newer
// version is opened read-only instead (see ReadOnly): a downgrade must never rewrite data it doesn't understand.
// Durable events are published on bus after they commit; a nil bus is a wiring bug and panics.
func Open(dir string, bus *event.Bus) (*Store, error) {
	return open(dir, bus, embedded, "migrations")
}

func open(dir string, bus *event.Bus, migrations fs.FS, root string) (*Store, error) {
	if bus == nil {
		panic("store: Open with a nil bus")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create data folder: %w", err)
	}
	path, renameErr := resolvePath(dir)

	steps, err := load(migrations, root)
	if err != nil {
		return nil, err
	}
	w, err := connect(path, writing)
	if err != nil {
		return nil, err
	}
	current, err := version(w)
	if err != nil {
		w.Close()
		return nil, err
	}

	s := &Store{w: w, renameErr: renameErr, bus: bus}
	if current > len(steps) {
		// Reopen with writes switched off at the SQLite level, so even a bug can't modify the newer data.
		w.Close()
		if s.w, err = connect(path, queryOnly); err != nil {
			return nil, err
		}
		s.readOnly = fmt.Errorf("%w: it was saved by schema version %d and this version knows %d; "+
			"update OpenVatra to use your chats again", ErrNewer, current, len(steps))
	} else if err := migrate(w, steps, current); err != nil {
		w.Close()
		return nil, err
	}

	readers := reading
	if s.readOnly != nil {
		readers = queryOnly
	}
	if s.r, err = connect(path, readers); err != nil {
		s.w.Close()
		return nil, err
	}
	s.w.SetMaxOpenConns(1)
	s.r.SetMaxOpenConns(4)
	if s.readOnly == nil {
		s.AddProjector(chatViews{})
	}
	return s, nil
}

// RenameErr is nil when nothing needed renaming or the rename worked; otherwise why chats.db was kept this run.
func (s *Store) RenameErr() error { return s.renameErr }

// resolvePath picks the database file. An old chats.db is renamed in place once its WAL is folded into it: renaming
// the main file while a non-empty -wal stays behind would orphan the newest writes. On any failure nothing is
// copied or deleted and the old name is used for this run.
func resolvePath(dir string) (string, error) {
	path := filepath.Join(dir, FileName)
	legacy := filepath.Join(dir, legacyFileName)
	if fi, err := os.Stat(path); err == nil && !fi.IsDir() { // a folder in the way is a rename failure, below
		return path, nil
	}
	if _, err := os.Stat(legacy); err != nil {
		return path, nil
	}
	if err := renameLegacy(legacy, path); err != nil {
		return legacy, err
	}
	return path, nil
}

func renameLegacy(legacy, path string) error {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(legacy))
	if err != nil {
		return err
	}
	_, err = db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("checkpoint: %w", err)
	}
	if fi, err := os.Stat(legacy + "-wal"); err == nil && fi.Size() > 0 {
		return errors.New("write-ahead log is not empty after checkpoint")
	}
	if err := os.Rename(legacy, path); err != nil {
		return err
	}
	os.Remove(legacy + "-wal") // best effort: both are empty or stale once the checkpoint closed cleanly
	os.Remove(legacy + "-shm")
	return nil
}

// use is what a pool of connections is for.
type use int

const (
	writing   use = iota
	reading       // beside a writer
	queryOnly     // a database from a newer version
)

// connect opens a pool on the file. The pragmas ride in the DSN so every new connection gets them: a pragma run once
// with Exec would only reach the one connection that happened to serve it.
func connect(path string, u use) (*sql.DB, error) {
	q := url.Values{}
	q.Add("_pragma", "foreign_keys(1)") // SQLite ignores foreign keys unless asked, per connection
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "trusted_schema(0)") // a database can come from a backup file: its schema may call no risky function
	if u == queryOnly {
		q.Add("_pragma", "query_only(1)")
	} else {
		// WAL: writes go to a side log, so readers never wait for the writer (and the writer never waits for readers).
		q.Add("_pragma", "journal_mode(WAL)")
		q.Add("_pragma", "synchronous(NORMAL)") // safe with WAL; a power cut can lose the last commit, never corrupt
	}
	if u == writing {
		q.Add("_pragma", "secure_delete(1)") // what a delete frees is overwritten with zeros, not only marked free
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?"+q.Encode())
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := db.Ping(); err != nil { // opens the first connection now, so a bad path fails here
		db.Close()
		return nil, fmt.Errorf("open database: %w", err)
	}
	return db, nil
}

// CutWAL moves the write-ahead log into the database file and empties it, so what a delete removed is in neither. When
// it can't (a reader is at work), a later call or the last connection's close does it.
func (s *Store) CutWAL(ctx context.Context) {
	if s.readOnly != nil {
		return
	}
	// The delete before it is committed whatever became of its request.
	_, _ = s.writer().ExecContext(context.WithoutCancel(ctx), "PRAGMA wal_checkpoint(TRUNCATE)")
}

// Close closes both pools.
func (s *Store) Close() error {
	return errors.Join(s.r.Close(), s.w.Close())
}

// ReadOnly is nil normally, or an explanation fit to show the user when the database is newer than this version.
func (s *Store) ReadOnly() error { return s.readOnly }

// Version is the schema version in the file (PRAGMA user_version).
func (s *Store) Version() (int, error) { return version(s.r) }

// reader and writer are for the query code in this package; callers outside use the store's functions.
func (s *Store) reader() *sql.DB { return s.r }
func (s *Store) writer() *sql.DB { return s.w }

// load reads "0001_name.sql", "0002_name.sql", ... in order. Numbers must run 1, 2, 3 with no gaps: the position is
// the schema version, so a gap would silently skip a migration on old databases.
func load(fsys fs.FS, root string) ([]string, error) {
	entries, err := fs.ReadDir(fsys, root)
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	steps := make([]string, 0, len(names))
	for i, name := range names {
		num, _, _ := strings.Cut(name, "_")
		if n, err := strconv.Atoi(num); err != nil || n != i+1 {
			return nil, fmt.Errorf("migration %q: expected number %d", name, i+1)
		}
		body, err := fs.ReadFile(fsys, root+"/"+name)
		if err != nil {
			return nil, err
		}
		steps = append(steps, string(body))
	}
	return steps, nil
}

func version(db *sql.DB) (int, error) {
	var v int
	if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	return v, nil
}

// migrate applies every step after `current`, each in its own transaction together with the version bump, so a
// failure leaves the database exactly at the last good version.
func migrate(db *sql.DB, steps []string, current int) error {
	for i := current; i < len(steps); i++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(steps[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		// PRAGMA can't take a bound parameter; i+1 is an int we computed, so formatting it in is safe.
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
	}
	return nil
}
