package attachments

import (
	"bytes"
	"context"
	"errors"
	"image/color"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/budget"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/rag"
	"github.com/countingticks/openvatra/core/internal/store"
)

var ctx = context.Background()

type fixture struct {
	svc   *Service
	store *store.Store
	dir   string
	now   time.Time
}

// newFixture is a Service over a real store and an empty Dir; f.now is its clock, moved by the test.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(t.TempDir(), event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &fixture{store: st, dir: t.TempDir(), now: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)}
	f.svc = New(Config{Dir: f.dir, Store: st, Now: func() time.Time { return f.now }})
	return f
}

// fakeIndex records what it is told; copyErr is what Copy returns.
type fakeIndex struct {
	ensured []rag.Doc
	removed []string
	copied  []map[string]string
	copyErr error
}

func (x *fakeIndex) Ensure(doc rag.Doc)  { x.ensured = append(x.ensured, doc) }
func (x *fakeIndex) Remove(ids []string) { x.removed = append(x.removed, ids...) }
func (x *fakeIndex) Copy(_ context.Context, ids map[string]string) error {
	x.copied = append(x.copied, maps.Clone(ids))
	return x.copyErr
}

// newIndexedFixture is newFixture with an Index.
func newIndexedFixture(t *testing.T) (*fixture, *fakeIndex) {
	t.Helper()
	f, x := newFixture(t), &fakeIndex{}
	f.svc = New(Config{Dir: f.dir, Store: f.store, Now: func() time.Time { return f.now }, Index: x})
	return f, x
}

func (f *fixture) newChat(t *testing.T) string {
	t.Helper()
	id := store.NewID()
	if _, err := f.store.Log().Append(ctx, "chat:"+id, event.ChatCreated{Model: "m1", Profile: "chat"}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *fixture) put(t *testing.T, u Upload) event.Attachment {
	t.Helper()
	a, err := f.svc.Put(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// send appends a run.queued and an input.received naming as on a new run of chatID, as a send does: the store claims
// them.
func (f *fixture) send(t *testing.T, chatID string, as ...event.Attachment) {
	t.Helper()
	req := store.NewID()
	if _, err := f.store.Log().Append(ctx, "run:"+store.NewID(),
		event.RunQueued{ChatID: chatID, Profile: "chat", Model: "m1", Origin: "user", RequestID: req},
		event.InputReceived{ChatID: chatID, Text: "see the files", RequestID: req, Attachments: as}); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) exists(rel string) bool {
	_, err := os.Stat(filepath.Join(f.dir, filepath.FromSlash(rel)))
	return err == nil
}

// files lists every file below Dir, slash-separated.
func (f *fixture) files(t *testing.T) []string {
	t.Helper()
	out := []string{}
	err := filepath.WalkDir(f.dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(f.dir, p)
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *fixture) text(t *testing.T, id string) string {
	t.Helper()
	s, err := f.svc.Text(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPutStoresPendingFileAndText(t *testing.T) {
	f := newFixture(t)
	a := f.put(t, Upload{Name: "notes.md", Data: []byte("# Notes\nhello")})
	want := event.Attachment{ID: a.ID, Kind: "text", Name: "notes.md", Size: 13, Mime: mimeText,
		Tokens: budget.EstimateTokens(budget.FileBlock("notes.md", "# Notes\nhello"))}
	if a != want {
		t.Fatalf("put = %+v, want %+v", a, want)
	}
	if !f.exists("pending/"+a.ID) || !f.exists("pending/"+a.ID+".txt") {
		t.Fatalf("files = %v", f.files(t))
	}
	if got, err := f.svc.Get(ctx, a.ID); err != nil || got != want {
		t.Fatalf("get = %+v, %v", got, err)
	}
	if got := f.text(t, a.ID); got != "# Notes\nhello" {
		t.Fatalf("text = %q", got)
	}
}

func TestPutWithAChatWritesUnderIt(t *testing.T) {
	f := newFixture(t)
	chat := f.newChat(t)
	a := f.put(t, Upload{Name: "a.txt", Data: []byte("hi"), ChatID: chat})
	if !f.exists(chat+"/"+a.ID) || !f.exists(chat+"/"+a.ID+".txt") {
		t.Fatalf("files = %v", f.files(t))
	}

	for _, unknown := range []string{store.NewID(), "../x"} {
		if _, err := f.svc.Put(ctx, Upload{Name: "b.txt", Data: []byte("hi"), ChatID: unknown}); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("unknown chat %q: %v", unknown, err)
		}
	}
	if got := f.files(t); len(got) != 2 {
		t.Fatalf("files = %v", got)
	}
}

func TestPutCleansTheNameAndWritesNothingOnAnExtractionError(t *testing.T) {
	f := newFixture(t)
	a := f.put(t, Upload{Name: `a\b/../x.txt`, Data: []byte("hi")})
	if a.Name != "x.txt" {
		t.Fatalf("name = %q", a.Name)
	}
	if _, err := f.svc.Put(ctx, Upload{Name: "photo.png", Data: []byte("\x89PNG\r\n\x1a\n")}); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("png: %v", err)
	}
	if _, err := f.svc.Put(ctx, Upload{Name: "photo.gif", Data: []byte("GIF89a")}); !errors.Is(err, ErrType) {
		t.Fatalf("gif: %v", err)
	}
	if got := f.files(t); len(got) != 2 {
		t.Fatalf("files = %v", got)
	}
}

func TestPutStoresAnImageWithoutText(t *testing.T) {
	f := newFixture(t)
	data := encodeImage(t, "image/png", 4, 4, color.NRGBA{1, 2, 3, 255})
	a := f.put(t, Upload{Name: "shot.png", Data: data})
	if a.Kind != "image" || a.Tokens != 768 || a.Size != int64(len(data)) {
		t.Fatalf("attachment = %+v", a)
	}
	if got := f.files(t); !reflect.DeepEqual(got, []string{"pending/" + a.ID}) {
		t.Fatalf("files = %v", got)
	}
	chat := f.newChat(t)
	if err := f.svc.Claim(ctx, chat, []string{a.ID}); err != nil {
		t.Fatal(err)
	}
	if got := f.files(t); !reflect.DeepEqual(got, []string{chat + "/" + a.ID}) {
		t.Fatalf("files after claim = %v", got)
	}
	if _, err := f.svc.Text(ctx, a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("text: %v", err)
	}
}

func TestGetAndTextOfMissingAttachmentsAreNotFound(t *testing.T) {
	f := newFixture(t)
	gone := f.put(t, Upload{Name: "a.txt", Data: []byte("hi")})
	if err := os.Remove(filepath.Join(f.dir, "pending", gone.ID+".txt")); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"../x", store.NewID()} {
		if _, err := f.svc.Get(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("get %q: %v", id, err)
		}
		if _, err := f.svc.Text(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("text %q: %v", id, err)
		}
	}
	if _, err := f.svc.Text(ctx, gone.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("text without its file: %v", err)
	}
}

func TestCheckAcceptsPendingAndTheChatsOwnInOrder(t *testing.T) {
	f := newFixture(t)
	chat, other := f.newChat(t), f.newChat(t)
	own := f.put(t, Upload{Name: "own.txt", Data: []byte("a"), ChatID: chat})
	waiting := f.put(t, Upload{Name: "waiting.txt", Data: []byte("b")})
	foreign := f.put(t, Upload{Name: "foreign.txt", Data: []byte("c"), ChatID: other})

	got, err := f.svc.Check(ctx, chat, []string{waiting.ID, own.ID})
	if err != nil || !reflect.DeepEqual(got, []event.Attachment{waiting, own}) {
		t.Fatalf("check = %+v, %v", got, err)
	}
	for name, ids := range map[string][]string{
		"another chat's": {waiting.ID, foreign.ID},
		"unknown":        {store.NewID()},
	} {
		if got, err := f.svc.Check(ctx, chat, ids); !errors.Is(err, ErrNotFound) || got != nil {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

func TestClaimMovesFilesAndSurvivesTheCleanup(t *testing.T) {
	f := newFixture(t)
	chat := f.newChat(t)
	a := f.put(t, Upload{Name: "a.txt", Data: []byte("hi")})

	f.send(t, chat, a)
	if err := f.svc.Claim(ctx, chat, []string{a.ID}); err != nil {
		t.Fatal(err)
	}
	want := []string{chat + "/" + a.ID, chat + "/" + a.ID + ".txt"}
	if got := f.files(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
	if row, err := f.store.Attachment(ctx, a.ID); err != nil || row.ChatID != chat {
		t.Fatalf("row = %+v, %v", row, err)
	}
	if err := f.svc.Claim(ctx, chat, []string{a.ID}); err != nil {
		t.Fatalf("second claim: %v", err)
	}

	f.now = f.now.Add(25 * time.Hour)
	if err := f.svc.CleanPending(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.text(t, a.ID); got != "hi" {
		t.Fatalf("text = %q", got)
	}
}

func TestClaimThatCannotMoveKeepsTheTextReadable(t *testing.T) {
	f := newFixture(t)
	chat := f.newChat(t)
	a := f.put(t, Upload{Name: "a.txt", Data: []byte("hi")})
	if err := os.WriteFile(filepath.Join(f.dir, chat), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Claim(ctx, chat, []string{a.ID}); err == nil {
		t.Fatal("claim succeeded")
	}
	if got := f.text(t, a.ID); got != "hi" {
		t.Fatalf("text = %q", got)
	}
	if !f.exists("pending/" + a.ID + ".txt") {
		t.Fatalf("files = %v", f.files(t))
	}
}

func TestCopyToChatGivesNewIDsWithEqualText(t *testing.T) {
	f := newFixture(t)
	from, to := f.newChat(t), f.newChat(t)
	a := f.put(t, Upload{Name: "a.txt", Data: []byte("first"), ChatID: from})
	b := f.put(t, Upload{Name: "b.md", Data: []byte("second"), ChatID: from})
	unknown := store.NewID()

	got, err := f.svc.CopyToChat(ctx, []string{a.ID, unknown, b.ID}, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[a.ID] == "" || got[b.ID] == "" || got[a.ID] == a.ID {
		t.Fatalf("map = %v", got)
	}
	for old, text := range map[event.Attachment]string{a: "first", b: "second"} {
		copied, err := f.svc.Get(ctx, got[old.ID])
		if err != nil {
			t.Fatal(err)
		}
		if want := (event.Attachment{ID: got[old.ID], Kind: old.Kind, Name: old.Name, Size: old.Size, Mime: old.Mime,
			Tokens: old.Tokens}); copied != want {
			t.Errorf("copy = %+v, want %+v", copied, want)
		}
		if f.text(t, got[old.ID]) != text || !f.exists(to+"/"+got[old.ID]) {
			t.Errorf("copy of %s: files %v", old.Name, f.files(t))
		}
	}
	rows, err := f.store.ChatAttachments(ctx, to)
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
}

func TestDeleteChatRemovesOnlyThatChat(t *testing.T) {
	f := newFixture(t)
	chat, other := f.newChat(t), f.newChat(t)
	f.put(t, Upload{Name: "a.txt", Data: []byte("a"), ChatID: chat})
	kept := f.put(t, Upload{Name: "b.txt", Data: []byte("b"), ChatID: other})
	waiting := f.put(t, Upload{Name: "c.txt", Data: []byte("c")})

	if err := f.svc.DeleteChat(ctx, chat); err != nil {
		t.Fatal(err)
	}
	if rows, err := f.store.ChatAttachments(ctx, chat); err != nil || len(rows) != 0 {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	if f.exists(chat) {
		t.Fatal("chat folder kept")
	}
	if f.text(t, kept.ID) != "b" || f.text(t, waiting.ID) != "c" {
		t.Fatal("other files lost")
	}
	if err := f.svc.DeleteChat(ctx, f.newChat(t)); err != nil {
		t.Fatalf("chat without a folder: %v", err)
	}
}

func TestCleanPendingRemovesStaleAndOrphanFiles(t *testing.T) {
	f := newFixture(t)
	old := f.put(t, Upload{Name: "old.txt", Data: []byte("old")})
	f.now = f.now.Add(23 * time.Hour)
	fresh := f.put(t, Upload{Name: "new.txt", Data: []byte("new")})
	f.now = f.now.Add(2 * time.Hour) // old is 25 h old, fresh 2 h
	orphan, young := store.NewID(), store.NewID()
	for id, age := range map[string]time.Duration{orphan: 2 * time.Hour, young: 10 * time.Minute} {
		p := filepath.Join(f.dir, "pending", id)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, f.now.Add(-age), f.now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}

	if err := f.svc.CleanPending(ctx); err != nil {
		t.Fatal(err)
	}
	want := []string{"pending/" + fresh.ID, "pending/" + fresh.ID + ".txt", "pending/" + young}
	slices.Sort(want)
	if got := f.files(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
	if _, err := f.store.Attachment(ctx, old.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old row: %v", err)
	}
	if f.text(t, fresh.ID) != "new" {
		t.Fatal("fresh text lost")
	}
}

func TestCleanPendingTakesOnlyUploadsNoSendNames(t *testing.T) {
	t.Run("a pending upload sent but not yet moved survives the cleanup", func(t *testing.T) {
		f := newFixture(t)
		chat := f.newChat(t)
		a := f.put(t, Upload{Name: "a.txt", Data: []byte("hi")})
		f.send(t, chat, a)

		f.now = f.now.Add(25 * time.Hour)
		if err := f.svc.CleanPending(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.Attachment(ctx, a.ID); err != nil {
			t.Fatalf("row: %v", err)
		}
		if got := f.text(t, a.ID); got != "hi" {
			t.Fatalf("text = %q", got)
		}
	})

	t.Run("a chat upload never sent is removed after 24 h and a sent one stays", func(t *testing.T) {
		f := newFixture(t)
		chat := f.newChat(t)
		unsent := f.put(t, Upload{Name: "unsent.txt", Data: []byte("no"), ChatID: chat})
		sent := f.put(t, Upload{Name: "sent.txt", Data: []byte("yes"), ChatID: chat})
		f.send(t, chat, sent)

		f.now = f.now.Add(25 * time.Hour)
		if err := f.svc.CleanPending(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.Attachment(ctx, unsent.ID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("unsent row: %v", err)
		}
		want := []string{chat + "/" + sent.ID, chat + "/" + sent.ID + ".txt"}
		if got := f.files(t); !reflect.DeepEqual(got, want) {
			t.Fatalf("files = %v, want %v", got, want)
		}
		if got := f.text(t, sent.ID); got != "yes" {
			t.Fatalf("sent text = %q", got)
		}
	})
}

func TestDelete(t *testing.T) {
	t.Run("Delete removes a pending upload's row and files", func(t *testing.T) {
		f := newFixture(t)
		a := f.put(t, Upload{Name: "a.txt", Data: []byte("hi")})
		kept := f.put(t, Upload{Name: "b.txt", Data: []byte("b")})
		if err := f.svc.Delete(ctx, a.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.Attachment(ctx, a.ID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("row: %v", err)
		}
		want := []string{"pending/" + kept.ID, "pending/" + kept.ID + ".txt"}
		if got := f.files(t); !reflect.DeepEqual(got, want) {
			t.Fatalf("files = %v, want %v", got, want)
		}
	})

	t.Run("Delete removes an unsent chat upload's row and files", func(t *testing.T) {
		f := newFixture(t)
		chat := f.newChat(t)
		a := f.put(t, Upload{Name: "a.txt", Data: []byte("hi"), ChatID: chat})
		if err := f.svc.Delete(ctx, a.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.Attachment(ctx, a.ID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("row: %v", err)
		}
		if got := f.files(t); len(got) != 0 {
			t.Fatalf("files = %v", got)
		}
	})

	t.Run("Delete of a sent upload is ErrInUse and keeps it", func(t *testing.T) {
		f := newFixture(t)
		chat := f.newChat(t)
		a := f.put(t, Upload{Name: "a.txt", Data: []byte("hi")})
		f.send(t, chat, a)
		if err := f.svc.Delete(ctx, a.ID); !errors.Is(err, ErrInUse) {
			t.Fatalf("err = %v", err)
		}
		if got := f.text(t, a.ID); got != "hi" {
			t.Fatalf("text = %q", got)
		}
		if got := f.files(t); len(got) != 2 {
			t.Fatalf("files = %v", got)
		}
	})

	t.Run("Delete of a malformed or unknown id is ErrNotFound", func(t *testing.T) {
		f := newFixture(t)
		for _, id := range []string{"../x", store.NewID()} {
			if err := f.svc.Delete(ctx, id); !errors.Is(err, ErrNotFound) {
				t.Errorf("%q: %v", id, err)
			}
		}
	})
}

func TestPutIndexesALongText(t *testing.T) {
	f, x := newIndexedFixture(t)
	text := strings.Repeat("some words ", 3000)
	long := f.put(t, Upload{Name: "long.txt", Data: []byte(text)})
	if long.Tokens <= 6000 {
		t.Fatalf("the long text has %d tokens", long.Tokens)
	}
	f.put(t, Upload{Name: "short.txt", Data: []byte("hi")})
	f.put(t, Upload{Name: "shot.png", Data: encodeImage(t, "image/png", 4, 4, color.NRGBA{1, 2, 3, 255})})
	if want := []rag.Doc{{ID: long.ID, Name: "long.txt", Text: text}}; !slices.Equal(x.ensured, want) {
		t.Fatalf("ensured %d files, want only %s with its name and text", len(x.ensured), long.ID)
	}
}

func TestDeletesLeaveTheIndex(t *testing.T) {
	wantRemoved := func(t *testing.T, x *fakeIndex, ids ...string) {
		t.Helper()
		slices.Sort(x.removed)
		slices.Sort(ids)
		if !slices.Equal(x.removed, ids) {
			t.Fatalf("removed %v, want %v", x.removed, ids)
		}
	}

	t.Run("Delete", func(t *testing.T) {
		f, x := newIndexedFixture(t)
		a := f.put(t, Upload{Name: "a.txt", Data: []byte("a")})
		f.put(t, Upload{Name: "b.txt", Data: []byte("b")})
		if err := f.svc.Delete(ctx, a.ID); err != nil {
			t.Fatal(err)
		}
		wantRemoved(t, x, a.ID)
	})

	t.Run("Delete of a sent file", func(t *testing.T) {
		f, x := newIndexedFixture(t)
		a := f.put(t, Upload{Name: "a.txt", Data: []byte("a")})
		f.send(t, f.newChat(t), a)
		if err := f.svc.Delete(ctx, a.ID); !errors.Is(err, ErrInUse) {
			t.Fatalf("err = %v", err)
		}
		wantRemoved(t, x)
	})

	t.Run("DeleteChat", func(t *testing.T) {
		f, x := newIndexedFixture(t)
		chat, other := f.newChat(t), f.newChat(t)
		a := f.put(t, Upload{Name: "a.txt", Data: []byte("a"), ChatID: chat})
		b := f.put(t, Upload{Name: "b.txt", Data: []byte("b"), ChatID: chat})
		f.put(t, Upload{Name: "c.txt", Data: []byte("c"), ChatID: other})
		if err := f.svc.DeleteChat(ctx, chat); err != nil {
			t.Fatal(err)
		}
		wantRemoved(t, x, a.ID, b.ID)
	})

	t.Run("CleanPending", func(t *testing.T) {
		f, x := newIndexedFixture(t)
		stale := f.put(t, Upload{Name: "stale.txt", Data: []byte("a")})
		sent := f.put(t, Upload{Name: "sent.txt", Data: []byte("b")})
		f.send(t, f.newChat(t), sent)
		f.now = f.now.Add(25 * time.Hour)
		f.put(t, Upload{Name: "fresh.txt", Data: []byte("c")})
		if err := f.svc.CleanPending(ctx); err != nil {
			t.Fatal(err)
		}
		wantRemoved(t, x, stale.ID)
	})
}

func TestCopyToChatCopiesTheIndex(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
	}{{"copied", nil}, {"a failed copy keeps the branch", errors.New("disk full")}} {
		t.Run(c.name, func(t *testing.T) {
			f, x := newIndexedFixture(t)
			x.copyErr = c.err
			from, to := f.newChat(t), f.newChat(t)
			a := f.put(t, Upload{Name: "a.txt", Data: []byte("a"), ChatID: from})
			b := f.put(t, Upload{Name: "b.txt", Data: []byte("b"), ChatID: from})
			got, err := f.svc.CopyToChat(ctx, []string{a.ID, b.ID}, to)
			if err != nil || len(got) != 2 {
				t.Fatalf("copies = %v, %v", got, err)
			}
			if len(x.copied) != 1 || !maps.Equal(x.copied[0], got) {
				t.Fatalf("index copied %v, want once %v", x.copied, got)
			}
		})
	}
}

func TestImageAndThumbnail(t *testing.T) {
	f := newFixture(t)
	data := encodeImage(t, "image/png", 1200, 600, color.NRGBA{9, 9, 9, 255})
	a := f.put(t, Upload{Name: "big.png", Data: data})
	mime, got, err := f.svc.Image(ctx, a.ID)
	if err != nil || mime != "image/png" || !bytes.Equal(got, data) {
		t.Fatalf("Image = %q, %d bytes, %v", mime, len(got), err)
	}
	mime, thumb, err := f.svc.Thumbnail(ctx, a.ID)
	if err != nil || mime != "image/png" {
		t.Fatalf("Thumbnail = %q, %v", mime, err)
	}
	if _, w, h := decodeSize(t, thumb); w != 512 || h != 256 {
		t.Fatalf("thumbnail = %d x %d", w, h)
	}

	text := f.put(t, Upload{Name: "a.txt", Data: []byte("hi")})
	if _, _, err := f.svc.Image(ctx, text.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("image of text: %v", err)
	}

	if err := os.Remove(filepath.Join(f.dir, "pending", a.ID)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Image(ctx, a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("image without its file: %v", err)
	}
}

func TestCleanPendingFinishesAChatDeleteThatFailed(t *testing.T) {
	f, x := newIndexedFixture(t)
	gone, kept := f.newChat(t), f.newChat(t)
	a := f.put(t, Upload{Name: "a.txt", Data: []byte("a"), ChatID: gone})
	b := f.put(t, Upload{Name: "b.txt", Data: []byte("b"), ChatID: kept})
	f.send(t, gone, a)
	f.send(t, kept, b)
	if err := f.store.DeleteChat(ctx, gone); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(f.dir, gone)) // Windows doesn't remove a folder a process is in
	if err := f.svc.DeleteChat(ctx, gone); err == nil {
		t.Fatal("DeleteChat = nil, want an error")
	}
	if err := os.Chdir(f.dir); err != nil { // not t.Chdir, which would keep the chat's folder open
		t.Fatal(err)
	}
	f.now = f.now.Add(2 * time.Hour)
	if err := f.svc.CleanPending(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Attachment(ctx, a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("row = %v, want ErrNotFound", err)
	}
	if !slices.Contains(x.removed, a.ID) || slices.Contains(x.removed, b.ID) {
		t.Errorf("left the index: %v, want only %s", x.removed, a.ID)
	}
	if f.exists(gone) {
		t.Error("the folder is still there")
	}
	f.wantFiles(t, onDisk(kept, b)...)
}

// A branch copies its files, which are already sent, before its chat exists.
func TestCleanPendingKeepsTheFilesOfABranchBeingMade(t *testing.T) {
	f := newFixture(t)
	chat, branch := f.newChat(t), store.NewID()
	a := f.put(t, Upload{Name: "a.txt", Data: []byte("a"), ChatID: chat})
	f.send(t, chat, a)
	f.now = f.now.Add(48 * time.Hour)
	copies, err := f.svc.CopyToChat(ctx, []string{a.ID}, branch)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.CleanPending(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.text(t, copies[a.ID]); got != "a" {
		t.Fatalf("text = %q, want a", got)
	}
}

func TestAnUploadCanWaitForItsIndex(t *testing.T) {
	f, x := newIndexedFixture(t)
	long := []byte(strings.Repeat("word ", indexAtOnce))
	f.put(t, Upload{Name: "a.txt", Data: long, NoIndex: true})
	if len(x.ensured) != 0 {
		t.Fatalf("ensured = %d", len(x.ensured))
	}
	f.put(t, Upload{Name: "a.txt", Data: long})
	if len(x.ensured) != 1 {
		t.Fatalf("ensured = %d, want the one that didn't ask to wait", len(x.ensured))
	}
}

func TestTextUpload(t *testing.T) {
	long := strings.Repeat("ă", maxNameRunes)
	for _, c := range []struct{ name, stored, source string }{
		{"notes.md", "notes.md", ""},
		{"Dockerfile", "Dockerfile", ""},
		{"a/report.PDF", "report.PDF", "pdf"},
		{"plan.docx", "plan.docx.txt", ""},
		{"photo.png", "photo.png.txt", ""},
		{"", "file.txt", ""},
		{long, long[:len("ă")*(maxNameRunes-4)] + ".txt", ""},
	} {
		u, err := TextUpload(c.name, "text")
		if err != nil || u.Name != c.stored || u.Source != c.source || string(u.Data) != "text" || !u.NoIndex {
			t.Errorf("TextUpload(%q) = %q, %q, %v", c.name, u.Name, u.Source, err)
		}
		if a, err := newFixture(t).svc.Put(ctx, u); err != nil || a.Name != c.stored {
			t.Errorf("Put(%q) = %+v, %v", c.name, a, err)
		}
	}
	for name, c := range map[string]struct {
		text string
		want error
	}{
		"empty":     {" ", ErrEmpty},
		"too large": {strings.Repeat("x", MaxSize+1), ErrTooLarge},
		"too long":  {strings.Repeat("x", MaxTextRunes+1), ErrTooMuchText},
		"binary":    {"\x00", ErrType},
	} {
		if _, err := TextUpload("a.txt", c.text); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}
