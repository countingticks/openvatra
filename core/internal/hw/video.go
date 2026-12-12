package hw

import (
	"strconv"
	"strings"
)

// adapter is one video adapter as DXGI lists it. luid is high<<32 | low.
type adapter struct {
	luid           uint64
	name           string
	dedicatedBytes uint64
}

// counterValue is one instance of a wildcard performance counter, e.g. "luid_0x00000000_0x0000DED7_phys_0".
type counterValue struct {
	instance string
	value    uint64
}

// adapterOf reads the adapter out of a GPU counter instance named luid_0x<high>_0x<low>_phys_<n>.
func adapterOf(instance string) (luid uint64, ok bool) {
	parts := strings.Split(instance, "_")
	if len(parts) != 5 || parts[0] != "luid" || parts[3] != "phys" {
		return 0, false
	}
	high, ok1 := parseHex(parts[1])
	low, ok2 := parseHex(parts[2])
	if !ok1 || !ok2 {
		return 0, false
	}
	return high<<32 | low, true
}

// processOf reads the process and the adapter out of a GPU counter instance named
// pid_<n>_luid_0x<high>_0x<low>_phys_<n>.
func processOf(instance string) (pid int, luid uint64, ok bool) {
	rest, found := strings.CutPrefix(instance, "pid_")
	if !found {
		return 0, 0, false
	}
	number, rest, _ := strings.Cut(rest, "_")
	n, err := strconv.ParseUint(number, 10, 32)
	if err != nil {
		return 0, 0, false
	}
	if luid, ok = adapterOf(rest); !ok {
		return 0, 0, false
	}
	return int(n), luid, true
}

// parseHex reads "0x" and 1 to 8 hex digits of either case.
func parseHex(s string) (uint64, bool) {
	s, found := strings.CutPrefix(s, "0x")
	if !found || len(s) == 0 || len(s) > 8 {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 16, 32)
	return n, err == nil
}

// pickGPU is the GPU models run on, with the free memory Windows reports when it can; own is what core's chat servers
// hold of used, by adapter. devices is never written to.
func pickGPU(devices []GPU, adapters []adapter, used, own map[uint64]uint64) *GPU {
	if len(devices) == 0 {
		return nil
	}
	taken := make([]bool, len(adapters))
	picked := make([]GPU, len(devices))
	integrated := make([]bool, len(devices))
	copy(picked, devices)
	for i, d := range devices {
		for j, a := range adapters {
			if taken[j] || a.name != d.Name {
				continue
			}
			u, hasCounter := used[a.luid]
			if !hasCounter { // DXGI can list a card twice; only the real entry has a counter
				continue
			}
			taken[j] = true
			if a.dedicatedBytes*2 >= d.TotalBytes {
				picked[i].Live = true
				u = min(u, a.dedicatedBytes)
				picked[i].FreeBytes = a.dedicatedBytes - u
				picked[i].OwnBytes = min(own[a.luid], u)
			} else {
				// Integrated graphics: its total is mostly system memory, so Windows' dedicated number says nothing.
				integrated[i] = true
			}
			break
		}
	}
	// llama.cpp uses integrated GPUs only when there is no discrete one, so the pick looks at discrete cards first.
	var pool []GPU
	for i := range picked {
		if !integrated[i] {
			pool = append(pool, picked[i])
		}
	}
	if len(pool) == 0 {
		pool = picked
	}
	return best(pool)
}
