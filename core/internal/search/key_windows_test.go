//go:build windows

package search_test

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/countingticks/openvatra/core/internal/search"
)

func TestKeyFileIsEncryptedAndReadBack(t *testing.T) {
	f := newFixture(t, "brave")
	const key = "BSA-0123456789abcdef"
	setKey(t, f.svc, key)
	raw, err := os.ReadFile(filepath.Join(f.dir, "secrets", "search.key"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(key)) {
		t.Error("the key file contains the key in plain text")
	}
	again := search.New(search.Config{Dir: f.dir, Settings: f.current})
	if !again.Status().KeySet {
		t.Error("a new Service on the same folder: KeySet false, want true")
	}
}

func TestGarbageKeyFileReadsAsNoKey(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secrets", "search.key"), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	brave := func() search.SearchSettings { return search.SearchSettings{Provider: "brave"} }
	svc := search.New(search.Config{Dir: dir, Settings: brave, Logger: slog.New(slog.NewTextHandler(&log, nil))})
	for range 2 {
		if svc.Status().KeySet {
			t.Error("KeySet true for a garbage key file")
		}
	}
	if n := strings.Count(log.String(), "search key unreadable; save it again"); n != 1 {
		t.Errorf("%d warnings, want 1:\n%s", n, log.String())
	}
	if strings.Contains(log.String(), "garbage") || strings.Contains(log.String(), dir) {
		t.Errorf("the warning names the contents or the path:\n%s", log.String())
	}
}
