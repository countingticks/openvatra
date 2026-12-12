package llamaserver

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/countingticks/openvatra/core/internal/config"
)

// LlamaServerSettings is the engine.llamaserver config section: which llama-server core starts.
type LlamaServerSettings struct {
	Path  *string `json:"path"` // nil = the build Build picks
	Build string  `json:"build" enum:"auto,bundled,cuda"`
}

// LlamaServerEffective is the section's read-only view: the llama-server core really starts.
type LlamaServerEffective struct {
	Path string `json:"path"`
}

// DefaultSettings are the values before anything was chosen.
func DefaultSettings() LlamaServerSettings { return LlamaServerSettings{Build: "auto"} }

// ShellOnly lists the path: a program path the page could set would be a program core starts, so only main sets it
// (the user picks it in a file dialog); a ui token may only reset it to null.
func (LlamaServerSettings) ShellOnly() []string { return []string{"path"} }

// Validate rejects values core must not act on; each message is one sentence naming the field.
func (s LlamaServerSettings) Validate() error {
	if err := config.ValidatePath("path", s.Path); err != nil {
		return err
	}
	if s.Build != "auto" && s.Build != "bundled" && s.Build != "cuda" {
		return errors.New(`build must be "auto", "bundled" or "cuda"`)
	}
	return nil
}

// Env is what Resolve needs from outside the section: where the engines are.
type Env struct {
	LlamaDir   string      // --llama-dir; "" = no bundled engine known
	EnginesDir string      // --engines-dir
	Tag        string      // pinned llama.cpp tag (downloads.Engine.Tag); "" = no CUDA build
	NVIDIA     func() bool // the best GPU is NVIDIA; nil = false. Called only for build auto: it may probe hardware
	// Older is the folder of the CUDA build to use while the pinned one is missing, "" = none; nil = none. Called
	// only when the pinned build is missing.
	Older func() string
	// Failed is the path of the CUDA build that didn't start in this core run, "" = none; nil = none.
	Failed func() string
}

// Build is the llama-server a load starts.
type Build struct {
	Path  string // "" = none known
	Kind  string // "bundled" | "cuda" | "custom" | "" (none known)
	Tag   string // llama.cpp tag of a CUDA build ("b12994"); "" for bundled, custom and none
	Older bool   // a CUDA build other than the pinned one
	Retry string // the bundled llama-server to try when this CUDA build doesn't start; "" for other kinds or none known
}

// ResolveBuild is Resolve with what kind of build it picked. The rule: the chosen path, else the CUDA build when
// it was chosen (or auto on an NVIDIA GPU) and is on disk for the pinned tag, else the newest older CUDA build
// while the pinned one is missing (a pin bump must not drop the user to the slow build), else the bundled one. A CUDA
// build that is env.Failed gives the bundled one: a failed pinned build never leads to an older one, and a failed older
// one doesn't stop the pinned one, whose path differs.
func (s LlamaServerSettings) ResolveBuild(env Env) Build {
	if s.Path != nil {
		return Build{Path: *s.Path, Kind: "custom"}
	}
	var bundled Build
	if env.LlamaDir != "" {
		bundled = Build{Path: filepath.Join(env.LlamaDir, "llama-server.exe"), Kind: "bundled"}
	}
	if !s.wantsCUDA(env) {
		return bundled
	}
	cuda := cudaBuild(env)
	if cuda.Path == "" || (env.Failed != nil && env.Failed() == cuda.Path) {
		return bundled
	}
	cuda.Retry = bundled.Path
	return cuda
}

// cudaBuild is the CUDA build on disk: the pinned one, else the one Older offers, else the zero Build.
func cudaBuild(env Env) Build {
	pinned := pinnedExe(env)
	if isFile(pinned) {
		return Build{Path: pinned, Kind: "cuda", Tag: env.Tag}
	}
	if env.Older != nil {
		if dir := env.Older(); dir != "" {
			return Build{
				Path:  filepath.Join(dir, "llama-server.exe"),
				Kind:  "cuda",
				Tag:   strings.TrimSuffix(filepath.Base(dir), "-cuda"),
				Older: true,
			}
		}
	}
	return Build{}
}

// Resolve is the llama-server path core uses, "" when none is known.
func (s LlamaServerSettings) Resolve(env Env) string { return s.ResolveBuild(env).Path }

// NeedsUpdate reports whether core should queue the pinned CUDA download at start by itself: the user chose CUDA
// once (an older build is on disk), so a pin bump is not a new choice.
func (s LlamaServerSettings) NeedsUpdate(env Env) bool {
	if s.Path != nil || env.Tag == "" || isFile(pinnedExe(env)) {
		return false
	}
	if env.Older == nil || env.Older() == "" {
		return false
	}
	return s.wantsCUDA(env)
}

// wantsCUDA reports whether the settings ask for a CUDA build. It calls NVIDIA at most once, and only for auto.
func (s LlamaServerSettings) wantsCUDA(env Env) bool {
	if env.Tag == "" {
		return false
	}
	return s.Build == "cuda" || (s.Build == "auto" && env.NVIDIA != nil && env.NVIDIA())
}

func pinnedExe(env Env) string {
	return filepath.Join(env.EnginesDir, env.Tag+"-cuda", "llama-server.exe")
}

var olderName = regexp.MustCompile(`^b(\d+)-cuda$`)

// NewestOlder is the folder under enginesDir named b<N>-cuda, N highest, that holds llama-server.exe and is not
// pinnedTag's folder; "" when there is none.
func NewestOlder(enginesDir, pinnedTag string) string {
	if enginesDir == "" {
		return ""
	}
	entries, err := os.ReadDir(enginesDir)
	if err != nil {
		return ""
	}
	best, bestN := "", -1
	for _, e := range entries {
		m := olderName.FindStringSubmatch(e.Name())
		if !e.IsDir() || m == nil || e.Name() == pinnedTag+"-cuda" {
			continue
		}
		n, err := strconv.Atoi(m[1])
		if err != nil || n <= bestN {
			continue
		}
		dir := filepath.Join(enginesDir, e.Name())
		if isFile(filepath.Join(dir, "llama-server.exe")) {
			best, bestN = dir, n
		}
	}
	return best
}

// Effective turns the section into its read-only view.
func Effective(env Env) func(LlamaServerSettings) LlamaServerEffective {
	return func(s LlamaServerSettings) LlamaServerEffective { return LlamaServerEffective{Path: s.Resolve(env)} }
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
