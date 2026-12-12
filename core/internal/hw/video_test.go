package hw

import (
	"reflect"
	"testing"
)

func TestAdapterOf(t *testing.T) {
	tests := []struct {
		in   string
		luid uint64
		ok   bool
	}{
		{"luid_0x00000000_0x0000DED7_phys_0", 0xDED7, true},
		{"luid_0x00000001_0x0000ded7_phys_0", 0x10000DED7, true},
		{"pid_4_luid_0x00000000_0x0000DED7_phys_0", 0, false},
		{"", 0, false},
		{"luid_0xzz_0x1_phys_0", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			luid, ok := adapterOf(tt.in)
			if luid != tt.luid || ok != tt.ok {
				t.Fatalf("adapterOf(%q) = %#x, %v; want %#x, %v", tt.in, luid, ok, tt.luid, tt.ok)
			}
		})
	}
}

func TestPickGPU(t *testing.T) {
	const name = "NVIDIA GeForce RTX 4070 SUPER"
	card := GPU{Name: name, Vendor: VendorNVIDIA, TotalBytes: 12213 * mib, FreeBytes: 11033 * mib}
	twin := []adapter{{luid: 1, name: name, dedicatedBytes: 11999 * mib}, {luid: 2, name: name, dedicatedBytes: 11999 * mib}}
	igpu := GPU{Name: "Intel(R) UHD Graphics", Vendor: VendorIntel, TotalBytes: 32000 * mib, FreeBytes: 30000 * mib}
	small := GPU{Name: "Small Card", Vendor: VendorOther, TotalBytes: 8192 * mib, FreeBytes: 8000 * mib}

	tests := []struct {
		name     string
		devices  []GPU
		adapters []adapter
		used     map[uint64]uint64
		want     *GPU
	}{
		{"phantom adapter ignored", []GPU{card}, twin, map[uint64]uint64{1: 1261 * mib},
			&GPU{Name: name, Vendor: VendorNVIDIA, TotalBytes: 12213 * mib, FreeBytes: 10738 * mib, Live: true}},
		{"phantom adapter first", []GPU{card}, twin, map[uint64]uint64{2: 1261 * mib},
			&GPU{Name: name, Vendor: VendorNVIDIA, TotalBytes: 12213 * mib, FreeBytes: 10738 * mib, Live: true}},
		{"used above dedicated", []GPU{card}, twin, map[uint64]uint64{1: 20000 * mib},
			&GPU{Name: name, Vendor: VendorNVIDIA, TotalBytes: 12213 * mib, FreeBytes: 0, Live: true}},
		{"discrete card beats a bigger integrated device", []GPU{igpu, small},
			[]adapter{{luid: 5, name: igpu.Name, dedicatedBytes: 128 * mib}, {luid: 6, name: small.Name, dedicatedBytes: 8000 * mib}},
			map[uint64]uint64{5: 100 * mib, 6: 1000 * mib},
			&GPU{Name: small.Name, Vendor: VendorOther, TotalBytes: 8192 * mib, FreeBytes: 7000 * mib, Live: true}},
		{"only integrated keeps llama.cpp's free", []GPU{igpu},
			[]adapter{{luid: 5, name: igpu.Name, dedicatedBytes: 128 * mib}}, map[uint64]uint64{5: 100 * mib}, &igpu},
		{"two equal cards, the first wins", []GPU{card, card}, twin, map[uint64]uint64{1: 4000 * mib, 2: 1000 * mib},
			&GPU{Name: name, Vendor: VendorNVIDIA, TotalBytes: 12213 * mib, FreeBytes: 7999 * mib, Live: true}},
		{"no adapters: the larger device, not live", []GPU{small, card}, nil, nil, &card},
		{"no devices", nil, twin, map[uint64]uint64{1: 0}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := append([]GPU(nil), tt.devices...)
			got := pickGPU(tt.devices, tt.adapters, tt.used)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
			if !reflect.DeepEqual(append([]GPU(nil), tt.devices...), before) {
				t.Fatalf("devices changed: %+v, was %+v", tt.devices, before)
			}
		})
	}
}
