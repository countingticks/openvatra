package main

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/chats"
	"github.com/countingticks/openvatra/core/internal/config"
	"github.com/countingticks/openvatra/core/internal/engine/llamaserver"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/provider/llamacpp"
	"github.com/countingticks/openvatra/core/internal/store"
)

// writeGGUF writes the smallest header Discover reads: no tensors and general.architecture = arch ("llama" is a
// chat model, "bert" an embedding model).
func writeGGUF(t *testing.T, path, arch string) {
	t.Helper()
	le32 := func(b []byte, v uint32) []byte { return binary.LittleEndian.AppendUint32(b, v) }
	le64 := func(b []byte, v uint64) []byte { return binary.LittleEndian.AppendUint64(b, v) }
	str := func(b []byte, s string) []byte { return append(le64(b, uint64(len(s))), s...) }
	b := le32([]byte("GGUF"), 3)
	b = le64(b, 0) // tensors
	b = le64(b, 1) // keys
	b = str(b, "general.architecture")
	b = le32(b, 8) // string
	b = str(b, arch)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// embeddingFolder is a models folder with chat model c and embedding models e1 and e2.
func embeddingFolder(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeGGUF(t, filepath.Join(dir, "c.gguf"), "llama")
	writeGGUF(t, filepath.Join(dir, "e1.gguf"), "bert")
	writeGGUF(t, filepath.Join(dir, "e2.gguf"), "bert")
	return dir
}

func embeddingSettings(dir, chosen string, idleMinutes int) llamacpp.Resolved {
	return llamacpp.LlamaCppSettings{ModelsDir: &dir, EmbeddingModel: &chosen, IdleUnloadMinutes: &idleMinutes}.Resolve("")
}

func TestServingEmbeddingResolvesTheFolder(t *testing.T) {
	dir := embeddingFolder(t)
	onlyChat := t.TempDir()
	writeGGUF(t, filepath.Join(onlyChat, "c.gguf"), "llama")
	tests := []struct {
		name, dir, chosen, want string
	}{
		{"chosen embedding model", dir, "e2", "e2"},
		{"chosen model missing", dir, "gone", "e1"},
		{"chosen chat model", dir, "c", "e1"},
		{"no embedding model", onlyChat, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			emb := &servingEmbedding{}
			emb.Refresh(embeddingSettings(tt.dir, tt.chosen, 5))
			if got := emb.Get(); got != tt.want {
				t.Errorf("Get = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestServingEmbeddingAnswersWithoutTheDisk(t *testing.T) {
	dir := embeddingFolder(t)
	c := embeddingSettings(dir, "e2", 5)
	emb := &servingEmbedding{}
	emb.Refresh(c)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if got := emb.Get(); got != "e2" {
		t.Errorf("Get after the folder is gone = %q, want e2", got)
	}
	idle := idleTimeoutFunc(func() llamacpp.Resolved { return c }, emb)
	if got := idle("e2"); got != 0 {
		t.Errorf("idle time of the embedding model = %v, want 0", got)
	}
	if got := idle("c"); got != 5*time.Minute {
		t.Errorf("idle time of another model = %v, want 5m", got)
	}
}

func TestRefreshEmbeddingOnChange(t *testing.T) {
	dir := embeddingFolder(t)
	st, err := store.Open(t.TempDir(), event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := config.New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	registerSections(cfg, llamaserver.Env{}, "")
	resolve := func() llamacpp.Resolved {
		return config.Get[llamacpp.LlamaCppSettings](cfg, llamacpp.ID).Resolve("")
	}
	// put re-puts section at its rev, with change applied to the llamacpp settings when given.
	put := func(section string, change func(*llamacpp.LlamaCppSettings)) {
		t.Helper()
		e, err := cfg.Section(section)
		if err != nil {
			t.Fatal(err)
		}
		value := e.Value
		if change != nil {
			var s llamacpp.LlamaCppSettings
			if err := json.Unmarshal(e.Value, &s); err != nil {
				t.Fatal(err)
			}
			change(&s)
			if value, err = json.Marshal(s); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := cfg.Put(section, e.Rev, value); err != nil {
			t.Fatal(err)
		}
	}
	choose := func(id string) func(*llamacpp.LlamaCppSettings) {
		return func(s *llamacpp.LlamaCppSettings) { s.ModelsDir, s.EmbeddingModel = &dir, &id }
	}

	emb := &servingEmbedding{}
	cancel := refreshEmbeddingOnChange(cfg, resolve, emb)
	defer cancel()
	put(llamacpp.ID, choose("e1"))
	if got := emb.Get(); got != "e1" {
		t.Fatalf("after choosing e1: Get = %q", got)
	}
	put(llamacpp.ID, choose("e2"))
	if got := emb.Get(); got != "e2" {
		t.Fatalf("after choosing e2: Get = %q", got)
	}

	for _, name := range []string{"e1.gguf", "e2.gguf"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	put(chats.ID, nil)
	if got := emb.Get(); got != "e2" {
		t.Errorf("after a put of %s: Get = %q, want e2 (no refresh)", chats.ID, got)
	}
}
