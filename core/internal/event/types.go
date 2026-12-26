package event

import (
	"encoding/json"
	"strings"
)

// ConfigChanged says a config section was written; Rev is the section's new revision.
type ConfigChanged struct {
	Section string `json:"section"`
	Rev     int    `json:"rev"`
}

func (ConfigChanged) EventType() Type { return Type{Name: "config.changed", V: 1, Class: Durable} }

// ModelState is the models list as GET /api/models shows it; Models is that JSON array.
type ModelState struct {
	Models json.RawMessage `json:"models"`
}

func (ModelState) EventType() Type { return Type{Name: "model.state", V: 1, Class: Retained} }

// DownloadProgress is the download queue; Items is the JSON array of its items.
type DownloadProgress struct {
	Items json.RawMessage `json:"items"`
}

func (DownloadProgress) EventType() Type {
	return Type{Name: "download.progress", V: 1, Class: Retained}
}

// ChatCreated starts a chat on chat:<id>; the chat's first run follows on its own stream.
type ChatCreated struct {
	Model     string `json:"model"`
	Profile   string `json:"profile"`
	Temporary bool   `json:"temporary,omitempty" doc:"not listed and not searched; deleted when the user leaves it"`
}

func (ChatCreated) EventType() Type { return Type{Name: "chat.created", V: 1, Class: Durable} }

// ChatTitled names a chat. An auto title never replaces a user one.
type ChatTitled struct {
	Title  string `json:"title"`
	Source string `json:"source" enum:"auto,user"`
}

func (ChatTitled) EventType() Type { return Type{Name: "chat.titled", V: 1, Class: Durable} }

// ChatModel is the model the chat's next run uses.
type ChatModel struct {
	Model string `json:"model"`
}

func (ChatModel) EventType() Type { return Type{Name: "chat.model", V: 1, Class: Durable} }

// ChatOptions is how a chat's runs answer; always the full set.
type ChatOptions struct {
	Thinking     bool          `json:"thinking"`
	Effort       string        `json:"effort" enum:"low,medium,high,xhigh,max"`
	Preset       string        `json:"preset" enum:"default,precise,creative,custom"`
	Instructions string        `json:"instructions" doc:"this chat's instructions, at most 4,000 characters once trimmed"`
	Persona      string        `json:"persona,omitempty" doc:"the name of the persona this chat answers as; absent = none. One that doesn't exist is ignored"`
	Search       bool          `json:"search,omitempty" doc:"search the web before each answer"`
	Sampling     *ChatSampling `json:"sampling,omitempty" doc:"used while preset is custom; an absent field is the model's own"`
}

// ChatSampling is a chat's own sampling; every field is the model's own while absent.
type ChatSampling struct {
	Temperature   *float64 `json:"temperature,omitempty"`
	TopP          *float64 `json:"topP,omitempty"`
	MinP          *float64 `json:"minP,omitempty"`
	TopK          *int     `json:"topK,omitempty"`
	RepeatPenalty *float64 `json:"repeatPenalty,omitempty"`
	MaxTokens     *int     `json:"maxTokens,omitempty" doc:"the longest answer in tokens, thinking included"`
	Seed          *int64   `json:"seed,omitempty" doc:"absent = a new one for each answer"`
}

// Equal reports whether s and t hold the same values, whatever pointers hold them.
func (s *ChatSampling) Equal(t *ChatSampling) bool {
	if s == nil || t == nil {
		return s == t
	}
	return ptrEqual(s.Temperature, t.Temperature) && ptrEqual(s.TopP, t.TopP) && ptrEqual(s.MinP, t.MinP) &&
		ptrEqual(s.TopK, t.TopK) && ptrEqual(s.RepeatPenalty, t.RepeatPenalty) &&
		ptrEqual(s.MaxTokens, t.MaxTokens) && ptrEqual(s.Seed, t.Seed)
}

func ptrEqual[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// Equal reports whether o and p are the same options by value, the sampling's pointers followed.
func (o ChatOptions) Equal(p ChatOptions) bool {
	return o.Thinking == p.Thinking && o.Effort == p.Effort && o.Preset == p.Preset &&
		o.Instructions == p.Instructions && o.Persona == p.Persona && o.Search == p.Search && o.Sampling.Equal(p.Sampling)
}

func (ChatOptions) EventType() Type { return Type{Name: "chat.options", V: 1, Class: Durable} }

// ChatBranched marks a chat as a copy of another chat's conversation up to one of its answers.
type ChatBranched struct {
	FromChatID string `json:"fromChatId"`
	FromSeq    int64  `json:"fromSeq" doc:"the source answer's seq"`
}

func (ChatBranched) EventType() Type { return Type{Name: "chat.branched", V: 1, Class: Durable} }

// DefaultChatOptions is what a chat answers with until its options are set.
func DefaultChatOptions() ChatOptions {
	return ChatOptions{Thinking: true, Effort: "medium", Preset: "default"}
}

// TurnRetracted hides a run's messages from the transcript and the context; the log stays append-only.
type TurnRetracted struct {
	RunID string `json:"runId"`
}

func (TurnRetracted) EventType() Type { return Type{Name: "turn.retracted", V: 1, Class: Durable} }

// ChatDeleted goes on system after a chat's own and its runs' events are deleted, so lists drop the chat.
type ChatDeleted struct {
	ChatID string `json:"chatId"`
}

func (ChatDeleted) EventType() Type { return Type{Name: "chat.deleted", V: 1, Class: Durable} }

// ChatPinned puts a chat in the pinned group or takes it out. Pinning takes it out of the archive.
type ChatPinned struct {
	Pinned bool `json:"pinned"`
}

func (ChatPinned) EventType() Type { return Type{Name: "chat.pinned", V: 1, Class: Durable} }

// ChatArchived puts a chat in the archive or takes it out. Archiving unpins it.
type ChatArchived struct {
	Archived bool `json:"archived"`
}

func (ChatArchived) EventType() Type { return Type{Name: "chat.archived", V: 1, Class: Durable} }

// ChatProject moves a chat into a project; "" takes it out.
type ChatProject struct {
	ProjectID string `json:"projectId"`
}

func (ChatProject) EventType() Type { return Type{Name: "chat.project", V: 1, Class: Durable} }

// ChatTemporary keeps a temporary chat; only false is ever written.
type ChatTemporary struct {
	Temporary bool `json:"temporary"`
}

func (ChatTemporary) EventType() Type { return Type{Name: "chat.temporary", V: 1, Class: Durable} }

// ChatsImported goes on system after an import that added chats. Their own events are stored but never published, so
// this one makes the window read the list again.
type ChatsImported struct {
	Count int `json:"count"`
}

func (ChatsImported) EventType() Type { return Type{Name: "chats.imported", V: 1, Class: Durable} }

// ProjectCreated starts a project on project:<id>.
type ProjectCreated struct {
	Name string `json:"name"`
}

func (ProjectCreated) EventType() Type { return Type{Name: "project.created", V: 1, Class: Durable} }

// ProjectUpdated is the project after a change, always both fields.
type ProjectUpdated struct {
	Name         string `json:"name"`
	Instructions string `json:"instructions"`
}

func (ProjectUpdated) EventType() Type { return Type{Name: "project.updated", V: 1, Class: Durable} }

// ProjectDeleted goes on system after the project's own events are deleted.
type ProjectDeleted struct {
	ProjectID string `json:"projectId"`
}

func (ProjectDeleted) EventType() Type { return Type{Name: "project.deleted", V: 1, Class: Durable} }

// RunQueued opens a run on run:<id>. RequestID is the client's retry key for the send that made it.
type RunQueued struct {
	ChatID    string `json:"chatId"`
	Profile   string `json:"profile"`
	Model     string `json:"model"`
	Origin    string `json:"origin" enum:"user,branch,import"`
	RequestID string `json:"requestId"`
	Action    string `json:"action,omitempty" enum:"compact" doc:"compact: a compact-only run; absent = ask"`
}

func (RunQueued) EventType() Type { return Type{Name: "run.queued", V: 1, Class: Durable} }

// InputReceived is the user's text for a run; RequestID makes a repeated send write nothing.
type InputReceived struct {
	ChatID    string  `json:"chatId"`
	Text      string  `json:"text"`
	Quotes    []Quote `json:"quotes,omitempty"` // what the user quoted, in order; nil = none
	RequestID string  `json:"requestId"`
	// Attachments are the files sent with it, in order; nil = none.
	Attachments []Attachment `json:"attachments,omitempty"`
	Search      string       `json:"search,omitempty" enum:"always" doc:"always: search the web for it; absent = as the chat's options say"`
}

func (InputReceived) EventType() Type { return Type{Name: "input.received", V: 1, Class: Durable} }

// RunStarted says the run holds its lease and is working.
type RunStarted struct {
	ChatID string `json:"chatId"`
}

func (RunStarted) EventType() Type { return Type{Name: "run.started", V: 1, Class: Durable} }

// RunPaused says the run stopped working without finishing; it waits to be resumed.
type RunPaused struct {
	ChatID string `json:"chatId"`
	Reason string `json:"reason" enum:"interrupted"`
}

func (RunPaused) EventType() Type { return Type{Name: "run.paused", V: 1, Class: Durable} }

// RunResumed puts a paused run back in the queue.
type RunResumed struct {
	ChatID string `json:"chatId"`
}

func (RunResumed) EventType() Type { return Type{Name: "run.resumed", V: 1, Class: Durable} }

// RunError is why a run failed, with one of core's error codes.
type RunError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// RunFinished ends a run; Error is set only when State is failed.
type RunFinished struct {
	ChatID string    `json:"chatId"`
	State  string    `json:"state" enum:"done,stopped,failed"`
	Error  *RunError `json:"error,omitempty"`
}

func (RunFinished) EventType() Type { return Type{Name: "run.finished", V: 1, Class: Durable} }

// MessageDelta is a piece of the answer; N numbers the run's deltas from 1.
type MessageDelta struct {
	Text string `json:"text"`
	N    int    `json:"n"`
}

func (MessageDelta) EventType() Type { return Type{Name: "message.delta", V: 1, Class: Ephemeral} }

// ReasoningDelta is a piece of the model's reasoning, numbered with the message deltas.
type ReasoningDelta struct {
	Text string `json:"text"`
	N    int    `json:"n"`
}

func (ReasoningDelta) EventType() Type { return Type{Name: "reasoning.delta", V: 1, Class: Ephemeral} }

// PromptProgress is how much of a long prompt the model has read; both counts leave out cached tokens.
type PromptProgress struct {
	ChatID    string `json:"chatId"`
	Processed int    `json:"processed"`
	Total     int    `json:"total"`
}

func (PromptProgress) EventType() Type { return Type{Name: "prompt.progress", V: 1, Class: Ephemeral} }

// MessagePartial is the answer so far, sent to a client attaching mid-answer; it holds the deltas up to N.
type MessagePartial struct {
	Text      string `json:"text"`
	Reasoning string `json:"reasoning"`
	N         int    `json:"n"`
}

func (MessagePartial) EventType() Type { return Type{Name: "message.partial", V: 1, Class: Ephemeral} }

// Attachment is an uploaded file's metadata, as the API returns it.
type Attachment struct {
	ID     string `json:"id"`
	Kind   string `json:"kind" enum:"text,image"`
	Name   string `json:"name"`
	Size   int64  `json:"size" doc:"bytes as uploaded"`
	Mime   string `json:"mime"`
	Tokens int    `json:"tokens" doc:"estimated tokens of its block in the prompt"`
}

// Quote is text the user quoted and their optional reply to it, both trimmed.
type Quote struct {
	Text  string `json:"text" doc:"the quoted text, 1 to 4,000 characters once trimmed"`
	Reply string `json:"reply,omitempty" doc:"the user's reply to it, at most 4,000 characters once trimmed"` // "" = none
}

// UnmarshalJSON also accepts a bare JSON string (the first shape, still in dev event logs) as Quote{Text: s}.
func (q *Quote) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*q = Quote{Text: s}
		return nil
	}
	type plain Quote
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*q = Quote(p)
	return nil
}

// MessagePart is one part of a stored message.
type MessagePart struct {
	Kind       string      `json:"kind" enum:"text,reasoning,quote,attachment,search"`
	Text       string      `json:"text"`
	Reply      string      `json:"reply,omitempty" doc:"a quote part's reply"`
	Attachment *Attachment `json:"attachment,omitempty" doc:"an attachment part's file"`
	Search     *WebSearch  `json:"search,omitempty" doc:"a search part's outcome"`
}

// SearchSource is one web result given to the model, numbered from 1 as the model cites it.
type SearchSource struct {
	N       int    `json:"n"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
	Fetched bool   `json:"fetched" doc:"the page's text was read, not only its snippet"`
}

// WebSearch is what an answer was given from the web.
type WebSearch struct {
	Queries []string       `json:"queries"`
	Sources []SearchSource `json:"sources"`
	Failed  string         `json:"failed,omitempty" doc:"why the search failed, one sentence; the answer went ahead without it"`
	Linked  bool           `json:"linked,omitempty" doc:"the answer's sentences carry its sources, so no list is shown"`
}

// InputParts is a user message's parts: one attachment part per attachment, then one quote part per quote, in
// order, then the text unless it is blank.
func InputParts(text string, quotes []Quote, attachments []Attachment) []MessagePart {
	parts := make([]MessagePart, 0, len(attachments)+len(quotes)+1)
	for i := range attachments {
		parts = append(parts, MessagePart{Kind: "attachment", Attachment: &attachments[i]})
	}
	for _, q := range quotes {
		parts = append(parts, MessagePart{Kind: "quote", Text: q.Text, Reply: q.Reply})
	}
	if strings.TrimSpace(text) != "" {
		parts = append(parts, MessagePart{Kind: "text", Text: text})
	}
	return parts
}

// QuotesOf is parts' quote parts as quotes, in order; nil when there are none.
func QuotesOf(parts []MessagePart) []Quote {
	var quotes []Quote
	for _, p := range parts {
		if p.Kind == "quote" {
			quotes = append(quotes, Quote{Text: p.Text, Reply: p.Reply})
		}
	}
	return quotes
}

// AttachmentsOf is parts' attachments, in order; nil when there are none.
func AttachmentsOf(parts []MessagePart) []Attachment {
	var out []Attachment
	for _, p := range parts {
		if p.Kind == "attachment" && p.Attachment != nil {
			out = append(out, *p.Attachment)
		}
	}
	return out
}

// MessageStats is the provider's usage plus the run's timing; Exact is false when the counts are estimated.
type MessageStats struct {
	PromptTokens    int      `json:"promptTokens"`
	AnswerTokens    int      `json:"answerTokens"`
	Exact           bool     `json:"exact"`
	TokensPerSecond float64  `json:"tokensPerSecond"`
	FirstTokenMs    int64    `json:"firstTokenMs"`
	ReasoningMs     int64    `json:"reasoningMs"`
	DurationMs      int64    `json:"durationMs"`
	ContextSize     int      `json:"contextSize"`
	SearchTokens    int      `json:"searchTokens,omitempty" doc:"estimated tokens of the web results in this answer's prompt"`
	RecallTokens    int      `json:"recallTokens,omitempty" doc:"estimated tokens of the earlier messages recalled into this answer's prompt"`
	FileTokens      int      `json:"fileTokens,omitempty" doc:"estimated tokens of the attached files' passages in this answer's prompt"`
	SearchedFiles   []string `json:"searchedFiles,omitempty" doc:"ids of the attached files searched for this answer, not sent whole"`
	ProjectTokens   int      `json:"projectTokens,omitempty" doc:"estimated tokens of the project's files' passages in this answer's prompt"`
	Looped          bool     `json:"looped,omitempty" doc:"the model repeated itself; the repeats were cut and it was asked once more to go on"`
	Truncated       bool     `json:"truncated,omitempty" doc:"the answer reached the longest length the chat allows, thinking included"`
	ContextFull     bool     `json:"contextFull,omitempty" doc:"the answer ended because the model's context was full, thinking included"`

	CachedPromptTokens int `json:"cachedPromptTokens,omitempty" doc:"prompt tokens the model server reused instead of reading them again"`
}

// MessageCompleted stores an answer. Partial means the text stopped early (stop, or failure mid-answer).
type MessageCompleted struct {
	ChatID  string        `json:"chatId"`
	Parts   []MessagePart `json:"parts"`
	Partial bool          `json:"partial"`
	Model   string        `json:"model"`
	Stats   MessageStats  `json:"stats"`
}

func (MessageCompleted) EventType() Type {
	return Type{Name: "message.completed", V: 1, Class: Durable}
}

// AnswerLinked says which stretches of a stored answer are close to a passage of its files or of the web pages
// it was given. Durable, on the run's stream; it can come after run.finished.
type AnswerLinked struct {
	ChatID string       `json:"chatId"`
	Seq    int64        `json:"seq" doc:"the answer's message"`
	Links  []AnswerLink `json:"links" doc:"empty = matched without a hit"` // never null
}

func (AnswerLinked) EventType() Type { return Type{Name: "answer.linked", V: 1, Class: Durable} }

// AnswerLink is one of them; every place counts UTF-16 units, as the window does. Exactly one of AttachmentID and
// Source is set; a link to a source has no At or Len, because the page's text isn't stored.
type AnswerLink struct {
	From         int    `json:"from" doc:"in the answer's text, in UTF-16 units like every place here"`
	To           int    `json:"to"`
	AttachmentID string `json:"attachmentId,omitempty"`
	Source       int    `json:"source,omitempty" doc:"the web source: SearchSource.n of the answer's search"`
	Page         int    `json:"page,omitempty" doc:"in a PDF; absent = no pages"`
	At           int    `json:"at,omitempty" doc:"the passage in the file's text; absent = 0"`
	Len          int    `json:"len,omitempty"`
	Text         string `json:"text" doc:"the passage, from the line closest to the stretch on"`
}

// CompactionCompleted replaces the messages before FirstKeptSeq with Summary in the run's context.
type CompactionCompleted struct {
	ChatID       string `json:"chatId"`
	Summary      string `json:"summary"`
	FirstKeptSeq int64  `json:"firstKeptSeq"`
	TokensBefore int    `json:"tokensBefore"`
	TokensAfter  int    `json:"tokensAfter"`
	RequestSeq   int64  `json:"requestSeq,omitempty" doc:"the compact.requested it ends; absent = an automatic compaction"`
	Focus        string `json:"focus,omitempty" doc:"the request's focus; absent = none"`
}

func (CompactionCompleted) EventType() Type {
	return Type{Name: "compaction.completed", V: 1, Class: Durable}
}

// CompactionStarted says that the run, its inputs answered, is summarising the chat's earlier messages. It ends with
// compaction.completed or, when nothing was summarised, with the run's next event.
type CompactionStarted struct {
	ChatID string `json:"chatId"`
}

func (CompactionStarted) EventType() Type {
	return Type{Name: "compaction.started", V: 1, Class: Ephemeral}
}

// CompactRequested asks the run to summarise the chat's earlier messages once the inputs before it are answered.
type CompactRequested struct {
	ChatID string `json:"chatId"`
	Focus  string `json:"focus,omitempty" doc:"what the summary should focus on, at most 1,000 characters once trimmed"` // "" = none
}

func (CompactRequested) EventType() Type {
	return Type{Name: "compact.requested", V: 1, Class: Durable}
}

// CompactionFailed is a compact request whose summary could not be written.
type CompactionFailed struct {
	ChatID     string   `json:"chatId"`
	RequestSeq int64    `json:"requestSeq" doc:"the compact.requested it ends"`
	Error      RunError `json:"error"`
}

func (CompactionFailed) EventType() Type {
	return Type{Name: "compaction.failed", V: 1, Class: Durable}
}

// CompactionSkipped is a compact request that found nothing to summarise.
type CompactionSkipped struct {
	ChatID     string `json:"chatId"`
	RequestSeq int64  `json:"requestSeq" doc:"the compact.requested it ends"`
}

func (CompactionSkipped) EventType() Type {
	return Type{Name: "compaction.skipped", V: 1, Class: Durable}
}

// SearchCompleted is the web search an answer is given: its queries and the sources, numbered as the model cites
// them. Page text is not stored.
type SearchCompleted struct {
	ChatID   string         `json:"chatId"`
	InputSeq int64          `json:"inputSeq"`
	Queries  []string       `json:"queries"`
	Sources  []SearchSource `json:"sources"`
	Skipped  bool           `json:"skipped,omitempty" doc:"the model judged the message needs nothing from the web; nothing was searched"`
}

func (SearchCompleted) EventType() Type { return Type{Name: "search.completed", V: 1, Class: Durable} }

// SearchFailed is a web search that gave nothing; the answer goes ahead without it.
type SearchFailed struct {
	ChatID   string   `json:"chatId"`
	InputSeq int64    `json:"inputSeq"`
	Queries  []string `json:"queries,omitempty"`
	Reason   string   `json:"reason"`
}

func (SearchFailed) EventType() Type { return Type{Name: "search.failed", V: 1, Class: Durable} }

// SearchProgress is the stage a run's web search is at.
type SearchProgress struct {
	ChatID string `json:"chatId"`
	Stage  string `json:"stage" enum:"queries,searching,reading"`
	Pages  int    `json:"pages,omitempty" doc:"reading: how many pages"`
}

func (SearchProgress) EventType() Type { return Type{Name: "search.progress", V: 1, Class: Ephemeral} }

// SchedWaiting is a run waiting for the lease and why.
type SchedWaiting struct {
	RunID string `json:"runId"`
	Why   string `json:"why"`
}

// SchedState is who holds the scheduler's lease and who waits for it.
type SchedState struct {
	Holder  string         `json:"holder,omitempty"`
	Waiting []SchedWaiting `json:"waiting"`
}

func (SchedState) EventType() Type { return Type{Name: "sched.state", V: 1, Class: Retained} }

// ChatContextParts is where a chat's next prompt's tokens go.
type ChatContextParts struct {
	System       int `json:"system"`
	Messages     int `json:"messages"`
	MessageCount int `json:"messageCount"`
	Search       int `json:"search"`
	Files        int `json:"files"`
}

// ChatContext is the chat's next prompt size, where its tokens go and its model's context size, as
// GET /api/chats/{id}/messages gives them.
type ChatContext struct {
	ChatID string           `json:"chatId"`
	Used   int              `json:"used"`
	Size   int              `json:"size"`
	Parts  ChatContextParts `json:"parts"`
}

func (ChatContext) EventType() Type { return Type{Name: "chat.context", V: 1, Class: Retained} }

// CatalogUpdated is a refresh that replaced the list of suggested models: the UI reads GET /api/catalog again.
type CatalogUpdated struct {
	Version int `json:"version"`
}

func (CatalogUpdated) EventType() Type { return Type{Name: "catalog.updated", V: 1, Class: Ephemeral} }

// AttachmentIndexing is the progress of indexing an attached file, on the stream "system". Done == Total or Failed ends
// it.
type AttachmentIndexing struct {
	ID     string `json:"id"`
	Done   int    `json:"done" doc:"passages indexed"`
	Total  int    `json:"total"`
	Failed bool   `json:"failed,omitempty"`
}

func (AttachmentIndexing) EventType() Type {
	return Type{Name: "attachment.indexing", V: 1, Class: Ephemeral}
}

// DataChanged is what GET /api/data answers: the job on the user's data that runs, or how the last one ended, and what
// there is to restore or undo. The raw fields are that body's JSON objects.
type DataChanged struct {
	Job         json.RawMessage `json:"job,omitempty"`
	Staged      json.RawMessage `json:"staged,omitempty"`
	Previous    json.RawMessage `json:"previous,omitempty"`
	LastRestore string          `json:"lastRestore,omitempty"`
}

func (DataChanged) EventType() Type { return Type{Name: "data.changed", V: 1, Class: Retained} }

// Types lists every payload type. A new type is added here and to api's eventDocs (a test checks both).
var Types = []Payload{
	ConfigChanged{}, ModelState{}, DownloadProgress{},
	ChatCreated{}, ChatTitled{}, ChatModel{}, ChatOptions{}, ChatBranched{}, TurnRetracted{}, ChatDeleted{},
	ChatPinned{}, ChatArchived{}, ChatProject{}, ChatTemporary{}, ChatsImported{}, ChatContext{},
	ProjectCreated{}, ProjectUpdated{}, ProjectDeleted{},
	RunQueued{}, InputReceived{}, RunStarted{}, RunPaused{}, RunResumed{}, RunFinished{},
	MessageDelta{}, ReasoningDelta{}, PromptProgress{}, MessagePartial{}, MessageCompleted{}, CompactionCompleted{},
	CompactionStarted{}, CompactRequested{}, CompactionFailed{}, CompactionSkipped{},
	SearchCompleted{}, SearchFailed{}, SearchProgress{}, AnswerLinked{},
	SchedState{}, CatalogUpdated{}, AttachmentIndexing{}, DataChanged{},
}
