package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/event"
)

// copied is a finished copy of s, opened alone as a backup's reader would.
func copied(t *testing.T, s *Store) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "copy.db")
	if err := s.CopyTo(ctx, path); err != nil {
		t.Fatal(err)
	}
	db, err := connect(path, queryOnly)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, path
}

// column is the first column of query's rows.
func column(t *testing.T, db *sql.DB, query string, args ...any) []string {
	t.Helper()
	got, err := queryAll(ctx, db, func(r rowScanner) (string, error) {
		var v string
		err := r.Scan(&v)
		return v, err
	}, query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return got
}

func wantColumn(t *testing.T, db *sql.DB, what string, want []string, query string, args ...any) {
	t.Helper()
	if got := column(t, db, query, args...); !slices.Equal(got, want) {
		t.Errorf("%s = %q, want %q", what, got, want)
	}
}

// sendFile gives chatID a message with a file whose row is at the given chat and text path ("" = none yet).
func sendFile(t *testing.T, s *Store, chatID, rowChat, textPath string) (id string) {
	t.Helper()
	id = NewID()
	must(0, s.InsertAttachment(ctx, AttachmentRow{ID: id, ChatID: rowChat, Kind: "text", Name: "f.txt",
		Mime: "text/plain", Size: 5, TextPath: strings.ReplaceAll(textPath, "<id>", id), CreatedAt: s.clock().UnixMilli()}))
	queueFilesRun(t, s, chatID, "see the file", event.Attachment{ID: id, Kind: "text", Name: "f.txt"})
	return id
}

func TestACopyHasTheChatsAndNoTemporaryOne(t *testing.T) {
	s := newStore(t)
	secret := fillChat(t, s, event.ChatCreated{Model: "m1", Profile: "chat", Temporary: true})
	secretFile := sendFile(t, s, secret, secret, secret+"/<id>.txt")
	unmoved := sendFile(t, s, secret, "", "pending/<id>.txt") // sent, and its move isn't done
	must(0, s.PutRagVectors(ctx, secretFile, "e", 1, ragRows(0)))
	kept := fillChat(t, s, event.ChatCreated{Model: "m1", Profile: "chat"})
	saved := fillChat(t, s, event.ChatCreated{Model: "m1", Profile: "chat", Temporary: true})
	appendTo(t, s, "chat:"+saved, event.ChatTemporary{})
	project := newProject(t, s, "Thesis")

	db, path := copied(t, s)
	wantColumn(t, db, "chats", []string{kept, saved}, "SELECT id FROM chats ORDER BY created_at")
	wantColumn(t, db, "projects", []string{project}, "SELECT id FROM projects")
	if chats, projects, err := CopiedCounts(ctx, path); err != nil || chats != 2 || projects != 1 {
		t.Errorf("CopiedCounts = %d, %d, %v, want 2 and 1", chats, projects, err)
	}
	for table, query := range map[string]string{
		"events":      "SELECT type FROM events WHERE stream = 'chat:' || ?1 OR data ->> '$.chatId' = ?1",
		"runs":        "SELECT id FROM runs WHERE chat_id = ?",
		"messages":    "SELECT seq FROM messages WHERE chat_id = ?",
		"requests":    "SELECT request_id FROM requests WHERE chat_id = ?",
		"search":      "SELECT rowid FROM messages_fts WHERE chat_id = ?",
		"attachments": "SELECT id FROM attachments WHERE chat_id = ?",
	} {
		wantColumn(t, db, "the temporary chat's "+table, []string{}, query, secret)
	}
	wantColumn(t, db, "its files", []string{}, "SELECT id FROM attachments WHERE id IN (?, ?)", secretFile, unmoved)
	wantColumn(t, db, "its vectors", []string{}, "SELECT doc_id FROM rag_vectors")

	// Everything else is there as it was.
	for _, table := range []string{"events", "runs", "messages", "requests"} {
		where := " WHERE chat_id != '" + secret + "'"
		if table == "events" {
			where = " WHERE stream != 'chat:" + secret + "' AND COALESCE(data ->> '$.chatId', '') != '" + secret + "'"
		}
		wantColumn(t, db, "the rows of "+table, column(t, s.reader(), "SELECT count(*) FROM "+table+where),
			"SELECT count(*) FROM "+table)
	}
	// The live chat is untouched.
	if !readChat(t, s, secret).Temporary {
		t.Error("the copy changed the store")
	}
}

func TestACopyLeavesNoTemporaryTextInItsBytes(t *testing.T) {
	const marker = "zanzibarmarker"
	s := newStore(t)
	// First of all, so its text goes through the pages that the copy fills and splits before the others.
	for range 3 {
		secret := NewID()
		appendTo(t, s, "chat:"+secret, event.ChatCreated{Model: "m1", Profile: "chat", Temporary: true})
		for i := range 40 {
			queueRun(t, s, secret, NewID(), fmt.Sprintf("%s %d %s", marker, i, strings.Repeat("x", i*37)))
		}
		for i := range 60 {
			newChat(t, s, fmt.Sprintf("ordinary %d %s", i, strings.Repeat("y", i*11)))
		}
	}
	_, path := copied(t, s)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if n := bytes.Count(data, []byte(marker)); n != 0 {
		t.Errorf("the copy holds the marker %d times", n)
	}
	if !bytes.Contains(data, []byte("ordinary 59")) {
		t.Error("the copy lost an ordinary chat")
	}
	var on int
	if err := s.reader().QueryRow("PRAGMA secure_delete").Scan(&on); err != nil || on != 0 {
		t.Errorf("a reader's secure_delete after the copy = %d, %v, want 0 again", on, err)
	}
}

func TestACopyHasTheFilesThatMessagesAndProjectsHold(t *testing.T) {
	s := newStore(t)
	chatID, _ := newChat(t, s, "hello")
	project := newProject(t, s, "Thesis")
	add := func(r AttachmentRow) string {
		r.ID, r.Kind, r.Name, r.Mime = NewID(), "text", "f.txt", "text/plain"
		r.CreatedAt = s.clock().UnixMilli()
		r.TextPath = strings.ReplaceAll(r.TextPath, "<id>", r.ID)
		must(0, s.InsertAttachment(ctx, r))
		return r.ID
	}
	sent := sendFile(t, s, chatID, chatID, chatID+"/<id>.txt")
	moving := sendFile(t, s, chatID, "", "pending/<id>.txt")    // its message is saved, its row not moved yet
	stuck := sendFile(t, s, chatID, chatID, "pending/<id>.txt") // its move failed
	picture := sendFile(t, s, chatID, chatID, "")               // no text
	thesis := add(AttachmentRow{ProjectID: project, ClaimedAt: 1, Size: 7, TextPath: project + "/<id>.txt"})
	add(AttachmentRow{TextPath: "pending/<id>.txt"})                   // never sent
	add(AttachmentRow{ChatID: chatID, TextPath: chatID + "/<id>.txt"}) // for the chat, never sent
	lost := NewID()
	add(AttachmentRow{ChatID: lost, ClaimedAt: 1, TextPath: lost + "/<id>.txt"})    // its chat was deleted
	add(AttachmentRow{ProjectID: lost, ClaimedAt: 1, TextPath: lost + "/<id>.txt"}) // its project was deleted

	db, path := copied(t, s)
	got, err := CopiedAttachments(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	inChat := func(id string) CopiedFile {
		return CopiedFile{ID: id, Folder: chatID, TextPath: chatID + "/" + id + ".txt", Kind: "text", Size: 5}
	}
	noText := inChat(picture)
	noText.TextPath = ""
	want := []CopiedFile{inChat(sent), inChat(moving), inChat(stuck), noText,
		{ID: thesis, Folder: project, TextPath: project + "/" + thesis + ".txt", Kind: "text", Size: 7}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("CopiedAttachments =\n%+v\nwant\n%+v", got, want)
	}
	wantColumn(t, db, "the chat of the moving file", []string{chatID}, "SELECT chat_id FROM attachments WHERE id = ?", moving)
}

func TestACopyHasTheFilesWithoutAnyProjectOrAnyChat(t *testing.T) {
	s := newStore(t)
	chatID, _ := newChat(t, s, "hello")
	sent := sendFile(t, s, chatID, chatID, chatID+"/<id>.txt")
	db, _ := copied(t, s)
	wantColumn(t, db, "files without a project", []string{sent}, "SELECT id FROM attachments")

	s = newStore(t)
	project := newProject(t, s, "Thesis")
	must(0, s.InsertAttachment(ctx, AttachmentRow{ID: sent, ProjectID: project, Kind: "text", ClaimedAt: 1}))
	db, _ = copied(t, s)
	wantColumn(t, db, "files without a chat", []string{sent}, "SELECT id FROM attachments")
}

func TestACopyHasNothingOfThisPC(t *testing.T) {
	s := newStore(t)
	m, p := fitFixture()
	must(0, s.SaveHFPick(ctx, pickFixture("p1", time.UnixMilli(1000), "a.gguf")))
	must(0, s.RecordFitSpeed(ctx, m, p, 20))
	for _, section := range []string{"chat", "provider.llamacpp", "search"} {
		if _, err := s.writer().Exec(`INSERT INTO config VALUES (?, 1, '{"searxngUrl":"http://me:hunter2@localhost"}')`,
			section); err != nil {
			t.Fatal(err)
		}
	}
	db, _ := copied(t, s)
	wantColumn(t, db, "model_fit", []string{"0"}, "SELECT count(*) FROM model_fit")
	wantColumn(t, db, "hf_picks", []string{"0"}, "SELECT count(*) FROM hf_picks")
	wantColumn(t, db, "config", []string{"chat", "provider.llamacpp"}, "SELECT section FROM config ORDER BY section")
	if got := row(t, s, "SELECT (SELECT count(*) FROM model_fit), (SELECT count(*) FROM hf_picks), (SELECT count(*) FROM config)"); !strings.Contains(got, "1 1 3") {
		t.Errorf("the store's own rows = %s, want them kept", got)
	}
}

func TestAChatRenamedInACopyIsFoundByItsNewTitleOnly(t *testing.T) {
	s := newStore(t)
	first := fillChat(t, s, event.ChatCreated{Model: "m1", Profile: "chat"})
	second, _ := newChat(t, s, "penguin")
	// This SQLite keeps the rowids in a VACUUM. Titles under other keys are what one that doesn't would leave.
	if _, err := s.writer().Exec(`INSERT INTO messages_fts (rowid, chat_id, body)
		SELECT rowid - 100, chat_id, body FROM messages_fts WHERE rowid < 0`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.writer().Exec("DELETE FROM messages_fts WHERE rowid BETWEEN -100 AND -1"); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	if err := s.CopyTo(ctx, filepath.Join(dir, FileName)); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(dir, event.NewBus(64))
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if got := hitIDs(search(t, restored, "walrus title")); !slices.Equal(got, []string{first}) {
		t.Fatalf("search for the title in the copy = %v, want the chat", got)
	}
	appendTo(t, restored, "chat:"+first, event.ChatTitled{Title: "Ostrich", Source: "user"})
	if got := hitIDs(search(t, restored, "ostrich")); !slices.Equal(got, []string{first}) {
		t.Errorf("search for the new title = %v, want the chat", got)
	}
	if got := hitIDs(search(t, restored, "title")); len(got) != 0 {
		t.Errorf("search for the old title = %v, want none", got)
	}
	if got := hitIDs(search(t, restored, "penguin")); !slices.Equal(got, []string{second}) {
		t.Errorf("search for the other chat = %v", got)
	}
}

// bulk makes the database big enough that a copy takes a while.
func bulk(t *testing.T, s *Store, megabytes int) {
	t.Helper()
	chatID, _ := newChat(t, s, "bulk")
	if _, err := s.writer().Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO events (time, stream, type, v, data)
		SELECT 0, 'chat:' || ?, 'x', 1, json_object('t', hex(randomblob(2000))) FROM n`, megabytes*250, chatID); err != nil {
		t.Fatal(err)
	}
}

func TestACopyMadeWhileChatsGoOnIsWhole(t *testing.T) {
	s := newStore(t)
	bulk(t, s, 20)
	stop, stopped := make(chan struct{}), make(chan error, 1)
	first := make(chan struct{})
	go func() {
		for i := 0; ; i++ {
			chatID := NewID()
			_, err := s.Log().Append(ctx, "chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat"},
				event.ChatTitled{Title: fmt.Sprintf("busy %d", i), Source: "auto"})
			if i == 0 {
				close(first)
			}
			select {
			case <-stop:
				stopped <- err
				return
			default:
			}
			if err != nil {
				stopped <- err
				return
			}
		}
	}()
	<-first
	db, path := copied(t, s)
	close(stop)
	if err := <-stopped; err != nil {
		t.Errorf("a write during the copy: %v", err)
	}

	wantColumn(t, db, "integrity_check", []string{"ok"}, "PRAGMA integrity_check")
	wantColumn(t, db, "foreign_key_check", []string{}, "SELECT \"table\" FROM pragma_foreign_key_check()")
	wantColumn(t, db, "chats without their event", []string{},
		"SELECT id FROM chats WHERE NOT EXISTS (SELECT 1 FROM events WHERE stream = 'chat:' || id)")
	db.Close()
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Errorf("the copy's folder has %v, %v, want one file", entries, err)
	}
	info, err := os.Stat(path)
	if size := must(s.Size(ctx)); err != nil || info.Size() > size || info.Size() < size/2 {
		t.Errorf("the copy has %d bytes, Size said %d", info.Size(), size)
	}
}

func TestACancelledCopyLeavesNothing(t *testing.T) {
	s := newStore(t)
	bulk(t, s, 40)
	dir := t.TempDir()
	path := filepath.Join(dir, "copy.db")
	copyCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	watched := make(chan struct{})
	go func() { // cancels once the copy's file is there
		defer close(watched)
		for copyCtx.Err() == nil {
			if info, err := os.Stat(path); err == nil && info.Size() > 0 {
				cancel()
			}
		}
	}()
	err := s.CopyTo(copyCtx, path)
	cancel()
	<-watched
	if err == nil {
		t.Fatal("the copy went on after the cancel")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("left behind: %v, %v", entries, err)
	}
	if err := s.CopyTo(ctx, path); err != nil { // the connection it was cancelled on still works
		t.Errorf("a copy after a cancelled one: %v", err)
	}
}

func TestACopyNeverReplacesAFile(t *testing.T) {
	s := newStore(t)
	path := filepath.Join(t.TempDir(), "mine.db")
	if err := os.WriteFile(path, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.CopyTo(ctx, path); !errors.Is(err, fs.ErrExist) {
		t.Errorf("CopyTo = %v, want ErrExist", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "mine" {
		t.Errorf("the file is %q, %v, want it untouched", got, err)
	}
}

func TestAFullDriveIsErrFull(t *testing.T) {
	s := newStore(t)
	if _, err := s.writer().Exec("PRAGMA max_page_count = 1"); err != nil { // the smallest it allows: today's size
		t.Fatal(err)
	}
	_, err := s.writer().Exec("INSERT INTO config VALUES ('big', 1, hex(zeroblob(1000000)))")
	if err == nil || !errors.Is(orFull(err), ErrFull) {
		t.Errorf("orFull(%v) is not ErrFull", err)
	}
	if err := errors.New("other"); errors.Is(orFull(err), ErrFull) {
		t.Error("another error is ErrFull")
	}
}
