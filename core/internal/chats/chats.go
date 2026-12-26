// Package chats is what clients do with chats: send to one (through the run engine), read, rename, re-model and
// delete them. It owns the "chat" config section, whose lastModel is the model a new chat starts on.
package chats

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/countingticks/openvatra/core/internal/budget"
	"github.com/countingticks/openvatra/core/internal/config"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/prompts"
	"github.com/countingticks/openvatra/core/internal/provider"
	"github.com/countingticks/openvatra/core/internal/run"
	"github.com/countingticks/openvatra/core/internal/store"
)

// ID is the config section this package owns.
const ID = "chat"

// Settings is the "chat" config section.
type Settings struct {
	LastModel    *string      `json:"lastModel"` // the model the last chat made with an explicit model used; nil = none yet
	Instructions string       `json:"instructions" doc:"added to every chat's system prompt, at most 4,000 characters"`
	LastOptions  *LastOptions `json:"lastOptions" doc:"what a new chat's options start from, except the effort and the style, which are the model's; null = the defaults"`
	// Effort and style belong to the model: what suits one can be slow or read badly on another.
	Efforts map[string]string `json:"efforts,omitempty" doc:"the effort last chosen for each model, by model id; a model not listed starts at medium"`
	Styles  map[string]Style  `json:"styles,omitempty" doc:"the style last chosen for each model, by model id; a model not listed starts at default"`
}

// Style is how a model's answers are sampled.
type Style struct {
	Preset   string              `json:"preset" enum:"default,precise,creative,custom"`
	Sampling *event.ChatSampling `json:"sampling,omitempty" doc:"used while preset is custom; an absent field is the model's own"`
}

// forModel is o with the effort and style last chosen for model, else the defaults: what a chat made on model or
// moved to it uses.
func (s Settings) forModel(o event.ChatOptions, model string) event.ChatOptions {
	d := event.DefaultChatOptions()
	o.Effort, o.Preset, o.Sampling = d.Effort, d.Preset, d.Sampling
	if effort, ok := s.Efforts[model]; ok {
		o.Effort = effort
	}
	if style, ok := s.Styles[model]; ok {
		o.Preset, o.Sampling = style.Preset, style.Sampling
	}
	return o
}

// LastOptions is the part of a chat's options a new chat starts from; instructions stay with their chat.
type LastOptions struct {
	Thinking bool                `json:"thinking"`
	Effort   string              `json:"effort" enum:"low,medium,high,xhigh,max"`
	Preset   string              `json:"preset" enum:"default,precise,creative,custom"`
	Search   bool                `json:"search,omitempty" doc:"search the web before each answer"`
	Sampling *event.ChatSampling `json:"sampling,omitempty" doc:"used while preset is custom; an absent field is the model's own"`
}

func (s Settings) Validate() error {
	if s.LastModel != nil && *s.LastModel == "" {
		return errors.New("lastModel must not be empty; use null for none")
	}
	if utf8.RuneCountInString(s.Instructions) > maxInstructionRunes {
		return errors.New("instructions must be at most 4,000 characters")
	}
	if l := s.LastOptions; l != nil {
		if msg := effortPresetProblem(l.Effort, l.Preset); msg != "" {
			return errors.New("lastOptions: " + msg)
		}
		if _, err := checkSampling(l.Sampling); err != nil {
			return errors.New("lastOptions: " + err.Error())
		}
	}
	for _, effort := range s.Efforts {
		if msg := effortPresetProblem(effort, "default"); msg != "" {
			return errors.New("efforts: " + msg)
		}
	}
	for _, style := range s.Styles {
		if msg := effortPresetProblem("medium", style.Preset); msg != "" {
			return errors.New("styles: " + msg)
		}
		if _, err := checkSampling(style.Sampling); err != nil {
			return errors.New("styles: " + err.Error())
		}
	}
	return nil
}

// effortPresetProblem is the sentence for an unknown effort or preset, or "".
func effortPresetProblem(effort, preset string) string {
	if !slices.Contains([]string{"low", "medium", "high", "xhigh", "max"}, effort) {
		return "effort must be low, medium, high, xhigh or max"
	}
	if !slices.Contains([]string{"default", "precise", "creative", "custom"}, preset) {
		return "preset must be default, precise, creative or custom"
	}
	return ""
}

// checkSampling is s as it is stored (nil when no field is set), or the sentence for the first field out of range.
func checkSampling(s *event.ChatSampling) (*event.ChatSampling, error) {
	if s == nil || *s == (event.ChatSampling{}) {
		return nil, nil
	}
	in := func(name string, v *float64, lo, hi float64) error {
		if v != nil && (*v < lo || *v > hi || math.IsNaN(*v)) {
			return fmt.Errorf("%s must be between %v and %v", name, lo, hi)
		}
		return nil
	}
	inInt := func(name string, v *int, lo, hi int) error {
		if v != nil && (*v < lo || *v > hi) {
			return fmt.Errorf("%s must be between %v and %v", name, lo, hi)
		}
		return nil
	}
	for _, err := range []error{
		in("temperature", s.Temperature, 0, 2),
		in("topP", s.TopP, 0, 1),
		in("minP", s.MinP, 0, 1),
		inInt("topK", s.TopK, 0, 200),
		in("repeatPenalty", s.RepeatPenalty, 1, 2),
		inInt("maxTokens", s.MaxTokens, 16, 32768),
	} {
		if err != nil {
			return nil, err
		}
	}
	if s.Seed != nil && (*s.Seed < 0 || *s.Seed > math.MaxUint32) {
		return nil, fmt.Errorf("seed must be between 0 and %d", uint32(math.MaxUint32))
	}
	c := *s
	return &c, nil
}

// checkOptions is o with its texts trimmed and its sampling checked, or an error wrapping ErrBadOptions.
func checkOptions(o event.ChatOptions) (event.ChatOptions, error) {
	o.Instructions, o.Persona = strings.TrimSpace(o.Instructions), strings.TrimSpace(o.Persona)
	// Not whether it exists: options come as a full set, and a chat whose persona is gone must take another effort.
	if o.Persona != "" && !prompts.ValidName(o.Persona) {
		return event.ChatOptions{}, fmt.Errorf("%w: persona isn't a prompt's name", ErrBadOptions)
	}
	if msg := effortPresetProblem(o.Effort, o.Preset); msg != "" {
		return event.ChatOptions{}, fmt.Errorf("%w: %s", ErrBadOptions, msg)
	}
	if utf8.RuneCountInString(o.Instructions) > maxInstructionRunes {
		return event.ChatOptions{}, fmt.Errorf("%w: instructions must be at most 4,000 characters", ErrBadOptions)
	}
	sampling, err := checkSampling(o.Sampling)
	if err != nil {
		return event.ChatOptions{}, fmt.Errorf("%w: %s", ErrBadOptions, err)
	}
	o.Sampling = sampling
	return o, nil
}

// DefaultSettings is the section before any chat names a model.
func DefaultSettings() Settings { return Settings{} }

var ErrNoChatModel = errors.New("no chat model is installed")

// ErrBadOptions is chat options with an unknown effort or preset, a sampling out of range, instructions that are too
// long or a persona that can't be a prompt's name; the error's text names the field.
var ErrBadOptions = errors.New("options")

// Config is what a Service needs.
type Config struct {
	Store  *store.Store
	Engine *run.Engine
	Config *config.Store
	Models func(ctx context.Context) ([]provider.Model, error) // in the model list's order
	Logger *slog.Logger                                        // nil = discard
	Files  ChatFiles                                           // nil = no attachments
	// ForgetCache removes what the provider keeps of a deleted chat's prompt; nil = nothing to remove.
	ForgetCache func(chatID string)
}

// ChatFiles is what a chat's attachments need beyond a send: they go with a deleted chat and are copied by a branch.
type ChatFiles interface {
	DeleteChat(ctx context.Context, chatID string) error
	CopyToChat(ctx context.Context, ids []string, chatID string) (map[string]string, error)
	// OfProjects is which of ids are files of a project, so a branch links to them as they are.
	OfProjects(ctx context.Context, ids []string) (map[string]bool, error)
}

// SendInput is one send from a client; ChatID "" makes a new chat, Model "" keeps the chat's or picks the default.
// Replace retracts the chat's last turn and sends it again, with Text (optional then) as its last input.
type SendInput struct {
	RequestID, ChatID, Model, Text string
	Replace                        bool
	ReplaceFrom                    string             // a run id: retract it and every later run, then send Text (required) as a new run
	Quotes                         []event.Quote      // what the user quoted, sent above Text; nil = none
	Attachments                    []string           // attachment ids, at most 10, each once; Text may be blank with any
	Options                        *event.ChatOptions // a new chat's options; ignored with ChatID; nil = from lastOptions
	Search                         string             // "always" = search the web for this message; "" = as the options say
	ProjectID                      string             // a new chat's project; "" = none; with ChatID it is run.ErrBadInput
	// Temporary makes the new chat temporary and then deletes every other temporary chat; with ChatID or ProjectID it is
	// run.ErrBadTemporary.
	Temporary bool
}

// Service is the chats API over the store, the engine and the config.
type Service struct {
	c   Config
	log *slog.Logger
	// temporary, capacity 1, holds a value while someone starts, keeps or deletes temporary chats: without it two sends
	// at once would each delete the other's chat, and a delete could take one that was just kept.
	temporary chan struct{}
}

// MaxTitleRunes is the longest title a user can give a chat, in characters.
const MaxTitleRunes = 200

const (
	maxInstructionRunes = 4_000

	// othersTime is how long a send waits for the temporary chats before its own to be deleted.
	othersTime = 10 * time.Second
)

func New(c Config) *Service {
	log := c.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{c: c, log: log, temporary: make(chan struct{}, 1)}
}

// lockTemporary waits for the turn to change which chats are temporary; without an error the caller calls unlock.
func (s *Service) lockTemporary(ctx context.Context) (unlock func(), err error) {
	select {
	case s.temporary <- struct{}{}:
		return func() { <-s.temporary }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Send starts a run for the input, or adds it to the chat's active run.
func (s *Service) Send(ctx context.Context, in SendInput) (run.Ref, error) {
	spec := run.Spec{ChatID: in.ChatID, Text: in.Text, Quotes: in.Quotes, Attachments: in.Attachments,
		RequestID: in.RequestID, Replace: in.Replace, ReplaceFrom: in.ReplaceFrom,
		Search: in.Search, ProjectID: in.ProjectID, Temporary: in.Temporary}
	// A new chat's model is picked below; a placeholder lets the engine check the rest of the send first.
	check := spec
	if check.ChatID == "" {
		check.Model = "-"
	}
	if _, err := s.c.Engine.CheckSpec(check); err != nil {
		return run.Ref{}, err
	}
	if in.ChatID != "" {
		// The engine appends the model change with the send, under its lock and only once the send is accepted.
		chat, _, err := s.c.Store.Chat(ctx, in.ChatID)
		if err != nil {
			return run.Ref{}, err
		}
		if in.Model != "" {
			if err := s.checkModel(ctx, in.Model); err != nil {
				return run.Ref{}, err
			}
			spec.Model = in.Model
		} else if chat.ActiveRun == "" {
			spec.Fallback = s.fallbackModel(ctx, chat)
		}
		return s.c.Engine.Start(ctx, spec)
	}

	if err := s.checkProject(ctx, in.ProjectID); err != nil {
		// A request sent before answers its first chat whatever it names, so the engine gets it.
		if _, sent, rerr := s.c.Store.Request(ctx, in.RequestID); rerr != nil || !sent {
			return run.Ref{}, err
		}
	}

	var options *event.ChatOptions
	if in.Options != nil {
		o, err := checkOptions(*in.Options)
		if err != nil {
			return run.Ref{}, err
		}
		options = &o
	} else if l := config.Get[Settings](s.c.Config, ID).LastOptions; l != nil {
		options = &event.ChatOptions{Thinking: l.Thinking, Effort: l.Effort, Preset: l.Preset, Search: l.Search, Sampling: l.Sampling}
	} else {
		// A first chat searches the web; chats made before search existed keep the defaults (search off).
		o := event.DefaultChatOptions()
		o.Search = true
		options = &o
	}
	model, err := s.newChatModel(ctx, in.Model)
	if err != nil {
		return run.Ref{}, err
	}
	if in.Options == nil {
		o := config.Get[Settings](s.c.Config, ID).forModel(*options, model)
		options = &o
	}
	spec.Model, spec.Options = model, options
	start := s.c.Engine.Start
	if in.Temporary {
		start = s.startTemporary
	}
	ref, err := start(ctx, spec)
	if err == nil && in.Model != "" {
		s.rememberModel(in.Model)
	}
	if err == nil && in.Options != nil {
		s.rememberOptions(*options, nil, model)
	}
	return ref, err
}

// startTemporary starts spec's temporary chat and then deletes every other one. The send stands when that fails: core's
// stop and start delete what is left.
func (s *Service) startTemporary(ctx context.Context, spec run.Spec) (run.Ref, error) {
	unlock, err := s.lockTemporary(ctx)
	if err != nil {
		return run.Ref{}, err
	}
	defer unlock()
	ref, err := s.c.Engine.Start(ctx, spec)
	if err != nil {
		return ref, err
	}
	// The client may be gone by now; the chats before must still go.
	del, cancel := context.WithTimeout(context.WithoutCancel(ctx), othersTime)
	defer cancel()
	if err := s.deleteTemporary(del, ref.ChatID); err != nil {
		s.log.Warn("delete the temporary chats before this one", "chat", ref.ChatID, "err", err)
	}
	return ref, nil
}

// newChatModel is the model a new chat starts on: the one named, else lastModel, else the first chat model installed.
func (s *Service) newChatModel(ctx context.Context, named string) (string, error) {
	list, err := s.c.Models(ctx)
	if err != nil {
		return "", err
	}
	if named != "" {
		if !hasChatModel(list, named) {
			return "", provider.ErrUnknownModel
		}
		return named, nil
	}
	if model := s.defaultModel(list); model != "" {
		return model, nil
	}
	return "", ErrNoChatModel
}

// defaultModel is lastModel while it is an installed chat model, else the first chat model in list; "" for none.
func (s *Service) defaultModel(list []provider.Model) string {
	// A lastModel that was removed since falls through: the user did not name it this time.
	if last := config.Get[Settings](s.c.Config, ID).LastModel; last != nil && hasChatModel(list, *last) {
		return *last
	}
	for _, m := range list {
		if m.Kind == provider.ModelChat {
			return m.ID
		}
	}
	return ""
}

// fallbackModel is the default model when the chat's own is no longer an installed chat model, so the send moves the
// chat onto it; "" when the chat's model is installed, the list fails or no chat model is installed. It appends
// nothing and does not remember the fallback as lastModel: the user did not pick it.
func (s *Service) fallbackModel(ctx context.Context, chat store.ChatRow) string {
	list, err := s.c.Models(ctx)
	if err != nil {
		s.log.Warn("could not list models for the chat's fallback", "chat", chat.ID, "err", err)
		return ""
	}
	if hasChatModel(list, chat.Model) {
		return ""
	}
	return s.defaultModel(list)
}

// checkModel is provider.ErrUnknownModel unless id is an installed chat model.
func (s *Service) checkModel(ctx context.Context, id string) error {
	list, err := s.c.Models(ctx)
	if err != nil {
		return err
	}
	if !hasChatModel(list, id) {
		return provider.ErrUnknownModel
	}
	return nil
}

func hasChatModel(list []provider.Model, id string) bool {
	for _, m := range list {
		if m.ID == id && m.Kind == provider.ModelChat {
			return true
		}
	}
	return false
}

// rememberModel stores model as lastModel.
func (s *Service) rememberModel(model string) {
	s.updateSettings("the chat model", func(v *Settings) bool {
		if v.LastModel != nil && *v.LastModel == model {
			return false
		}
		v.LastModel = &model
		return true
	})
}

// rememberOptions stores o, without its instructions, as lastOptions, and its effort and style as model's. With was,
// the chat's options before, only the one that changed is a choice for the model: another option changed in an old
// chat must not bring its effort or style back.
func (s *Service) rememberOptions(o event.ChatOptions, was *event.ChatOptions, model string) {
	style := Style{Preset: o.Preset, Sampling: o.Sampling}
	newEffort := was == nil || o.Effort != was.Effort
	newStyle := was == nil || o.Preset != was.Preset || !o.Sampling.Equal(was.Sampling)
	last := LastOptions{Thinking: o.Thinking, Effort: o.Effort, Preset: o.Preset, Search: o.Search, Sampling: o.Sampling}
	s.updateSettings("the chat options", func(v *Settings) bool {
		changed := false
		if newEffort && v.Efforts[model] != o.Effort {
			if v.Efforts == nil {
				v.Efforts = map[string]string{}
			}
			v.Efforts[model] = o.Effort
			changed = true
		}
		if newStyle && !reflect.DeepEqual(v.Styles[model], style) {
			if v.Styles == nil {
				v.Styles = map[string]Style{}
			}
			v.Styles[model] = style
			changed = true
		}
		if v.LastOptions == nil || !reflect.DeepEqual(*v.LastOptions, last) {
			v.LastOptions = &last
			changed = true
		}
		return changed
	})
}

// updateSettings applies change (false = nothing to write) to the stored section. A concurrent write may win the
// revision, so it reads again and retries once; after that it logs, since the chat itself was made and only the next
// default is affected.
func (s *Service) updateSettings(what string, change func(*Settings) bool) {
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		var entry config.SectionEntry
		if entry, err = s.c.Config.Section(ID); err != nil {
			break
		}
		var v Settings
		if err = json.Unmarshal(entry.Value, &v); err != nil {
			break
		}
		if !change(&v) {
			return
		}
		var value []byte
		if value, err = json.Marshal(v); err != nil {
			break
		}
		if _, err = s.c.Config.Put(ID, entry.Rev, value); !errors.Is(err, config.ErrConflict) {
			break
		}
	}
	if err != nil {
		s.log.Warn("could not remember "+what, "err", err)
	}
}

// RenamePersona gives the chats that answer as persona from the persona to.
func (s *Service) RenamePersona(ctx context.Context, from, to string) {
	rows, _, err := s.c.Store.Chats(ctx)
	if err != nil {
		s.log.Warn("could not rename the persona of chats", "err", err)
		return
	}
	// The list leaves the temporary ones out; one deleted meanwhile needs no new name.
	temporary, err := s.c.Store.TemporaryChats(ctx)
	if err != nil {
		s.log.Warn("could not rename the persona of temporary chats", "err", err)
	}
	for _, id := range temporary {
		if chat, _, err := s.c.Store.Chat(ctx, id); err == nil {
			rows = append(rows, chat)
		}
	}
	for _, chat := range rows {
		if chat.Options.Persona != from {
			continue
		}
		o := chat.Options
		o.Persona = to
		// The others go on: this chat then shows its persona as missing.
		if _, err := s.c.Store.Log().Append(ctx, "chat:"+chat.ID, o); err != nil {
			s.log.Warn("could not rename a chat's persona", "chat", chat.ID, "err", err)
		}
	}
}

// List is every chat with a message, most recently updated first, and the log position it was read at.
func (s *Service) List(ctx context.Context) ([]store.ChatRow, int64, error) {
	return s.c.Store.Chats(ctx)
}

// Search is the chats whose title or messages hold every word of q, most recently updated first, with the log
// position it was read at.
func (s *Service) Search(ctx context.Context, q string) ([]store.ChatHit, int64, error) {
	return s.c.Store.SearchChats(ctx, q)
}

// Export is the chat as Markdown, in the order a person reads it: its title, then each input under "You" and each
// answer under its run's model, ending with the web sources it was given. Retracted turns, summaries and reasoning are
// left out. store.ErrNotFound for an unknown chat.
func (s *Service) Export(ctx context.Context, id string) (string, error) {
	chat, _, err := s.c.Store.Chat(ctx, id)
	if err != nil {
		return "", err
	}
	msgs, runs, _, err := s.c.Store.Transcript(ctx, id)
	if err != nil {
		return "", err
	}
	models := make(map[string]string, len(runs))
	for _, r := range runs {
		models[r.ID] = r.Model
	}
	sections := []string{"# " + chat.Title}
	for _, m := range run.Conversation(msgs, "") {
		if m.Retracted || m.Role == "summary" || m.Role == "compact" {
			continue
		}
		var parts []event.MessagePart
		if err := json.Unmarshal(m.Parts, &parts); err != nil {
			return "", fmt.Errorf("message %d: %w", m.Seq, err)
		}
		heading := "## You"
		if m.Role == "assistant" {
			heading = "## " + models[m.RunID]
		}
		sections = append(sections, heading)
		if m.Role == "user" {
			for _, q := range event.QuotesOf(parts) {
				sections = append(sections, budget.Blockquote(q.Text))
				if q.Reply != "" {
					sections = append(sections, q.Reply)
				}
			}
			var lines []string // one section: the lines stay adjacent
			for _, a := range event.AttachmentsOf(parts) {
				lines = append(lines, "Attached: "+a.Name+" ("+fileSize(a.Size)+")")
			}
			if len(lines) > 0 {
				sections = append(sections, strings.Join(lines, "\n"))
			}
		}
		if t := strings.TrimRight(textOf(parts), " \t\r\n"); t != "" {
			sections = append(sections, t)
		}
		switch {
		case m.Role != "assistant":
		case m.Failed:
			sections = append(sections, "_(cut off)_")
		case m.Partial:
			sections = append(sections, "_(stopped)_")
		}
		if list := sourceList(parts); m.Role == "assistant" && list != "" {
			sections = append(sections, list)
		}
	}
	return strings.Join(sections, "\n\n") + "\n", nil
}

var linkTitle = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`)

// sourceList is the web sources of an answer as Markdown, numbered as the answer cites them; "" when it was given
// none. Linked answers get it too: their links in the window aren't in the text.
func sourceList(parts []event.MessagePart) string {
	for _, p := range parts {
		if p.Kind != "search" || p.Search == nil || p.Search.Failed != "" || len(p.Search.Sources) == 0 {
			continue
		}
		lines := []string{"Sources:", ""}
		for _, src := range p.Search.Sources {
			title, address := strings.Join(strings.Fields(src.Title), " "), src.URL
			if title == "" {
				title = src.URL
			}
			if strings.ContainsAny(address, " ()") {
				address = "<" + address + ">"
			}
			lines = append(lines, fmt.Sprintf("%d. [%s](%s)", src.N, linkTitle.Replace(title), address))
		}
		return strings.Join(lines, "\n")
	}
	return ""
}

// fileSize is a size for a person: "512 B", "2 KB", "3.4 MB"; whole megabytes drop the ".0".
func fileSize(n int64) string {
	const kb, mb = 1 << 10, 1 << 20
	switch {
	case n < kb:
		return strconv.FormatInt(n, 10) + " B"
	case n < mb:
		return strconv.FormatInt((n+kb/2)/kb, 10) + " KB"
	}
	return strings.TrimSuffix(strconv.FormatFloat(float64(n)/mb, 'f', 1, 64), ".0") + " MB"
}

// Get is one chat, or store.ErrNotFound.
func (s *Service) Get(ctx context.Context, id string) (store.ChatRow, int64, error) {
	return s.c.Store.Chat(ctx, id)
}

// Transcript is a chat's messages and runs, oldest first, or store.ErrNotFound.
func (s *Service) Transcript(ctx context.Context, id string) ([]store.MessageRow, []store.RunRow, int64, error) {
	return s.c.Store.Transcript(ctx, id)
}

// Context is ContextUse for a chat; store.ErrNotFound for an unknown chat.
func (s *Service) Context(ctx context.Context, id string) (run.ContextUse, error) {
	return s.c.Engine.ContextUse(ctx, id)
}

// Run is one run, or run.ErrRunNotFound.
func (s *Service) Run(ctx context.Context, id string) (store.RunRow, int64, error) {
	row, seq, err := s.c.Store.Run(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.RunRow{}, 0, run.ErrRunNotFound
	}
	return row, seq, err
}

// ChatChange is what Update changes; nil = unchanged.
type ChatChange struct {
	Title, Model *string
	Options      *event.ChatOptions
	// Pinned and Archived can't both be true: a chat is never in both.
	Pinned, Archived *bool
	ProjectID        *string // "" = out of its project
	Temporary        *bool   // only false: keep a temporary chat; nothing on any other chat
}

// ErrNoProject is a chat put in a project that doesn't exist.
var ErrNoProject = errors.New("no project with that id")

// ErrKeepFirst is a temporary chat pinned, archived, moved to a project or branched: only a kept chat can be.
var ErrKeepFirst = errors.New("keep the chat first")

// ErrOnlyKeep is a change that would make an existing chat temporary.
var ErrOnlyKeep = errors.New("a chat can be kept, not made temporary")

// checkProject is ErrNoProject unless id is "" (no project) or an existing project's.
func (s *Service) checkProject(ctx context.Context, id string) error {
	if id == "" {
		return nil
	}
	_, _, err := s.c.Store.Project(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return ErrNoProject
	}
	return err
}

// Update renames the chat as the user, moves it to another installed chat model, sets its answer options, pins or
// archives it, moves it to a project and/or keeps a temporary one, and returns it after.
func (s *Service) Update(ctx context.Context, id string, c ChatChange) (store.ChatRow, int64, error) {
	title, model := c.Title, c.Model
	if c.Temporary != nil {
		unlock, err := s.lockTemporary(ctx)
		if err != nil {
			return store.ChatRow{}, 0, err
		}
		defer unlock()
	}
	chat, seq, err := s.c.Store.Chat(ctx, id)
	if err != nil {
		return store.ChatRow{}, 0, err
	}
	if c.Temporary != nil && *c.Temporary {
		return store.ChatRow{}, 0, ErrOnlyKeep
	}
	if chat.Temporary && (c.Pinned != nil || c.Archived != nil || c.ProjectID != nil) {
		return store.ChatRow{}, 0, ErrKeepFirst
	}
	pin := c.Pinned != nil && *c.Pinned
	if pin && c.Archived != nil && *c.Archived {
		return store.ChatRow{}, 0, run.ErrBadInput
	}
	var payloads []event.Payload
	if title != nil {
		t := strings.TrimSpace(*title)
		if t == "" || utf8.RuneCountInString(t) > MaxTitleRunes {
			return store.ChatRow{}, 0, run.ErrBadInput
		}
		payloads = append(payloads, event.ChatTitled{Title: t, Source: "user"})
	}
	if model != nil {
		if err := s.checkModel(ctx, *model); err != nil {
			return store.ChatRow{}, 0, err
		}
		payloads = append(payloads, event.ChatModel{Model: *model})
	}
	var options *event.ChatOptions
	if c.Options != nil {
		o, err := checkOptions(*c.Options)
		if err != nil {
			return store.ChatRow{}, 0, err
		}
		if !o.Equal(chat.Options) {
			options = &o
			payloads = append(payloads, o)
		}
	} else if model != nil && *model != chat.Model {
		// The chat takes the new model's own effort and style. Not remembered: the user chose a model, not options.
		o := config.Get[Settings](s.c.Config, ID).forModel(chat.Options, *model)
		if !o.Equal(chat.Options) {
			payloads = append(payloads, o)
		}
	}
	if c.Pinned != nil && *c.Pinned != (chat.PinnedAt != 0) {
		payloads = append(payloads, event.ChatPinned{Pinned: *c.Pinned})
	}
	if c.Archived != nil && *c.Archived != (chat.ArchivedAt != 0) {
		payloads = append(payloads, event.ChatArchived{Archived: *c.Archived})
	}
	if c.ProjectID != nil && *c.ProjectID != chat.ProjectID {
		if err := s.checkProject(ctx, *c.ProjectID); err != nil {
			return store.ChatRow{}, 0, err
		}
		payloads = append(payloads, event.ChatProject{ProjectID: *c.ProjectID})
	}
	if c.Temporary != nil && chat.Temporary {
		payloads = append(payloads, event.ChatTemporary{})
	}
	if len(payloads) == 0 {
		return chat, seq, nil
	}
	if _, err := s.c.Store.Log().Append(ctx, "chat:"+id, payloads...); err != nil {
		return store.ChatRow{}, 0, err
	}
	if options != nil {
		on := chat.Model
		if model != nil {
			on = *model
		}
		s.rememberOptions(*options, &chat.Options, on)
	}
	// A title alone leaves the next prompt as it was.
	if model != nil || options != nil {
		s.c.Engine.PublishContext(ctx, id)
	}
	return s.c.Store.Chat(ctx, id)
}

// ErrBadBranch is a branch seq that is not a finished, visible answer of the chat, or a branch with no seq of a
// chat that has no such answer.
var ErrBadBranch = errors.New("seq is not a finished answer of this chat")

const branchSuffix = " (branch)"

// branchMessage is one source message a branch copies.
type branchMessage struct {
	row   store.MessageRow
	parts []event.MessagePart
	links []event.AnswerLink // answers only: the source's, then what copyLinks leaves of them
	sum   summaryStats       // summary rows only
	keep  int64              // summary rows only: the source seq of the copied message its firstKeptSeq becomes
	index int64              // the payload's place over all of the branch's batches
}

// branchRun is one source run a branch copies, with the messages it copies.
type branchRun struct {
	row  store.RunRow
	msgs []*branchMessage
}

// summaryStats is a summary row's stats.
type summaryStats struct {
	TokensBefore int   `json:"tokensBefore"`
	TokensAfter  int   `json:"tokensAfter"`
	FirstKeptSeq int64 `json:"firstKeptSeq"`
}

// Branch makes a new chat holding a copy of every visible run of chatID up to the answer at seq; seq 0 means the
// newest answer that can be branched. last is the seq of the last event written. A temporary chat is ErrKeepFirst.
func (s *Service) Branch(ctx context.Context, chatID string, seq int64) (newChatID string, last int64, err error) {
	chat, _, err := s.c.Store.Chat(ctx, chatID)
	if err != nil {
		return "", 0, err
	}
	if chat.Temporary {
		return "", 0, ErrKeepFirst
	}
	msgs, runs, _, err := s.c.Store.Transcript(ctx, chatID)
	if err != nil {
		return "", 0, err
	}
	if seq == 0 {
		// Left out: the newest answer that can be branched (msgs are in seq order).
		for j := len(msgs) - 1; j >= 0; j-- {
			if m := msgs[j]; m.Role == "assistant" && !m.Retracted && !m.Failed {
				seq = m.Seq
				break
			}
		}
	}
	i := slices.IndexFunc(msgs, func(m store.MessageRow) bool { return m.Seq == seq })
	if i < 0 || msgs[i].Role != "assistant" || msgs[i].Retracted || msgs[i].Failed {
		return "", 0, ErrBadBranch
	}
	plan, err := planBranch(msgs, runs, seq)
	if err != nil {
		return "", 0, err
	}

	newChatID = store.NewID()
	var copies map[string]string // source attachment id -> its copy under the branch; nil = none copied
	if ids := branchAttachmentIDs(plan); len(ids) > 0 && s.c.Files != nil {
		if copies, err = s.c.Files.CopyToChat(ctx, ids, newChatID); err != nil {
			return "", 0, err
		}
	}
	dropCopies := func() {
		if copies != nil {
			if derr := s.c.Files.DeleteChat(ctx, newChatID); derr != nil {
				s.log.Warn("delete branch attachments", "chat", newChatID, "error", derr)
			}
		}
	}
	var ofProjects map[string]bool // the linked files that belong to a project; they aren't copied
	if ids := uncopiedLinks(plan, copies); len(ids) > 0 && s.c.Files != nil {
		if ofProjects, err = s.c.Files.OfProjects(ctx, ids); err != nil {
			dropCopies()
			return "", 0, err
		}
	}
	chatPayloads := []event.Payload{
		event.ChatCreated{Model: chat.Model, Profile: chat.Profile},
		event.ChatTitled{Title: branchTitle(chat.Title), Source: "user"},
		chat.Options,
		event.ChatBranched{FromChatID: chatID, FromSeq: seq},
	}
	if chat.ProjectID != "" {
		chatPayloads = append(chatPayloads, event.ChatProject{ProjectID: chat.ProjectID})
	}
	// Each message's payload index is fixed here, so build can turn a summary's kept message into its new seq.
	index := int64(len(chatPayloads))
	bySeq := map[int64]*branchMessage{}
	for _, r := range plan {
		index++ // run.queued
		for _, m := range r.msgs {
			m.index = index
			bySeq[m.row.Seq] = m
			index++
			if m.links = copyLinks(m.links, copies, ofProjects); len(m.links) > 0 {
				index++ // answer.linked
			}
		}
		index++ // run.finished
	}

	events, err := s.c.Store.AppendStreams(ctx, func(first int64) ([]store.Batch, error) {
		batches := []store.Batch{{Stream: "chat:" + newChatID, Payloads: chatPayloads}}
		for _, r := range plan {
			batches = append(batches, store.Batch{Stream: "run:" + store.NewID(),
				Payloads: branchRunPayloads(newChatID, r, seq, copies, func(src int64) int64 { return first + bySeq[src].index })})
		}
		return batches, nil
	})
	if err != nil {
		dropCopies()
		return "", 0, err
	}
	s.c.Engine.PublishContext(ctx, newChatID)
	return newChatID, events[len(events)-1].Seq, nil
}

// uncopiedLinks is the id of every file a copied answer links to that has no copy, each once, in order.
func uncopiedLinks(plan []branchRun, copies map[string]string) []string {
	var ids []string
	for _, r := range plan {
		for _, m := range r.msgs {
			for _, l := range m.links {
				if _, copied := copies[l.AttachmentID]; l.Source == 0 && !copied && !slices.Contains(ids, l.AttachmentID) {
					ids = append(ids, l.AttachmentID)
				}
			}
		}
	}
	return ids
}

// copyLinks is links with each file replaced by its copy; a link whose file has none is left out. One to a project's
// file stays as it is, and one to a web source too: the search part is copied with its numbers.
func copyLinks(links []event.AnswerLink, copies map[string]string, ofProjects map[string]bool) []event.AnswerLink {
	var out []event.AnswerLink
	for _, l := range links {
		if l.Source != 0 || ofProjects[l.AttachmentID] {
			out = append(out, l)
		} else if id, ok := copies[l.AttachmentID]; ok {
			l.AttachmentID = id
			out = append(out, l)
		}
	}
	return out
}

// branchAttachmentIDs is the id of every attachment in the copied user messages, each once, in order.
func branchAttachmentIDs(plan []branchRun) []string {
	var ids []string
	for _, r := range plan {
		for _, m := range r.msgs {
			if m.row.Role != "user" {
				continue
			}
			for _, a := range event.AttachmentsOf(m.parts) {
				if !slices.Contains(ids, a.ID) {
					ids = append(ids, a.ID)
				}
			}
		}
	}
	return ids
}

// planBranch is the source runs a branch copies, in run order, each with its visible messages up to seq. A summary
// whose kept part has no copied message is left out, and so is a run left with no message.
func planBranch(msgs []store.MessageRow, runs []store.RunRow, seq int64) ([]branchRun, error) {
	byRun := map[string][]*branchMessage{}
	var kept []int64 // the copied messages a summary can keep from, by source seq
	for _, m := range msgs {
		if m.Retracted || m.Seq > seq || m.Role == "compact" {
			continue
		}
		var parts []event.MessagePart
		if err := json.Unmarshal(m.Parts, &parts); err != nil {
			return nil, fmt.Errorf("message %d: %w", m.Seq, err)
		}
		bm := &branchMessage{row: m, parts: parts}
		if m.Links != nil {
			if err := json.Unmarshal(m.Links, &bm.links); err != nil {
				return nil, fmt.Errorf("message %d links: %w", m.Seq, err)
			}
		}
		if m.Role == "summary" {
			if err := json.Unmarshal(m.Stats, &bm.sum); err != nil {
				return nil, fmt.Errorf("summary %d: %w", m.Seq, err)
			}
		} else {
			kept = append(kept, m.Seq)
		}
		byRun[m.RunID] = append(byRun[m.RunID], bm)
	}
	var plan []branchRun
	for _, r := range runs {
		var copied []*branchMessage
		for _, m := range byRun[r.ID] {
			if m.row.Role == "summary" {
				// msgs is by seq, so kept is too: the first at or after the old firstKeptSeq is the one it keeps from.
				k := slices.IndexFunc(kept, func(s int64) bool { return s >= m.sum.FirstKeptSeq })
				if k < 0 {
					continue
				}
				m.keep = kept[k]
			}
			copied = append(copied, m)
		}
		if len(copied) > 0 {
			plan = append(plan, branchRun{row: r, msgs: copied})
		}
	}
	return plan, nil
}

// branchRunPayloads is the copy of one source run on the branch newChatID; copies maps a source attachment id to its
// copy (an attachment with none is left out) and newSeq a copied message's source seq to its seq on the branch.
func branchRunPayloads(newChatID string, r branchRun, seq int64, copies map[string]string,
	newSeq func(int64) int64) []event.Payload {
	action := ""
	if r.row.Action == "compact" {
		action = "compact"
	}
	ps := []event.Payload{event.RunQueued{ChatID: newChatID, Profile: r.row.Profile, Model: r.row.Model,
		Origin: "branch", RequestID: "branch:" + newChatID + ":" + r.row.ID, Action: action}}
	holdsSeq := false
	for _, m := range r.msgs {
		holdsSeq = holdsSeq || m.row.Seq == seq
		switch m.row.Role {
		case "user":
			var files []event.Attachment
			for _, a := range event.AttachmentsOf(m.parts) {
				if id, ok := copies[a.ID]; ok {
					a.ID = id
					files = append(files, a)
				}
			}
			ps = append(ps, event.InputReceived{ChatID: newChatID, Text: textOf(m.parts), Quotes: event.QuotesOf(m.parts),
				Attachments: files, RequestID: fmt.Sprintf("branch:%s:%d", newChatID, m.row.Seq)})
		case "assistant":
			var stats event.MessageStats
			if len(m.row.Stats) > 0 {
				_ = json.Unmarshal(m.row.Stats, &stats) // stats only inform; a row without them copies zeros
			}
			ps = append(ps, event.MessageCompleted{ChatID: newChatID, Parts: m.parts,
				Partial: m.row.Partial || m.row.Failed, Model: r.row.Model, Stats: stats})
			if len(m.links) > 0 {
				ps = append(ps, event.AnswerLinked{ChatID: newChatID, Seq: newSeq(m.row.Seq), Links: m.links})
			}
		case "summary":
			ps = append(ps, event.CompactionCompleted{ChatID: newChatID, Summary: textOf(m.parts),
				FirstKeptSeq: newSeq(m.keep), TokensBefore: m.sum.TokensBefore, TokensAfter: m.sum.TokensAfter})
		}
	}
	end := event.RunFinished{ChatID: newChatID, State: r.row.State}
	switch {
	case holdsSeq, r.row.State == "queued", r.row.State == "running", r.row.State == "interrupted":
		end.State = "done"
	case r.row.State == "failed":
		end.Error = &event.RunError{Code: r.row.ErrorCode, Message: r.row.ErrorMessage}
	}
	return append(ps, end)
}

// textOf is parts' text parts joined.
func textOf(parts []event.MessagePart) string {
	var text strings.Builder
	for _, p := range parts {
		if p.Kind == "text" {
			text.WriteString(p.Text)
		}
	}
	return text.String()
}

// branchTitle is a branch's title: the source's title plus " (branch)". A source that already ends in " (branch)"
// or " (branch N)" (N digits, first 1-9) is counted up instead: " (branch 2)", " (branch 3)". The base is cut so the
// whole stays within MaxTitleRunes. Only the source's own title is read.
func branchTitle(source string) string {
	t := strings.TrimRightFunc(source, unicode.IsSpace)
	if t == "" {
		return "Branch"
	}
	base, n := t, 0
	if b, ok := strings.CutSuffix(t, branchSuffix); ok {
		base, n = b, 1
	} else if i := strings.LastIndex(t, " (branch "); i >= 0 && strings.HasSuffix(t, ")") {
		digits := t[i+len(" (branch ") : len(t)-1]
		if v, err := strconv.Atoi(digits); err == nil && digits[0] >= '1' && digits[0] <= '9' && isDigits(digits) {
			base, n = t[:i], v
		}
	}
	suffix := branchSuffix
	if n > 0 {
		suffix = " (branch " + strconv.Itoa(n+1) + ")"
	}
	if keep := MaxTitleRunes - utf8.RuneCountInString(suffix); utf8.RuneCountInString(base) > keep {
		base = strings.TrimRightFunc(string([]rune(base)[:keep]), unicode.IsSpace)
	}
	return base + suffix
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// Delete stops the chat's active run, waiting for it to end, then deletes the chat with its runs.
func (s *Service) Delete(ctx context.Context, id string) error {
	chat, _, err := s.c.Store.Chat(ctx, id)
	if err != nil {
		return err
	}
	if err := s.c.Engine.DeleteChat(ctx, id); err != nil {
		return err
	}
	if s.c.ForgetCache != nil {
		s.c.ForgetCache(id)
	}
	if s.c.Files != nil {
		if err := s.c.Files.DeleteChat(ctx, id); err != nil {
			s.log.Warn("delete chat attachments", "chat", id, "error", err)
		}
		if chat.Temporary {
			s.c.Store.CutWAL(ctx) // the names of its files left the database only now
		}
	}
	return nil
}

// DeleteTemporary deletes every temporary chat except keep ("" = none), each as Delete does. One that can't be deleted
// doesn't stop the others; the errors come back joined.
func (s *Service) DeleteTemporary(ctx context.Context, keep string) error {
	unlock, err := s.lockTemporary(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return s.deleteTemporary(ctx, keep)
}

// deleteTemporary is DeleteTemporary for a caller that has the turn.
func (s *Service) deleteTemporary(ctx context.Context, keep string) error {
	ids, err := s.c.Store.TemporaryChats(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, id := range ids {
		if id == keep {
			continue
		}
		if err := s.Delete(ctx, id); err != nil && !errors.Is(err, store.ErrNotFound) {
			errs = append(errs, fmt.Errorf("chat %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}
