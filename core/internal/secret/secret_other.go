//go:build !windows

package secret

import "errors"

// OpenVatra ships for Windows only. These stand-ins keep `go vet` and the tests
// working on other systems.

func Protect(data []byte) ([]byte, error) { return nil, errors.ErrUnsupported }

func Unprotect(blob []byte) ([]byte, error) { return nil, errors.ErrUnsupported }
