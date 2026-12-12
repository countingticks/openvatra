package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// FitModel names a model as it was measured: its id, whether the projector loaded, the user's args (config.JoinArgs)
// and the file's size and time, so a measurement of another file or setup is never mistaken for this one.
type FitModel struct {
	ModelID   string
	Projector bool
	Args      string
	FileBytes int64
	FileMtime time.Time
}

// FitPlace is the size, placement, speculative mode and KV cache a load used. Layers is 0 unless Placement is
// "layers".
type FitPlace struct {
	Context     int
	Placement   string // gpu, experts, layers, cpu
	Layers      int
	Speculative string // llamaserver mode: off, ngram, mtp+ngram; "" is stored as off (decision 19)
	// CacheK and CacheV are the KV cache types the load used; "" is stored as q8_0.
	CacheK, CacheV string
}

// ModelFit is what was measured for one place.
type ModelFit struct {
	FitPlace
	Memory               bool // vram/ram were measured
	VRAMBytes, RAMBytes  int64
	TokensPerSecond      float64 // 0 = no answer measured
	PlainTokensPerSecond float64 // answers with no drafts; 0 = none measured
	GPUExpertLayers      int     // experts placement, measured: layers whose experts stayed on the GPU; 0 = not known
	MeasuredAt           time.Time
}

// RecordFitMemory stores the memory a load of m at p used, and how many expert layers stayed on the GPU (0 = not
// known). The row's speed stays, unless the file changed.
func (s *Store) RecordFitMemory(ctx context.Context, m FitModel, p FitPlace, vram, ram int64, gpuExpertLayers int) error {
	var layers any // 0 is stored as NULL
	if gpuExpertLayers > 0 {
		layers = gpuExpertLayers
	}
	return s.recordFit(ctx, m, p,
		"vram_bytes, ram_bytes, gpu_expert_layers", "?, ?, ?",
		"vram_bytes = excluded.vram_bytes, ram_bytes = excluded.ram_bytes, gpu_expert_layers = excluded.gpu_expert_layers",
		vram, ram, layers)
}

// RecordFitSpeed stores the speed of answers from m at p. The row's memory stays, unless the file changed.
func (s *Store) RecordFitSpeed(ctx context.Context, m FitModel, p FitPlace, tokensPerSecond float64) error {
	return s.recordFit(ctx, m, p,
		"tokens_per_second", "?", "tokens_per_second = excluded.tokens_per_second", tokensPerSecond)
}

// RecordFitPlainSpeed stores the plain speed of answers from m at p. Memory and overall speed stay.
func (s *Store) RecordFitPlainSpeed(ctx context.Context, m FitModel, p FitPlace, tokensPerSecond float64) error {
	return s.recordFit(ctx, m, p,
		"plain_tokens_per_second", "?", "plain_tokens_per_second = excluded.plain_tokens_per_second", tokensPerSecond)
}

// recordFit upserts the row for (m, p): a row measured on another file is deleted first, so what it measured does not
// outlive the file; otherwise only the given columns change.
func (s *Store) recordFit(ctx context.Context, m FitModel, p FitPlace, columns, marks, updates string, values ...any) error {
	if s.readOnly != nil {
		return ErrReadOnly
	}
	tx, err := s.writer().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("record fit: %w", err)
	}
	defer tx.Rollback()
	speculative := p.Speculative
	if speculative == "" {
		speculative = "off"
	}
	key := []any{m.ModelID, boolInt(m.Projector), m.Args, p.Context, p.Placement, p.Layers, speculative,
		cacheType(p.CacheK), cacheType(p.CacheV)}
	const where = " WHERE model_id = ? AND projector = ? AND args = ? AND context = ? AND placement = ? AND layers = ?" +
		" AND speculative = ? AND cache_k = ? AND cache_v = ?"
	stale := append(append([]any{}, key...), m.FileBytes, m.FileMtime.UnixNano())
	if _, err := tx.ExecContext(ctx, "DELETE FROM model_fit"+where+" AND (file_bytes <> ? OR file_mtime <> ?)", stale...); err != nil {
		return fmt.Errorf("record fit: %w", err)
	}
	args := append(append(append([]any{}, key...), m.FileBytes, m.FileMtime.UnixNano()), values...)
	args = append(args, s.clock().UnixMilli())
	_, err = tx.ExecContext(ctx, `INSERT INTO model_fit
		(model_id, projector, args, context, placement, layers, speculative, cache_k, cache_v, file_bytes, file_mtime,
		`+columns+`, measured_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, `+marks+`, ?)
		ON CONFLICT (model_id, projector, args, context, placement, layers, speculative, cache_k, cache_v)
		DO UPDATE SET `+updates+`, measured_at = excluded.measured_at`, args...)
	if err != nil {
		return fmt.Errorf("record fit: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("record fit: %w", err)
	}
	return nil
}

// StoredFit is one measured row with the model it was measured for.
type StoredFit struct {
	Model FitModel
	ModelFit
}

// AllModelFits returns every measured row, rows of another file or args included: the caller keeps them in memory and
// matches a model's rows itself. No order is promised.
func (s *Store) AllModelFits(ctx context.Context) ([]StoredFit, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT model_id, projector, args, file_bytes, file_mtime,
		context, placement, layers, speculative, cache_k, cache_v, vram_bytes, ram_bytes,
		tokens_per_second, plain_tokens_per_second, gpu_expert_layers, measured_at
		FROM model_fit`)
	if err != nil {
		return nil, fmt.Errorf("model fits: %w", err)
	}
	defer rows.Close()
	var fits []StoredFit
	for rows.Next() {
		var f StoredFit
		var projector int
		var mtime int64
		var vram, ram sql.NullInt64
		var speed, plain sql.NullFloat64
		var experts sql.NullInt64
		var at int64
		if err := rows.Scan(&f.Model.ModelID, &projector, &f.Model.Args, &f.Model.FileBytes, &mtime,
			&f.Context, &f.Placement, &f.Layers, &f.Speculative, &f.CacheK, &f.CacheV, &vram, &ram, &speed, &plain, &experts, &at); err != nil {
			return nil, fmt.Errorf("model fits: %w", err)
		}
		f.Model.Projector = projector != 0
		f.Model.FileMtime = time.Unix(0, mtime)
		f.Memory = vram.Valid && ram.Valid
		f.VRAMBytes, f.RAMBytes = vram.Int64, ram.Int64
		f.TokensPerSecond, f.PlainTokensPerSecond = speed.Float64, plain.Float64
		f.GPUExpertLayers = int(experts.Int64)
		f.MeasuredAt = time.UnixMilli(at)
		fits = append(fits, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("model fits: %w", err)
	}
	return fits, nil
}

// cacheType is t as stored: "" is core's default, q8_0.
func cacheType(t string) string {
	if t == "" {
		return "q8_0"
	}
	return t
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
