package run

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/countingticks/openvatra/core/internal/budget"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/provider"
	"github.com/countingticks/openvatra/core/internal/sched"
	"github.com/countingticks/openvatra/core/internal/search"
	"github.com/countingticks/openvatra/core/internal/web"
)

// Searcher is the web search a run uses; *search.Service implements it.
type Searcher interface {
	Search(ctx context.Context, query string, n int) ([]web.Result, error)
	Fetch(ctx context.Context, url string) (web.Page, error)
}

const (
	queriesPrompt = "Write 1 to 3 short web search queries that would find what is needed to answer the user's " +
		"message below. Use the language of the message. Reply with a JSON array of strings and nothing else."
	queriesMaxOut     = 100
	queriesInputRunes = 2000 // of the input's text: enough to say what it asks
	maxQueries        = 3
	queryRunes        = 200
	fetchPages        = 3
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
	results, err := e.searchAll(lease.Context(), queries)
	if err := w.ctx.Err(); err != nil {
		return searched{}, err
	}
	if err != nil {
		return fail(queries, search.Reason(err))
	}
	sources := make([]event.SearchSource, len(results))
	for i, r := range results {
		sources[i] = event.SearchSource{N: i + 1, Title: r.Title, URL: r.URL, Snippet: r.Snippet}
	}

	texts := make([]string, min(fetchPages, len(sources)))
	if len(texts) > 0 {
		e.c.Log.Publish(stream, event.SearchProgress{ChatID: st.ChatID, Stage: "reading", Pages: len(texts)})
		var wg sync.WaitGroup
		for i := range texts {
			wg.Go(func() { // each writes only its own slot
				if page, err := e.c.Search.Fetch(lease.Context(), sources[i].URL); err == nil {
					texts[i] = strings.TrimSpace(page.Text)
				}
			})
		}
		wg.Wait()
		if err := w.ctx.Err(); err != nil {
			return searched{}, err
		}
	}
	fetched := 0
	for i, t := range texts {
		if t != "" {
			sources[i].Fetched = true
			fetched++
		}
	}

	if _, err := e.c.Log.Append(w.ctx, stream, event.SearchCompleted{ChatID: st.ChatID, InputSeq: inputSeq,
		Queries: queries, Sources: sources}); err != nil {
		return searched{}, err
	}
	e.log.Info("run searched", "run", st.ID, "chat", st.ChatID, "queries", len(queries), "sources", len(sources),
		"fetched", fetched)

	given := make([]budget.WebSource, len(sources))
	for i, s := range sources {
		given[i] = budget.WebSource{N: s.N, Title: s.Title, URL: s.URL, Snippet: s.Snippet}
		if i < len(texts) {
			given[i].Text = texts[i]
		}
	}
	return searched{
		part:  &event.MessagePart{Kind: "search", Search: &event.WebSearch{Queries: queries, Sources: sources}},
		block: budget.SearchBlock(given, win.SearchCap),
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
	res, err := e.c.Chat.Complete(ctx, provider.Request{
		Model: st.Model,
		Messages: []provider.Message{
			provider.TextMessage("system", queriesPrompt),
			provider.TextMessage("user", firstRunes(text, queriesInputRunes)),
		},
		MaxOut:     queriesMaxOut,
		NoThinking: true,
	}, func(provider.Delta) {})
	if err == nil {
		err = ctx.Err() // a cancelled or timed-out call returns what it had without an error
	}
	if err == nil {
		if queries := parseQueries(textOf(messageParts(res.Parts))); len(queries) > 0 {
			return queries
		}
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

// searchAll runs each query in order and merges the results in that order, one per URL (its #fragment ignored),
// keeping the first web.MaxResults. A failing query is skipped; when all fail, the first failure is the error.
func (e *Engine) searchAll(ctx context.Context, queries []string) ([]web.Result, error) {
	var (
		out      []web.Result
		firstErr error
		answered bool
	)
	seen := map[string]bool{}
	for _, q := range queries {
		results, err := e.c.Search.Search(ctx, q, web.MaxResults)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		answered = true
		for _, r := range results {
			key, _, _ := strings.Cut(r.URL, "#")
			if seen[key] || len(out) == web.MaxResults {
				continue
			}
			seen[key] = true
			out = append(out, r)
		}
	}
	if !answered {
		if firstErr == nil {
			firstErr = errors.New("no queries")
		}
		return nil, firstErr
	}
	return out, nil
}
