// Package fit picks the context size and placement a model loads with from its shape and the hardware, and says
// whether a choice the user made fits. It estimates through the engine's Needs and decides nothing about starting.
package fit

import (
	"github.com/countingticks/openvatra/core/internal/engine"
	"github.com/countingticks/openvatra/core/internal/hw"
)

// The fit labels: the catalog's three, plus unknown when there is nothing to estimate from.
const (
	FitFits    = "fits"
	FitSlower  = "slower"
	FitTooBig  = "tooBig"
	FitUnknown = "unknown"
)

// The placements a choice can have; auto is only ever an input.
const (
	PlaceAuto    = "auto"
	PlaceGPU     = "gpu"
	PlaceExperts = "experts"
	PlaceLayers  = "layers"
	PlaceCPU     = "cpu"
)

// DefaultContext is what a model loads with when nothing is known about it.
const DefaultContext = 16384

// Steps are the context sizes auto tries, smallest first, each capped at the model's maximum.
var Steps = []int{8192, 16384, 32768, 65536, 131072, 262144}

// expertsCap is the largest context auto gives an experts placement (decision 43 Q4): a bigger one is the user's to type.
const expertsCap = 65536

// Needs is the engine's estimate of what a spec takes.
type Needs func(engine.Spec) engine.Resources

// Choice is a context size and placement with what it costs and how well it fits.
type Choice struct {
	Context   int    `json:"context"`
	Placement string `json:"placement" enum:"gpu,experts,layers,cpu"`
	Layers    int    `json:"layers,omitempty"`
	Fit       string `json:"fit" enum:"fits,slower,tooBig,unknown"`
	VRAMBytes int64  `json:"vramBytes"`
	RAMBytes  int64  `json:"ramBytes"`
	Source    string `json:"source" enum:"estimate,measured,unknown"`
	Capped    bool   `json:"capped"` // the number asked for was above the model's maximum
	// GPUExpertLayers of ExpertLayers (the model's layers) kept their experts on the GPU: measured, experts only.
	GPUExpertLayers int `json:"gpuExpertLayers,omitempty"`
	ExpertLayers    int `json:"expertLayers,omitempty"`
	// TokensPerSecond is how fast answers came on this size and placement; 0 = not known.
	TokensPerSecond float64 `json:"tokensPerSecond"`
	// SpeculativeOff: Faster answers is on Auto, but the model loads without it: it was slower on this PC.
	SpeculativeOff bool `json:"speculativeOff,omitempty"`
	// CacheK and CacheV are the KV cache types the choice runs with, as llama-server spells them.
	CacheK string `json:"cacheK,omitempty"`
	CacheV string `json:"cacheV,omitempty"`
}

// CachePair is a KV cache's key and value types, as llama-server spells them.
type CachePair struct{ K, V string }

// Pairs are the cache pairs fit tries for the GPU, largest first. mixed allows q8_0 keys with q4_0 values, which
// only some builds can run (decision 51).
func Pairs(mixed bool) []CachePair {
	if mixed {
		return []CachePair{{"q8_0", "q8_0"}, {"q8_0", "q4_0"}, {"q4_0", "q4_0"}}
	}
	return []CachePair{{"q8_0", "q8_0"}, {"q4_0", "q4_0"}}
}

// PlacementName is the inverse of Choice.Spec.
func PlacementName(p engine.Placement) string {
	switch p.Kind {
	case engine.PlaceExperts:
		return PlaceExperts
	case engine.PlaceLayers:
		return PlaceLayers
	case engine.PlaceCPU:
		return PlaceCPU
	}
	return PlaceGPU
}

// Spec is the engine placement of the choice.
func (c Choice) Spec() engine.Placement {
	switch c.Placement {
	case PlaceExperts:
		return engine.Placement{Kind: engine.PlaceExperts}
	case PlaceLayers:
		return engine.Placement{Kind: engine.PlaceLayers, Layers: c.Layers}
	case PlaceCPU:
		return engine.Placement{Kind: engine.PlaceCPU}
	}
	return engine.Placement{Kind: engine.PlaceGPU}
}

// MoE says the model is a mixture of experts whose expert weights can sit in RAM.
func MoE(shape engine.Shape) bool { return shape.ExpertBytes > 0 }

// Auto chooses both the context size and the placement.
func Auto(shape engine.Shape, r hw.Report, needs Needs, pairs []CachePair, headroom int64) Choice {
	return Check(shape, r, needs, 0, PlaceAuto, pairs, headroom)
}

// Check chooses what the user left open. context 0 is auto; placement "" or "auto" is auto. pairs are the KV cache
// pairs the gpu placement may step through before a model leaves the GPU (decision 47); nil or empty is q8_0/q8_0
// only. Every other placement uses pairs[0]. headroom is the VRAM in bytes a plan leaves free (vramHeadroomMiB).
func Check(shape engine.Shape, r hw.Report, needs Needs, context int, placement string, pairs []CachePair,
	headroom int64,
) Choice {
	if len(pairs) == 0 {
		pairs = []CachePair{{"q8_0", "q8_0"}}
	}
	f := fitter{shape: shape, r: r, needs: needs, pairs: pairs, pair: pairs[0], headroom: headroom}
	if placement == "" {
		placement = PlaceAuto
	}
	if placement == PlaceExperts && !MoE(shape) {
		placement = PlaceGPU
	}

	capped := false
	if shape.MaxContext > 0 && context > shape.MaxContext {
		context, capped = shape.MaxContext, true
	}

	if !f.known() {
		return f.unknown(context, placement, capped)
	}
	var c Choice
	switch {
	case context == 0 && placement == PlaceAuto:
		c = f.autoBoth()
	case context == 0:
		c = f.autoContext(placement)
	case placement == PlaceAuto:
		c = f.autoPlacement(context)
	case placement == PlaceGPU:
		c, _ = f.gpuAt(context)
	default:
		c = f.eval(context, placement)
	}
	c.Capped = capped
	return c
}

// Loaded is the choice a running server has: the size, placement, cache pair and shape it was started with, at what
// needs says it takes. It is labelled by the rule it was planned with, on an empty card: what other programs hold never
// makes it too big (decision 76), and neither does the 90% rule when a live reading planned it above that. A measured
// experts row stays as it is, since it is what the server really took.
func Loaded(spec engine.Spec, r hw.Report, needs Needs, headroom int64) Choice {
	if r.GPU != nil && r.GPU.Live {
		gpu := *r.GPU
		gpu.FreeBytes, gpu.OwnBytes = gpu.TotalBytes, 0
		r.GPU = &gpu
	}
	pair := CachePair{spec.CacheK, spec.CacheV}
	f := fitter{shape: spec.Shape, r: r, needs: needs, pairs: []CachePair{pair}, pair: pair, running: true, headroom: headroom}
	placement, layers := PlacementName(spec.Placement), 0
	if placement == PlaceLayers {
		layers = spec.Placement.Layers
	}
	if !f.known() {
		return Choice{Context: spec.Context, Placement: placement, Layers: layers, Fit: FitUnknown, Source: "unknown",
			CacheK: pair.K, CacheV: pair.V}
	}
	return f.build(spec.Context, placement, layers)
}

type fitter struct {
	shape    engine.Shape
	r        hw.Report
	needs    Needs
	pairs    []CachePair // the gpu placement's steps, never empty
	pair     CachePair   // the pair every spec is built with
	headroom int64       // the VRAM left free, in bytes
	// running: the choice is a running server's, so its measurement is true whatever the budget.
	running bool
}

// at is f building its specs with pair p.
func (f fitter) at(p CachePair) fitter {
	f.pair = p
	return f
}

// spec is what f asks needs about: the shape at context and placement, with f's cache pair.
func (f fitter) spec(context int, p engine.Placement) engine.Spec {
	return engine.Spec{Shape: f.shape, Context: context, Placement: p, CacheK: f.pair.K, CacheV: f.pair.V}
}

// known: there is an estimate and something to compare it with.
func (f fitter) known() bool {
	probe := f.needs(f.spec(Steps[0], engine.Placement{Kind: engine.PlaceGPU}))
	return probe.Known && (f.r.GPU != nil || f.r.RAMBytes > 0)
}

// unknown loads the way core always did: the user's numbers, else 16384 on the GPU.
func (f fitter) unknown(context int, placement string, capped bool) Choice {
	if context == 0 {
		context = DefaultContext
		if f.shape.MaxContext > 0 && context > f.shape.MaxContext {
			context = f.shape.MaxContext
		}
	}
	if placement == PlaceAuto && MoE(f.shape) {
		placement = PlaceExperts
	}
	if placement != PlaceCPU && placement != PlaceExperts {
		placement = PlaceGPU // layers can't be counted without the estimate, auto has nothing to go on
	}
	return Choice{Context: context, Placement: placement, Fit: FitUnknown, Source: "unknown", Capped: capped,
		CacheK: f.pair.K, CacheV: f.pair.V}
}

// steps are the context sizes to try for this model.
func (f fitter) steps() []int {
	var out []int
	for _, s := range Steps {
		if m := f.shape.MaxContext; m > 0 && s > m {
			s = m
		}
		if len(out) == 0 || out[len(out)-1] != s {
			out = append(out, s)
		}
	}
	return out
}

// live: the report knows what is free now, other programs included.
func (f fitter) live() bool { return f.r.GPU != nil && f.r.GPU.Live }

// budget is the VRAM a model may take. On a live reading it is what is available less the headroom, with no 90% rule on
// top: free already leaves out what the desktop uses (decision 77). Else it is 90% of the GPU or the GPU less the
// headroom, whichever is less; 0 without a GPU.
func (f fitter) budget() int64 {
	switch {
	case f.r.GPU == nil:
		return 0
	case f.live():
		return max(int64(f.r.GPU.AvailableBytes())-f.headroom, 0)
	}
	total := int64(f.r.GPU.TotalBytes)
	return max(min(total*9/10, total-f.headroom), 0)
}

// label: fits is VRAM within the budget and nothing in RAM but the input tables llama.cpp always keeps there; slower
// also lets RAM take up to 80% of the total.
func (f fitter) label(res engine.Resources) string {
	inVRAM := res.VRAMBytes <= f.budget()
	switch {
	case inVRAM && res.RAMBytes <= f.shape.InputBytes && f.r.GPU != nil:
		return FitFits
	case inVRAM && res.RAMBytes*5 <= int64(f.r.RAMBytes)*4:
		return FitSlower
	}
	return FitTooBig
}

func fitsWell(c Choice) bool { return c.Fit == FitFits || c.Fit == FitSlower }

// eval is one context size with one placement; layers gets the most layers that fit.
func (f fitter) eval(context int, placement string) Choice {
	layers := 0
	if placement == PlaceLayers {
		layers = f.layersThatFit(context)
	}
	return f.build(context, placement, layers)
}

func (f fitter) build(context int, placement string, layers int) Choice {
	p := Choice{Placement: placement, Layers: layers}.Spec()
	res := f.needs(f.spec(context, p))
	fit, tooBig := "", false
	if placement == PlaceExperts {
		switch res.Source {
		case "estimate":
			res, tooBig = f.spreadExperts(res)
		case "measured":
			if !f.running {
				res = f.moveExperts(res)
			}
		}
	}
	if fit = f.label(res); tooBig {
		fit = FitTooBig
	}
	c := Choice{
		Context: context, Placement: placement, Layers: layers, Fit: fit,
		VRAMBytes: res.VRAMBytes, RAMBytes: res.RAMBytes, Source: res.Source,
		TokensPerSecond: res.TokensPerSecond, SpeculativeOff: res.SpeculationSlower, CacheK: f.pair.K, CacheV: f.pair.V,
	}
	if placement == PlaceExperts && res.GPUExpertLayers > 0 {
		c.GPUExpertLayers, c.ExpertLayers = res.GPUExpertLayers, f.shape.Layers
	}
	return c
}

// spreadExperts mimics llama.cpp's fit for an estimate: the answer's VRAM is everything but the experts and its RAM
// the experts; as many experts as the budget has room for move to the GPU: a live budget has the headroom off
// already, else the experts get 90% of the card less the headroom. tooBig says even the rest does not fit, or there
// is no GPU.
func (f fitter) spreadExperts(res engine.Resources) (engine.Resources, bool) {
	base, experts := res.VRAMBytes, res.RAMBytes-f.shape.InputBytes
	budget := f.budget()
	if !f.live() && f.r.GPU != nil {
		budget = max(int64(f.r.GPU.TotalBytes)*9/10-f.headroom, 0)
	}
	if f.r.GPU == nil || base > budget {
		return res, true
	}
	moved := min(experts, budget-base)
	res.VRAMBytes, res.RAMBytes = base+moved, experts-moved+f.shape.InputBytes
	return res, false
}

// moveExperts makes a measured experts row fit a live budget it is above: llama.cpp filled the memory free back then,
// and with less free now it keeps fewer experts on the GPU. The result is an estimate again. A row within the budget,
// or one whose GPU experts don't make up the excess, stays as it is.
func (f fitter) moveExperts(res engine.Resources) engine.Resources {
	excess := res.VRAMBytes - f.budget()
	if !f.live() || excess <= 0 || f.shape.Layers <= 0 {
		return res
	}
	if onGPU := f.shape.ExpertBytes * int64(res.GPUExpertLayers) / int64(f.shape.Layers); excess > onGPU {
		return res
	}
	res.VRAMBytes -= excess
	res.RAMBytes += excess
	res.Source, res.TokensPerSecond, res.GPUExpertLayers = "estimate", 0, 0
	return res
}

// layersThatFit is the most layers (below all of them) whose VRAM need stays within the budget; 0 without a GPU.
func (f fitter) layersThatFit(context int) int {
	if f.r.GPU == nil {
		return 0
	}
	for n := f.shape.Layers - 1; n > 0; n-- {
		res := f.needs(f.spec(context, engine.Placement{Kind: engine.PlaceLayers, Layers: n}))
		if res.VRAMBytes <= f.budget() {
			return n
		}
	}
	return 0
}

// offload is layers with the most that fit, or cpu when none do.
func (f fitter) offload(context int) Choice {
	c := f.eval(context, PlaceLayers)
	if c.Layers == 0 {
		return f.build(context, PlaceCPU, 0)
	}
	return c
}

// largest is the biggest step whose choice for placement fits.
func (f fitter) largest(placement string) (Choice, bool) {
	steps := f.steps()
	for i := len(steps) - 1; i >= 0; i-- {
		if c := f.eval(steps[i], placement); fitsWell(c) {
			return c, true
		}
	}
	return Choice{}, false
}

// largestOnGPU is the gpu placement's largest fitting step at the first cache pair that has one: a smaller context
// at a bigger cache beats a larger one at a smaller cache (decision 47).
func (f fitter) largestOnGPU() (Choice, bool) {
	for _, p := range f.pairs {
		if c, ok := f.at(p).largest(PlaceGPU); ok {
			return c, true
		}
	}
	return Choice{}, false
}

// gpuAt is the gpu placement at context with the first cache pair that fits; at pairs[0], too big, when none does.
func (f fitter) gpuAt(context int) (Choice, bool) {
	for _, p := range f.pairs {
		if c := f.at(p).eval(context, PlaceGPU); fitsWell(c) {
			return c, true
		}
	}
	return f.eval(context, PlaceGPU), false
}

// autoBoth is decision 2, and decision 44 for a mixture of experts.
func (f fitter) autoBoth() Choice {
	if MoE(f.shape) && f.r.GPU != nil {
		return f.autoExperts()
	}
	if a, ok := f.largestOnGPU(); ok {
		return a
	}
	return f.offload(f.steps()[0])
}

// autoExperts is experts at the larger of the biggest step the whole model fits at and the biggest step up to
// expertsCap its experts can split at; the smallest step, too big, when neither exists. Experts always use pairs[0];
// a whole model that fits the GPU only at a smaller cache stays on the GPU at that cache when the experts don't give
// a larger step.
func (f fitter) autoExperts() Choice {
	best := 0
	gpu, onGPU := f.largestOnGPU()
	if onGPU {
		best = gpu.Context
	}
	steps := f.steps()
	for i := len(steps) - 1; i >= 0; i-- {
		if steps[i] <= expertsCap && steps[i] > best && fitsWell(f.eval(steps[i], PlaceExperts)) {
			return f.eval(steps[i], PlaceExperts)
		}
	}
	if onGPU && (CachePair{gpu.CacheK, gpu.CacheV}) != f.pair {
		return gpu
	}
	if best == 0 {
		best = steps[0]
	}
	return f.eval(best, PlaceExperts)
}

// autoContext is decision 24: the largest step that fits the placement, else the smallest, too big. The gpu
// placement steps the cache down first.
func (f fitter) autoContext(placement string) Choice {
	if placement == PlaceExperts && f.r.GPU != nil {
		// The user chose experts: with smaller pairs left, autoExperts could answer with the gpu placement instead.
		f.pairs = f.pairs[:1]
		return f.autoExperts()
	}
	if placement == PlaceGPU {
		if c, ok := f.largestOnGPU(); ok {
			return c
		}
	} else if c, ok := f.largest(placement); ok {
		return c
	}
	return f.eval(f.steps()[0], placement)
}

// autoPlacement: a mixture of experts on a GPU splits its experts at the user's size, whatever it costs; a dense
// model takes the GPU at the first cache pair that fits, else the offload.
func (f fitter) autoPlacement(context int) Choice {
	if MoE(f.shape) && f.r.GPU != nil {
		return f.eval(context, PlaceExperts)
	}
	if c, ok := f.gpuAt(context); ok {
		return c
	}
	return f.offload(context)
}
