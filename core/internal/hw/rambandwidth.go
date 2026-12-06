package hw

import (
	"runtime"
	"sync"
	"time"
)

// sink keeps the sums alive so the compiler cannot drop the read loop.
var sink uint64

// measureRAMBandwidth reads one buffer of size bytes with one goroutine per CPU, each its own equal slice, and
// returns the best of passes in bytes/s. 0 when size is under 1 MiB.
func measureRAMBandwidth(size, passes int) uint64 {
	if size < mib {
		return 0
	}
	buf := make([]uint64, size/8)
	// Write first: untouched pages would all read from the shared zero page.
	for i := range buf {
		buf[i] = uint64(i)
	}
	workers := runtime.GOMAXPROCS(0)
	chunk := len(buf) / workers
	sums := make([]uint64, workers)
	var best time.Duration
	for p := 0; p < max(passes, 1); p++ {
		var wg sync.WaitGroup
		start := time.Now()
		for w := 0; w < workers; w++ {
			lo, hi := w*chunk, (w+1)*chunk
			if w == workers-1 {
				hi = len(buf)
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				var s uint64
				for _, v := range buf[lo:hi] {
					s += v
				}
				sums[w] = s
			}()
		}
		wg.Wait()
		d := max(time.Since(start), time.Microsecond)
		if best == 0 || d < best {
			best = d
		}
	}
	for _, s := range sums {
		sink += s
	}
	return uint64(float64(len(buf)*8) / best.Seconds())
}
