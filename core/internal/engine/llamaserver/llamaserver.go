// Package llamaserver is the engine that runs GGUF models with llama.cpp's llama-server. It only builds the
// command line; engine.Runner starts, health-checks and stops the process.
package llamaserver

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/countingticks/openvatra/core/internal/engine"
	"github.com/countingticks/openvatra/core/internal/logs"
	"github.com/countingticks/openvatra/core/internal/seam"
)

const ID = "engine.llamaserver"

var (
	_ engine.Engine = (*Engine)(nil)
	_ seam.Checker  = (*Engine)(nil)
)

type Engine struct {
	build  func() Build // read on every call: a Settings change applies to the next load
	logOut io.Writer
	runner engine.Runner

	mu       sync.Mutex
	failed   string // the CUDA build that didn't start in this core run while the bundled one did
	fallback error  // failed's start error
	chatPIDs map[int]struct{}
}

// New: build is read on every Command, Start and Check, so a Settings change applies to the next load.
func New(build func() Build, logOut io.Writer) *Engine {
	return &Engine{build: build, logOut: logOut}
}

// FallbackReason is the sentence GET /api/engines shows while the bundled build stands in for a CUDA build that didn't
// start; older says whether that was an older build than the pinned one.
func FallbackReason(older bool) string {
	if older {
		return "The previous fast engine didn't start, so the compatible one is used until the update finishes."
	}
	return "The fast engine didn't start, so the compatible one is used until you quit and reopen OpenVatra."
}

// Failed is the path of the CUDA build that didn't start in this core run, "" when none failed. It never resets: the
// build stays unusable until core restarts. A build is named only once the bundled one ran the same model, so a bad
// model never switches the engine.
func (e *Engine) Failed() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.failed
}

// Fallback is the start error of the build Failed names, nil when none failed.
func (e *Engine) Fallback() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.fallback
}

// ChatPIDs are the chat servers whose process is alive, starting and stopping ones included, in ascending order; nil
// when there is none. The embedding server is left out on purpose: it stays loaded beside the chat model, so its
// memory counts as used (decision 75). It takes only e.mu, as the hardware checker calls it under its own lock.
func (e *Engine) ChatPIDs() []int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Sorted(maps.Keys(e.chatPIDs))
}

// trackChat keeps pid in ChatPIDs until exited closes. Called without e.mu.
func (e *Engine) trackChat(pid int, exited <-chan struct{}) {
	e.mu.Lock()
	if e.chatPIDs == nil {
		e.chatPIDs = map[int]struct{}{}
	}
	e.chatPIDs[pid] = struct{}{}
	e.mu.Unlock()
	go func() {
		<-exited
		e.mu.Lock()
		delete(e.chatPIDs, pid)
		e.mu.Unlock()
	}()
}

func (e *Engine) currentBuild() Build {
	if e.build == nil {
		return Build{}
	}
	return e.build()
}

func (e *Engine) Describe() seam.Descriptor {
	return seam.Descriptor{ID: ID, Title: "llama-server", Description: "Runs GGUF models with llama.cpp's server."}
}

// FitMarginMiB is the free VRAM llama.cpp's fit leaves on each GPU (decision 43 Q1).
const FitMarginMiB = 384

// FitMargin is the margin, in MiB, for a build that reports engineFree bytes free where available really are: its fit
// doesn't see other programs, so what it wrongly counts as free is added to headroomMiB (decision 78). headroomMiB
// when it reports no more than that, or nothing (0). Never below 1: Spec.FitMarginMiB 0 means FitMarginMiB.
func FitMargin(engineFree, available uint64, headroomMiB int) int {
	margin := max(headroomMiB, 1)
	if engineFree <= available {
		return margin
	}
	return margin + int((engineFree-available+1<<20-1)>>20)
}

// CacheRAM is the RAM prompt cache, in MiB, for a chat model that needs needBytes of RAM: a quarter of the RAM the
// model leaves under 70% of the machine's, at most 4 GiB, and none when that is under 512 MiB. llama.cpp's own
// default is a fixed 8 GiB, which would swap a small machine.
func CacheRAM(ramBytes uint64, needBytes int64) int {
	avail := int64(float64(ramBytes)*0.7) - needBytes
	n := min(avail/4/(1<<20), 4096)
	if n < 512 {
		return 0
	}
	return int(n)
}

// Command is llama-server's command line for spec: core's own flags first, then the user's. llama.cpp keeps the last
// value of a repeated flag, so a model's own -ctk, -ub, -np or -fitt win over core's defaults.
func (e *Engine) Command(spec engine.Spec) engine.Command {
	return e.command(spec, e.currentBuild().Path)
}

func (e *Engine) command(spec engine.Spec, path string) engine.Command {
	args := []string{"-m", longPath(spec.Path), "--host", "127.0.0.1"}
	if spec.Embedding {
		// Embedding servers keep llama-server's own size and placement, and never take images (a projector would
		// only cost memory there).
		args = append(args, "--embeddings")
	} else {
		if spec.Context > 0 {
			args = append(args, "-c", strconv.Itoa(spec.Context))
		}
		args = append(args, placementArgs(spec.Placement)...)
		// Core chose the placement, so llama-server's own fitting is off, except for experts: there its fit is what
		// decides how many expert layers stay on the GPU. It aborts when -ngl is set, so experts passes none.
		// -lv 4 makes it print the buffer sizes core measures (measure.go).
		if spec.Placement.Kind == engine.PlaceExperts {
			margin := FitMarginMiB
			if spec.FitMarginMiB > 0 {
				margin = spec.FitMarginMiB
			}
			args = append(args, "--fit", "on", "-fitt", strconv.Itoa(margin))
		} else {
			args = append(args, "--fit", "off")
		}
		ubatch := 1024
		if spec.UBatch > 0 {
			ubatch = spec.UBatch
		}
		args = append(args, "-lv", "4", "-fa", "on", "-ctk", orQ8(spec.CacheK), "-ctv", orQ8(spec.CacheV), "-np", "1",
			"-ub", strconv.Itoa(ubatch),
			// Always passed: llama-server's own default is 8192 MiB and 0 turns the cache off.
			"--cache-ram", strconv.Itoa(spec.CacheRAMMiB))
		if spec.Threads > 0 {
			args = append(args, "-t", strconv.Itoa(spec.Threads))
		}
		if spec.ThreadsBatch > 0 {
			args = append(args, "-tb", strconv.Itoa(spec.ThreadsBatch))
		}
		if spec.Projector != "" {
			args = append(args, "--mmproj", longPath(spec.Projector))
		}
		args = append(args, speculativeArgs(SpeculativeMode(spec))...)
	}
	return engine.Command{
		Path:     path,
		Args:     append(args, spec.Args...),
		PortFlag: "--port",
		Health:   "/health",
	}
}

// Threads is the -t and -tb a chat server gets: on a hybrid CPU, generation runs on the performance cores and prompt
// processing on all of them. A GPU placement or a CPU that isn't hybrid keeps llama.cpp's default, (0, 0).
func Threads(p engine.Placement, performanceCores, cores int) (threads, batch int) {
	switch p.Kind {
	case engine.PlaceExperts, engine.PlaceLayers, engine.PlaceCPU:
		if performanceCores > 0 && cores > 0 {
			return performanceCores, cores
		}
	}
	return 0, 0
}

// UBatch is the micro-batch for a GPU with vramBytes: a bigger one speeds up prompt processing and costs compute
// buffer, so it follows the VRAM that pays for it. 0 (no GPU) counts as small.
func UBatch(vramBytes uint64) int {
	switch {
	case vramBytes < 10<<30:
		return 512
	case vramBytes < 20<<30:
		return 1024
	}
	return 2048
}

// UBatchOf is the micro-batch spec starts with: the user's own -ub, else spec.UBatch, else 1024.
func UBatchOf(spec engine.Spec) int {
	var user string
	for i := 0; i < len(spec.Args); i++ {
		a := spec.Args[i]
		if a == "-ub" || a == "--ubatch-size" {
			if i+1 < len(spec.Args) {
				user = spec.Args[i+1]
				i++
			}
			continue
		}
		for _, name := range []string{"-ub=", "--ubatch-size="} {
			if after, ok := strings.CutPrefix(a, name); ok {
				user = after
			}
		}
	}
	if n, err := strconv.Atoi(user); err == nil && n > 0 {
		return n
	}
	if spec.UBatch > 0 {
		return spec.UBatch
	}
	return 1024
}

// The speculative modes, as stored in fit rows.
const (
	ModeOff      = "off"
	ModeNgram    = "ngram"
	ModeMTPNgram = "mtp+ngram"
)

// SpeculativeMode is the mode spec starts with: ModeOff for an embedding spec or Speculative other than "auto";
// ModeMTPNgram for a spec with Shape.MTPLayers > 0 and placement PlaceGPU; else ModeNgram. MTP drafts on the GPU
// only: with weights in RAM its extra layer costs more than it saves (decision 3).
func SpeculativeMode(spec engine.Spec) string {
	switch {
	case spec.Embedding || spec.Speculative != "auto":
		return ModeOff
	case spec.Shape.MTPLayers > 0 && spec.Placement.Kind == engine.PlaceGPU:
		return ModeMTPNgram
	}
	return ModeNgram
}

// OwnSpeculation reports whether the user's args set speculation themselves: --spec-type (with a value, or as
// --spec-type=value) or --spec-default.
func OwnSpeculation(args []string) bool {
	if _, found := lastArg(args, "--spec-type"); found {
		return true
	}
	return slices.Contains(args, "--spec-default")
}

// speculativeArgs are llama-server's flags for mode. MTP drafts 3 tokens with a q8_0 draft cache (decision 3);
// both drafters run together (decision 18).
func speculativeArgs(mode string) []string {
	switch mode {
	case ModeNgram:
		return []string{"--spec-type", "ngram-mod"}
	case ModeMTPNgram:
		return []string{"--spec-type", "draft-mtp,ngram-mod", "--spec-draft-n-max", "3", "-ctkd", "q8_0", "-ctvd", "q8_0"}
	}
	return nil
}

// placementArgs are llama-server's flags for where the weights go.
func placementArgs(p engine.Placement) []string {
	switch p.Kind {
	case engine.PlaceExperts:
		return nil
	case engine.PlaceLayers:
		return []string{"-ngl", strconv.Itoa(p.Layers)}
	case engine.PlaceCPU:
		return []string{"-ngl", "0"}
	default:
		return []string{"-ngl", "all"}
	}
}

// Start's load timeout is the caller's ctx; every output line goes to logOut prefixed with the model id. When a CUDA
// build fails to start or exits before it is healthy (driver trouble, a missing DLL), the load is tried once more on
// the bundled build. Only when that works is the CUDA build kept as Failed, which makes the resolver pick the bundled
// one; when both fail the model is at fault. A timeout or cancel is returned as it is: a slow model must not wait
// through a second timeout.
func (e *Engine) Start(ctx context.Context, spec engine.Spec) (engine.Instance, error) {
	b := e.currentBuild()
	inst, err := e.start(ctx, spec, b.Path)
	if err == nil || b.Kind != "cuda" || b.Retry == "" || ctx.Err() != nil {
		return inst, err
	}
	inst, retryErr := e.start(ctx, spec, b.Retry)
	if retryErr != nil {
		// A cancel must look like one. An older build may only lack a flag core now passes, so the bundled build's error
		// is the one about the model.
		if ctx.Err() != nil || b.Older {
			return nil, retryErr
		}
		return nil, err
	}
	e.mu.Lock()
	e.failed, e.fallback = b.Path, err
	e.mu.Unlock()
	return inst, nil
}

func (e *Engine) start(ctx context.Context, spec engine.Spec, path string) (engine.Instance, error) {
	out := e.logOut
	if out == nil {
		out = io.Discard
	}
	if spec.Embedding {
		return e.runner.Start(ctx, e.command(spec, path), logs.Prefixed(out, spec.Model))
	}
	m := &measurer{}
	if spec.Placement.Kind == engine.PlaceExperts {
		m.layers = max(spec.Shape.Layers, 0)
	}
	cmd := e.command(spec, path)
	cmd.Started = e.trackChat
	inst, err := e.runner.Start(ctx, cmd, io.MultiWriter(m, logs.Prefixed(out, spec.Model)))
	if err != nil {
		return nil, err
	}
	return &measuredInstance{Instance: inst, m: m}, nil
}

// computeAllowance is what llama-server's compute buffers take on top of weights and KV cache.
const computeAllowance int64 = 512 << 20

// Needs estimates the memory spec takes: the weights and projector, a KV cache for the attention layers at the cache
// types CacheTypes gives and a compute allowance that follows the micro-batch, split by the placement. The input tables are in
// RAM in every placement, as llama.cpp keeps its input layer on the CPU. Unknown (zero
// Resources) when the shape or context is missing. It leaves out recurrent state; measurements correct it later.
func (e *Engine) Needs(spec engine.Spec) engine.Resources {
	s := spec.Shape
	if spec.Embedding || spec.Context <= 0 || s.FileBytes == 0 || s.Layers == 0 || s.KVHeads == 0 ||
		s.KeyLen == 0 || s.ValueLen == 0 || s.MaxContext == 0 {
		return engine.Resources{}
	}
	attn := s.AttentionLayers
	if attn <= 0 {
		attn = s.Layers
	}
	k, v, _ := CacheTypes(spec)
	kNum, vNum := cacheNum(k), cacheNum(v)
	// KV cells over all layers: a sliding layer keeps its window plus a micro-batch, padded to 256, never more than
	// the context.
	cells := int64(spec.Context) * int64(attn)
	if s.SlidingWindow > 0 && s.SlidingLayers > 0 {
		window := min(int64(spec.Context), int64(s.SlidingWindow+UBatchOf(spec)))
		cells = int64(spec.Context)*int64(attn-s.SlidingLayers) + int64(s.SlidingLayers)*((window+255)/256*256)
	}
	kv := cells * int64(s.KVHeads) * (int64(s.KeyLen)*kNum + int64(s.ValueLen)*vNum) / 32
	if SpeculativeMode(spec) == ModeMTPNgram {
		// draft-mtp keeps its own KV cache for the MTP layers, at the draft cache types; ngram-mod takes no memory.
		kd := cacheNum(argValue(spec.Args, "-ctkd", "--cache-type-k-draft", "--spec-draft-type-k"))
		vd := cacheNum(argValue(spec.Args, "-ctvd", "--cache-type-v-draft", "--spec-draft-type-v"))
		kv += int64(spec.Context) * int64(s.MTPLayers) * int64(s.KVHeads) * (int64(s.KeyLen)*kd + int64(s.ValueLen)*vd) / 32
	}
	// The compute buffers grow with the micro-batch (decision 49); computeAllowance is the size at 1024.
	fixed := s.ProjectorBytes + kv + computeAllowance*int64(UBatchOf(spec))/1024
	r := engine.Resources{Known: true, Source: "estimate"}
	layered := s.FileBytes - s.InputBytes
	switch spec.Placement.Kind {
	case engine.PlaceExperts:
		r.VRAMBytes, r.RAMBytes = layered-s.ExpertBytes+fixed, s.ExpertBytes+s.InputBytes
	case engine.PlaceLayers:
		n := int64(min(max(spec.Placement.Layers, 0), s.Layers))
		onGPU := layered * n / int64(s.Layers)
		r.VRAMBytes, r.RAMBytes = onGPU+fixed, s.FileBytes-onGPU
	case engine.PlaceCPU:
		r.RAMBytes = s.FileBytes + fixed
	default:
		r.VRAMBytes, r.RAMBytes = layered+fixed, s.InputBytes
	}
	return r
}

// cacheNum is a cache type's bytes per 32 values over 1 (f16 = 64); an unknown type counts as f16.
func cacheNum(t string) int64 {
	switch t {
	case "q8_0":
		return 34
	case "q4_0":
		return 18
	}
	return 64
}

// CacheTypes are the KV cache types spec's server runs with: the user's last -ctk/-ctv in spec.Args, else
// spec.CacheK/CacheV, else q8_0. fromArgs is true when the args name either flag, so the user chose the cache.
func CacheTypes(spec engine.Spec) (k, v string, fromArgs bool) {
	k, kSet := lastArg(spec.Args, "-ctk", "--cache-type-k")
	v, vSet := lastArg(spec.Args, "-ctv", "--cache-type-v")
	if !kSet {
		k = orQ8(spec.CacheK)
	}
	if !vSet {
		v = orQ8(spec.CacheV)
	}
	return k, v, kSet || vSet
}

func orQ8(t string) string {
	if t == "" {
		return "q8_0"
	}
	return t
}

// argValue is the value of the last occurrence of any of the flag's names, as "-f v" or "-f=v"; q8_0 (core's
// default) when absent.
func argValue(args []string, names ...string) string {
	v, _ := lastArg(args, names...)
	return orQ8(v)
}

// lastArg is the value of the last occurrence of any of the flag's names, as "-f v" or "-f=v", and whether one was
// found. A flag at the end with no value is ignored.
func lastArg(args []string, names ...string) (string, bool) {
	v, found := "", false
	for i := 0; i < len(args); i++ {
		a := args[i]
		for _, name := range names {
			if a == name {
				if i+1 < len(args) {
					v, found = args[i+1], true
					i++
				}
				break
			}
			if after, ok := strings.CutPrefix(a, name+"="); ok {
				v, found = after, true
				break
			}
		}
	}
	return v, found
}

func (e *Engine) Check(context.Context) seam.Health {
	p := e.currentBuild().Path
	if p == "" {
		return seam.Health{Reason: "No llama-server.exe found."}
	}
	if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
		return seam.Health{Reason: fmt.Sprintf("No llama-server.exe found at %s.", p)}
	}
	return seam.Health{OK: true}
}
