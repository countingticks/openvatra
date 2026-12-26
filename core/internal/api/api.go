// Package api holds the HTTP handlers of core.
package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"reflect"
	"sync"

	"github.com/countingticks/openvatra/core/internal/attachments"
	"github.com/countingticks/openvatra/core/internal/backup"
	"github.com/countingticks/openvatra/core/internal/chats"
	"github.com/countingticks/openvatra/core/internal/datajob"
	"github.com/countingticks/openvatra/core/internal/downloads"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/fit"
	"github.com/countingticks/openvatra/core/internal/importer"
	"github.com/countingticks/openvatra/core/internal/models"
	"github.com/countingticks/openvatra/core/internal/projects"
	"github.com/countingticks/openvatra/core/internal/prompts"
	"github.com/countingticks/openvatra/core/internal/provider"
	"github.com/countingticks/openvatra/core/internal/run"
	"github.com/countingticks/openvatra/core/internal/sched"
)

// Deps is everything the routes reach.
type Deps struct {
	Token    string   // the shell token, published in core.json
	Origins  []string // --origin values; a request with any other Origin is refused
	Port     int
	Version  string
	Shutdown func() // called once the reply is sent, when a client asks core to stop
	// ListModels reports the models on disk now (a function: the folder changes at runtime).
	ListModels func() ([]models.Model, error)
	// Choose is the context size and placement a listed model loads with; nil = none (every context null).
	Choose func(models.Model) *fit.Choice
	// Fit says what a context size (0 = auto) and placement would mean for model id, without loading it.
	Fit       func(id string, context int, placement, kvCache string) (fit.Choice, error)
	Resident  provider.Resident
	Upstream  provider.Upstream
	Config    Config // nil only in tests: the config routes answer 503
	Hardware  Hardware
	Catalog   Catalog
	Removal   Removal // nil only in tests that do not call the route
	Downloads Downloads
	Engines   func() downloads.EnginesBody // the llama.cpp builds on disk; nil = an unknown bundled build only
	HF        HF                           // nil only in tests that do not call the hf routes
	HFToken   HFToken                      // nil only in tests that do not call the hf token routes
	LocalAPI  LocalAPI                     // nil only in tests that do not call the local api routes
	Relay     Relay                        // nil only in tests that do not call the browser routes
	Log       event.Log
	// Chats and Runs are nil without a writable database: the run and chat routes then answer 503.
	Chats *chats.Service
	Runs  *run.Engine
	// Projects is nil without a writable database: the project routes answer 503.
	Projects *projects.Service
	Prompts  *prompts.Service // nil only in tests that do not call the prompt routes
	// Attachments is nil without a writable database: the attachment routes answer 503.
	Attachments *attachments.Service
	FileIndex   FileIndex         // nil = no project file has anything left to index
	OCR         PageReader        // nil only in tests that do not call the route
	Search      Search            // nil only in tests that do not call the search routes
	Data        *datajob.Runner   // nil only in tests that do not call the data routes
	Backup      *backup.Service   // nil without a writable database: a backup answers 503
	Import      *importer.Service // nil without a writable database: an import answers 503
	Sched       sched.Scheduler   // the /v1 chat route takes a lease from it; nil = no lease
	Logger      *slog.Logger      // nil = discard

	// CatalogRefresh checks for a newer list of suggested models; nil only in tests that do not call the route.
	CatalogRefresh CatalogRefresh
}

// APILevel is the contract's major version; it changes only when a change breaks existing clients.
const APILevel = 1

type StatusBody struct {
	Status string `json:"status"`
}

type VersionBody struct {
	Version string `json:"version"`
	API     int    `json:"api"`
}

type TokenRequest struct {
	Scope string `json:"scope" doc:"only \"ui\" can be issued"`
}

type TokenBody struct {
	Token string `json:"token" doc:"a ui-scoped token for this core run; send it as Authorization: Bearer"`
}

// Routes builds the table. Dependencies are captured, never called here, so nil ones are fine for the document.
func Routes(d Deps) []Route {
	return routes(d, newTokens(d.Token))
}

// routes is Routes with the token store the gate checks against, so a token issued here works at once.
func routes(d Deps, t *tokens) []Route {
	routes := []Route{
		JSON(http.MethodGet, "/health", None, "health", "Report that core is up",
			func(context.Context, struct{}) (StatusBody, error) { return StatusBody{"ok"}, nil }),
		JSON(http.MethodGet, "/api/version", UI, "getVersion", "Core's version and the contract's version",
			func(context.Context, struct{}) (VersionBody, error) { return VersionBody{d.Version, APILevel}, nil }),
		Raw(http.MethodGet, "/api/events", UI, "streamEvents", "Stream the event log as Server-Sent Events",
			eventsHandler(d.Log, partialsOf(d.Runs), keepaliveInterval)).
			WithDoc(reflect.TypeFor[EventsQuery](), nil, "").
			WithStream(StreamDoc{Schema: eventStreamSchema}).
			WithErrors("invalid_after", "invalid_filter", "no_streaming", "event_log_failed"),
	}
	routes = append(routes, Raw(http.MethodGet, "/api/openapi.json", UI, "getOpenapi",
		"Core's OpenAPI document", openapiHandler(d)))
	routes = append(routes, modelRoutes(d)...)
	routes = append(routes, hardwareRoutes(d.Hardware)...)
	routes = append(routes, catalogRoutes(d.Catalog, d.Removal, d.CatalogRefresh)...)
	routes = append(routes, downloadRoutes(d.Downloads, d.HF)...)
	routes = append(routes, engineRoutes(d.Engines)...)
	routes = append(routes, configRoutes(d.Config)...)
	routes = append(routes, runRoutes(d.Chats, d.Runs)...)
	routes = append(routes, projectRoutes(d.Projects)...)
	routes = append(routes, projectFileRoutes(d.Projects, d.Attachments, d.FileIndex)...)
	routes = append(routes, promptRoutes(d.Prompts)...)
	routes = append(routes, attachmentRoutes(d.Attachments)...)
	routes = append(routes, ocrRoutes(d.OCR)...)
	routes = append(routes, sourceRoutes(d.Attachments)...)
	routes = append(routes, hfRoutes(d.HF, d.HFToken)...)
	routes = append(routes, searchRoutes(d.Search)...)
	routes = append(routes, localAPIRoutes(d.LocalAPI)...)
	routes = append(routes, browserRoutes(d.Relay)...)
	routes = append(routes, dataRoutes(d.Data, d.Backup, d.Import)...)
	routes = append(routes,
		Raw(http.MethodGet, "/v1/models", UI, "openaiModels", "List the models on disk, OpenAI style",
			modelList(d.ListModels)).
			WithErrors("models_unreadable"),
		Raw(http.MethodPost, "/v1/chat/completions", UI, "openaiChatCompletions", "Chat with a model, OpenAI style",
			proxy(d.Upstream, provider.KindChat, d.Sched)).
			WithErrors("body_unreadable", "bad_request", "model_not_found", "model_load_failed", "bad_backend",
				"backend_failed"),
		Raw(http.MethodPost, "/v1/embeddings", UI, "openaiEmbeddings", "Embed text with the embedding model, OpenAI style",
			proxy(d.Upstream, provider.KindEmbedding, d.Sched)).
			WithErrors("body_unreadable", "no_embedding_model", "model_load_failed", "bad_backend", "backend_failed"),
		JSON(http.MethodPost, "/api/tokens", Shell, "issueToken", "Issue a token for the app's window",
			func(_ context.Context, in TokenRequest) (TokenBody, error) {
				if in.Scope != "ui" {
					return TokenBody{}, &Error{Status: http.StatusBadRequest, Code: "invalid_scope",
						Message: `only a "ui" token can be issued`}
				}
				tok, err := t.issue(UI)
				return TokenBody{tok}, err
			}).
			WithStatus(http.StatusCreated).WithErrors("invalid_request", "invalid_scope"),
		Raw(http.MethodPost, "/shutdown", Shell, "shutdown", "Stop core", shutdownHandler(d.Shutdown)).
			WithStatus(http.StatusAccepted),
	)
	return refuseWhileSealed(routes, d.Data)
}

// partialsOf is the engine's Partials, or nil without an engine.
func partialsOf(runs *run.Engine) func(event.Filter) []event.Event {
	if runs == nil {
		return nil
	}
	return runs.Partials
}

// NewHandler serves every route behind the gate.
func NewHandler(d Deps) http.Handler {
	t := newTokens(d.Token)
	return gate(t, d.Port, d.Origins, newMux(routes(d, t), d.Logger))
}

// openapiHandler serves Document(d), built on the first request.
func openapiHandler(d Deps) http.HandlerFunc {
	var once sync.Once
	var doc []byte
	return func(w http.ResponseWriter, _ *http.Request) {
		once.Do(func() { doc = Document(d) })
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(doc)
	}
}

func shutdownHandler(shutdown func()) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "shutting_down"})
		// Only signal; the caller stops the server after this handler returns, so the 202 above still reaches the
		// client.
		shutdown()
	}
}

// modelList answers in the shape OpenAI clients (Open WebUI, OpenCode) expect.
func modelList(list func() ([]models.Model, error)) http.HandlerFunc {
	type entry struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		OwnedBy string `json:"owned_by"`
	}
	return func(w http.ResponseWriter, r *http.Request) {
		found, err := list()
		if err != nil {
			writeError(w, r, errModelsUnreadable)
			return
		}
		data := make([]entry, 0, len(found)) // [] rather than null when empty
		for _, m := range found {
			data = append(data, entry{ID: m.ID, Object: "model", OwnedBy: "openvatra"})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
	}
}
