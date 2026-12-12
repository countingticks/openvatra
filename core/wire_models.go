package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/countingticks/openvatra/core/internal/config"
	"github.com/countingticks/openvatra/core/internal/downloads"
	"github.com/countingticks/openvatra/core/internal/engine"
	"github.com/countingticks/openvatra/core/internal/engine/llamaserver"
	"github.com/countingticks/openvatra/core/internal/fit"
	"github.com/countingticks/openvatra/core/internal/hw"
	"github.com/countingticks/openvatra/core/internal/models"
	"github.com/countingticks/openvatra/core/internal/provider"
	"github.com/countingticks/openvatra/core/internal/provider/llamacpp"
	"github.com/countingticks/openvatra/core/internal/store"
)

// needsFor gives the Needs for what spec would start: its measurements first, then the engine's estimate.
type needsFor func(spec engine.Spec) fit.Needs

// measuredNeeds answers from the measured rows where one matches the size, placement, speculative mode and KV cache
// types asked about, and from needs otherwise. A row with only a speed keeps the estimate's memory and adds the speed.
// Another mode's row measured another draft cache and speed, so turning Faster answers off falls back to the estimate
// (decision 4).
func measuredNeeds(rows []store.ModelFit, needs fit.Needs) fit.Needs {
	return func(s engine.Spec) engine.Resources {
		placement, layers := fit.PlacementName(s.Placement), 0
		if placement == fit.PlaceLayers {
			layers = s.Placement.Layers
		}
		mode := llamaserver.SpeculativeMode(s)
		k, v, _ := llamaserver.CacheTypes(s)
		for _, row := range rows {
			rowMode := row.Speculative
			if rowMode == "" {
				rowMode = llamaserver.ModeOff
			}
			if row.Context != s.Context || row.Placement != placement || row.Layers != layers || rowMode != mode {
				continue
			}
			// Another cache pair's row measured another KV cache.
			if rowK, rowV, _ := llamaserver.CacheTypes(engine.Spec{CacheK: row.CacheK, CacheV: row.CacheV}); rowK != k || rowV != v {
				continue
			}
			slower := llamacpp.SpeculationSlower(row.Drafted, row.Plain)
			if row.Memory {
				return engine.Resources{VRAMBytes: row.VRAMBytes, RAMBytes: row.RAMBytes, Known: true, Source: "measured",
					TokensPerSecond: row.TokensPerSecond, GPUExpertLayers: row.GPUExpertLayers, SpeculationSlower: slower}
			}
			res := needs(s)
			if res.Known {
				res.TokensPerSecond, res.SpeculationSlower = row.TokensPerSecond, slower
			}
			return res
		}
		return needs(s)
	}
}

// measuredNeedsFor takes the measured rows of the model spec starts from rows, once per call. Without a database, or
// when they can't be read, it is plain needs. The estimate always sees spec's arguments (the KV cache types) and
// speculative setting (the draft cache): fit builds its own specs without them.
func measuredNeedsFor(rows *fitRows, needs fit.Needs, logger *slog.Logger) needsFor {
	return func(spec engine.Spec) fit.Needs {
		// The rows are matched by speculative mode too, so measuredNeeds needs the setting as much as the estimate.
		withModel := func(answer fit.Needs) fit.Needs {
			return func(s engine.Spec) engine.Resources {
				s.Args, s.Speculative, s.UBatch = spec.Args, spec.Speculative, spec.UBatch
				return answer(s)
			}
		}
		if rows == nil {
			return withModel(needs)
		}
		key, err := fitModelKey(spec)
		if err != nil {
			logger.Debug("no measured fits: the model file can't be read", "model", spec.Model, "err", err)
			return withModel(needs)
		}
		measured, err := rows.For(key)
		if err != nil {
			logger.Debug("no measured fits: the database can't be read", "model", spec.Model, "err", err)
			return withModel(needs)
		}
		return withModel(measuredNeeds(measured, needs))
	}
}

// fitModelKey names the model spec starts as it was measured: a changed file or set of arguments is another key.
func fitModelKey(spec engine.Spec) (store.FitModel, error) {
	info, err := os.Stat(spec.Path)
	if err != nil {
		return store.FitModel{}, err
	}
	return store.FitModel{
		ModelID: spec.Model, Projector: spec.Projector != "", Args: config.JoinArgs(spec.Args),
		FileBytes: spec.Shape.FileBytes, FileMtime: info.ModTime(),
	}, nil
}

// recordFunc keeps what the provider measured; a failure is a warning and nothing else. Every measurement makes rows
// read the database again, whether its writes succeeded or not. nil without a database.
func recordFunc(db *store.Store, rows *fitRows, logger *slog.Logger) func(llamacpp.Measurement) {
	if db == nil {
		return nil
	}
	return func(m llamacpp.Measurement) {
		if rows != nil {
			defer rows.Invalidate()
		}
		key, err := fitModelKey(m.Spec)
		if err == nil {
			place := store.FitPlace{Context: m.Spec.Context, Placement: fit.PlacementName(m.Spec.Placement),
				Speculative: llamaserver.SpeculativeMode(m.Spec)}
			// The types the server really ran with, a user's -ctk/-ctv included.
			place.CacheK, place.CacheV, _ = llamaserver.CacheTypes(m.Spec)
			if place.Placement == fit.PlaceLayers {
				place.Layers = m.Spec.Placement.Layers
			}
			if m.Memory.Known {
				err = db.RecordFitMemory(context.Background(), key, place, m.Memory.VRAMBytes, m.Memory.RAMBytes, m.Memory.GPUExpertLayers)
			}
			if err == nil && m.TokensPerSecond > 0 {
				err = db.RecordFitSpeed(context.Background(), key, place, m.TokensPerSecond)
			}
			if err == nil && m.PlainTokensPerSecond > 0 {
				err = db.RecordFitPlainSpeed(context.Background(), key, place, m.PlainTokensPerSecond)
			}
			if err == nil && m.SampleTokensPerSecond > 0 && place.Speculative != llamaserver.ModeOff {
				engineID := ""
				if rows != nil {
					engineID = rows.Engine()
				}
				err = db.RecordFitSample(context.Background(), key, place, engineID, m.Drafted, m.SampleTokensPerSecond)
			}
		}
		if err != nil {
			logger.Warn("could not keep a measurement", "model", m.Spec.Model, "err", err)
		}
	}
}

// engineName names the build that runs, so samples measured on another one are not mixed in (decision 63): "" for a
// kind that is not known.
func engineName(b llamaserver.Build, pinned string) string {
	switch b.Kind {
	case "cuda":
		return "cuda " + b.Tag
	case "custom":
		return "custom " + b.Path
	case "bundled":
		return "bundled " + pinned
	}
	return ""
}

// visionOf reports whether chat model m sees images under c: a projector was found and its arguments don't turn it off.
func visionOf(c llamacpp.Resolved, m models.Model) bool {
	return m.Kind == models.KindChat && m.MMProj != "" && c.UseMMProj(m.ID)
}

// toProviderModels is the models folder as the provider seam shows it: readable chat and embedding models, in order.
// A chat model's Context is currentChoice's: what it runs with while it is loaded, else the size it loads with under r.
func toProviderModels(c llamacpp.Resolved, found []models.Model, r hw.Report, needs needsFor, mixed bool,
	loaded func(id string) (engine.Spec, bool),
) []provider.Model {
	out := make([]provider.Model, 0, len(found))
	for _, m := range found {
		switch m.Kind {
		case models.KindChat:
			out = append(out, provider.Model{
				ID: m.ID, Kind: provider.ModelChat, Vision: visionOf(c, m),
				Context:  currentChoice(c, m, r, needs, mixed, loaded).Context,
				Thinking: provider.Thinking{Mode: m.Thinking.Mode, Efforts: m.Thinking.Efforts},
			})
		case models.KindEmbedding:
			out = append(out, provider.Model{ID: m.ID, Kind: provider.ModelEmbedding})
		}
	}
	return out
}

// planFunc builds the provider's planner: look the model up on disk and say what to start for it, at the size and
// placement fit chooses for the hardware (the cached report). mixedKV says whether the build the load starts on runs
// q8_0 keys with q4_0 values; read once per call. engineFree is what that build reports as free VRAM (expertsMargin).
func planFunc(resolve func() llamacpp.Resolved, hardware func() hw.Report, needs needsFor,
	logger *slog.Logger, mixedKV func() bool, engineFree func() uint64,
) func(id string, embedding bool) (engine.Spec, error) {
	return func(id string, embedding bool) (engine.Spec, error) {
		c := resolve() // one snapshot, so a config change mid-call can't mix old and new values
		found, err := models.Discover(c.ModelsDir)
		if err != nil {
			return engine.Spec{}, err
		}
		r := hardware()
		spec, err := planModel(c, found, id, embedding, r, needs, logger, mixedKV())
		if err != nil || embedding {
			return spec, err
		}
		spec.FitMarginMiB = expertsMargin(spec, r, c.VRAMHeadroomMiB, engineFree)
		attrs := []any{"model", id, "context", spec.Context, "placement", fit.PlacementName(spec.Placement)}
		if r.GPU != nil {
			attrs = append(attrs, "freeMiB", r.GPU.FreeBytes>>20, "ownMiB", r.GPU.OwnBytes>>20, "live", r.GPU.Live)
		}
		logger.Info("model planned", attrs...)
		return spec, nil
	}
}

// headroomBytes is the VRAM headroom setting of c in bytes.
func headroomBytes(c llamacpp.Resolved) int64 { return int64(c.VRAMHeadroomMiB) << 20 }

// expertsMargin is the free VRAM llama.cpp's fit must leave for spec, in MiB: the user's headroom, plus what the build
// wrongly counts as free when the GPU has a live reading. 0 (the engine's default) for an embedding spec or any placement
// but experts. engineFree is called only on a live GPU: it may run the build once.
func expertsMargin(spec engine.Spec, r hw.Report, headroomMiB int, engineFree func() uint64) int {
	if spec.Embedding || spec.Placement.Kind != engine.PlaceExperts {
		return 0
	}
	if r.GPU == nil || !r.GPU.Live {
		return max(headroomMiB, 1)
	}
	return llamaserver.FitMargin(engineFree(), r.GPU.AvailableBytes(), headroomMiB)
}

// planModel is planFunc's answer over the models already found (as fitModel is fitFunc's). A model that refusal
// turns down gets no spec, so the provider starts nothing and keeps what is loaded.
func planModel(c llamacpp.Resolved, found []models.Model, id string, embedding bool, r hw.Report, needs needsFor,
	logger *slog.Logger, mixed bool,
) (engine.Spec, error) {
	for _, m := range found {
		if m.ID != id {
			continue
		}
		if err := refusal(m, embedding); err != nil {
			logger.Warn("model refused", "model", id, "reason", err.Error())
			return engine.Spec{}, err
		}
		var choice *fit.Choice
		if !embedding {
			choice = chosen(c, m, r, needs, mixed)
		}
		if choice != nil && choice.SpeculativeOff {
			logger.Info("speculation off: answers with drafts were slower", "model", id)
		}
		spec := specFor(c, m, embedding, choice, r)
		if choice != nil {
			need := choice.RAMBytes
			if choice.Source == "unknown" {
				need = m.Shape.FileBytes
			}
			spec.CacheRAMMiB = llamaserver.CacheRAM(r.RAMBytes, need)
			spec.Threads, spec.ThreadsBatch = llamaserver.Threads(spec.Placement, r.CPU.PerformanceCores, r.CPU.Cores)
		}
		return spec, nil
	}
	logger.Warn("unknown model requested", "model", id)
	return engine.Spec{}, provider.ErrUnknownModel
}

// refusal is nil when m may start as asked, else a *provider.RefusedError.
func refusal(m models.Model, embedding bool) error {
	reason := ""
	switch {
	case m.Kind == models.KindUnreadable:
		reason = m.Error
		if reason == "" {
			reason = "This file can't be read"
		}
	case m.Kind == models.KindEmbedding && !embedding:
		reason = "This file is not a chat model"
	case m.Kind == models.KindChat && embedding:
		reason = "This file is not an embedding model"
	default:
		return nil
	}
	return &provider.RefusedError{Model: m.ID, Reason: reason}
}

// runModelFunc is lookup, except that a model lookup reports as provider.ErrUnknownModel but list holds as
// unreadable answers refusal's error: the provider lists only the models it can run, so a chat on a broken file
// would otherwise say the model is gone.
func runModelFunc(lookup func(context.Context, string) (provider.Model, error),
	list func() ([]models.Model, error),
) func(context.Context, string) (provider.Model, error) {
	return func(ctx context.Context, id string) (provider.Model, error) {
		pm, err := lookup(ctx, id)
		if !errors.Is(err, provider.ErrUnknownModel) {
			return pm, err
		}
		found, listErr := list()
		if listErr != nil {
			return pm, err
		}
		for _, m := range found {
			if m.ID == id && m.Kind == models.KindUnreadable {
				return provider.Model{}, refusal(m, false)
			}
		}
		return pm, err
	}
}

// chosen is choiceFor with the size and placement stored for m.
func chosen(c llamacpp.Resolved, m models.Model, r hw.Report, needs needsFor, mixed bool) *fit.Choice {
	size, placement := c.Size(m.ID)
	return choiceFor(c, m, r, needs, size, placement, c.KVCache(m.ID), mixed)
}

// currentChoice is what m runs with while loaded answers its spec, else what it would load with (chosen): planning a
// running server again would give it another size than it has (decision 76). nil for a model that is not a chat model;
// a nil loaded means nothing is loaded.
func currentChoice(c llamacpp.Resolved, m models.Model, r hw.Report, needs needsFor, mixed bool,
	loaded func(id string) (engine.Spec, bool),
) *fit.Choice {
	if m.Kind != models.KindChat {
		return nil
	}
	if loaded == nil {
		return chosen(c, m, r, needs, mixed)
	}
	spec, ok := loaded(m.ID)
	if !ok {
		return chosen(c, m, r, needs, mixed)
	}
	choice := fit.Loaded(spec, r, needs(spec), headroomBytes(c))
	size, _ := c.Size(m.ID)
	choice.Capped = m.Shape.MaxContext > 0 && size > m.Shape.MaxContext
	turnedOff := c.Speculative(m.ID) == "auto" && spec.Speculative == llamaserver.ModeOff
	choice.SpeculativeOff = (choice.SpeculativeOff || turnedOff) && !llamaserver.OwnSpeculation(modelArgs(c, m.ID))
	showCache(&choice, modelArgs(c, m.ID))
	return &choice
}

// fitFunc answers what a context size (0 = auto) and placement would mean for chat model id, in place of the stored
// ones. Nothing is loaded, written or published.
func fitFunc(resolve func() llamacpp.Resolved, hardware func() hw.Report, needs needsFor, mixedKV func() bool,
) func(id string, context int, placement, kvCache string) (fit.Choice, error) {
	return func(id string, context int, placement, kvCache string) (fit.Choice, error) {
		c := resolve()
		found, err := models.Discover(c.ModelsDir)
		if err != nil {
			return fit.Choice{}, err
		}
		return fitModel(c, found, id, hardware(), needs, context, placement, kvCache, mixedKV())
	}
}

// fitModel is fitFunc over the models already found. An id that is not a chat model is an unknown model.
func fitModel(c llamacpp.Resolved, found []models.Model, id string, r hw.Report, needs needsFor, context int,
	placement, kvCache string, mixed bool,
) (fit.Choice, error) {
	for _, m := range found {
		if m.ID != id {
			continue
		}
		if choice := choiceFor(c, m, r, needs, context, placement, kvCache, mixed); choice != nil {
			return *choice, nil
		}
		break
	}
	return fit.Choice{}, provider.ErrUnknownModel
}

// loadShape is m's shape as it loads under c: the projector counts only when it will be passed.
func loadShape(c llamacpp.Resolved, m models.Model) engine.Shape {
	shape := m.Shape
	if m.MMProj == "" || !c.UseMMProj(m.ID) {
		shape.ProjectorBytes = 0
	}
	return shape
}

// choiceFor is the context size and placement chat model m loads with: the user's own (options.context and
// options.placement; callers pass c.Size), with fit filling in what is auto (context 0, placement "auto"). nil for a
// model that is not a chat model. kvCache is "auto" or one type for keys and values; mixed allows q8_0 keys with
// q4_0 values when fit steps the KV cache down.
func choiceFor(c llamacpp.Resolved, m models.Model, r hw.Report, needs needsFor, context int, placement, kvCache string,
	mixed bool,
) *fit.Choice {
	if m.Kind != models.KindChat {
		return nil
	}
	args := modelArgs(c, m.ID)
	pairs := kvPairs(args, kvCache, mixed)
	spec := specFor(c, m, false, nil, r)
	choice := fit.Check(loadShape(c, m), r, needs(spec), context, placement, pairs, headroomBytes(c))
	if choice.SpeculativeOff {
		if llamaserver.OwnSpeculation(args) {
			choice.SpeculativeOff = false
		} else {
			// Drafts made this size slower: choose again with the rows measured without them.
			spec.Speculative = llamaserver.ModeOff
			choice = fit.Check(loadShape(c, m), r, needs(spec), context, placement, pairs, headroomBytes(c))
			choice.SpeculativeOff = true
		}
	}
	showCache(&choice, args)
	return &choice
}

// kvPairs are the KV cache pairs fit may step through for a model with args: none when the user set -ctk or -ctv
// (their args win, decision 51), one pair for a chosen kvCache (fit never steps down from it), else fit.Pairs(mixed).
func kvPairs(args []string, kvCache string, mixed bool) []fit.CachePair {
	if _, _, fromArgs := llamaserver.CacheTypes(engine.Spec{Args: args}); fromArgs {
		return nil
	}
	if kvCache != "" && kvCache != "auto" {
		return []fit.CachePair{{K: kvCache, V: kvCache}}
	}
	return fit.Pairs(mixed)
}

// showCache sets choice's cache types to what the server really runs with: the user's -ctk/-ctv over the pair.
func showCache(choice *fit.Choice, args []string) {
	choice.CacheK, choice.CacheV, _ = llamaserver.CacheTypes(engine.Spec{Args: args, CacheK: choice.CacheK,
		CacheV: choice.CacheV})
}

// specFor is what to start for one model: core's choices, then the user's own arguments. choice is the chat model's
// size and placement (choiceFor); embedding servers keep llama-server's own.
func specFor(c llamacpp.Resolved, m models.Model, embedding bool, choice *fit.Choice, r hw.Report) engine.Spec {
	spec := engine.Spec{Model: m.ID, Path: m.Path, Embedding: embedding, Args: modelArgs(c, m.ID)}
	if !embedding {
		spec.Shape = loadShape(c, m)
		spec.Speculative = c.Speculative(m.ID)
		if choice != nil && choice.SpeculativeOff {
			spec.Speculative = llamaserver.ModeOff
		}
		var vram uint64
		if r.GPU != nil {
			vram = r.GPU.TotalBytes
		}
		spec.UBatch = llamaserver.UBatch(vram)
		if choice != nil {
			spec.Context, spec.Placement = choice.Context, choice.Spec()
			spec.CacheK, spec.CacheV = choice.CacheK, choice.CacheV
		}
		// Embedding servers never take images, so a projector would only cost memory there.
		if c.UseMMProj(m.ID) {
			spec.Projector = m.MMProj
		}
	}
	return spec
}

// prepareEngines runs once at start, after the download queue exists. With the pinned CUDA build on disk it removes
// the older ones; while an older one stands in for a missing pinned build it queues the pinned download by itself
// (the user chose CUDA once; a pin bump is not a new choice).
func prepareEngines(s llamaserver.LlamaServerSettings, env llamaserver.Env, startEngine func() error,
	logger *slog.Logger) {
	if env.Tag != "" {
		if info, err := os.Stat(filepath.Join(env.EnginesDir, env.Tag+"-cuda", "llama-server.exe")); err == nil &&
			info.Mode().IsRegular() {
			removeOlderEngines(env.EnginesDir, env.Tag, logger)
			return
		}
	}
	if !s.NeedsUpdate(env) {
		return
	}
	if err := startEngine(); err != nil {
		logger.Warn("could not queue the CUDA update", "err", err)
		return
	}
	logger.Info("queued the CUDA update", "tag", env.Tag)
}

func removeOlderEngines(enginesDir, tag string, logger *slog.Logger) {
	if err := downloads.RemoveOlderEngines(enginesDir, tag); err != nil {
		logger.Info("older CUDA builds kept until the next start", "err", err)
	}
}

// startFunc wraps the engine's start with the two log lines core.log has always had.
func startFunc(llama *llamaserver.Engine, logger *slog.Logger) func(context.Context, engine.Spec) (engine.Instance, error) {
	return func(ctx context.Context, spec engine.Spec) (engine.Instance, error) {
		logger.Info("starting llama-server", "model", spec.Model, "embedding", spec.Embedding)
		before := llama.Failed()
		inst, err := llama.Start(ctx, spec)
		if failed := llama.Failed(); failed != before {
			logger.Warn("CUDA build failed to start; using the bundled build", "model", spec.Model, "path", failed,
				"err", llama.Fallback())
		}
		if err != nil {
			return nil, err
		}
		logger.Info("llama-server ready", "model", spec.Model, "url", inst.BaseURL())
		return inst, nil
	}
}

// fallbackReason is the sentence GET /api/engines shows when the settings ask for a CUDA build (wanted) and loads use
// the bundled one because it didn't start; "" otherwise.
func fallbackReason(wanted, inUse llamaserver.Build) string {
	if wanted.Kind == "cuda" && inUse.Kind == "bundled" {
		return llamaserver.FallbackReason(wanted.Older)
	}
	return ""
}

// modelKeyFunc is the provider's settings key: the model's own settings plus the engine build the settings ask for, so
// a build switch, a custom path or the pinned CUDA build arriving reloads a loaded model on its next request. build
// ignores a CUDA build's failed start (decision 59): falling back must not reload the model that just loaded on the
// bundled build.
func modelKeyFunc(resolve func() llamacpp.Resolved, build func() llamaserver.Build) func(id string, embedding bool) string {
	return func(id string, embedding bool) string {
		return resolve().Key(id, embedding) + "\x00" + build().Path
	}
}

// notifyOnModelSections calls notify after every change to the provider's or the engine's section.
func notifyOnModelSections(cfg *config.Store, notify func()) (cancel func()) {
	return cfg.Subscribe(func(section string, _ int) {
		if section == llamacpp.ID || section == llamaserver.ID {
			notify()
		}
	})
}

// modelArgs are the user's arguments for one model. A copy, so appending to it never writes into the config.
func modelArgs(c llamacpp.Resolved, id string) []string {
	return c.Args(id)
}
