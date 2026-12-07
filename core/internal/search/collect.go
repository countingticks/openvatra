package search

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/countingticks/openvatra/core/internal/budget"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/web"
)

// Source is the web a search step reads: *Service in the app, a recording in the search evaluation.
type Source interface {
	Search(ctx context.Context, query string, n int) ([]web.Result, error)
	Fetch(ctx context.Context, url string) (web.Page, error)
}

var _ Source = (*Service)(nil)

// fetchPages is how many of the first sources are read in full.
const fetchPages = 3

// Collected is what a search step gathered: the numbered sources, the block the model reads, or the error that
// ended it (then Block is empty).
type Collected struct {
	Sources []event.SearchSource
	Block   string
	Err     error
}

// Collect searches each query in order, merges the results in that order (one per URL, its #fragment ignored, the
// first web.MaxResults kept; a failing query is skipped), reads the first pages in parallel and writes the block
// within maxTokens. onReading, when not nil, gets the number of pages about to be read. It publishes and logs
// nothing. question is not used yet.
func Collect(ctx context.Context, src Source, queries []string, question string, maxTokens int, onReading func(pages int)) Collected {
	_ = question
	var (
		results  []web.Result
		firstErr error
		answered bool
	)
	seen := map[string]bool{}
	for _, q := range queries {
		found, err := src.Search(ctx, q, web.MaxResults)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		answered = true
		for _, r := range found {
			key, _, _ := strings.Cut(r.URL, "#")
			if seen[key] || len(results) == web.MaxResults {
				continue
			}
			seen[key] = true
			results = append(results, r)
		}
	}
	if err := ctx.Err(); err != nil {
		return Collected{Err: err}
	}
	if !answered {
		if firstErr == nil {
			firstErr = errors.New("no queries")
		}
		return Collected{Err: firstErr}
	}

	sources := make([]event.SearchSource, len(results))
	for i, r := range results {
		sources[i] = event.SearchSource{N: i + 1, Title: r.Title, URL: r.URL, Snippet: r.Snippet}
	}
	texts := make([]string, min(fetchPages, len(sources)))
	if len(texts) > 0 {
		if onReading != nil {
			onReading(len(texts))
		}
		var wg sync.WaitGroup
		for i := range texts {
			wg.Go(func() { // each writes only its own slot
				if page, err := src.Fetch(ctx, sources[i].URL); err == nil {
					texts[i] = strings.TrimSpace(page.Text)
				}
			})
		}
		wg.Wait()
		if err := ctx.Err(); err != nil {
			return Collected{Err: err}
		}
	}

	given := make([]budget.WebSource, len(sources))
	for i, s := range sources {
		if i < len(texts) && texts[i] != "" {
			sources[i].Fetched = true
		}
		given[i] = budget.WebSource{N: s.N, Title: s.Title, URL: s.URL, Snippet: s.Snippet}
		if i < len(texts) {
			given[i].Text = texts[i]
		}
	}
	return Collected{Sources: sources, Block: budget.SearchBlock(given, maxTokens)}
}
