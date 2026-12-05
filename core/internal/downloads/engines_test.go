package downloads

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// writeFile creates path and its parents with content.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEnginesBundledTag(t *testing.T) {
	tests := []struct {
		name string
		tag  *string // nil = no .tag file
		want *string
	}{
		{"trailing newline", ptr("b12078\r\n"), ptr("b12078")},
		{"no file", nil, nil},
		{"empty file", ptr(""), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.tag != nil {
				writeFile(t, filepath.Join(dir, ".tag"), *tt.tag)
			}
			got := Engines(EnginesState{LlamaDir: dir}).Bundled.Tag
			if (got == nil) != (tt.want == nil) || (got != nil && *got != *tt.want) {
				t.Errorf("tag = %v, want %v", deref(got), deref(tt.want))
			}
		})
	}
}

func TestEnginesCuda(t *testing.T) {
	tests := []struct {
		name    string
		files   []string // relative to the engines folder
		missing bool     // the engines folder does not exist
		pinned  string
		want    string
	}{
		{"pinned build installed", []string{"b2-cuda/llama-server.exe"}, false, "b2", cudaReady},
		{"pinned folder without the exe", []string{"b2-cuda/ggml.dll"}, false, "b2", cudaNone},
		{"only an older build", []string{"b1-cuda/llama-server.exe"}, false, "b2", cudaStale},
		{"no engines folder", nil, true, "b2", cudaNone},
		{"no pinned tag and no folders", nil, false, "", cudaNone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			engines := filepath.Join(dir, "engines")
			if !tt.missing {
				if err := os.Mkdir(engines, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for _, f := range tt.files {
				writeFile(t, filepath.Join(engines, f), "x")
			}
			if got := Engines(EnginesState{LlamaDir: dir, EnginesDir: engines, PinnedTag: tt.pinned}).Cuda; got != tt.want {
				t.Errorf("cuda = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEnginesUpdating(t *testing.T) {
	engines := t.TempDir()
	writeFile(t, filepath.Join(engines, "b1-cuda", "llama-server.exe"), "x")
	tests := []struct {
		name  string
		state State
		older bool
		want  string
	}{
		{"older in use, downloading", Downloading, true, cudaUpdating},
		{"older in use, queued", Queued, true, cudaUpdating},
		{"older in use, paused", Paused, true, cudaUpdating},
		{"older in use, failed", Failed, true, cudaStale},
		{"bundled chosen, downloading", Downloading, false, cudaStale},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Engines(EnginesState{EnginesDir: engines, PinnedTag: "b2", Older: tt.older, Kind: "cuda", Tag: "b1",
				Downloads: []DownloadItem{{ID: EngineID, State: tt.state}}}).Cuda
			if got != tt.want {
				t.Errorf("cuda = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEnginesInUse(t *testing.T) {
	llamaDir := t.TempDir()
	writeFile(t, filepath.Join(llamaDir, ".tag"), "b12078\n")
	tests := []struct {
		name    string
		kind    string
		tag     string
		wantUse string
		wantTag *string
	}{
		{"cuda", "cuda", "b1", "cuda", ptr("b1")},
		{"bundled", "bundled", "", "bundled", ptr("b12078")},
		{"unknown counts as bundled", "", "", "bundled", ptr("b12078")},
		{"custom", "custom", "", "custom", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Engines(EnginesState{LlamaDir: llamaDir, Kind: tt.kind, Tag: tt.tag})
			if got.InUse != tt.wantUse || deref(got.InUseTag) != deref(tt.wantTag) {
				t.Errorf("inUse = %q / %s, want %q / %s", got.InUse, deref(got.InUseTag), tt.wantUse, deref(tt.wantTag))
			}
		})
	}

	if got := Engines(EnginesState{LlamaDir: llamaDir}).Fallback; got != nil {
		t.Errorf("fallback = %q with none set, want null", *got)
	}
	const reason = "The older build didn't start."
	if got := Engines(EnginesState{LlamaDir: llamaDir, Fallback: reason}).Fallback; deref(got) != reason {
		t.Errorf("fallback = %s, want %q", deref(got), reason)
	}
	if got := Engines(EnginesState{CudaBytes: 730 << 20}).CudaBytes; got != 730<<20 {
		t.Errorf("cudaBytes = %d, want it echoed", got)
	}
}

func TestRemoveOlderEngines(t *testing.T) {
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }

	t.Run("removes only the older CUDA folders", func(t *testing.T) {
		dir := t.TempDir()
		for _, f := range []string{"b1-cuda/llama-server.exe", "b2-cuda.old/llama-server.exe", "b3-cuda/llama-server.exe",
			"b4-cuda.download/part", "b3-cuda.tmp/part", "notes.txt"} {
			writeFile(t, filepath.Join(dir, f), "x")
		}
		if err := RemoveOlderEngines(dir, "b3"); err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]bool{"b1-cuda": false, "b2-cuda.old": false, "b3-cuda": true,
			"b4-cuda.download": true, "b3-cuda.tmp": true, "notes.txt": true} {
			if got := exists(filepath.Join(dir, name)); got != want {
				t.Errorf("%s exists = %v, want %v", name, got, want)
			}
		}
	})

	t.Run("no tag or folder", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "b1-cuda", "llama-server.exe"), "x")
		if err := RemoveOlderEngines(dir, ""); err != nil || !exists(filepath.Join(dir, "b1-cuda")) {
			t.Fatalf("empty tag: err = %v, b1-cuda exists = %v; want nil and kept", err, exists(filepath.Join(dir, "b1-cuda")))
		}
		if err := RemoveOlderEngines("", "b3"); err != nil {
			t.Fatalf("empty folder: err = %v, want nil", err)
		}
	})

	t.Run("a locked file stays", func(t *testing.T) {
		if runtime.GOOS != "windows" {
			t.Skip("only Windows locks an open file against deletion")
		}
		dir := t.TempDir()
		held := filepath.Join(dir, "b1-cuda", "llama-server.exe")
		writeFile(t, held, "x")
		f, err := os.Open(held)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := RemoveOlderEngines(dir, "b3"); err == nil {
			t.Fatal("err = nil with a held file, want the folder reported")
		}
		if !exists(held) {
			t.Fatal("the held file was removed")
		}
	})
}

func TestPinnedTag(t *testing.T) {
	dir := t.TempDir()
	valid := filepath.Join(dir, "llama.json")
	writeFile(t, valid, `{"tag":"b12078","cuda":{}}`)
	noTag := filepath.Join(dir, "notag.json")
	writeFile(t, noTag, `{"cuda":{}}`)
	tests := []struct {
		name, path, want string
	}{
		{"valid file", valid, "b12078"},
		{"missing file", filepath.Join(dir, "missing.json"), ""},
		{"no tag", noTag, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := PinnedTag(tt.path); got != tt.want {
				t.Errorf("PinnedTag = %q, want %q", got, tt.want)
			}
		})
	}
}

func ptr(s string) *string { return &s }

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}
