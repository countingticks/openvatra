package store

import (
	"context"
	"errors"
	"os"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"testing/fstest"
	"time"

	"github.com/countingticks/openvatra/core/internal/event"
)

// embeddedUpTo is the embedded migrations 0001 to n, under the same root: a database as an older build left it.
func embeddedUpTo(t *testing.T, n int) fstest.MapFS {
	t.Helper()
	entries, err := embedded.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	out := fstest.MapFS{}
	for _, e := range entries {
		if v, err := strconv.Atoi(e.Name()[:4]); err == nil && v <= n {
			data, err := embedded.ReadFile("migrations/" + e.Name())
			if err != nil {
				t.Fatal(err)
			}
			out["migrations/"+e.Name()] = &fstest.MapFile{Data: data}
		}
	}
	return out
}

func fitFixture() (FitModel, FitPlace) {
	return FitModel{ModelID: "qwen", Args: "--jinja", FileBytes: 1000, FileMtime: time.Unix(1700000000, 5)},
		FitPlace{Context: 32768, Placement: "gpu"}
}

// stored is p as it reads back: no speculative mode is off, no cache type is q8_0.
func stored(p FitPlace) FitPlace {
	if p.Speculative == "" {
		p.Speculative = "off"
	}
	if p.CacheK == "" {
		p.CacheK = "q8_0"
	}
	if p.CacheV == "" {
		p.CacheV = "q8_0"
	}
	return p
}

// sameFits compares ignoring order and the measured time.
func sameFits(t *testing.T, got []ModelFit, want ...ModelFit) {
	t.Helper()
	for i := range got {
		got[i].MeasuredAt = time.Time{}
	}
	key := func(f ModelFit) string {
		return f.Placement + string(rune(f.Layers+'0')) + f.Speculative + f.CacheK + f.CacheV
	}
	slices.SortFunc(got, func(a, b ModelFit) int { return compareStrings(key(a), key(b)) })
	slices.SortFunc(want, func(a, b ModelFit) int { return compareStrings(key(a), key(b)) })
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("fits = %+v, want %+v", got, want)
	}
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func TestModelFitMemoryAndSpeedMakeOneRow(t *testing.T) {
	s := newStore(t)
	m, p := fitFixture()
	must(0, s.RecordFitMemory(ctx, m, p, 6000, 2000, 0))
	must(0, s.RecordFitSpeed(ctx, m, p, 23.6))
	got := must(fitsOf(ctx, s, m))
	if len(got) != 1 {
		t.Fatalf("fits = %+v, want one row", got)
	}
	// The fixed clock moves 1 s per call: the speed write is the second.
	if want := time.Date(2026, 11, 4, 12, 0, 2, 0, time.UTC); !got[0].MeasuredAt.Equal(want) {
		t.Fatalf("measured at %v, want %v", got[0].MeasuredAt, want)
	}
	sameFits(t, got, ModelFit{FitPlace: stored(p), Memory: true, VRAMBytes: 6000, RAMBytes: 2000, TokensPerSecond: 23.6})
}

func TestModelFitSpeedFirstHasNoMemory(t *testing.T) {
	s := newStore(t)
	m, p := fitFixture()
	must(0, s.RecordFitSpeed(ctx, m, p, 12))
	sameFits(t, must(fitsOf(ctx, s, m)), ModelFit{FitPlace: stored(p), TokensPerSecond: 12})
}

func TestModelFitLaterWriteKeepsTheOtherMeasurement(t *testing.T) {
	m, p := fitFixture()
	t.Run("memory keeps the speed", func(t *testing.T) {
		s := newStore(t)
		must(0, s.RecordFitSpeed(ctx, m, p, 12))
		must(0, s.RecordFitMemory(ctx, m, p, 6000, 2000, 0))
		sameFits(t, must(fitsOf(ctx, s, m)), ModelFit{FitPlace: stored(p), Memory: true, VRAMBytes: 6000, RAMBytes: 2000, TokensPerSecond: 12})
	})
	t.Run("speed keeps the memory", func(t *testing.T) {
		s := newStore(t)
		must(0, s.RecordFitMemory(ctx, m, p, 6000, 2000, 0))
		must(0, s.RecordFitSpeed(ctx, m, p, 15))
		sameFits(t, must(fitsOf(ctx, s, m)), ModelFit{FitPlace: stored(p), Memory: true, VRAMBytes: 6000, RAMBytes: 2000, TokensPerSecond: 15})
	})
}

func TestModelFitNewFileTimeReplacesTheRow(t *testing.T) {
	s := newStore(t)
	m, p := fitFixture()
	must(0, s.RecordFitSpeed(ctx, m, p, 12))
	m.FileMtime = m.FileMtime.Add(time.Second)
	must(0, s.RecordFitMemory(ctx, m, p, 6000, 2000, 0))
	sameFits(t, must(fitsOf(ctx, s, m)), ModelFit{FitPlace: stored(p), Memory: true, VRAMBytes: 6000, RAMBytes: 2000})
}

func TestAllModelFitsKeepEachRowsModel(t *testing.T) {
	s := newStore(t)
	m, p := fitFixture()
	other := m
	other.ModelID, other.Projector, other.Args = "other", true, ""
	// Two models, each with two file stamps. A new stamp replaces the row at the same place, so the second stamp is
	// written at another place and both rows stay.
	newer := func(m FitModel) FitModel { m.FileBytes, m.FileMtime = m.FileBytes+1, m.FileMtime.Add(1); return m }
	q := FitPlace{Context: 8192, Placement: "cpu"}
	written := []StoredFit{
		{Model: m, ModelFit: ModelFit{FitPlace: stored(p), Memory: true, VRAMBytes: 1, RAMBytes: 2}},
		{Model: newer(m), ModelFit: ModelFit{FitPlace: stored(q), Memory: true, VRAMBytes: 3, RAMBytes: 4}},
		{Model: other, ModelFit: ModelFit{FitPlace: stored(p), Memory: true, VRAMBytes: 5, RAMBytes: 6}},
		{Model: newer(other), ModelFit: ModelFit{FitPlace: stored(q), Memory: true, VRAMBytes: 7, RAMBytes: 8}},
	}
	for _, w := range written {
		must(0, s.RecordFitMemory(ctx, w.Model, w.FitPlace, w.VRAMBytes, w.RAMBytes, 0))
	}

	got := must(s.AllModelFits(ctx))
	if len(got) != len(written) {
		t.Fatalf("rows = %+v, want %d", got, len(written))
	}
	for _, w := range written {
		found := false
		for _, g := range got {
			g.MeasuredAt = time.Time{}
			if sameFitModel(g.Model, w.Model) && reflect.DeepEqual(g.ModelFit, w.ModelFit) {
				found = true
			}
		}
		if !found {
			t.Errorf("no row %+v in %+v", w, got)
		}
	}
}

// sameFitModel is the rule a reader matches rows by: the file time to the nanosecond, whatever its location.
func sameFitModel(a, b FitModel) bool {
	return a.ModelID == b.ModelID && a.Projector == b.Projector && a.Args == b.Args && a.FileBytes == b.FileBytes &&
		a.FileMtime.UnixNano() == b.FileMtime.UnixNano()
}

// fitsOf is the AllModelFits rows measured for m.
func fitsOf(ctx context.Context, s *Store, m FitModel) ([]ModelFit, error) {
	all, err := s.AllModelFits(ctx)
	if err != nil {
		return nil, err
	}
	var fits []ModelFit
	for _, f := range all {
		if sameFitModel(f.Model, m) {
			fits = append(fits, f.ModelFit)
		}
	}
	return fits, nil
}

func TestModelFitsPerPlaceAndModel(t *testing.T) {
	s := newStore(t)
	m, p := fitFixture()
	experts := FitPlace{Context: 8192, Placement: "experts"}
	must(0, s.RecordFitMemory(ctx, m, p, 1, 2, 0))
	must(0, s.RecordFitMemory(ctx, m, experts, 3, 4, 0))
	m2 := m
	m2.ModelID = "other"
	must(0, s.RecordFitMemory(ctx, m2, p, 5, 6, 0))
	sameFits(t, must(fitsOf(ctx, s, m)),
		ModelFit{FitPlace: stored(p), Memory: true, VRAMBytes: 1, RAMBytes: 2},
		ModelFit{FitPlace: stored(experts), Memory: true, VRAMBytes: 3, RAMBytes: 4})
}

func TestModelFitLayersAreSeparateRows(t *testing.T) {
	s := newStore(t)
	m, _ := fitFixture()
	twelve := FitPlace{Context: 8192, Placement: "layers", Layers: 12}
	twenty := FitPlace{Context: 8192, Placement: "layers", Layers: 20}
	must(0, s.RecordFitMemory(ctx, m, twelve, 1, 2, 0))
	must(0, s.RecordFitMemory(ctx, m, twenty, 3, 4, 0))
	sameFits(t, must(fitsOf(ctx, s, m)),
		ModelFit{FitPlace: stored(twelve), Memory: true, VRAMBytes: 1, RAMBytes: 2},
		ModelFit{FitPlace: stored(twenty), Memory: true, VRAMBytes: 3, RAMBytes: 4})
}

func TestModelFitReadOnlyStoreRefusesWrites(t *testing.T) {
	var migration []byte
	for _, name := range []string{"0005_model_fit.sql", "0008_model_fit_fit.sql", "0015_model_fit_speculative.sql",
		"0017_fit_cache_types.sql", "0018_fit_speed_samples.sql"} {
		b, err := os.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		migration = append(migration, b...)
	}
	s := readOnlyConfigStore(t, func(s *Store) {
		if _, err := s.writer().Exec(string(migration)); err != nil {
			t.Fatal(err)
		}
	})
	m, p := fitFixture()
	if err := s.RecordFitMemory(ctx, m, p, 1, 2, 0); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("memory: %v", err)
	}
	if err := s.RecordFitSpeed(ctx, m, p, 1); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("speed: %v", err)
	}
	if err := s.RecordFitPlainSpeed(ctx, m, p, 1); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("plain speed: %v", err)
	}
	if err := s.RecordFitSample(ctx, m, p, "bundled b1", true, 1); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("sample: %v", err)
	}
	if got, err := fitsOf(ctx, s, m); err != nil || len(got) != 0 {
		t.Fatalf("fits = %+v, %v", got, err)
	}
}

func TestModelFitKeepsTheExpertLayersUntilTheNextMemoryWrite(t *testing.T) {
	s := newStore(t)
	m, _ := fitFixture()
	p := FitPlace{Context: 65536, Placement: "experts"}
	must(0, s.RecordFitMemory(ctx, m, p, 6000, 2000, 16))
	sameFits(t, must(fitsOf(ctx, s, m)), ModelFit{FitPlace: stored(p), Memory: true, VRAMBytes: 6000, RAMBytes: 2000, GPUExpertLayers: 16})
	must(0, s.RecordFitSpeed(ctx, m, p, 30))
	sameFits(t, must(fitsOf(ctx, s, m)),
		ModelFit{FitPlace: stored(p), Memory: true, VRAMBytes: 6000, RAMBytes: 2000, TokensPerSecond: 30, GPUExpertLayers: 16})
	must(0, s.RecordFitMemory(ctx, m, p, 6000, 2000, 0))
	sameFits(t, must(fitsOf(ctx, s, m)),
		ModelFit{FitPlace: stored(p), Memory: true, VRAMBytes: 6000, RAMBytes: 2000, TokensPerSecond: 30})
}

func TestModelFitSpeculativeModesAreSeparateRows(t *testing.T) {
	s := newStore(t)
	m, p := fitFixture()
	ngram := p
	ngram.Speculative = "ngram"
	must(0, s.RecordFitMemory(ctx, m, p, 1, 2, 0))
	must(0, s.RecordFitMemory(ctx, m, ngram, 3, 4, 0))
	sameFits(t, must(fitsOf(ctx, s, m)),
		ModelFit{FitPlace: stored(p), Memory: true, VRAMBytes: 1, RAMBytes: 2},
		ModelFit{FitPlace: stored(ngram), Memory: true, VRAMBytes: 3, RAMBytes: 4})
}

func TestModelFitPlainSpeedKeepsTheOtherMeasurements(t *testing.T) {
	s := newStore(t)
	m, p := fitFixture()
	p.Speculative = "ngram"
	must(0, s.RecordFitMemory(ctx, m, p, 6000, 2000, 0))
	must(0, s.RecordFitSpeed(ctx, m, p, 40))
	must(0, s.RecordFitPlainSpeed(ctx, m, p, 25))
	sameFits(t, must(fitsOf(ctx, s, m)),
		ModelFit{FitPlace: stored(p), Memory: true, VRAMBytes: 6000, RAMBytes: 2000, TokensPerSecond: 40, PlainTokensPerSecond: 25})
}

func TestModelFitCacheTypesAreSeparateRows(t *testing.T) {
	s := newStore(t)
	m, p := fitFixture()
	q4 := p
	q4.CacheV = "q4_0"
	must(0, s.RecordFitMemory(ctx, m, p, 1, 2, 0))
	must(0, s.RecordFitMemory(ctx, m, q4, 3, 4, 0))
	sameFits(t, must(fitsOf(ctx, s, m)),
		ModelFit{FitPlace: stored(p), Memory: true, VRAMBytes: 1, RAMBytes: 2},
		ModelFit{FitPlace: stored(q4), Memory: true, VRAMBytes: 3, RAMBytes: 4})
}

func TestModelFitSpeedAfterMemoryAtOnePairIsOneRow(t *testing.T) {
	s := newStore(t)
	m, p := fitFixture()
	p.CacheK, p.CacheV = "q4_0", "q4_0"
	must(0, s.RecordFitMemory(ctx, m, p, 6000, 2000, 0))
	must(0, s.RecordFitSpeed(ctx, m, p, 30))
	sameFits(t, must(fitsOf(ctx, s, m)),
		ModelFit{FitPlace: stored(p), Memory: true, VRAMBytes: 6000, RAMBytes: 2000, TokensPerSecond: 30})
}

func TestModelFitNoCacheTypeReadsBackAsQ8(t *testing.T) {
	s := newStore(t)
	m, p := fitFixture()
	p.CacheV = "q4_0"
	must(0, s.RecordFitMemory(ctx, m, p, 1, 2, 0))
	got := must(fitsOf(ctx, s, m))
	if len(got) != 1 || got[0].CacheK != "q8_0" || got[0].CacheV != "q4_0" {
		t.Fatalf("fits = %+v, want one row at q8_0/q4_0", got)
	}
}

func TestMigration0017KeepsOldRowsAsQ8(t *testing.T) {
	dir := t.TempDir()
	old, err := open(dir, event.NewBus(16), embeddedUpTo(t, 16), "migrations")
	if err != nil {
		t.Fatal(err)
	}
	m, p := fitFixture()
	if _, err := old.writer().Exec(`INSERT INTO model_fit (model_id, projector, args, context, placement, layers, file_bytes,
		file_mtime, vram_bytes, ram_bytes, tokens_per_second, plain_tokens_per_second, gpu_expert_layers, speculative,
		measured_at)
		VALUES (?, 0, ?, ?, ?, 0, ?, ?, 6000, 2000, 30, 20, 16, 'ngram', 3)`,
		m.ModelID, m.Args, p.Context, p.Placement, m.FileBytes, m.FileMtime.UnixNano()); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s, err := Open(dir, event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p.Speculative = "ngram"
	sameFits(t, must(fitsOf(ctx, s, m)), ModelFit{FitPlace: stored(p), Memory: true, VRAMBytes: 6000, RAMBytes: 2000,
		TokensPerSecond: 30, PlainTokensPerSecond: 20, GPUExpertLayers: 16})
}

func TestMigration0015KeepsOldRowsAsOff(t *testing.T) {
	dir := t.TempDir()
	old, err := open(dir, event.NewBus(16), embeddedUpTo(t, 14), "migrations")
	if err != nil {
		t.Fatal(err)
	}
	m, p := fitFixture()
	if _, err := old.writer().Exec(`INSERT INTO model_fit (model_id, projector, args, context, placement, layers, file_bytes,
		file_mtime, vram_bytes, ram_bytes, tokens_per_second, gpu_expert_layers, measured_at)
		VALUES (?, 0, ?, ?, ?, 0, ?, ?, 6000, 2000, 30, 16, 3)`,
		m.ModelID, m.Args, p.Context, p.Placement, m.FileBytes, m.FileMtime.UnixNano()); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s, err := Open(dir, event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sameFits(t, must(fitsOf(ctx, s, m)),
		ModelFit{FitPlace: stored(p), Memory: true, VRAMBytes: 6000, RAMBytes: 2000, TokensPerSecond: 30, GPUExpertLayers: 16})
}

func TestMigration0008ForgetsFitsMeasuredUnderTheOldFlags(t *testing.T) {
	dir := t.TempDir()
	old, err := open(dir, event.NewBus(16), embeddedUpTo(t, 7), "migrations")
	if err != nil {
		t.Fatal(err)
	}
	m, p := fitFixture()
	if _, err := old.writer().Exec(`INSERT INTO model_fit (model_id, projector, args, context, placement, layers, file_bytes,
		file_mtime, vram_bytes, ram_bytes, measured_at) VALUES (?, 0, ?, ?, ?, 0, ?, ?, 1, 2, 3)`,
		m.ModelID, m.Args, p.Context, p.Placement, m.FileBytes, m.FileMtime.UnixNano()); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s, err := Open(dir, event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := must(fitsOf(ctx, s, m)); len(got) != 0 {
		t.Fatalf("fits = %+v, want none after the migration", got)
	}
	must(0, s.RecordFitMemory(ctx, m, p, 6000, 2000, 16))
	sameFits(t, must(fitsOf(ctx, s, m)), ModelFit{FitPlace: stored(p), Memory: true, VRAMBytes: 6000, RAMBytes: 2000, GPUExpertLayers: 16})
}

func TestModelFitSamplesReadBackInOrderWithTheEngine(t *testing.T) {
	s := newStore(t)
	m, p := fitFixture()
	for _, v := range []float64{60, 61, 62} {
		must(0, s.RecordFitSample(ctx, m, p, "bundled b1", true, v))
	}
	for _, v := range []float64{70, 71} {
		must(0, s.RecordFitSample(ctx, m, p, "bundled b1", false, v))
	}
	sameFits(t, must(fitsOf(ctx, s, m)), ModelFit{FitPlace: stored(p), SampleEngine: "bundled b1",
		Drafted: []float64{60, 61, 62}, Plain: []float64{70, 71}})
}

func TestModelFitSamplesKeepTheLastFive(t *testing.T) {
	s := newStore(t)
	m, p := fitFixture()
	must(0, s.RecordFitSample(ctx, m, p, "e", true, 50))
	for v := 1.0; v <= 7; v++ {
		must(0, s.RecordFitSample(ctx, m, p, "e", false, v))
	}
	sameFits(t, must(fitsOf(ctx, s, m)), ModelFit{FitPlace: stored(p), SampleEngine: "e",
		Drafted: []float64{50}, Plain: []float64{3, 4, 5, 6, 7}})
}

func TestModelFitSampleFromAnotherEngineStartsAgain(t *testing.T) {
	s := newStore(t)
	m, p := fitFixture()
	must(0, s.RecordFitSample(ctx, m, p, "old", true, 60))
	must(0, s.RecordFitSample(ctx, m, p, "old", false, 70))
	must(0, s.RecordFitSample(ctx, m, p, "new", false, 80))
	sameFits(t, must(fitsOf(ctx, s, m)), ModelFit{FitPlace: stored(p), SampleEngine: "new", Plain: []float64{80}})
}

func TestModelFitSampleAndOtherMeasurementsKeepEachOther(t *testing.T) {
	s := newStore(t)
	m, p := fitFixture()
	must(0, s.RecordFitMemory(ctx, m, p, 6000, 2000, 0))
	must(0, s.RecordFitSpeed(ctx, m, p, 23.6))
	must(0, s.RecordFitSample(ctx, m, p, "e", true, 60))
	want := ModelFit{FitPlace: stored(p), Memory: true, VRAMBytes: 6000, RAMBytes: 2000, TokensPerSecond: 23.6,
		SampleEngine: "e", Drafted: []float64{60}}
	sameFits(t, must(fitsOf(ctx, s, m)), want)
	must(0, s.RecordFitMemory(ctx, m, p, 7000, 2000, 0))
	must(0, s.RecordFitPlainSpeed(ctx, m, p, 20))
	want.VRAMBytes, want.PlainTokensPerSecond = 7000, 20
	sameFits(t, must(fitsOf(ctx, s, m)), want)
}

func TestModelFitSampleWithNewFileTimeReplacesTheRow(t *testing.T) {
	s := newStore(t)
	m, p := fitFixture()
	must(0, s.RecordFitMemory(ctx, m, p, 6000, 2000, 0))
	must(0, s.RecordFitSpeed(ctx, m, p, 23.6))
	must(0, s.RecordFitSample(ctx, m, p, "e", true, 60))
	m.FileMtime = m.FileMtime.Add(time.Second)
	must(0, s.RecordFitSample(ctx, m, p, "e", false, 70))
	sameFits(t, must(fitsOf(ctx, s, m)), ModelFit{FitPlace: stored(p), SampleEngine: "e", Plain: []float64{70}})
}

func TestModelFitBrokenSampleListReadsAsNone(t *testing.T) {
	s := newStore(t)
	m, p := fitFixture()
	must(0, s.RecordFitSample(ctx, m, p, "e", false, 70))
	if _, err := s.writer().Exec(`UPDATE model_fit SET drafted_speeds = 'broken'`); err != nil {
		t.Fatal(err)
	}
	sameFits(t, must(fitsOf(ctx, s, m)), ModelFit{FitPlace: stored(p), SampleEngine: "e", Plain: []float64{70}})
	must(0, s.RecordFitSample(ctx, m, p, "e", true, 60))
	sameFits(t, must(fitsOf(ctx, s, m)), ModelFit{FitPlace: stored(p), SampleEngine: "e",
		Drafted: []float64{60}, Plain: []float64{70}})
}

func TestMigration0018KeepsOldRows(t *testing.T) {
	dir := t.TempDir()
	old, err := open(dir, event.NewBus(16), embeddedUpTo(t, 17), "migrations")
	if err != nil {
		t.Fatal(err)
	}
	m, p := fitFixture()
	if _, err := old.writer().Exec(`INSERT INTO model_fit (model_id, projector, args, context, placement, layers, file_bytes,
		file_mtime, vram_bytes, ram_bytes, tokens_per_second, plain_tokens_per_second, speculative, measured_at)
		VALUES (?, 0, ?, ?, ?, 0, ?, ?, 6000, 2000, 30, 20, 'ngram', 3)`,
		m.ModelID, m.Args, p.Context, p.Placement, m.FileBytes, m.FileMtime.UnixNano()); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s, err := Open(dir, event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p.Speculative = "ngram"
	sameFits(t, must(fitsOf(ctx, s, m)), ModelFit{FitPlace: stored(p), Memory: true, VRAMBytes: 6000, RAMBytes: 2000,
		TokensPerSecond: 30, PlainTokensPerSecond: 20})
}
