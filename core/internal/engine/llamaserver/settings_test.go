package llamaserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func strPtr(s string) *string { return &s }

func TestDefaultSettings(t *testing.T) {
	d := DefaultSettings()
	if err := d.Validate(); err != nil {
		t.Fatalf("defaults do not validate: %v", err)
	}
	if d.Path != nil || d.Build != "auto" {
		t.Fatalf("defaults = %+v", d)
	}
}

func TestSettingsValidateNamesTheField(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "x")
	cases := []struct {
		name   string
		change func(*LlamaServerSettings)
		field  string
	}{
		{"empty path", func(s *LlamaServerSettings) { s.Path = strPtr("") }, "path must be an absolute path"},
		{"relative path", func(s *LlamaServerSettings) { s.Path = strPtr(`bin\llama-server.exe`) }, "path must be an absolute path"},
		{"NUL in path", func(s *LlamaServerSettings) { s.Path = strPtr(abs + "\x00") }, "path must be an absolute path"},
		{"unknown build", func(s *LlamaServerSettings) { s.Build = "vulkan" }, `build must be "auto", "bundled" or "cuda"`},
		{"empty build", func(s *LlamaServerSettings) { s.Build = "" }, `build must be "auto", "bundled" or "cuda"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := DefaultSettings()
			tc.change(&s)
			if err := s.Validate(); err == nil || !strings.HasPrefix(err.Error(), tc.field) {
				t.Fatalf("err = %v, want %q", err, tc.field)
			}
		})
	}
	for _, build := range []string{"auto", "bundled", "cuda"} {
		ok := LlamaServerSettings{Path: strPtr(abs), Build: build}
		if err := ok.Validate(); err != nil {
			t.Fatalf("%s is valid but was rejected: %v", build, err)
		}
	}
}

func writeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSettingsResolve(t *testing.T) {
	llamaDir, enginesDir := t.TempDir(), t.TempDir()
	bundled := filepath.Join(llamaDir, "llama-server.exe")
	cudaExe := filepath.Join(enginesDir, "b1-cuda", "llama-server.exe")
	set := filepath.Join(t.TempDir(), "my-server.exe")
	env := Env{LlamaDir: llamaDir, EnginesDir: enginesDir, Tag: "b1"}
	cuda := LlamaServerSettings{Build: "cuda"}
	auto := LlamaServerSettings{Build: "auto"}
	bundledBuild := LlamaServerSettings{Build: "bundled"}
	withNVIDIA := func(yes bool) Env {
		e := env
		e.NVIDIA = func() bool { return yes }
		return e
	}

	if got := cuda.Resolve(env); got != bundled {
		t.Errorf("cuda without the file = %q, want the bundled %q", got, bundled)
	}
	if got := auto.Resolve(withNVIDIA(true)); got != bundled {
		t.Errorf("auto on NVIDIA without the file = %q, want the bundled %q", got, bundled)
	}
	writeFile(t, cudaExe)
	cases := []struct {
		name string
		s    LlamaServerSettings
		env  Env
		want string
	}{
		{"set path wins over cuda", LlamaServerSettings{Path: &set, Build: "cuda"}, env, set},
		{"cuda present", cuda, env, cudaExe},
		{"cuda for another tag", cuda, Env{LlamaDir: llamaDir, EnginesDir: enginesDir, Tag: "b2"}, bundled},
		{"cuda without a tag", cuda, Env{LlamaDir: llamaDir, EnginesDir: enginesDir}, bundled},
		{"auto on NVIDIA with the file", auto, withNVIDIA(true), cudaExe},
		{"auto not on NVIDIA", auto, withNVIDIA(false), bundled},
		{"auto without an NVIDIA answer", auto, env, bundled},
		{"bundled on NVIDIA with the file", bundledBuild, withNVIDIA(true), bundled},
		{"own path wins over auto", LlamaServerSettings{Path: &set, Build: "auto"}, withNVIDIA(true), set},
		{"default", DefaultSettings(), env, bundled},
		{"nothing known", DefaultSettings(), Env{}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.s.Resolve(tc.env); got != tc.want {
				t.Fatalf("Resolve = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSettingsResolveOlderBuild(t *testing.T) {
	llamaDir, enginesDir := t.TempDir(), t.TempDir()
	bundled := filepath.Join(llamaDir, "llama-server.exe")
	olderDir := filepath.Join(enginesDir, "b1-cuda")
	olderExe := filepath.Join(olderDir, "llama-server.exe")
	writeFile(t, olderExe)
	set := filepath.Join(t.TempDir(), "my-server.exe")
	// The pin is b2, which is not on disk; Older offers b1.
	env := func(nvidia bool) Env {
		return Env{
			LlamaDir: llamaDir, EnginesDir: enginesDir, Tag: "b2",
			NVIDIA: func() bool { return nvidia },
			Older:  func() string { return olderDir },
		}
	}
	older := Build{Path: olderExe, Kind: "cuda", Tag: "b1", Older: true, Retry: bundled}
	cases := []struct {
		name string
		s    LlamaServerSettings
		env  Env
		want Build
	}{
		{"auto on NVIDIA, pinned missing", LlamaServerSettings{Build: "auto"}, env(true), older},
		{"cuda, pinned missing", LlamaServerSettings{Build: "cuda"}, env(false), older},
		{"bundled with an older one", LlamaServerSettings{Build: "bundled"}, env(true), Build{Path: bundled, Kind: "bundled"}},
		{"auto not on NVIDIA with an older one", LlamaServerSettings{Build: "auto"}, env(false), Build{Path: bundled, Kind: "bundled"}},
		{"own path with an older one", LlamaServerSettings{Path: &set, Build: "cuda"}, env(true), Build{Path: set, Kind: "custom"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.s.ResolveBuild(tc.env); got != tc.want {
				t.Fatalf("ResolveBuild = %+v, want %+v", got, tc.want)
			}
		})
	}

	t.Run("pinned present wins and Older is not called", func(t *testing.T) {
		pinned := filepath.Join(enginesDir, "b3-cuda", "llama-server.exe")
		writeFile(t, pinned)
		calls := 0
		e := Env{LlamaDir: llamaDir, EnginesDir: enginesDir, Tag: "b3", Older: func() string { calls++; return olderDir }}
		got := LlamaServerSettings{Build: "cuda"}.ResolveBuild(e)
		if want := (Build{Path: pinned, Kind: "cuda", Tag: "b3", Retry: bundled}); got != want {
			t.Fatalf("ResolveBuild = %+v, want %+v", got, want)
		}
		if calls != 0 {
			t.Fatalf("Older called %d times, want 0", calls)
		}
	})

	t.Run("no bundled build known leaves nothing to retry", func(t *testing.T) {
		e := env(true)
		e.LlamaDir = ""
		got := LlamaServerSettings{Build: "cuda"}.ResolveBuild(e)
		if want := (Build{Path: olderExe, Kind: "cuda", Tag: "b1", Older: true}); got != want {
			t.Fatalf("ResolveBuild = %+v, want %+v", got, want)
		}
	})
}

func TestSettingsResolveSkipsTheFailedBuild(t *testing.T) {
	llamaDir, enginesDir := t.TempDir(), t.TempDir()
	olderDir := filepath.Join(enginesDir, "b1-cuda")
	olderExe := filepath.Join(olderDir, "llama-server.exe")
	pinnedExe := filepath.Join(enginesDir, "b2-cuda", "llama-server.exe")
	writeFile(t, olderExe)
	writeFile(t, pinnedExe)
	bundled := Build{Path: filepath.Join(llamaDir, "llama-server.exe"), Kind: "bundled"}
	pinned := Build{Path: pinnedExe, Kind: "cuda", Tag: "b2", Retry: bundled.Path}
	cuda := LlamaServerSettings{Build: "cuda"}
	none := func() string { return "" }
	older := func() string { return olderDir }
	cases := []struct {
		name   string
		s      LlamaServerSettings
		tag    string // b2 is on disk, b3 is not
		older  func() string
		failed string
		want   Build
	}{
		{"pinned failed", cuda, "b2", none, pinnedExe, bundled},
		{"pinned failed with an older one offered", cuda, "b2", older, pinnedExe, bundled},
		{"older failed, pinned missing", cuda, "b3", older, olderExe, bundled},
		{"older failed, pinned on disk", cuda, "b2", older, olderExe, pinned},
		{"a failed path that matches nothing", cuda, "b2", older, filepath.Join(enginesDir, "b0-cuda", "llama-server.exe"), pinned},
		{"an own path equal to the failed one", LlamaServerSettings{Path: &pinnedExe, Build: "cuda"}, "b2", older, pinnedExe,
			Build{Path: pinnedExe, Kind: "custom"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := Env{LlamaDir: llamaDir, EnginesDir: enginesDir, Tag: tc.tag, Older: tc.older,
				Failed: func() string { return tc.failed }}
			if got := tc.s.ResolveBuild(env); got != tc.want {
				t.Fatalf("ResolveBuild = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestNewestOlder(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"b9-cuda", "b10-cuda", "b12-cuda", "b13-cuda.download", "x-cuda"} {
		writeFile(t, filepath.Join(dir, name, "llama-server.exe"))
	}
	if err := os.MkdirAll(filepath.Join(dir, "b11-cuda"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, want := NewestOlder(dir, "b12"), filepath.Join(dir, "b10-cuda"); got != want {
		t.Fatalf("NewestOlder = %q, want %q", got, want)
	}
	if got, want := NewestOlder(dir, "b10"), filepath.Join(dir, "b12-cuda"); got != want {
		t.Fatalf("NewestOlder with pin b10 = %q, want %q (numeric order)", got, want)
	}
	for name, d := range map[string]string{"empty": t.TempDir(), "missing": filepath.Join(dir, "nope"), "unset": ""} {
		if got := NewestOlder(d, "b12"); got != "" {
			t.Fatalf("%s folder: NewestOlder = %q, want \"\"", name, got)
		}
	}
}

func TestNeedsUpdate(t *testing.T) {
	enginesDir := t.TempDir()
	olderDir := filepath.Join(enginesDir, "b1-cuda")
	writeFile(t, filepath.Join(olderDir, "llama-server.exe"))
	writeFile(t, filepath.Join(enginesDir, "b3-cuda", "llama-server.exe"))
	own := filepath.Join(t.TempDir(), "my-server.exe")
	env := func(tag string, nvidia bool, older string) Env {
		return Env{
			EnginesDir: enginesDir, Tag: tag,
			NVIDIA: func() bool { return nvidia },
			Older:  func() string { return older },
		}
	}
	cases := []struct {
		name string
		s    LlamaServerSettings
		env  Env
		want bool
	}{
		{"auto on NVIDIA", LlamaServerSettings{Build: "auto"}, env("b2", true, olderDir), true},
		{"cuda", LlamaServerSettings{Build: "cuda"}, env("b2", false, olderDir), true},
		{"bundled", LlamaServerSettings{Build: "bundled"}, env("b2", true, olderDir), false},
		{"custom path", LlamaServerSettings{Path: &own, Build: "cuda"}, env("b2", true, olderDir), false},
		{"auto not on NVIDIA", LlamaServerSettings{Build: "auto"}, env("b2", false, olderDir), false},
		{"pinned present", LlamaServerSettings{Build: "cuda"}, env("b3", true, olderDir), false},
		{"no older build", LlamaServerSettings{Build: "cuda"}, env("b2", true, ""), false},
		{"empty tag", LlamaServerSettings{Build: "cuda"}, env("", true, olderDir), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.s.NeedsUpdate(tc.env); got != tc.want {
				t.Fatalf("NeedsUpdate = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSettingsResolveProbesHardwareOnlyForAuto(t *testing.T) {
	enginesDir := t.TempDir()
	writeFile(t, filepath.Join(enginesDir, "b1-cuda", "llama-server.exe"))
	own := filepath.Join(t.TempDir(), "my-server.exe")
	for _, tc := range []struct {
		name string
		s    LlamaServerSettings
		want int
	}{
		{"bundled", LlamaServerSettings{Build: "bundled"}, 0},
		{"cuda", LlamaServerSettings{Build: "cuda"}, 0},
		{"own path", LlamaServerSettings{Path: &own, Build: "auto"}, 0},
		{"auto", LlamaServerSettings{Build: "auto"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			env := Env{EnginesDir: enginesDir, Tag: "b1", NVIDIA: func() bool { calls++; return true }}
			tc.s.Resolve(env)
			if calls != tc.want {
				t.Fatalf("NVIDIA called %d times, want %d", calls, tc.want)
			}
		})
	}
}

func TestSettingsEffectiveReportsTheResolvedPath(t *testing.T) {
	llamaDir := t.TempDir()
	got := Effective(Env{LlamaDir: llamaDir})(DefaultSettings())
	if want := filepath.Join(llamaDir, "llama-server.exe"); got.Path != want {
		t.Fatalf("effective path = %q, want %q", got.Path, want)
	}
}
