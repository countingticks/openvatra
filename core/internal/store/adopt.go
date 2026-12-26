package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// ErrDamaged is a database from a backup that isn't what this app writes.
var ErrDamaged = errors.New("the database is damaged")

// Counts is what a database holds, as the lists show it.
type Counts struct{ Chats, Projects int }

// SchemaVersion is the schema version this app writes.
func SchemaVersion() (int, error) {
	steps, err := load(embedded, "migrations")
	return len(steps), err
}

// Choose picks a config section's value for the adopted database from the backup's and this PC's (nil = absent there).
// A nil answer is this PC's.
type Choose func(section string, theirs, ours []byte) []byte

// Adopt checks the database of a backup at path, brings it to this version's schema and makes it this PC's: a new log
// id, so that every window reads everything again, the config sections as choose says, and the live store's rows of what
// belongs to this PC. Temporary chats go. It leaves one file. The errors are ErrDamaged, ErrNewer and ErrFull.
func (s *Store) Adopt(ctx context.Context, path string, choose Choose) (Counts, error) {
	if s.readOnly != nil {
		return Counts{}, ErrReadOnly
	}
	counts, err := s.adopt(ctx, path, choose)
	if err != nil {
		return Counts{}, fmt.Errorf("adopt database: %w", err)
	}
	return counts, nil
}

func (s *Store) adopt(ctx context.Context, path string, choose Choose) (c Counts, err error) {
	steps, err := load(embedded, "migrations")
	if err != nil {
		return c, err
	}
	schema, err := inspect(ctx, path, steps)
	if err != nil {
		return c, damaged(ctx, err)
	}
	if err := upgrade(ctx, path, steps, schema); err != nil {
		return c, damaged(ctx, err)
	}
	if err := prune(ctx, path, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM log_info"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO log_info (id) VALUES (lower(hex(randomblob(16))))"); err != nil {
			return err
		}
		return s.lend(ctx, tx, choose)
	}); err != nil {
		return c, damaged(ctx, err)
	}
	c.Chats, c.Projects, err = CopiedCounts(ctx, path)
	return c, err
}

// LendTo gives the adopted database at path what belongs to this PC as it is now: it may have changed since Adopt.
func (s *Store) LendTo(ctx context.Context, path string, choose Choose) error {
	db, err := connect(path, writing)
	if err != nil {
		return fmt.Errorf("lend to the adopted database: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("lend to the adopted database: %w", err)
	}
	defer tx.Rollback()
	if err := s.lend(ctx, tx, choose); err != nil {
		return fmt.Errorf("lend to the adopted database: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("lend to the adopted database: %w", orFull(err))
	}
	if err := foldLog(ctx, db); err != nil {
		return fmt.Errorf("lend to the adopted database: %w", err)
	}
	return db.Close()
}

// inspect looks at a database that nothing is known about, without writing to it, and answers its schema version.
func inspect(ctx context.Context, path string, steps []string) (schema int, err error) {
	db, err := connect(path, queryOnly)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if schema, err = version(db); err != nil {
		return 0, err
	}
	if schema > len(steps) {
		return 0, ErrNewer
	}
	if schema < 1 {
		return 0, fmt.Errorf("%w: schema version %d", ErrDamaged, schema)
	}

	// The same tables and columns as an empty one of that version, and with them no trigger and no view: either would
	// run with the app's own statements.
	empty, err := sql.Open("sqlite", "file::memory:")
	if err != nil {
		return 0, err
	}
	defer empty.Close()
	empty.SetMaxOpenConns(1) // each connection has a memory of its own
	if err := migrate(empty, steps[:schema], 0); err != nil {
		return 0, err
	}
	want, err := shape(ctx, empty)
	if err != nil {
		return 0, err
	}
	got, err := shape(ctx, db)
	if err != nil {
		return 0, err
	}
	if !slices.Equal(got, want) {
		return 0, fmt.Errorf("%w: its tables aren't those of schema version %d", ErrDamaged, schema)
	}

	var first string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check(1)").Scan(&first); err != nil {
		return 0, err
	}
	if first != "ok" {
		return 0, fmt.Errorf("%w: the integrity check failed", ErrDamaged)
	}
	return schema, nil
}

// shape is everything in a database's schema, one line each: objects, then the columns of the tables. The statement
// itself counts for virtual tables only, which name a module; ALTER TABLE rewrites the others'.
func shape(ctx context.Context, db *sql.DB) ([]string, error) {
	return queryAll(ctx, db, func(r rowScanner) (string, error) {
		var line string
		err := r.Scan(&line)
		return line, err
	}, `SELECT * FROM (SELECT concat_ws(' ', type, name, tbl_name, CASE WHEN sql LIKE 'CREATE VIRTUAL%' THEN sql END) AS line
			FROM sqlite_schema ORDER BY line)
		UNION ALL
		SELECT * FROM (SELECT concat_ws(' ', t.name, t.type, t.wr, t.strict, c.cid, c.name, c.type, c."notnull", c.dflt_value,
			c.pk, c.hidden) AS line
			FROM pragma_table_list t JOIN pragma_table_xinfo(t.name) c WHERE t.schema = 'main' ORDER BY line)`)
}

// uuid is an id as this app makes them. Ids become folder and file names.
var uuid = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// upgrade runs the migrations the database at path doesn't have, then checks its rows.
func upgrade(ctx context.Context, path string, steps []string, schema int) error {
	db, err := connect(path, writing)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := migrate(db, steps, schema); err != nil {
		return err
	}

	var broken int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM pragma_foreign_key_check").Scan(&broken); err != nil {
		return err
	}
	if broken > 0 {
		return fmt.Errorf("%w: %d rows without the row they belong to", ErrDamaged, broken)
	}
	err = db.QueryRowContext(ctx, `SELECT count(*) FROM attachments WHERE text_path != ''
		AND (text_path = COALESCE(project_id, chat_id) || '/' || id || '.txt') IS NOT TRUE`).Scan(&broken)
	if err != nil {
		return err
	}
	if broken > 0 {
		return fmt.Errorf("%w: %d texts of files in another place", ErrDamaged, broken)
	}
	rows, err := db.QueryContext(ctx, `SELECT id FROM chats UNION ALL SELECT id FROM runs UNION ALL SELECT id FROM projects
		UNION ALL SELECT id FROM attachments
		UNION ALL SELECT chat_id FROM attachments WHERE chat_id IS NOT NULL
		UNION ALL SELECT project_id FROM attachments WHERE project_id IS NOT NULL`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		if !uuid.MatchString(id) {
			return fmt.Errorf("%w: an id that isn't one", ErrDamaged)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close() // before the database, which would wait for it
	return db.Close()
}

// ownTables hold what belongs to this PC besides the config.
var ownTables = []string{"model_fit", "hf_picks"}

// lend writes this PC's config sections and rows into the adopted database.
func (s *Store) lend(ctx context.Context, tx *sql.Tx, choose Choose) error {
	theirs, err := configRows(ctx, tx)
	if err != nil {
		return err
	}
	ours, err := configRows(ctx, s.reader())
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM config"); err != nil {
		return err
	}
	names := map[string]bool{}
	for name := range theirs {
		names[name] = true
	}
	for name := range ours {
		names[name] = true
	}
	for name := range names {
		value := choose(name, theirs[name].value, ours[name].value)
		if value == nil {
			value = ours[name].value
		}
		if value == nil {
			continue
		}
		// Above both, so a change based on either one's revision is a conflict.
		rev := max(theirs[name].rev, ours[name].rev) + 1
		if _, err := tx.ExecContext(ctx, "INSERT INTO config (section, rev, value) VALUES (?, ?, ?)", name, rev,
			string(value)); err != nil {
			return err
		}
	}
	for _, table := range ownTables {
		if err := s.copyRows(ctx, tx, table); err != nil {
			return fmt.Errorf("copy %s: %w", table, err)
		}
	}
	return nil
}

type configRow struct {
	rev   int
	value []byte
}

func configRows(ctx context.Context, q querier) (map[string]configRow, error) {
	type named struct {
		name string
		configRow
	}
	list, err := queryAll(ctx, q, func(r rowScanner) (named, error) {
		var n named
		err := r.Scan(&n.name, &n.rev, &n.value)
		return n, err
	}, "SELECT section, rev, value FROM config")
	if err != nil {
		return nil, err
	}
	out := map[string]configRow{}
	for _, n := range list {
		out[n.name] = n.configRow
	}
	return out, nil
}

// copyRows replaces the rows of table, whose schema is the same in both, with the live store's.
func (s *Store) copyRows(ctx context.Context, tx *sql.Tx, table string) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM "+table); err != nil {
		return err
	}
	rows, err := s.reader().QueryContext(ctx, "SELECT * FROM "+table)
	if err != nil {
		return err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return err
	}
	insert := "INSERT INTO " + table + " (" + strings.Join(columns, ", ") + ") VALUES (?" +
		strings.Repeat(", ?", len(columns)-1) + ")"
	values, into := make([]any, len(columns)), make([]any, len(columns))
	for i := range values {
		into[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(into...); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, insert, values...); err != nil {
			return err
		}
	}
	return rows.Err()
}

// damaged is err as ErrDamaged, unless it says something about this PC and not about the file.
func damaged(ctx context.Context, err error) error {
	if ctx.Err() != nil || errors.Is(err, ErrDamaged) || errors.Is(err, ErrNewer) {
		return err
	}
	if err := orFull(err); errors.Is(err, ErrFull) {
		return err
	}
	var file *fs.PathError
	if errors.As(err, &file) {
		return err
	}
	var refused *sqlite.Error
	if errors.As(err, &refused) {
		switch refused.Code() & 0xff {
		case sqlite3.SQLITE_IOERR, sqlite3.SQLITE_NOMEM, sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED, sqlite3.SQLITE_CANTOPEN,
			sqlite3.SQLITE_PERM, sqlite3.SQLITE_READONLY, sqlite3.SQLITE_INTERRUPT:
			return err
		}
	}
	return fmt.Errorf("%w: %w", ErrDamaged, err)
}

// RenameLegacy gives an old chats.db its new name, as Open does; nil when there is nothing to rename. For a restore,
// which moves the database by its name before anything opens it.
func RenameLegacy(dir string) error {
	_, err := resolvePath(filepath.Clean(dir))
	return err
}
