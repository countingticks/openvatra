package fit

import (
	"regexp"
	"sort"
	"strconv"

	"github.com/countingticks/openvatra/core/internal/engine"
	"github.com/countingticks/openvatra/core/internal/hw"
)

// Speed labels, as the UI receives them.
const (
	SpeedFast    = "fast"
	SpeedUsable  = "usable"
	SpeedSlow    = "slow"
	SpeedUnknown = "unknown"
)

// Where a token rate is fast enough to read along with, and where it is still usable (decision 6).
const (
	FastTokensPerSecond   = 25.0
	UsableTokensPerSecond = 8.0
)

// The share of a memory's bandwidth a model reaches; tuned on the benchmark fixture of the speed tests.
const (
	gpuEfficiency = 0.7
	ramEfficiency = 0.6
)

// SpeedLabel names a token rate.
func SpeedLabel(tokensPerSecond float64) string {
	switch {
	case tokensPerSecond >= FastTokensPerSecond:
		return SpeedFast
	case tokensPerSecond >= UsableTokensPerSecond:
		return SpeedUsable
	case tokensPerSecond > 0:
		return SpeedSlow
	}
	return SpeedUnknown
}

// tokensPerSecond turns the bytes each token reads from the GPU's and from RAM's memory into a rate: every token
// reads them once, so the time is bytes over the bandwidth that gets reached. 0 when a part has no bandwidth.
func tokensPerSecond(gpuBytes, ramBytes float64, r hw.Report) float64 {
	var seconds float64
	if gpuBytes > 0 {
		if r.GPU == nil || r.GPU.Bandwidth == 0 {
			return 0
		}
		seconds += gpuBytes / (float64(r.GPU.Bandwidth) * gpuEfficiency)
	}
	if ramBytes > 0 {
		if r.RAMBandwidth == 0 {
			return 0
		}
		seconds += ramBytes / (float64(r.RAMBandwidth) * ramEfficiency)
	}
	if seconds <= 0 {
		return 0
	}
	return 1 / seconds
}

// Speed is the plain generation speed of shape loaded as c on r; 0 = not known.
func Speed(shape engine.Shape, c Choice, r hw.Report) float64 {
	if c.Fit == FitUnknown || shape.FileBytes <= 0 || shape.Layers == 0 {
		return 0
	}
	if shape.ExpertBytes > 0 && (shape.ExpertCount == 0 || shape.ExpertsUsed == 0) {
		return 0
	}
	// The input tables are looked up, not read whole, and the projector is not in FileBytes.
	dense := float64(shape.FileBytes - shape.InputBytes - shape.ExpertBytes)
	experts := 0.0
	if shape.ExpertBytes > 0 {
		experts = float64(shape.ExpertBytes) * float64(shape.ExpertsUsed) / float64(shape.ExpertCount)
	}
	if dense+experts <= 0 {
		return 0
	}
	switch c.Placement {
	case PlaceCPU:
		return tokensPerSecond(0, dense+experts, r)
	case PlaceLayers:
		share := clamp(float64(c.Layers)/float64(shape.Layers), 0, 1)
		return tokensPerSecond((dense+experts)*share, (dense+experts)*(1-share), r)
	case PlaceExperts:
		var onGPU float64
		if c.GPUExpertLayers > 0 && c.ExpertLayers > 0 {
			onGPU = float64(c.GPUExpertLayers) / float64(c.ExpertLayers)
		} else if shape.ExpertBytes > 0 {
			// The share spreadExperts left in RAM.
			onGPU = 1 - clamp(float64(c.RAMBytes-shape.InputBytes)/float64(shape.ExpertBytes), 0, 1)
		}
		return tokensPerSecond(dense+experts*onGPU, experts*(1-onGPU), r)
	}
	return tokensPerSecond(dense+experts, 0, r)
}

func clamp(v, lo, hi float64) float64 { return min(max(v, lo), hi) }

var paramsRE = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)b[-_ ]a(\d+(?:\.\d+)?)b`)

// ParseParams reads "<total>B-A<active>B" (separator -, _ or space, any case); ok only when active < total.
func ParseParams(name string) (total, active float64, ok bool) {
	for _, m := range paramsRE.FindAllStringSubmatch(name, -1) {
		t, err1 := strconv.ParseFloat(m[1], 64)
		a, err2 := strconv.ParseFloat(m[2], 64)
		if err1 == nil && err2 == nil && a > 0 && a < t {
			return t, a, true
		}
	}
	return 0, 0, false
}

// SpeedForFile estimates a model not yet downloaded from its size; the first name ParseParams accepts makes it a
// mixture of experts, none a dense model (decisions 9, 27). 0 = not known.
func SpeedForFile(fileBytes int64, r hw.Report, names ...string) float64 {
	if fileBytes <= 0 {
		return 0
	}
	size := float64(fileBytes)
	budget := 0.0
	if r.GPU != nil {
		budget = max(float64(r.GPU.TotalBytes)*0.9-1.5*(1<<30), 0)
	}
	for _, n := range names {
		total, active, ok := ParseParams(n)
		if !ok {
			continue
		}
		read := size * active / total
		half := read / 2
		if budget < half {
			// Not even the always-read half fits: the GPU holds the same share of everything.
			share := min(1, budget/size)
			return tokensPerSecond(read*share, read*(1-share), r)
		}
		rest := clamp((budget-half)/(size-half), 0, 1)
		return tokensPerSecond(half+half*rest, half*(1-rest), r)
	}
	share := min(1, budget/size)
	return tokensPerSecond(size*share, size*(1-share), r)
}

// Sample pairs a speed measured on this PC with what the estimate said for it.
type Sample struct{ Plain, Estimate float64 }

// Correction is the median of Plain ÷ Estimate over samples with both > 0, clamped to 0.5–2; 1 when none.
func Correction(samples []Sample) float64 {
	var ratios []float64
	for _, s := range samples {
		if s.Plain > 0 && s.Estimate > 0 {
			ratios = append(ratios, s.Plain/s.Estimate)
		}
	}
	if len(ratios) == 0 {
		return 1
	}
	sort.Float64s(ratios)
	mid := len(ratios) / 2
	median := ratios[mid]
	if len(ratios)%2 == 0 {
		median = (ratios[mid-1] + ratios[mid]) / 2
	}
	return clamp(median, 0.5, 2)
}

// WithSpeed fills Speed, SpeedSource and, for an estimate, TokensPerSecond.
func WithSpeed(c Choice, shape engine.Shape, r hw.Report, correction float64) Choice {
	if correction <= 0 {
		correction = 1
	}
	c.Speed, c.SpeedSource = SpeedUnknown, SpeedSourceUnknown
	if c.Fit == FitUnknown {
		return c
	}
	if c.TokensPerSecond > 0 {
		c.Speed, c.SpeedSource = SpeedLabel(c.TokensPerSecond), SpeedSourceMeasured
		return c
	}
	if est := Speed(shape, c, r) * correction; est > 0 {
		c.TokensPerSecond, c.Speed, c.SpeedSource = est, SpeedLabel(est), SpeedSourceEstimate
	}
	return c
}

// How a Choice's speed is known.
const (
	SpeedSourceEstimate = "estimate"
	SpeedSourceMeasured = "measured"
	SpeedSourceUnknown  = "unknown"
)
