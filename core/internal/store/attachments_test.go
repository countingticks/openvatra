package store

import (
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/countingticks/openvatra/core/internal/event"
)

func attachmentFixture(id, chatID string, created int64) AttachmentRow {
	r := AttachmentRow{ID: id, ChatID: chatID, Kind: "text", Name: "notes.md", Mime: "text/plain; charset=utf-8",
		Size: 12, Tokens: 7, CreatedAt: created}
	if chatID == "" {
		r.TextPath = "pending/" + id + ".txt"
	} else {
		r.TextPath = chatID + "/" + id + ".txt"
	}
	return r
}

func attachmentIDs(rows []AttachmentRow) []string {
	ids := []string{}
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	return ids
}

func sameIDs(t *testing.T, what string, got []AttachmentRow, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if ids := attachmentIDs(got); !reflect.DeepEqual(ids, want) {
		t.Fatalf("%s = %v, want %v", what, ids, want)
	}
}

func TestAttachmentRoundTripsFieldForField(t *testing.T) {
	s := newStore(t)
	sent := attachmentFixture("a", "chat-1", 1000)
	sent.Kind, sent.Mime, sent.Size, sent.Tokens, sent.ClaimedAt = "image", "image/png", 4096, 300, 7
	pending := attachmentFixture("b", "", 2000)
	pending.TextPath = ""
	must(0, s.InsertAttachment(ctx, sent))
	must(0, s.InsertAttachment(ctx, pending))

	if got := must(s.Attachment(ctx, "a")); got != sent {
		t.Fatalf("sent = %+v, want %+v", got, sent)
	}
	got := must(s.Attachment(ctx, "b"))
	if got != pending || got.ChatID != "" || got.TextPath != "" {
		t.Fatalf("pending = %+v, want %+v", got, pending)
	}
}

func TestMigration0016ClaimsEveryAttachmentAnInputNames(t *testing.T) {
	dir := t.TempDir()
	old, err := open(dir, event.NewBus(16), embeddedUpTo(t, 15), "migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO attachments (id, chat_id, kind, name, mime, size, tokens, created_at)
			VALUES ('a', 'c1', 'text', 'a.md', 'text/plain', 1, 1, 100),
				('b', 'c1', 'text', 'b.md', 'text/plain', 1, 1, 200),
				('p', NULL, 'text', 'p.md', 'text/plain', 1, 1, 300)`,
		`INSERT INTO events (seq, time, stream, type, v, data) VALUES (1, 150, 'run:r1', 'input.received', 1,
			'{"chatId":"c1","text":"hi","requestId":"q1","attachments":[{"id":"a","kind":"text","name":"a.md","size":1,"mime":"text/plain","tokens":1}]}')`,
	} {
		if _, err := old.writer().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	old.Close()

	s := openPicksStore(t, dir)
	defer s.Close()
	for id, want := range map[string]int64{"a": 100, "b": 0, "p": 0} {
		if got := must(s.Attachment(ctx, id)).ClaimedAt; got != want {
			t.Errorf("%s claimed at %d, want %d", id, got, want)
		}
	}
}

func TestAttachmentOfAnUnknownIDIsNotFound(t *testing.T) {
	s := newStore(t)
	if _, err := s.Attachment(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestSetAttachmentChatAndTextPath(t *testing.T) {
	s := newStore(t)
	must(0, s.InsertAttachment(ctx, attachmentFixture("a", "", 1000)))

	must(0, s.SetAttachmentChat(ctx, "a", "chat-1", "chat-1/a.txt"))
	if got := must(s.Attachment(ctx, "a")); got.ChatID != "chat-1" || got.TextPath != "chat-1/a.txt" {
		t.Fatalf("row = %+v", got)
	}

	must(0, s.SetAttachmentTextPath(ctx, "a", "pending/a.txt"))
	if got := must(s.Attachment(ctx, "a")); got.TextPath != "pending/a.txt" {
		t.Fatalf("text path = %q", got.TextPath)
	}
	if err := s.SetAttachmentChat(ctx, "nope", "chat-1", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("set chat: %v", err)
	}
	if err := s.SetAttachmentTextPath(ctx, "nope", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("set text path: %v", err)
	}
}

func TestTakeUnclaimedAttachmentsDeletesOnlyOlderUnclaimedRows(t *testing.T) {
	s := newStore(t)
	claimed := attachmentFixture("chat-claimed", "chat-1", 1000)
	claimed.ClaimedAt = 1500
	for _, r := range []AttachmentRow{
		attachmentFixture("pending-new", "", 3000),
		attachmentFixture("pending-old", "", 1000),
		attachmentFixture("chat-old", "chat-1", 1000),
		claimed,
	} {
		must(0, s.InsertAttachment(ctx, r))
	}
	sameIDs(t, "taken", must(s.TakeUnclaimedAttachments(ctx, 3000)), "chat-old", "pending-old")
	sameIDs(t, "taken again", must(s.TakeUnclaimedAttachments(ctx, 3000)))
	for _, id := range []string{"pending-new", "chat-claimed"} {
		if _, err := s.Attachment(ctx, id); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
	for _, id := range []string{"pending-old", "chat-old"} {
		if _, err := s.Attachment(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s still there: %v", id, err)
		}
	}
}

func TestDeleteUnclaimedAttachment(t *testing.T) {
	s := newStore(t)
	unclaimed := attachmentFixture("unclaimed", "", 1000)
	claimed := attachmentFixture("claimed", "chat-1", 1000)
	claimed.ClaimedAt = 1500
	must(0, s.InsertAttachment(ctx, unclaimed))
	must(0, s.InsertAttachment(ctx, claimed))

	if got, err := s.DeleteUnclaimedAttachment(ctx, "unclaimed"); err != nil || got != unclaimed {
		t.Fatalf("unclaimed = %+v, %v", got, err)
	}
	if _, err := s.Attachment(ctx, "unclaimed"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unclaimed still there: %v", err)
	}
	if _, err := s.DeleteUnclaimedAttachment(ctx, "claimed"); !errors.Is(err, ErrAttachmentClaimed) {
		t.Fatalf("claimed: %v", err)
	}
	if got := must(s.Attachment(ctx, "claimed")); got != claimed {
		t.Fatalf("claimed row = %+v", got)
	}
	if _, err := s.DeleteUnclaimedAttachment(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
}

func TestChatAttachmentsListsOneChatAndDeleteRemovesNamedRows(t *testing.T) {
	s := newStore(t)
	must(0, s.InsertAttachment(ctx, attachmentFixture("b", "chat-1", 1000)))
	must(0, s.InsertAttachment(ctx, attachmentFixture("a", "chat-1", 1000)))
	must(0, s.InsertAttachment(ctx, attachmentFixture("c", "chat-1", 500)))
	must(0, s.InsertAttachment(ctx, attachmentFixture("other", "chat-2", 100)))
	must(0, s.InsertAttachment(ctx, attachmentFixture("pending", "", 100)))
	sameIDs(t, "chat-1", must(s.ChatAttachments(ctx, "chat-1")), "c", "a", "b")

	must(0, s.DeleteAttachments(ctx, []string{"a", "c", "unknown"}))
	must(0, s.DeleteAttachments(ctx, nil))
	sameIDs(t, "chat-1", must(s.ChatAttachments(ctx, "chat-1")), "b")
	sameIDs(t, "chat-2", must(s.ChatAttachments(ctx, "chat-2")), "other")
	if _, err := s.Attachment(ctx, "pending"); err != nil {
		t.Fatalf("pending: %v", err)
	}
}

func TestAttachmentsReadOnlyStoreRefusesWrites(t *testing.T) {
	migration, err := os.ReadFile("migrations/0014_attachments.sql")
	if err != nil {
		t.Fatal(err)
	}
	row := attachmentFixture("a", "", 1000)
	s := readOnlyConfigStore(t, func(s *Store) {
		for _, q := range []string{string(migration), "ALTER TABLE attachments ADD COLUMN claimed_at INTEGER"} {
			if _, err := s.writer().Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		must(0, s.InsertAttachment(ctx, row))
	})
	writes := map[string]error{
		"insert":    s.InsertAttachment(ctx, attachmentFixture("b", "", 1000)),
		"set chat":  s.SetAttachmentChat(ctx, "a", "chat-1", "chat-1/a.txt"),
		"text path": s.SetAttachmentTextPath(ctx, "a", "x"),
		"delete":    s.DeleteAttachments(ctx, []string{"a"}),
	}
	_, writes["take unclaimed"] = s.TakeUnclaimedAttachments(ctx, 5000)
	_, writes["delete unclaimed"] = s.DeleteUnclaimedAttachment(ctx, "a")
	for name, err := range writes {
		if !errors.Is(err, ErrReadOnly) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := must(s.Attachment(ctx, "a")); got != row {
		t.Fatalf("row = %+v", got)
	}
}
