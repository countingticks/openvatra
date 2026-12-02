package store

import (
	"errors"
	"os"
	"reflect"
	"testing"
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
	sent.Kind, sent.Mime, sent.Size, sent.Tokens = "image", "image/png", 4096, 300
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

func TestAttachmentOfAnUnknownIDIsNotFound(t *testing.T) {
	s := newStore(t)
	if _, err := s.Attachment(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestSetAttachmentChatTakesARowOutOfStalePending(t *testing.T) {
	s := newStore(t)
	must(0, s.InsertAttachment(ctx, attachmentFixture("a", "", 1000)))
	sameIDs(t, "stale", must(s.StalePendingAttachments(ctx, 5000)), "a")

	must(0, s.SetAttachmentChat(ctx, "a", "chat-1", "chat-1/a.txt"))
	sameIDs(t, "stale", must(s.StalePendingAttachments(ctx, 5000)))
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

func TestStalePendingAttachmentsReturnsOnlyOlderPendingRows(t *testing.T) {
	s := newStore(t)
	must(0, s.InsertAttachment(ctx, attachmentFixture("new", "", 3000)))
	must(0, s.InsertAttachment(ctx, attachmentFixture("old2", "", 2000)))
	must(0, s.InsertAttachment(ctx, attachmentFixture("old1", "", 1000)))
	must(0, s.InsertAttachment(ctx, attachmentFixture("sent", "chat-1", 1000)))
	sameIDs(t, "stale", must(s.StalePendingAttachments(ctx, 3000)), "old1", "old2")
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
		if _, err := s.writer().Exec(string(migration)); err != nil {
			t.Fatal(err)
		}
		must(0, s.InsertAttachment(ctx, row))
	})
	writes := map[string]error{
		"insert":    s.InsertAttachment(ctx, attachmentFixture("b", "", 1000)),
		"set chat":  s.SetAttachmentChat(ctx, "a", "chat-1", "chat-1/a.txt"),
		"text path": s.SetAttachmentTextPath(ctx, "a", "x"),
		"delete":    s.DeleteAttachments(ctx, []string{"a"}),
	}
	for name, err := range writes {
		if !errors.Is(err, ErrReadOnly) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := must(s.Attachment(ctx, "a")); got != row {
		t.Fatalf("row = %+v", got)
	}
}
