//go:build windows

package secret

import (
	"bytes"
	"errors"
	"testing"
)

func TestProtectRoundTrips(t *testing.T) {
	plain := []byte("BSA-plain-key-0123456789")
	blob, err := Protect(plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(blob, plain) {
		t.Error("the blob contains the plain bytes")
	}
	got, err := Unprotect(blob)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Errorf("Unprotect = %q, want %q", got, plain)
	}
}

func TestUnprotectGarbageIsUnreadable(t *testing.T) {
	if _, err := Unprotect([]byte("garbage")); !errors.Is(err, ErrUnreadable) {
		t.Errorf("Unprotect(garbage) = %v, want ErrUnreadable", err)
	}
}
