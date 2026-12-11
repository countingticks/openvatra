package models

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// touch creates empty files (and their folders) under root.
func touch(t *testing.T, root string, files ...string) {
	t.Helper()
	for _, f := range files {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDiscover(t *testing.T) {
	tests := []struct {
		name  string
		files []string
		want  []Model // paths relative to root, filled in below
	}{
		{"empty folder", nil, nil},
		{"ignores other files", []string{"notes.txt", "a.bin"}, nil},
		{
			"plain files, sorted, any extension case",
			[]string{"b.gguf", "A.GGUF"},
			[]Model{{ID: "A", Path: "A.GGUF"}, {ID: "b", Path: "b.gguf"}},
		},
		{
			"subfolders are searched",
			[]string{"qwen/q.gguf"},
			[]Model{{ID: "q", Path: "qwen/q.gguf"}},
		},
		{
			"split model counts once, via its first part",
			[]string{"big-00002-of-00003.gguf", "big-00001-of-00003.gguf", "big-00003-of-00003.gguf"},
			[]Model{{ID: "big", Path: "big-00001-of-00003.gguf"}},
		},
		{
			"mmproj is attached, not listed",
			[]string{"v/vision.gguf", "v/mmproj-vision-f16.gguf"},
			[]Model{{ID: "vision", Path: "v/vision.gguf", MMProj: "v/mmproj-vision-f16.gguf"}},
		},
		{
			"a <model>-mmproj file is attached, not listed",
			[]string{"v/qwen-7b-q4_K_M.gguf", "v/qwen-7b-mmproj.gguf"},
			[]Model{{ID: "qwen-7b-q4_K_M", Path: "v/qwen-7b-q4_K_M.gguf", MMProj: "v/qwen-7b-mmproj.gguf"}},
		},
		{
			"each model gets its own projector from a shared folder",
			[]string{"v/gemma-26b.gguf", "v/gemma-26b-mmproj.gguf", "v/mmproj-qwen-7b-f16.gguf", "v/qwen-7b-q4.gguf"},
			[]Model{
				{ID: "gemma-26b", Path: "v/gemma-26b.gguf", MMProj: "v/gemma-26b-mmproj.gguf"},
				{ID: "qwen-7b-q4", Path: "v/qwen-7b-q4.gguf", MMProj: "v/mmproj-qwen-7b-f16.gguf"},
			},
		},
		{
			"a model without its own projector gets none, not a neighbour's",
			[]string{"v/gemma-12b.gguf", "v/gemma-12b-mmproj.gguf", "v/qwen3-8b-q4.gguf"},
			[]Model{
				{ID: "gemma-12b", Path: "v/gemma-12b.gguf", MMProj: "v/gemma-12b-mmproj.gguf"},
				{ID: "qwen3-8b-q4", Path: "v/qwen3-8b-q4.gguf"},
			},
		},
		{
			"similar names: the projector goes to the closer model only",
			[]string{"v/qwen3.6-35b.gguf", "v/qwen3.8-27b.gguf", "v/qwen3.8-27b-mmproj.gguf"},
			[]Model{
				{ID: "qwen3.6-35b", Path: "v/qwen3.6-35b.gguf"},
				{ID: "qwen3.8-27b", Path: "v/qwen3.8-27b.gguf", MMProj: "v/qwen3.8-27b-mmproj.gguf"},
			},
		},
		{
			"a generic projector is used when the folder has one model",
			[]string{"v/vision-q4.gguf", "v/mmproj-F16.gguf"},
			[]Model{{ID: "vision-q4", Path: "v/vision-q4.gguf", MMProj: "v/mmproj-F16.gguf"}},
		},
		{
			"a generic projector is not guessed among several models",
			[]string{"v/a.gguf", "v/b.gguf", "v/mmproj-F16.gguf"},
			[]Model{{ID: "a", Path: "v/a.gguf"}, {ID: "b", Path: "v/b.gguf"}},
		},
		{
			"mmproj in another folder is not attached",
			[]string{"a/m.gguf", "b/mmproj-x.gguf"},
			[]Model{{ID: "m", Path: "a/m.gguf"}},
		},
		{
			"same id twice: first folder wins",
			[]string{"a/m.gguf", "b/m.gguf"},
			[]Model{{ID: "m", Path: "a/m.gguf"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			touch(t, root, tt.files...)

			got, err := Discover(root)
			if err != nil {
				t.Fatal(err)
			}

			// The files are empty, so every kind is "unreadable"; kinds have their own tests (gguf_test.go), and so
			// do parts (TestDiscoverParts).
			for i := range got {
				got[i].Kind, got[i].Error, got[i].Parts = "", "", nil
			}
			var want []Model
			for _, m := range tt.want {
				m.Path = filepath.Join(root, filepath.FromSlash(m.Path))
				if m.MMProj != "" {
					m.MMProj = filepath.Join(root, filepath.FromSlash(m.MMProj))
				}
				want = append(want, m)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestDiscoverParts(t *testing.T) {
	tests := []struct {
		name  string
		files []string
		want  map[string][]string // id -> parts, relative to root
	}{
		{"a single file is its only part", []string{"a.gguf"}, map[string][]string{"a": {"a.gguf"}}},
		{
			"split parts first to last, whatever order they are written in",
			[]string{"big-00003-of-00003.gguf", "big-00002-of-00003.gguf", "big-00001-of-00003.gguf"},
			map[string][]string{"big": {"big-00001-of-00003.gguf", "big-00002-of-00003.gguf", "big-00003-of-00003.gguf"}},
		},
		{
			"a projector is not a part",
			[]string{"v/vision.gguf", "v/mmproj-vision-f16.gguf"},
			map[string][]string{"vision": {"v/vision.gguf"}},
		},
		{
			"a same-named model in another folder adds no parts",
			[]string{"a/m-00001-of-00002.gguf", "a/m-00002-of-00002.gguf", "b/m-00001-of-00002.gguf", "b/m-00002-of-00002.gguf"},
			map[string][]string{"m": {"a/m-00001-of-00002.gguf", "a/m-00002-of-00002.gguf"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			// Write in the listed order so the reverse-order case really lands that way on disk.
			for _, f := range tt.files {
				touch(t, root, f)
			}
			got, err := Discover(root)
			if err != nil {
				t.Fatal(err)
			}
			parts := map[string][]string{}
			for _, m := range got {
				parts[m.ID] = m.Parts
			}
			want := map[string][]string{}
			for id, ps := range tt.want {
				for _, p := range ps {
					want[id] = append(want[id], filepath.Join(root, filepath.FromSlash(p)))
				}
			}
			if !reflect.DeepEqual(parts, want) {
				t.Fatalf("parts = %v, want %v", parts, want)
			}
		})
	}
}

func TestDiscoverWithoutFolder(t *testing.T) {
	for name, root := range map[string]string{
		"not configured": "",
		"does not exist": filepath.Join(t.TempDir(), "missing"),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Discover(root)
			if err != nil || len(got) != 0 {
				t.Fatalf("got %v, %v; want no models and no error", got, err)
			}
		})
	}
}

func TestDiscoverSizes(t *testing.T) {
	root := t.TempDir()
	write := func(name string, size int) {
		if err := os.WriteFile(filepath.Join(root, name), make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("small.gguf", 3)
	write("big-00001-of-00002.gguf", 5)
	write("big-00002-of-00002.gguf", 7)

	got, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	sizes := map[string]int64{}
	for _, m := range got {
		sizes[m.ID] = m.SizeBytes
	}
	if want := map[string]int64{"big": 12, "small": 3}; !reflect.DeepEqual(sizes, want) {
		t.Fatalf("sizes = %v, want %v (a split model counts all its parts)", sizes, want)
	}
}

func TestDiscoverShapeSizes(t *testing.T) {
	root := t.TempDir()
	put := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	data := buildFile(3, denseKeys(), nil, 100)
	put("v.gguf", data)
	put("v-mmproj.gguf", make([]byte, 77))

	got, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Shape.FileBytes != int64(len(data)) || got[0].Shape.FileBytes != got[0].SizeBytes ||
		got[0].Shape.ProjectorBytes != 77 {
		t.Fatalf("got %+v, want FileBytes = SizeBytes = %d and ProjectorBytes 77", got, len(data))
	}
}

func TestDiscoverSplitMoE(t *testing.T) {
	// block_count 3 matches the three expert tensors below, so the completeness rule finds every layer.
	keys := append(denseKeys()[:2:2], append([]kv{u32KV("llama.block_count", 3)}, denseKeys(u32KV("llama.expert_count", 8))[3:]...)...)
	// Later parts carry no keys at all, not even the architecture.
	part := func(n int, tensors []tensor, data int) []byte {
		if n == 1 {
			return buildFile(3, keys, tensors, data)
		}
		return buildFile(3, nil, tensors, data)
	}
	exps := func(name string) []tensor { return []tensor{{name, []uint64{1}, 0}} }

	tests := []struct {
		name        string
		skipPart2   bool
		wantExperts int64
		wantInputs  int64
		wantLayers  int
	}{
		// Part 3 ends with an input table, as Qwen4's last part is its per_layer_token_embd.
		{"all parts present", false, 100 + 200 + 100, 200, 3},
		{"part 2 missing", true, 0, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			put := func(name string, data []byte) {
				if err := os.WriteFile(filepath.Join(root, name), data, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			put("big-00001-of-00003.gguf", part(1, exps("blk.0.ffn_up_exps.weight"), 100))
			if !tt.skipPart2 {
				put("big-00002-of-00003.gguf", part(2, exps("blk.1.ffn_up_exps.weight"), 200))
			}
			put("big-00003-of-00003.gguf", part(3, []tensor{
				{"blk.2.ffn_up_exps.weight", []uint64{1}, 0}, {"per_layer_token_embd.weight", []uint64{1}, 100},
			}, 300))

			got, err := Discover(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 {
				t.Fatalf("got %d models, want 1", len(got))
			}
			if s := got[0].Shape; s.ExpertBytes != tt.wantExperts || s.InputBytes != tt.wantInputs || s.Layers != tt.wantLayers {
				t.Fatalf("shape = %+v, want ExpertBytes %d, InputBytes %d and Layers %d", s, tt.wantExperts, tt.wantInputs, tt.wantLayers)
			}
		})
	}
}

func TestDiscoverSplitCompleteness(t *testing.T) {
	keys := layerKeys(49, -1)
	tests := []struct {
		name    string
		parts   map[int][]int // part number -> blocks; a missing number is a missing part
		count   int
		kind    Kind
		message string
		layers  int
	}{
		{"two halves make a whole", map[int][]int{1: blockRange(0, 24), 2: blockRange(25, 48)}, 2, KindChat, "", 49},
		{"two parts leave a gap", map[int][]int{1: blockRange(0, 20), 2: blockRange(25, 48)}, 2, KindUnreadable, IncompleteMessage(45, 49), 0},
		{"a missing part is not judged", map[int][]int{1: blockRange(0, 10), 3: blockRange(40, 48)}, 3, KindChat, "", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			for n, blocks := range tt.parts {
				var k []kv
				if n == 1 {
					k = keys
				}
				name := fmt.Sprintf("big-%05d-of-%05d.gguf", n, tt.count)
				if err := os.WriteFile(filepath.Join(root, name), withBlocks(k, blocks...), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			got, err := Discover(root)
			if err != nil || len(got) != 1 {
				t.Fatalf("Discover = %+v, %v; want one model", got, err)
			}
			if m := got[0]; m.Kind != tt.kind || m.Error != tt.message || m.Shape.Layers != tt.layers {
				t.Fatalf("kind %q, error %q, Layers %d; want %q, %q, %d", m.Kind, m.Error, m.Shape.Layers, tt.kind, tt.message, tt.layers)
			}
		})
	}
}

var (
	chatHeader = buildHeader(3, strKV("general.architecture", "llama"))
	bertHeader = buildHeader(3, strKV("general.architecture", "bert"))
)

// writeModel writes data to root/name (folders included) and sets its modification time.
func writeModel(t *testing.T, root, name string, data []byte, mtime time.Time) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

// discoverCounted is Discover plus how many lists it built (0 = answered from the cache).
func discoverCounted(t *testing.T, root string) ([]Model, int64) {
	t.Helper()
	before := discoverBuilds.Load()
	got, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	return got, discoverBuilds.Load() - before
}

func idsOf(list []Model) []string {
	ids := []string{}
	for _, m := range list {
		ids = append(ids, m.ID)
	}
	return ids
}

func kindIn(list []Model, id string) Kind {
	for _, m := range list {
		if m.ID == id {
			return m.Kind
		}
	}
	return ""
}

func TestDiscoverAnswersAnUnchangedFolderFromMemory(t *testing.T) {
	root := t.TempDir()
	t0 := time.Now().Add(-time.Hour)
	writeModel(t, root, "a.gguf", chatHeader, t0)
	writeModel(t, root, "sub/b.gguf", bertHeader, t0)

	first, builds := discoverCounted(t, root)
	if builds != 1 {
		t.Fatalf("first Discover built %d lists, want 1", builds)
	}
	second, builds := discoverCounted(t, root)
	if builds != 0 {
		t.Errorf("second Discover built %d lists, want 0", builds)
	}
	if !reflect.DeepEqual(first, second) {
		t.Errorf("second list = %+v, want %+v", second, first)
	}
}

func TestDiscoverSeesEveryModelFileChange(t *testing.T) {
	root := t.TempDir()
	t0 := time.Now().Add(-time.Hour)
	writeModel(t, root, "a.gguf", chatHeader, t0)
	discoverCounted(t, root)

	steps := []struct {
		name   string
		change func()
		want   []string
	}{
		{"added", func() { writeModel(t, root, "b.gguf", chatHeader, t0) }, []string{"a", "b"}},
		{"removed", func() {
			if err := os.Remove(filepath.Join(root, "a.gguf")); err != nil {
				t.Fatal(err)
			}
		}, []string{"b"}},
		{"renamed", func() {
			if err := os.Rename(filepath.Join(root, "b.gguf"), filepath.Join(root, "c.gguf")); err != nil {
				t.Fatal(err)
			}
		}, []string{"c"}},
		{"added in a new subfolder", func() { writeModel(t, root, "new/d.gguf", chatHeader, t0) }, []string{"c", "d"}},
	}
	for _, s := range steps {
		s.change()
		got, builds := discoverCounted(t, root)
		if builds != 1 {
			t.Errorf("%s: built %d lists, want 1", s.name, builds)
		}
		if ids := idsOf(got); !reflect.DeepEqual(ids, s.want) {
			t.Errorf("%s: ids = %v, want %v", s.name, ids, s.want)
		}
	}
}

func TestDiscoverRereadsARewrittenModel(t *testing.T) {
	// "bert" is shorter than "llama"; padded, the embedding header has the chat header's size.
	padded := append(append([]byte(nil), bertHeader...), make([]byte, len(chatHeader)-len(bertHeader))...)
	t0 := time.Now().Add(-time.Hour)
	tests := []struct {
		name  string
		data  []byte
		mtime time.Time
		want  Kind
	}{
		{"another size", bertHeader, t0, KindEmbedding},
		{"same size, new mtime", padded, t0.Add(time.Minute), KindEmbedding},
		{"same size and mtime", padded, t0, KindChat}, // nothing in the stamp changed: the cached kind stays
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeModel(t, root, "m.gguf", chatHeader, t0)
			if got, _ := discoverCounted(t, root); kindIn(got, "m") != KindChat {
				t.Fatalf("kind = %q, want chat", kindIn(got, "m"))
			}
			writeModel(t, root, "m.gguf", tt.data, tt.mtime)
			if got, _ := discoverCounted(t, root); kindIn(got, "m") != tt.want {
				t.Errorf("kind = %q, want %q", kindIn(got, "m"), tt.want)
			}
		})
	}
}

func TestDiscoverCachesEachRootApart(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	t0 := time.Now().Add(-time.Hour)
	writeModel(t, a, "a.gguf", chatHeader, t0)
	writeModel(t, b, "b.gguf", chatHeader, t0)
	var total int64
	for _, root := range []string{a, b, a} {
		_, n := discoverCounted(t, root)
		total += n
	}
	if total != 2 {
		t.Errorf("built %d lists, want 2", total)
	}
}

func TestDiscoverReturnsACopy(t *testing.T) {
	root := t.TempDir()
	tpl := strKV("tokenizer.chat_template", "{{ reasoning_effort }}")
	writeModel(t, root, "m.gguf", buildHeader(3, strKV("general.architecture", "llama"), tpl), time.Now().Add(-time.Hour))

	first, _ := discoverCounted(t, root)
	want, _ := discoverCounted(t, root)
	if len(first) != 1 || len(first[0].Thinking.Efforts) == 0 {
		t.Fatalf("list = %+v, want one model with efforts", first)
	}
	first[0].Vision = true
	first[0].Parts[0] = "changed"
	first[0].Thinking.Efforts[0] = "changed"

	got, _ := discoverCounted(t, root)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("after changing a returned model the list is %+v, want %+v", got, want)
	}
}

func TestDiscoverListsAFolderMadeLater(t *testing.T) {
	root := filepath.Join(t.TempDir(), "models")
	if got, err := Discover(root); err != nil || got != nil {
		t.Fatalf("missing root: got %v, %v; want nil, nil", got, err)
	}
	writeModel(t, root, "m.gguf", chatHeader, time.Now().Add(-time.Hour))
	got, _ := discoverCounted(t, root)
	if ids := idsOf(got); !reflect.DeepEqual(ids, []string{"m"}) {
		t.Errorf("ids = %v, want [m]", ids)
	}
}

// inspectEntries is how many inspect cache entries are for path.
func inspectEntries(path string) int {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	n := 0
	for k := range cache {
		if k.path == path {
			n++
		}
	}
	return n
}

func TestDiscoverPrunesTheInspectCache(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	t0 := time.Now().Add(-time.Hour)
	gone, kept, outside := filepath.Join(root, "gone.gguf"), filepath.Join(root, "kept.gguf"), filepath.Join(other, "o.gguf")
	writeModel(t, root, "gone.gguf", chatHeader, t0)
	writeModel(t, root, "kept.gguf", chatHeader, t0)
	writeModel(t, other, "o.gguf", chatHeader, t0)
	discoverCounted(t, root)
	discoverCounted(t, other)

	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	writeModel(t, root, "kept.gguf", bertHeader, t0) // another size
	discoverCounted(t, root)

	if n := inspectEntries(gone); n != 0 {
		t.Errorf("deleted file has %d cache entries, want 0", n)
	}
	if n := inspectEntries(kept); n != 1 {
		t.Errorf("rewritten file has %d cache entries, want 1", n)
	}
	if n := inspectEntries(outside); n != 1 {
		t.Errorf("file in another root has %d cache entries, want 1", n)
	}
}
