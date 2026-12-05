package downloads

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// BundledEngine is the llama.cpp build that ships with the app.
type BundledEngine struct {
	Tag *string `json:"tag" doc:"release tag of the llama.cpp build shipped with the app; null when unreadable"`
}

// EnginesBody is the JSON of GET /api/engines.
type EnginesBody struct {
	Bundled   BundledEngine `json:"bundled"`
	Cuda      string        `json:"cuda" enum:"none,ready,stale,updating" doc:"ready: installed for the pinned tag; stale: only an older one; updating: an older one runs while the pinned one downloads"`
	CudaBytes int64         `json:"cudaBytes" doc:"size of the CUDA download (both zips); 0 when there is no CUDA pin"`
	InUse     string        `json:"inUse" enum:"bundled,cuda,custom" doc:"the build the next load starts"`
	InUseTag  *string       `json:"inUseTag" doc:"its llama.cpp tag; null for a custom build or when unknown"`
	Fallback  *string       `json:"fallback" doc:"why the bundled build runs instead of an older CUDA one; null when it doesn't"`
}

// EnginesState is what Engines needs besides the disk.
type EnginesState struct {
	LlamaDir, EnginesDir, PinnedTag string
	CudaBytes                       int64
	Kind                            string // the resolved llamaserver.Build.Kind ("" counts as "bundled")
	Tag                             string // the resolved build's tag ("" for bundled/custom)
	Older                           bool   // the resolved build is an older CUDA build
	Downloads                       []DownloadItem
	Fallback                        string // the sentence to show; "" = no fallback
}

// CUDA engine states.
const (
	cudaNone     = "none"
	cudaReady    = "ready"
	cudaStale    = "stale"
	cudaUpdating = "updating"
)

// PinnedTag is llama.json's "tag"; "" when the file or field is unreadable. The bundled build and the CUDA download
// both belong to it.
func PinnedTag(manifestPath string) string {
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return ""
	}
	var m struct {
		Tag string `json:"tag"`
	}
	if json.Unmarshal(data, &m) != nil {
		return ""
	}
	return m.Tag
}

// Engines reads the disk on every call: a CUDA download can finish and an app update can move the pinned tag.
func Engines(s EnginesState) EnginesBody {
	bundled := bundledTag(s.LlamaDir)
	body := EnginesBody{Bundled: BundledEngine{Tag: bundled}, Cuda: cudaStatus(s.EnginesDir, s.PinnedTag),
		CudaBytes: s.CudaBytes}
	if body.Cuda == cudaStale && s.Older && engineDownloading(s.Downloads) {
		body.Cuda = cudaUpdating
	}
	switch s.Kind {
	case "custom":
		body.InUse = "custom"
	case "cuda":
		body.InUse = "cuda"
		if s.Tag != "" {
			tag := s.Tag
			body.InUseTag = &tag
		}
	default:
		body.InUse, body.InUseTag = "bundled", bundled
	}
	if s.Fallback != "" {
		fb := s.Fallback
		body.Fallback = &fb
	}
	return body
}

// engineDownloading reports whether the CUDA download is in the queue and not failed.
func engineDownloading(items []DownloadItem) bool {
	for _, it := range items {
		if it.ID == EngineID {
			switch it.State {
			case Queued, Downloading, Verifying, Paused:
				return true
			}
		}
	}
	return false
}

// bundledTag is the release tag the fetch script wrote beside the exe, or nil.
func bundledTag(llamaDir string) *string {
	if llamaDir == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(llamaDir, ".tag"))
	if err != nil {
		return nil
	}
	tag := strings.TrimSpace(string(data))
	if tag == "" {
		return nil
	}
	return &tag
}

// cudaStatus looks in the engines folder, where a CUDA download lands as <tag>-cuda once it is complete. An app update
// moves the pinned tag, so an older folder is "stale": still on disk, but not what core would run.
func cudaStatus(enginesDir, pinnedTag string) string {
	if enginesDir == "" {
		return cudaNone
	}
	pinned := ""
	if pinnedTag != "" {
		pinned = pinnedTag + "-cuda"
		if hasServer(filepath.Join(enginesDir, pinned)) {
			return cudaReady
		}
	}
	entries, err := os.ReadDir(enginesDir)
	if err != nil {
		return cudaNone
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasSuffix(e.Name(), "-cuda") && e.Name() != pinned &&
			hasServer(filepath.Join(enginesDir, e.Name())) {
			return cudaStale
		}
	}
	return cudaNone
}

// RemoveOlderEngines deletes every folder under enginesDir whose name ends in "-cuda" or "-cuda.old" and is not
// pinnedTag's "-cuda" folder. It returns the folders it could not remove completely (errors.Join of the causes): on
// Windows a running llama-server's exe and DLLs are locked, so what it uses stays until the next start.
func RemoveOlderEngines(enginesDir, pinnedTag string) error {
	if enginesDir == "" || pinnedTag == "" {
		return nil
	}
	entries, err := os.ReadDir(enginesDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	var errs []error
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || name == pinnedTag+"-cuda" ||
			!(strings.HasSuffix(name, "-cuda") || strings.HasSuffix(name, "-cuda.old")) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(enginesDir, name)); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func hasServer(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "llama-server.exe"))
	return err == nil
}
