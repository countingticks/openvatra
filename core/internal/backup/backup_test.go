package backup

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/chats"
	"github.com/countingticks/openvatra/core/internal/config"
	"github.com/countingticks/openvatra/core/internal/datajob"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/provider/llamacpp"
	"github.com/countingticks/openvatra/core/internal/store"
)

var createdAt = time.UnixMilli(1798300800000)

// fixture is a Service over a data folder of its own, and the place the backup goes to.
type fixture struct {
	*Service
	t      *testing.T
	target string // the folder the backup goes to
	path   string // the backup
	logged *bytes.Buffer
	free   map[string]uint64 // room by folder; absent = plenty
	last   [2]int64          // what was reported last: done, total
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	st, err := store.Open(dir, event.NewBus(4096))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &fixture{t: t, target: t.TempDir(), logged: &bytes.Buffer{}, free: map[string]uint64{}}
	f.path = filepath.Join(f.target, "backup.zip")
	sections := config.New(st, nil)
	config.Register[chats.Settings, struct{}](sections, chats.ID, chats.DefaultSettings(), nil)
	config.Register[llamacpp.LlamaCppSettings, struct{}](sections, llamacpp.ID, llamacpp.DefaultSettings(), nil)
	f.Service = New(Config{DataDir: dir, Version: "1.2.3", Store: st, Now: func() time.Time { return createdAt }, Check: sections.Check,
		Logger: slog.New(slog.NewTextHandler(f.logged, nil)),
		DiskFree: func(dir string) (uint64, error) {
			if free, ok := f.free[dir]; ok {
				return free, nil
			}
			return math.MaxUint64, nil
		}})
	f.patience = 100 * time.Millisecond
	return f
}

// put writes a file of the data folder.
func (f *fixture) put(name, data string) {
	f.t.Helper()
	path := filepath.Join(f.DataDir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// chat starts a chat with a message that sends files.
func (f *fixture) chat(created event.ChatCreated, files ...event.Attachment) (id string) {
	f.t.Helper()
	id = store.NewID()
	run, request := store.NewID(), store.NewID()
	created.Model, created.Profile = "m1", "chat"
	f.append("chat:"+id, created)
	f.append("run:"+run, event.RunQueued{ChatID: id, Profile: "chat", Model: "m1", Origin: "user", RequestID: request},
		event.InputReceived{ChatID: id, Text: "hello", RequestID: request, Attachments: files})
	return id
}

func (f *fixture) append(stream string, payloads ...event.Payload) {
	f.t.Helper()
	if _, err := f.Store.Log().Append(context.Background(), stream, payloads...); err != nil {
		f.t.Fatal(err)
	}
}

// attach adds a sent file of owner's: a text with its extracted text, or an image. folder is where the files are.
func (f *fixture) attach(kind string, row store.AttachmentRow, folder string) (id string) {
	f.t.Helper()
	row.ID, row.Kind, row.Name, row.Mime, row.Size, row.ClaimedAt = store.NewID(), kind, "f", "x/y", 4, 1
	f.put("attachments/"+folder+"/"+row.ID, "data of "+row.ID)
	if kind == "text" {
		row.TextPath = folder + "/" + row.ID + ".txt"
		f.put("attachments/"+row.TextPath, "text of "+row.ID)
	}
	if err := f.Store.InsertAttachment(context.Background(), row); err != nil {
		f.t.Fatal(err)
	}
	return row.ID
}

func (f *fixture) write() error {
	return f.Write(context.Background(), f.path, func(done, total int64) {
		if done < f.last[0] && done != 0 || done > total {
			f.t.Errorf("reported %d of %d after %v", done, total, f.last)
		}
		f.last = [2]int64{done, total}
	})
}

func (f *fixture) mustWrite() {
	f.t.Helper()
	if err := f.write(); err != nil {
		f.t.Fatal(err)
	}
}

// entries reads the finished backup.
func (f *fixture) entries() (files []*zip.File, content map[string]string) {
	f.t.Helper()
	z, err := zip.OpenReader(f.path)
	if err != nil {
		f.t.Fatal(err)
	}
	defer z.Close()
	content = map[string]string{}
	for _, e := range z.File {
		r, err := e.Open()
		if err != nil {
			f.t.Fatal(err)
		}
		data, err := io.ReadAll(r) // checks the CRC too
		if err != nil {
			f.t.Fatalf("%s: %v", e.Name, err)
		}
		content[e.Name] = string(data)
	}
	return z.File, content
}

func (f *fixture) manifest(content map[string]string) Manifest {
	f.t.Helper()
	var m Manifest
	if err := json.Unmarshal([]byte(content[manifestName]), &m); err != nil {
		f.t.Fatal(err)
	}
	return m
}

// wantClean fails when the target holds more than names, or the copy is still in the data folder.
func (f *fixture) wantClean(names ...string) {
	f.t.Helper()
	entries, err := os.ReadDir(f.target)
	if err != nil {
		f.t.Fatal(err)
	}
	got := []string{}
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if !slices.Equal(got, append([]string{}, names...)) {
		f.t.Errorf("the target folder has %v, want %v", got, names)
	}
	if _, err := os.Stat(filepath.Join(f.DataDir, tmpDir)); !os.IsNotExist(err) {
		f.t.Errorf("the copy is still there: %v", err)
	}
}

func wantFailure(t *testing.T, err error, code, message string) {
	t.Helper()
	var known *datajob.Error
	if !errors.As(err, &known) || known.Code != code || known.Message != message {
		t.Errorf("error = %v, want %s: %s", err, code, message)
	}
}

func TestABackupHoldsTheUsersDataAndNothingElse(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(event.ChatCreated{})
	secret := f.chat(event.ChatCreated{Temporary: true})
	project := store.NewID()
	f.append("project:"+project, event.ProjectCreated{Name: "Thesis"})
	text := f.attach("text", store.AttachmentRow{ChatID: chat}, chat)
	image := f.attach("image", store.AttachmentRow{ChatID: chat}, chat)
	thesis := f.attach("text", store.AttachmentRow{ProjectID: project}, project)
	stuck := f.attach("text", store.AttachmentRow{ChatID: chat}, "pending") // its move failed
	f.attach("text", store.AttachmentRow{ChatID: secret}, secret)
	unsent := store.AttachmentRow{ID: store.NewID(), Kind: "image", Name: "f", Mime: "x/y"}
	if err := f.Store.InsertAttachment(t.Context(), unsent); err != nil {
		t.Fatal(err)
	}
	f.put("attachments/pending/"+unsent.ID, "never sent")
	f.put("attachments/"+chat+"/stray.txt", "no row names it")
	f.put("prompts/summary.md", "Summarise this.")
	f.put("prompts/My Notes.md", "not one the app can use")
	f.put("prompts/ÎNTREBĂRI.MD", "")
	f.put("prompts/notes.txt", "not a prompt")
	f.put("prompts/.md", "no name")
	f.put("prompts/.prompt-1.tmp", "half written")
	f.put("prompts/old.md/inner.md", "in a folder")
	for _, name := range []string{"secrets/hf.token", "secrets/api.key", "core.json", "core.lock", "settings.json",
		"catalog.json", "logs/core.log", "chats.db", "backup-tmp/openvatra.db", "Cookies", "models/m.gguf"} {
		f.put(name, "private")
	}
	f.mustWrite()

	files, content := f.entries()
	if files[0].Name != manifestName {
		t.Errorf("the first entry is %s", files[0].Name)
	}
	at := func(folder, id string) string { return "attachments/" + folder + "/" + id }
	want := []string{manifestName, "openvatra.db", at(chat, text), at(chat, text) + ".txt", at(chat, image),
		at(project, thesis), at(project, thesis) + ".txt", at(chat, stuck), at(chat, stuck) + ".txt",
		"prompts/summary.md", "prompts/My Notes.md", "prompts/ÎNTREBĂRI.MD"}
	slices.Sort(want)
	if got := slices.Sorted(maps.Keys(content)); !slices.Equal(got, want) || len(files) != len(want) {
		t.Errorf("entries =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got := content[at(chat, stuck)+".txt"]; got != "text of "+stuck {
		t.Errorf("a file's text = %q", got)
	}
	if got := content["prompts/My Notes.md"]; got != "not one the app can use" {
		t.Errorf("a prompt = %q", got)
	}

	schema, err := f.Store.Version()
	if err != nil {
		t.Fatal(err)
	}
	wantManifest := Manifest{App: "OpenVatra", Format: 1, Schema: schema, Version: "1.2.3", CreatedAt: createdAt.UnixMilli(),
		Chats: 1, Projects: 1, Files: 4, Prompts: 3}
	if got := f.manifest(content); got != wantManifest {
		t.Errorf("manifest = %+v, want %+v", got, wantManifest)
	}
	names := entryNames{}
	for _, e := range files {
		if !names.take(e.Name) {
			t.Errorf("a restore would refuse %s", e.Name)
		}
		if stored := e.Method == zip.Store; stored != (e.Name == at(chat, image)) {
			t.Errorf("%s: stored = %v", e.Name, stored)
		}
		// Bit 3: the sizes follow the data, written by the zip writer. Set by hand they would end at 4 GB.
		if e.Flags&0x8 == 0 {
			t.Errorf("%s: its sizes were set before its data", e.Name)
		}
	}
	if f.last[0] != f.last[1] || f.last[1] == 0 {
		t.Errorf("reported %v at the end", f.last)
	}
	f.wantClean("backup.zip")

	// What is in it opens as a database with the chat.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, store.FileName), []byte(content["openvatra.db"]), 0o600); err != nil {
		t.Fatal(err)
	}
	restored, err := store.Open(dir, event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if rows, _, err := restored.Chats(t.Context()); err != nil || len(rows) != 1 || rows[0].ID != chat {
		t.Errorf("chats in the backup = %+v, %v", rows, err)
	}
}

func TestABackupOfAnEmptyDataFolder(t *testing.T) {
	f := newFixture(t)
	f.mustWrite()
	_, content := f.entries()
	if len(content) != 2 {
		t.Errorf("%d entries, want the manifest and the database", len(content))
	}
}

func TestAFileThatGoesOrMovesMeanwhile(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(event.ChatCreated{})
	gone := f.attach("image", store.AttachmentRow{ChatID: chat}, chat)
	if err := os.Remove(filepath.Join(f.DataDir, "attachments", chat, gone)); err != nil {
		t.Fatal(err)
	}
	kept := f.attach("image", store.AttachmentRow{ChatID: chat}, chat)
	moving := f.attach("text", store.AttachmentRow{ChatID: chat}, "pending")
	deleted := f.attach("image", store.AttachmentRow{ChatID: chat}, chat)
	create := f.create
	f.create = func(path string) (output, error) { // after the files were counted, before they are read
		for _, name := range []string{moving, moving + ".txt"} {
			if err := os.Rename(filepath.Join(f.DataDir, "attachments", "pending", name),
				filepath.Join(f.DataDir, "attachments", chat, name)); err != nil {
				t.Error(err)
			}
		}
		if err := os.Remove(filepath.Join(f.DataDir, "attachments", chat, deleted)); err != nil {
			t.Error(err)
		}
		return create(path)
	}
	f.mustWrite()
	_, content := f.entries()
	at := "attachments/" + chat + "/"
	want := []string{at + kept, at + moving, at + moving + ".txt", manifestName, "openvatra.db"}
	slices.Sort(want)
	if got := slices.Sorted(maps.Keys(content)); !slices.Equal(got, want) {
		t.Errorf("entries = %q, want %q", got, want)
	}
	if m := f.manifest(content); m.Files != 3 { // the one that went before it was counted isn't
		t.Errorf("files = %d, want 3", m.Files)
	}
	if !strings.Contains(f.logged.String(), "missingFiles=2") {
		t.Errorf("log = %s, want both missing files counted", f.logged)
	}
}

func TestAChatCanBeDeletedWhileItsFileIsRead(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(event.ChatCreated{})
	id := f.attach("image", store.AttachmentRow{ChatID: chat}, chat)
	root, closeRoot, err := openRoot(filepath.Join(f.DataDir, "attachments"))
	if err != nil {
		t.Fatal(err)
	}
	defer closeRoot()
	file, err := f.openAttached(t.Context(), root, store.CopiedFile{ID: id, Folder: chat}, id)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := os.RemoveAll(filepath.Join(f.DataDir, "attachments", chat)); err != nil {
		t.Errorf("delete the chat's files: %v", err)
	}
	if data, err := io.ReadAll(file); err != nil || string(data) != "data of "+id {
		t.Errorf("the rest of the file = %q, %v", data, err)
	}
}

func TestPromptsThatARestoreRefusesAreLeftOut(t *testing.T) {
	f := newFixture(t)
	for i := range maxPrompts + 2 {
		f.put(fmt.Sprintf("prompts/p%03d.md", i), "x")
	}
	f.put("prompts/a-limit.md", strings.Repeat("x", maxPromptBytes))
	f.put("prompts/b-large.md", strings.Repeat("x", maxPromptBytes+1))
	f.mustWrite()
	_, content := f.entries()
	if m := f.manifest(content); m.Prompts != maxPrompts {
		t.Errorf("prompts = %d, want %d", m.Prompts, maxPrompts)
	}
	for name, want := range map[string]bool{"a-limit": true, "b-large": false, "p000": true, "p498": true, "p499": false} {
		if _, ok := content["prompts/"+name+".md"]; ok != want {
			t.Errorf("%s is in the backup: %v, want %v", name, ok, want)
		}
	}
	if log := f.logged.String(); !strings.Contains(log, "promptsLeftOut=4") || strings.Contains(log, "b-large") {
		t.Errorf("log = %s, want 4 left out and no name", log)
	}
}

func TestTooLittleRoomIsSaidBeforeAnythingIsWritten(t *testing.T) {
	f := newFixture(t)
	f.free[f.target] = 1000
	wantFailure(t, f.write(), "disk_full", "Not enough space there: the backup needs about 1 MB.")
	f.wantClean()

	f.free[f.DataDir] = 1000
	wantFailure(t, f.write(), "disk_full",
		"Not enough space on the drive with OpenVatra's data: making a backup needs about 1 MB there for a moment.")
	f.wantClean()

	f.DiskFree = func(string) (uint64, error) { return 0, errors.New("a network drive that doesn't say") }
	f.mustWrite()
}

func TestSizeText(t *testing.T) {
	for bytes, want := range map[int64]string{0: "1 MB", 900 << 20: "900 MB", 3435973837: "3.2 GB"} {
		if got := sizeText(bytes); got != want {
			t.Errorf("sizeText(%d) = %q, want %q", bytes, got, want)
		}
	}
}

// failing is a target that fails at one step.
type failing struct {
	output
	write, sync error
}

func (f *failing) Write(p []byte) (int, error) {
	if f.write != nil {
		return 0, f.write
	}
	return f.output.Write(p)
}

func (f *failing) Sync() error { return errors.Join(f.sync, f.output.Sync()) }

func TestAFailureAtTheTargetKeepsTheOlderBackup(t *testing.T) {
	const full, notThere = "Not enough space there: the backup needs about 1 MB.", "The file couldn't be written there."
	write := func(errno syscall.Errno) error { return &os.PathError{Op: "write", Path: `E:\x.part`, Err: errno} }
	cases := map[string]struct {
		failing       failing
		code, message string
	}{
		"the disk is full":   {failing{write: write(112)}, "disk_full", full},
		"full at the end":    {failing{sync: write(39)}, "disk_full", full},
		"over the quota":     {failing{write: write(1295)}, "disk_full", full},
		"the drive is gone":  {failing{write: write(21)}, "backup_not_written", notThere},
		"it can't be synced": {failing{sync: write(21)}, "backup_not_written", notThere},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			if err := os.WriteFile(f.path, []byte("older"), 0o600); err != nil {
				t.Fatal(err)
			}
			create := f.create
			f.create = func(path string) (output, error) {
				file, err := create(path)
				c.failing.output = file
				return &c.failing, err
			}
			wantFailure(t, f.write(), c.code, c.message)
			f.wantClean("backup.zip")
			if data, err := os.ReadFile(f.path); err != nil || string(data) != "older" {
				t.Errorf("the older backup = %q, %v", data, err)
			}
		})
	}
	t.Run("the folder isn't there", func(t *testing.T) {
		f := newFixture(t)
		f.path = filepath.Join(f.target, "gone", "backup.zip")
		wantFailure(t, f.write(), "backup_not_written", notThere)
		f.wantClean()
	})
	t.Run("a folder has its name", func(t *testing.T) {
		f := newFixture(t)
		if err := os.Mkdir(f.path, 0o700); err != nil {
			t.Fatal(err)
		}
		wantFailure(t, f.write(), "backup_not_written", notThere)
		f.wantClean("backup.zip")
	})
}

func TestABackupReplacesAnOlderOne(t *testing.T) {
	f := newFixture(t)
	for _, name := range []string{f.path, f.path + ".part"} { // the second from a core that was killed
		if err := os.WriteFile(name, bytes.Repeat([]byte("older"), 1<<16), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.mustWrite()
	if _, content := f.entries(); len(content) != 2 {
		t.Errorf("%d entries, want 2", len(content))
	}
	f.wantClean("backup.zip")
}

func TestACancelledBackupKeepsTheOlderOne(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(event.ChatCreated{})
	f.attach("image", store.AttachmentRow{ChatID: chat}, chat)
	if err := os.WriteFile(f.path, []byte("older"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	create := f.create
	f.create = func(path string) (output, error) {
		file, err := create(path)
		cancel()
		return file, err
	}
	if err := f.Write(ctx, f.path, func(int64, int64) {}); !errors.Is(err, context.Canceled) {
		t.Errorf("Write = %v, want it cancelled", err)
	}
	f.wantClean("backup.zip")
	if data, err := os.ReadFile(f.path); err != nil || string(data) != "older" {
		t.Errorf("the older backup = %q, %v", data, err)
	}
}

func TestAnUnreadableFileFailsTheBackup(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(event.ChatCreated{})
	id := f.attach("image", store.AttachmentRow{ChatID: chat}, chat)
	// A folder in the file's place can be opened and not read.
	path := filepath.Join(f.DataDir, "attachments", chat, id)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	err := f.write()
	var known *datajob.Error
	if !errors.As(err, &known) || known.Code != "backup_unreadable" {
		t.Errorf("Write = %v, want backup_unreadable", err)
	}
	f.wantClean()
}

func TestAllowedNames(t *testing.T) {
	const id, other = "5f0c2a9e-1b7d-4c3e-9a41-0d6e8b2f7c15", "c81b6d02-7e4f-4a90-8b3c-f25a9e1d6470"
	for name, want := range map[string]bool{
		"manifest.json":                                    true,
		"openvatra.db":                                     true,
		"attachments/" + id + "/" + other:                  true,
		"attachments/" + id + "/" + other + ".txt":         true,
		"prompts/summary.md":                               true,
		"prompts/My Notes.md":                              true,
		"prompts/a..b.MD":                                  true,
		"Manifest.json":                                    false,
		"openvatra.db-wal":                                 false,
		"secrets/hf.token":                                 false,
		"attachments/pending/" + id:                        false,
		"attachments/" + id + "/" + other + ".exe":         false,
		"attachments/" + id + "/" + other + ".txt\n":       false,
		"attachments/" + id + "/../" + other:               false,
		"attachments/" + strings.ToUpper(id) + "/" + other: false,
		"/prompts/a.md":                                    false,
		"prompts/a.txt":                                    false,
		"prompts/.md":                                      false,
		"prompts/../a.md":                                  false,
		`prompts/..\a.md`:                                  false,
		"prompts/b/a.md":                                   false,
		"prompts/C:a.md":                                   false,
		"prompts/a.md:b.md":                                false,
		"prompts/a\x00.md":                                 false,
		"prompts/a\x1b.md":                                 false,
		"prompts/a\xff.md":                                 false,
		"prompts/what?.md":                                 false,
		"prompts/":                                         false,
		"":                                                 false,
	} {
		if got := allowed(name); got != want {
			t.Errorf("allowed(%q) = %v, want %v", name, got, want)
		}
	}
	names := entryNames{}
	if !names.take("prompts/a.md") || names.take("prompts/A.md") || !names.take("prompts/b.md") {
		t.Error("take lets a name in twice, or keeps another out")
	}
}

func TestRemoveLeftovers(t *testing.T) {
	f := newFixture(t)
	f.put("backup-tmp/openvatra.db", "from a core that was killed")
	f.put("prompts/a.md", "stays")
	if err := RemoveLeftovers(f.DataDir); err != nil {
		t.Fatal(err)
	}
	f.wantClean()
	if _, err := os.Stat(filepath.Join(f.DataDir, "prompts", "a.md")); err != nil {
		t.Error(err)
	}
}
