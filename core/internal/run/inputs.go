package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/countingticks/openvatra/core/internal/attachments"
	"github.com/countingticks/openvatra/core/internal/budget"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/store"
)

// missingFile is what the model reads for an attachment whose file is gone; the run goes on.
const missingFile = "(this file is no longer available)"

// catchUp folds the run's events after st.LastSeq, a page at a time.
func (e *Engine) catchUp(ctx context.Context, st State, runID string) (State, error) {
	f := event.Filter{Streams: []string{"run:" + runID}}
	for {
		events, err := e.c.Log.Read(ctx, st.LastSeq, f, readPage)
		if err != nil {
			return st, err
		}
		for _, ev := range events {
			st = Fold(st, ev)
		}
		if len(events) < readPage {
			return st, nil
		}
	}
}

// input is what the budget plans the chat's next prompt from: the latest summary and the conversation from its
// first kept message on (the messages before it are Earlier), up to and including the oldest input of st still
// unanswered (every input when st.ID is ""). FixedTokens is left 0 for the caller.
func (e *Engine) input(ctx context.Context, st State, system string) (budget.Input, error) {
	in := budget.Input{Model: st.Model, CacheKey: st.ChatID, Fixed: system}
	chat, _, err := e.c.Views.Chat(ctx, st.ChatID)
	if err != nil {
		return in, err
	}
	in.Private = chat.Temporary
	msgs, _, _, err := e.c.Views.Transcript(ctx, st.ChatID)
	if err != nil {
		return in, err
	}
	var latest *store.MessageRow
	for i, m := range msgs {
		// A retracted run's summary no longer applies; the one before it, if any, does.
		if m.Role == "summary" && !m.Retracted && (latest == nil || m.Seq > latest.Seq) {
			latest = &msgs[i]
		}
	}
	if latest != nil {
		sum, err := e.summary(*latest)
		if err != nil {
			return in, err
		}
		in.Summary = &sum
	}

	var rows []store.MessageRow
	for _, m := range Conversation(msgs, st.ID) {
		if m.Role != "summary" && m.Role != "compact" { // neither is a message the model sees
			rows = append(rows, m)
		}
	}
	if in.Summary != nil {
		for i, m := range rows {
			if m.Seq == in.Summary.FirstKeptSeq {
				for _, r := range rows[:i] {
					if r.Role != "user" && r.Role != "assistant" {
						continue
					}
					msg, err := message(r) // recall reads their text only, so their files stay unread
					if err != nil {
						return in, err
					}
					in.Earlier = append(in.Earlier, msg)
				}
				rows = rows[i:]
				break
			}
		}
	}
	for _, m := range rows {
		msg, err := message(m)
		if err != nil {
			return in, err
		}
		if m.Role == "user" && !m.Retracted {
			if msg.Files, msg.Images, err = e.files(ctx, msg.Parts); err != nil {
				return in, err
			}
		}
		in.Messages = append(in.Messages, msg)
		if m.Role == "assistant" && !m.Failed && !m.Retracted {
			if k, ok := known(m); ok {
				in.Known = k
			}
		}
	}
	return in, nil
}

// message is a row as the budget reads it, without its files.
func message(m store.MessageRow) (budget.Message, error) {
	var parts []event.MessagePart
	if err := json.Unmarshal(m.Parts, &parts); err != nil {
		return budget.Message{}, fmt.Errorf("message %d: %w", m.Seq, err)
	}
	return budget.Message{Seq: m.Seq, Role: m.Role, Parts: parts, Failed: m.Failed, Retracted: m.Retracted}, nil
}

// files reads the text attachments of a user message, a file that is gone sent as missingFile, and lists its
// images; their bytes are read by the provider when it sends them.
func (e *Engine) files(ctx context.Context, parts []event.MessagePart) ([]budget.File, []budget.Image, error) {
	var out []budget.File
	var images []budget.Image
	for _, a := range event.AttachmentsOf(parts) {
		if a.Kind == "image" {
			images = append(images, budget.Image{ID: a.ID, Name: a.Name})
			continue
		}
		if a.Kind != "text" {
			continue
		}
		file := budget.File{ID: a.ID, Name: a.Name, Text: missingFile, Gone: true}
		if e.c.Files != nil {
			text, err := e.c.Files.Text(ctx, a.ID)
			switch {
			case err == nil:
				file.Text, file.Gone = text, false
			case !errors.Is(err, attachments.ErrNotFound):
				return nil, nil, err
			}
		}
		out = append(out, file)
	}
	return out, images, nil
}

// summary reads a summary row: its parts hold the text, its stats the first kept message.
func (e *Engine) summary(row store.MessageRow) (budget.Summary, error) {
	var parts []event.MessagePart
	if err := json.Unmarshal(row.Parts, &parts); err != nil {
		return budget.Summary{}, fmt.Errorf("summary %d: %w", row.Seq, err)
	}
	var stats struct {
		FirstKeptSeq int64 `json:"firstKeptSeq"`
	}
	if err := json.Unmarshal(row.Stats, &stats); err != nil {
		return budget.Summary{}, fmt.Errorf("summary %d: %w", row.Seq, err)
	}
	return budget.Summary{Text: textOf(parts), FirstKeptSeq: stats.FirstKeptSeq, Seq: row.Seq}, nil
}

// known is the exact prompt size an answer reports, if it does, less its web results, recalled, file passages and
// project's passages blocks, which the next prompt doesn't send.
func known(m store.MessageRow) (budget.Known, bool) {
	var s event.MessageStats
	if len(m.Stats) == 0 || json.Unmarshal(m.Stats, &s) != nil || !s.Exact {
		return budget.Known{}, false
	}
	sent := s.SearchTokens + s.RecallTokens + s.FileTokens + s.ProjectTokens
	return budget.Known{PromptTokens: max(s.PromptTokens-sent, 0), Seq: m.Seq, Searched: s.SearchedFiles}, true
}

// Conversation puts msgs (by seq) in the order the model reads them, ending with the input runID answers now (every
// message when runID is "": the order a person reads the chat in).
//
// A run answers its inputs one at a time and in order (Steps: 1), so its n-th answer belongs to its n-th input. By
// seq, an input sent mid-answer lands before that answer; here each answer follows its own input instead. The
// input being answered is the run's first one without an answer; the inputs queued behind it are left out. Runs of
// one chat never overlap, so each run's messages stay together.
func Conversation(msgs []store.MessageRow, runID string) []store.MessageRow {
	var order []string
	byRun := map[string][]store.MessageRow{}
	for _, m := range msgs {
		if _, ok := byRun[m.RunID]; !ok {
			order = append(order, m.RunID)
		}
		byRun[m.RunID] = append(byRun[m.RunID], m)
	}
	out := make([]store.MessageRow, 0, len(msgs))
	for _, id := range order {
		var inputs, answers, other []store.MessageRow
		for _, m := range byRun[id] {
			switch m.Role {
			case "user":
				inputs = append(inputs, m)
			case "assistant":
				answers = append(answers, m)
			default:
				other = append(other, m) // summaries: input reads the latest one apart
			}
		}
		out = append(out, other...)
		for i, in := range inputs {
			out = append(out, in)
			if i < len(answers) {
				out = append(out, answers[i])
			} else if id == runID {
				return out // the input to answer now: the ones behind it wait their turn
			}
		}
		if len(answers) > len(inputs) {
			out = append(out, answers[len(inputs):]...)
		}
	}
	return out
}

// textOf joins the text parts; reasoning is never sent back to the model.
func textOf(parts []event.MessagePart) string {
	var b strings.Builder
	for _, p := range parts {
		if p.Kind == "text" {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}
