package importer

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/datajob"
)

var bg = context.Background()

// result is what a Read called.
type result struct {
	chats       []Chat
	bad         int
	done, total int64
}

func (r result) ids() []string {
	var ids []string
	for _, c := range r.chats {
		ids = append(ids, c.ID)
	}
	return ids
}

func read(path string) (result, error) {
	var r result
	err := Read(bg, path, func(done, total int64) { r.done, r.total = done, total },
		func(c Chat) error { r.chats = append(r.chats, c); return nil }, func() { r.bad++ })
	return r, err
}

func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// entry is a file of a zip; size other than 0 is what the zip says instead of its real one.
type entry struct {
	name, data string
	size       int
}

func writeZip(t *testing.T, entries ...entry) string {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, e := range entries {
		var packed bytes.Buffer
		f, _ := flate.NewWriter(&packed, flate.DefaultCompression)
		if _, err := f.Write([]byte(e.data)); err != nil {
			t.Fatal(err)
		}
		f.Close()
		size := len(e.data)
		if e.size != 0 {
			size = e.size
		}
		w, err := z.CreateRaw(&zip.FileHeader{Name: e.name, Method: zip.Deflate,
			CompressedSize64: uint64(packed.Len()), UncompressedSize64: uint64(size)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(packed.Bytes()); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return writeFile(t, "export.zip", buf.Bytes())
}

// conversation is the JSON of a ChatGPT conversation of one question.
func conversation(id string) string {
	return fmt.Sprintf(`{"id":%q,"title":"T","create_time":1700000000,"current_node":"q","mapping":{"q":{"parent":null,
		"message":{"author":{"role":"user"},"content":{"content_type":"text","parts":["Question"]}}}}}`, id)
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	var known *datajob.Error
	if !errors.As(err, &known) || known.Code != code {
		t.Errorf("err = %v, want %s", err, code)
	}
}

func TestAZipsConversationFilesAreReadByName(t *testing.T) {
	path := writeZip(t,
		entry{name: "export/conversations-001.json", data: "[" + conversation("c") + "]"},
		entry{name: "export/chat.html", data: "<html>"},
		entry{name: "export/shared_conversations.json", data: "[" + conversation("shared") + "]"},
		entry{name: "export/conversations-000.json", data: "\uFEFF\n[" + conversation("a") + ",\n" + conversation("b") + "]\n"},
		entry{name: "conversations.json", data: "[]"},
	)
	r, err := read(path)
	if err != nil || r.bad != 0 || !slices.Equal(r.ids(), []string{"a", "b", "c"}) {
		t.Errorf("read %v, %d bad, %v; want a, b, c", r.ids(), r.bad, err)
	}
	if r.done != r.total || r.total == 0 {
		t.Errorf("progress ended at %d of %d", r.done, r.total)
	}
}

func TestAJSONFileIsReadAsItIs(t *testing.T) {
	r, err := read(writeFile(t, "renamed.JSON", []byte("["+conversation("a")+"]")))
	if err != nil || !slices.Equal(r.ids(), []string{"a"}) || r.done != r.total || r.total == 0 {
		t.Errorf("read %+v, %v", r, err)
	}
}

func TestWhatIsNoExport(t *testing.T) {
	for name, path := range map[string]string{
		"a zip without conversations": writeZip(t, entry{name: "user.json", data: "{}"}),
		"no zip":                      writeFile(t, "a.zip", []byte("hello")),
		"an object":                   writeFile(t, "a.json", []byte(`{"a":[]}`)),
		"an empty file":               writeFile(t, "a.json", nil),
		"an array of something else":  writeFile(t, "a.json", []byte(`[1, {"title":"x"}, "y"]`)),
	} {
		t.Run(name, func(t *testing.T) {
			r, err := read(path)
			wantCode(t, err, "not_an_export")
			if len(r.chats) != 0 || r.bad != 0 {
				t.Errorf("read %+v", r)
			}
		})
	}
}

func TestAFileThatCannotBeOpened(t *testing.T) {
	_, err := read(filepath.Join(t.TempDir(), "gone.json"))
	wantCode(t, err, "export_unreadable")
}

func TestABadConversationIsCountedAndTheNextOneRead(t *testing.T) {
	deep := strings.Repeat("[", 100_000) + strings.Repeat("]", 100_000)
	for name, bad := range map[string]string{
		"not JSON":              `{"mapping": nope, "x": "]"}`,
		"nested 100,000 levels": `{"mapping":{},"x":` + deep + `}`,
		"nothing":               ``,
	} {
		t.Run(name, func(t *testing.T) {
			r, err := read(writeFile(t, "a.json", []byte("["+bad+","+conversation("a")+","+bad+","+conversation("b")+"]")))
			if err != nil || r.bad != 2 || !slices.Equal(r.ids(), []string{"a", "b"}) {
				t.Errorf("read %v, %d bad, %v; want a and b, 2 bad", r.ids(), r.bad, err)
			}
		})
	}
}

func TestFormatsAreToldApartPerConversation(t *testing.T) {
	r, err := read(filepath.Join("testdata", "chatgpt", "mixed.json"))
	if err != nil || r.bad != 2 || !slices.Equal(r.ids(), []string{"one", "claude", "two"}) {
		t.Fatalf("read %v, %d bad, %v; want one, claude and two, 2 bad", r.ids(), r.bad, err)
	}
	if got := r.chats[0].Turns[0].Text; got != `Brackets ]}, and "quotes\"` {
		t.Errorf("text = %q", got)
	}
}

func TestAnExportThatBreaksOffKeepsWhatCameBefore(t *testing.T) {
	whole := "[" + conversation("a") + "," + conversation("b") + "]"
	for name, path := range map[string]string{
		"a cut file":             writeFile(t, "a.json", []byte(whole[:len(whole)-20])),
		"a cut entry":            writeZip(t, entry{name: "conversations.json", data: whole[:len(whole)-20]}),
		"no comma after it":      writeFile(t, "a.json", []byte("["+conversation("a"))),
		"no more after a comma":  writeFile(t, "a.json", []byte("["+conversation("a")+",")),
		"the second file is cut": writeZip(t, entry{name: "conversations-0.json", data: "[" + conversation("a") + "]"}, entry{name: "conversations-1.json"}),
	} {
		t.Run(name, func(t *testing.T) {
			r, err := read(path)
			if !errors.Is(err, ErrDamaged) || !slices.Equal(r.ids(), []string{"a"}) || r.bad != 0 {
				t.Errorf("read %v, %d bad, %v; want a, then ErrDamaged", r.ids(), r.bad, err)
			}
		})
	}
}

func TestAZipEntryWhoseSizeLies(t *testing.T) {
	data := "[" + conversation("a") + strings.Repeat(" ", 200<<10) + "," + conversation("b") + "]"
	for name, size := range map[string]int{"smaller": 100 << 10, "larger": 1 << 40} {
		t.Run(name, func(t *testing.T) {
			r, err := read(writeZip(t, entry{name: "conversations.json", data: data, size: size}))
			if !errors.Is(err, ErrDamaged) || !slices.Equal(r.ids(), []string{"a"}) {
				t.Errorf("read %v, %v; want a, then ErrDamaged", r.ids(), err)
			}
			if r.done > r.total {
				t.Errorf("progress is %d of %d", r.done, r.total)
			}
		})
	}
}

// endless is a reader of one letter.
type endless struct{}

func (endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	return len(p), nil
}

func TestAHugeConversationIsSkippedWithoutBeingKept(t *testing.T) {
	const gigabyte = 1 << 30
	var r result
	e := &export{ctx: bg, progress: func(int64, int64) {}, bad: func() { r.bad++ }, now: time.Now(),
		each: func(c Chat) error { r.chats = append(r.chats, c); return nil }}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	err := e.readArray(io.MultiReader(strings.NewReader(`[{"mapping":{"q":"`), io.LimitReader(endless{}, gigabyte),
		strings.NewReader(`"}},`+conversation("a")+`]`)))
	runtime.ReadMemStats(&after)
	if err != nil || r.bad != 1 || !slices.Equal(r.ids(), []string{"a"}) {
		t.Errorf("read %v, %d bad, %v; want a, 1 bad", r.ids(), r.bad, err)
	}
	if used := after.TotalAlloc - before.TotalAlloc; used >= gigabyte {
		t.Errorf("%d MB were allocated", used>>20)
	}
}

func TestReadStopsAtEachsErrorAndAtACancel(t *testing.T) {
	path := writeFile(t, "a.json", []byte("["+conversation("a")+","+conversation("b")+"]"))
	boom := errors.New("boom")
	calls := 0
	err := Read(bg, path, func(int64, int64) {}, func(Chat) error { calls++; return boom }, func() {})
	if err != boom || calls != 1 {
		t.Errorf("err = %v after %d calls, want each's after 1", err, calls)
	}
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if err := Read(ctx, path, func(int64, int64) {}, func(Chat) error { return nil }, func() {}); err != context.Canceled {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}
