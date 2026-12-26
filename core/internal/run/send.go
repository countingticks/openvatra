package run

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/countingticks/openvatra/core/internal/budget"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/store"
)

// CheckSpec is s with the default profile and its quotes trimmed, or ErrBadInput or ErrBadTemporary when s can't be
// sent whatever the chat holds. It reads no store; Start calls it first.
func (e *Engine) CheckSpec(s Spec) (Spec, error) {
	if s.Temporary && (s.ChatID != "" || s.ProjectID != "") {
		return Spec{}, ErrBadTemporary
	}
	if s.Profile == "" {
		s.Profile = DefaultProfile
	}
	quotesBad, replied := false, false
	if len(s.Quotes) > 0 {
		trimmed := make([]event.Quote, len(s.Quotes))
		for i, q := range s.Quotes {
			trimmed[i] = event.Quote{Text: strings.TrimSpace(q.Text), Reply: strings.TrimSpace(q.Reply)}
			n := utf8.RuneCountInString(trimmed[i].Text)
			quotesBad = quotesBad || n < 1 || n > maxQuoteRunes || utf8.RuneCountInString(trimmed[i].Reply) > maxReplyRunes
			replied = replied || trimmed[i].Reply != ""
		}
		s.Quotes = trimmed
	}
	// The text may be blank only when a quote has a reply or there are attachments.
	blank := strings.TrimSpace(s.Text) == ""
	files := len(s.Attachments) > 0
	bad := (blank && !replied && !files) || utf8.RuneCountInString(s.Text) > maxInputRunes || quotesBad ||
		!validIDs(s.Attachments) || (files && e.c.Files == nil)
	if s.Replace {
		// The text is optional: without it the last turn's inputs are sent again as they were, with no quotes.
		bad = (s.Text != "" && (blank || utf8.RuneCountInString(s.Text) > maxInputRunes)) || s.ChatID == "" ||
			(s.Text == "" && (len(s.Quotes) > 0 || files)) || quotesBad || !validIDs(s.Attachments) ||
			(files && e.c.Files == nil)
	}
	if s.ReplaceFrom != "" {
		bad = bad || s.ChatID == "" || s.Replace
	}
	bad = bad || (s.Search != "" && s.Search != "always") || (s.ProjectID != "" && s.ChatID != "")
	if s.RequestID == "" || bad || (s.ChatID == "" && s.Model == "") {
		return Spec{}, ErrBadInput
	}
	if _, ok := e.c.Profiles.Get(s.Profile); !ok {
		return Spec{}, ErrBadInput
	}
	return s, nil
}

// Start sends a user's input: to a new chat, a new run of an existing chat, or the chat's active run. A model change
// (Spec.Model or Spec.Fallback) is appended with the send, in the same transaction, once every check passed.
func (e *Engine) Start(ctx context.Context, s Spec) (Ref, error) {
	s, err := e.CheckSpec(s)
	if err != nil {
		return Ref{}, err
	}
	ref, appended, err := e.start(ctx, s)
	if appended {
		e.PublishContext(ctx, ref.ChatID)
	}
	return ref, err
}

// start is Start under mu; appended is true when it appended the send (not when the request was already sent).
func (e *Engine) start(ctx context.Context, s Spec) (ref Ref, appended bool, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if ref, ok, err := e.c.Views.Request(ctx, s.RequestID); err != nil {
		return Ref{}, false, err
	} else if ok {
		row, _, err := e.c.Views.Run(ctx, ref.RunID)
		if err != nil {
			return Ref{}, false, err
		}
		return Ref{RunID: ref.RunID, ChatID: ref.ChatID, Seq: row.LastSeq}, false, nil
	}
	ref, err = e.appendSendLocked(ctx, s)
	return ref, err == nil, err
}

// appendSendLocked appends s as a new chat, a new run, a replacement or an input to the active run. The caller
// holds mu.
func (e *Engine) appendSendLocked(ctx context.Context, s Spec) (Ref, error) {
	var err error
	chatID, model := s.ChatID, s.Model
	var sent []event.Attachment
	// The chat's events appended before the run's: a new chat's first events, or an existing chat's way out of the
	// archive and model change.
	var head []event.Payload
	if chatID == "" {
		chatID = store.NewID()
		if sent, err = e.checkFiles(ctx, chatID, s.Attachments); err != nil {
			return Ref{}, err
		}
		if err := e.checkVision(ctx, model, sent); err != nil {
			return Ref{}, err
		}
		head = []event.Payload{event.ChatCreated{Model: model, Profile: s.Profile, Temporary: s.Temporary},
			event.ChatModel{Model: model}}
		if s.Options != nil && !s.Options.Equal(event.DefaultChatOptions()) {
			head = append(head, *s.Options)
		}
		if s.ProjectID != "" {
			head = append(head, event.ChatProject{ProjectID: s.ProjectID})
		}
	} else {
		chat, err := e.chatLocked(ctx, chatID)
		if err != nil {
			return Ref{}, err
		}
		model, head = sendModel(chat, s)
		if chat.ArchivedAt != 0 {
			head = append([]event.Payload{event.ChatArchived{}}, head...)
		}
		if s.Replace {
			return e.replaceLocked(ctx, chat, s, model, head)
		}
		if s.ReplaceFrom != "" {
			return e.replaceFromLocked(ctx, chat, s, model, head)
		}
		if sent, err = e.checkFiles(ctx, chatID, s.Attachments); err != nil {
			return Ref{}, err
		}
		// An input to an active run is answered by that run, on the chat's model before any change.
		seer := model
		if chat.ActiveRun != "" {
			seer = chat.Model
		}
		if err := e.checkVision(ctx, seer, sent); err != nil {
			return Ref{}, err
		}
		if chat.ActiveRun != "" {
			return e.sendLocked(ctx, chat, s, sent, head)
		}
	}

	runID := store.NewID()
	events, err := e.appendBatches(ctx,
		store.Batch{Stream: "chat:" + chatID, Payloads: head},
		store.Batch{Stream: "run:" + runID, Payloads: []event.Payload{
			event.RunQueued{ChatID: chatID, Profile: s.Profile, Model: model, Origin: "user", RequestID: s.RequestID},
			event.InputReceived{ChatID: chatID, Text: s.Text, Quotes: s.Quotes, Attachments: sent, RequestID: s.RequestID,
				Search: s.Search}}})
	if err != nil {
		return Ref{}, err
	}
	e.claimFiles(ctx, runID, chatID, s.Attachments)
	e.log.Info("run queued", "run", runID, "chat", chatID)
	e.startLocked(runID)
	return Ref{RunID: runID, ChatID: chatID, Seq: events[len(events)-1].Seq}, nil
}

// sendModel is the model a send to an existing chat asks with and, when it differs from the chat's, the chat.model to
// append with the send: Spec.Model when set, else Spec.Fallback while the chat has no active run (decision 22).
func sendModel(chat store.ChatRow, s Spec) (string, []event.Payload) {
	to := s.Model
	if to == "" && chat.ActiveRun == "" {
		to = s.Fallback
	}
	if to == "" || to == chat.Model {
		return chat.Model, nil
	}
	return to, []event.Payload{event.ChatModel{Model: to}}
}

// appendBatches appends batches, in order, in one transaction; an empty batch appends nothing.
func (e *Engine) appendBatches(ctx context.Context, batches ...store.Batch) ([]event.Event, error) {
	return e.c.Writer.AppendStreams(ctx, func(int64) ([]store.Batch, error) { return batches, nil })
}

// Compact asks for the chat's earlier messages to be summarised, everything before the last two turns, with an
// optional focus. A run that is queued or answering takes the request in its inbox, after the inputs before it; a
// cut-off run is finished stopped first; otherwise a compact-only run starts.
func (e *Engine) Compact(ctx context.Context, chatID, focus string) (Ref, error) {
	focus = strings.TrimSpace(focus)
	if utf8.RuneCountInString(focus) > maxFocusRunes {
		return Ref{}, ErrBadFocus
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	chat, err := e.chatLocked(ctx, chatID)
	if err != nil {
		return Ref{}, err
	}
	busy := chat.ActiveRun != "" && (chat.ActiveState == string(Queued) || chat.ActiveState == string(Running))
	if busy {
		st, err := e.catchUp(ctx, State{}, chat.ActiveRun)
		if err != nil {
			return Ref{}, err
		}
		for _, it := range st.Inbox {
			if it.Kind == CompactItem {
				return Ref{}, ErrCompactPending
			}
		}
	}
	in, err := e.input(ctx, State{ChatID: chatID, Model: chat.Model}, "")
	if err != nil {
		return Ref{}, err
	}
	if _, ok := budget.NowCut(in.Messages); !ok {
		return Ref{}, ErrNothingToCompact
	}
	request := event.CompactRequested{ChatID: chatID, Focus: focus}
	if busy {
		// The run's worker reads the request after the answer it is writing (decision 47).
		events, err := e.c.Log.Append(ctx, "run:"+chat.ActiveRun, request)
		if err != nil {
			return Ref{}, err
		}
		e.log.Info("compact requested", "run", chat.ActiveRun, "chat", chatID)
		return Ref{RunID: chat.ActiveRun, ChatID: chatID, Seq: events[0].Seq}, nil
	}
	// The cut-off answer keeps its text and is never answered again (decision 48): it finishes stopped in the same
	// transaction as the compact run, so neither is stored without the other.
	var cutOff store.Batch
	if chat.ActiveRun != "" && chat.ActiveState == string(Interrupted) {
		cutOff = store.Batch{Stream: "run:" + chat.ActiveRun,
			Payloads: []event.Payload{event.RunFinished{ChatID: chatID, State: string(Stopped)}}}
	}
	runID := store.NewID()
	events, err := e.appendBatches(ctx, cutOff, store.Batch{Stream: "run:" + runID, Payloads: []event.Payload{
		event.RunQueued{ChatID: chatID, Profile: chat.Profile, Model: chat.Model, Origin: "user", Action: "compact",
			RequestID: "compact:" + runID}, request}})
	if err != nil {
		return Ref{}, err
	}
	if cutOff.Payloads != nil {
		e.log.Info("run finished", "run", chat.ActiveRun, "chat", chatID, "state", Stopped)
	}
	e.log.Info("run queued to compact", "run", runID, "chat", chatID)
	e.startLocked(runID)
	return Ref{RunID: runID, ChatID: chatID, Seq: events[len(events)-2].Seq}, nil
}

// replaceLocked retracts the chat's last turn and starts a run on model with that turn's inputs, the last one replaced
// by s.Text when set (regenerate, retry and edit). head (leaving the archive,
// a model change) is appended before the retraction. The caller holds mu.
func (e *Engine) replaceLocked(ctx context.Context, chat store.ChatRow, s Spec, model string,
	head []event.Payload) (Ref, error) {
	sent, err := e.checkFiles(ctx, chat.ID, s.Attachments)
	if err != nil {
		return Ref{}, err
	}
	// The inputs the run will send: the target's, the last replaced by the new one when s.Text is set. A new one asks for
	// a search only as s does; without it, s can add the search to the last one.
	resend := func(inputs []userInput) []userInput {
		inputs = slices.Clone(inputs)
		last := len(inputs) - 1
		if s.Text != "" {
			inputs[last] = userInput{Text: s.Text, Quotes: s.Quotes, Attachments: sent, Search: s.Search}
		} else if s.Search != "" {
			inputs[last].Search = s.Search
		}
		return inputs
	}
	r, retracted, err := e.retractFrom(ctx, chat, "", func(inputs []userInput) error {
		var files [][]event.Attachment
		for _, in := range resend(inputs) {
			files = append(files, in.Attachments)
		}
		return e.checkVision(ctx, model, files...)
	})
	if err != nil {
		return Ref{}, err
	}
	inputs := resend(r.Inputs)

	runID := store.NewID()
	payloads := []event.Payload{
		event.RunQueued{ChatID: chat.ID, Profile: s.Profile, Model: model, Origin: "user", RequestID: s.RequestID},
	}
	for i, in := range inputs {
		req := s.RequestID
		if i > 0 {
			req = fmt.Sprintf("%s:%d", s.RequestID, i+1)
		}
		payloads = append(payloads, event.InputReceived{ChatID: chat.ID, Text: in.Text, Quotes: in.Quotes,
			Attachments: in.Attachments, RequestID: req, Search: in.Search})
	}
	events, err := e.appendBatches(ctx, store.Batch{Stream: "chat:" + chat.ID, Payloads: append(head, retracted...)},
		store.Batch{Stream: "run:" + runID, Payloads: payloads})
	if err != nil {
		return Ref{}, err
	}
	e.claimFiles(ctx, runID, chat.ID, s.Attachments)
	e.log.Info("run queued to replace the last turn", "run", runID, "chat", chat.ID, "retracted", r.Runs)
	e.startLocked(runID)
	return Ref{RunID: runID, ChatID: chat.ID, Seq: events[len(events)-1].Seq}, nil
}

// replaceFromLocked retracts s.ReplaceFrom and every later run, then sends s.Text alone as a new run on model. head
// (leaving the archive, a model change) is appended before the retraction. The caller holds mu.
func (e *Engine) replaceFromLocked(ctx context.Context, chat store.ChatRow, s Spec, model string,
	head []event.Payload) (Ref, error) {
	sent, err := e.checkFiles(ctx, chat.ID, s.Attachments)
	if err != nil {
		return Ref{}, err
	}
	if err := e.checkVision(ctx, model, sent); err != nil {
		return Ref{}, err
	}
	r, retracted, err := e.retractFrom(ctx, chat, s.ReplaceFrom, nil)
	if err != nil {
		return Ref{}, err
	}
	runID := store.NewID()
	events, err := e.appendBatches(ctx, store.Batch{Stream: "chat:" + chat.ID, Payloads: append(head, retracted...)},
		store.Batch{Stream: "run:" + runID, Payloads: []event.Payload{
			event.RunQueued{ChatID: chat.ID, Profile: s.Profile, Model: model, Origin: "user", RequestID: s.RequestID},
			event.InputReceived{ChatID: chat.ID, Text: s.Text, Quotes: s.Quotes, Attachments: sent, RequestID: s.RequestID,
				Search: s.Search}}})
	if err != nil {
		return Ref{}, err
	}
	e.claimFiles(ctx, runID, chat.ID, s.Attachments)
	e.log.Info("run queued to replace from a run", "run", runID, "chat", chat.ID, "from", s.ReplaceFrom, "retracted", r.Runs)
	e.startLocked(runID)
	return Ref{RunID: runID, ChatID: chat.ID, Seq: events[len(events)-1].Seq}, nil
}

// Rewound is a rewind's result: the last turn.retracted's seq and the rewound run's first input.
type Rewound struct {
	Seq         int64
	Text        string
	Quotes      []event.Quote      // nil = none
	Attachments []event.Attachment // nil = none
}

// Rewind retracts runID and every later run of the chat that still has a message.
func (e *Engine) Rewind(ctx context.Context, chatID, runID string) (Rewound, error) {
	if runID == "" {
		return Rewound{}, ErrBadInput
	}
	r, err := e.rewind(ctx, chatID, runID)
	if err == nil {
		e.PublishContext(ctx, chatID)
	}
	return r, err
}

// rewind is Rewind under mu.
func (e *Engine) rewind(ctx context.Context, chatID, runID string) (Rewound, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	chat, err := e.chatLocked(ctx, chatID)
	if err != nil {
		return Rewound{}, err
	}
	r, retracted, err := e.retractFrom(ctx, chat, runID, nil)
	if err != nil {
		return Rewound{}, err
	}
	events, err := e.c.Log.Append(ctx, "chat:"+chat.ID, retracted...)
	if err != nil {
		return Rewound{}, err
	}
	e.log.Info("chat rewound", "chat", chat.ID, "run", runID, "retracted", r.Runs)
	return Rewound{Seq: events[len(events)-1].Seq, Text: r.Inputs[0].Text, Quotes: r.Inputs[0].Quotes,
		Attachments: r.Inputs[0].Attachments}, nil
}

type userInput struct {
	Text        string
	Quotes      []event.Quote
	Attachments []event.Attachment
	Search      string
}

// retraction is what retractFrom found: Runs is how many runs it retracts, Inputs the first retracted run's user
// rows' text and quotes, by seq.
type retraction struct {
	Runs   int
	Inputs []userInput
}

// retractFrom retracts runID and every later run of chat that still has a message; runID "" means only the last
// run with an input left (a compact-only run has none, so Replace skips it). check, when not nil, is called with the
// target's inputs after they are read; its error is returned as is. It returns the turn.retracted payloads for the
// caller to append on the chat's stream; it appends nothing. The caller holds mu.
func (e *Engine) retractFrom(ctx context.Context, chat store.ChatRow, runID string,
	check func([]userInput) error) (retraction, []event.Payload, error) {
	if chat.ActiveRun != "" {
		return retraction{}, nil, ErrChatBusy
	}
	msgs, runs, _, err := e.c.Views.Transcript(ctx, chat.ID)
	if err != nil {
		return retraction{}, nil, err
	}
	// A run has a message when one of its rows is not retracted, and an input when one of those is a user row.
	has, hasInput := map[string]bool{}, map[string]bool{}
	for _, m := range msgs {
		if !m.Retracted {
			has[m.RunID] = true
			hasInput[m.RunID] = hasInput[m.RunID] || m.Role == "user"
		}
	}
	from := -1
	for i := len(runs) - 1; i >= 0; i-- {
		if runID == "" {
			if hasInput[runs[i].ID] {
				from = i
				break
			}
			continue
		}
		if !has[runs[i].ID] {
			continue
		}
		if runs[i].ID == runID {
			from = i
			break
		}
	}
	if from < 0 {
		if runID == "" {
			return retraction{}, nil, ErrBadInput
		}
		return retraction{}, nil, ErrRunNotFound
	}
	// The target's inputs are its user rows, by seq.
	asked, err := e.askedSearches(ctx, runs[from].ID)
	if err != nil {
		return retraction{}, nil, err
	}
	var inputs []userInput
	for _, m := range msgs {
		if m.RunID != runs[from].ID || m.Retracted || m.Role != "user" {
			continue
		}
		var parts []event.MessagePart
		if err := json.Unmarshal(m.Parts, &parts); err != nil {
			return retraction{}, nil, fmt.Errorf("message %d: %w", m.Seq, err)
		}
		inputs = append(inputs, userInput{Text: textOf(parts), Quotes: event.QuotesOf(parts),
			Attachments: event.AttachmentsOf(parts), Search: asked[m.Seq]})
	}
	if len(inputs) == 0 {
		return retraction{}, nil, ErrBadInput
	}
	if check != nil {
		if err := check(inputs); err != nil {
			return retraction{}, nil, err
		}
	}
	var payloads []event.Payload
	for _, r := range runs[from:] {
		if has[r.ID] && (runID != "" || r.ID == runs[from].ID) {
			payloads = append(payloads, event.TurnRetracted{RunID: r.ID})
		}
	}
	return retraction{Runs: len(payloads), Inputs: inputs}, payloads, nil
}

// askedSearches is the search of the run's inputs that have one, by the input.received seq, which is its message
// row's: the rows don't hold it.
func (e *Engine) askedSearches(ctx context.Context, runID string) (map[int64]string, error) {
	f := event.Filter{Streams: []string{"run:" + runID}}
	asked := map[int64]string{}
	var after int64
	for {
		events, err := e.c.Log.Read(ctx, after, f, readPage)
		if err != nil {
			return nil, err
		}
		for _, ev := range events {
			after = ev.Seq
			if ev.Type != "input.received" {
				continue
			}
			var p event.InputReceived
			if json.Unmarshal(ev.Data, &p) == nil && p.Search != "" {
				asked[ev.Seq] = p.Search
			}
		}
		if len(events) < readPage {
			return asked, nil
		}
	}
}

// validIDs is true for at most maxAttachments ids, none empty, none twice.
func validIDs(ids []string) bool {
	if len(ids) > maxAttachments {
		return false
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

// checkFiles is Files.Check for ids; nothing to check gives nil. A send calls it before it appends anything.
func (e *Engine) checkFiles(ctx context.Context, chatID string, ids []string) ([]event.Attachment, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return e.c.Files.Check(ctx, chatID, ids)
}

// checkVision is ErrNoVision when inputs carry an image and model can't see. A model it can't look up passes: the
// run fails later, as without images. A send without images never looks the model up. The caller holds mu.
func (e *Engine) checkVision(ctx context.Context, model string, inputs ...[]event.Attachment) error {
	hasImage := false
	for _, in := range inputs {
		hasImage = hasImage || slices.ContainsFunc(in, func(a event.Attachment) bool { return a.Kind == "image" })
	}
	if !hasImage {
		return nil
	}
	m, err := e.c.Model(ctx, model)
	if err != nil || m.Vision {
		return nil
	}
	return ErrNoVision
}

// claimFiles moves a sent input's files under its chat. A failure is logged and the send stands: the files stay
// where Text still finds them.
func (e *Engine) claimFiles(ctx context.Context, runID, chatID string, ids []string) {
	if len(ids) == 0 {
		return
	}
	if err := e.c.Files.Claim(ctx, chatID, ids); err != nil {
		e.log.Warn("claim attachments", "run", runID, "chat", chatID, "error", err)
	}
}

// sendLocked adds an input to the chat's active run; a cut-off run is resumed by it. head (leaving the archive,
// a model change) is appended on the chat's stream in the same transaction; the run keeps its own model. The caller
// holds mu.
func (e *Engine) sendLocked(ctx context.Context, chat store.ChatRow, s Spec, sent []event.Attachment,
	head []event.Payload) (Ref, error) {
	payloads := []event.Payload{event.InputReceived{ChatID: chat.ID, Text: s.Text, Quotes: s.Quotes, Attachments: sent,
		RequestID: s.RequestID, Search: s.Search}}
	resume := chat.ActiveState == string(Interrupted)
	if resume {
		payloads = append(payloads, event.RunResumed{ChatID: chat.ID})
	}
	events, err := e.appendBatches(ctx, store.Batch{Stream: "chat:" + chat.ID, Payloads: head},
		store.Batch{Stream: "run:" + chat.ActiveRun, Payloads: payloads})
	if err != nil {
		return Ref{}, err
	}
	events = events[len(head):]
	e.claimFiles(ctx, chat.ActiveRun, chat.ID, s.Attachments)
	if resume {
		e.log.Info("run resumed by a new input", "run", chat.ActiveRun, "chat", chat.ID)
		e.startLocked(chat.ActiveRun)
	}
	return Ref{RunID: chat.ActiveRun, ChatID: chat.ID, Seq: events[0].Seq}, nil
}
