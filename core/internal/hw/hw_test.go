package hw

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseDevicesRealOutput(t *testing.T) {
	// Captured from the bundled llama-server (b12078, Vulkan) with `--list-devices`, CRLF line ends included.
	out, err := os.ReadFile("testdata/list-devices-b12078.txt")
	if err != nil {
		t.Fatal(err)
	}
	want := []GPU{{Name: "NVIDIA GeForce RTX 4070 SUPER", Vendor: VendorNVIDIA, TotalBytes: 12213 * mib, FreeBytes: 11033 * mib}}
	if got := ParseDevices(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestParseDevicesEdgeCases(t *testing.T) {
	tests := []struct {
		name string
		out  string
		want []GPU
	}{
		{"no devices", "Available devices:\n", nil},
		{"empty", "", nil},
		{
			"brackets in the name, driver logs around it",
			"ggml_vulkan: Found 2 Vulkan devices:\nAvailable devices:\n" +
				"  Vulkan0: AMD Radeon(TM) Graphics (4096 MiB, 3000 MiB free)\n" +
				"  Vulkan1: Intel(R) Arc(TM) A770 Graphics (16032 MiB, 15800 MiB free)\n",
			[]GPU{
				{Name: "AMD Radeon(TM) Graphics", Vendor: VendorAMD, TotalBytes: 4096 * mib, FreeBytes: 3000 * mib},
				{Name: "Intel(R) Arc(TM) A770 Graphics", Vendor: VendorIntel, TotalBytes: 16032 * mib, FreeBytes: 15800 * mib},
			},
		},
		{"unknown vendor", "  CUDA0: Some Accelerator (8000 MiB, 1 MiB free)", []GPU{
			{Name: "Some Accelerator", Vendor: VendorOther, TotalBytes: 8000 * mib, FreeBytes: 1 * mib},
		}},
		{"memory missing", "  Vulkan0: NVIDIA GeForce GTX 1060\n", nil},
		{"number too large", "  Vulkan0: X (99999999999999999999 MiB, 1 MiB free)\n", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ParseDevices([]byte(tt.out)); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestVendorOf(t *testing.T) {
	tests := map[string]string{
		"NVIDIA GeForce RTX 3060":        VendorNVIDIA,
		"Quadro P2000":                   VendorNVIDIA,
		"AMD Radeon RX 7900 XTX":         VendorAMD,
		"Radeon(TM) 780M":                VendorAMD,
		"Intel(R) UHD Graphics 770":      VendorIntel,
		"Microsoft Basic Render Driver":  VendorOther,
		"Research GPU (not an arc card)": VendorOther,
	}
	for name, want := range tests {
		if got := vendorOf(name); got != want {
			t.Errorf("vendorOf(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestBestPicksMostMemory(t *testing.T) {
	gpus := []GPU{{Name: "igpu", TotalBytes: 2}, {Name: "big", TotalBytes: 8}, {Name: "also big", TotalBytes: 8}}
	if got := best(gpus); got.Name != "big" {
		t.Fatalf("best = %q, want big", got.Name)
	}
	if best(nil) != nil {
		t.Fatal("best(nil) should be nil")
	}
}

// fakeChecker counts how often the engine is asked.
func fakeChecker(path *string, out string, listErr error) (*Checker, *int) {
	runs := 0
	c := NewChecker(func() string { return *path }, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.listDevices = func(context.Context, string) ([]byte, error) {
		runs++
		return []byte(out), listErr
	}
	c.ram = func() (uint64, error) { return 32 << 30, nil }
	c.cores = func() (CPU, error) { return CPU{}, nil }
	// No live numbers unless a test sets them: reports then carry llama.cpp's own.
	c.adapters = func() ([]adapter, error) { return nil, errors.New("no adapters") }
	c.used = func() (map[uint64]uint64, error) { return nil, errors.New("no counters") }
	return c, &runs
}

func TestCheckerListsDevicesOnce(t *testing.T) {
	path := `C:\engine\llama-server.exe`
	c, runs := fakeChecker(&path, "  Vulkan0: NVIDIA GeForce RTX 4070 (12000 MiB, 11000 MiB free)\n", nil)

	r := c.Get()
	if r.GPU == nil || r.GPU.Vendor != VendorNVIDIA || r.RAMBytes != 32<<30 || r.Error != "" {
		t.Fatalf("report = %+v", r)
	}
	c.Get()
	if *runs != 1 {
		t.Fatalf("runs after two Gets = %d, want 1", *runs)
	}
	c.Refresh()
	c.Get()
	if *runs != 1 {
		t.Fatalf("runs after Refresh with nothing changed = %d, want 1", *runs)
	}
}

const rtx = "  Vulkan0: NVIDIA GeForce RTX 4070 (12000 MiB, 11000 MiB free)\n"

// live gives c one adapter of the RTX with 11900 MiB, a movable amount in use and a clock that tests move.
func live(c *Checker, used *uint64, clock *time.Time) {
	c.adapters = func() ([]adapter, error) {
		return []adapter{{luid: 1, name: "NVIDIA GeForce RTX 4070", dedicatedBytes: 11900 * mib}}, nil
	}
	c.used = func() (map[uint64]uint64, error) { return map[uint64]uint64{1: *used}, nil }
	c.now = func() time.Time { return *clock }
}

func TestCheckerRelistsWhenSomethingChanged(t *testing.T) {
	path := `C:\engine\llama-server.exe`
	t.Run("adapters changed", func(t *testing.T) {
		c, runs := fakeChecker(&path, rtx, nil)
		luid := uint64(1)
		c.adapters = func() ([]adapter, error) { return []adapter{{luid: luid, name: "x"}}, nil }
		c.Get()
		c.Refresh()
		if *runs != 1 {
			t.Fatalf("runs = %d, want 1", *runs)
		}
		luid = 2
		c.Refresh()
		if *runs != 2 {
			t.Fatalf("runs after the adapters changed = %d, want 2", *runs)
		}
	})
	t.Run("last listing failed", func(t *testing.T) {
		c, runs := fakeChecker(&path, "", errors.New("exit status 1"))
		c.Get()
		c.Get()
		if *runs != 1 {
			t.Fatalf("a failed listing was repeated by Get: runs = %d", *runs)
		}
		c.Refresh()
		if *runs != 2 {
			t.Fatalf("runs after Refresh = %d, want 2", *runs)
		}
	})
	t.Run("engine path changed", func(t *testing.T) {
		p := path
		c, _ := fakeChecker(&p, rtx, nil)
		var listed []string
		c.listDevices = func(_ context.Context, path string) ([]byte, error) {
			listed = append(listed, path)
			return []byte(rtx), nil
		}
		c.Get()
		p = `C:\other\llama-server.exe`
		c.Get()
		if !reflect.DeepEqual(listed, []string{path, p}) {
			t.Fatalf("listed with %v", listed)
		}
	})
}

func TestCheckerFreeMemoryFollowsUse(t *testing.T) {
	path := `C:\engine\llama-server.exe`
	c, runs := fakeChecker(&path, rtx, nil)
	used := uint64(1000 * mib)
	clock := time.Unix(1000, 0)
	live(c, &used, &clock)

	r := c.Get()
	if r.GPU == nil || !r.GPU.Live || r.GPU.FreeBytes != 10900*mib || r.GPU.TotalBytes != 12000*mib {
		t.Fatalf("report = %+v", r.GPU)
	}
	used = 5000 * mib
	clock = clock.Add(500 * time.Millisecond)
	if got := c.Get().GPU.FreeBytes; got != 10900*mib {
		t.Fatalf("free after 500 ms = %d MiB, want the old 10900", got/mib)
	}
	if got := c.Refresh().GPU.FreeBytes; got != 6900*mib {
		t.Fatalf("free after Refresh = %d MiB, want 6900", got/mib)
	}
	used = 2000 * mib
	clock = clock.Add(time.Second)
	if got := c.Get().GPU.FreeBytes; got != 9900*mib {
		t.Fatalf("free after 1 s = %d MiB, want 9900", got/mib)
	}
	if *runs != 1 {
		t.Fatalf("runs = %d, want 1", *runs)
	}
}

func TestCheckerOwnMemoryComesWithTheUse(t *testing.T) {
	path := `C:\engine\llama-server.exe`
	c, _ := fakeChecker(&path, rtx, nil)
	used := uint64(8000 * mib)
	clock := time.Unix(1000, 0)
	live(c, &used, &clock)
	pids := []int{42}
	c.chatPIDs = func() []int { return pids }
	c.own = func(pids []int) (map[uint64]uint64, error) {
		return map[uint64]uint64{1: uint64(len(pids)) * 7000 * mib}, nil
	}
	check := func(when string, free, own uint64) {
		t.Helper()
		if g := c.Get().GPU; g.FreeBytes != free*mib || g.OwnBytes != own*mib {
			t.Fatalf("%s: free %d MiB, own %d MiB; want %d and %d", when, g.FreeBytes/mib, g.OwnBytes/mib, free, own)
		}
	}
	check("loaded", 3900, 7000)
	// The server stops: its pid is gone and its memory free.
	pids, used = nil, 1000*mib
	clock = clock.Add(500 * time.Millisecond)
	check("after 500 ms", 3900, 7000)
	clock = clock.Add(500 * time.Millisecond)
	check("after 1 s", 10900, 0)

	// An unreadable own part costs only itself.
	pids = []int{43}
	c.own = func([]int) (map[uint64]uint64, error) { return nil, errors.New("no counters") }
	clock = clock.Add(time.Second)
	check("own unreadable", 10900, 0)
}

func TestCheckerLiveFailureKeepsLlamaCppsNumber(t *testing.T) {
	path := `C:\engine\llama-server.exe`
	c, _ := fakeChecker(&path, rtx, nil)
	used := uint64(1000 * mib)
	clock := time.Unix(1000, 0)
	live(c, &used, &clock)
	c.used = func() (map[uint64]uint64, error) { return nil, errors.New("no counters") }

	r := c.Get()
	if r.GPU == nil || r.GPU.Live || r.GPU.FreeBytes != 11000*mib || r.Error != "" {
		t.Fatalf("report = %+v, error %q", r.GPU, r.Error)
	}
	live(c, &used, &clock)
	clock = clock.Add(time.Second)
	if r := c.Get(); r.GPU == nil || !r.GPU.Live || r.GPU.FreeBytes != 10900*mib {
		t.Fatalf("report after a good reading = %+v", r.GPU)
	}
}

func TestEngineFree(t *testing.T) {
	const own, other = `C:\engine\llama-server.exe`, `C:\cuda\llama-server.exe`
	cases := map[string]struct {
		path     string
		out      string // what the other build lists
		err      error
		want     uint64 // MiB
		listings int    // after two calls, the report's own included
	}{
		"the report's own build":          {path: own, want: 11000, listings: 1},
		"another build is listed once":    {path: other, out: "  CUDA0: NVIDIA GeForce RTX 4070 (12000 MiB, 10600 MiB free)\n", want: 10600, listings: 2},
		"no device of that name":          {path: other, out: "  CUDA0: Another Card (12000 MiB, 10600 MiB free)\n", listings: 2},
		"a failing listing is kept":       {path: other, err: errors.New("exit status 1"), listings: 2},
		"no build: 0 without any listing": {path: ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			path := own
			c, _ := fakeChecker(&path, "", nil)
			used := uint64(5000 * mib) // the report's free memory is live; the build's number stays its own
			clock := time.Unix(1000, 0)
			live(c, &used, &clock)
			listings := 0
			c.listDevices = func(_ context.Context, path string) ([]byte, error) {
				listings++
				if path == own {
					return []byte(rtx), nil
				}
				return []byte(tc.out), tc.err
			}
			for range 2 {
				if got := c.EngineFree(tc.path); got != tc.want*mib {
					t.Fatalf("EngineFree = %d MiB, want %d", got/mib, tc.want)
				}
			}
			if listings != tc.listings {
				t.Fatalf("listed %d times, want %d", listings, tc.listings)
			}
		})
	}
}

func TestCheckerReportsDoNotShareTheirGPU(t *testing.T) {
	path := `C:\engine\llama-server.exe`
	c, _ := fakeChecker(&path, rtx, nil)
	first := c.Get()
	want := first.GPU.FreeBytes
	first.GPU.FreeBytes = 1
	if got := c.Get().GPU.FreeBytes; got != want {
		t.Fatalf("free = %d, want %d", got, want)
	}
}

func TestCheckerFailureMeansNoGPU(t *testing.T) {
	path := `C:\engine\llama-server.exe`
	c, _ := fakeChecker(&path, "", errors.New("exit status 1"))
	r := c.Get()
	if r.GPU != nil || r.Error == "" || r.RAMBytes == 0 {
		t.Fatalf("report = %+v", r)
	}
}

func TestCheckerWithoutEngineIsNotCached(t *testing.T) {
	path := ""
	c, runs := fakeChecker(&path, "  Vulkan0: NVIDIA GeForce RTX 4070 (12000 MiB, 11000 MiB free)\n", nil)
	if r := c.Get(); r.GPU != nil || r.Error == "" || *runs != 0 {
		t.Fatalf("report = %+v, runs = %d", r, *runs)
	}
	path = `C:\engine\llama-server.exe` // main's config arrives
	if r := c.Get(); r.GPU == nil {
		t.Fatalf("report after config = %+v", r)
	}
}

func TestFreeNearAsksTheNearestExistingParent(t *testing.T) {
	root := t.TempDir()
	var asked string
	free := func(dir string) (uint64, error) { asked = dir; return 42, nil }
	n, ok := FreeNear(filepath.Join(root, "not", "made", "yet"), free)
	if !ok || n != 42 || asked != root {
		t.Fatalf("FreeNear = %d, %v, asked %q; want 42, true, %q", n, ok, asked, root)
	}
	if _, ok := FreeNear(root, func(string) (uint64, error) { return 0, errors.New("unreadable") }); ok {
		t.Fatal("an unreadable drive gave ok")
	}
	if _, ok := FreeNear("", free); ok {
		t.Fatal(`FreeNear("") gave ok`)
	}
}

func TestSystemCalls(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("measured on Windows only")
	}
	if ram, err := totalRAM(); err != nil || ram < 1<<30 {
		t.Fatalf("totalRAM = %d, %v", ram, err)
	}
	if cpu, err := cpuCores(); err != nil || cpu.Cores <= 0 {
		t.Fatalf("cpuCores = %+v, %v", cpu, err)
	}
	if free, err := DiskFree(t.TempDir()); err != nil || free == 0 {
		t.Fatalf("DiskFree = %d, %v", free, err)
	}
	if _, err := videoAdapters(); err != nil { // a CI machine may have none, which is not an error
		t.Fatalf("videoAdapters: %v", err)
	}
	_, _ = videoMemoryUsed() // CI may have no GPU counters; neither read may panic
	_, _ = videoMemoryOf([]int{os.Getpid()})
	if _, err := DiskFree(`Q:\does\not\exist`); err == nil {
		t.Fatal("DiskFree on a missing drive should fail")
	}
}

// coreRecord is a 32-byte processor-core record: relationship 0, size 32, flags 0, the class, zero padding.
func coreRecord(class byte) []byte {
	b := make([]byte, 32)
	binary.LittleEndian.PutUint32(b[4:], 32)
	b[9] = class
	return b
}

// otherRecord is a record of another relationship (2), 16 bytes long.
func otherRecord() []byte {
	b := make([]byte, 16)
	binary.LittleEndian.PutUint32(b, 2)
	binary.LittleEndian.PutUint32(b[4:], 16)
	return b
}

func records(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func TestParseCores(t *testing.T) {
	repeat := func(class byte, n int) [][]byte {
		var out [][]byte
		for range n {
			out = append(out, coreRecord(class))
		}
		return out
	}
	hybrid := append(append(repeat(1, 6), otherRecord()), repeat(0, 8)...)
	truncated := records(coreRecord(0), coreRecord(0), coreRecord(0)[:20])
	zeroSize := records(coreRecord(0), make([]byte, 32), coreRecord(0))
	tests := []struct {
		name string
		buf  []byte
		want CPU
	}{
		{"one class", records(repeat(0, 8)...), CPU{Cores: 8}},
		{"hybrid with another record between", records(hybrid...), CPU{Cores: 14, PerformanceCores: 6}},
		{"truncated last record", truncated, CPU{Cores: 2}},
		{"size 0 stops the walk", zeroSize, CPU{Cores: 1}},
		{"empty", nil, CPU{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseCores(tt.buf); got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestCheckerCPU(t *testing.T) {
	path := `C:\engine\llama-server.exe`
	c, _ := fakeChecker(&path, "", nil)
	c.cores = func() (CPU, error) { return CPU{}, errors.New("unreadable") }
	if r := c.Refresh(); r.CPU != (CPU{}) || strings.Contains(r.Error, "CPU") {
		t.Fatalf("report = %+v", r)
	}
	c.cores = func() (CPU, error) { return CPU{Cores: 14, PerformanceCores: 6}, nil }
	if r := c.Refresh(); r.CPU != (CPU{Cores: 14, PerformanceCores: 6}) {
		t.Fatalf("report = %+v", r)
	}
}

func TestReportJSONLeavesCPUOut(t *testing.T) {
	b, err := json.Marshal(Report{CPU: CPU{Cores: 4}})
	if err != nil {
		t.Fatal(err)
	}
	if s := strings.ToLower(string(b)); strings.Contains(s, "cpu") || strings.Contains(s, "cores") {
		t.Fatalf("json = %s", b)
	}
}

func TestCUDAVersion(t *testing.T) {
	// CI has no NVIDIA driver, so 0 passes as well as a real version.
	if v := CUDAVersion(); v != 0 && v < 1000 {
		t.Fatalf("CUDAVersion() = %d, want 0 or at least 1000", v)
	}
}
