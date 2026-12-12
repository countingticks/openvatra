// Package hw measures what the PC has for running models: the GPU llama.cpp can use, total RAM and free disk.
package hw

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// listTimeout bounds `llama-server --list-devices`; a hung driver must not hang the check.
const listTimeout = 15 * time.Second

const mib = 1 << 20

// Vendors, as the UI receives them.
const (
	VendorNVIDIA = "nvidia"
	VendorAMD    = "amd"
	VendorIntel  = "intel"
	VendorOther  = "other"
)

// GPU is one device as llama.cpp reports it.
type GPU struct {
	Name       string `json:"name"`
	Vendor     string `json:"vendor"`
	TotalBytes uint64 `json:"totalBytes"`
	FreeBytes  uint64 `json:"freeBytes"`
	// Live: FreeBytes is what Windows says is free now. False means llama.cpp's own number, which doesn't see
	// other programs.
	Live bool `json:"-"`
	// OwnBytes is what core's chat servers hold; a new chat model replaces them, so it may use this too. 0 unless Live.
	OwnBytes uint64 `json:"-"`
}

// AvailableBytes is what a new chat model can use: the free memory and what the one it replaces gives back.
func (g GPU) AvailableBytes() uint64 { return g.FreeBytes + g.OwnBytes }

// CPU is what core reads of the processor. Cores are physical cores; PerformanceCores is 0 unless the CPU is hybrid
// (performance and efficiency cores), then it is the number of the fastest class.
type CPU struct {
	Cores            int
	PerformanceCores int
}

// Report is the JSON of GET /api/hardware. GPU is null when there is none (or the check failed); Error says why a
// part could not be measured, in words fit for the UI. The details go to the log.
type Report struct {
	GPU      *GPU   `json:"gpu"`
	RAMBytes uint64 `json:"ramBytes"`
	// CPU is for core's own launch tuning; /api/hardware does not carry it.
	CPU   CPU    `json:"-"`
	Error string `json:"error,omitempty"`
}

// deviceLine matches "  Vulkan0: NVIDIA GeForce RTX 4070 SUPER (12213 MiB, 11033 MiB free)". The name is greedy
// and the memory group is anchored at the end, so names with their own brackets ("Radeon(TM)") still parse.
var deviceLine = regexp.MustCompile(`^(\S+):\s+(.*\S)\s+\((\d+) MiB, (\d+) MiB free\)$`)

// ParseDevices reads the output of `llama-server --list-devices`. Lines that are not a device (the header, driver
// logs) are skipped, so an empty result means "no GPU".
func ParseDevices(out []byte) []GPU {
	var gpus []GPU
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		m := deviceLine.FindStringSubmatch(strings.TrimSpace(sc.Text()))
		if m == nil {
			continue
		}
		total, err1 := strconv.ParseUint(m[3], 10, 64)
		free, err2 := strconv.ParseUint(m[4], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		gpus = append(gpus, GPU{Name: m[2], Vendor: vendorOf(m[2]), TotalBytes: total * mib, FreeBytes: free * mib})
	}
	return gpus
}

// vendorOf guesses the vendor from the device name; the fit rule only needs it for advice (e.g. the CUDA offer).
func vendorOf(name string) string {
	for _, word := range strings.Fields(strings.ToLower(name)) {
		switch word {
		case "nvidia", "geforce", "quadro", "tesla":
			return VendorNVIDIA
		case "amd", "radeon", "amd(r)", "radeon(tm)":
			return VendorAMD
		case "intel", "intel(r)":
			return VendorIntel
		}
	}
	return VendorOther
}

// best is the GPU with the most memory: the one a model would be put on. Ties keep llama.cpp's order.
func best(gpus []GPU) *GPU {
	var pick *GPU
	for i := range gpus {
		if pick == nil || gpus[i].TotalBytes > pick.TotalBytes {
			pick = &gpus[i]
		}
	}
	return pick
}

// usedMaxAge is how old the video memory reading may get before Get reads it again.
const usedMaxAge = time.Second

// slowPart is what changes rarely: RAM, CPU, llama.cpp's device list (with the engine path it came from) and the
// DXGI adapters. listFailed keeps a failed listing from being repeated on every Get.
type slowPart struct {
	path       string
	ram        uint64
	cpu        CPU
	devices    []GPU
	adapters   []adapter
	listFailed bool
	// What the UI is told: memProblem for the RAM size, listProblem for the engine or its device list.
	memProblem  bool
	listProblem string
}

// Checker keeps the slow part until Refresh (or a new engine path) and the video memory in use for 1 s, so opening
// the UI never waits on llama-server and the free memory shown is the memory of the moment.
type Checker struct {
	serverPath func() string // read live: the engine can change while core runs
	chatPIDs   func() []int  // core's chat servers; called with mu held
	log        *slog.Logger
	// Seams for tests.
	listDevices func(ctx context.Context, path string) ([]byte, error)
	ram         func() (uint64, error)
	cores       func() (CPU, error)
	adapters    func() ([]adapter, error)
	used        func() (map[uint64]uint64, error)
	own         func(pids []int) (map[uint64]uint64, error)
	now         func() time.Time

	mu   sync.Mutex // held while measuring, so parallel requests share one run
	slow *slowPart
	// What builds other than the report's list, by path; nil devices when the listing failed.
	otherBuilds map[string][]GPU
	// The live reading: the memory in use and core's own part of it, by adapter; nil when a read failed.
	usedNow, ownNow map[uint64]uint64
	usedAt          time.Time
	haveUsed        bool
	// Whether the last adapter list or counter read failed, so a failure is logged once, not on every read.
	adaptersFailing, usedFailing, ownFailing bool
	listed                                   bool // devices were just listed: the next report logs the check
}

// NewChecker returns a Checker that runs the llama-server at serverPath(). chatPIDs are core's running chat servers,
// whose memory a new chat model may use; nil = none.
func NewChecker(serverPath func() string, chatPIDs func() []int, log *slog.Logger) *Checker {
	if chatPIDs == nil {
		chatPIDs = func() []int { return nil }
	}
	return &Checker{serverPath: serverPath, chatPIDs: chatPIDs, log: log, listDevices: runListDevices, ram: totalRAM,
		cores: cpuCores, adapters: videoAdapters, used: videoMemoryUsed, own: videoMemoryOf, now: time.Now}
}

// Get returns the report: the slow part is measured when there is none or the engine changed, the video memory in
// use when the last reading is 1 s old.
func (c *Checker) Get() Report {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.report(c.current())
}

// EngineFree is the free memory the llama-server at path reports for the report's GPU; 0 when it can't say. Builds
// report different numbers, none of which sees other programs, and a build's number is the same whatever is loaded
// (decision 73), so a path other than the report's is listed once per core run, a failure included.
func (c *Checker) EngineFree(path string) uint64 {
	if path == "" {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	slow := c.current()
	gpu := c.report(slow).GPU
	if gpu == nil {
		return 0
	}
	devices := slow.devices
	if path != slow.path {
		devices = c.devicesOf(path)
	}
	for _, d := range devices {
		if d.Name == gpu.Name {
			return d.FreeBytes
		}
	}
	return 0
}

// devicesOf is what the build at path lists, asked once. Runs with c.mu held.
func (c *Checker) devicesOf(path string) []GPU {
	devices, known := c.otherBuilds[path]
	if known {
		return devices
	}
	ctx, cancel := context.WithTimeout(context.Background(), listTimeout)
	defer cancel()
	out, err := c.listDevices(ctx, path)
	if err != nil {
		c.log.Warn("hardware check: listing a build's devices failed", "path", path, "err", err)
	} else {
		devices = ParseDevices(out)
	}
	if c.otherBuilds == nil {
		c.otherBuilds = map[string][]GPU{}
	}
	c.otherBuilds[path] = devices
	return devices
}

// current is the slow part, with the live reading brought up to date. Runs with c.mu held.
func (c *Checker) current() *slowPart {
	path := c.serverPath()
	slow := c.slow
	if slow == nil || slow.path != path {
		slow = c.measure(path, c.readAdapters(), true)
	}
	if !c.haveUsed || c.now().Sub(c.usedAt) >= usedMaxAge {
		c.readUsed()
	}
	return slow
}

// Refresh measures again, e.g. after the engine changed. It lists the devices again (starting llama-server) only
// when the path or the adapters changed or the last listing failed.
func (c *Checker) Refresh() Report {
	c.mu.Lock()
	defer c.mu.Unlock()
	path := c.serverPath()
	adapters := c.readAdapters()
	prev := c.slow
	relist := prev == nil || prev.path != path || prev.listFailed || !sameAdapters(prev.adapters, adapters)
	slow := c.measure(path, adapters, relist)
	c.readUsed()
	return c.report(slow)
}

func sameAdapters(a, b []adapter) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].luid != b[i].luid {
			return false
		}
	}
	return true
}

// readAdapters lists the DXGI adapters; a failure only costs the live number.
func (c *Checker) readAdapters() []adapter {
	adapters, err := c.adapters()
	if err != nil {
		if !c.adaptersFailing {
			c.log.Info("hardware check: video adapters unreadable", "err", err)
		}
		c.adaptersFailing = true
		return nil
	}
	c.adaptersFailing = false
	return adapters
}

// readUsed reads the video memory in use, then core's own part of it; a failure only costs the live number, or leaves
// core's part at 0. Both are kept as one reading: the pids of now with a usage from before an unload would count core's
// own memory as another program's.
func (c *Checker) readUsed() {
	c.usedNow, c.usedAt, c.haveUsed = c.readInUse(), c.now(), true
	c.ownNow = nil
	if c.usedNow != nil {
		c.ownNow = c.readOwn()
	}
}

func (c *Checker) readOwn() map[uint64]uint64 {
	own, err := c.own(c.chatPIDs())
	if err != nil {
		if !c.ownFailing {
			c.log.Info("hardware check: video memory of the chat server unreadable", "err", err)
		}
		c.ownFailing = true
		return nil
	}
	c.ownFailing = false
	return own
}

func (c *Checker) readInUse() map[uint64]uint64 {
	used, err := c.used()
	if err != nil {
		if !c.usedFailing {
			c.log.Info("hardware check: video memory use unreadable", "err", err)
		}
		c.usedFailing = true
		return nil
	}
	c.usedFailing = false
	return used
}

// report is the slow part and the live reading put together; every call makes its own GPU. Runs with c.mu held.
func (c *Checker) report(s *slowPart) Report {
	r := Report{RAMBytes: s.ram, CPU: s.cpu}
	var problems []string
	if s.memProblem {
		problems = append(problems, "could not read the memory size")
	}
	if s.listProblem != "" {
		problems = append(problems, s.listProblem)
	}
	r.Error = strings.Join(problems, "; ")
	r.GPU = pickGPU(s.devices, s.adapters, c.usedNow, c.ownNow)
	if c.listed {
		c.listed = false
		if r.GPU == nil {
			c.log.Info("hardware check: no GPU reported")
		} else {
			c.log.Info("hardware check", "gpu", r.GPU.Name, "vramMiB", r.GPU.TotalBytes/mib, "freeMiB", r.GPU.FreeBytes/mib,
				"live", r.GPU.Live, "ramMiB", r.RAMBytes/mib)
		}
	}
	return r
}

// measure runs with c.mu held. It lists the devices again only when relist is set, else it keeps the earlier list.
func (c *Checker) measure(path string, adapters []adapter, relist bool) *slowPart {
	s := &slowPart{path: path, adapters: adapters}
	if ram, err := c.ram(); err != nil {
		c.log.Warn("hardware check: memory size unreadable", "err", err)
		s.memProblem = true
	} else {
		s.ram = ram
	}

	if cpu, err := c.cores(); err != nil {
		c.log.Info("hardware check: CPU cores unreadable", "err", err)
	} else {
		s.cpu = cpu
	}

	switch {
	case path == "":
		s.listProblem = "no engine is set yet"
	case !relist:
		s.devices, s.listFailed, s.listProblem = c.slow.devices, c.slow.listFailed, c.slow.listProblem
	default:
		ctx, cancel := context.WithTimeout(context.Background(), listTimeout)
		out, err := c.listDevices(ctx, path)
		cancel()
		c.listed = true
		if err != nil {
			c.log.Warn("hardware check: listing devices failed", "path", path, "err", err)
			s.listProblem = "no GPU found: the engine could not list devices"
			s.listFailed = true
		} else {
			s.devices = ParseDevices(out)
		}
	}
	// Before main sends the config there is no engine to ask; don't keep that answer past the next request.
	if path != "" {
		c.slow = s
	}
	return s
}

// parseCores reads the records GetLogicalProcessorInformationEx(RelationProcessorCore) returns. Each starts with
// Relationship (uint32) and Size (uint32); a processor-core record (Relationship 0) then holds Flags and
// EfficiencyClass bytes. It is platform-independent so tests can feed it bytes.
func parseCores(buf []byte) CPU {
	var classes []byte
	for off := 0; off+8 <= len(buf); {
		size := int(binary.LittleEndian.Uint32(buf[off+4:]))
		if size < 10 || off+size > len(buf) {
			break
		}
		if binary.LittleEndian.Uint32(buf[off:]) == 0 {
			classes = append(classes, buf[off+9])
		}
		off += size
	}
	cpu := CPU{Cores: len(classes)}
	var top byte
	hybrid := false
	for _, c := range classes {
		if c != classes[0] {
			hybrid = true
		}
		top = max(top, c)
	}
	if hybrid {
		for _, c := range classes {
			if c == top {
				cpu.PerformanceCores++
			}
		}
	}
	return cpu
}

func runListDevices(ctx context.Context, path string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, path, "--list-devices")
	hideWindow(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("no answer within %s", listTimeout)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// FreeNear is the free space on the drive of dir, asking the nearest folder above it that exists; false when dir
// is "" or the drive is unreadable. The folder may not exist yet: it is made on the first download.
func FreeNear(dir string, diskFree func(string) (uint64, error)) (uint64, bool) {
	if dir == "" {
		return 0, false
	}
	for d := filepath.Clean(dir); ; {
		if _, err := os.Stat(d); err == nil {
			n, err := diskFree(d)
			return n, err == nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			return 0, false
		}
		d = parent
	}
}
