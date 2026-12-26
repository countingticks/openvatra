// Package provider is the seam between core and whatever runs language models: the interfaces a provider
// implements, the shapes that cross it and its errors.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/countingticks/openvatra/core/internal/engine"
	"github.com/countingticks/openvatra/core/internal/seam"
)

// Provider is what every provider is: it describes itself and lists its models.
type Provider interface {
	seam.Described
	Models(ctx context.Context) ([]Model, error)
}

const (
	ModelChat      = "chat"
	ModelEmbedding = "embedding"
)

// Model is one model a provider can run.
type Model struct {
	ID        string
	Kind      string // ModelChat or ModelEmbedding
	Context   int    // tokens the model loads with; 0 for embedding models
	Vision    bool
	ToolCalls bool // false for llama.cpp until Step 6
	// Thinking is what the chat template says about reasoning; the zero value (Mode "") reads as none.
	Thinking Thinking
	// Sampling is the model's default sampling; the zero value means none known.
	Sampling ModelSampling
}

// ModelSampling is what a chat model answers with by default: Thinking while it thinks, NoThinking when it has no
// thinking or it is switched off. Seed and DRY stay unset.
type ModelSampling struct{ Thinking, NoThinking Sampling }

// Thinking modes, the same strings as models.Thinking.
const (
	ThinkingNone   = "none"
	ThinkingAlways = "always"
	ThinkingToggle = "toggle"
)

// Thinking says whether a model thinks before it answers and which reasoning efforts it takes.
type Thinking struct {
	Mode    string
	Efforts []string // lowest first, from models.EffortLevels; empty when the model takes none
}

// effortLevels is models.EffortLevels; provider must not import models.
var effortLevels = []string{"low", "medium", "high", "xhigh", "max"}

// EffortFor is the effort to send for a chat that asks for want: want when the model takes it, else the nearest level
// it takes, a tie going to the higher one; "" when the model takes none. A template that checks the value raises on
// any other, so nothing outside Efforts is ever sent.
func (t Thinking) EffortFor(want string) string {
	switch {
	case len(t.Efforts) == 0:
		return ""
	case slices.Contains(t.Efforts, want):
		return want
	}
	at := slices.Index(effortLevels, want)
	for step := 1; step < len(effortLevels); step++ {
		for _, i := range []int{at + step, at - step} {
			if i >= 0 && i < len(effortLevels) && slices.Contains(t.Efforts, effortLevels[i]) {
				return effortLevels[i]
			}
		}
	}
	return t.Efforts[0]
}

// Chat is a provider that completes chats.
type Chat interface {
	Complete(ctx context.Context, req Request, emit func(Delta)) (Result, error)
}

// Embedder is a provider that embeds text.
type Embedder interface {
	Embed(ctx context.Context, model string, texts []string) ([][]float32, error)
}

// Counter is a provider that counts tokens.
type Counter interface {
	Count(ctx context.Context, model string, text string) (int, error)
}

// Resident is a provider that keeps models loaded and can show and change which.
type Resident interface {
	States() []ModelState
	Load(ctx context.Context, id string) error
	Unload(id string) bool
	Subscribe() (<-chan struct{}, func())
	Notify()
}

// Kind picks the slot an Upstream request uses.
type Kind int

const (
	KindChat Kind = iota
	KindEmbedding
)

// Upstream is a provider with an OpenAI-compatible server the /v1 proxy forwards to unchanged.
type Upstream interface {
	Acquire(ctx context.Context, kind Kind, model string) (baseURL string, release func(), err error)
}

type Request struct {
	Model      string
	Messages   []Message
	Tools      []ToolSchema // empty: no tools offered
	Sampling   Sampling
	MaxOut     int             // 0 = the provider's default
	CacheKey   string          // the chat whose prompt this is, so the provider may reuse its cached prefix; "" = a one-off call (queries, titles) that must not be cached
	NoThinking bool            // true: ask the model not to think first (compaction, titles)
	Effort     string          // "low" | "medium" | "high"; "" = not sent
	Schema     json.RawMessage // JSON Schema the answer's text must match; empty = free text
	// Private: CacheKey's prompt is reused in memory and never written to disk.
	Private bool
	// Summary: this is a summary of CacheKey's chat. The chat's next prompt starts differently, so its kept prompt is
	// dropped.
	Summary bool
	// ChatFollows: a one-off call the chat's own answer follows at once (the search queries).
	ChatFollows bool
}

type Message struct {
	Role  string // "system", "user", "assistant", "tool"
	Parts []Part
}

// TextMessage is a message of one text part.
func TextMessage(role, text string) Message {
	return Message{Role: role, Parts: []Part{{Kind: PartText, Text: text}}}
}

type PartKind int

const (
	PartText PartKind = iota
	PartReasoning
	PartImage
	PartToolCall
	PartToolResult
)

type Part struct {
	Kind PartKind
	Text string
	Call *ToolCall // PartToolCall; PartToolResult carries the call's ID here
	Ref  string    // PartImage: the attachment id; Text is then its name
}

type ToolCall struct {
	ID        string
	Name      string
	Arguments json.RawMessage
}

type ToolSchema struct {
	Name        string
	Description string
	Parameters  json.RawMessage // JSON Schema
}

// Sampling: nil means the provider's default.
type Sampling struct {
	Temperature, TopP, MinP, RepeatPenalty *float64
	TopK                                   *int
	Seed                                   *int64
	// DRY penalises repeating a sequence already in the answer; the run asks with it after the answer looped.
	DRY bool
}

// Progress is llama-server's own count of a prompt being read. Processed counts the cached tokens too.
type Progress struct{ Processed, Total, Cached int }

type Delta struct {
	Kind     PartKind // PartText, PartReasoning or PartToolCall
	Text     string
	Call     *ToolCall
	Progress *Progress // set: a prompt-progress report; Kind and Text are unused
}

type Usage struct {
	PromptTokens, AnswerTokens int
	Exact                      bool    // false: the provider sent no counts, both are 0 and the caller estimates
	TokensPerSecond            float64 // 0 = not reported
	FirstTokenMs               int64
	CachedPromptTokens         int // prompt tokens the server reused from its cache; 0 = none or not reported
}

type Stop int

const (
	StopEnd Stop = iota
	StopToolCalls
	StopLength
	StopCancelled
)

type Result struct {
	Parts []Part
	Usage Usage
	Stop  Stop
}

// AppendDelta adds d to parts the way a provider builds Result.Parts from its deltas.
func AppendDelta(parts []Part, d Delta) []Part {
	if d.Text == "" && d.Call == nil {
		return parts
	}
	if d.Kind == PartToolCall {
		return append(parts, Part{Kind: PartToolCall, Call: d.Call})
	}
	if n := len(parts); n > 0 && parts[n-1].Kind == d.Kind {
		parts[n-1].Text += d.Text
		return parts
	}
	return append(parts, Part{Kind: d.Kind, Text: d.Text})
}

var (
	// ErrUnknownModel means no model with that id exists on disk.
	ErrUnknownModel = errors.New("unknown model")
	// ErrNoEmbeddingModel means no embedding model has been chosen yet.
	ErrNoEmbeddingModel = errors.New("no embedding model chosen")
	ErrContextExceeded  = errors.New("context exceeded")
	// ErrEmbedRefused means the embedding server refused the texts, for example because one is too long for it.
	ErrEmbedRefused = errors.New("embedding refused")
	// ErrImageGone is what an image reader returns for an image whose file no longer exists.
	ErrImageGone = errors.New("image no longer available")
)

// LoadError says loading a model failed.
type LoadError struct {
	Model string
	Err   error
}

func (e *LoadError) Error() string { return "load " + e.Model + ": " + e.Err.Error() }
func (e *LoadError) Unwrap() error { return e.Err }

// RefusedError says core won't start a model it found on disk: the file is unreadable or the wrong kind.
type RefusedError struct {
	Model  string
	Reason string // shown to the user as is
}

func (e *RefusedError) Error() string { return e.Reason }

// Model states a Resident reports. "stopped" is left to the caller: a provider only knows the models it has touched.
const (
	StateLoading = "loading"
	StateReady   = "ready"
	StateError   = "error"
)

// ModelState is what a Resident knows about one model.
type ModelState struct {
	ID    string `json:"id"`
	State string `json:"state" enum:"stopped,loading,ready,error"`
	Busy  bool   `json:"busy"`
	Error string `json:"error,omitempty"`
	// Memory is what the running server measured; nil when nothing was measured. Never in JSON: the seam's state
	// stays the same on the wire.
	Memory *engine.Resources `json:"-"`
}
