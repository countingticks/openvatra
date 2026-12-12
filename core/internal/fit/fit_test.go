package fit

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/countingticks/openvatra/core/internal/engine"
	"github.com/countingticks/openvatra/core/internal/engine/llamaserver"
	"github.com/countingticks/openvatra/core/internal/hw"
)

const gib = 1 << 30

// headroom is the default VRAM headroom, in bytes: what the engine leaves in an experts placement.
const headroom = int64(llamaserver.FitMarginMiB) << 20

var needs Needs = llamaserver.New(nil, nil).Needs

// machine is a PC with a GPU of gpuGiB (none when 0) and ramGiB of RAM.
func machine(gpuGiB, ramGiB uint64) hw.Report {
	r := hw.Report{RAMBytes: ramGiB * gib}
	if gpuGiB > 0 {
		r.GPU = &hw.GPU{TotalBytes: gpuGiB * gib}
	}
	return r
}

// live is a PC whose GPU of totalGiB has freeGiB free now and ownGiB held by core's own chat server.
func live(totalGiB, freeGiB, ownGiB, ramGiB float64) hw.Report {
	bytes := func(g float64) uint64 { return uint64(g * gib) }
	return hw.Report{RAMBytes: bytes(ramGiB),
		GPU: &hw.GPU{TotalBytes: bytes(totalGiB), FreeBytes: bytes(freeGiB), OwnBytes: bytes(ownGiB), Live: true}}
}

var (
	// like Qwen3.6 35B A3B
	moe = engine.Shape{
		FileBytes: 21 * gib, ExpertBytes: 19*gib + gib/2, Layers: 40, KVHeads: 2, KeyLen: 256, ValueLen: 256, MaxContext: 262144,
	}
	// the same with the attention layers of a hybrid model: only 10 of 40 keep a KV cache
	qwen = engine.Shape{
		FileBytes: 21 * gib, ExpertBytes: 19*gib + gib/2, Layers: 40, AttentionLayers: 10, KVHeads: 2, KeyLen: 256, ValueLen: 256,
		MaxContext: 262144,
	}
	// experts fit at 32K but not at 64K: the KV cache alone is 10 GiB there
	heavyKV = engine.Shape{
		FileBytes: 21 * gib, ExpertBytes: 19*gib + gib/2, Layers: 40, KVHeads: 8, KeyLen: 256, ValueLen: 256, MaxContext: 262144,
	}
	// a small MoE whose whole model fits a 12 GiB GPU up to 128K tokens, not 256K
	gpuUpTo128K = engine.Shape{
		FileBytes: 3 * gib, ExpertBytes: 2 * gib, Layers: 40, AttentionLayers: 20, KVHeads: 8, KeyLen: 128, ValueLen: 128, MaxContext: 262144,
	}
	// a 4B model
	small = engine.Shape{FileBytes: 5 * gib / 2, Layers: 36, KVHeads: 8, KeyLen: 128, ValueLen: 128, MaxContext: 262144}
	// a model that does not fit 12 GiB of VRAM
	big = engine.Shape{FileBytes: 20 * gib, Layers: 40, KVHeads: 8, KeyLen: 128, ValueLen: 128, MaxContext: 32768}
	// at 8192 on a 12 GiB GPU (11.60 GB budget): ≈ 12.6 GB at q8_0/q8_0, ≈ 11.54 GB at q8_0/q4_0, ≈ 10.47 GB at q4_0/q4_0
	kvHeavy = engine.Shape{FileBytes: 7 * gib, Layers: 32, KVHeads: 32, KeyLen: 256, ValueLen: 256, MaxContext: 8192}
)

func TestKVStepping(t *testing.T) {
	q8 := CachePair{"q8_0", "q8_0"}
	mixed := CachePair{"q8_0", "q4_0"}
	q4 := CachePair{"q4_0", "q4_0"}
	tests := []struct {
		name      string
		shape     engine.Shape
		context   int
		placement string
		pairs     []CachePair
		want      Choice // Context, Placement, Fit and the pair are compared
	}{
		{"mixed pairs keep a kv-heavy model on the gpu at q8_0/q4_0", kvHeavy, 0, PlaceAuto, Pairs(true),
			Choice{Context: 8192, Placement: PlaceGPU, Fit: FitFits, CacheK: mixed.K, CacheV: mixed.V}},
		{"without the mixed pair it steps to q4_0/q4_0", kvHeavy, 0, PlaceAuto, Pairs(false),
			Choice{Context: 8192, Placement: PlaceGPU, Fit: FitFits, CacheK: q4.K, CacheV: q4.V}},
		{"no pairs: today's offload at q8_0/q8_0", kvHeavy, 0, PlaceAuto, nil,
			Choice{Context: 8192, Placement: PlaceLayers, Fit: FitSlower, CacheK: q8.K, CacheV: q8.V}},
		{"a smaller q8_0 context beats a larger q4_0 one", small, 0, PlaceAuto, Pairs(true),
			Choice{Context: 65536, Placement: PlaceGPU, Fit: FitFits, CacheK: q8.K, CacheV: q8.V}},
		{"a model that fits at no pair offloads at q8_0/q8_0", big, 0, PlaceAuto, Pairs(true),
			Choice{Context: 8192, Placement: PlaceLayers, Fit: FitSlower, CacheK: q8.K, CacheV: q8.V}},
		{"a fixed gpu placement steps", kvHeavy, 8192, PlaceGPU, Pairs(true),
			Choice{Context: 8192, Placement: PlaceGPU, Fit: FitFits, CacheK: mixed.K, CacheV: mixed.V}},
		{"a fixed layers placement does not step", kvHeavy, 8192, PlaceLayers, Pairs(true),
			Choice{Context: 8192, Placement: PlaceLayers, Fit: FitSlower, CacheK: q8.K, CacheV: q8.V}},
		{"a fixed size with auto placement steps the gpu", kvHeavy, 8192, PlaceAuto, Pairs(false),
			Choice{Context: 8192, Placement: PlaceGPU, Fit: FitFits, CacheK: q4.K, CacheV: q4.V}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Check(tt.shape, machine(12, 64), needs, tt.context, tt.placement, tt.pairs, headroom)
			if got.Context != tt.want.Context || got.Placement != tt.want.Placement || got.Fit != tt.want.Fit ||
				got.CacheK != tt.want.CacheK || got.CacheV != tt.want.CacheV {
				t.Fatalf("choice = %+v, want %+v", got, tt.want)
			}
		})
	}
	// kvHeavy as a MoE: the whole model fits the GPU only at a smaller pair, and 8192 is its only step.
	kvHeavyMoE := kvHeavy
	kvHeavyMoE.ExpertBytes = 4 * gib
	t.Run("a MoE that fits whole only at a smaller pair takes the gpu", func(t *testing.T) {
		got := Check(kvHeavyMoE, machine(12, 64), needs, 0, PlaceAuto, Pairs(true), headroom)
		if got.Context != 8192 || got.Placement != PlaceGPU || got.Fit != FitFits || got.CacheK != mixed.K || got.CacheV != mixed.V {
			t.Fatalf("choice = %+v, want gpu at 8192 with %+v", got, mixed)
		}
	})
	t.Run("a chosen experts placement never steps", func(t *testing.T) {
		got := Check(kvHeavyMoE, machine(12, 64), needs, 0, PlaceExperts, Pairs(true), headroom)
		want := Check(kvHeavyMoE, machine(12, 64), needs, 0, PlaceExperts, nil, headroom)
		if got != want || got.Placement != PlaceExperts || got.CacheK != q8.K || got.CacheV != q8.V {
			t.Fatalf("choice = %+v, want %+v: experts with %+v", got, want, q8)
		}
	})
	t.Run("a MoE keeps today's choice", func(t *testing.T) {
		if got, want := Auto(gpuUpTo128K, machine(12, 32), needs, Pairs(true), headroom), Auto(gpuUpTo128K, machine(12, 32), needs, nil, headroom); got != want {
			t.Fatalf("choice = %+v, want %+v", got, want)
		}
	})
}

func TestChoiceKeepsSpeculativeOffOutOfJSONUntilSet(t *testing.T) {
	b, err := json.Marshal(Choice{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "speculativeOff") {
		t.Fatalf("json = %s, want no speculativeOff", b)
	}
}

func TestChoiceShowsTheCachePair(t *testing.T) {
	b, err := json.Marshal(Choice{CacheK: "q8_0", CacheV: "q4_0"})
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); !strings.Contains(s, `"cacheK":"q8_0"`) || !strings.Contains(s, `"cacheV":"q4_0"`) {
		t.Fatalf("json = %s, want the cache pair", s)
	}
	b, err = json.Marshal(Choice{})
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); strings.Contains(s, "cacheK") || strings.Contains(s, "cacheV") {
		t.Fatalf("json = %s, want no cache pair", s)
	}
}

func TestChoose(t *testing.T) {
	tests := []struct {
		name      string
		shape     engine.Shape
		hw        hw.Report
		context   int
		placement string
		want      Choice // only the fields set here are compared; Layers is checked by layersBetween
		layers    bool   // Layers must be between 1 and the model's layers - 1
	}{
		{"the owner's case: experts at 64K", qwen, machine(12, 32), 0, "auto", Choice{Context: 65536, Placement: PlaceExperts, Fit: FitSlower}, false},
		{"a MoE that fits whole", engine.Shape{FileBytes: 3 * gib, ExpertBytes: 2 * gib, Layers: 24, AttentionLayers: 6, KVHeads: 2, KeyLen: 128, ValueLen: 128, MaxContext: 262144},
			machine(12, 32), 0, "auto", Choice{Context: 262144, Placement: PlaceExperts, Fit: FitFits}, false},
		{"a MoE whose experts fit only below 64K picks the largest that does", heavyKV, machine(12, 64), 0, "auto", Choice{Context: 32768, Placement: PlaceExperts, Fit: FitSlower}, false},
		{"auto context with experts stops at 64K when the gpu does not fit above", qwen, machine(12, 64), 0, "experts", Choice{Context: 65536, Placement: PlaceExperts, Fit: FitSlower}, false},
		{"auto goes above 64K when the gpu fits there", gpuUpTo128K, machine(12, 32), 0, "auto", Choice{Context: 131072, Placement: PlaceExperts, Fit: FitFits}, false},
		{"auto context with experts goes above 64K when the gpu fits there", gpuUpTo128K, machine(12, 32), 0, "experts", Choice{Context: 131072, Placement: PlaceExperts, Fit: FitFits}, false},
		{"a MoE too big everywhere", qwen, machine(12, 8), 0, "auto", Choice{Context: 8192, Placement: PlaceExperts, Fit: FitTooBig}, false},
		{"a MoE with no GPU is cpu", qwen, machine(0, 64), 0, "auto", Choice{Context: 8192, Placement: PlaceCPU, Fit: FitSlower}, false},
		{"a number above 64K with auto placement is not capped", qwen, machine(12, 32), 131072, "auto", Choice{Context: 131072, Placement: PlaceExperts, Fit: FitSlower}, false},
		{"layers chosen on a MoE model stays layers", qwen, machine(12, 64), 8192, "layers", Choice{Context: 8192, Placement: PlaceLayers, Fit: FitSlower}, true},
		{"moe auto: experts at 64K", moe, machine(12, 64), 0, "auto", Choice{Context: 65536, Placement: PlaceExperts, Fit: FitSlower}, false},
		{"dense auto: gpu at 64K", small, machine(12, 32), 0, "auto", Choice{Context: 65536, Placement: PlaceGPU, Fit: FitFits}, false},
		{"too big for VRAM: layers at 8K", big, machine(12, 64), 0, "auto", Choice{Context: 8192, Placement: PlaceLayers, Fit: FitSlower}, true},
		{"no GPU: cpu at 8K", big, machine(0, 64), 0, "auto", Choice{Context: 8192, Placement: PlaceCPU, Fit: FitSlower}, false},
		{"no GPU, little RAM: too big", big, machine(0, 16), 0, "auto", Choice{Context: 8192, Placement: PlaceCPU, Fit: FitTooBig}, false},
		{
			"a maximum under 8K is the only step",
			engine.Shape{FileBytes: gib, Layers: 8, KVHeads: 2, KeyLen: 64, ValueLen: 64, MaxContext: 4096},
			machine(12, 16), 0, "auto", Choice{Context: 4096, Placement: PlaceGPU, Fit: FitFits}, false,
		},
		{"a number above the maximum is capped", small, machine(12, 32), 300000, "gpu", Choice{Context: 262144, Placement: PlaceGPU, Fit: FitTooBig, Capped: true}, false},
		{"a number with auto placement moves the experts", moe, machine(12, 64), 32768, "auto", Choice{Context: 32768, Placement: PlaceExperts, Fit: FitSlower}, false},
		{"a number with auto placement keeps the gpu when it fits", small, machine(12, 32), 8192, "auto", Choice{Context: 8192, Placement: PlaceGPU, Fit: FitFits}, false},
		{"a number with auto placement offloads layers", big, machine(12, 64), 8192, "auto", Choice{Context: 8192, Placement: PlaceLayers, Fit: FitSlower}, true},
		{"a number with auto placement that fits nowhere is too big", big, machine(12, 8), 8192, "auto", Choice{Context: 8192, Placement: PlaceLayers, Fit: FitTooBig}, true},
		{"auto context with experts", moe, machine(12, 64), 0, "experts", Choice{Context: 65536, Placement: PlaceExperts, Fit: FitSlower}, false},
		{"auto context with cpu", small, machine(12, 64), 0, "cpu", Choice{Context: 262144, Placement: PlaceCPU, Fit: FitSlower}, false},
		{"auto context with layers", small, machine(12, 32), 0, "layers", Choice{Context: 131072, Placement: PlaceLayers, Fit: FitSlower}, true},
		{"nothing fits with a fixed placement: the smallest step", big, machine(12, 64), 0, "gpu", Choice{Context: 8192, Placement: PlaceGPU, Fit: FitTooBig}, false},
		{"both fixed", small, machine(12, 32), 16384, "cpu", Choice{Context: 16384, Placement: PlaceCPU, Fit: FitSlower}, false},
		{"experts on a dense model is gpu", small, machine(12, 32), 8192, "experts", Choice{Context: 8192, Placement: PlaceGPU, Fit: FitFits}, false},
		{"an unknown shape loads at 16K on the gpu", engine.Shape{FileBytes: gib}, machine(12, 32), 0, "auto", Choice{Context: 16384, Placement: PlaceGPU, Fit: FitUnknown, Source: "unknown"}, false},
		{"an unknown shape keeps the user's choice", engine.Shape{FileBytes: gib}, machine(12, 32), 4096, "cpu", Choice{Context: 4096, Placement: PlaceCPU, Fit: FitUnknown, Source: "unknown"}, false},
		{"unknown hardware", small, hw.Report{}, 0, "auto", Choice{Context: 16384, Placement: PlaceGPU, Fit: FitUnknown, Source: "unknown"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Check(tt.shape, tt.hw, needs, tt.context, tt.placement, nil, headroom)
			if got.Context != tt.want.Context || got.Placement != tt.want.Placement || got.Fit != tt.want.Fit || got.Capped != tt.want.Capped {
				t.Fatalf("choice = %+v, want %+v", got, tt.want)
			}
			if tt.layers != (got.Layers > 0 && got.Layers < tt.shape.Layers) {
				t.Fatalf("Layers = %d of %d, want between 1 and all but one: %v", got.Layers, tt.shape.Layers, tt.layers)
			}
			if tt.want.Fit == FitUnknown {
				if got.Source != "unknown" || got.VRAMBytes != 0 || got.RAMBytes != 0 {
					t.Fatalf("choice = %+v, want source unknown and no bytes", got)
				}
			} else if got.Source != "estimate" || got.VRAMBytes+got.RAMBytes == 0 {
				t.Fatalf("choice = %+v, want the estimate's bytes", got)
			}
		})
	}
}

func TestAutoIsCheckWithNothingChosen(t *testing.T) {
	if a, c := Auto(moe, machine(12, 64), needs, nil, headroom), Check(moe, machine(12, 64), needs, 0, "", nil, headroom); a != c {
		t.Fatalf("Auto = %+v, Check = %+v", a, c)
	}
}

func TestLoaded(t *testing.T) {
	twentyLayers := engine.Spec{Shape: big, Context: 8192, Placement: engine.Placement{Kind: engine.PlaceLayers, Layers: 20},
		CacheK: "q8_0", CacheV: "q8_0"}
	measured := func(engine.Spec) engine.Resources {
		return engine.Resources{VRAMBytes: 6 * gib, Known: true, Source: "measured", TokensPerSecond: 24}
	}
	tests := []struct {
		name  string
		spec  engine.Spec
		hw    hw.Report
		needs Needs
		want  Choice // the bytes are not compared
	}{
		{"the gpu at the spec's size and cache", engine.Spec{Shape: small, Context: 32768, CacheK: "q4_0", CacheV: "q4_0"}, machine(12, 32), needs,
			Choice{Context: 32768, Placement: PlaceGPU, Fit: FitFits, Source: "estimate", CacheK: "q4_0", CacheV: "q4_0"}},
		{"the spec's layers, not the most that fit", twentyLayers, machine(24, 64), needs,
			Choice{Context: 8192, Placement: PlaceLayers, Layers: 20, Fit: FitSlower, Source: "estimate", CacheK: "q8_0", CacheV: "q8_0"}},
		{"unknown hardware keeps the spec's numbers", twentyLayers, machine(0, 0), needs,
			Choice{Context: 8192, Placement: PlaceLayers, Layers: 20, Fit: FitUnknown, Source: "unknown", CacheK: "q8_0", CacheV: "q8_0"}},
		{"measured with its speed", engine.Spec{Shape: small, Context: 32768}, machine(12, 32), measured,
			Choice{Context: 32768, Placement: PlaceGPU, Fit: FitFits, Source: "measured", TokensPerSecond: 24}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Loaded(tt.spec, tt.hw, tt.needs, headroom)
			got.VRAMBytes, got.RAMBytes = 0, 0
			if got != tt.want {
				t.Fatalf("choice = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestFreeMemoryIsTheBudget(t *testing.T) {
	const exact = int64(-1) // VRAM is the budget to the byte
	tests := []struct {
		name      string
		shape     engine.Shape
		hw        hw.Report
		context   int
		placement string
		want      Choice // Context, Placement, Layers and Fit are compared; VRAMBytes when it is exact
	}{
		{"9 GiB free", small, live(12, 9, 0, 32), 0, PlaceAuto, Choice{Context: 65536, Placement: PlaceGPU, Fit: FitFits}},
		{"8 GiB free: a smaller context", small, live(12, 8, 0, 32), 0, PlaceAuto, Choice{Context: 32768, Placement: PlaceGPU, Fit: FitFits}},
		{"core's own memory is available", small, live(12, 4, 4, 32), 0, PlaceAuto, Choice{Context: 32768, Placement: PlaceGPU, Fit: FitFits}},
		{"2 GiB free: layers", small, live(12, 2, 0, 32), 0, PlaceAuto, Choice{Context: 8192, Placement: PlaceLayers, Layers: 7, Fit: FitSlower}},
		{"free below the headroom: cpu", small, live(12, 0.25, 0, 32), 0, PlaceAuto, Choice{Context: 8192, Placement: PlaceCPU, Fit: FitSlower}},
		{"no 90% rule on a live reading", big, live(24, 23.5, 0, 64), 0, PlaceAuto, Choice{Context: 16384, Placement: PlaceGPU, Fit: FitFits}},
		{"90% of a card that isn't live", big, machine(24, 64), 0, PlaceAuto, Choice{Context: 8192, Placement: PlaceGPU, Fit: FitFits}},
		{"a typed size above the free memory", small, live(12, 8, 0, 32), 65536, PlaceGPU, Choice{Context: 65536, Placement: PlaceGPU, Fit: FitTooBig}},
		{"experts fill the budget", qwen, live(12, 8, 0, 32), 0, PlaceAuto, Choice{Context: 65536, Placement: PlaceExperts, Fit: FitSlower, VRAMBytes: exact}},
		{"experts with 2.5 GiB free", qwen, live(12, 2.5, 0, 32), 0, PlaceAuto, Choice{Context: 8192, Placement: PlaceExperts, Fit: FitSlower, VRAMBytes: exact}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Check(tt.shape, tt.hw, needs, tt.context, tt.placement, nil, headroom)
			if got.Context != tt.want.Context || got.Placement != tt.want.Placement || got.Layers != tt.want.Layers || got.Fit != tt.want.Fit {
				t.Fatalf("choice = %+v, want %+v", got, tt.want)
			}
			if budget := int64(tt.hw.GPU.AvailableBytes()) - headroom; tt.want.VRAMBytes == exact && got.VRAMBytes != budget {
				t.Fatalf("VRAM = %d, want the budget %d", got.VRAMBytes, budget)
			}
		})
	}
	t.Run("a running model is labelled against the whole card", func(t *testing.T) {
		got := Loaded(engine.Spec{Shape: small, Context: 32768}, live(12, 1, 0, 32), needs, headroom)
		if got.Context != 32768 || got.Placement != PlaceGPU || got.Fit != FitFits {
			t.Fatalf("choice = %+v, want the GPU at 32768, fits", got)
		}
	})
	t.Run("a model planned above 90% of the card still fits once it runs", func(t *testing.T) {
		r := live(24, 23.5, 0, 64)
		if got := Check(big, r, needs, 16384, PlaceGPU, nil, headroom); got.Fit != FitFits {
			t.Fatalf("planned: choice = %+v, want fits", got)
		}
		if got := Loaded(engine.Spec{Shape: big, Context: 16384}, r, needs, headroom); got.Fit != FitFits {
			t.Fatalf("loaded: choice = %+v, want fits", got)
		}
	})
	t.Run("a running model's measured experts stay measured", func(t *testing.T) {
		// Above the empty card's 11.625 GiB, by less than its experts on the GPU: a plan would move some to RAM.
		row := engine.Resources{VRAMBytes: 47 * gib / 4, RAMBytes: 12 * gib, Known: true, Source: "measured", TokensPerSecond: 24, GPUExpertLayers: 16}
		spec := engine.Spec{Shape: qwen, Context: 65536, Placement: engine.Placement{Kind: engine.PlaceExperts}}
		got := Loaded(spec, live(12, 1, 0, 32), func(engine.Spec) engine.Resources { return row }, headroom)
		if got.Source != "measured" || got.VRAMBytes != row.VRAMBytes || got.RAMBytes != row.RAMBytes ||
			got.TokensPerSecond != 24 || got.GPUExpertLayers != 16 || got.ExpertLayers != 40 {
			t.Fatalf("choice = %+v, want the measured row %+v", got, row)
		}
	})
}

func TestMeasuredExpertsMoveToFitTheFreeMemory(t *testing.T) {
	row := engine.Resources{VRAMBytes: 10 * gib, RAMBytes: 12 * gib, Known: true, Source: "measured", TokensPerSecond: 24, GPUExpertLayers: 16}
	asMeasured := Choice{Context: 65536, Placement: PlaceExperts, VRAMBytes: 10 * gib, RAMBytes: 12 * gib, Source: "measured",
		TokensPerSecond: 24, GPUExpertLayers: 16, ExpertLayers: 40, CacheK: "q8_0", CacheV: "q8_0"}
	tooBig, fits := asMeasured, asMeasured
	tooBig.Fit, fits.Fit = FitTooBig, FitSlower
	tests := []struct {
		name string
		free float64
		want Choice
	}{
		{"8 GiB free: the excess moves to RAM", 8, Choice{Context: 65536, Placement: PlaceExperts, Fit: FitSlower,
			VRAMBytes: 8*gib - headroom, RAMBytes: 14*gib + headroom, Source: "estimate", CacheK: "q8_0", CacheV: "q8_0"}},
		{"2 GiB free: more than the GPU's experts", 2, tooBig},
		{"11 GiB free: within the budget", 11, fits},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Check(qwen, live(12, tt.free, 0, 32), func(engine.Spec) engine.Resources { return row }, 65536, PlaceExperts, nil, headroom)
			if got != tt.want {
				t.Fatalf("choice = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestLabelEdges(t *testing.T) {
	const context = 8192
	gpu := needs(engine.Spec{Shape: small, Context: context})
	cpu := needs(engine.Spec{Shape: small, Context: context, Placement: engine.Placement{Kind: engine.PlaceCPU}})
	spread := Check(moe, machine(12, 64), needs, context, PlaceExperts, nil, headroom) // what is left in RAM on a 12 GiB GPU
	ramFor := func(need int64) uint64 { return uint64((need*5 + 3) / 4) }              // the smallest RAM that need is within 80% of
	vramFor := func(need int64) uint64 { return uint64((need*10 + 8) / 9) }            // the smallest GPU with need ≤ 90% of it

	tests := []struct {
		name      string
		shape     engine.Shape
		hw        hw.Report
		placement string
		want      string
	}{
		{"90% of VRAM exactly", small, hw.Report{GPU: &hw.GPU{TotalBytes: vramFor(gpu.VRAMBytes)}}, PlaceGPU, FitFits},
		{"one byte under 90%", small, hw.Report{GPU: &hw.GPU{TotalBytes: vramFor(gpu.VRAMBytes) - 1}}, PlaceGPU, FitTooBig},
		{"80% of the RAM exactly", small, hw.Report{RAMBytes: ramFor(cpu.RAMBytes)}, PlaceCPU, FitSlower},
		{"one byte under 80% of the RAM", small, hw.Report{RAMBytes: ramFor(cpu.RAMBytes) - 1}, PlaceCPU, FitTooBig},
		{
			"experts in RAM are slower, not fits", moe,
			hw.Report{GPU: &hw.GPU{TotalBytes: 12 * gib}, RAMBytes: ramFor(spread.RAMBytes)}, PlaceExperts, FitSlower,
		},
		{
			"experts with one byte too little RAM", moe,
			hw.Report{GPU: &hw.GPU{TotalBytes: 12 * gib}, RAMBytes: ramFor(spread.RAMBytes) - 1}, PlaceExperts, FitTooBig,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Check(tt.shape, tt.hw, needs, context, tt.placement, nil, headroom); got.Fit != tt.want {
				t.Fatalf("fit = %q, want %q (%+v)", got.Fit, tt.want, got)
			}
		})
	}
}

func TestSpec(t *testing.T) {
	tests := []struct {
		c    Choice
		want engine.Placement
	}{
		{Choice{Placement: PlaceGPU}, engine.Placement{Kind: engine.PlaceGPU}},
		{Choice{Placement: PlaceExperts}, engine.Placement{Kind: engine.PlaceExperts}},
		{Choice{Placement: PlaceLayers, Layers: 12}, engine.Placement{Kind: engine.PlaceLayers, Layers: 12}},
		{Choice{Placement: PlaceCPU}, engine.Placement{Kind: engine.PlaceCPU}},
	}
	for _, tt := range tests {
		if got := tt.c.Spec(); got != tt.want {
			t.Errorf("%+v: Spec = %+v, want %+v", tt.c, got, tt.want)
		}
	}
}

func TestPlacementNameInvertsSpec(t *testing.T) {
	for _, c := range []Choice{
		{Placement: PlaceGPU}, {Placement: PlaceExperts}, {Placement: PlaceLayers, Layers: 12}, {Placement: PlaceCPU},
	} {
		if got := PlacementName(c.Spec()); got != c.Placement {
			t.Errorf("PlacementName(%+v) = %q, want %q", c.Spec(), got, c.Placement)
		}
	}
}

func TestChoiceCarriesTheMeasuredSpeed(t *testing.T) {
	measured := func(engine.Spec) engine.Resources {
		return engine.Resources{VRAMBytes: gib, Known: true, Source: "measured", TokensPerSecond: 24}
	}
	got := Check(small, machine(12, 32), measured, 8192, PlaceGPU, nil, headroom)
	if got.TokensPerSecond != 24 || got.Source != "measured" {
		t.Fatalf("choice = %+v, want measured at 24 tokens per second", got)
	}
}

func TestChoiceCarriesSlowSpeculation(t *testing.T) {
	slower := func(engine.Spec) engine.Resources {
		return engine.Resources{VRAMBytes: gib, Known: true, Source: "measured", SpeculationSlower: true}
	}
	if got := Check(small, machine(12, 32), slower, 8192, PlaceGPU, nil, headroom); !got.SpeculativeOff {
		t.Fatalf("choice = %+v, want SpeculativeOff", got)
	}
}

func TestExpertsSpreadUsesTheBudget(t *testing.T) {
	const context = 8192
	base := needs(engine.Spec{Shape: moe, Context: context, Placement: engine.Placement{Kind: engine.PlaceExperts}}).VRAMBytes
	t.Run("base above the budget is too big with the base as VRAM", func(t *testing.T) {
		// a GPU whose 90% less the margin is just under the base
		gpu := uint64((base + headroom - 1) * 10 / 9)
		got := Check(moe, hw.Report{GPU: &hw.GPU{TotalBytes: gpu}, RAMBytes: 64 * gib}, needs, context, PlaceExperts, nil, headroom)
		if got.Fit != FitTooBig || got.VRAMBytes != base {
			t.Fatalf("choice = %+v, want too big with VRAM %d", got, base)
		}
	})
	t.Run("base and experts under the budget fit with no RAM", func(t *testing.T) {
		got := Check(moe, machine(48, 64), needs, context, PlaceExperts, nil, headroom)
		if got.Fit != FitFits || got.RAMBytes != 0 {
			t.Fatalf("choice = %+v, want fits with RAM 0", got)
		}
	})
}

func TestChoiceCarriesMeasuredExpertLayers(t *testing.T) {
	measured := func(s engine.Spec) engine.Resources {
		return engine.Resources{VRAMBytes: gib, Known: true, Source: "measured", GPUExpertLayers: 16}
	}
	got := Check(qwen, machine(12, 64), measured, 65536, PlaceExperts, nil, headroom)
	if got.GPUExpertLayers != 16 || got.ExpertLayers != 40 || got.Source != "measured" {
		t.Fatalf("experts: choice = %+v, want 16 of 40 measured", got)
	}
	got = Check(qwen, machine(12, 64), measured, 65536, PlaceGPU, nil, headroom)
	if got.GPUExpertLayers != 0 || got.ExpertLayers != 0 {
		t.Fatalf("gpu: choice = %+v, want no expert layers", got)
	}
}

func TestAutoPlacementNeverOffloadsLayersOfAMoEModel(t *testing.T) {
	for _, context := range []int{8192, 16384, 32768, 65536, 131072, 262144} {
		if got := Check(qwen, machine(12, 32), needs, context, "auto", nil, headroom); got.Placement != PlaceExperts {
			t.Fatalf("context %d: choice = %+v, want experts", context, got)
		}
	}
}

func TestOwnersCaseFillsTheBudgetWithExperts(t *testing.T) {
	got := Check(qwen, machine(12, 32), needs, 0, "auto", nil, headroom)
	if limit := int64(12*gib)*9/10 - headroom; got.VRAMBytes > limit || got.RAMBytes <= 0 {
		t.Fatalf("choice = %+v, want VRAM within %d and some experts in RAM", got, limit)
	}
}

// like Qwen4 35B A3B at Q4_K_S: 31 GiB, of which 10.7 GiB is a per_layer_token_embd lookup table.
var qwen4 = engine.Shape{
	FileBytes: 31 * gib, ExpertBytes: 17 * gib, InputBytes: 10*gib + 7*gib/10, Layers: 40, AttentionLayers: 10,
	KVHeads: 2, KeyLen: 256, ValueLen: 256, MaxContext: 262144,
}

func TestInputTablesStayInRAM(t *testing.T) {
	const context = 8192
	t.Run("experts move to the GPU, the input tables never do", func(t *testing.T) {
		got := Check(qwen4, machine(48, 64), needs, context, PlaceExperts, nil, headroom)
		if got.RAMBytes != qwen4.InputBytes || got.Fit != FitFits {
			t.Fatalf("choice = %+v, want fits with only the input tables (%d) in RAM", got, qwen4.InputBytes)
		}
	})
	t.Run("the owner's 12 GB GPU holds the rest and some experts", func(t *testing.T) {
		got := Check(qwen4, machine(12, 32), needs, context, PlaceExperts, nil, headroom)
		limit := int64(12*gib)*9/10 - headroom
		if got.VRAMBytes > limit || got.VRAMBytes <= qwen4.FileBytes-qwen4.ExpertBytes-qwen4.InputBytes ||
			got.RAMBytes+got.VRAMBytes < qwen4.FileBytes {
			t.Fatalf("choice = %+v, want VRAM within %d holding some experts, and every byte placed", got, limit)
		}
	})
	t.Run("a dense model whose input tables are in RAM still fits", func(t *testing.T) {
		dense := engine.Shape{FileBytes: 5 * gib, InputBytes: 2 * gib, Layers: 30, KVHeads: 2, KeyLen: 256, ValueLen: 256, MaxContext: 32768}
		got := Check(dense, machine(8, 32), needs, context, PlaceGPU, nil, headroom)
		if got.Fit != FitFits || got.RAMBytes != dense.InputBytes {
			t.Fatalf("choice = %+v, want fits with the input tables in RAM", got)
		}
	})
}

func TestHeadroomLeavesVRAMFree(t *testing.T) {
	const free = 8 * gib
	t.Run("a live reading keeps the headroom free", func(t *testing.T) {
		var contexts []int
		for _, h := range []int64{0, headroom, 4 * gib} {
			got := Check(small, live(12, 8, 0, 32), needs, 0, PlaceAuto, nil, h)
			if got.Placement == PlaceGPU && got.VRAMBytes > free-h {
				t.Fatalf("headroom %d: VRAM = %d, want at most %d", h, got.VRAMBytes, free-h)
			}
			contexts = append(contexts, got.Context)
		}
		last := contexts[2]
		if contexts[0] <= last {
			t.Fatalf("contexts = %v, want a smaller one at 4 GiB (or another placement)", contexts)
		}
	})
	t.Run("a headroom above what is free leaves the GPU", func(t *testing.T) {
		if got := Check(small, live(12, 8, 0, 32), needs, 0, PlaceAuto, nil, 9*gib); got.Placement == PlaceGPU {
			t.Fatalf("choice = %+v, want not the GPU", got)
		}
	})
	t.Run("without a live reading the GPU budget is the smaller of 90% and the card less the headroom", func(t *testing.T) {
		got := Check(small, machine(12, 32), needs, 0, PlaceAuto, nil, 4*gib)
		if got.Placement != PlaceGPU || got.VRAMBytes > 8*gib {
			t.Fatalf("choice = %+v, want the GPU with at most 8 GiB", got)
		}
		if a, b := Check(small, machine(12, 32), needs, 0, PlaceAuto, nil, 0), Check(small, machine(12, 32), needs, 0, PlaceAuto, nil, headroom); a != b {
			t.Fatalf("0 gives %+v, 384 MiB gives %+v, want the same", a, b)
		}
		// 90000 tokens need about 9.6 GiB: within 90% of 12 GiB less 384 MiB, not within 8 GiB.
		if got := Check(small, machine(12, 32), needs, 90000, PlaceGPU, nil, headroom); got.Fit != FitFits {
			t.Fatalf("at 384 MiB: choice = %+v, want fits", got)
		}
		if got := Check(small, machine(12, 32), needs, 90000, PlaceGPU, nil, 4*gib); got.Fit == FitFits {
			t.Fatalf("at 4 GiB: choice = %+v, want not fits", got)
		}
	})
	t.Run("without a live reading experts get 90% of the card less the headroom", func(t *testing.T) {
		got := Check(qwen, machine(12, 32), needs, 0, PlaceAuto, nil, 4*gib)
		if got.Placement != PlaceExperts || got.VRAMBytes > 8*gib {
			t.Fatalf("choice = %+v, want experts with at most 8 GiB", got)
		}
	})
}
