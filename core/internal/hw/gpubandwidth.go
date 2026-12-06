package hw

import "strings"

// Where a GPU's bandwidth came from.
const (
	BandwidthTable = "table"
	BandwidthTier  = "tier"
	BandwidthRAM   = "ram"
)

type bandwidthEntry struct {
	vendor, fragment string
	gbPerSecond      uint64
}

// bandwidthTable holds published memory bandwidths; the longest matching fragment of the vendor wins.
var bandwidthTable = []bandwidthEntry{
	{VendorNVIDIA, "RTX 5090", 1792}, {VendorNVIDIA, "RTX 5080", 960}, {VendorNVIDIA, "RTX 5070 Ti", 896},
	{VendorNVIDIA, "RTX 5070", 672}, {VendorNVIDIA, "RTX 5060 Ti", 448}, {VendorNVIDIA, "RTX 5060", 448},
	{VendorNVIDIA, "RTX 5050", 320}, {VendorNVIDIA, "RTX 4090", 1008}, {VendorNVIDIA, "RTX 4080 SUPER", 736},
	{VendorNVIDIA, "RTX 4080", 717}, {VendorNVIDIA, "RTX 4070 Ti SUPER", 672}, {VendorNVIDIA, "RTX 4070 Ti", 504},
	{VendorNVIDIA, "RTX 4070 SUPER", 504}, {VendorNVIDIA, "RTX 4070", 504}, {VendorNVIDIA, "RTX 4060 Ti", 288},
	{VendorNVIDIA, "RTX 4060", 272}, {VendorNVIDIA, "RTX 3090 Ti", 1008}, {VendorNVIDIA, "RTX 3090", 936},
	{VendorNVIDIA, "RTX 3080 Ti", 912}, {VendorNVIDIA, "RTX 3080", 760}, {VendorNVIDIA, "RTX 3070 Ti", 608},
	{VendorNVIDIA, "RTX 3070", 448}, {VendorNVIDIA, "RTX 3060 Ti", 448}, {VendorNVIDIA, "RTX 3060", 360},
	{VendorNVIDIA, "RTX 3050", 224}, {VendorNVIDIA, "RTX 2080 Ti", 616}, {VendorNVIDIA, "RTX 2080 SUPER", 496},
	{VendorNVIDIA, "RTX 2080", 448}, {VendorNVIDIA, "RTX 2070 SUPER", 448}, {VendorNVIDIA, "RTX 2070", 448},
	{VendorNVIDIA, "RTX 2060 SUPER", 448}, {VendorNVIDIA, "RTX 2060", 336},

	{VendorAMD, "RX 9070 XT", 640}, {VendorAMD, "RX 9070", 640}, {VendorAMD, "RX 9060 XT", 320},
	{VendorAMD, "RX 7900 XTX", 960}, {VendorAMD, "RX 7900 XT", 800}, {VendorAMD, "RX 7900 GRE", 576},
	{VendorAMD, "RX 7800 XT", 624}, {VendorAMD, "RX 7700 XT", 432}, {VendorAMD, "RX 7600 XT", 288},
	{VendorAMD, "RX 7600", 288}, {VendorAMD, "RX 6950 XT", 576}, {VendorAMD, "RX 6900 XT", 512},
	{VendorAMD, "RX 6800 XT", 512}, {VendorAMD, "RX 6800", 512}, {VendorAMD, "RX 6750 XT", 432},
	{VendorAMD, "RX 6700 XT", 384}, {VendorAMD, "RX 6650 XT", 280}, {VendorAMD, "RX 6600 XT", 256},
	{VendorAMD, "RX 6600", 224}, {VendorAMD, "RX 6500 XT", 144},

	{VendorIntel, "A770", 560}, {VendorIntel, "A750", 512}, {VendorIntel, "A580", 512},
	{VendorIntel, "A380", 186}, {VendorIntel, "B580", 456}, {VendorIntel, "B570", 380},
}

// GPUBandwidth is g's memory bandwidth in bytes/s and where it came from; ramBandwidth stands in for an
// integrated GPU, which shares the system memory.
func GPUBandwidth(g GPU, ramBandwidth uint64) (bytesPerSecond uint64, source string) {
	if g.Vendor == VendorOther {
		return ramBandwidth, BandwidthRAM
	}
	name := strings.ToLower(g.Name)
	// Laptop chips share a name with the desktop card but run slower memory.
	if !strings.Contains(name, "laptop") {
		best, gb := 0, uint64(0)
		for _, e := range bandwidthTable {
			if e.vendor == g.Vendor && len(e.fragment) > best && strings.Contains(name, strings.ToLower(e.fragment)) {
				best, gb = len(e.fragment), e.gbPerSecond
			}
		}
		if best > 0 {
			return gb * 1e9, BandwidthTable
		}
	}
	if g.Vendor == VendorIntel || (g.Vendor == VendorAMD && !strings.Contains(name, "rx ")) {
		return ramBandwidth, BandwidthRAM
	}
	const gib = 1 << 30
	switch {
	case g.TotalBytes <= 8*gib:
		return 300e9, BandwidthTier
	case g.TotalBytes <= 12*gib:
		return 450e9, BandwidthTier
	case g.TotalBytes <= 16*gib:
		return 500e9, BandwidthTier
	}
	return 800e9, BandwidthTier
}
