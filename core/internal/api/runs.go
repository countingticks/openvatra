package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/countingticks/openvatra/core/internal/chats"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/run"
	"github.com/countingticks/openvatra/core/internal/store"
)

type StartRun struct {
	RequestID   string             `json:"requestId" doc:"the client's id for this send; the same id again answers the same run"`
	ChatID      string             `json:"chatId,omitempty" doc:"omit to start a new chat"`
	Model       string             `json:"model,omitempty" doc:"omit for the chat's model, or for a new chat the last one named"`
	Text        string             `json:"text,omitempty"`
	Replace     string             `json:"replace,omitempty" enum:"last" doc:"last: retract the chat's last turn and send it again (with text: edited)"`
	ReplaceFrom string             `json:"replaceFrom,omitempty" doc:"a run id: retract that run and every later one, then send text as a new run"`
	Quotes      []event.Quote      `json:"quotes,omitempty" doc:"what the user quoted, each with an optional reply; text may be blank when a quote has a reply"`
	Attachments []string           `json:"attachments,omitempty" doc:"attachment ids from POST /api/attachments, at most 10"`
	Options     *event.ChatOptions `json:"options,omitempty" doc:"a new chat's answer options; ignored with chatId"`
	Search      string             `json:"search,omitempty" enum:"always" doc:"always: search the web for this message, whatever the chat's options say; with replace: last, for the turn's last message"`
	ProjectID   string             `json:"projectId,omitempty" doc:"a new chat's project; not with chatId"`
	Temporary   bool               `json:"temporary,omitempty" doc:"the new chat is in no list and is deleted when another one starts or core stops; not with chatId or projectId"`
}

type RewindChat struct {
	ID    string `path:"id"`
	RunID string `json:"runId" doc:"the run to go back to; it and every later run are retracted"`
}

type Rewound struct {
	Seq         int64              `json:"seq" doc:"the last turn.retracted's seq"`
	Text        string             `json:"text" doc:"the run's first input, for the message box"`
	Quotes      []event.Quote      `json:"quotes,omitempty" doc:"the first input's quotes, each with its reply, for the message box"`
	Attachments []event.Attachment `json:"attachments,omitempty" doc:"the first input's files, for the message box"`
}

type BranchChat struct {
	ID  string `path:"id"`
	Seq int64  `json:"seq,omitempty" doc:"the answer to branch from; left out = the newest answer that can be branched"`
}

type Branched struct {
	ChatID string `json:"chatId"`
	Seq    int64  `json:"seq" doc:"read the new chat's events on /api/events from after this seq"`
}

type BranchedFrom struct {
	ChatID string  `json:"chatId"`
	Title  *string `json:"title" doc:"null once the source chat is deleted"`
}

type RunRef struct {
	RunID  string `json:"runId"`
	ChatID string `json:"chatId"`
	Seq    int64  `json:"seq" doc:"read the run's events on /api/events from after this seq"`
}

type RunPath struct {
	ID string `path:"id"`
}

type RunSnapshot struct {
	ID      string          `json:"id"`
	ChatID  string          `json:"chatId"`
	State   string          `json:"state" enum:"queued,running,interrupted,done,stopped,failed"`
	Profile string          `json:"profile"`
	Model   string          `json:"model"`
	Error   *event.RunError `json:"error,omitempty"`
	Seq     int64           `json:"seq"`
	Action  string          `json:"action,omitempty" enum:"compact" doc:"compact: a compact-only run"`
}

type ChatPath struct {
	ID string `path:"id"`
}

type ExportChatQuery struct {
	ID     string `path:"id"`
	Format string `query:"format" enum:"md,json" doc:"left out = md"`
}

// ExportedChat is the JSON export.
type ExportedChat struct {
	Version int              `json:"version"` // 1
	Chat    ChatItem         `json:"chat"`    // without activeRun
	Items   []TranscriptItem `json:"items"`
	Runs    []RunSnapshot    `json:"runs"`
}

type ActiveRun struct {
	ID    string `json:"id"`
	State string `json:"state" enum:"queued,running,interrupted"`
}

type ListChatsQuery struct {
	Q string `query:"q" doc:"words to find in titles and messages"`
}

type SnippetPart struct {
	Text  string `json:"text"`
	Match bool   `json:"match"`
}

type ChatItem struct {
	ID           string             `json:"id"`
	Title        string             `json:"title"`
	TitleSource  string             `json:"titleSource" enum:"auto,user"`
	Model        string             `json:"model"`
	UpdatedAt    int64              `json:"updatedAt" doc:"Unix ms"`
	ActiveRun    *ActiveRun         `json:"activeRun,omitempty"`
	Snippet      []SnippetPart      `json:"snippet,omitempty" doc:"search only: the best matching message"`
	Options      *event.ChatOptions `json:"options,omitempty" doc:"getChat and updateChat only"`
	BranchedFrom *BranchedFrom      `json:"branchedFrom,omitempty" doc:"the chat this one was branched from"`
	PinnedAt     int64              `json:"pinnedAt,omitempty" doc:"Unix ms; absent = not pinned"`
	ArchivedAt   int64              `json:"archivedAt,omitempty" doc:"Unix ms; absent = not archived"`
	ProjectID    string             `json:"projectId,omitempty" doc:"the project it is in; absent = none"`
	Temporary    bool               `json:"temporary,omitempty" doc:"true until it is kept; no list or search has such a chat"`
}

type ChatList struct {
	Seq   int64      `json:"seq"`
	Chats []ChatItem `json:"chats"`
}

type ChatBody struct {
	Seq  int64    `json:"seq"`
	Chat ChatItem `json:"chat"`
}

type TranscriptItem struct {
	Seq         int64               `json:"seq"`
	Kind        string              `json:"kind" enum:"input,answer,summary,compact"`
	RunID       string              `json:"runId"`
	Time        int64               `json:"time" doc:"Unix ms when the message was written"`
	Text        string              `json:"text,omitempty" doc:"input and summary; compact: its focus"`
	Quotes      []event.Quote       `json:"quotes,omitempty" doc:"input: its quotes, each with an optional reply"`
	Attachments []event.Attachment  `json:"attachments,omitempty" doc:"input: its files"`
	Parts       []event.MessagePart `json:"parts,omitempty" doc:"answer"`
	Stats       *event.MessageStats `json:"stats,omitempty" doc:"answer"`
	Search      *event.WebSearch    `json:"search,omitempty" doc:"answer: the web search it was given"`
	Links       []event.AnswerLink  `json:"links,omitempty" doc:"answer: its stretches that are close to a passage of its files or web pages"`
	Partial     bool                `json:"partial,omitempty" doc:"the answer was cut off by a stop or a failure"`
	Failed      bool                `json:"failed,omitempty"`

	TokensBefore int    `json:"tokensBefore,omitempty" doc:"summary"`
	TokensAfter  int    `json:"tokensAfter,omitempty" doc:"summary"`
	FirstKeptSeq int64  `json:"firstKeptSeq,omitempty" doc:"summary: the first message it did not summarise"`
	Focus        string `json:"focus,omitempty" doc:"summary: the focus it was asked for"`

	CompactState string          `json:"compactState,omitempty" enum:"pending,done,failed,skipped" doc:"compact"`
	Error        *event.RunError `json:"error,omitempty" doc:"compact: why it failed"`
}

// summaryStats is a summary row's stats: what its compaction saved and where the kept part starts.
type summaryStats struct {
	TokensBefore int    `json:"tokensBefore"`
	TokensAfter  int    `json:"tokensAfter"`
	FirstKeptSeq int64  `json:"firstKeptSeq"`
	Focus        string `json:"focus"`
}

// compactStats is a compact row's stats: how its request stands.
type compactStats struct {
	State string          `json:"state"`
	Error *event.RunError `json:"error"`
}

// CompactChat is a request to summarise a chat now.
type CompactChat struct {
	ID    string `path:"id"`
	Focus string `json:"focus,omitempty" doc:"what the summary should keep; at most 1,000 characters"`
}

type ContextParts struct {
	System       int `json:"system"`
	Messages     int `json:"messages" doc:"the summary of earlier messages included"`
	MessageCount int `json:"messageCount"`
	Search       int `json:"search"`
	Files        int `json:"files"`
}

type ContextUse struct {
	Used  int          `json:"used"`
	Size  int          `json:"size" doc:"0 when the chat's model is not installed"`
	Parts ContextParts `json:"parts" doc:"may sum to a little more or less than used: used is the estimate"`
}

// ChatContextBody documents chat.context's data (event.ChatContext) with the transcript's ContextParts schema.
type ChatContextBody struct {
	ChatID string       `json:"chatId"`
	Used   int          `json:"used"`
	Size   int          `json:"size" doc:"0 when the chat's model is not installed"`
	Parts  ContextParts `json:"parts"`
}

type Transcript struct {
	Seq       int64            `json:"seq"`
	Items     []TranscriptItem `json:"items"`
	Runs      []RunSnapshot    `json:"runs"`
	ActiveRun *RunSnapshot     `json:"activeRun,omitempty"`
	Context   ContextUse       `json:"context"`
}

type UpdateChat struct {
	ID      string             `path:"id"`
	Title   *string            `json:"title,omitempty"`
	Model   *string            `json:"model,omitempty"`
	Options *event.ChatOptions `json:"options,omitempty" doc:"the full set; the same set again writes nothing"`

	Pinned    *bool   `json:"pinned,omitempty"`
	Archived  *bool   `json:"archived,omitempty"`
	ProjectID *string `json:"projectId,omitempty" doc:"empty = out of its project"`
	Temporary *bool   `json:"temporary,omitempty" doc:"only false: keep a temporary chat"`
}

var errBadFormat = &Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "format: md or json"}

// exportJSON is the chat as ExportedChat, indented. It leaves out the active run and the context use: they say how
// things are now, not what was said.
func exportJSON(ctx context.Context, svc *chats.Service, id string) ([]byte, error) {
	c, _, err := svc.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	msgs, runs, seq, err := svc.Transcript(ctx, id)
	if err != nil {
		return nil, err
	}
	t, err := transcript(msgs, runs, seq)
	if err != nil {
		return nil, err
	}
	chat := chatBody(seq, c).Chat
	chat.ActiveRun = nil
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false) // a file to read, not a web page: "<" stays "<"
	enc.SetIndent("", "  ")
	err = enc.Encode(ExportedChat{Version: 1, Chat: chat, Items: t.Items, Runs: t.Runs})
	return b.Bytes(), err
}

// runRoutes are the run and chat endpoints. Without a database each one answers 503, instead of not existing.
func runRoutes(svc *chats.Service, engine *run.Engine) []Route {
	ready := func() error {
		if svc == nil || engine == nil {
			return event.ErrUnavailable
		}
		return nil
	}

	return []Route{
		JSON(http.MethodPost, "/api/runs", UI, "startRun", "Send a message: to a new chat, or to a chat by id",
			func(ctx context.Context, in StartRun) (RunRef, error) {
				if err := ready(); err != nil {
					return RunRef{}, err
				}
				ref, err := svc.Send(ctx, chats.SendInput{RequestID: in.RequestID, ChatID: in.ChatID, Model: in.Model,
					Text: in.Text, Replace: in.Replace == "last", ReplaceFrom: in.ReplaceFrom, Quotes: in.Quotes, Attachments: in.Attachments, Options: in.Options,
					Search: in.Search, ProjectID: in.ProjectID, Temporary: in.Temporary})
				return RunRef{RunID: ref.RunID, ChatID: ref.ChatID, Seq: ref.Seq}, err
			}).
			WithStatus(http.StatusAccepted).
			WithErrors("invalid_request", "bad_request", "chat_not_found", "run_not_found", "model_not_found",
				"no_chat_model", "chat_busy", "attachment_not_found", "model_no_vision", "project_not_found",
				"chat_unavailable"),
		JSON(http.MethodGet, "/api/runs/{id}", UI, "getRun", "One run's state",
			func(ctx context.Context, in RunPath) (RunSnapshot, error) {
				if err := ready(); err != nil {
					return RunSnapshot{}, err
				}
				row, seq, err := svc.Run(ctx, in.ID)
				return runSnapshot(row, seq), err
			}).
			WithErrors("run_not_found", "chat_unavailable"),
		JSON(http.MethodPost, "/api/runs/{id}/stop", UI, "stopRun", "Stop a run, keeping the answer so far",
			func(ctx context.Context, in RunPath) (NoContent, error) {
				if err := ready(); err != nil {
					return NoContent{}, err
				}
				return NoContent{}, engine.Stop(ctx, in.ID)
			}).
			WithErrors("run_not_found", "chat_unavailable"),
		JSON(http.MethodPost, "/api/runs/{id}/resume", UI, "resumeRun", "Continue a run that a restart cut off",
			func(ctx context.Context, in RunPath) (NoContent, error) {
				if err := ready(); err != nil {
					return NoContent{}, err
				}
				return NoContent{}, engine.Resume(ctx, in.ID)
			}).
			WithErrors("run_not_found", "run_not_interrupted", "chat_unavailable"),

		JSON(http.MethodPost, "/api/chats/{id}/rewind", UI, "rewindChat",
			"Go back to a run: retract it and every later run, and answer its first input",
			func(ctx context.Context, in RewindChat) (Rewound, error) {
				if err := ready(); err != nil {
					return Rewound{}, err
				}
				r, err := engine.Rewind(ctx, in.ID, in.RunID)
				return Rewound{Seq: r.Seq, Text: r.Text, Quotes: r.Quotes, Attachments: r.Attachments}, err
			}).
			WithErrors("invalid_request", "bad_request", "chat_not_found", "run_not_found", "chat_busy",
				"chat_unavailable"),
		JSON(http.MethodPost, "/api/chats/{id}/compact", UI, "compactChat",
			"Summarise the chat's earlier messages now, keeping the last two turns",
			func(ctx context.Context, in CompactChat) (RunRef, error) {
				if err := ready(); err != nil {
					return RunRef{}, err
				}
				ref, err := engine.Compact(ctx, in.ID, in.Focus)
				return RunRef{RunID: ref.RunID, ChatID: ref.ChatID, Seq: ref.Seq}, err
			}).
			WithStatus(http.StatusAccepted).
			WithErrors("invalid_request", "bad_request", "chat_not_found", "compact_pending", "nothing_to_compact",
				"chat_unavailable"),
		JSON(http.MethodPost, "/api/chats/{id}/branch", UI, "branchChat",
			"Branch the chat from a finished answer: a new chat with the conversation up to it",
			func(ctx context.Context, in BranchChat) (Branched, error) {
				if err := ready(); err != nil {
					return Branched{}, err
				}
				id, seq, err := svc.Branch(ctx, in.ID, in.Seq)
				return Branched{ChatID: id, Seq: seq}, err
			}).
			WithStatus(http.StatusCreated).
			WithErrors("invalid_request", "bad_request", "chat_not_found", "chat_unavailable"),
		JSON(http.MethodGet, "/api/chats", UI, "listChats",
			"List the chats, most recently updated first; with q, the ones that match it",
			func(ctx context.Context, in ListChatsQuery) (ChatList, error) {
				if err := ready(); err != nil {
					return ChatList{}, err
				}
				if strings.TrimSpace(in.Q) != "" {
					return searchChats(ctx, svc, in.Q)
				}
				rows, seq, err := svc.List(ctx)
				if err != nil {
					return ChatList{}, err
				}
				items := make([]ChatItem, 0, len(rows))
				for _, c := range rows {
					items = append(items, chatItem(c))
				}
				return ChatList{Seq: seq, Chats: items}, nil
			}).
			WithErrors("chat_unavailable"),
		JSON(http.MethodGet, "/api/chats/{id}", UI, "getChat", "One chat",
			func(ctx context.Context, in ChatPath) (ChatBody, error) {
				if err := ready(); err != nil {
					return ChatBody{}, err
				}
				c, seq, err := svc.Get(ctx, in.ID)
				return chatBody(seq, c), err
			}).
			WithErrors("chat_not_found", "chat_unavailable"),
		Raw(http.MethodGet, "/api/chats/{id}/export", UI, "exportChat", "A chat as Markdown, or with format=json as JSON",
			func(w http.ResponseWriter, r *http.Request) {
				if err := ready(); err != nil {
					writeError(w, r, err)
					return
				}
				format := "md"
				if q := r.URL.Query(); q.Has("format") {
					format = q.Get("format")
				}
				var body []byte
				var contentType string
				var err error
				switch format {
				case "md":
					var text string
					text, err = svc.Export(r.Context(), r.PathValue("id"))
					body, contentType = []byte(text), "text/markdown; charset=utf-8"
				case "json":
					body, err = exportJSON(r.Context(), svc, r.PathValue("id"))
					contentType = "application/json"
				default:
					err = errBadFormat
				}
				if err != nil {
					writeError(w, r, err)
					return
				}
				w.Header().Set("Content-Type", contentType)
				_, _ = w.Write(body)
			}).
			WithDoc(reflect.TypeFor[ExportChatQuery](), reflect.TypeFor[string](), "text/markdown").
			WithErrors("bad_request", "chat_not_found", "chat_unavailable"),
		JSON(http.MethodGet, "/api/chats/{id}/messages", UI, "getTranscript", "A chat's messages and runs, oldest first",
			func(ctx context.Context, in ChatPath) (Transcript, error) {
				if err := ready(); err != nil {
					return Transcript{}, err
				}
				msgs, runs, seq, err := svc.Transcript(ctx, in.ID)
				if err != nil {
					return Transcript{}, err
				}
				out, err := transcript(msgs, runs, seq)
				if err != nil {
					return Transcript{}, err
				}
				use, err := svc.Context(ctx, in.ID)
				if err != nil {
					return Transcript{}, err
				}
				out.Context = ContextUse{Used: use.Used, Size: use.Size, Parts: ContextParts{
					System: use.Parts.System, Messages: use.Parts.Messages, MessageCount: use.Parts.MessageCount,
					Search: use.Parts.Search, Files: use.Parts.Files,
				}}
				return out, nil
			}).
			WithErrors("chat_not_found", "chat_unavailable"),
		JSON(http.MethodPatch, "/api/chats/{id}", UI, "updateChat", "Rename a chat, change its model or options, pin or archive it, move it to a project, keep a temporary one",
			func(ctx context.Context, in UpdateChat) (ChatBody, error) {
				if err := ready(); err != nil {
					return ChatBody{}, err
				}
				c, seq, err := svc.Update(ctx, in.ID, chats.ChatChange{Title: in.Title, Model: in.Model, Options: in.Options,
					Pinned: in.Pinned, Archived: in.Archived, ProjectID: in.ProjectID, Temporary: in.Temporary})
				return chatBody(seq, c), err
			}).
			WithErrors("invalid_request", "bad_request", "chat_not_found", "model_not_found", "project_not_found",
				"chat_unavailable"),
		JSON(http.MethodDelete, "/api/chats/temporary", UI, "deleteTemporaryChats",
			"Delete every temporary chat, stopping their answers first",
			func(ctx context.Context, _ struct{}) (NoContent, error) {
				if err := ready(); err != nil {
					return NoContent{}, err
				}
				return NoContent{}, svc.DeleteTemporary(ctx, "")
			}).
			WithErrors("chat_unavailable"),
		JSON(http.MethodDelete, "/api/chats/{id}", UI, "deleteChat", "Delete a chat, stopping its answer first",
			func(ctx context.Context, in ChatPath) (NoContent, error) {
				if err := ready(); err != nil {
					return NoContent{}, err
				}
				return NoContent{}, svc.Delete(ctx, in.ID)
			}).
			WithErrors("chat_not_found", "chat_unavailable"),
	}
}

func runSnapshot(r store.RunRow, seq int64) RunSnapshot {
	s := RunSnapshot{ID: r.ID, ChatID: r.ChatID, State: r.State, Profile: r.Profile, Model: r.Model, Seq: seq}
	if r.ErrorCode != "" {
		s.Error = &event.RunError{Code: r.ErrorCode, Message: r.ErrorMessage}
	}
	if r.Action == "compact" {
		s.Action = "compact"
	}
	return s
}

func searchChats(ctx context.Context, svc *chats.Service, q string) (ChatList, error) {
	hits, seq, err := svc.Search(ctx, q)
	if err != nil {
		return ChatList{}, err
	}
	items := make([]ChatItem, 0, len(hits))
	for _, h := range hits {
		item := chatItem(h.Chat)
		for _, p := range h.Snippet {
			item.Snippet = append(item.Snippet, SnippetPart{Text: p.Text, Match: p.Match})
		}
		items = append(items, item)
	}
	return ChatList{Seq: seq, Chats: items}, nil
}

// chatBody is the one-chat answer; unlike list items it carries the chat's options.
func chatBody(seq int64, c store.ChatRow) ChatBody {
	item := chatItem(c)
	item.Options = &c.Options
	return ChatBody{Seq: seq, Chat: item}
}

func chatItem(c store.ChatRow) ChatItem {
	item := ChatItem{ID: c.ID, Title: c.Title, TitleSource: c.TitleSource, Model: c.Model, UpdatedAt: c.UpdatedAt,
		PinnedAt: c.PinnedAt, ArchivedAt: c.ArchivedAt, ProjectID: c.ProjectID, Temporary: c.Temporary}
	if c.ActiveRun != "" {
		item.ActiveRun = &ActiveRun{ID: c.ActiveRun, State: c.ActiveState}
	}
	if c.BranchedFrom != "" {
		item.BranchedFrom = &BranchedFrom{ChatID: c.BranchedFrom, Title: c.BranchedFromTitle}
	}
	return item
}

func isOpen(state string) bool {
	return state == string(run.Queued) || state == string(run.Running) || state == string(run.Interrupted)
}

// transcript turns the views' rows into the wire shape; retracted messages are left out.
func transcript(msgs []store.MessageRow, runs []store.RunRow, seq int64) (Transcript, error) {
	out := Transcript{Seq: seq, Items: []TranscriptItem{}, Runs: make([]RunSnapshot, 0, len(runs))}
	for _, m := range msgs {
		if m.Retracted {
			continue
		}
		var parts []event.MessagePart
		if err := json.Unmarshal(m.Parts, &parts); err != nil {
			return Transcript{}, fmt.Errorf("message %d: %w", m.Seq, err)
		}
		item := TranscriptItem{Seq: m.Seq, RunID: m.RunID, Time: m.CreatedAt}
		switch m.Role {
		case "user":
			item.Kind, item.Text, item.Quotes = "input", textOf(parts), event.QuotesOf(parts)
			item.Attachments = event.AttachmentsOf(parts)
		case "summary":
			var stats summaryStats
			if err := json.Unmarshal(m.Stats, &stats); err != nil {
				return Transcript{}, fmt.Errorf("message %d stats: %w", m.Seq, err)
			}
			item.Kind, item.Text = "summary", textOf(parts)
			item.TokensBefore, item.TokensAfter, item.FirstKeptSeq = stats.TokensBefore, stats.TokensAfter, stats.FirstKeptSeq
			item.Focus = stats.Focus
		case "compact":
			var stats compactStats
			if err := json.Unmarshal(m.Stats, &stats); err != nil {
				return Transcript{}, fmt.Errorf("message %d stats: %w", m.Seq, err)
			}
			item.Kind, item.Text, item.CompactState = "compact", textOf(parts), stats.State
			if stats.State == "failed" {
				item.Error = stats.Error
			}
		case "assistant":
			var stats event.MessageStats
			if err := json.Unmarshal(m.Stats, &stats); err != nil {
				return Transcript{}, fmt.Errorf("message %d stats: %w", m.Seq, err)
			}
			item.Kind, item.Stats, item.Partial, item.Failed = "answer", &stats, m.Partial, m.Failed
			item.Search, item.Parts = splitSearch(parts)
			if m.Links != nil {
				if err := json.Unmarshal(m.Links, &item.Links); err != nil {
					return Transcript{}, fmt.Errorf("message %d links: %w", m.Seq, err)
				}
			}
		default:
			continue
		}
		out.Items = append(out.Items, item)
	}
	for _, r := range runs {
		snap := runSnapshot(r, seq)
		out.Runs = append(out.Runs, snap)
		if isOpen(r.State) {
			out.ActiveRun = &snap
		}
	}
	return out, nil
}

// splitSearch takes an answer's first search part out of its parts: its outcome, and the other parts in order.
func splitSearch(parts []event.MessagePart) (*event.WebSearch, []event.MessagePart) {
	for i, p := range parts {
		if p.Kind == "search" {
			return p.Search, append(slices.Clip(parts[:i]), parts[i+1:]...)
		}
	}
	return nil, parts
}

func textOf(parts []event.MessagePart) string {
	text := ""
	for _, p := range parts {
		if p.Kind == "text" {
			text += p.Text
		}
	}
	return text
}
