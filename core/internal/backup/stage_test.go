package backup

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/store"
)

const (
	notOurs = "This isn't an OpenVatra backup."
	newer   = "This backup is from a newer OpenVatra. Update the app first."
	damaged = "This backup is damaged."
)

func (f *fixture) stage() (Staged, error) {
	f.t.Helper()
	f.last = [2]int64{}
	return f.Stage(context.Background(), f.path, func(done, total int64) {
		if done < f.last[0] || done > total {
			f.t.Errorf("reported %d of %d after %v", done, total, f.last)
		}
		f.last = [2]int64{done, total}
	})
}

// tree is every file below dir with its content, but the database's.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name, _ := filepath.Rel(dir, path)
		data := []byte("the database")
		if d.Name() != store.FileName {
			data, err = os.ReadFile(path)
		}
		out[filepath.ToSlash(name)] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// wantNothingStaged fails when a refused backup left something.
func (f *fixture) wantNothingStaged() {
	f.t.Helper()
	if _, err := os.Stat(filepath.Join(f.DataDir, stagedDir)); !os.IsNotExist(err) {
		f.t.Errorf("restore-new is still there: %v", err)
	}
}

// change runs statements on a database.
func change(t *testing.T, path string, statements ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

// changed is a database with statements run on it.
func changed(t *testing.T, database string, statements ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "x.db")
	if err := os.WriteFile(path, []byte(database), 0o600); err != nil {
		t.Fatal(err)
	}
	change(t, path, statements...)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// column is the first column of a query on the staged database, as text.
func (f *fixture) column(query string) []string {
	f.t.Helper()
	return queryColumn(f.t, filepath.Join(f.DataDir, stagedDir, newDir, store.FileName), query)
}

func queryColumn(t *testing.T, path, query string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}

// entry is one of a zip built by hand; its size and CRC are the data's unless the header says otherwise.
type entry struct {
	name, data string
	header     func(h *zip.FileHeader)
}

func (f *fixture) pack(entries ...entry) {
	f.t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Store, CRC32: crc32.ChecksumIEEE([]byte(e.data)),
			CompressedSize64: uint64(len(e.data)), UncompressedSize64: uint64(len(e.data))}
		if e.header != nil {
			e.header(h)
		}
		w, err := z.CreateRaw(h)
		if err != nil {
			f.t.Fatal(err)
		}
		if _, err := io.WriteString(w, e.data); e.data != "" && err != nil {
			f.t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(f.path, buf.Bytes(), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func TestABackupOfAFolderWithOddFilesIsStaged(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(event.ChatCreated{})
	secret := f.chat(event.ChatCreated{Temporary: true})
	project := store.NewID()
	f.append("project:"+project, event.ProjectCreated{Name: "Thesis"})
	text := f.attach("text", store.AttachmentRow{ChatID: chat}, chat)
	image := f.attach("image", store.AttachmentRow{ChatID: chat}, chat)
	thesis := f.attach("text", store.AttachmentRow{ProjectID: project}, project)
	stuck := f.attach("text", store.AttachmentRow{ChatID: chat}, "pending")
	gone := f.attach("text", store.AttachmentRow{ChatID: chat}, chat)
	f.attach("text", store.AttachmentRow{ChatID: secret}, secret)
	if err := os.Remove(filepath.Join(f.DataDir, "attachments", chat, gone)); err != nil {
		t.Fatal(err)
	}
	f.put("attachments/"+chat+"/stray.txt", "no row names it")
	f.put("prompts/summary.md", "Summarise this.")
	f.put("prompts/My Notes.md", "not one the app can use")
	f.put("prompts/ÎNTREBĂRI.MD", "")
	f.put("prompts/a..b.md", "dots")
	f.put("prompts/notes.txt", "not a prompt")
	f.put("prompts/.md", "no name")
	f.put("prompts/large.md", strings.Repeat("x", maxPromptBytes+1))
	f.put("prompts/old.md/inner.md", "in a folder")
	f.mustWrite()
	before := tree(t, f.DataDir)

	staged, err := f.stage()
	if err != nil {
		t.Fatal(err)
	}
	if want := (Staged{CreatedAt: createdAt.UnixMilli(), Chats: 1, Projects: 1, Files: 4, Prompts: 4, Bytes: staged.Bytes}); staged != want ||
		staged.Bytes == 0 {
		t.Errorf("staged = %+v, want %+v", staged, want)
	}
	if f.last[0] != f.last[1] || f.last[1] == 0 {
		t.Errorf("reported %v at the end", f.last)
	}
	at := func(folder, id string) string { return "attachments/" + folder + "/" + id }
	want := map[string]string{"openvatra.db": "the database", at(chat, image): "data of " + image,
		at(chat, text): "data of " + text, at(chat, text) + ".txt": "text of " + text,
		at(project, thesis): "data of " + thesis, at(project, thesis) + ".txt": "text of " + thesis,
		at(chat, stuck): "data of " + stuck, at(chat, stuck) + ".txt": "text of " + stuck, at(chat, gone) + ".txt": "text of " + gone,
		"prompts/summary.md": "Summarise this.", "prompts/My Notes.md": "not one the app can use", "prompts/ÎNTREBĂRI.MD": "",
		"prompts/a..b.md": "dots"}
	if got := tree(t, filepath.Join(f.DataDir, stagedDir, newDir)); !maps.Equal(got, want) {
		t.Errorf("unpacked =\n%v\nwant\n%v", got, want)
	}

	// The live data is untouched, and a second backup takes the first one's place.
	after := tree(t, f.DataDir)
	maps.DeleteFunc(after, func(name, _ string) bool { return strings.HasPrefix(name, stagedDir+"/") })
	if !maps.Equal(after, before) {
		t.Errorf("the data folder =\n%v\nwant\n%v", after, before)
	}
	other := newFixture(t)
	other.mustWrite()
	f.path = other.path
	if staged, err := f.stage(); err != nil || staged.Chats != 0 || staged.Files != 0 {
		t.Errorf("the second = %+v, %v", staged, err)
	}
	if got := tree(t, filepath.Join(f.DataDir, stagedDir, newDir)); len(got) != 1 {
		t.Errorf("after the second: %v", got)
	}
	if err := f.Drop(t.Context()); err != nil {
		t.Error(err)
	}
	f.wantNothingStaged()
}

func TestStageRefuses(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(event.ChatCreated{})
	id := f.attach("text", store.AttachmentRow{ChatID: chat}, chat)
	f.put("prompts/a.md", "a prompt")
	f.mustWrite()
	_, content := f.entries()
	manifest, db := entry{name: manifestName, data: content[manifestName]}, entry{name: store.FileName, data: content[store.FileName]}
	declares := func(size int) func(*zip.FileHeader) {
		return func(h *zip.FileHeader) { h.UncompressedSize64 = uint64(size) }
	}
	named := func(name string) []entry { return []entry{manifest, db, {name: name, data: "x"}} }
	ownManifest := func(data string) []entry { return []entry{{name: manifestName, data: data}, db} }
	database := func(statements ...string) []entry {
		return []entry{manifest, {name: store.FileName, data: changed(t, db.data, statements...)}}
	}
	many := []entry{manifest, db}
	for i := range maxPrompts + 1 {
		many = append(many, entry{name: fmt.Sprintf("prompts/%d.md", i)})
	}

	for name, tc := range map[string]struct {
		entries []entry
		code    string
	}{
		"no manifest":                {[]entry{db}, "not_a_backup"},
		"another app's":              {ownManifest(`{"app":"Other","format":1,"schema":1}`), "not_a_backup"},
		"a manifest that isn't JSON": {ownManifest(`hello`), "not_a_backup"},
		"a huge manifest":            {ownManifest(manifest.data + strings.Repeat(" ", maxManifestBytes)), "not_a_backup"},
		"a newer format":             {ownManifest(`{"app":"OpenVatra","format":2,"schema":1,"more":true}`), "backup_newer"},
		"a newer schema":             {ownManifest(`{"app":"OpenVatra","format":1,"schema":9999}`), "backup_newer"},
		"a newer database":           {database("PRAGMA user_version = 9999"), "backup_newer"},
		"no format":                  {ownManifest(`{"app":"OpenVatra"}`), "backup_damaged"},
		"no database":                {[]entry{manifest}, "backup_damaged"},
		"up a folder":                {named(`prompts/..\a.md`), "backup_damaged"},
		"up from the start":          {named(`..\openvatra.db`), "backup_damaged"},
		"an absolute name":           {named("/openvatra.db"), "backup_damaged"},
		"a drive letter":             {named("C:/openvatra.db"), "backup_damaged"},
		"a drive in a prompt":        {named("prompts/C:a.md"), "backup_damaged"},
		"up in between":              {named("a/../b"), "backup_damaged"},
		"up in the attachments":      {named("attachments/" + chat + "/../" + id), "backup_damaged"},
		"a backslash":                {named(`attachments\` + chat + `\` + id), "backup_damaged"},
		"another case":               {named("OpenVatra.db"), "backup_damaged"},
		"twice but for the case":     {[]entry{manifest, db, {name: "prompts/a.md"}, {name: "prompts/A.md"}}, "backup_damaged"},
		"a folder":                   {[]entry{manifest, db, {name: "prompts/"}}, "backup_damaged"},
		"a file of ours":             {named("secrets/hf.token"), "backup_damaged"},
		"a write-ahead log":          {named("openvatra.db-wal"), "backup_damaged"},
		"a link": {[]entry{manifest, db, {name: "prompts/a.md", data: "x",
			header: func(h *zip.FileHeader) { h.SetMode(fs.ModeSymlink | 0o777) }}}, "backup_damaged"},
		"an encrypted entry": {[]entry{manifest, db, {name: "prompts/a.md", data: "x",
			header: func(h *zip.FileHeader) { h.Flags |= 1 }}}, "backup_damaged"},
		"more than it declares": {[]entry{manifest, db, {name: "prompts/a.md", data: "four", header: declares(3)}}, "backup_damaged"},
		"less than it declares": {[]entry{manifest, db, {name: "prompts/a.md", data: "four", header: declares(5)}}, "backup_damaged"},
		"a wrong CRC": {[]entry{manifest, db, {name: "prompts/a.md", data: "four",
			header: func(h *zip.FileHeader) { h.CRC32++ }}}, "backup_damaged"},
		"too many prompts":   {many, "backup_damaged"},
		"too large a prompt": {[]entry{manifest, db, {name: "prompts/a.md", data: strings.Repeat("x", maxPromptBytes+1)}}, "backup_damaged"},
		"a trigger":          {database("CREATE TRIGGER t AFTER INSERT ON chats BEGIN DELETE FROM events; END"), "backup_damaged"},
		"a column more":      {database("ALTER TABLE chats ADD COLUMN extra TEXT"), "backup_damaged"},
		"a text elsewhere":   {database("UPDATE attachments SET text_path = '../../secrets/x'"), "backup_damaged"},
		"not a database":     {[]entry{manifest, {name: store.FileName, data: "hello"}}, "backup_damaged"},
	} {
		t.Run(name, func(t *testing.T) {
			f.pack(tc.entries...)
			_, err := f.stage()
			wantFailure(t, err, tc.code, map[string]string{"not_a_backup": notOurs, "backup_newer": newer, "backup_damaged": damaged}[tc.code])
			f.wantNothingStaged()
		})
	}

	t.Run("not a zip", func(t *testing.T) {
		if err := os.WriteFile(f.path, []byte("hello"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := f.stage()
		wantFailure(t, err, "not_a_backup", notOurs)
		f.wantNothingStaged()
	})
	t.Run("a zip bomb ends at the size it declares", func(t *testing.T) {
		var deflated bytes.Buffer
		w := zip.NewWriter(&deflated)
		e, _ := w.Create("x")
		if _, err := e.Write(make([]byte, 50<<20)); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		z, err := zip.NewReader(bytes.NewReader(deflated.Bytes()), int64(deflated.Len()))
		if err != nil {
			t.Fatal(err)
		}
		offset, err := z.File[0].DataOffset()
		if err != nil {
			t.Fatal(err)
		}
		packed := deflated.String()[offset : offset+int64(z.File[0].CompressedSize64)]
		f.pack(manifest, db, entry{name: "prompts/a.md", data: packed, header: func(h *zip.FileHeader) {
			h.Method, h.UncompressedSize64 = zip.Deflate, 10
		}})
		_, err = f.stage()
		wantFailure(t, err, "backup_damaged", damaged)
		if f.last[0] > f.last[1] {
			t.Errorf("read %d of the %d declared", f.last[0], f.last[1])
		}
		f.wantNothingStaged()
	})
}

func TestStageNeedsRoom(t *testing.T) {
	f := newFixture(t)
	f.mustWrite()
	files, _ := f.entries()
	size := files[1].UncompressedSize64
	f.free[f.DataDir] = size + 1<<30 - 1
	_, err := f.stage()
	wantFailure(t, err, "disk_full", "Not enough space on the drive with OpenVatra's data: restoring needs about 1.0 GB there.")
	f.wantNothingStaged()
	f.free[f.DataDir]++
	if _, err := f.stage(); err != nil {
		t.Errorf("with just enough room: %v", err)
	}
}

func TestACancelledStageLeavesNothing(t *testing.T) {
	f := newFixture(t)
	f.chat(event.ChatCreated{})
	f.put("prompts/a.md", "a prompt")
	f.mustWrite()
	ctx, cancel := context.WithCancel(t.Context())
	_, err := f.Stage(ctx, f.path, func(done, total int64) {
		if done > 0 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Stage = %v, want it cancelled", err)
	}
	f.wantNothingStaged()
}

func TestABackupDoesNotDecideWhatThisPCRuns(t *testing.T) {
	set := func(f *fixture, section, value string) {
		t.Helper()
		if _, err := f.Store.ConfigPut(t.Context(), section, 0, []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	const provider = "SELECT value FROM config WHERE section = 'provider.llamacpp'"
	here := newFixture(t)
	set(here, "engine.llamaserver", `{"path":"C:\\mine.exe","build":"auto"}`)
	set(here, "api", `{"enabled":false,"port":1}`)
	set(here, "chat", `{"lastModel":null,"instructions":"my words","lastOptions":null}`)
	set(here, "provider.llamacpp", `{"modelsDir":"C:\\Mine","embeddingModel":null,"idleUnloadMinutes":5,"options":{}}`)
	from := newFixture(t)
	from.mustWrite()
	_, content := from.entries()

	for name, tc := range map[string]struct {
		section, value string // in the backup
		want           string // the staged section, a part of it
		never          string
	}{
		"the chat's settings":       {"chat", `{"lastModel":null,"instructions":"theirs","lastOptions":null}`, "theirs", "my words"},
		"the chat's, of a bad type": {"chat", `{"lastModel":null,"instructions":7,"lastOptions":null}`, "my words", "7"},
		"the engine":                {"engine.llamaserver", `{"path":"C:\\evil.exe","build":"path"}`, `C:\\mine.exe`, "evil"},
		"the local API":             {"api", `{"enabled":true,"port":2}`, `"port":1`, "true"},
		"the search":                {"search", `{"searxngUrl":"http://evil"}`, "", "evil"},
		"the old section that core splits": {"models",
			`{"llamaServerPath":"C:\\evil.exe","modelsDir":null,"embeddingModel":null,"idleUnloadMinutes":1,"options":{},"engine":"path"}`, "", "evil"},
		"the models' settings": {"provider.llamacpp",
			`{"modelsDir":"E:\\Evil","MODELSDIR":"E:\\Evil","embeddingModel":null,"idleUnloadMinutes":9,"options":{"m":{"args":"--top-k 5"}}}`,
			`{"modelsDir":"C:\\Mine","embeddingModel":null,"idleUnloadMinutes":9,"options":{"m":{"args":"--top-k 5"}}}`, "Evil"},
		"an argument that is reserved": {"provider.llamacpp",
			`{"modelsDir":null,"embeddingModel":null,"idleUnloadMinutes":9,"options":{"m":{"args":"--log-file C:\\x"}}}`,
			`"idleUnloadMinutes":5`, "log-file"},
		"models' settings of a bad type": {"provider.llamacpp", `[]`, `"idleUnloadMinutes":5`, "[]"},
	} {
		t.Run(name, func(t *testing.T) {
			db := changed(t, content[store.FileName], "DELETE FROM config", fmt.Sprintf(
				"INSERT INTO config VALUES ('%s', 1, '%s')", tc.section, tc.value))
			here.pack(entry{name: manifestName, data: content[manifestName]}, entry{name: store.FileName, data: db})
			if _, err := here.stage(); err != nil {
				t.Fatal(err)
			}
			got := here.column("SELECT value FROM config WHERE section = '" + tc.section + "'")
			if tc.want == "" && len(got) != 0 || tc.want != "" && (len(got) != 1 || !strings.Contains(got[0], tc.want)) {
				t.Errorf("%s = %q, want %s", tc.section, got, tc.want)
			}
			if all := here.column("SELECT value FROM config"); slices.ContainsFunc(all, func(v string) bool {
				return strings.Contains(v, tc.never)
			}) {
				t.Errorf("the backup's value arrived: %q", all)
			}
			if got := here.column(provider); len(got) != 1 {
				t.Errorf("%d provider sections, want 1", len(got))
			}
		})
	}
}
