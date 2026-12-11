package run

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/countingticks/openvatra/core/internal/budget"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/provider"
	"github.com/countingticks/openvatra/core/internal/sched"
	"github.com/countingticks/openvatra/core/internal/search"
)

// Searcher is the web search a run uses; *search.Service implements it.
type Searcher = search.Source

const (
	queriesPromptFormat = "Today is %s. Write 0 to 3 short web search queries that would find what is needed to answer " +
		"the user's last message; use the conversation to resolve what it refers to. Use the language of the message, " +
		"and today's date for anything recent. If the message needs nothing from the web (a greeting, rewriting or " +
		"translating text it gives, a question about this conversation), reply []. Reply with a JSON array of " +
		"strings and nothing else."
	queriesMaxOut     = 100
	queriesTurns      = 4    // of the conversation the queries call sees
	queriesTurnRunes  = 300  // of each of those turns
	queriesInputRunes = 2000 // of the input's text: enough to say what it asks
	maxQueries        = 3
	queryRunes        = 200
	noTextReason      = "There was no text to search for."
)

// queriesTimeout bounds the queries call; a var so tests can shorten it.
var queriesTimeout = 15 * time.Second

// searched is a search step's outcome: the part the answer starts with and the block for its prompt ("" = none).
type searched struct {
	part  *event.MessagePart
	block string
}

// webSearch searches the web for the input being answered: the model writes the queries, each is searched, the
// results are merged and the first pages read. Its outcome is appended as search.completed or search.failed; a
// failure lets the answer go ahead without results. Page text is kept only in the returned block (decision 7).
//
// The lease is released while the pages are searched and read, so another chat can use the model meanwhile, and
// asked for again before the outcome is recorded (audit decision 5). The returned lease is the one the caller holds
// from then on: lease itself when the search never got that far, a new one when it did. An error ends the run: a
// stop, or an append that failed; the returned lease is then nil, and lease is released or still the caller's.
func (e *Engine) webSearch(w *worker, lease sched.Lease, st State, in budget.Input, inputSeq int64, text string, win budget.Window) (searched, sched.Lease, error) {
	stream := "run:" + st.ID
	fail := func(queries []string, reason string) (searched, error) {
		if _, err := e.c.Log.Append(w.ctx, stream, event.SearchFailed{ChatID: st.ChatID, InputSeq: inputSeq,
			Queries: queries, Reason: reason}); err != nil {
			return searched{}, err
		}
		e.log.Info("run search failed", "run", st.ID, "chat", st.ChatID, "reason", reason)
		if queries == nil {
			queries = []string{}
		}
		return searched{part: &event.MessagePart{Kind: "search", Search: &event.WebSearch{
			Queries: queries, Sources: []event.SearchSource{}, Failed: reason}}}, nil
	}
	if strings.TrimSpace(text) == "" {
		found, err := fail(nil, noTextReason)
		if err != nil {
			return searched{}, nil, err
		}
		return found, lease, nil
	}

	e.c.Log.Publish(stream, event.SearchProgress{ChatID: st.ChatID, Stage: "queries"})
	queries := e.searchQueries(lease, st, historyOf(in), text)
	if err := w.ctx.Err(); err != nil {
		return searched{}, nil, err
	}
	if len(queries) == 0 { // the model judged that nothing is needed from the web
		if _, err := e.c.Log.Append(w.ctx, stream, event.SearchCompleted{ChatID: st.ChatID, InputSeq: inputSeq,
			Queries: []string{}, Sources: []event.SearchSource{}, Skipped: true}); err != nil {
			return searched{}, nil, err
		}
		e.log.Info("run search skipped", "run", st.ID, "chat", st.ChatID)
		return searched{}, lease, nil
	}

	e.c.Log.Publish(stream, event.SearchProgress{ChatID: st.ChatID, Stage: "searching"})
	lease.Release()
	c := search.Collect(w.ctx, e.c.Search, queries, text, win.SearchCap, func(pages int) {
		e.c.Log.Publish(stream, event.SearchProgress{ChatID: st.ChatID, Stage: "reading", Pages: pages})
	})
	if err := w.ctx.Err(); err != nil {
		return searched{}, nil, err
	}
	// The same request prepare makes: it queues behind any run that asked while the pages were read.
	lease, err := e.c.Sched.Acquire(w.ctx, sched.Request{RunID: st.ID, Model: st.Model, Class: sched.Interactive, Why: waitWhy})
	if err != nil {
		return searched{}, nil, err
	}
	if c.Err != nil {
		found, err := fail(queries, search.Reason(c.Err))
		if err != nil {
			lease.Release()
			return searched{}, nil, err
		}
		return found, lease, nil
	}

	if _, err := e.c.Log.Append(w.ctx, stream, event.SearchCompleted{ChatID: st.ChatID, InputSeq: inputSeq,
		Queries: queries, Sources: c.Sources}); err != nil {
		lease.Release()
		return searched{}, nil, err
	}
	fetched := 0
	for _, s := range c.Sources {
		if s.Fetched {
			fetched++
		}
	}
	e.log.Info("run searched", "run", st.ID, "chat", st.ChatID, "queries", len(queries), "sources", len(c.Sources),
		"fetched", fetched)
	return searched{
		part:  &event.MessagePart{Kind: "search", Search: &event.WebSearch{Queries: queries, Sources: c.Sources}},
		block: c.Block,
	}, lease, nil
}

// answering is the input at the head of the inbox as the prompt holds it: the last message, when it is that input.
func answering(st State, in budget.Input) (budget.Message, bool) {
	if len(st.Inbox) == 0 || st.Inbox[0].Kind != InputItem || len(in.Messages) == 0 {
		return budget.Message{}, false
	}
	m := in.Messages[len(in.Messages)-1]
	return m, m.Role == "user" && m.Seq == st.Inbox[0].Seq
}

// searchQueries asks the model for the queries. Nothing streams. Any failure, or an answer that isn't a JSON array
// with a usable query, falls back to the input's text as the one query.
func (e *Engine) searchQueries(lease sched.Lease, st State, history []QueryTurn, text string) []string {
	ctx, cancel := context.WithTimeout(lease.Context(), queriesTimeout)
	defer cancel()
	res, err := e.c.Chat.Complete(ctx, QueriesRequest(st.Model, e.now(), history, text), func(provider.Delta) {})
	if err == nil {
		err = ctx.Err() // a cancelled or timed-out call returns what it had without an error
	}
	answer := ""
	if err == nil {
		answer = textOf(messageParts(res.Parts))
	}
	return QueriesFrom(answer, text)
}

// QueryTurn is one earlier turn of the conversation as the queries call reads it. Role is "user", "assistant" or
// "summary".
type QueryTurn struct{ Role, Text string }

// historyOf is the turns before the input, oldest first: the summary, then the messages that were sent as text.
func historyOf(in budget.Input) []QueryTurn {
	var turns []QueryTurn
	if in.Summary != nil && strings.TrimSpace(in.Summary.Text) != "" {
		turns = append(turns, QueryTurn{Role: "summary", Text: in.Summary.Text})
	}
	for i := 0; i+1 < len(in.Messages); i++ {
		m := in.Messages[i]
		if m.Retracted || m.Failed || m.Role == "tool" {
			continue
		}
		var text string
		if m.Role == "user" {
			var words []string
			for _, q := range event.QuotesOf(m.Parts) {
				words = append(words, q.Text)
				if strings.TrimSpace(q.Reply) != "" {
					words = append(words, q.Reply)
				}
			}
			if t := textOf(m.Parts); t != "" {
				words = append(words, t)
			}
			text = strings.Join(words, " ")
		} else {
			text = textOf(m.Parts)
		}
		if strings.TrimSpace(text) != "" {
			turns = append(turns, QueryTurn{Role: m.Role, Text: text})
		}
	}
	return turns
}

// QueriesRequest is the call that asks the model for the search queries of text, given the last turns before it.
func QueriesRequest(model string, now time.Time, history []QueryTurn, text string) provider.Request {
	if len(history) > queriesTurns {
		history = history[len(history)-queriesTurns:]
	}
	var user strings.Builder
	if len(history) > 0 {
		user.WriteString("Conversation so far:\n")
		for _, t := range history {
			label := "User: "
			switch t.Role {
			case "assistant":
				label = "Assistant: "
			case "summary":
				label = "Summary: "
			}
			user.WriteString(label + firstRunes(strings.Join(strings.Fields(t.Text), " "), queriesTurnRunes) + "\n")
		}
		user.WriteString("\n")
	}
	user.WriteString("Last message:\n" + firstRunes(text, queriesInputRunes))
	return provider.Request{
		Model: model,
		Messages: []provider.Message{
			provider.TextMessage("system", fmt.Sprintf(queriesPromptFormat, now.Format("Monday, 2 January 2006"))),
			provider.TextMessage("user", user.String()),
		},
		MaxOut:     queriesMaxOut,
		NoThinking: true,
	}
}

// QueriesFrom reads the model's answer as the queries: an empty, non-nil slice when it judged that nothing needs
// searching (an empty array); when it gives no usable query, the text as the one query.
func QueriesFrom(answer, text string) []string {
	if queries, ok := parseQueries(answer); ok && (queries != nil) {
		return queries
	}
	return []string{firstRunes(strings.Join(strings.Fields(text), " "), queryRunes)}
}

// parseQueries reads the model's answer as a JSON array of strings, a ``` fence around it allowed: blank ones
// dropped, each trimmed and cut to queryRunes, the first maxQueries kept. ok is false when it isn't one. An empty
// array gives an empty non-nil slice; an array of only blank strings gives nil.
func parseQueries(answer string) (queries []string, ok bool) {
	answer = strings.TrimSpace(answer)
	if rest, ok := strings.CutPrefix(answer, "```"); ok {
		if _, body, found := strings.Cut(rest, "\n"); found {
			rest = body
		}
		answer = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), "```"))
	}
	var raw []string
	if json.Unmarshal([]byte(answer), &raw) != nil || raw == nil {
		return nil, false
	}
	if len(raw) == 0 {
		return []string{}, true
	}
	for _, q := range raw {
		if q = strings.TrimSpace(q); q != "" && len(queries) < maxQueries {
			queries = append(queries, firstRunes(q, queryRunes))
		}
	}
	return queries, true
}
