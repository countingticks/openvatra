//go:build !windows

package hw

import (
	"errors"
	"os/exec"
)

// OpenVatra ships for Windows only. These stand-ins keep `go vet` and the tests working on other systems.

var errUnsupported = errors.New("only measured on Windows")

func totalRAM() (uint64, error) { return 0, errUnsupported }

func cpuCores() (CPU, error) { return CPU{}, errUnsupported }

// DiskFree is the space the current user may still write on the drive that holds dir.
func DiskFree(dir string) (uint64, error) { return 0, errUnsupported }

// CUDAVersion is the newest CUDA version the NVIDIA driver supports; 0 off Windows.
func CUDAVersion() int { return 0 }

func videoAdapters() ([]adapter, error) { return nil, errUnsupported }

func videoMemoryUsed() (map[uint64]uint64, error) { return nil, errUnsupported }

func videoMemoryOf(pids []int) (map[uint64]uint64, error) { return nil, errUnsupported }

func readCounter(path string) ([]counterValue, error) { return nil, errUnsupported }

func hideWindow(cmd *exec.Cmd) {}
