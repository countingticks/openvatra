package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/engine"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/provider/llamacpp"
	"github.com/countingticks/openvatra/core/internal/store"
)

// openFitStore is an empty store in a temporary folder, closed when the test ends.
func openFitStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.Open(t.TempDir(), event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

var (
	fitKey   = store.FitModel{ModelID: "qwen", Args: "--jinja", FileBytes: 1000, FileMtime: time.Unix(1700000000, 5)}
	fitPlace = store.FitPlace{Context: 8192, Placement: "gpu"}
)

func recordMemory(t *testing.T, db *store.Store, m store.FitModel, p store.FitPlace, vram int64) {
	t.Helper()
	if err := db.RecordFitMemory(context.Background(), m, p, vram, 1, 0); err != nil {
		t.Fatal(err)
	}
}

func vramOf(t *testing.T, rows *fitRows, key store.FitModel) []int64 {
	t.Helper()
	got, err := rows.For(key)
	if err != nil {
		t.Fatal(err)
	}
	out := []int64{}
	for _, r := range got {
		out = append(out, r.VRAMBytes)
	}
	return out
}

func TestFitRowsMatchTheWholeKey(t *testing.T) {
	db := openFitStore(t)
	recordMemory(t, db, fitKey, fitPlace, 10)
	// Each other key at its own place, so recordFit's stale-row delete leaves the first row alone.
	others := map[string]func(store.FitModel) store.FitModel{
		"args":       func(m store.FitModel) store.FitModel { m.Args = ""; return m },
		"projector":  func(m store.FitModel) store.FitModel { m.Projector = true; return m },
		"file size":  func(m store.FitModel) store.FitModel { m.FileBytes++; return m },
		"file mtime": func(m store.FitModel) store.FitModel { m.FileMtime = m.FileMtime.Add(1); return m },
	}
	ctx := 16384
	for _, change := range others {
		recordMemory(t, db, change(fitKey), store.FitPlace{Context: ctx, Placement: "gpu"}, 20)
		ctx *= 2
	}

	if got := vramOf(t, newFitRows(db), fitKey); len(got) != 1 || got[0] != 10 {
		t.Errorf("rows for the key = %v, want only [10]: rows of another args, projector or file are left out", got)
	}
}

func TestFitRowsReadTheDatabaseUntilInvalidated(t *testing.T) {
	db := openFitStore(t)
	rows := newFitRows(db)
	if got := vramOf(t, rows, fitKey); len(got) != 0 {
		t.Fatalf("empty store: rows = %v", got)
	}
	recordMemory(t, db, fitKey, fitPlace, 10)
	if got := vramOf(t, rows, fitKey); len(got) != 0 {
		t.Errorf("before Invalidate: rows = %v, want the first read's none", got)
	}
	rows.Invalidate()
	if got := vramOf(t, rows, fitKey); len(got) != 1 || got[0] != 10 {
		t.Errorf("after Invalidate: rows = %v, want [10]", got)
	}
}

func TestFitRowsKeepNothingAfterAReadError(t *testing.T) {
	db, err := store.Open(t.TempDir(), event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	rows := newFitRows(db)
	db.Close()
	for i := range 2 { // the failed read kept nothing, so the second For reads (and fails) again
		if got, err := rows.For(fitKey); err == nil {
			t.Fatalf("For #%d over a closed store = %v, want an error", i+1, got)
		}
	}
}

func TestRecordFuncMakesItsRowVisible(t *testing.T) {
	db := openFitStore(t)
	rows := newFitRows(db)
	path := filepath.Join(t.TempDir(), "qwen.gguf")
	if err := os.WriteFile(path, make([]byte, 1000), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := engine.Spec{Model: "qwen", Path: path, Context: 8192, Shape: engine.Shape{FileBytes: 1000}, CacheV: "q4_0"}
	key, err := fitModelKey(spec)
	if err != nil {
		t.Fatal(err)
	}
	if got := vramOf(t, rows, key); len(got) != 0 {
		t.Fatalf("before the record: rows = %v", got)
	}

	recordFunc(db, rows, slog.New(slog.NewTextHandler(io.Discard, nil)))(llamacpp.Measurement{
		Spec: spec, Memory: engine.Resources{VRAMBytes: 10, RAMBytes: 1, Known: true, Source: "measured"},
	})
	if got := vramOf(t, rows, key); len(got) != 1 || got[0] != 10 {
		t.Errorf("after the record: rows = %v, want [10]", got)
	}
	got, err := rows.For(key)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].CacheK != "q8_0" || got[0].CacheV != "q4_0" {
		t.Errorf("after the record: rows = %+v, want one at q8_0/q4_0", got)
	}
}
