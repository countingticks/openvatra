package run

import (
	"context"
	"encoding/json"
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
	queriesPrompt = "Write 1 to 3 short web search queries that would find what is needed to answer the user's " +
		"message below. Use the language of the message. Reply with a JSON array of strings and nothing else."
	queriesMaxOut     = 100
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
// failure lets the answer go ahead without results. Page text is kept only in the returned block (decision 7). An
// error ends the run: a stop, or an append that failed.
func (e *Engine) webSearch(w *worker, lease sched.Lease, st State, inputSeq int64, text string, win budget.Window) (searched, error) {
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
		return fail(nil, noTextReason)
	}

	e.c.Log.Publish(stream, event.SearchProgress{ChatID: st.ChatID, Stage: "queries"})
	queries := e.searchQueries(lease, st, text)
	if err := w.ctx.Err(); err != nil {
		return searched{}, err
	}

	e.c.Log.Publish(stream, event.SearchProgress{ChatID: st.ChatID, Stage: "searching"})
	c := search.Collect(lease.Context(), e.c.Search, queries, text, win.SearchCap, func(pages int) {
		e.c.Log.Publish(stream, event.SearchProgress{ChatID: st.ChatID, Stage: "reading", Pages: pages})
	})
	if err := w.ctx.Err(); err != nil {
		return searched{}, err
	}
	if c.Err != nil {
		return fail(queries, search.Reason(c.Err))
	}

	if _, err := e.c.Log.Append(w.ctx, stream, event.SearchCompleted{ChatID: st.ChatID, InputSeq: inputSeq,
		Queries: queries, Sources: c.Sources}); err != nil {
		return searched{}, err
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
	}, nil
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
func (e *Engine) searchQueries(lease sched.Lease, st State, text string) []string {
	ctx, cancel := context.WithTimeout(lease.Context(), queriesTimeout)
	defer cancel()
	res, err := e.c.Chat.Complete(ctx, QueriesRequest(st.Model, text), func(provider.Delta) {})
	if err == nil {
		err = ctx.Err() // a cancelled or timed-out call returns what it had without an error
	}
	answer := ""
	if err == nil {
		answer = textOf(messageParts(res.Parts))
	}
	return QueriesFrom(answer, text)
}

// QueriesRequest is the call that asks the model for the search queries of text.
func QueriesRequest(model, text string) provider.Request {
	return provider.Request{
		Model: model,
		Messages: []provider.Message{
			provider.TextMessage("system", queriesPrompt),
			provider.TextMessage("user", firstRunes(text, queriesInputRunes)),
		},
		MaxOut:     queriesMaxOut,
		NoThinking: true,
	}
}

// QueriesFrom reads the model's answer as the queries; when it gives none, the text as the one query.
func QueriesFrom(answer, text string) []string {
	if queries := parseQueries(answer); len(queries) > 0 {
		return queries
	}
	return []string{firstRunes(strings.Join(strings.Fields(text), " "), queryRunes)}
}

// parseQueries reads the model's answer as a JSON array of strings, a ``` fence around it allowed: blank ones
// dropped, each trimmed and cut to queryRunes, the first maxQueries kept. nil when it isn't one.
func parseQueries(answer string) []string {
	answer = strings.TrimSpace(answer)
	if rest, ok := strings.CutPrefix(answer, "```"); ok {
		if _, body, found := strings.Cut(rest, "\n"); found {
			rest = body
		}
		answer = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), "```"))
	}
	var raw []string
	if json.Unmarshal([]byte(answer), &raw) != nil {
		return nil
	}
	var out []string
	for _, q := range raw {
		if q = strings.TrimSpace(q); q != "" && len(out) < maxQueries {
			out = append(out, firstRunes(q, queryRunes))
		}
	}
	return out
}
