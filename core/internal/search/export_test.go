package search

import (
	"testing"
	"time"
)

// SetReadDeadline shortens the reading deadline for one test.
func SetReadDeadline(t *testing.T, d time.Duration) {
	t.Helper()
	old := readDeadline
	readDeadline = d
	t.Cleanup(func() { readDeadline = old })
}
