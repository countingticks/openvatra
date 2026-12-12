package store

import (
	"context"
	"database/sql"
	"encoding/json"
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
	// SampleEngine is the engine build Drafted and Plain were measured on. Drafted and Plain are the last FitSamples
	// speeds of answers with and without drafts, oldest first; nil = none.
	SampleEngine   string
	Drafted, Plain []float64
	MeasuredAt     time.Time
}

// FitSamples is how many speeds of each kind a row keeps.
const FitSamples = 5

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

// RecordFitSample adds the speed of one answer from m at p to the row's last FitSamples speeds with drafts or without,
// as engine measured it; a sample from another engine build starts both lists again (decision 63). The row's memory
// and speeds stay, unless the file changed.
func (s *Store) RecordFitSample(ctx context.Context, m FitModel, p FitPlace, engine string, drafted bool, tokensPerSecond float64) error {
	if s.readOnly != nil {
		return ErrReadOnly
	}
	tx, err := s.writer().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("record fit sample: %w", err)
	}
	defer tx.Rollback()
	if err := deleteStaleFit(ctx, tx, m, p); err != nil {
		return err
	}
	key, where := fitKey(m, p)
	var stored sql.NullString
	var draftedJSON, plainJSON sql.NullString
	err = tx.QueryRowContext(ctx, "SELECT sample_engine, drafted_speeds, plain_speeds FROM model_fit"+where, key...).
		Scan(&stored, &draftedJSON, &plainJSON)
	if err != nil && err != sql.ErrNoRows {
		return fmt.Errorf("record fit sample: %w", err)
	}
	var dList, pList []float64
	if stored.Valid && stored.String == engine {
		dList, pList = speedList(draftedJSON), speedList(plainJSON)
	}
	if drafted {
		dList = keepLast(append(dList, tokensPerSecond))
	} else {
		pList = keepLast(append(pList, tokensPerSecond))
	}
	if err := upsertFit(ctx, tx, s.clock(), m, p,
		"sample_engine, drafted_speeds, plain_speeds", "?, ?, ?",
		"sample_engine = excluded.sample_engine, drafted_speeds = excluded.drafted_speeds, plain_speeds = excluded.plain_speeds",
		engine, speedJSON(dList), speedJSON(pList)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("record fit sample: %w", err)
	}
	return nil
}

func keepLast(l []float64) []float64 {
	if len(l) > FitSamples {
		l = l[len(l)-FitSamples:]
	}
	return l
}

// speedList reads a stored list of speeds; anything that is not a JSON array of numbers is no list.
func speedList(v sql.NullString) []float64 {
	if !v.Valid {
		return nil
	}
	var l []float64
	if err := json.Unmarshal([]byte(v.String), &l); err != nil || len(l) == 0 {
		return nil
	}
	return l
}

func speedJSON(l []float64) any {
	if len(l) == 0 {
		return nil
	}
	b, _ := json.Marshal(l)
	return string(b)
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
	if err := deleteStaleFit(ctx, tx, m, p); err != nil {
		return err
	}
	if err := upsertFit(ctx, tx, s.clock(), m, p, columns, marks, updates, values...); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("record fit: %w", err)
	}
	return nil
}

// fitKey is the values and WHERE clause that name the row for (m, p) apart from its file.
func fitKey(m FitModel, p FitPlace) ([]any, string) {
	speculative := p.Speculative
	if speculative == "" {
		speculative = "off"
	}
	key := []any{m.ModelID, boolInt(m.Projector), m.Args, p.Context, p.Placement, p.Layers, speculative,
		cacheType(p.CacheK), cacheType(p.CacheV)}
	const where = " WHERE model_id = ? AND projector = ? AND args = ? AND context = ? AND placement = ? AND layers = ?" +
		" AND speculative = ? AND cache_k = ? AND cache_v = ?"
	return key, where
}

func deleteStaleFit(ctx context.Context, tx *sql.Tx, m FitModel, p FitPlace) error {
	key, where := fitKey(m, p)
	stale := append(append([]any{}, key...), m.FileBytes, m.FileMtime.UnixNano())
	if _, err := tx.ExecContext(ctx, "DELETE FROM model_fit"+where+" AND (file_bytes <> ? OR file_mtime <> ?)", stale...); err != nil {
		return fmt.Errorf("record fit: %w", err)
	}
	return nil
}

func upsertFit(ctx context.Context, tx *sql.Tx, now time.Time, m FitModel, p FitPlace, columns, marks, updates string, values ...any) error {
	key, _ := fitKey(m, p)
	args := append(append(append([]any{}, key...), m.FileBytes, m.FileMtime.UnixNano()), values...)
	args = append(args, now.UnixMilli())
	_, err := tx.ExecContext(ctx, `INSERT INTO model_fit
		(model_id, projector, args, context, placement, layers, speculative, cache_k, cache_v, file_bytes, file_mtime,
		`+columns+`, measured_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, `+marks+`, ?)
		ON CONFLICT (model_id, projector, args, context, placement, layers, speculative, cache_k, cache_v)
		DO UPDATE SET `+updates+`, measured_at = excluded.measured_at`, args...)
	if err != nil {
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
		tokens_per_second, plain_tokens_per_second, gpu_expert_layers, sample_engine, drafted_speeds, plain_speeds, measured_at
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
		var engine, drafted, plainList sql.NullString
		var at int64
		if err := rows.Scan(&f.Model.ModelID, &projector, &f.Model.Args, &f.Model.FileBytes, &mtime,
			&f.Context, &f.Placement, &f.Layers, &f.Speculative, &f.CacheK, &f.CacheV, &vram, &ram, &speed, &plain, &experts, &engine, &drafted, &plainList, &at); err != nil {
			return nil, fmt.Errorf("model fits: %w", err)
		}
		f.Model.Projector = projector != 0
		f.Model.FileMtime = time.Unix(0, mtime)
		f.Memory = vram.Valid && ram.Valid
		f.VRAMBytes, f.RAMBytes = vram.Int64, ram.Int64
		f.TokensPerSecond, f.PlainTokensPerSecond = speed.Float64, plain.Float64
		f.GPUExpertLayers = int(experts.Int64)
		f.SampleEngine, f.Drafted, f.Plain = engine.String, speedList(drafted), speedList(plainList)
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
