// Package engine is the seam for programs that serve one model: an Engine turns a Spec into a running Instance.
// Runner is the shared way to run such a program; implementations (engine/llamaserver) only build its command line.
package engine

import (
	"context"
	"time"

	"github.com/countingticks/openvatra/core/internal/seam"
)

// Engine starts model servers of one kind.
type Engine interface {
	seam.Described
	Start(ctx context.Context, spec Spec) (Instance, error) // returns once healthy; ctx bounds the wait
	Needs(spec Spec) Resources
}

// Spec is what to start.
type Spec struct {
	Model     string // id, for logs and the log prefix
	Path      string // model file (first part of a split model)
	Projector string // "" = none
	Embedding bool
	Context   int       // tokens; 0 = the engine's own default
	Placement Placement // zero value = PlaceGPU; ignored until slice 4
	Args      []string  // the user's own, after core's
	Shape     Shape     // zero until slice 4
	// Speculative is "auto" or "off"; "" = off, so specs built by tests and fit stay unchanged (decision 19).
	Speculative string
	// CacheRAMMiB is llama-server's RAM prompt cache in MiB for a chat server; 0 = none; ignored for an embedding spec.
	CacheRAMMiB int
	// Threads and ThreadsBatch are llama-server's -t and -tb for a chat server; 0 = its own default.
	Threads, ThreadsBatch int
	// UBatch is llama-server's -ub for a chat server; 0 = 1024.
	UBatch int
	// CacheK and CacheV are the KV cache types for a chat server, as llama-server spells them; "" = q8_0.
	CacheK, CacheV string
	// FitMarginMiB is the free VRAM llama.cpp's fit leaves in an experts placement, from the user's VRAM headroom; 0 =
	// the engine's default (llamaserver.FitMarginMiB).
	FitMarginMiB int
}

type PlaceKind int

const (
	PlaceGPU PlaceKind = iota
	PlaceExperts
	PlaceLayers
	PlaceCPU
)

type Placement struct {
	Kind   PlaceKind
	Layers int // PlaceLayers only: layers on the GPU; 0 = none
}

type Shape struct {
	FileBytes, ProjectorBytes, ExpertBytes int64
	InputBytes                             int64 // the input layer's tables, which llama.cpp keeps in RAM
	Layers, KVHeads, KeyLen, ValueLen      int
	MaxContext                             int
	AttentionLayers                        int // layers that keep a KV cache; 0 = all of Layers
	SlidingWindow                          int // tokens a sliding-window layer attends to; 0 = none
	SlidingLayers                          int // attention layers that slide (their KV cache is the window); 0 = none
	MTPLayers                              int // MTP (next-token prediction) layers the file holds, usable by draft-mtp; 0 = none
}

type Resources struct {
	VRAMBytes, RAMBytes int64
	Known               bool
	Source              string  // "estimate" or "measured"; "" when !Known
	TokensPerSecond     float64 // measured only; 0 = not known
	GPUExpertLayers     int     // experts placement, measured: layers whose experts stayed on the GPU; 0 = not known
	// SpeculationSlower: measured only; answers with drafts were slower than answers without.
	SpeculationSlower bool
}

type State string

const (
	StateStopped  State = "stopped"
	StateStarting State = "starting"
	StateReady    State = "ready"
)

// Instance is one running server.
type Instance interface {
	BaseURL() string // "http://127.0.0.1:<port>"
	State() State
	Stop(grace time.Duration) // tree terminate, kill after grace; returns when gone
	Wait() <-chan struct{}    // closed when the process has exited
	// Measured is what the server reported using while it loaded; false when it reported nothing.
	Measured() (Resources, bool)
}
