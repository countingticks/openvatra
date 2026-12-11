package main

import (
	"sync"
	"time"

	"github.com/countingticks/openvatra/core/internal/config"
	"github.com/countingticks/openvatra/core/internal/models"
	"github.com/countingticks/openvatra/core/internal/provider/llamacpp"
)

// servingEmbedding is the id of the embedding model that serves, kept in memory: the provider asks for it under its
// slot lock (EmbeddingModel, IdleTimeout), where a folder walk would hold every request up. Every model list and
// every change of the provider's settings update it.
type servingEmbedding struct {
	mu sync.Mutex
	id string
}

// Get is the stored id; it does no I/O.
func (e *servingEmbedding) Get() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.id
}

// Update stores the embedding model that serves under c among found: the chosen one if it is an embedding model, else
// the first one by id (Automatic), else "".
func (e *servingEmbedding) Update(c llamacpp.Resolved, found []models.Model) {
	id := models.ResolveEmbedding(found, c.EmbeddingModel)
	e.mu.Lock()
	e.id = id
	e.mu.Unlock()
}

// Refresh lists c's models folder and updates the id from it; a folder that can't be listed leaves no embedding model.
func (e *servingEmbedding) Refresh(c llamacpp.Resolved) {
	found, err := models.Discover(c.ModelsDir)
	if err != nil {
		found = nil
	}
	e.Update(c, found)
}

// idleTimeoutFunc is the provider's IdleTimeout: the serving embedding model never unloads, whichever way it was
// chosen; any other model unloads after the configured idle time. It reads only config and the stored id.
func idleTimeoutFunc(resolve func() llamacpp.Resolved, emb *servingEmbedding) func(id string) time.Duration {
	return func(id string) time.Duration {
		if id == emb.Get() {
			return 0
		}
		return resolve().IdleTimeout()
	}
}

// refreshEmbeddingOnChange refreshes emb after every change of the provider's section: a new choice or models folder
// can change which embedding model serves.
func refreshEmbeddingOnChange(cfg *config.Store, resolve func() llamacpp.Resolved, emb *servingEmbedding) (cancel func()) {
	return cfg.Subscribe(func(section string, _ int) {
		if section == llamacpp.ID {
			emb.Refresh(resolve())
		}
	})
}
