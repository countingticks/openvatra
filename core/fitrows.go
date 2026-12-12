package main

import (
	"context"
	"sync"

	"github.com/countingticks/openvatra/core/internal/store"
)

// fitRows keeps every measured fit row in memory until core records the next measurement (decision 28): fit asks for
// a model's rows on every plan, and rows change only when recordFunc writes one.
type fitRows struct {
	db     *store.Store
	engine func() string // the engine build that really runs; samples of another one are not used
	mu     sync.Mutex
	rows   []store.StoredFit
	loaded bool
}

// newFitRows is nil without a database. A nil engine means "".
func newFitRows(db *store.Store, engine func() string) *fitRows {
	if db == nil {
		return nil
	}
	if engine == nil {
		engine = func() string { return "" }
	}
	return &fitRows{db: db, engine: engine}
}

// Engine is the engine build that runs now, as its samples are tagged.
func (f *fitRows) Engine() string { return f.engine() }

// For returns the rows measured for key: same model, projector, args and file. It reads the database on its first
// call and after each Invalidate; a read error keeps nothing, so the next call tries again.
func (f *fitRows) For(key store.FitModel) ([]store.ModelFit, error) {
	engine := f.engine() // before the lock: the answer may take other locks
	// The lock is held through the load, so rows read before an Invalidate are never kept after it.
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.loaded {
		rows, err := f.db.AllModelFits(context.Background())
		if err != nil {
			return nil, err
		}
		f.rows, f.loaded = rows, true
	}
	out := []store.ModelFit{}
	for _, r := range f.rows {
		m := r.Model
		if m.ModelID == key.ModelID && m.Projector == key.Projector && m.Args == key.Args &&
			m.FileBytes == key.FileBytes && m.FileMtime.UnixNano() == key.FileMtime.UnixNano() {
			row := r.ModelFit
			if row.SampleEngine != engine {
				row.Drafted, row.Plain = nil, nil
			}
			out = append(out, row)
		}
	}
	return out, nil
}

// Invalidate makes the next For read the database again.
func (f *fitRows) Invalidate() {
	f.mu.Lock()
	f.rows, f.loaded = nil, false
	f.mu.Unlock()
}
