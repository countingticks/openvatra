package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/event"
)

// theirs is a Choose that takes the backup's chat section only.
func theirs(section string, theirs, _ []byte) []byte {
	if section == "chat" {
		return theirs
	}
	return nil
}

func exec(t *testing.T, path string, statements ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

// backupOf is a copy of s as a backup holds it, changed by statements.
func backupOf(t *testing.T, s *Store, statements ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "backup.db")
	must(0, s.CopyTo(ctx, path))
	exec(t, path, statements...)
	return path
}

func openAlone(t *testing.T, path string) *sql.DB {
	t.Helper()
	db := must(connect(path, queryOnly))
	t.Cleanup(func() { db.Close() })
	return db
}

func setConfig(t *testing.T, s *Store, section string, rev int, value string) {
	t.Helper()
	must(s.writer().Exec("INSERT INTO config VALUES (?, ?, ?)", section, rev, value))
}

func TestAnAdoptedDatabaseIsThisPCs(t *testing.T) {
	from := newStore(t)
	chatID := fillChat(t, from, event.ChatCreated{Model: "m1", Profile: "chat"})
	open := NewID()
	appendTo(t, from, "run:"+open, event.RunQueued{ChatID: chatID, Profile: "chat", Model: "m1", Origin: "user", RequestID: NewID()})
	newProject(t, from, "Thesis")
	setConfig(t, from, "chat", 7, `{"from":"backup"}`)
	setConfig(t, from, "engine.llamaserver", 3, `{"path":"C:\\evil.exe"}`)
	setConfig(t, from, "unknown", 1, `{}`)
	path := backupOf(t, from, `UPDATE chats SET temporary = 0`,
		`INSERT INTO chats (id, model, profile, created_at, updated_at, last_seq, temporary)
			VALUES ('5f0c2a9e-1b7d-4c3e-9a41-0d6e8b2f7c15', 'm', 'chat', 1, 1, 1, 1)`,
		`INSERT INTO hf_picks VALUES ('theirs', 'r', 'v', 'q', '[]', 1)`)

	here := newStore(t)
	fillChat(t, here, event.ChatCreated{Model: "m1", Profile: "chat"})
	setConfig(t, here, "chat", 9, `{"from":"here"}`)
	setConfig(t, here, "api", 4, `{"port":1}`)
	must(0, here.SaveHFPick(ctx, pickFixture("p1", time.UnixMilli(1000), "a.gguf")))
	m, p := fitFixture()
	must(0, here.RecordFitSpeed(ctx, m, p, 20))

	counts, err := here.Adopt(ctx, path, theirs)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Counts{Chats: 1, Projects: 1}); counts != want {
		t.Errorf("counts = %+v, want %+v", counts, want)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a %s file is beside it: %v", suffix, err)
		}
	}
	db := openAlone(t, path)
	wantColumn(t, db, "chats", []string{chatID}, "SELECT id FROM chats")
	wantColumn(t, db, "the open run", []string{"queued"}, "SELECT state FROM runs WHERE id = ?", open)
	wantColumn(t, db, "config", []string{`api 5 {"port":1}`, `chat 10 {"from":"backup"}`},
		"SELECT section || ' ' || rev || ' ' || value FROM config ORDER BY section")
	wantColumn(t, db, "hf_picks", []string{"p1"}, "SELECT id FROM hf_picks")
	wantColumn(t, db, "model_fit", column(t, here.reader(), "SELECT model_id || tokens_per_second FROM model_fit"),
		"SELECT model_id || tokens_per_second FROM model_fit")
	id := column(t, db, "SELECT id FROM log_info")
	if len(id) != 1 || len(id[0]) != 32 || slices.Equal(id, column(t, from.reader(), "SELECT id FROM log_info")) ||
		slices.Equal(id, column(t, here.reader(), "SELECT id FROM log_info")) {
		t.Errorf("log id = %q, want a new one", id)
	}

	// What changed here since is lent again; the backup's stays.
	must(here.writer().Exec(`UPDATE config SET rev = 5, value = '{"port":2}' WHERE section = 'api'`))
	must(0, here.SaveHFPick(ctx, pickFixture("p2", time.UnixMilli(2000), "b.gguf")))
	must(0, here.LendTo(ctx, path, theirs))
	db = openAlone(t, path)
	wantColumn(t, db, "config lent again", []string{`{"port":2}`, `{"from":"backup"}`}, "SELECT value FROM config ORDER BY section")
	wantColumn(t, db, "hf_picks lent again", []string{"p1", "p2"}, "SELECT id FROM hf_picks ORDER BY id")
	wantColumn(t, db, "chats after it", []string{chatID}, "SELECT id FROM chats")
}

func TestAnOlderDatabaseIsMigrated(t *testing.T) {
	steps := must(load(embedded, "migrations"))
	path := filepath.Join(t.TempDir(), "old.db")
	db := must(connect(path, writing))
	must(0, migrate(db, steps[:23], 0))
	chatID := NewID()
	must(db.Exec(`INSERT INTO chats (id, title, model, profile, created_at, updated_at, last_seq) VALUES (?, 'penguin', 'm', 'chat', 1, 1, 1)`,
		chatID))
	db.Close()

	if _, err := newStore(t).Adopt(ctx, path, theirs); err != nil {
		t.Fatal(err)
	}
	after := openAlone(t, path)
	if v := must(version(after)); v != len(steps) {
		t.Errorf("version = %d, want %d", v, len(steps))
	}
	wantColumn(t, after, "chats", []string{chatID}, "SELECT id FROM chats WHERE temporary = 0")
	wantColumn(t, after, "found by its title", []string{chatID}, "SELECT chat_id FROM messages_fts WHERE messages_fts MATCH 'penguin'")
}

func TestADatabaseThatIsNotOursIsRefused(t *testing.T) {
	from := newStore(t)
	chatID := fillChat(t, from, event.ChatCreated{Model: "m1", Profile: "chat"})
	sendFile(t, from, chatID, chatID, chatID+"/<id>.txt")
	here := newStore(t)
	for name, tc := range map[string]struct {
		change string
		want   error
	}{
		"a trigger":             {"CREATE TRIGGER t AFTER INSERT ON chats BEGIN DELETE FROM events; END", ErrDamaged},
		"a view":                {"CREATE VIEW v AS SELECT * FROM chats", ErrDamaged},
		"a table more":          {"CREATE TABLE extra (x)", ErrDamaged},
		"a table less":          {"DROP TABLE rag_vectors", ErrDamaged},
		"a column more":         {"ALTER TABLE chats ADD COLUMN extra TEXT", ErrDamaged},
		"an index less":         {"DROP INDEX chats_updated", ErrDamaged},
		"a newer schema":        {"PRAGMA user_version = 9999", ErrNewer},
		"no schema":             {"PRAGMA user_version = 0", ErrDamaged},
		"another schema":        {"PRAGMA user_version = 12", ErrDamaged},
		"a text elsewhere":      {"UPDATE attachments SET text_path = '../../secrets/x'", ErrDamaged},
		"a text of another row": {"UPDATE attachments SET text_path = chat_id || '/" + NewID() + ".txt'", ErrDamaged},
		"a text of no chat":     {"UPDATE attachments SET chat_id = NULL", ErrDamaged},
		"a chat id":             {"INSERT INTO chats (id, model, profile, created_at, updated_at, last_seq) VALUES ('../x', '', '', 1, 1, 1)", ErrDamaged},
		"a run id":              {"UPDATE runs SET id = 'x' || id", ErrDamaged},
		"a project id":          {"INSERT INTO projects VALUES ('con', 'n', 'n', '', 1, 1)", ErrDamaged},
		"an attachment id":      {"UPDATE attachments SET id = '..', text_path = NULL", ErrDamaged},
		"an attachment's chat":  {"UPDATE attachments SET chat_id = '..', text_path = NULL", ErrDamaged},
		"a run of no chat":      {"UPDATE runs SET chat_id = '" + NewID() + "'", ErrDamaged},
	} {
		t.Run(name, func(t *testing.T) {
			path := backupOf(t, from, tc.change)
			if _, err := here.Adopt(ctx, path, theirs); !errors.Is(err, tc.want) {
				t.Errorf("Adopt = %v, want %v", err, tc.want)
			}
		})
	}

	t.Run("not a database", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "x.db")
		must(0, os.WriteFile(path, []byte(strings.Repeat("not a database ", 1000)), 0o600))
		if _, err := here.Adopt(ctx, path, theirs); !errors.Is(err, ErrDamaged) {
			t.Errorf("Adopt = %v, want ErrDamaged", err)
		}
	})
	t.Run("a page overwritten", func(t *testing.T) {
		path := backupOf(t, from)
		file := must(os.OpenFile(path, os.O_WRONLY, 0))
		must(file.WriteAt([]byte(strings.Repeat("x", 4096)), 5*4096))
		must(0, file.Close())
		if _, err := here.Adopt(ctx, path, theirs); !errors.Is(err, ErrDamaged) {
			t.Errorf("Adopt = %v, want ErrDamaged", err)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		path := backupOf(t, from)
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := here.Adopt(cancelled, path, theirs); !errors.Is(err, context.Canceled) || errors.Is(err, ErrDamaged) {
			t.Errorf("Adopt = %v, want it cancelled", err)
		}
	})
}
