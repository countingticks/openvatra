// Command core is OpenVatra's local models service. Electron starts it detached (--detach), finds it through
// core.json in the data folder and then talks to it over HTTP on 127.0.0.1.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/countingticks/openvatra/core/internal/api"
	"github.com/countingticks/openvatra/core/internal/attachments"
	"github.com/countingticks/openvatra/core/internal/backup"
	"github.com/countingticks/openvatra/core/internal/catalog"
	"github.com/countingticks/openvatra/core/internal/chats"
	"github.com/countingticks/openvatra/core/internal/config"
	"github.com/countingticks/openvatra/core/internal/datajob"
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
	"github.com/countingticks/openvatra/core/internal/importer"
	"github.com/countingticks/openvatra/core/internal/logs"
	"github.com/countingticks/openvatra/core/internal/models"
	"github.com/countingticks/openvatra/core/internal/ocr"
	"github.com/countingticks/openvatra/core/internal/profile"
	"github.com/countingticks/openvatra/core/internal/projects"
	"github.com/countingticks/openvatra/core/internal/prompts"
	"github.com/countingticks/openvatra/core/internal/provider"
	"github.com/countingticks/openvatra/core/internal/provider/llamacpp"
	"github.com/countingticks/openvatra/core/internal/rag"
	"github.com/countingticks/openvatra/core/internal/removal"
	runengine "github.com/countingticks/openvatra/core/internal/run"
	"github.com/countingticks/openvatra/core/internal/sched"
	"github.com/countingticks/openvatra/core/internal/seam"
	"github.com/countingticks/openvatra/core/internal/search"
	"github.com/countingticks/openvatra/core/internal/store"
	"github.com/countingticks/openvatra/core/internal/trash"
	"github.com/countingticks/openvatra/core/internal/web"
)

const version = "0.1.0"

// logDirEnv is where Electron main says the logs folder is (core.log goes next to main.log).
const logDirEnv = "OPENVATRA_LOG_DIR"

// shutdownGrace is how long in-flight requests get to finish before we give up.
const shutdownGrace = 5 * time.Second

// temporaryGrace is how long a stopping core gives the deletion of temporary chats; the next start deletes the rest.
const temporaryGrace = 3 * time.Second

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
	searchBase := fs.String("search-base", "", "a local server that plays every search provider and serves pages (e2e tests)")
	browserSites := fs.String("browser-sites", "", "name=127.0.0.1:port,…: local servers the browser's relay reaches by these names (e2e tests)")
	// Both come from Electron main. Without them core still works; it just can't offer the CUDA engine.
	llamaManifest := fs.String("llama-manifest", "", "llama.json with the pinned llama.cpp builds")
	enginesDir := fs.String("engines-dir", "", "folder the downloaded llama.cpp engines go into")
	cacheDir := fs.String("cache-dir", "", "folder for saved prompt caches; empty = none are kept")
	dataDir := fs.String("data-dir", "", "folder for chats, attachments and documents; created if missing")
	// Without it core knows no default engine and runs no model until a path is chosen.
	llamaDir := fs.String("llama-dir", "", "folder holding the bundled llama-server.exe")
	// Without it Windows' own recognition reads scanned pages.
	tesseractDir := fs.String("tesseract-dir", "", "folder holding the bundled Tesseract")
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
	if *searchBase != "" && !localSearchBase(*searchBase) {
		return fmt.Errorf("--search-base %q is not http://127.0.0.1:<port> or http://localhost:<port>", *searchBase)
	}
	sites, err := parseBrowserSites(*browserSites)
	if err != nil {
		return err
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
	// Before anything opens a file of the data folder. Fatal when it can't be finished or taken back: the folder may hold
	// the files of two backups then, and the next start goes on.
	restore, err := backup.Finish(*dataDir, time.Now(), logger)
	if err != nil {
		return err
	}
	// Before the database opens: the leftovers are whole copies of it.
	if err := backup.RemoveLeftovers(*dataDir); err != nil {
		logger.Warn("could not remove what an unfinished backup or restore left", "err", err)
	}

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

	var chatService *chats.Service // made below; stays nil without a database
	// Files of their own, so they work without the database.
	savedPrompts := prompts.New(prompts.Config{Dir: filepath.Join(*dataDir, "prompts"), Trash: trash.Move, Logger: logger,
		Renamed: func(from, to string) {
			if chatService != nil {
				chatService.RenamePersona(ctx, from, to)
			}
		}})

	// Not fatal: models and downloads work without chat storage, and the log says why it is missing.
	var chatStore *store.Store
	var cfgDB config.DB // an untyped nil without a database, never a nil *store.Store inside the interface
	eventLog := event.MemoryLog(bus)
	db, err := store.Open(*dataDir, bus)
	if restore == backup.Done && (err != nil || db.ReadOnly() != nil) {
		logger.Error("the restored database doesn't open; putting the data from before back", "err", err)
		if err == nil {
			db.Close()
		}
		if err := backup.Revert(*dataDir, time.Now(), logger); err != nil {
			return err
		}
		restore = backup.Failed
		db, err = store.Open(*dataDir, bus)
	}
	if err != nil {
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
		driverCUDA := hw.CUDAVersion()
		if cuda, err = downloads.LoadEngine(*llamaManifest, *enginesDir, driverCUDA); err != nil {
			logger.Warn("no CUDA engine offered", "err", err) // a build bug at worst: the rest of core is unaffected
			cuda = nil
		} else if cuda != nil {
			logger.Info("CUDA engine offered", "tag", cuda.Tag, "cuda", cuda.CUDA, "driver", driverCUDA)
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
	env.Older = func() string { return llamaserver.NewestOlder(*enginesDir, env.Tag) }
	// Set below; Failed and the hardware report read it at call time. After a CUDA build failed to start in this run,
	// every resolve (loads, Effective, the hardware probe, /api/engines) picks the bundled build instead.
	var llama *llamaserver.Engine
	env.Failed = func() string {
		if llama == nil {
			return ""
		}
		return llama.Failed()
	}
	probeEnv := env
	hardware := hw.NewChecker(func() string {
		return config.Get[llamaserver.LlamaServerSettings](cfg, llamaserver.ID).Resolve(probeEnv)
	}, func() []int {
		if llama == nil {
			return nil
		}
		return llama.PIDs()
	}, logger)
	env.NVIDIA = func() bool {
		g := hardware.Get().GPU
		return g != nil && g.Vendor == hw.VendorNVIDIA
	}
	registerSections(cfg, env, home)
	if *searchBase != "" {
		logger.Warn("using a local search service")
	}
	// Made with or without a writable database: the section then reads its defaults.
	searcher := search.New(search.Config{Dir: *dataDir, SearchBase: *searchBase, Version: version, Logger: logger,
		Settings: func() search.SearchSettings { return config.Get[search.SearchSettings](cfg, search.ID) }})
	enginePath := func() llamaserver.Build {
		return config.Get[llamaserver.LlamaServerSettings](cfg, llamaserver.ID).ResolveBuild(env)
	}
	// The build the settings ask for, whether or not it started (decision 59).
	wantedEnv := env
	wantedEnv.Failed = nil
	wantedBuild := func() llamaserver.Build {
		return config.Get[llamaserver.LlamaServerSettings](cfg, llamaserver.ID).ResolveBuild(wantedEnv)
	}
	// Only the bundled Vulkan build is known to run q8_0 keys with q4_0 values (decision 51).
	mixedKV := func() bool { return enginePath().Kind == "bundled" }
	resolve := func() llamacpp.Resolved {
		return config.Get[llamacpp.LlamaCppSettings](cfg, llamacpp.ID).Resolve(home)
	}
	engineSeam := seam.NewRegistry[engine.Engine]()
	llama = llamaserver.New(enginePath, logOut)
	engineSeam.Register(llama)
	// Each model's size and placement are chosen for the hardware report.
	providerSeam := seam.NewRegistry[provider.Provider]()
	// Estimates, with what real loads measured taking their place; without a database every choice is an estimate.
	pinned := downloads.PinnedTag(*llamaManifest)
	fits := newFitRows(chatStore, func() string { return engineName(enginePath(), pinned) })
	needs := measuredNeedsFor(fits, llama.Needs, logger)
	// The serving embedding model, kept current by every model list and every change of the provider's settings.
	emb := &servingEmbedding{}
	emb.Refresh(resolve())
	// What every plan reads.
	planned := func() llamacpp.Resolved {
		var total uint64
		if g := hardware.Get().GPU; g != nil {
			total = g.TotalBytes
		}
		return emb.KeepRoom(resolve(), total)
	}
	// What a loaded model's key reads: an embedding model that arrives later makes room for itself, as the chat model
	// loads again at its next request. Without the GPU's size, as a failed hardware check must not reload a model.
	keyed := func() llamacpp.Resolved { return emb.KeepRoom(resolve(), math.MaxUint64) }
	// Set below once the database is known to be writable; read at call time, so the provider can be made first.
	var files *attachments.Service
	// Declared first: its own List asks it what is loaded.
	var lc *llamacpp.Provider
	lc = llamacpp.New(llamacpp.Config{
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
		ThinkingBudget: func(id string) *int { return resolve().ThinkingBudget(id) },
		Plan: planFunc(planned, hardware.Get, needs, logger, mixedKV,
			func() uint64 { return hardware.EngineFree(enginePath().Path) }),
		Record:         recordFunc(chatStore, fits, logger),
		Start:          startFunc(llama, logger),
		EmbeddingModel: emb.Get,
		Key:            modelKeyFunc(keyed, wantedBuild),
		IdleTimeout:    func(string) time.Duration { return resolve().IdleTimeout() },
		List: func() ([]provider.Model, error) {
			c := resolve() // one snapshot, so a config change mid-call can't mix old and new values
			found, err := models.Discover(c.ModelsDir)
			if err != nil {
				return nil, err
			}
			emb.Update(c, found)
			return toProviderModels(planned(), found, hardware.Get(), needs, mixedKV(), lc.LoadedSpec), nil
		},
		CacheDir: *cacheDir,
		CacheLimit: func() int64 {
			c := resolve()
			if !c.KVDisk {
				return 0
			}
			return int64(c.KVDiskGiB) << 30
		},
		DiskFree:   hw.DiskFree,
		EngineName: func() string { return engineName(enginePath(), pinned) },
		Logger:     logger,
	})
	// A smaller limit, or the option switched off, removes files at once.
	cfg.Subscribe(func(section string, _ int) {
		if section == llamacpp.ID {
			lc.TrimCache()
		}
	})
	providerSeam.Register(lc)
	// A new models folder changes the list, and a new build changes what the next load starts, although no model
	// changed state.
	notifyOnModelSections(cfg, lc.Notify)
	refreshEmbeddingOnChange(cfg, resolve, emb)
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
	tokens := hf.NewTokens(*dataDir, logger)
	hfClient, err := hf.New(hf.Config{BaseURL: *hfBase, Version: version, Hardware: hardware.Get,
		ModelsDir: func() string { return resolve().ModelsDir }, Logger: logger, Token: tokens.Get})
	if err != nil {
		return fmt.Errorf("--hf-base: %w", err)
	}
	cat := catalog.New(entries, hardware.Get, func() string { return resolve().ModelsDir })
	owner := func(p string) (models.Owner, bool) {
		n, t, ok := cat.Owner(p)
		return models.Owner{Name: n, Tags: t}, ok
	}
	listModels := func() ([]models.Model, error) {
		c := resolve()
		found, err := models.Discover(c.ModelsDir)
		if err == nil {
			emb.Update(c, found)
		}
		described := rename(c, models.Describe(found, owner))
		for i := range described {
			described[i].Vision = visionOf(c, described[i])
			described[i].Sampling = samplingFor(c, described[i])
		}
		return described, err
	}
	// A finished download changes what is on disk: tell every listener to re-read the models.
	sources := []downloads.Source{downloads.CatalogSource(cat.Entries)}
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
		HFToken:       tokens.Get,
	})
	defer dl.Close()
	if cuda != nil {
		// In a goroutine: NVIDIA may probe the hardware.
		go prepareEngines(config.Get[llamaserver.LlamaServerSettings](cfg, llamaserver.ID), env, dl.StartEngine, logger)
	}
	// A newer signed list of suggested models: the one a past refresh kept, then on demand or once a day.
	refresher := catalog.NewRefresher(catalog.RefresherConfig{
		Catalog: cat, Dir: *dataDir, Version: version, Logger: logger,
		Busy: func() []string {
			var ids []string
			for _, it := range dl.Items() {
				ids = append(ids, it.ID)
			}
			return ids
		},
		OnUpdate: func(v int) { eventLog.Publish("system", event.CatalogUpdated{Version: v}) },
	})
	refresher.LoadStored()
	refreshTicker := time.NewTicker(time.Hour)
	defer refreshTicker.Stop()
	go refresher.Auto(ctx, func() bool { return config.Get[catalog.CatalogSettings](cfg, catalog.SettingsID).AutoRefresh },
		refreshTicker.C)
	remover := removal.New(removal.Config{
		Resident: lc, Catalog: cat, Downloads: dl, ModelsDir: func() string { return resolve().ModelsDir },
		List: listModels, Trash: trash.Move, Logger: logger,
	})
	var cudaBytes int64
	if cuda != nil {
		for _, f := range cuda.Files {
			cudaBytes += f.SizeBytes
		}
	}
	engines := func() downloads.EnginesBody {
		b := enginePath() // one resolve per call, so the fields agree with each other
		return downloads.Engines(downloads.EnginesState{
			LlamaDir: *llamaDir, EnginesDir: *enginesDir, PinnedTag: pinned, CudaBytes: cudaBytes,
			Kind: b.Kind, Tag: b.Tag, Older: b.Older, Downloads: dl.Items(),
			Fallback: fallbackReason(wantedBuild(), b),
		})
	}
	// The list and the models event show what a loaded model runs with, and for the others the choice each loads with,
	// for the config and hardware of the moment.
	choose := func(m models.Model) *fit.Choice {
		return currentChoice(planned(), m, hardware.Get(), needs, mixedKV(), lc.LoadedSpec)
	}
	fitAt := fitFunc(planned, hardware.Get, needs, mixedKV)
	feed.Start(ctx, eventLog, lc, listModels, choose, dl)
	defer lc.Close() // after the server is down, so no request is mid-stream
	// Runs need a writable database; without one the run and chat routes answer 503 and /v1 takes no lease.
	var engine *runengine.Engine
	var projectService *projects.Service
	var backups *backup.Service
	var imports *importer.Service
	// Untyped nils without a database, never a nil pointer inside the interface.
	var scheduler sched.Scheduler
	var fileIndex api.FileIndex
	if chatStore != nil && chatStore.ReadOnly() == nil {
		index := rag.NewIndex(rag.IndexConfig{Embed: lc, Model: emb.Get, Store: chatStore, Logger: logger,
			Publish: func(e event.AttachmentIndexing) { eventLog.Publish("system", e) }})
		// Deferred before engine.Close, so it runs after it, and before the provider and the store close.
		defer index.Close()
		fileIndex = index
		files = attachments.New(attachments.Config{Dir: filepath.Join(*dataDir, "attachments"), Store: chatStore,
			Logger: logger, Index: index})
		go cleanAttachments(ctx, files, time.Hour, logger)
		fifo := sched.NewFIFO(func(st sched.State) { eventLog.Publish("system", schedState(st)) })
		engine = runengine.New(runengine.Config{Log: eventLog, Views: chatStore, Writer: chatStore, Chat: lc, Sched: fifo,
			Model:    runModelFunc(lc.Model, func() ([]models.Model, error) { return models.Discover(resolve().ModelsDir) }),
			Profiles: profile.Builtin(), Counter: lc, Logger: logger, Files: files, Search: searcher,
			Index:        index,
			Links:        index,
			Instructions: func() string { return config.Get[chats.Settings](cfg, chats.ID).Instructions },
			Persona:      savedPrompts.PersonaText})
		chatService = chats.New(chats.Config{Store: chatStore, Engine: engine, Config: cfg, Models: lc.Models, Files: files,
			ForgetCache: lc.ForgetChat, Logger: logger})
		backups = backup.New(backup.Config{DataDir: *dataDir, Version: version, Store: chatStore, DiskFree: hw.DiskFree,
			Check: cfg.Check, Logger: logger})
		imports = importer.New(importer.Config{Store: chatStore, Files: files, Logger: logger})
		projectService = projects.New(projects.Config{Store: chatStore, Chats: chatService, Files: files, Logger: logger})
		scheduler = fifo
		// Before Recover, which would mark an open run of one interrupted.
		if err := deleteTemporaryChats(ctx, chatStore, files, lc.ForgetChat); err != nil {
			logger.Error("delete the temporary chats of the last run", "err", err)
		}
		// Before serving, so no client sees a run that is open but has no worker. Not fatal: those runs stay open
		// and the next start tries again.
		if err := engine.Recover(ctx); err != nil {
			logger.Error("mark interrupted runs", "err", err)
		}
		// Deferred after lc.Close, so it runs first: once the server is down, before the provider and the store
		// close. It writes nothing, so the next start marks the open runs interrupted.
		defer engine.Close()
		// Deferred after it, so it runs before it: only an engine that is open can stop an answer.
		defer func() {
			delCtx, cancel := context.WithTimeout(context.Background(), temporaryGrace)
			defer cancel()
			if err := chatService.DeleteTemporary(delCtx, ""); err != nil {
				logger.Warn("delete the temporary chats", "err", err)
			}
		}()
	}
	jobs := datajob.New(eventLog, logger)
	jobs.Describe(func(b *datajob.DataBody) {
		b.LastRestore = string(restore)
		if backups != nil {
			b.Staged, b.Previous = backups.State()
		}
	})
	// Deferred after the engine, the index and the store, so it runs before them: a job reads what they close.
	defer jobs.Close()
	// The side panel browser's way out; it listens only while main asks for it.
	if len(sites) > 0 {
		logger.Warn("using local sites for the browser")
	}
	relay := web.NewRelay(web.RelayConfig{Hosts: sites})
	defer relay.Stop() // after the main server's Shutdown, so no request can start it again
	deps := api.Deps{
		Token: token, Origins: origins, Port: actualPort, Version: version, Shutdown: stop, ListModels: listModels, Choose: choose, Fit: fitAt, Resident: lc, Upstream: lc,
		Config: cfg, Hardware: hardware, Catalog: cat, Removal: remover, Downloads: dl, Engines: engines, HF: hfClient, HFToken: tokens,
		Log: eventLog, Chats: chatService, Runs: engine, Projects: projectService, Prompts: savedPrompts, Attachments: files, FileIndex: fileIndex, OCR: ocr.New(*tesseractDir, logger), Search: searcher, Sched: scheduler,
		Logger: logger, CatalogRefresh: refresher, Relay: relay, Data: jobs, Backup: backups, Import: imports,
	}
	// The opt-in local OpenAI API: its own listener and key, following the api section (decision 12).
	keys := api.NewAPIKeys(*dataDir, logger)
	local := api.NewLocalServer(api.LocalServerConfig{
		Settings:    func() api.LocalAPISettings { return config.Get[api.LocalAPISettings](cfg, api.LocalAPIID) },
		Keys:        keys,
		Handler:     func(port int) http.Handler { return api.NewLocalHandler(deps, keys, port) },
		BaseContext: ctx,
		Logger:      logger,
	})
	deps.LocalAPI = local
	// Deferred last, so it runs first on return: right after the main server's Shutdown, before the provider closes.
	defer local.Close()
	cfg.Subscribe(func(section string, _ int) {
		if section == api.LocalAPIID {
			local.Apply()
		}
	})
	// BaseContext ties every request to ctx: once we are told to exit, long-lived requests (the event stream the UI
	// keeps open) end at once instead of making Shutdown wait out its whole grace period.
	srv := &http.Server{
		Handler:     api.NewHandler(deps),
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	closeSpareConns(srv)
	local.Apply()
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()
	if backups != nil {
		go cleanReplaced(ctx, backups, jobs.Changed, time.Hour, logger)
	}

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

// deleteTemporaryChats deletes the temporary chats that a core which didn't stop cleanly left, with their files and
// prompt caches. No engine runs yet, so nothing has to be stopped first. One that fails doesn't stop the others.
func deleteTemporaryChats(ctx context.Context, st *store.Store, files *attachments.Service, forget func(string)) error {
	ids, err := st.TemporaryChats(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, id := range ids {
		if err := st.DeleteChat(ctx, id); err != nil {
			errs = append(errs, fmt.Errorf("chat %s: %w", id, err))
			continue
		}
		forget(id)
		if err := files.DeleteChat(ctx, id); err != nil {
			errs = append(errs, fmt.Errorf("chat %s files: %w", id, err))
		}
	}
	if len(ids) > 0 {
		st.CutWAL(ctx) // the names of their files left the database after their chats
	}
	return errors.Join(errs...)
}

// closeSpareConns makes srv's Shutdown close at once the connections that never sent a request. Shutdown would
// otherwise wait 5 s on each before counting it idle, and clients open such spares (Go's transport, Chromium's
// preconnect), so core's exit ran into shutdownGrace.
func closeSpareConns(srv *http.Server) {
	var mu sync.Mutex
	fresh := map[net.Conn]struct{}{}
	srv.ConnState = func(c net.Conn, s http.ConnState) {
		mu.Lock()
		defer mu.Unlock()
		if s == http.StateNew {
			fresh[c] = struct{}{}
		} else {
			delete(fresh, c)
		}
	}
	// Shutdown runs this after it closes the listeners, so no new connection joins the map afterwards.
	srv.RegisterOnShutdown(func() {
		mu.Lock()
		defer mu.Unlock()
		for c := range fresh {
			_ = c.Close()
		}
	})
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
	config.Register[search.SearchSettings, struct{}](cfg, search.ID, search.DefaultSettings(), nil)
	config.Register[api.LocalAPISettings, struct{}](cfg, api.LocalAPIID, api.DefaultLocalAPISettings(), nil)
	config.Register[catalog.CatalogSettings, struct{}](cfg, catalog.SettingsID, catalog.DefaultSettings(), nil)
}

// localSearchBase accepts only a loopback http origin with a port, like --hf-base: e2e's fake Brave.
func localSearchBase(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost") &&
		u.Port() != "" && (u.Path == "" || u.Path == "/") && u.User == nil && u.RawQuery == "" && !u.ForceQuery &&
		u.Fragment == ""
}

// parseBrowserSites reads --browser-sites, name=127.0.0.1:port,…; empty = none. The names come back as the relay
// compares them: lower case, without a trailing dot.
func parseBrowserSites(v string) (map[string]string, error) {
	if v == "" {
		return nil, nil
	}
	sites := map[string]string{}
	for _, entry := range strings.Split(v, ",") {
		name, server, _ := strings.Cut(entry, "=")
		name = strings.ToLower(strings.TrimSuffix(name, "."))
		port, local := strings.CutPrefix(server, "127.0.0.1:")
		n, err := strconv.ParseUint(port, 10, 16)
		if name == "" || !local || err != nil || n == 0 {
			return nil, fmt.Errorf("--browser-sites %q is not name=127.0.0.1:<port>", entry)
		}
		sites[name] = server
	}
	return sites, nil
}

// schedState is the scheduler's state as the retained sched.state event carries it.
func schedState(st sched.State) event.SchedState {
	out := event.SchedState{Holder: st.Holder, Waiting: make([]event.SchedWaiting, 0, len(st.Waiting))}
	for _, w := range st.Waiting {
		out.Waiting = append(out.Waiting, event.SchedWaiting{RunID: w.RunID, Why: w.Why})
	}
	return out
}

// newShellToken makes the shell token core publishes in core.json: 32 random bytes as lowercase hex.
func newShellToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("make token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// rename gives every model in list the name the user chose for it, where they chose one.
func rename(c llamacpp.Resolved, list []models.Model) []models.Model {
	for i, m := range list {
		if name := c.Name(m.ID); name != "" {
			list[i].Name = name
		}
	}
	return list
}
