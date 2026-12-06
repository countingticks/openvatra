package hw

import "testing"

func TestGPUBandwidth(t *testing.T) {
	const gib = 1 << 30
	const ram = 30e9
	tests := []struct {
		name   string
		vendor string
		total  uint64
		ramBW  uint64
		want   uint64
		source string
	}{
		{"NVIDIA GeForce RTX 4070 SUPER", VendorNVIDIA, 12213 << 20, ram, 504e9, BandwidthTable},
		{"NVIDIA GeForce RTX 4070 Ti SUPER", VendorNVIDIA, 16 * gib, ram, 672e9, BandwidthTable},
		{"AMD Radeon RX 7900 XTX", VendorAMD, 24 * gib, ram, 960e9, BandwidthTable},
		{"NVIDIA GeForce RTX 4070 Laptop GPU", VendorNVIDIA, 8 * gib, ram, 300e9, BandwidthTier},
		{"NVIDIA Mystery 1", VendorNVIDIA, 8 * gib, ram, 300e9, BandwidthTier},
		{"NVIDIA Mystery 2", VendorNVIDIA, 12213 << 20, ram, 450e9, BandwidthTier},
		{"NVIDIA Mystery 3", VendorNVIDIA, 16 * gib, ram, 500e9, BandwidthTier},
		{"NVIDIA Mystery 4", VendorNVIDIA, 24 * gib, ram, 800e9, BandwidthTier},
		{"Intel(R) Arc(TM) A770 Graphics", VendorIntel, 16 * gib, ram, 560e9, BandwidthTable},
		{"Intel(R) UHD Graphics 770", VendorIntel, 2 * gib, ram, 30e9, BandwidthRAM},
		{"AMD Radeon(TM) Graphics", VendorAMD, 2 * gib, ram, 30e9, BandwidthRAM},
		{"Some Chip", VendorOther, 2 * gib, ram, 30e9, BandwidthRAM},
		{"Some Chip", VendorOther, 2 * gib, 0, 0, BandwidthRAM},
		{"Card A770", VendorNVIDIA, 8 * gib, ram, 300e9, BandwidthTier},
	}
	for _, tt := range tests {
		got, source := GPUBandwidth(GPU{Name: tt.name, Vendor: tt.vendor, TotalBytes: tt.total}, tt.ramBW)
		if got != tt.want || source != tt.source {
			t.Errorf("%s (%d MiB): got %d, %s; want %d, %s", tt.name, tt.total>>20, got, source, tt.want, tt.source)
		}
	}
}
