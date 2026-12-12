package llamaserver

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/engine"
	"github.com/countingticks/openvatra/core/internal/engine/enginetest"
	"github.com/countingticks/openvatra/core/internal/seam"
)

var fakeServer string

// TestMain compiles the fake server once; every test then runs it as if it were llama-server.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fake-server")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fakeServer = filepath.Join(dir, "fake-server")
	if runtime.GOOS == "windows" {
		fakeServer += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", fakeServer, "../../../testdata/fake-server").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "building fake server: %v\n%s", err, out)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func fakeBuild() Build { return Build{Path: fakeServer, Kind: "bundled"} }

// pathBuild is a build func that only knows a path.
func pathBuild(p string) func() Build { return func() Build { return Build{Path: p} } }

func TestEngineContract(t *testing.T) {
	ready := engine.Spec{Model: "fake", Path: "model.gguf", Context: 16384}
	never := ready
	never.Args = []string{"-load-time", "1m"}
	enginetest.Run(t, enginetest.Fixture{
		New:        func(*testing.T) engine.Engine { return New(fakeBuild, nil) },
		Ready:      ready,
		NeverReady: never,
	})
}

func TestOwnSpeculation(t *testing.T) {
	cases := map[string]struct {
		args []string
		want bool
	}{
		"--spec-type value":  {[]string{"--spec-type", "none"}, true},
		"--spec-type=value":  {[]string{"--spec-type=none"}, true},
		"--spec-default":     {[]string{"--spec-default"}, true},
		"no args":            {nil, false},
		"another flag":       {[]string{"--temp", "0.7"}, false},
		"a draft size alone": {[]string{"--spec-draft-n-max", "5"}, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := OwnSpeculation(tc.args); got != tc.want {
				t.Fatalf("OwnSpeculation(%v) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}

func TestCacheRAM(t *testing.T) {
	gib := uint64(1) << 30
	for _, tc := range []struct {
		name string
		ram  uint64
		need int64
		want int
	}{
		{"capped", 64 * gib, int64(gib), 4096},
		{"no need", 16 * gib, 0, 2867},
		{"8 GiB needed", 16 * gib, int64(8 * gib), 819},
		{"under 512 is none", 16 * gib, int64(10 * gib), 0},
		{"negative", 8 * gib, int64(12 * gib), 0},
		{"unknown RAM", 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := CacheRAM(tc.ram, tc.need); got != tc.want {
				t.Fatalf("CacheRAM(%d, %d) = %d, want %d", tc.ram, tc.need, got, tc.want)
			}
		})
	}
}

func TestCommand(t *testing.T) {
	core := []string{"-m", "P", "--host", "127.0.0.1"}
	with := func(args ...string) []string { return append(slices.Clone(core), args...) }
	layers := func(n int) engine.Placement { return engine.Placement{Kind: engine.PlaceLayers, Layers: n} }
	defaults := []string{"-lv", "4", "-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0", "-np", "1", "-ub", "1024", "--cache-ram", "0"}
	// with joins core's flags, the placement and fit flags, the fixed defaults and the rest.
	chat := func(placement []string, rest ...string) []string {
		return with(append(append(slices.Clone(placement), defaults...), rest...)...)
	}
	gpu := []string{"-ngl", "all", "--fit", "off"}
	ngram := []string{"--spec-type", "ngram-mod"}
	mtpFlags := []string{"--spec-type", "draft-mtp,ngram-mod", "--spec-draft-n-max", "3", "-ctkd", "q8_0", "-ctvd", "q8_0"}
	mtp := engine.Shape{MTPLayers: 1}
	cases := map[string]struct {
		spec engine.Spec
		want []string
	}{
		"gpu at 32768": {engine.Spec{Path: "P", Context: 32768}, chat([]string{"-c", "32768", "-ngl", "all", "--fit", "off"})},
		"experts": {engine.Spec{Path: "P", Context: 8192, Placement: engine.Placement{Kind: engine.PlaceExperts}},
			chat([]string{"-c", "8192", "--fit", "on", "-fitt", "384"})},
		"experts with a margin": {engine.Spec{Path: "P", Context: 8192, Placement: engine.Placement{Kind: engine.PlaceExperts}, FitMarginMiB: 1086},
			chat([]string{"-c", "8192", "--fit", "on", "-fitt", "1086"})},
		"layers 20":  {engine.Spec{Path: "P", Placement: layers(20)}, chat([]string{"-ngl", "20", "--fit", "off"})},
		"layers 0":   {engine.Spec{Path: "P", Placement: layers(0)}, chat([]string{"-ngl", "0", "--fit", "off"})},
		"cpu":        {engine.Spec{Path: "P", Placement: engine.Placement{Kind: engine.PlaceCPU}}, chat([]string{"-ngl", "0", "--fit", "off"})},
		"no context": {engine.Spec{Path: "P"}, chat([]string{"-ngl", "all", "--fit", "off"})},
		"projector and user's args last": {engine.Spec{Path: "P", Context: 16384, Projector: "M", Args: []string{"--temp", "0.7"}},
			chat([]string{"-c", "16384", "-ngl", "all", "--fit", "off"}, "--mmproj", "M", "--temp", "0.7")},
		"a user's -ctk comes after the default": {engine.Spec{Path: "P", Args: []string{"-ctk", "f16"}},
			chat([]string{"-ngl", "all", "--fit", "off"}, "-ctk", "f16")},
		"the spec's cache types": {engine.Spec{Path: "P", CacheK: "q4_0", CacheV: "q4_0"},
			with("-ngl", "all", "--fit", "off", "-lv", "4", "-fa", "on", "-ctk", "q4_0", "-ctv", "q4_0", "-np", "1", "-ub", "1024",
				"--cache-ram", "0")},
		"embedding": {engine.Spec{Path: "P", Embedding: true, Context: 8192, Projector: "M", Placement: layers(3), CacheRAMMiB: 2048},
			with("--embeddings")},
		"cache size after -ub": {engine.Spec{Path: "P", CacheRAMMiB: 2048},
			with("-ngl", "all", "--fit", "off", "-lv", "4", "-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0", "-np", "1", "-ub", "1024",
				"--cache-ram", "2048")},
		"a user's -cram comes after core's": {engine.Spec{Path: "P", CacheRAMMiB: 2048, Args: []string{"-cram", "0"}},
			with("-ngl", "all", "--fit", "off", "-lv", "4", "-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0", "-np", "1", "-ub", "1024",
				"--cache-ram", "2048", "-cram", "0")},
		"threads right after the defaults": {engine.Spec{Path: "P", Placement: engine.Placement{Kind: engine.PlaceCPU}, Threads: 6, ThreadsBatch: 14},
			chat([]string{"-ngl", "0", "--fit", "off"}, "-t", "6", "-tb", "14")},
		"a user's -t comes after core's": {engine.Spec{Path: "P", Placement: engine.Placement{Kind: engine.PlaceCPU}, Threads: 6, ThreadsBatch: 14, Args: []string{"-t", "4"}},
			chat([]string{"-ngl", "0", "--fit", "off"}, "-t", "6", "-tb", "14", "-t", "4")},
		"embedding without threads": {engine.Spec{Path: "P", Embedding: true, Threads: 6, ThreadsBatch: 14}, with("--embeddings")},
		"a bigger micro-batch":      {engine.Spec{Path: "P", UBatch: 2048}, with("-ngl", "all", "--fit", "off", "-lv", "4", "-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0", "-np", "1", "-ub", "2048", "--cache-ram", "0")},
		"auto on a plain model": {engine.Spec{Path: "P", Speculative: "auto"},
			chat(gpu, ngram...)},
		"auto with MTP at gpu": {engine.Spec{Path: "P", Speculative: "auto", Shape: mtp},
			chat(gpu, mtpFlags...)},
		"auto with MTP at experts": {engine.Spec{Path: "P", Speculative: "auto", Shape: mtp, Placement: engine.Placement{Kind: engine.PlaceExperts}},
			chat([]string{"--fit", "on", "-fitt", "384"}, ngram...)},
		"auto with MTP at layers 20": {engine.Spec{Path: "P", Speculative: "auto", Shape: mtp, Placement: layers(20)},
			chat([]string{"-ngl", "20", "--fit", "off"}, ngram...)},
		"auto with MTP at cpu": {engine.Spec{Path: "P", Speculative: "auto", Shape: mtp, Placement: engine.Placement{Kind: engine.PlaceCPU}},
			chat([]string{"-ngl", "0", "--fit", "off"}, ngram...)},
		"off with MTP": {engine.Spec{Path: "P", Speculative: "off", Shape: mtp}, chat(gpu)},
		"a user's --spec-type comes after core's": {engine.Spec{Path: "P", Speculative: "auto", Projector: "M", Args: []string{"--spec-type", "none"}},
			chat(gpu, "--mmproj", "M", "--spec-type", "ngram-mod", "--spec-type", "none")},
		"embedding with auto": {engine.Spec{Path: "P", Embedding: true, Speculative: "auto", Shape: mtp, CacheRAMMiB: 2048}, with("--embeddings")},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := New(fakeBuild, nil).Command(tc.spec)
			want := engine.Command{Path: fakeServer, Args: tc.want, PortFlag: "--port", Health: "/health"}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("command = %+v, want %+v", got, want)
			}
		})
	}
}

func TestFitMargin(t *testing.T) {
	const mib = 1 << 20
	tests := []struct {
		name                  string
		engineFree, available uint64
		headroom              int
		want                  int
	}{
		{"the engine misses other programs", 11444 * mib, 10742 * mib, 384, 1086},
		{"the engine reports less", 10742 * mib, 11444 * mib, 384, 384},
		{"the same", 10742 * mib, 10742 * mib, 384, 384},
		{"the engine can't say", 0, 10742 * mib, 384, 384},
		{"one byte rounds up", 10742*mib + 1, 10742 * mib, 384, 385},
		{"a larger headroom and no difference", 10742 * mib, 10742 * mib, 1024, 1024},
		{"a larger headroom and a difference", 11444 * mib, 10742 * mib, 1024, 1726},
		{"no headroom and no difference", 10742 * mib, 10742 * mib, 0, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := FitMargin(tt.engineFree, tt.available, tt.headroom); got != tt.want {
				t.Fatalf("FitMargin(%d, %d, %d) = %d, want %d", tt.engineFree, tt.available, tt.headroom, got, tt.want)
			}
		})
	}
}

func TestCacheTypes(t *testing.T) {
	tests := []struct {
		name     string
		spec     engine.Spec
		k, v     string
		fromArgs bool
	}{
		{"empty spec", engine.Spec{}, "q8_0", "q8_0", false},
		{"the spec's pair", engine.Spec{CacheK: "q8_0", CacheV: "q4_0"}, "q8_0", "q4_0", false},
		{"a user's -ctv= wins", engine.Spec{CacheV: "q4_0", Args: []string{"-ctv=f16"}}, "q8_0", "f16", true},
		{"a user's --cache-type-k", engine.Spec{Args: []string{"--cache-type-k", "q4_0"}}, "q4_0", "q8_0", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k, v, fromArgs := CacheTypes(tt.spec)
			if k != tt.k || v != tt.v || fromArgs != tt.fromArgs {
				t.Fatalf("CacheTypes = %q, %q, %v, want %q, %q, %v", k, v, fromArgs, tt.k, tt.v, tt.fromArgs)
			}
		})
	}
}

func TestThreads(t *testing.T) {
	tests := []struct {
		name             string
		kind             engine.PlaceKind
		performance, all int
		threads, batch   int
	}{
		{"layers", engine.PlaceLayers, 6, 14, 6, 14},
		{"experts", engine.PlaceExperts, 6, 14, 6, 14},
		{"cpu", engine.PlaceCPU, 6, 14, 6, 14},
		{"gpu keeps the default", engine.PlaceGPU, 6, 14, 0, 0},
		{"a CPU that isn't hybrid keeps the default", engine.PlaceCPU, 0, 8, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			threads, batch := Threads(engine.Placement{Kind: tt.kind}, tt.performance, tt.all)
			if threads != tt.threads || batch != tt.batch {
				t.Fatalf("got (%d, %d), want (%d, %d)", threads, batch, tt.threads, tt.batch)
			}
		})
	}
}

func TestNeedsCountsTheSlidingWindow(t *testing.T) {
	const mib = 1 << 20
	shape := engine.Shape{FileBytes: 4000 * mib, Layers: 48, KVHeads: 4, KeyLen: 128, ValueLen: 128, MaxContext: 65536}
	sliding := shape
	sliding.SlidingWindow, sliding.SlidingLayers = 1024, 40
	vram := func(s engine.Shape, context int) int64 {
		return New(fakeBuild, nil).Needs(engine.Spec{Shape: s, Context: context}).VRAMBytes
	}
	// q8_0 keys and values of one KV head cell in one layer, times the heads
	const perCell = 4 * (128*34 + 128*34) / 32
	if got, want := vram(sliding, 32768), vram(shape, 1)+(8*32768+40*2048-48)*perCell; got != want {
		t.Fatalf("at 32768: %d, want %d", got, want)
	}
	if got, want := vram(sliding, 1024), vram(shape, 1024); got != want {
		t.Fatalf("at 1024 every layer holds 1024 cells: %d, want %d", got, want)
	}
	if got, want := vram(shape, 32768), vram(shape, 1)+(48*32768-48)*perCell; got != want {
		t.Fatalf("without sliding fields: %d, want %d", got, want)
	}
}

func TestUBatch(t *testing.T) {
	const gib = 1 << 30
	for vram, want := range map[uint64]int{0: 512, 8 * gib: 512, 10 * gib: 1024, 12 * gib: 1024, 20 * gib: 2048} {
		if got := UBatch(vram); got != want {
			t.Fatalf("UBatch(%d GiB) = %d, want %d", vram/gib, got, want)
		}
	}
	tests := []struct {
		name string
		spec engine.Spec
		want int
	}{
		{"the user's -ub wins", engine.Spec{Args: []string{"-ub", "256"}, UBatch: 2048}, 256},
		{"--ubatch-size=", engine.Spec{Args: []string{"--ubatch-size=4096"}}, 4096},
		{"an unparsable -ub falls back", engine.Spec{Args: []string{"-ub", "x"}, UBatch: 2048}, 2048},
		{"nothing", engine.Spec{}, 1024},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := UBatchOf(tt.spec); got != tt.want {
				t.Fatalf("UBatchOf = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestNeedsFollowsTheMicroBatch(t *testing.T) {
	const mib = 1 << 20
	shape := engine.Shape{FileBytes: 4000 * mib, Layers: 32, KVHeads: 4, KeyLen: 128, ValueLen: 128, MaxContext: 32768}
	vram := func(ubatch int, args ...string) int64 {
		return New(fakeBuild, nil).Needs(engine.Spec{Shape: shape, Context: 8192, UBatch: ubatch, Args: args}).VRAMBytes
	}
	base := vram(0)
	if got := vram(2048) - base; got != 512*mib {
		t.Fatalf("UBatch 2048 needs %d MiB more, want 512", got/mib)
	}
	if got := base - vram(0, "-ub", "512"); got != 256*mib {
		t.Fatalf("-ub 512 needs %d MiB less, want 256", got/mib)
	}
}

func TestSpeculativeMode(t *testing.T) {
	mtp := engine.Shape{MTPLayers: 1}
	experts := engine.Placement{Kind: engine.PlaceExperts}
	tests := []struct {
		name string
		spec engine.Spec
		want string
	}{
		{"empty", engine.Spec{}, ModeOff},
		{"off", engine.Spec{Speculative: "off", Shape: mtp}, ModeOff},
		{"embedding auto", engine.Spec{Embedding: true, Speculative: "auto", Shape: mtp}, ModeOff},
		{"auto plain", engine.Spec{Speculative: "auto"}, ModeNgram},
		{"auto MTP gpu", engine.Spec{Speculative: "auto", Shape: mtp}, ModeMTPNgram},
		{"auto MTP experts", engine.Spec{Speculative: "auto", Shape: mtp, Placement: experts}, ModeNgram},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SpeculativeMode(tt.spec); got != tt.want {
				t.Fatalf("SpeculativeMode = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCommandReadsThePathEachTime(t *testing.T) {
	build := pathBuild("a.exe")
	e := New(func() Build { return build() }, nil)
	if got := e.Command(engine.Spec{}).Path; got != "a.exe" {
		t.Fatalf("path = %s", got)
	}
	build = pathBuild("b.exe")
	if got := e.Command(engine.Spec{}).Path; got != "b.exe" {
		t.Fatalf("path = %s after a change", got)
	}
}

func TestStartLogsWithModelPrefix(t *testing.T) {
	var out bytes.Buffer
	e := New(fakeBuild, &out)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Every flag core passes a chat server, so the fake is shown to accept them all.
	spec := engine.Spec{Model: "fake", Path: "model.gguf", Context: 8192, Projector: "mmproj.gguf",
		Placement: engine.Placement{Kind: engine.PlaceExperts}}
	inst, err := e.Start(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	inst.Stop(5 * time.Second) // the buffer is read only after the process and its output copier are gone
	if !strings.HasPrefix(out.String(), "[fake] fake-server listening") {
		t.Fatalf("log = %q, want the start-up line prefixed [fake] ", out.String())
	}
	if !strings.Contains(out.String(), "[fake] fake-server args: -m model.gguf --host 127.0.0.1 -c 8192 --fit on -fitt 384 -lv 4 -fa on -ctk q8_0 -ctv q8_0 -np 1 -ub 1024 --cache-ram 0 --mmproj mmproj.gguf --port ") {
		t.Fatalf("log = %q, want the arguments line", out.String())
	}
}

// waitPIDs waits (with a deadline) until e lists n chat servers.
func waitPIDs(t *testing.T, e *Engine, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(e.ChatPIDs()) != n {
		if time.Now().After(deadline) {
			t.Fatalf("ChatPIDs = %v, want %d", e.ChatPIDs(), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestChatPIDs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	t.Run("a chat server while it runs", func(t *testing.T) {
		e := New(fakeBuild, nil)
		inst, err := e.Start(ctx, engine.Spec{Model: "fake", Path: "model.gguf"})
		if err != nil {
			t.Fatal(err)
		}
		defer inst.Stop(5 * time.Second)
		if got := e.ChatPIDs(); len(got) != 1 || got[0] <= 0 {
			t.Fatalf("ChatPIDs = %v, want one", got)
		}
		inst.Stop(5 * time.Second)
		waitPIDs(t, e, 0)
	})
	t.Run("an embedding server never counts", func(t *testing.T) {
		e := New(fakeBuild, nil)
		inst, err := e.Start(ctx, engine.Spec{Model: "fake", Path: "model.gguf", Embedding: true})
		if err != nil {
			t.Fatal(err)
		}
		defer inst.Stop(5 * time.Second)
		if got := e.ChatPIDs(); got != nil {
			t.Fatalf("ChatPIDs = %v, want nil", got)
		}
	})
	t.Run("a chat server that is still loading", func(t *testing.T) {
		e := New(fakeBuild, nil)
		started := make(chan error, 1)
		go func() {
			inst, err := e.Start(ctx, engine.Spec{Model: "fake", Path: "model.gguf", Args: []string{"-load-time", "1s"}})
			if err == nil {
				defer inst.Stop(5 * time.Second)
			}
			started <- err
		}()
		waitPIDs(t, e, 1)
		select {
		case err := <-started:
			t.Fatalf("Start returned (%v) before its server was listed", err)
		default:
		}
		if err := <-started; err != nil {
			t.Fatal(err)
		}
		waitPIDs(t, e, 0)
	})
}

// missingExe is the path of a llama-server that can't start.
func missingExe(t *testing.T) string { return filepath.Join(t.TempDir(), "missing.exe") }

// checkFallsBack starts b, a missing CUDA build, and wants the fake server running and b recorded as failed.
func checkFallsBack(t *testing.T, b Build) {
	t.Helper()
	reads := 0
	e := New(func() Build { reads++; return b }, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	inst, err := e.Start(ctx, engine.Spec{Model: "fake", Path: "model.gguf"})
	if err != nil {
		t.Fatalf("start after the fallback: %v", err)
	}
	inst.Stop(5 * time.Second)
	if reads != 1 {
		t.Fatalf("build read %d times, want 1", reads)
	}
	if got := e.Failed(); got != b.Path {
		t.Fatalf("Failed = %q, want %q", got, b.Path)
	}
	if fb := e.Fallback(); fb == nil || !strings.Contains(fb.Error(), "missing.exe") {
		t.Fatalf("Fallback = %v, want the CUDA build's start error", fb)
	}
}

func TestStartFallsBackWhenAnOlderBuildFails(t *testing.T) {
	checkFallsBack(t, Build{Path: missingExe(t), Kind: "cuda", Tag: "b1", Older: true, Retry: fakeServer})
}

func TestStartFallsBackWhenThePinnedBuildFails(t *testing.T) {
	checkFallsBack(t, Build{Path: missingExe(t), Kind: "cuda", Tag: "b1", Retry: fakeServer})
}

func TestStartKeepsTheEngineWhenBothBuildsFail(t *testing.T) {
	for _, tc := range []struct {
		name         string
		older        bool
		namesMissing bool
	}{
		{"pinned gives its own error", false, true},
		{"older gives the bundled build's error", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := Build{Path: missingExe(t), Kind: "cuda", Tag: "b1", Older: tc.older, Retry: fakeServer}
			e := New(func() Build { return b }, nil)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, err := e.Start(ctx, engine.Spec{Model: "fake", Path: "model.gguf", Args: []string{"--exit", "3"}})
			if err == nil {
				t.Fatal("start succeeded although both builds fail")
			}
			if got := strings.Contains(err.Error(), "missing.exe"); got != tc.namesMissing {
				t.Fatalf("err = %v; names missing.exe = %v, want %v", err, got, tc.namesMissing)
			}
			if e.Failed() != "" || e.Fallback() != nil {
				t.Fatalf("Failed = %q, Fallback = %v; want neither", e.Failed(), e.Fallback())
			}
		})
	}
}

func TestStartDoesNotRecordARetryThatRanOutOfTime(t *testing.T) {
	b := Build{Path: missingExe(t), Kind: "cuda", Tag: "b1", Retry: fakeServer}
	e := New(func() Build { return b }, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, err := e.Start(ctx, engine.Spec{Model: "fake", Path: "model.gguf", Args: []string{"--load-time", "10s"}})
	if err == nil {
		t.Fatal("start that outlives its timeout succeeded")
	}
	if strings.Contains(err.Error(), "missing.exe") {
		t.Fatalf("err = %v, want the retry's timeout", err)
	}
	if e.Failed() != "" {
		t.Fatalf("Failed = %q, want none", e.Failed())
	}
}

func TestStartDoesNotRetryOtherBuilds(t *testing.T) {
	for _, kind := range []string{"bundled", "custom"} {
		t.Run(kind, func(t *testing.T) {
			// Retry is set, which the resolver never does for these kinds, so the kind alone decides.
			b := Build{Path: missingExe(t), Kind: kind, Retry: fakeServer}
			e := New(func() Build { return b }, nil)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if _, err := e.Start(ctx, engine.Spec{Model: "fake", Path: "model.gguf"}); err == nil {
				t.Fatal("start of a missing build succeeded")
			}
			if e.Failed() != "" || e.Fallback() != nil {
				t.Fatalf("Failed = %q, Fallback = %v; want neither", e.Failed(), e.Fallback())
			}
		})
	}
}

func TestStartDoesNotFallBackOnTimeout(t *testing.T) {
	reads := 0
	e := New(func() Build {
		reads++
		return Build{Path: fakeServer, Kind: "cuda", Tag: "b1", Older: true, Retry: fakeServer}
	}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := e.Start(ctx, engine.Spec{Model: "fake", Path: "model.gguf", Args: []string{"--load-time", "10s"}}); err == nil {
		t.Fatal("start that outlives its timeout succeeded")
	}
	if reads != 1 || e.Fallback() != nil {
		t.Fatalf("build read %d times, Fallback = %v; want 1 read and no fallback", reads, e.Fallback())
	}
}

func TestStartRetriesOnlyOnce(t *testing.T) {
	second := filepath.Join(t.TempDir(), "second.exe")
	b := Build{Path: missingExe(t), Kind: "cuda", Tag: "b1", Older: true, Retry: second}
	e := New(func() Build { return b }, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := e.Start(ctx, engine.Spec{Model: "fake", Path: "model.gguf"})
	if err == nil {
		t.Fatal("start of two missing builds succeeded")
	}
	if !strings.Contains(err.Error(), "second.exe") {
		t.Fatalf("err = %v, want the retry's, naming second.exe", err)
	}
	if e.Failed() != "" {
		t.Fatalf("Failed = %q, want none", e.Failed())
	}
}

func TestCheck(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "llama-server.exe")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "nope.exe")
	cases := map[string]struct {
		path string
		want seam.Health
	}{
		"empty":   {"", seam.Health{Reason: "No llama-server.exe found."}},
		"missing": {missing, seam.Health{Reason: "No llama-server.exe found at " + missing + "."}},
		"folder":  {dir, seam.Health{Reason: "No llama-server.exe found at " + dir + "."}},
		"file":    {file, seam.Health{OK: true}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := New(pathBuild(tc.path), nil).Check(context.Background()); got != tc.want {
				t.Fatalf("health = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestNeeds(t *testing.T) {
	const mib = 1 << 20
	dense := engine.Shape{
		FileBytes: 4000 * mib, ProjectorBytes: 100 * mib, Layers: 32, KVHeads: 4, KeyLen: 128, ValueLen: 128, MaxContext: 32768,
	}
	moe := dense
	moe.ExpertBytes = 3000 * mib
	// 400 MiB of input tables, which llama.cpp keeps in RAM in every placement
	inputs, moeInputs := dense, moe
	inputs.InputBytes, moeInputs.InputBytes = 400*mib, 400*mib
	// q8_0 keys and values: 8192 × 32 × 4 × (128 × 34 + 128 × 34) / 32 bytes
	const kv = 8192 * 32 * 4 * (128*34 + 128*34) / 32
	const fixed = 100*mib + kv + computeAllowance

	spec := func(s engine.Shape, p engine.Placement) engine.Spec {
		return engine.Spec{Shape: s, Context: 8192, Placement: p}
	}
	tests := []struct {
		name string
		spec engine.Spec
		want engine.Resources
	}{
		{"gpu", spec(dense, engine.Placement{}), engine.Resources{VRAMBytes: 4000*mib + fixed, Known: true, Source: "estimate"}},
		{"experts", spec(moe, engine.Placement{Kind: engine.PlaceExperts}),
			engine.Resources{VRAMBytes: 1000*mib + fixed, RAMBytes: 3000 * mib, Known: true, Source: "estimate"}},
		{"experts on a dense shape is gpu", spec(dense, engine.Placement{Kind: engine.PlaceExperts}),
			engine.Resources{VRAMBytes: 4000*mib + fixed, Known: true, Source: "estimate"}},
		{"layers", spec(dense, engine.Placement{Kind: engine.PlaceLayers, Layers: 8}),
			engine.Resources{VRAMBytes: 1000*mib + fixed, RAMBytes: 3000 * mib, Known: true, Source: "estimate"}},
		{"layers above the model's are clamped", spec(dense, engine.Placement{Kind: engine.PlaceLayers, Layers: 99}),
			engine.Resources{VRAMBytes: 4000*mib + fixed, Known: true, Source: "estimate"}},
		{"layers 0 puts the weights in RAM", spec(dense, engine.Placement{Kind: engine.PlaceLayers}),
			engine.Resources{VRAMBytes: fixed, RAMBytes: 4000 * mib, Known: true, Source: "estimate"}},
		{"cpu", spec(dense, engine.Placement{Kind: engine.PlaceCPU}),
			engine.Resources{RAMBytes: 4000*mib + fixed, Known: true, Source: "estimate"}},
		{"gpu keeps the input tables in RAM", spec(inputs, engine.Placement{}),
			engine.Resources{VRAMBytes: 3600*mib + fixed, RAMBytes: 400 * mib, Known: true, Source: "estimate"}},
		{"experts with input tables", spec(moeInputs, engine.Placement{Kind: engine.PlaceExperts}),
			engine.Resources{VRAMBytes: 600*mib + fixed, RAMBytes: 3400 * mib, Known: true, Source: "estimate"}},
		{"layers split what the input tables leave", spec(inputs, engine.Placement{Kind: engine.PlaceLayers, Layers: 8}),
			engine.Resources{VRAMBytes: 900*mib + fixed, RAMBytes: 3100 * mib, Known: true, Source: "estimate"}},
		{"cpu with input tables", spec(inputs, engine.Placement{Kind: engine.PlaceCPU}),
			engine.Resources{RAMBytes: 4000*mib + fixed, Known: true, Source: "estimate"}},
		{"embedding", engine.Spec{Shape: dense, Context: 8192, Embedding: true}, engine.Resources{}},
		{"zero context", engine.Spec{Shape: dense}, engine.Resources{}},
		{"q4_0 values from the spec", engine.Spec{Shape: dense, Context: 8192, CacheV: "q4_0"},
			engine.Resources{VRAMBytes: 4000*mib + fixed - 8192*32*4*128*(34-18)/32, Known: true, Source: "estimate"}},
		{"a user's -ctv wins over the spec's", engine.Spec{Shape: dense, Context: 8192, CacheV: "q4_0", Args: []string{"-ctv", "q8_0"}},
			engine.Resources{VRAMBytes: 4000*mib + fixed, Known: true, Source: "estimate"}},
	}
	qwen := engine.Shape{
		FileBytes: 4000 * mib, ProjectorBytes: 100 * mib, Layers: 40, AttentionLayers: 10, KVHeads: 2, KeyLen: 256, ValueLen: 256,
		MaxContext: 262144,
	}
	withKV := func(s engine.Shape, args []string, kvBytes int64) struct {
		name string
		spec engine.Spec
		want engine.Resources
	} {
		return struct {
			name string
			spec engine.Spec
			want engine.Resources
		}{fmt.Sprintf("qwen args %v", args), engine.Spec{Shape: s, Context: 65536, Args: args},
			engine.Resources{VRAMBytes: 4000*mib + 100*mib + kvBytes + computeAllowance, Known: true, Source: "estimate"}}
	}
	all := qwen
	all.AttentionLayers = 0
	tests = append(tests,
		withKV(qwen, nil, 713031680),
		withKV(qwen, []string{"-ctk", "f16", "-ctv", "f16"}, 1342177280),
		withKV(qwen, []string{"--cache-type-k=q4_0"}, 545259520),
		withKV(qwen, []string{"-ctk", "iq4_nl"}, 1027604480),
		withKV(qwen, []string{"-ctk", "f16", "-ctk", "q8_0"}, 713031680),
		withKV(qwen, []string{"-ctk"}, 713031680),
		withKV(all, nil, 2852126720),
	)
	for field, zero := range map[string]func(*engine.Shape){
		"FileBytes":  func(s *engine.Shape) { s.FileBytes = 0 },
		"Layers":     func(s *engine.Shape) { s.Layers = 0 },
		"KVHeads":    func(s *engine.Shape) { s.KVHeads = 0 },
		"KeyLen":     func(s *engine.Shape) { s.KeyLen = 0 },
		"ValueLen":   func(s *engine.Shape) { s.ValueLen = 0 },
		"MaxContext": func(s *engine.Shape) { s.MaxContext = 0 },
	} {
		s := dense
		zero(&s)
		tests = append(tests, struct {
			name string
			spec engine.Spec
			want engine.Resources
		}{"missing " + field, spec(s, engine.Placement{}), engine.Resources{}})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := New(fakeBuild, nil).Needs(tt.spec); got != tt.want {
				t.Fatalf("Needs = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestNeedsCountsTheMTPDraftCache(t *testing.T) {
	const mib = 1 << 20
	mtp := engine.Shape{
		FileBytes: 4000 * mib, Layers: 32, KVHeads: 4, KeyLen: 128, ValueLen: 128, MaxContext: 32768, MTPLayers: 1,
	}
	needs := func(speculative string, p engine.Placement, args ...string) engine.Resources {
		return New(fakeBuild, nil).Needs(engine.Spec{Shape: mtp, Context: 8192, Placement: p, Speculative: speculative, Args: args})
	}
	gpu, experts := engine.Placement{}, engine.Placement{Kind: engine.PlaceExperts}
	tests := []struct {
		name      string
		on, off   engine.Resources
		wantExtra int64
	}{
		// one MTP layer at the q8_0 draft cache: ctx × 1 × heads × (k × 34 + v × 34) / 32
		{"q8_0 draft cache", needs("auto", gpu), needs("off", gpu), 8192 * 1 * 4 * (128*34 + 128*34) / 32},
		{"a user's -ctkd f16", needs("auto", gpu, "-ctkd", "f16"), needs("off", gpu, "-ctkd", "f16"), 8192 * 1 * 4 * (128*64 + 128*34) / 32},
		{"experts has no MTP", needs("auto", experts), needs("off", experts), 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.on.VRAMBytes - tt.off.VRAMBytes; got != tt.wantExtra || tt.on.RAMBytes != tt.off.RAMBytes {
				t.Fatalf("auto %+v, off %+v: VRAM gains %d, want %d and the same RAM", tt.on, tt.off, got, tt.wantExtra)
			}
		})
	}
}

// startLoad starts the fake server printing the load log at path, and returns its instance and the prefixed log.
func startLoad(t *testing.T, spec engine.Spec, path string) (engine.Instance, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	spec.Model, spec.Path, spec.Context = "fake", "model.gguf", 8192
	if path != "" {
		spec.Args = []string{"-load-log", path}
	}
	inst, err := New(fakeBuild, &out).Start(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	return inst, &out
}

func TestStartMeasuresTheLoad(t *testing.T) {
	const mib = 1 << 20
	experts := engine.Spec{Placement: engine.Placement{Kind: engine.PlaceExperts}, Shape: engine.Shape{Layers: 40}}
	gpu := engine.Spec{Shape: engine.Shape{Layers: 40}}
	cases := map[string]struct {
		spec       engine.Spec
		log        string
		vram, ram  int64
		gpuExperts int
		wantKnown  bool
		wantSource string
	}{
		"a real b12078 load":      {engine.Spec{}, "testdata/load-b12078-moe-experts.log", 2271205130, 19818736518, 0, true, "measured"},
		"odd lines":               {engine.Spec{}, "testdata/load-odd.log", 150*mib + mib/2, 11 * mib, 0, true, "measured"},
		"no buffer line":          {engine.Spec{}, "", 0, 0, 0, false, ""},
		"the captured fit":        {experts, "testdata/load-b12078-moe-fit.log", 11176205353, 13701679678, 16, true, "measured"},
		"the captured fit on gpu": {gpu, "testdata/load-b12078-moe-fit.log", 11176205353, 13701679678, 0, true, "measured"},
		"the whole model stayed":  {experts, "testdata/fit-whole.log", 100 * mib, 0, 40, true, "measured"},
		"41 layers, no overflow":  {experts, "testdata/fit-no-overflow.log", 100 * mib, 0, 40, true, "measured"},
		"fit failed":              {experts, "testdata/fit-failed.log", 100 * mib, 0, 0, true, "measured"},
		"overflow above layers":   {experts, "testdata/fit-overflow-too-big.log", 100 * mib, 0, 0, true, "measured"},
		"experts without fit":     {experts, "testdata/load-odd.log", 150*mib + mib/2, 11 * mib, 0, true, "measured"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			inst, _ := startLoad(t, tc.spec, tc.log)
			defer inst.Stop(5 * time.Second)
			got, ok := inst.Measured()
			want := engine.Resources{VRAMBytes: tc.vram, RAMBytes: tc.ram, Known: tc.wantKnown, Source: tc.wantSource, GPUExpertLayers: tc.gpuExperts}
			if ok != tc.wantKnown || got != want {
				t.Fatalf("Measured = %+v, %v, want %+v, %v", got, ok, want, tc.wantKnown)
			}
		})
	}
}

func TestMeasuringKeepsTheLogWhole(t *testing.T) {
	inst, out := startLoad(t, engine.Spec{}, "testdata/load-odd.log")
	inst.Stop(5 * time.Second) // the buffer is read only after the process and its output copier are gone
	for _, line := range []string{
		"[fake] 0.00.000.001 I load_tensors:   CUDA0 model buffer size =   100.00 MiB\n",
		"[fake] 0.00.000.005 I sched_reserve:    CUDA0 compute buffer size =   abc MiB\n",
		"[fake] fake-server listening",
	} {
		if !strings.Contains(out.String(), line) {
			t.Fatalf("log = %q, want it to hold %q", out.String(), line)
		}
	}
}
