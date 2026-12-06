package fit

import (
	"math"
	"testing"

	"github.com/countingticks/openvatra/core/internal/engine"
	"github.com/countingticks/openvatra/core/internal/hw"
)

// owner is the benchmark PC of decision 30.
var owner = hw.Report{
	GPU: &hw.GPU{
		Name: "NVIDIA GeForce RTX 4070 SUPER", Vendor: hw.VendorNVIDIA, TotalBytes: 12213 << 20,
		Bandwidth: 504e9, BandwidthSource: hw.BandwidthTable,
	},
	RAMBytes: 32 << 30, RAMBandwidth: 30e9,
}

func near(t *testing.T, name string, got, want, tolerance float64) {
	t.Helper()
	if math.Abs(got-want) > want*tolerance {
		t.Errorf("%s = %.2f, want %.2f ± %.0f%%", name, got, want, tolerance*100)
	}
}

func TestSpeedMatchesTheBenchmark(t *testing.T) {
	qwen35 := engine.Shape{FileBytes: 21718480960, ExpertBytes: 20025704448, InputBytes: 286064640, Layers: 41, ExpertCount: 256, ExpertsUsed: 8}
	tests := []struct {
		name     string
		shape    engine.Shape
		choice   Choice
		measured float64
		label    string
	}{
		{"Qwen3.5-9B", engine.Shape{FileBytes: 5680522464, InputBytes: 572129280, Layers: 32},
			Choice{Fit: FitFits, Placement: PlaceGPU}, 71, SpeedFast},
		{"Qwen3.6-35B-A3B, 15 expert layers on the GPU", qwen35,
			Choice{Fit: FitSlower, Placement: PlaceExperts, GPUExpertLayers: 15, ExpertLayers: 41}, 33.5, SpeedFast},
		{"Qwen3.6-35B-A3B, all experts in RAM", qwen35,
			Choice{Fit: FitSlower, Placement: PlaceExperts, RAMBytes: 20025704448 + 286064640}, 25.8, SpeedFast},
		{"Gemma 4 26B-A4B", engine.Shape{FileBytes: 14439361440, ExpertBytes: 12846382080, InputBytes: 605552640, Layers: 30, ExpertCount: 128, ExpertsUsed: 8},
			Choice{Fit: FitSlower, Placement: PlaceExperts, GPUExpertLayers: 20, ExpertLayers: 30}, 48, SpeedFast},
		{"Qwen3.6-27B", engine.Shape{FileBytes: 18498575840, InputBytes: 715161600, Layers: 65},
			Choice{Fit: FitSlower, Placement: PlaceLayers, Layers: 36}, 3, SpeedSlow},
	}
	for _, tt := range tests {
		got := Speed(tt.shape, tt.choice, owner)
		near(t, tt.name, got, tt.measured, 0.35)
	}
	if got := SpeedLabel(Speed(tests[0].shape, tests[0].choice, owner)); got != SpeedFast {
		t.Errorf("9B label = %q", got)
	}
	if got := SpeedLabel(Speed(tests[4].shape, tests[4].choice, owner)); got != SpeedSlow {
		t.Errorf("27B label = %q", got)
	}
}

func TestSpeedPlacements(t *testing.T) {
	r := hw.Report{GPU: &hw.GPU{Bandwidth: 100e9}, RAMBandwidth: 10e9}
	const bytes = 10e9
	gpuTime := bytes / (100e9 * gpuEfficiency)
	ramTime := bytes / (10e9 * ramEfficiency)
	dense := engine.Shape{FileBytes: bytes, Layers: 10}
	tests := []struct {
		placement string
		layers    int
		want      float64
	}{
		{PlaceGPU, 0, 1 / gpuTime},
		{PlaceCPU, 0, 1 / ramTime},
		{PlaceLayers, 5, 1 / (gpuTime/2 + ramTime/2)},
	}
	for _, tt := range tests {
		got := Speed(dense, Choice{Fit: FitFits, Placement: tt.placement, Layers: tt.layers}, r)
		near(t, tt.placement, got, tt.want, 1e-9)
	}

	// 4 GB of experts of which a quarter is read, 2 GB of attention and 1 GB of inputs.
	moe := engine.Shape{FileBytes: 7e9, ExpertBytes: 4e9, InputBytes: 1e9, Layers: 10, ExpertCount: 8, ExpertsUsed: 2}
	allInRAM := 1 / (2e9/(100e9*gpuEfficiency) + 1e9/(10e9*ramEfficiency))
	got := Speed(moe, Choice{Fit: FitSlower, Placement: PlaceExperts, RAMBytes: 4e9 + 1e9}, r)
	near(t, "experts all in RAM", got, allInRAM, 1e-9)
	// GPUExpertLayers set wins over RAMBytes: half the experts on the GPU.
	half := 1 / ((2e9+0.5e9)/(100e9*gpuEfficiency) + 0.5e9/(10e9*ramEfficiency))
	got = Speed(moe, Choice{Fit: FitSlower, Placement: PlaceExperts, RAMBytes: 4e9 + 1e9, GPUExpertLayers: 5, ExpertLayers: 10}, r)
	near(t, "GPUExpertLayers wins", got, half, 1e-9)
}

func TestSpeedUnknown(t *testing.T) {
	dense := engine.Shape{FileBytes: 10e9, Layers: 10}
	moe := engine.Shape{FileBytes: 10e9, ExpertBytes: 8e9, Layers: 10, ExpertCount: 8, ExpertsUsed: 2}
	good := hw.Report{GPU: &hw.GPU{Bandwidth: 100e9}, RAMBandwidth: 10e9}
	gpu := Choice{Fit: FitFits, Placement: PlaceGPU}
	cpu := Choice{Fit: FitSlower, Placement: PlaceCPU}
	noGPUBW := hw.Report{GPU: &hw.GPU{}, RAMBandwidth: 10e9}
	noRAMBW := hw.Report{GPU: &hw.GPU{Bandwidth: 100e9}}
	moeNoUsed := moe
	moeNoUsed.ExpertsUsed = 0
	noLayers := dense
	noLayers.Layers = 0
	tests := []struct {
		name   string
		shape  engine.Shape
		choice Choice
		r      hw.Report
	}{
		{"no layers", noLayers, gpu, good},
		{"MoE without ExpertsUsed", moeNoUsed, Choice{Fit: FitSlower, Placement: PlaceExperts}, good},
		{"gpu without a GPU", dense, gpu, hw.Report{RAMBandwidth: 10e9}},
		{"GPU without bandwidth", dense, gpu, noGPUBW},
		{"cpu without RAM bandwidth", dense, cpu, noRAMBW},
		{"fit unknown", dense, Choice{Fit: FitUnknown, Placement: PlaceGPU}, good},
	}
	for _, tt := range tests {
		if got := Speed(tt.shape, tt.choice, tt.r); got != 0 {
			t.Errorf("%s = %v, want 0", tt.name, got)
		}
	}
}

func TestSpeedLabelEdges(t *testing.T) {
	tests := []struct {
		tps  float64
		want string
	}{
		{25, SpeedFast}, {24.99, SpeedUsable}, {8, SpeedUsable}, {7.99, SpeedSlow}, {0, SpeedUnknown},
	}
	for _, tt := range tests {
		if got := SpeedLabel(tt.tps); got != tt.want {
			t.Errorf("SpeedLabel(%v) = %q, want %q", tt.tps, got, tt.want)
		}
	}
}

func TestParseParams(t *testing.T) {
	tests := []struct {
		name          string
		total, active float64
		ok            bool
	}{
		{"Qwen3.6-35B-A3B-Q4_K_M", 35, 3, true},
		{"Qwen3.6 35B A3B", 35, 3, true},
		{"21B-A3.6B", 21, 3.6, true},
		{"qwen3-coder-30b-a3b-instruct", 30, 3, true},
		{"Gemma 4 E4B", 0, 0, false},
		{"Qwen3.8-27B", 0, 0, false},
		{"3B-A35B", 0, 0, false},
	}
	for _, tt := range tests {
		total, active, ok := ParseParams(tt.name)
		if ok != tt.ok || total != tt.total || active != tt.active {
			t.Errorf("ParseParams(%q) = %v, %v, %v; want %v, %v, %v", tt.name, total, active, ok, tt.total, tt.active, tt.ok)
		}
	}
}

func TestSpeedForFile(t *testing.T) {
	label := func(bytes int64, r hw.Report, names ...string) string {
		return SpeedLabel(SpeedForFile(bytes, r, names...))
	}
	if got := label(5680522464, owner, "Qwen3.5-9B-Q4_K_M"); got != SpeedFast {
		t.Errorf("9B = %q, want fast", got)
	}
	if got := label(18498575840, owner, "Qwen3.8-27B-Q4_K_M"); got != SpeedSlow {
		t.Errorf("27B = %q, want slow", got)
	}
	near(t, "35B-A3B", SpeedForFile(21718480960, owner, "Qwen3.6-35B-A3B"), 33.5, 0.35)
	near(t, "gemma 26B-A4B", SpeedForFile(14439361440, owner, "gemma-4-26B-A4B"), 48, 0.35)
	if got := label(12109566624, owner, "gpt-oss 20B", "21B-A3.6B"); got != SpeedFast {
		t.Errorf("gpt-oss with params = %q, want fast", got)
	}
	if got := label(12109566624, owner, "gpt-oss 20B"); got != SpeedSlow {
		t.Errorf("gpt-oss without params = %q, want slow", got)
	}
	noGPU := hw.Report{RAMBytes: 32 << 30, RAMBandwidth: 30e9}
	near(t, "no GPU", SpeedForFile(6e9, noGPU, "m"), 30e9*ramEfficiency/6e9, 1e-9)
	if got := SpeedForFile(0, owner, "m"); got != 0 {
		t.Errorf("0 bytes = %v, want 0", got)
	}
}

func TestCorrection(t *testing.T) {
	tests := []struct {
		name    string
		samples []Sample
		want    float64
	}{
		{"none", nil, 1},
		{"odd count takes the middle", []Sample{{12, 10}, {14, 10}, {19, 10}}, 1.4},
		{"even count takes the mean of the middle two", []Sample{{12, 10}, {14, 10}}, 1.3},
		{"clamped low", []Sample{{1, 10}}, 0.5},
		{"clamped high", []Sample{{50, 10}}, 2},
		{"a sample without an estimate is skipped", []Sample{{12, 10}, {30, 0}}, 1.2},
	}
	for _, tt := range tests {
		near(t, tt.name, Correction(tt.samples), tt.want, 1e-9)
	}
}

func TestWithSpeed(t *testing.T) {
	shape := engine.Shape{FileBytes: 5680522464, Layers: 32}
	fits := Choice{Fit: FitFits, Placement: PlaceGPU}
	base := Speed(shape, fits, owner)

	measured := fits
	measured.TokensPerSecond = 30
	if got := WithSpeed(measured, shape, owner, 5); got.TokensPerSecond != 30 || got.SpeedSource != "measured" || got.Speed != SpeedFast {
		t.Errorf("measured = %+v", got)
	}

	// The correction scales the estimate before it is labelled.
	if got := WithSpeed(fits, shape, owner, 1.5); got.SpeedSource != "estimate" || got.Speed != SpeedFast {
		t.Errorf("estimate = %+v", got)
	} else {
		near(t, "estimate", got.TokensPerSecond, base*1.5, 1e-9)
	}
	if got := WithSpeed(fits, shape, owner, 0.3); got.Speed != SpeedUsable {
		t.Errorf("a correction lowers the label: %+v", got)
	}
	if got := WithSpeed(fits, shape, owner, 0); got.TokensPerSecond != base {
		t.Errorf("correction 0: %+v, want %v", got, base)
	}
	if got := WithSpeed(Choice{Fit: FitUnknown, Placement: PlaceGPU}, shape, owner, 1); got.Speed != SpeedUnknown || got.SpeedSource != "unknown" {
		t.Errorf("fit unknown = %+v", got)
	}
	if got := WithSpeed(fits, engine.Shape{FileBytes: 1e9}, owner, 1); got.Speed != SpeedUnknown || got.SpeedSource != "unknown" || got.TokensPerSecond != 0 {
		t.Errorf("no estimate = %+v", got)
	}
}
