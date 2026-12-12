//go:build windows

package hw

import (
	"fmt"
	"runtime"
	"slices"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Both DLLs go through the lazy system loader, which only loads from the system folder.
var (
	procCreateDXGIFactory1      = windows.NewLazySystemDLL("dxgi.dll").NewProc("CreateDXGIFactory1")
	pdh                         = windows.NewLazySystemDLL("pdh.dll")
	procPdhOpenQuery            = pdh.NewProc("PdhOpenQueryW")
	procPdhAddEnglishCounter    = pdh.NewProc("PdhAddEnglishCounterW")
	procPdhCollectQueryData     = pdh.NewProc("PdhCollectQueryData")
	procPdhGetFormattedCtrArray = pdh.NewProc("PdhGetFormattedCounterArrayW")
	procPdhCloseQuery           = pdh.NewProc("PdhCloseQuery")
)

const (
	dxgiErrorNotFound = 0x887A0002
	dxgiAdapterSoft   = 2 // DXGI_ADAPTER_FLAG_SOFTWARE
	pdhMoreData       = 0x800007D2
	pdhFmtLarge       = 0x400
)

// comObject is any COM interface pointer: its first word points at the table of methods.
// Typed pointers keep `go vet` quiet where a uintptr round trip would not.
type comObject struct{ vtbl *[16]uintptr }

// release is IUnknown::Release (index 2).
func (o *comObject) release() { syscall.SyscallN(o.vtbl[2], uintptr(unsafe.Pointer(o))) }

// Every uintptr(unsafe.Pointer(&x)) below sits in the argument list of the syscall itself (SyscallN, or
// LazyProc.Call, which is marked go:uintptrescapes). Only there does Go keep x alive and in place; through a
// helper taking ...uintptr, a stack that grows would leave Windows writing to the old copy.

// adapterDesc1 mirrors DXGI_ADAPTER_DESC1.
type adapterDesc1 struct {
	Description           [128]uint16
	VendorID, DeviceID    uint32
	SubSysID, Revision    uint32
	DedicatedVideoMemory  uintptr
	DedicatedSystemMemory uintptr
	SharedSystemMemory    uintptr
	LuidLow               uint32
	LuidHigh              int32
	Flags                 uint32
}

// videoAdapters lists DXGI's hardware adapters in its order.
func videoAdapters() ([]adapter, error) {
	if err := procCreateDXGIFactory1.Find(); err != nil {
		return nil, err
	}
	iid := windows.GUID{Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba, Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
	var factory *comObject
	if r, _, _ := procCreateDXGIFactory1.Call(uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&factory))); r != 0 {
		return nil, fmt.Errorf("CreateDXGIFactory1: 0x%08X", uint32(r))
	}
	defer factory.release()

	var out []adapter
	for i := 0; ; i++ {
		var a *comObject
		r, _, _ := syscall.SyscallN(factory.vtbl[12], uintptr(unsafe.Pointer(factory)), uintptr(i), uintptr(unsafe.Pointer(&a))) // EnumAdapters1
		hr := uint32(r)
		if hr == dxgiErrorNotFound {
			return out, nil
		}
		if hr != 0 {
			return nil, fmt.Errorf("EnumAdapters1: 0x%08X", hr)
		}
		var d adapterDesc1
		r, _, _ = syscall.SyscallN(a.vtbl[10], uintptr(unsafe.Pointer(a)), uintptr(unsafe.Pointer(&d))) // GetDesc1
		hr = uint32(r)
		a.release()
		if hr != 0 {
			return nil, fmt.Errorf("GetDesc1: 0x%08X", hr)
		}
		if d.Flags&dxgiAdapterSoft != 0 {
			continue
		}
		out = append(out, adapter{
			luid:           uint64(uint32(d.LuidHigh))<<32 | uint64(d.LuidLow),
			name:           windows.UTF16ToString(d.Description[:]),
			dedicatedBytes: uint64(d.DedicatedVideoMemory),
		})
	}
}

// videoMemoryUsed is the dedicated video memory in use, by adapter LUID, summed over the physical adapters of one
// LUID. An adapter with no counter has no key.
func videoMemoryUsed() (map[uint64]uint64, error) {
	values, err := readCounter(`\GPU Adapter Memory(*)\Dedicated Usage`)
	if err != nil {
		return nil, err
	}
	used := map[uint64]uint64{}
	for _, v := range values {
		if luid, ok := adapterOf(v.instance); ok {
			used[luid] += v.value
		}
	}
	return used, nil
}

// videoMemoryOf is the dedicated video memory the processes pids hold, by adapter LUID. No pids: an empty map,
// without a read.
func videoMemoryOf(pids []int) (map[uint64]uint64, error) {
	held := map[uint64]uint64{}
	if len(pids) == 0 {
		return held, nil
	}
	values, err := readCounter(`\GPU Process Memory(*)\Dedicated Usage`)
	if err != nil {
		return nil, err
	}
	for _, v := range values {
		if pid, luid, ok := processOf(v.instance); ok && slices.Contains(pids, pid) {
			held[luid] += v.value
		}
	}
	return held, nil
}

// pdhItem mirrors PDH_FMT_COUNTERVALUE_ITEM_W for the large-integer format.
type pdhItem struct {
	name   *uint16
	status uint32
	value  int64 // after 4 bytes of padding
}

// readCounter reads the values of one wildcard counter now. Items with a bad status, a negative value or an
// unreadable name are skipped.
func readCounter(path string) ([]counterValue, error) {
	for _, p := range []*windows.LazyProc{procPdhOpenQuery, procPdhAddEnglishCounter, procPdhCollectQueryData, procPdhGetFormattedCtrArray, procPdhCloseQuery} {
		if err := p.Find(); err != nil {
			return nil, err
		}
	}
	var query uintptr
	if r, _, _ := procPdhOpenQuery.Call(0, 0, uintptr(unsafe.Pointer(&query))); r != 0 {
		return nil, fmt.Errorf("PdhOpenQuery: 0x%08X", uint32(r))
	}
	defer procPdhCloseQuery.Call(query)

	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var counter uintptr
	if r, _, _ := procPdhAddEnglishCounter.Call(query, uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&counter))); r != 0 {
		return nil, fmt.Errorf("PdhAddEnglishCounter: 0x%08X", uint32(r))
	}
	if r, _, _ := procPdhCollectQueryData.Call(query); r != 0 {
		return nil, fmt.Errorf("PdhCollectQueryData: 0x%08X", uint32(r))
	}

	var size, count uint32
	r, _, _ := procPdhGetFormattedCtrArray.Call(counter, pdhFmtLarge, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), 0)
	if uint32(r) != pdhMoreData {
		if r == 0 { // nothing to read
			return nil, nil
		}
		return nil, fmt.Errorf("PdhGetFormattedCounterArray: 0x%08X", uint32(r))
	}
	// The names follow the items in the same buffer; items first so the buffer is aligned for them.
	itemSize := unsafe.Sizeof(pdhItem{})
	buf := make([]pdhItem, (uintptr(size)+itemSize-1)/itemSize)
	r, _, _ = procPdhGetFormattedCtrArray.Call(counter, pdhFmtLarge, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&buf[0])))
	if r != 0 {
		return nil, fmt.Errorf("PdhGetFormattedCounterArray: 0x%08X", uint32(r))
	}
	var out []counterValue
	for _, it := range buf[:min(int(count), len(buf))] {
		if (it.status != 0 && it.status != 1) || it.value < 0 || it.name == nil {
			continue
		}
		out = append(out, counterValue{instance: windows.UTF16PtrToString(it.name), value: uint64(it.value)})
	}
	runtime.KeepAlive(buf)
	return out, nil
}
