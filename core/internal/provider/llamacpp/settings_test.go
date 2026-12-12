package llamacpp

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func settingsPtr[T any](v T) *T { return &v }

func TestDefaultSettings(t *testing.T) {
	d := DefaultSettings()
	if err := d.Validate(); err != nil {
		t.Fatalf("defaults do not validate: %v", err)
	}
	if d.ModelsDir != nil || d.EmbeddingModel != nil {
		t.Errorf("modelsDir and embedding = %v %v, want nil", d.ModelsDir, d.EmbeddingModel)
	}
	if d.IdleUnloadMinutes == nil || *d.IdleUnloadMinutes != 15 {
		t.Errorf("idleUnloadMinutes = %v, want 15", d.IdleUnloadMinutes)
	}
	if d.Options == nil || len(d.Options) != 0 {
		t.Errorf("options = %v, want {}", d.Options)
	}
}

func TestSettingsValidateNamesTheField(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "x")
	cases := []struct {
		name   string
		change func(*LlamaCppSettings)
		field  string
	}{
		{"empty modelsDir", func(s *LlamaCppSettings) { s.ModelsDir = settingsPtr("") }, "modelsDir must be an absolute path"},
		{"relative modelsDir", func(s *LlamaCppSettings) { s.ModelsDir = settingsPtr("Models") }, "modelsDir must be an absolute path"},
		{"NUL in modelsDir", func(s *LlamaCppSettings) { s.ModelsDir = settingsPtr(abs + "\x00") }, "modelsDir must be an absolute path"},
		{"empty embeddingModel", func(s *LlamaCppSettings) { s.EmbeddingModel = settingsPtr("") }, "embeddingModel must not be empty"},
		{"idle 0", func(s *LlamaCppSettings) { s.IdleUnloadMinutes = settingsPtr(0) }, "idleUnloadMinutes must be between 1 and 1440"},
		{"idle 1441", func(s *LlamaCppSettings) { s.IdleUnloadMinutes = settingsPtr(1441) }, "idleUnloadMinutes must be between 1 and 1440"},
		{"thinking budget -1", func(s *LlamaCppSettings) { s.Options = map[string]ModelOptions{"m": {ThinkingBudget: settingsPtr(-1)}} }, `options for "m": thinkingBudget must be between 0 and 32768`},
		{"thinking budget 32769", func(s *LlamaCppSettings) {
			s.Options = map[string]ModelOptions{"m": {ThinkingBudget: settingsPtr(32769)}}
		}, `options for "m": thinkingBudget must be between 0 and 32768`},
		{"headroom -1", func(s *LlamaCppSettings) { s.VRAMHeadroomMiB = settingsPtr(-1) }, "vramHeadroomMiB must be between 0 and 8192"},
		{"headroom 8193", func(s *LlamaCppSettings) { s.VRAMHeadroomMiB = settingsPtr(8193) }, "vramHeadroomMiB must be between 0 and 8192"},
		{"nil options", func(s *LlamaCppSettings) { s.Options = nil }, "options must be an object"},
		{"empty model id", func(s *LlamaCppSettings) { s.Options = map[string]ModelOptions{"": {}} }, "options has an empty model id"},
		{"NUL in args", func(s *LlamaCppSettings) { s.Options = map[string]ModelOptions{"m": {Args: "a\x00b"}} }, `options for "m": args must not contain a NUL character`},
		{"reserved flag", func(s *LlamaCppSettings) { s.Options = map[string]ModelOptions{"m": {Args: "--port 1"}} }, `options for "m": --port`},
		{"open quote", func(s *LlamaCppSettings) { s.Options = map[string]ModelOptions{"m": {Args: `"--jinja`}} }, `options for "m": A quote`},
		{"reserved size flag", func(s *LlamaCppSettings) { s.Options = map[string]ModelOptions{"m": {Args: "-c 4096"}} }, `options for "m": -c is set by OpenVatra`},
		{"first field wins", func(s *LlamaCppSettings) {
			s.ModelsDir, s.IdleUnloadMinutes = settingsPtr("Models"), settingsPtr(0)
		}, "modelsDir"},
		{"empty id before bad args", func(s *LlamaCppSettings) {
			s.Options = map[string]ModelOptions{"a": {Args: "--port 1"}, "": {}}
		}, "options has an empty model id"},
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

	ok := DefaultSettings()
	ok.ModelsDir, ok.EmbeddingModel, ok.IdleUnloadMinutes = settingsPtr(abs), settingsPtr("nomic"), nil
	ok.Options["m"] = ModelOptions{Args: `--temp 0.7 --no-mmproj --alias "my model"`}
	for _, n := range []int{0, 8192} {
		ok.VRAMHeadroomMiB = settingsPtr(n)
		if err := ok.Validate(); err != nil {
			t.Fatalf("vramHeadroomMiB %d rejected: %v", n, err)
		}
	}
	ok.VRAMHeadroomMiB = nil
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid value rejected: %v", err)
	}
}

func TestSettingsValidateReportsTheSameOptionEveryTime(t *testing.T) {
	s := DefaultSettings()
	for _, id := range []string{"d", "b", "a", "c"} {
		s.Options[id] = ModelOptions{Args: "--port 1"}
	}
	for range 20 {
		if err := s.Validate(); err == nil || !strings.HasPrefix(err.Error(), `options for "a"`) {
			t.Fatalf("err = %v, want the first id in order", err)
		}
	}
}

func TestSettingsResolveModelsDir(t *testing.T) {
	home := t.TempDir()
	if got, want := DefaultSettings().Resolve(home).ModelsDir, filepath.Join(home, "OpenVatra", "Models"); got != want {
		t.Errorf("default ModelsDir = %q, want %q", got, want)
	}
	if got := DefaultSettings().Resolve("").ModelsDir; got != "" {
		t.Errorf("without a home ModelsDir = %q, want empty", got)
	}
	set := DefaultSettings()
	set.ModelsDir = settingsPtr(filepath.Join(home, "elsewhere"))
	if got := set.Resolve(home).ModelsDir; got != *set.ModelsDir {
		t.Errorf("set ModelsDir = %q, want %q", got, *set.ModelsDir)
	}
	if got := Effective(home)(set).ModelsDir; got != *set.ModelsDir {
		t.Errorf("effective ModelsDir = %q, want %q", got, *set.ModelsDir)
	}
}

func TestSettingsIdleTimeout(t *testing.T) {
	s := DefaultSettings()
	s.IdleUnloadMinutes = nil
	if got := s.Resolve("").IdleTimeout(); got != 0 {
		t.Errorf("nil minutes: IdleTimeout = %v, want never", got)
	}
	s.IdleUnloadMinutes = settingsPtr(30)
	if got := s.Resolve("").IdleTimeout(); got != 30*time.Minute {
		t.Errorf("IdleTimeout = %v, want 30m", got)
	}
}

func TestSettingsArgsIsACopy(t *testing.T) {
	s := DefaultSettings()
	s.Options["m"] = ModelOptions{Args: "--temp 0.7"}
	r := s.Resolve("")
	got := r.Args("m")
	_ = append(got[:1], "x")
	if again := r.Args("m"); len(again) != 2 || again[1] != "0.7" {
		t.Fatalf("Args after a write into the copy = %v", again)
	}
	if r.Args("other") != nil {
		t.Fatal("a model without options has arguments")
	}
}

func TestSettingsUseMMProj(t *testing.T) {
	s := DefaultSettings()
	s.Options["off"] = ModelOptions{Args: "--jinja --no-mmproj"}
	s.Options["on"] = ModelOptions{Args: "--jinja"}
	r := s.Resolve("")
	for id, want := range map[string]bool{"off": false, "on": true, "unknown": true} {
		if got := r.UseMMProj(id); got != want {
			t.Errorf("UseMMProj(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestSettingsOptionWithoutArgs(t *testing.T) {
	s := DefaultSettings()
	s.Options["m"] = ModelOptions{}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"options":{"m":{}}`) {
		t.Errorf("written as %s, want the option as {}", data)
	}
	var stored LlamaCppSettings
	if err := json.Unmarshal([]byte(`{"options":{"m":{"args":""}}}`), &stored); err != nil {
		t.Fatal(err)
	}
	if args := stored.Resolve("").Args("m"); args != nil {
		t.Errorf(`{"args": ""} reads as arguments %v`, args)
	}
}

func TestSettingsValidateContextAndPlacement(t *testing.T) {
	cases := []struct {
		name string
		opt  ModelOptions
		want string // "" = valid
	}{
		{"context 2047", ModelOptions{Context: settingsPtr(2047)}, `options for "m": context must be between 2048 and 1048576`},
		{"context 1048577", ModelOptions{Context: settingsPtr(1048577)}, `options for "m": context must be between 2048 and 1048576`},
		{"context 2048", ModelOptions{Context: settingsPtr(2048)}, ""},
		{"context 1048576", ModelOptions{Context: settingsPtr(1048576)}, ""},
		{"placement middle", ModelOptions{Placement: "middle"}, `options for "m": placement must be auto, gpu, experts, layers or cpu`},
		{"placement auto", ModelOptions{Placement: "auto"}, ""},
		{"placement gpu", ModelOptions{Placement: "gpu"}, ""},
		{"placement experts", ModelOptions{Placement: "experts"}, ""},
		{"placement layers", ModelOptions{Placement: "layers"}, ""},
		{"placement cpu", ModelOptions{Placement: "cpu"}, ""},
		{"speculative fast", ModelOptions{Speculative: "fast"}, `options for "m": speculative must be auto or off`},
		{"speculative auto", ModelOptions{Speculative: "auto"}, ""},
		{"speculative off", ModelOptions{Speculative: "off"}, ""},
		{"speculative empty", ModelOptions{Speculative: ""}, ""},
		{"kvCache q5", ModelOptions{KVCache: "q5"}, `options for "m": kvCache must be auto, f16, q8_0 or q4_0`},
		{"kvCache auto", ModelOptions{KVCache: "auto"}, ""},
		{"kvCache f16", ModelOptions{KVCache: "f16"}, ""},
		{"kvCache q8_0", ModelOptions{KVCache: "q8_0"}, ""},
		{"kvCache q4_0", ModelOptions{KVCache: "q4_0"}, ""},
		{"kvCache empty", ModelOptions{KVCache: ""}, ""},
		{"thinkingBudget -1", ModelOptions{ThinkingBudget: settingsPtr(-1)}, `options for "m": thinkingBudget must be between 0 and 32768`},
		{"thinkingBudget 32769", ModelOptions{ThinkingBudget: settingsPtr(32769)}, `options for "m": thinkingBudget must be between 0 and 32768`},
		{"thinkingBudget 0", ModelOptions{ThinkingBudget: settingsPtr(0)}, ""},
		{"thinkingBudget 32768", ModelOptions{ThinkingBudget: settingsPtr(32768)}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := DefaultSettings()
			s.Options["m"] = tc.opt
			err := s.Validate()
			if tc.want == "" && err != nil {
				t.Fatalf("valid value rejected: %v", err)
			}
			if tc.want != "" && (err == nil || err.Error() != tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestSettingsSize(t *testing.T) {
	s := DefaultSettings()
	s.Options["plain"] = ModelOptions{Args: "--jinja"}
	s.Options["set"] = ModelOptions{Context: settingsPtr(4096), Placement: "cpu"}
	r := s.Resolve("")
	for id, want := range map[string]struct {
		context   int
		placement string
	}{"plain": {0, "auto"}, "unknown": {0, "auto"}, "set": {4096, "cpu"}} {
		if c, p := r.Size(id); c != want.context || p != want.placement {
			t.Errorf("Size(%q) = %d %q, want %d %q", id, c, p, want.context, want.placement)
		}
	}
}

func TestSettingsSpeculative(t *testing.T) {
	s := DefaultSettings()
	s.Options["off"] = ModelOptions{Speculative: "off"}
	s.Options["auto"] = ModelOptions{Speculative: "auto"}
	s.Options["args"] = ModelOptions{Args: "--jinja"}
	r := s.Resolve("")
	for id, want := range map[string]string{"unknown": "auto", "off": "off", "auto": "auto", "args": "auto"} {
		if got := r.Speculative(id); got != want {
			t.Errorf("Speculative(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestSettingsKey(t *testing.T) {
	base := func() LlamaCppSettings {
		s := DefaultSettings()
		s.ModelsDir = settingsPtr(`D:\models`)
		s.Options["other"] = ModelOptions{Args: "--jinja"}
		return s
	}
	keys := func(s LlamaCppSettings) (chat, embed string) {
		r := s.Resolve("")
		return r.Key("m", false), r.Key("m", true)
	}
	chat0, embed0 := keys(base())
	cases := map[string]struct {
		change              func(*LlamaCppSettings)
		chatDiff, embedDiff bool
	}{
		"the same settings":       {func(*LlamaCppSettings) {}, false, false},
		"args":                    {func(s *LlamaCppSettings) { s.Options["m"] = ModelOptions{Args: "--jinja"} }, true, true},
		"context":                 {func(s *LlamaCppSettings) { s.Options["m"] = ModelOptions{Context: settingsPtr(4096)} }, true, false},
		"placement":               {func(s *LlamaCppSettings) { s.Options["m"] = ModelOptions{Placement: "cpu"} }, true, false},
		"speculative":             {func(s *LlamaCppSettings) { s.Options["m"] = ModelOptions{Speculative: "off"} }, true, false},
		"kv cache":                {func(s *LlamaCppSettings) { s.Options["m"] = ModelOptions{KVCache: "f16"} }, true, false},
		"kv cache auto":           {func(s *LlamaCppSettings) { s.Options["m"] = ModelOptions{KVCache: "auto"} }, false, false},
		"headroom":                {func(s *LlamaCppSettings) { s.VRAMHeadroomMiB = settingsPtr(1024) }, true, false},
		"headroom at its default": {func(s *LlamaCppSettings) { s.VRAMHeadroomMiB = settingsPtr(384) }, false, false},
		"models folder":           {func(s *LlamaCppSettings) { s.ModelsDir = settingsPtr(`E:\models`) }, true, true},
		"another model's options": {func(s *LlamaCppSettings) {
			s.Options["other"] = ModelOptions{Args: "--x 1", Context: settingsPtr(8192), Placement: "cpu", Speculative: "off"}
		}, false, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := base()
			tc.change(&s)
			chat, embed := keys(s)
			if (chat != chat0) != tc.chatDiff {
				t.Errorf("chat key changed = %v, want %v", chat != chat0, tc.chatDiff)
			}
			if (embed != embed0) != tc.embedDiff {
				t.Errorf("embedding key changed = %v, want %v", embed != embed0, tc.embedDiff)
			}
		})
	}
}

func TestSettingsKeyFollowsTheSplitArgs(t *testing.T) {
	keyFor := func(args string) string {
		s := DefaultSettings()
		s.Options["m"] = ModelOptions{Args: args}
		return s.Resolve("").Key("m", false)
	}
	for _, tc := range []struct {
		a, b string
		same bool
	}{
		{`--x "a b"`, `--x a b`, false}, // one arg "a b" vs two args
		{`--x a b`, `--x  a  b`, true},  // the same split
	} {
		if got := keyFor(tc.a) == keyFor(tc.b); got != tc.same {
			t.Errorf("keys of %q and %q equal = %v, want %v", tc.a, tc.b, got, tc.same)
		}
	}
}

func TestSettingsNullContextIsAuto(t *testing.T) {
	var s LlamaCppSettings
	if err := json.Unmarshal([]byte(`{"options":{"m":{"context":null}}}`), &s); err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(); err != nil {
		t.Fatalf("null context rejected: %v", err)
	}
	if c, p := s.Resolve("").Size("m"); c != 0 || p != "auto" {
		t.Errorf("Size = %d %q, want 0 auto", c, p)
	}
}

func TestSettingsVRAMHeadroomDefaultsWhenMissing(t *testing.T) {
	for name, tc := range map[string]struct {
		json string
		want int
	}{
		"without the key": {`{"options":{}}`, DefaultVRAMHeadroomMiB},
		"with 0":          {`{"options":{},"vramHeadroomMiB":0}`, 0},
		"with 1024":       {`{"options":{},"vramHeadroomMiB":1024}`, 1024},
	} {
		t.Run(name, func(t *testing.T) {
			var s LlamaCppSettings
			if err := json.Unmarshal([]byte(tc.json), &s); err != nil {
				t.Fatal(err)
			}
			if got := s.Resolve("").VRAMHeadroomMiB; got != tc.want {
				t.Fatalf("VRAMHeadroomMiB = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestSettingsThinkingBudget(t *testing.T) {
	for name, tc := range map[string]struct {
		json string
		want *int
	}{
		"null":    {`{"options":{"m":{"thinkingBudget":null}}}`, nil},
		"missing": {`{"options":{"m":{}}}`, nil},
		"0":       {`{"options":{"m":{"thinkingBudget":0}}}`, settingsPtr(0)},
		"1024":    {`{"options":{"m":{"thinkingBudget":1024}}}`, settingsPtr(1024)},
	} {
		t.Run(name, func(t *testing.T) {
			var s LlamaCppSettings
			if err := json.Unmarshal([]byte(tc.json), &s); err != nil {
				t.Fatal(err)
			}
			if err := s.Validate(); err != nil {
				t.Fatalf("rejected: %v", err)
			}
			got := s.Resolve("").ThinkingBudget("m")
			if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
				t.Fatalf("ThinkingBudget = %v, want %v", got, tc.want)
			}
		})
	}
}
