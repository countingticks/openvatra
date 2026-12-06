// Command core is OpenVatra's local models service. Electron starts it detached (--detach), finds it through
// core.json in the data folder and then talks to it over HTTP on 127.0.0.1.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/countingticks/openvatra/core/internal/api"
	"github.com/countingticks/openvatra/core/internal/attachments"
	"github.com/countingticks/openvatra/core/internal/catalog"
	"github.com/countingticks/openvatra/core/internal/chats"
	"github.com/countingticks/openvatra/core/internal/config"
	"github.com/countingticks/openvatra/core/internal/download"
	"github.com/countingticks/openvatra/core/internal/downloads"
	"github.com/countingticks/openvatra/core/internal/engine"
	"github.com/countingticks/openvatra/core/internal/engine/llamaserver"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/feed"
	"github.com/countingticks/openvatra/core/internal/fit"
	"github.com/countingticks/openvatra/core/internal/hf"
	"github.com/countingticks/openvatra/core/internal/host"
	"github.com/countingticks/openvatra/core/internal/hw"
	"github.com/countingticks/openvatra/core/internal/logs"
	"github.com/countingticks/openvatra/core/internal/models"
	"github.com/countingticks/openvatra/core/internal/profile"
	"github.com/countingticks/openvatra/core/internal/provider"
	"github.com/countingticks/openvatra/core/internal/provider/llamacpp"
	"github.com/countingticks/openvatra/core/internal/removal"
	runengine "github.com/countingticks/openvatra/core/internal/run"
	"github.com/countingticks/openvatra/core/internal/sched"
	"github.com/countingticks/openvatra/core/internal/seam"
	"github.com/countingticks/openvatra/core/internal/store"
	"github.com/countingticks/openvatra/core/internal/trash"
)

const version = "0.1.0"

// logDirEnv is where Electron main says the logs folder is (core.log goes next to main.log).
const logDirEnv = "OPENVATRA_LOG_DIR"

// shutdownGrace is how long in-flight requests get to finish before we give up.
const shutdownGrace = 5 * time.Second

func main() {
	err := run(os.Args[1:], os.Stdout, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "core:", err)
	}
	os.Exit(exitCode(err))
}

// exitCode maps run's result to the process exit code: 0 clean, 3 another core holds the folder, 1 anything else.
func exitCode(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, host.ErrRunning):
		return host.ExitRunning
	default:
		return 1
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("core", flag.ContinueOnError)
	port := fs.Int("port", 0, "port to listen on; 0 lets the OS pick a free one")
	// For the end-to-end tests only: main passes it solely when unpackaged with OPENVATRA_E2E=1.
	testCatalog := fs.String("test-catalog", "", "catalog file that replaces the built-in list and may name a local server")
	hfBase := fs.String("hf-base", "", "a local server that plays huggingface.co (e2e tests)")
	// Both come from Electron main. Without them core still works; it just can't offer the CUDA engine.
	llamaManifest := fs.String("llama-manifest", "", "llama.json with the pinned llama.cpp builds")
	enginesDir := fs.String("engines-dir", "", "folder the downloaded llama.cpp engines go into")
	dataDir := fs.String("data-dir", "", "folder for chats, attachments and documents; created if missing")
	// Without it core knows no default engine and runs no model until a path is chosen.
	llamaDir := fs.String("llama-dir", "", "folder holding the bundled llama-server.exe")
	openapi := fs.Bool("openapi", false, "print the OpenAPI document to stdout and exit")
	// So a killed e2e test leaves no orphan core behind.
	parentPID := fs.Int("parent-pid", 0, "pid whose exit stops core (e2e tests)")
	detach := fs.Bool("detach", false, "start a core detached from this process, print its ready line and exit")
	stopFlag := fs.Bool("stop", false, "stop the core running on --data-dir and exit")
	// Pages from these origins may call core (with a token); main passes the dev server's in development only.
	var origins []string
	fs.Func("origin", "an origin (scheme://host[:port]) whose pages may call core; repeatable", func(v string) error {
		origins = append(origins, v)
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return err
	}
	for _, o := range origins {
		if !isOrigin(o) {
			return fmt.Errorf("--origin %q is not scheme://host[:port]", o)
		}
	}
	// Checked here so a bad value stops core before it listens; the client itself is built once config is up.
	if _, err := hf.New(hf.Config{BaseURL: *hfBase}); err != nil {
		return fmt.Errorf("--hf-base: %w", err)
	}
	var modes []string
	for name, on := range map[string]bool{"--openapi": *openapi, "--detach": *detach, "--stop": *stopFlag} {
		if on {
			modes = append(modes, name)
		}
	}
	if len(modes) > 1 {
		slices.Sort(modes)
		return fmt.Errorf("%s cannot be used together", strings.Join(modes, " and "))
	}

	// Nothing is opened or read: the document comes from the route table alone, so it needs no token.
	if *openapi {
		cfg := config.New(nil, nil)
		registerSections(cfg, llamaserver.Env{}, "")
		_, err := stdout.Write(api.Document(api.Deps{Version: version, Config: cfg}))
		return err
	}
	if *dataDir == "" {
		return errors.New("--data-dir is required")
	}

	// Both run before the logs, the lock and the job object: the launcher must never join a kill-on-close job, or
	// the core it starts would die with it.
	if *stopFlag {
		return stopCore(*dataDir, stderr)
	}
	if *detach {
		return detachCore(dropFlags(args, []string{"detach"}, nil), *dataDir, stdout, stderr)
	}

	// Core makes its own token and publishes it in core.json only.
	token, err := newShellToken()
	if err != nil {
		return err
	}

	logger, logOut, logCloser, err := logs.Setup(os.Getenv(logDirEnv))
	if err != nil {
		return fmt.Errorf("open log: %w", err)
	}
	defer logCloser.Close()
	logger.Info("core starting", "version", version)
	defer logger.Info("core stopped")

	// Before the database and the port: two cores must never share openvatra.db. Closed last, after everything else.
	lock, err := host.Lock(*dataDir)
	if errors.Is(err, host.ErrLocked) {
		logger.Warn("another core is running on this data folder")
		return host.ErrRunning
	}
	if err != nil {
		return fmt.Errorf("lock data folder: %w", err)
	}
	defer lock.Close()

	// stop is the single "please exit" signal; /shutdown and the parent's exit fire it.
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	if *parentPID != 0 {
		err := host.WatchParent(*parentPID, stop)
		if errors.Is(err, host.ErrNoProcess) {
			return fmt.Errorf("parent process %d is not running", *parentPID)
		}
		if err != nil {
			return fmt.Errorf("watch parent process %d: %w", *parentPID, err)
		}
	}

	// Join a kill-on-close Job Object so llama-servers die with us, even after a crash.
	// Not fatal: graceful shutdown still covers normal exits.
	if err := engine.SetupTreeCleanup(); err != nil {
		logger.Warn("job object setup failed", "err", err)
	}

	bus := event.NewBus(256)

	// Not fatal: models and downloads work without chat storage, and the log says why it is missing.
	var chatStore *store.Store
	var cfgDB config.DB // an untyped nil without a database, never a nil *store.Store inside the interface
	eventLog := event.MemoryLog(bus)
	if db, err := store.Open(*dataDir, bus); err != nil {
		logger.Error("open chat database", "err", err)
	} else {
		defer db.Close()
		chatStore, cfgDB, eventLog = db, db, db.Log()
		if err := db.RenameErr(); err != nil {
			logger.Warn("could not rename chats.db to openvatra.db; using the old name this run", "err", err)
		}
		if ro := db.ReadOnly(); ro != nil {
			logger.Warn("chat database is read-only", "err", ro)
		}
	}

	// Loopback only: never reachable from other PCs.
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		return err
	}

	// With port 0 the real port is only known after listening.
	actualPort := ln.Addr().(*net.TCPAddr).Port
	logger.Info("listening", "port", actualPort)

	// Fatal when it fails: a core nobody can find would hold the lock for nothing. The token goes in the file only.
	d := host.Discovery{PID: os.Getpid(), Port: actualPort, Token: token, Version: version, API: api.APILevel,
		Args: hostArgs(args), StartedAt: time.Now().UTC()}
	if d.Exe, err = exePath(); err == nil {
		err = host.WriteDiscovery(*dataDir, d)
	}
	if err != nil {
		ln.Close()
		return fmt.Errorf("write core.json: %w", err)
	}
	logger.Info("wrote core.json", "port", actualPort, "pid", d.PID)
	defer func() {
		if err := host.RemoveDiscovery(*dataDir, d.PID); err != nil {
			logger.Warn("could not remove core.json", "err", err)
		}
	}()

	if chatStore != nil && chatStore.ReadOnly() == nil {
		go trimSystemEvents(ctx, chatStore, 24*time.Hour, time.Now, logger)
	}

	var cuda *downloads.Engine
	if *llamaManifest != "" && *enginesDir != "" {
		if cuda, err = downloads.LoadEngine(*llamaManifest, *enginesDir); err != nil {
			logger.Warn("no CUDA engine offered", "err", err) // a build bug at worst: the rest of core is unaffected
			cuda = nil
		}
	}
	env := llamaserver.Env{LlamaDir: *llamaDir, EnginesDir: *enginesDir}
	if cuda != nil {
		env.Tag = cuda.Tag
	}
	home, _ := os.UserHomeDir() // "" = no default models folder

	// The model settings live in openvatra.db, one section per owner. Every use reads the live value, so a change in
	// Settings applies without restarting core.
	cfg := config.New(cfgDB, logger)
	if err := config.SplitModels(ctx, cfgDB, logger); err != nil {
		logger.Error("split models config section", "err", err) // the old row stays; both sections use defaults
	}
	if err := llamacpp.UpgradeOptions(ctx, cfgDB, logger); err != nil {
		logger.Error("upgrade provider.llamacpp options", "err", err) // Register validates the row as it is
	}
	// The report measures lazily, on its first Get, so it can exist before the sections do. It asks the engine with
	// no NVIDIA answer: `auto` then probes with the bundled build (which lists NVIDIA cards too), and the report
	// never waits for itself.
	// Set below; Older reads it at call time. After an older CUDA build failed to start in this run, every resolve
	// (loads, Effective, the hardware probe, /api/engines) picks the bundled build instead.
	var llama *llamaserver.Engine
	env.Older = func() string {
		if llama != nil && llama.Fallback() != nil {
			return ""
		}
		return llamaserver.NewestOlder(*enginesDir, env.Tag)
	}
	probeEnv := env
	hardware := hw.NewChecker(func() string {
		return config.Get[llamaserver.LlamaServerSettings](cfg, llamaserver.ID).Resolve(probeEnv)
	}, logger)
	env.NVIDIA = func() bool {
		g := hardware.Get().GPU
		return g != nil && g.Vendor == hw.VendorNVIDIA
	}
	registerSections(cfg, env, home)
	enginePath := func() llamaserver.Build {
		return config.Get[llamaserver.LlamaServerSettings](cfg, llamaserver.ID).ResolveBuild(env)
	}
	resolve := func() llamacpp.Resolved {
		return config.Get[llamacpp.LlamaCppSettings](cfg, llamacpp.ID).Resolve(home)
	}
	engineSeam := seam.NewRegistry[engine.Engine]()
	llama = llamaserver.New(enginePath, logOut)
	engineSeam.Register(llama)
	// Each model's size and placement are chosen for the hardware report.
	providerSeam := seam.NewRegistry[provider.Provider]()
	// Estimates, with what real loads measured taking their place; without a database every choice is an estimate.
	needs := measuredNeedsFor(chatStore, llama.Needs, logger)
	// Set below once the database is known to be writable; read at call time, so the provider can be made first.
	var files *attachments.Service
	discover := func() []models.Model {
		found, err := models.Discover(resolve().ModelsDir)
		if err != nil {
			return nil
		}
		return found
	}
	corr := newSpeedCorrection(chatStore, discover, logger)
	lc := llamacpp.New(llamacpp.Config{
		Image: func(ctx context.Context, ref string) (string, []byte, error) {
			if files == nil {
				return "", nil, provider.ErrImageGone
			}
			mime, data, err := files.Image(ctx, ref)
			if errors.Is(err, attachments.ErrNotFound) {
				return "", nil, provider.ErrImageGone
			}
			return mime, data, err
		},
		Plan:           planFunc(resolve, hardware.Get, needs, logger),
		Record:         recordFunc(chatStore, logger, corr.Invalidate),
		Start:          startFunc(llama, logger),
		EmbeddingModel: func() string { return resolveEmbedding(resolve()) },
		IdleTimeout: func(id string) time.Duration {
			r := resolve()
			if id == resolveEmbedding(r) {
				return 0 // the serving embedding model never unloads, whichever way it was chosen
			}
			return r.IdleTimeout()
		},
		List: func() ([]provider.Model, error) {
			c := resolve() // one snapshot, so a config change mid-call can't mix old and new values
			found, err := models.Discover(c.ModelsDir)
			if err != nil {
				return nil, err
			}
			return toProviderModels(c, found, hardware.Get(), needs), nil
		},
	})
	providerSeam.Register(lc)
	cfg.Subscribe(func(section string, _ int) {
		if section == llamacpp.ID {
			lc.Notify() // a new models folder changes the list although no model changed state
		}
	})
	entries, err := catalog.Builtin()
	if err != nil {
		return fmt.Errorf("built-in catalog: %w", err) // a build bug; its test keeps it from shipping
	}
	dler := download.New()
	if *testCatalog != "" {
		data, err := os.ReadFile(*testCatalog)
		if err != nil {
			return fmt.Errorf("test catalog: %w", err)
		}
		if entries, err = catalog.ParseTest(data); err != nil {
			return fmt.Errorf("test catalog: %w", err)
		}
		dler.AllowLocalHTTP = true
		dler.AllowHost = func(h string) bool { return download.HuggingFaceHost(h) || h == "127.0.0.1" || h == "localhost" }
		logger.Warn("using a test catalog", "file", *testCatalog)
	}
	if *hfBase != "" {
		// 083's downloads of a pick reach the same local server.
		dler.AllowLocalHTTP = true
		dler.AllowHost = func(h string) bool { return download.HuggingFaceHost(h) || h == "127.0.0.1" || h == "localhost" }
		logger.Warn("using a local Hugging Face", "base", *hfBase)
	}
	hfClient, err := hf.New(hf.Config{BaseURL: *hfBase, Version: version, Hardware: hardware.Get,
		ModelsDir: func() string { return resolve().ModelsDir }, Logger: logger,
		Correction: func() float64 { return corr.Get(hardware.Get()) }})
	if err != nil {
		return fmt.Errorf("--hf-base: %w", err)
	}
	cat := catalog.New(entries, hardware.Get, func() string { return resolve().ModelsDir },
		func() float64 { return corr.Get(hardware.Get()) })
	owner := func(p string) (models.Owner, bool) {
		n, t, ok := cat.Owner(p)
		return models.Owner{Name: n, Tags: t}, ok
	}
	listModels := func() ([]models.Model, error) {
		c := resolve()
		found, err := models.Discover(c.ModelsDir)
		described := models.Describe(found, owner)
		for i := range described {
			described[i].Vision = visionOf(c, described[i])
		}
		return described, err
	}
	// A finished download changes what is on disk: tell every listener to re-read the models.
	sources := []downloads.Source{downloads.CatalogSource(entries)}
	if cuda != nil { // a nil *Engine inside the interface would not read as nil
		sources = append(sources, cuda)
	}
	// Hugging Face downloads are kept in the database; without a writable one they are refused (decision 30).
	var picks *downloads.Picks
	if chatStore != nil && chatStore.ReadOnly() == nil {
		if picks, err = downloads.LoadPicks(ctx, chatStore, *hfBase, logger); err != nil {
			logger.Error("could not read the Hugging Face downloads", "err", err)
			picks = nil
		}
	}
	var onEngineReady func()
	if cuda != nil {
		// The next load resolves the pinned build, so a partly removed older folder is never started again.
		onEngineReady = func() { removeOlderEngines(*enginesDir, cuda.Tag, logger) }
	}
	dl := downloads.New(downloads.Config{
		Downloader:    dler,
		Sources:       sources,
		ModelsDir:     func() string { return resolve().ModelsDir },
		OnFinish:      lc.Notify,
		OnEngineReady: onEngineReady,
		Picks:         picks,
	})
	defer dl.Close()
	if cuda != nil {
		// In a goroutine: NVIDIA may probe the hardware.
		go prepareEngines(config.Get[llamaserver.LlamaServerSettings](cfg, llamaserver.ID), env, dl.StartEngine, logger)
	}
	remover := removal.New(removal.Config{
		Resident: lc, Catalog: cat, Downloads: dl, ModelsDir: func() string { return resolve().ModelsDir },
		List: listModels, Trash: trash.Move, Logger: logger,
	})
	pinned := downloads.PinnedTag(*llamaManifest)
	var cudaBytes int64
	if cuda != nil {
		for _, f := range cuda.Files {
			cudaBytes += f.SizeBytes
		}
	}
	engines := func() downloads.EnginesBody {
		fallback := ""
		if llama.Fallback() != nil {
			fallback = llamaserver.FallbackReason
		}
		b := enginePath() // one resolve per call, so the fields agree with each other
		return downloads.Engines(downloads.EnginesState{
			LlamaDir: *llamaDir, EnginesDir: *enginesDir, PinnedTag: pinned, CudaBytes: cudaBytes,
			Kind: b.Kind, Tag: b.Tag, Older: b.Older, Downloads: dl.Items(), Fallback: fallback,
		})
	}
	// The list and the models event show the choice each model loads with, for the config and hardware of the moment.
	choose := func(m models.Model) *fit.Choice {
		r := hardware.Get()
		return listedChoice(resolve(), m, r, needs, corr.Get(r))
	}
	fitAt := fitFunc(resolve, hardware.Get, needs, corr)
	feed.Start(ctx, eventLog, lc, listModels, choose, dl)
	defer lc.Close() // after the server is down, so no request is mid-stream
	// Runs need a writable database; without one the run and chat routes answer 503 and /v1 takes no lease.
	var engine *runengine.Engine
	var chatService *chats.Service
	var scheduler sched.Scheduler // an untyped nil without a database, never a nil *sched.FIFO inside the interface
	if chatStore != nil && chatStore.ReadOnly() == nil {
		files = attachments.New(attachments.Config{Dir: filepath.Join(*dataDir, "attachments"), Store: chatStore,
			Logger: logger})
		if err := files.CleanPending(ctx); err != nil { // not fatal: the next start tries again
			logger.Error("clean pending attachments", "err", err)
		}
		fifo := sched.NewFIFO(func(st sched.State) { eventLog.Publish("system", schedState(st)) })
		engine = runengine.New(runengine.Config{Log: eventLog, Views: chatStore, Chat: lc, Sched: fifo,
			Model:    runModelFunc(lc.Model, func() ([]models.Model, error) { return models.Discover(resolve().ModelsDir) }),
			Profiles: profile.Builtin(), Counter: lc, Logger: logger, Files: files,
			Instructions: func() string { return config.Get[chats.Settings](cfg, chats.ID).Instructions }})
		chatService = chats.New(chats.Config{Store: chatStore, Engine: engine, Config: cfg, Models: lc.Models, Files: files,
			Logger: logger})
		scheduler = fifo
		// Before serving, so no client sees a run that is open but has no worker. Not fatal: those runs stay open
		// and the next start tries again.
		if err := engine.Recover(ctx); err != nil {
			logger.Error("mark interrupted runs", "err", err)
		}
		// Deferred after lc.Close, so it runs first: once the server is down, before the provider and the store
		// close. It writes nothing, so the next start marks the open runs interrupted.
		defer engine.Close()
	}
	// BaseContext ties every request to ctx: once we are told to exit, long-lived requests (the event stream the UI
	// keeps open) end at once instead of making Shutdown wait out its whole grace period.
	srv := &http.Server{
		Handler: api.NewHandler(api.Deps{
			Token: token, Origins: origins, Port: actualPort, Version: version, Shutdown: stop, ListModels: listModels, Choose: choose, Fit: fitAt, Resident: lc, Upstream: lc,
			Config: cfg, Hardware: hardware, Catalog: cat, Removal: remover, Downloads: dl, Engines: engines, HF: hfClient,
			Log: eventLog, Chats: chatService, Runs: engine, Attachments: files, Sched: scheduler, Logger: logger,
		}),
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	select {
	case err := <-serveErr:
		return err // the listener failed on its own
	case <-ctx.Done():
	}

	// Shutdown stops accepting, lets running requests finish, then returns.
	shutCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		return err
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// isOrigin reports whether v is an origin as a browser sends it: a scheme and a host, an optional port, nothing else.
func isOrigin(v string) bool {
	u, err := url.Parse(v)
	return err == nil && u.Scheme != "" && u.Host != "" && u.Opaque == "" && u.User == nil && u.Path == "" &&
		u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}

// registerSections registers every config section on cfg, each with its owner's type; run and --openapi share it.
func registerSections(cfg *config.Store, env llamaserver.Env, home string) {
	config.Register(cfg, llamaserver.ID, llamaserver.DefaultSettings(), llamaserver.Effective(env))
	config.Register(cfg, llamacpp.ID, llamacpp.DefaultSettings(), llamacpp.Effective(home))
	config.Register[chats.Settings, struct{}](cfg, chats.ID, chats.DefaultSettings(), nil)
}

// schedState is the scheduler's state as the retained sched.state event carries it.
func schedState(st sched.State) event.SchedState {
	out := event.SchedState{Holder: st.Holder, Waiting: make([]event.SchedWaiting, 0, len(st.Waiting))}
	for _, w := range st.Waiting {
		out.Waiting = append(out.Waiting, event.SchedWaiting{RunID: w.RunID, Why: w.Why})
	}
	return out
}

// resolveEmbedding is the id of the embedding model that serves under c: the chosen one if it is an embedding model,
// else the first one found (Automatic), else "".
func resolveEmbedding(c llamacpp.Resolved) string {
	found, err := models.Discover(c.ModelsDir)
	if err != nil {
		return ""
	}
	return models.ResolveEmbedding(found, c.EmbeddingModel)
}

// needsFor gives the Needs for what spec would start: its measurements first, then the engine's estimate.
type needsFor func(spec engine.Spec) fit.Needs

// measuredNeeds answers from the measured rows where one matches the size, placement and speculative mode asked about,
// and from needs otherwise. A row with only a speed keeps the estimate's memory and adds the speed. Another mode's row
// measured another draft cache and speed, so turning Faster answers off falls back to the estimate (decision 4).
func measuredNeeds(rows []store.ModelFit, needs fit.Needs) fit.Needs {
	return func(s engine.Spec) engine.Resources {
		placement, layers := fit.PlacementName(s.Placement), 0
		if placement == fit.PlaceLayers {
			layers = s.Placement.Layers
		}
		mode := llamaserver.SpeculativeMode(s)
		for _, row := range rows {
			rowMode := row.Speculative
			if rowMode == "" {
				rowMode = llamaserver.ModeOff
			}
			if row.Context != s.Context || row.Placement != placement || row.Layers != layers || rowMode != mode {
				continue
			}
			if row.Memory {
				return engine.Resources{VRAMBytes: row.VRAMBytes, RAMBytes: row.RAMBytes, Known: true, Source: "measured",
					TokensPerSecond: row.TokensPerSecond, GPUExpertLayers: row.GPUExpertLayers}
			}
			res := needs(s)
			if res.Known {
				res.TokensPerSecond = row.TokensPerSecond
			}
			return res
		}
		return needs(s)
	}
}

// measuredNeedsFor reads the measured rows of the model spec starts, once per call. Without a database, or when they
// can't be read, it is plain needs. The estimate always sees spec's arguments (the KV cache types) and speculative
// setting (the draft cache): fit builds its own specs without them.
func measuredNeedsFor(db *store.Store, needs fit.Needs, logger *slog.Logger) needsFor {
	return func(spec engine.Spec) fit.Needs {
		// The rows are matched by speculative mode too, so measuredNeeds needs the setting as much as the estimate.
		withModel := func(answer fit.Needs) fit.Needs {
			return func(s engine.Spec) engine.Resources {
				s.Args, s.Speculative = spec.Args, spec.Speculative
				return answer(s)
			}
		}
		if db == nil {
			return withModel(needs)
		}
		key, err := fitModelKey(spec)
		if err != nil {
			logger.Debug("no measured fits: the model file can't be read", "model", spec.Model, "err", err)
			return withModel(needs)
		}
		rows, err := db.ModelFits(context.Background(), key)
		if err != nil {
			logger.Debug("no measured fits: the database can't be read", "model", spec.Model, "err", err)
			return withModel(needs)
		}
		return withModel(measuredNeeds(rows, needs))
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

// recordFunc keeps what the provider measured; a failure is a warning and nothing else. nil without a database.
// onPlain, when set, is called after a plain speed was kept: the correction of the estimates may have changed.
func recordFunc(db *store.Store, logger *slog.Logger, onPlain func()) func(llamacpp.Measurement) {
	if db == nil {
		return nil
	}
	return func(m llamacpp.Measurement) {
		key, err := fitModelKey(m.Spec)
		if err == nil {
			place := store.FitPlace{Context: m.Spec.Context, Placement: fit.PlacementName(m.Spec.Placement),
				Speculative: llamaserver.SpeculativeMode(m.Spec)}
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
				if err == nil && onPlain != nil {
					onPlain()
				}
			}
		}
		if err != nil {
			logger.Warn("could not keep a measurement", "model", m.Spec.Model, "err", err)
		}
	}
}

// visionOf reports whether chat model m sees images under c: a projector was found and its arguments don't turn it off.
func visionOf(c llamacpp.Resolved, m models.Model) bool {
	return m.Kind == models.KindChat && m.MMProj != "" && c.UseMMProj(m.ID)
}

// toProviderModels is the models folder as the provider seam shows it: readable chat and embedding models, in order.
// A chat model's Context is the size it loads with under r.
func toProviderModels(c llamacpp.Resolved, found []models.Model, r hw.Report, needs needsFor) []provider.Model {
	out := make([]provider.Model, 0, len(found))
	for _, m := range found {
		switch m.Kind {
		case models.KindChat:
			out = append(out, provider.Model{
				ID: m.ID, Kind: provider.ModelChat, Vision: visionOf(c, m),
				Context:  chosen(c, m, r, needs).Context,
				Thinking: provider.Thinking{Mode: m.Thinking.Mode, Efforts: m.Thinking.Efforts},
			})
		case models.KindEmbedding:
			out = append(out, provider.Model{ID: m.ID, Kind: provider.ModelEmbedding})
		}
	}
	return out
}

// planFunc builds the provider's planner: look the model up on disk and say what to start for it, at the size and
// placement fit chooses for the hardware (the cached report).
func planFunc(resolve func() llamacpp.Resolved, hardware func() hw.Report, needs needsFor,
	logger *slog.Logger,
) func(id string, embedding bool) (engine.Spec, error) {
	return func(id string, embedding bool) (engine.Spec, error) {
		c := resolve() // one snapshot, so a config change mid-call can't mix old and new values
		found, err := models.Discover(c.ModelsDir)
		if err != nil {
			return engine.Spec{}, err
		}
		return planModel(c, found, id, embedding, hardware(), needs, logger)
	}
}

// planModel is planFunc's answer over the models already found (as fitModel is fitFunc's). A model that refusal
// turns down gets no spec, so the provider starts nothing and keeps what is loaded.
func planModel(c llamacpp.Resolved, found []models.Model, id string, embedding bool, r hw.Report, needs needsFor,
	logger *slog.Logger,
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
			choice = chosen(c, m, r, needs)
		}
		return specFor(c, m, embedding, choice), nil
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
func chosen(c llamacpp.Resolved, m models.Model, r hw.Report, needs needsFor) *fit.Choice {
	size, placement := c.Size(m.ID)
	return choiceFor(c, m, r, needs, size, placement)
}

// listedChoice is chosen with the speed filled in: what the models list shows.
func listedChoice(c llamacpp.Resolved, m models.Model, r hw.Report, needs needsFor, correction float64) *fit.Choice {
	ch := chosen(c, m, r, needs)
	if ch != nil {
		*ch = fit.WithSpeed(*ch, loadShape(c, m), r, correction)
	}
	return ch
}

// speedCorrection is how much faster or slower than the estimate this PC's plain speeds ran (fit.Correction), kept
// until a plain speed is recorded or the bandwidths change.
type speedCorrection struct {
	db         *store.Store
	models     func() []models.Model
	logger     *slog.Logger
	mu         sync.Mutex // held while reading the table, so concurrent callers compute once
	valid      bool
	gpuBW, rBW uint64
	value      float64
}

func newSpeedCorrection(db *store.Store, installed func() []models.Model, logger *slog.Logger) *speedCorrection {
	return &speedCorrection{db: db, models: installed, logger: logger}
}

// Get is the correction for r; 1 without a database or any usable sample.
func (s *speedCorrection) Get(r hw.Report) float64 {
	if s == nil || s.db == nil {
		return 1
	}
	var gpuBW uint64
	if r.GPU != nil {
		gpuBW = r.GPU.Bandwidth
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.valid && s.gpuBW == gpuBW && s.rBW == r.RAMBandwidth {
		return s.value
	}
	rows, err := s.db.PlainSpeeds(context.Background())
	if err != nil {
		s.logger.Debug("speed correction: plain speeds unreadable", "err", err)
		return 1
	}
	installed := s.models()
	var samples []fit.Sample
	for _, row := range rows {
		i := slices.IndexFunc(installed, func(m models.Model) bool { return m.ID == row.ModelID })
		if i < 0 || installed[i].Kind != models.KindChat || installed[i].Shape.FileBytes != row.FileBytes {
			continue // deleted or replaced file
		}
		if row.Placement == fit.PlaceExperts && !row.Memory && row.GPUExpertLayers == 0 {
			continue
		}
		shape := installed[i].Shape
		c := fit.Choice{Fit: fit.FitFits, Placement: row.Placement, Layers: row.Layers, GPUExpertLayers: row.GPUExpertLayers,
			ExpertLayers: shape.Layers}
		if row.Memory {
			c.VRAMBytes, c.RAMBytes = row.VRAMBytes, row.RAMBytes
		}
		samples = append(samples, fit.Sample{Plain: row.PlainTokensPerSecond, Estimate: fit.Speed(shape, c, r)})
	}
	s.value = fit.Correction(samples)
	s.valid, s.gpuBW, s.rBW = true, gpuBW, r.RAMBandwidth
	s.logger.Debug("speed correction", "value", s.value, "rows", len(rows), "samples", len(samples))
	return s.value
}

// Invalidate makes the next Get read the table again.
func (s *speedCorrection) Invalidate() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.valid = false
	s.mu.Unlock()
}

// fitFunc answers what a context size (0 = auto) and placement would mean for chat model id, in place of the stored
// ones. Nothing is loaded, written or published.
func fitFunc(resolve func() llamacpp.Resolved, hardware func() hw.Report, needs needsFor, corr *speedCorrection,
) func(id string, context int, placement string) (fit.Choice, error) {
	return func(id string, context int, placement string) (fit.Choice, error) {
		c := resolve()
		found, err := models.Discover(c.ModelsDir)
		if err != nil {
			return fit.Choice{}, err
		}
		r := hardware()
		return fitModel(c, found, id, r, needs, context, placement, corr.Get(r))
	}
}

// fitModel is fitFunc over the models already found. An id that is not a chat model is an unknown model.
func fitModel(c llamacpp.Resolved, found []models.Model, id string, r hw.Report, needs needsFor, context int,
	placement string, correction float64,
) (fit.Choice, error) {
	for _, m := range found {
		if m.ID != id {
			continue
		}
		if choice := choiceFor(c, m, r, needs, context, placement); choice != nil {
			return fit.WithSpeed(*choice, loadShape(c, m), r, correction), nil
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
// model that is not a chat model.
func choiceFor(c llamacpp.Resolved, m models.Model, r hw.Report, needs needsFor, context int, placement string) *fit.Choice {
	if m.Kind != models.KindChat {
		return nil
	}
	choice := fit.Check(loadShape(c, m), r, needs(specFor(c, m, false, nil)), context, placement)
	return &choice
}

// specFor is what to start for one model: core's choices, then the user's own arguments. choice is the chat model's
// size and placement (choiceFor); embedding servers keep llama-server's own.
func specFor(c llamacpp.Resolved, m models.Model, embedding bool, choice *fit.Choice) engine.Spec {
	spec := engine.Spec{Model: m.ID, Path: m.Path, Embedding: embedding, Args: modelArgs(c, m.ID)}
	if !embedding {
		spec.Shape = loadShape(c, m)
		spec.Speculative = c.Speculative(m.ID)
		if choice != nil {
			spec.Context, spec.Placement = choice.Context, choice.Spec()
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
		before := llama.Fallback()
		inst, err := llama.Start(ctx, spec)
		if fb := llama.Fallback(); before == nil && fb != nil {
			logger.Warn("older CUDA build failed to start; using the bundled build", "model", spec.Model, "err", fb)
		}
		if err != nil {
			return nil, err
		}
		logger.Info("llama-server ready", "model", spec.Model, "url", inst.BaseURL())
		return inst, nil
	}
}

// modelArgs are the user's arguments for one model. A copy, so appending to it never writes into the config.
func modelArgs(c llamacpp.Resolved, id string) []string {
	return c.Args(id)
}

// newShellToken makes the shell token core publishes in core.json: 32 random bytes as lowercase hex.
func newShellToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("make token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// dropFlags removes the named bool flags and the named flags that take a value, order kept.
func dropFlags(args []string, bools, valued []string) []string {
	out := []string{}
	for i := 0; i < len(args); i++ {
		name, hasValue, ok := flagName(args[i])
		switch {
		case ok && slices.Contains(bools, name):
		case ok && slices.Contains(valued, name):
			if !hasValue {
				i++ // the value is the next argument
			}
		default:
			out = append(out, args[i])
		}
	}
	return out
}

// flagName splits "-name", "--name" or either with "=value" into the name and whether the value is attached.
func flagName(arg string) (name string, hasValue, ok bool) {
	if !strings.HasPrefix(arg, "-") || arg == "-" || arg == "--" {
		return "", false, false
	}
	name = strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-")
	name, _, hasValue = strings.Cut(name, "=")
	return name, hasValue, true
}

// hostArgs is the fingerprint part of our arguments: everything but the flags that only say how this run started.
func hostArgs(args []string) []string {
	return dropFlags(args, []string{"detach"}, []string{"port", "parent-pid"})
}

// exePath is this executable's real path, symlinks resolved, so two starts of the same build compare equal.
func exePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

// writeReady prints the one JSON line main waits for.
func writeReady(w io.Writer, port, pid int) error {
	return json.NewEncoder(w).Encode(map[string]any{
		"event":   "ready",
		"port":    port,
		"pid":     pid,
		"version": version,
	})
}

// detachTimeout is how long the launcher waits for the core it started to write core.json.
const detachTimeout = 15 * time.Second

// detachCore starts this exe with args as a core that outlives us and prints its ready line. The core is the same
// build, so the ready line's version is ours.
func detachCore(args []string, dataDir string, stdout, stderr io.Writer) error {
	exe, err := exePath()
	if err != nil {
		return err
	}
	r, err := host.Detach(exe, args, dataDir, detachTimeout)
	if errors.Is(err, host.ErrRunning) {
		if _, err := fmt.Fprintln(stdout, `{"event":"running"}`); err != nil {
			return err
		}
		return host.ErrRunning
	}
	if err != nil {
		return err
	}
	if !r.Breakaway {
		fmt.Fprintln(stderr, "core: started without breakaway from the job; it may stop with its starter")
	}
	return writeReady(stdout, r.Port, r.PID)
}

// Vars so tests can shorten them.
var (
	stopRequestTimeout = 3 * time.Second // a core that does not answer /shutdown by then counts as hung
	stopWait           = 8 * time.Second // how long a stopping core gets to exit
)

// stopCore asks the core named by dataDir's core.json to shut down and waits for it to exit. No core, or a stale file
// whose core does not answer as ours, is not an error: there is nothing to stop. It never kills and never deletes
// core.json, and the token never reaches stderr.
func stopCore(dataDir string, stderr io.Writer) error {
	d, err := host.ReadDiscovery(dataDir)
	if errors.Is(err, host.ErrNoDiscovery) {
		fmt.Fprintln(stderr, "core: no core is running")
		return nil
	}
	if err != nil {
		fmt.Fprintln(stderr, "core: core.json is unreadable:", err)
		return nil
	}

	req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/shutdown", d.Port), nil)
	if err != nil {
		fmt.Fprintf(stderr, "core: no core from core.json is running (%v)\n", err)
		return nil
	}
	req.Header.Set("Authorization", "Bearer "+d.Token)
	resp, err := (&http.Client{Timeout: stopRequestTimeout}).Do(req)
	var netErr net.Error
	switch {
	case err == nil:
		resp.Body.Close()
		if resp.StatusCode != http.StatusAccepted {
			fmt.Fprintf(stderr, "core: no core from core.json is running (status %d)\n", resp.StatusCode)
			return nil
		}
	case errors.As(err, &netErr) && netErr.Timeout():
		// Connected but no answer: a hung core, so wait on its pid as after a 202.
	default:
		// A refused connection: the file is stale and its pid may already belong to another process.
		fmt.Fprintf(stderr, "core: no core from core.json is running (%v)\n", err)
		return nil
	}

	exited, err := host.WaitExit(d.PID, stopWait)
	if err != nil {
		return err
	}
	if !exited {
		return fmt.Errorf("core (pid %d) is still running", d.PID)
	}
	return nil
}

// systemRetention is how long system events are kept; other streams are never trimmed.
const systemRetention = 30 * 24 * time.Hour

type systemTrimmer interface {
	TrimSystem(ctx context.Context, before time.Time) (int64, error)
}

// trimSystemEvents trims old system events at once and then every `every` until ctx ends. A failed trim is logged
// and tried again next time.
func trimSystemEvents(ctx context.Context, t systemTrimmer, every time.Duration, now func() time.Time, logger *slog.Logger) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		n, err := t.TrimSystem(ctx, now().Add(-systemRetention))
		switch {
		case err != nil:
			logger.Error("trim system events", "err", err)
		case n > 0:
			logger.Info("trimmed old system events", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if ctx.Err() != nil { // both were ready and select picked the tick
			return
		}
	}
}
