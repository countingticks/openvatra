package downloads

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/catalog"
	"github.com/countingticks/openvatra/core/internal/download"
)

const testTag = "b1"

var engineZips = map[string][]byte{
	"engine.zip":  []byte(strings.Repeat("engine-bytes-", 500)),
	"runtime.zip": []byte(strings.Repeat("runtime-bytes-", 500)),
}

func engineFile(name string) catalog.File {
	s := sha256.Sum256(engineZips[name])
	return catalog.File{Name: name, SizeBytes: int64(len(engineZips[name])), SHA256: hex.EncodeToString(s[:])}
}

type engineFixture struct {
	m      *Manager
	engine *Engine
	gate   chan struct{} // when set, each response waits for it
	ready  atomic.Int32  // OnEngineReady calls
}

// newEngineFixture serves the two fake zips; extract stands in for tar.exe.
func newEngineFixture(t *testing.T, gated bool, extract func(ctx context.Context, zip, dest string) error) *engineFixture {
	t.Helper()
	f := &engineFixture{}
	if gated {
		f.gate = make(chan struct{})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.gate != nil {
			select {
			case <-f.gate:
			case <-r.Context().Done():
				return
			}
		}
		if !strings.HasPrefix(r.URL.Path, "/"+testTag+"/") {
			http.NotFound(w, r)
			return
		}
		body, ok := engineZips[filepath.Base(r.URL.Path)]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	f.engine = &Engine{
		Tag: testTag, Dir: t.TempDir(), Files: []catalog.File{engineFile("engine.zip"), engineFile("runtime.zip")},
		Extract: extract, baseURL: srv.URL, allowHost: func(string) bool { return true },
	}
	f.m = New(Config{
		Downloader: &download.Downloader{
			Client: &http.Client{}, AllowHost: func(string) bool { return false }, AllowLocalHTTP: true,
			Backoff: []time.Duration{time.Millisecond},
		},
		ModelsDir:     func() string { return t.TempDir() },
		DiskFree:      func(string) (uint64, error) { return 1 << 40, nil },
		Sources:       []Source{f.engine},
		OnEngineReady: func() { f.ready.Add(1) },
	})
	t.Cleanup(f.m.Close)
	return f
}

// fakeExtract writes llama-server.exe for the engine zip and a DLL for the runtime zip.
func fakeExtract(_ context.Context, zip, dest string) error {
	name := "cudart64.dll"
	if filepath.Base(zip) == "engine.zip" {
		name = "llama-server.exe"
	}
	return os.WriteFile(filepath.Join(dest, name), []byte("x"), 0o644)
}

func (f *engineFixture) wait(t *testing.T, want State) DownloadItem {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, it := range f.m.Items() {
			if it.ID == EngineID && it.State == want {
				return it
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("engine never reached %q: %+v", want, f.m.Items())
	return DownloadItem{}
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func TestEngineDownloadsUnpacksAndLeavesOnlyTheFinalFolder(t *testing.T) {
	f := newEngineFixture(t, false, fakeExtract)
	if err := f.m.StartEngine(); err != nil {
		t.Fatal(err)
	}
	it := f.wait(t, Done)
	if it.Total != int64(len(engineZips["engine.zip"])+len(engineZips["runtime.zip"])) {
		t.Fatalf("total = %d", it.Total)
	}
	if it.Name != "engine.zip" {
		t.Fatalf("name = %q, want engine.zip", it.Name)
	}
	final := filepath.Join(f.engine.Dir, testTag+"-cuda")
	for _, name := range []string{"llama-server.exe", "cudart64.dll"} {
		if !exists(filepath.Join(final, name)) {
			t.Fatalf("%s missing from %s", name, final)
		}
	}
	for _, leftover := range []string{testTag + "-cuda.download", testTag + "-cuda.tmp"} {
		if exists(filepath.Join(f.engine.Dir, leftover)) {
			t.Fatalf("%s was not cleaned up", leftover)
		}
	}
	if err := f.m.StartEngine(); !errors.Is(err, ErrInstalled) {
		t.Fatalf("second start = %v, want ErrInstalled", err)
	}
}

func TestEngineUnpackFailureKeepsTheZipsAndRetrySucceeds(t *testing.T) {
	broken := true
	f := newEngineFixture(t, false, func(ctx context.Context, zip, dest string) error {
		if broken {
			return errors.New("tar failed")
		}
		return fakeExtract(ctx, zip, dest)
	})
	_ = f.m.StartEngine()
	f.wait(t, Failed)
	if exists(filepath.Join(f.engine.Dir, testTag+"-cuda")) || exists(filepath.Join(f.engine.Dir, testTag+"-cuda.tmp")) {
		t.Fatal("a failed unpack left an engine folder behind")
	}
	if !exists(filepath.Join(f.engine.Dir, testTag+"-cuda.download", "engine.zip")) {
		t.Fatal("the downloaded zips should stay for the retry")
	}
	broken = false
	if err := f.m.Resume(EngineID); err != nil {
		t.Fatal(err)
	}
	f.wait(t, Done)
}

func TestEngineWithoutServerExeInTheZipsFails(t *testing.T) {
	f := newEngineFixture(t, false, func(_ context.Context, _, dest string) error {
		return os.WriteFile(filepath.Join(dest, "readme.txt"), []byte("x"), 0o644)
	})
	_ = f.m.StartEngine()
	f.wait(t, Failed)
	if exists(filepath.Join(f.engine.Dir, testTag+"-cuda")) {
		t.Fatal("a folder without llama-server.exe must not count as installed")
	}
}

func TestCancellingTheEngineDeletesWhatItWrote(t *testing.T) {
	f := newEngineFixture(t, true, fakeExtract)
	_ = f.m.StartEngine()
	f.wait(t, Downloading)
	if err := f.m.Cancel(EngineID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(f.m.Items()) > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(f.m.Items()) > 0 || exists(filepath.Join(f.engine.Dir, testTag+"-cuda.download")) {
		t.Fatal("the job and its download folder should be gone after Cancel")
	}
}

func TestStartEngineWithoutAManifestIsUnknown(t *testing.T) {
	f := newFixture(t, false)
	if err := f.m.StartEngine(); !errors.Is(err, ErrUnknown) {
		t.Fatalf("got %v, want ErrUnknown", err)
	}
}

func TestEngineNeedsRoomForTheUnpackedFiles(t *testing.T) {
	f := newEngineFixture(t, false, fakeExtract)
	zips := int64(len(engineZips["engine.zip"]) + len(engineZips["runtime.zip"]))
	f.m.cfg.DiskFree = func(string) (uint64, error) { return uint64(zips + diskSpare), nil } // fits the zips, not the unpacking
	if err := f.m.StartEngine(); !errors.Is(err, ErrNoSpace) {
		t.Fatalf("got %v, want ErrNoSpace", err)
	}
}

func writeManifest(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "llama.json")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const goodSHA = "be47cb0829cc229624e4f2fce2567fbaa9d8453adcced9f5f103862d20b2c33b"

// variantJSON is one cuda variant; ver "13.5" names its files "a13.5.zip" and "r13.5.zip".
func variantJSON(ver, asset string) string {
	if asset == "-" { // an empty asset name
		asset = ""
	} else if asset == "" {
		asset = "a" + ver + ".zip"
	}
	return `{"cuda":"` + ver + `","asset":"` + asset + `","size":5,"sha256":"` + goodSHA + `","runtime":{"asset":"r` + ver + `.zip","size":7,"sha256":"` + goodSHA + `"}}`
}

func cudaManifest(tag string, variants ...string) string {
	return `{"tag":"` + tag + `","cuda":{"variants":[` + strings.Join(variants, ",") + `]}}`
}

func TestLoadEngineReadsTheCudaPin(t *testing.T) {
	cases := []struct {
		driver int
		want   string
	}{
		{13050, "13.5"}, {13060, "13.5"}, {14000, "13.5"}, {13040, "12.4"}, {12040, "12.4"}, {12000, "12.4"}, {0, "12.4"},
	}
	orders := map[string][]string{
		"newest first": {variantJSON("13.5", ""), variantJSON("12.4", "")},
		"oldest first": {variantJSON("12.4", ""), variantJSON("13.5", "")},
	}
	for name, variants := range orders {
		p := writeManifest(t, cudaManifest("b12078", variants...))
		for _, c := range cases {
			t.Run(fmt.Sprintf("%s/%d", name, c.driver), func(t *testing.T) {
				e, err := LoadEngine(p, `C:\engines`, c.driver)
				if err != nil || e == nil {
					t.Fatalf("LoadEngine = %v, %v", e, err)
				}
				if e.Tag != "b12078" || e.CUDA != c.want || len(e.Files) != 2 ||
					e.Files[0].Name != "a"+c.want+".zip" || e.Files[1].Name != "r"+c.want+".zip" || e.Files[1].SizeBytes != 7 {
					t.Fatalf("got %+v", e)
				}
			})
		}
	}
}

func TestLoadEngineWithoutCudaIsNil(t *testing.T) {
	e, err := LoadEngine(writeManifest(t, `{"tag":"b1","asset":"v.zip","sha256":"`+goodSHA+`"}`), "x", 13050)
	if e != nil || err != nil {
		t.Fatalf("got %v, %v", e, err)
	}
}

func TestLoadEngineRejectsNamesThatCouldEscapeTheFolder(t *testing.T) {
	cuda := func(asset string) string { return cudaManifest("b1", variantJSON("12.4", asset)) }
	for _, asset := range []string{`../evil.zip`, `a/b.zip`, `a.exe`, `-`} {
		if _, err := LoadEngine(writeManifest(t, cuda(asset)), "x", 12040); err == nil {
			t.Fatalf("asset %q was accepted", asset)
		}
		// The variant the driver doesn't pick is checked too.
		body := cudaManifest("b1", variantJSON("13.5", ""), variantJSON("12.4", asset))
		if _, err := LoadEngine(writeManifest(t, body), "x", 13050); err == nil {
			t.Fatalf("asset %q was accepted in the variant that is not picked", asset)
		}
	}
	for _, tag := range []string{`..`, `b1/../x`, ``} {
		body := strings.Replace(cuda("a.zip"), `"tag":"b1"`, `"tag":"`+tag+`"`, 1)
		if _, err := LoadEngine(writeManifest(t, body), "x", 12040); err == nil {
			t.Fatalf("tag %q was accepted", tag)
		}
	}
	if _, err := LoadEngine(writeManifest(t, strings.Replace(cuda("a.zip"), goodSHA, "nothex", 1)), "x", 12040); err == nil {
		t.Fatal("a bad checksum was accepted")
	}
	if _, err := LoadEngine(filepath.Join(t.TempDir(), "missing.json"), "x", 12040); err == nil {
		t.Fatal("a missing file was accepted")
	}
}

func TestLoadEngineRejectsABadVariantList(t *testing.T) {
	bodies := map[string]string{
		"missing":            `{"tag":"b1","cuda":{}}`,
		"empty":              cudaManifest("b1"),
		"version 13":         cudaManifest("b1", variantJSON("13", "")),
		"version 13.5.1":     cudaManifest("b1", variantJSON("13.5.1", "")),
		"version x":          cudaManifest("b1", variantJSON("x", "")),
		"bad but not picked": cudaManifest("b1", variantJSON("13.5", ""), variantJSON("x", "")),
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			if e, err := LoadEngine(writeManifest(t, body), "x", 13050); err == nil {
				t.Fatalf("accepted: %+v", e)
			}
		})
	}
}

func TestLoadEngineReadsTheShippedManifest(t *testing.T) {
	for driver, want := range map[int]string{13050: "13.5", 0: "12.4"} {
		e, err := LoadEngine("../../../resources/llama/llama.json", "x", driver)
		if err != nil || e == nil {
			t.Fatalf("driver %d: %v, %v", driver, e, err)
		}
		if e.CUDA != want || len(e.Files) != 2 {
			t.Fatalf("driver %d: got %+v", driver, e)
		}
		for _, f := range e.Files {
			if !strings.Contains(f.Name, "cuda-"+want+"-") {
				t.Fatalf("driver %d: %s is not a %s build", driver, f.Name, want)
			}
		}
	}
}

func TestEngineFinishRemovesAnotherVariantsZips(t *testing.T) {
	f := newEngineFixture(t, false, fakeExtract)
	folder := filepath.Join(f.engine.Dir, testTag+"-cuda.download")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "other.zip.part"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.m.StartEngine(); err != nil {
		t.Fatal(err)
	}
	f.wait(t, Done)
	if exists(folder) {
		t.Fatal("the download folder is still there")
	}
}

func TestEngineComesFromGitHubOnly(t *testing.T) {
	e := &Engine{Tag: "b12078", Dir: "x", Files: []catalog.File{{Name: "a.zip"}}}
	tg := e.target()
	if got := tg.url(tg.files[0]); got != "https://github.com/ggml-org/llama.cpp/releases/download/b12078/a.zip" {
		t.Fatalf("url = %s", got)
	}
	for host, want := range map[string]bool{
		"github.com": true, "release-assets.githubusercontent.com": true, "objects.githubusercontent.com": true,
		"huggingface.co": false, "evilgithub.com": false, "raw.githubusercontent.com": false, "github.com.evil.io": false,
	} {
		if tg.allowHost(host) != want {
			t.Errorf("allowHost(%q) = %v, want %v", host, !want, want)
		}
	}
}

func TestTarExtractUnpacksARealZip(t *testing.T) {
	if _, err := exec.LookPath(filepath.Join(os.Getenv("SystemRoot"), "System32", "tar.exe")); err != nil {
		t.Skip("Windows' tar.exe is not available")
	}
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "x.zip")
	out, _ := os.Create(zipPath)
	zw := zip.NewWriter(out)
	w, _ := zw.Create("llama-server.exe")
	_, _ = w.Write([]byte("exe"))
	_ = zw.Close()
	_ = out.Close()

	dest := filepath.Join(dir, "out")
	_ = os.Mkdir(dest, 0o755)
	if err := tarExtract(context.Background(), zipPath, dest); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "llama-server.exe")); string(got) != "exe" {
		t.Fatalf("extracted %q", got)
	}
	if err := tarExtract(context.Background(), filepath.Join(dir, "missing.zip"), dest); err == nil {
		t.Fatal("a missing zip should fail")
	}
}

func (f *engineFixture) waitReady(t *testing.T, want int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for f.ready.Load() != want && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := f.ready.Load(); got != want {
		t.Fatalf("OnEngineReady ran %d times, want %d", got, want)
	}
}

func TestOnEngineReadyRunsOnceWhenTheEngineIsDone(t *testing.T) {
	f := newEngineFixture(t, false, fakeExtract)
	if err := f.m.StartEngine(); err != nil {
		t.Fatal(err)
	}
	f.waitReady(t, 1)
}

func TestOnEngineReadyWaitsForARetryAfterAFailedUnpack(t *testing.T) {
	broken := true
	f := newEngineFixture(t, false, func(ctx context.Context, zip, dest string) error {
		if broken {
			return errors.New("tar failed")
		}
		return fakeExtract(ctx, zip, dest)
	})
	_ = f.m.StartEngine()
	f.wait(t, Failed)
	if f.ready.Load() != 0 {
		t.Fatal("a failed unpack must not call OnEngineReady")
	}
	broken = false
	if err := f.m.Resume(EngineID); err != nil {
		t.Fatal(err)
	}
	f.waitReady(t, 1)
}

func TestOnEngineReadyDoesNotRunWhenCancelled(t *testing.T) {
	f := newEngineFixture(t, true, fakeExtract)
	_ = f.m.StartEngine()
	f.wait(t, Downloading)
	if err := f.m.Cancel(EngineID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(f.m.Items()) > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if f.ready.Load() != 0 {
		t.Fatal("a cancelled engine download must not call OnEngineReady")
	}
}

func TestOnEngineReadyDoesNotRunForAModelDownload(t *testing.T) {
	f := newFixture(t, false, "a")
	if err := f.m.Start("a"); err != nil {
		t.Fatal(err)
	}
	f.waitFor(t, "a", Done)
	if f.ready.Load() != 0 {
		t.Fatal("a model download must not call OnEngineReady")
	}
}

func TestOnEngineReadyDoesNotRunForAnInstalledEngine(t *testing.T) {
	f := newEngineFixture(t, false, fakeExtract)
	installed := filepath.Join(f.engine.Dir, testTag+"-cuda")
	if err := os.MkdirAll(installed, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installed, "llama-server.exe"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.m.StartEngine(); !errors.Is(err, ErrInstalled) {
		t.Fatalf("start = %v, want ErrInstalled", err)
	}
	if f.ready.Load() != 0 {
		t.Fatal("an engine installed at start must not call OnEngineReady")
	}
}
