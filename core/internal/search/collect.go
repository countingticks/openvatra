package search

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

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
const fetchPages = 6

// readDeadline is how long reading may take in all; pages not in by then are left to their snippets. A var so
// tests can shorten it.
var readDeadline = 5 * time.Second

// Collected is what a search step gathered: the numbered sources, the block the model reads, or the error that
// ended it (then Block is empty).
type Collected struct {
	Sources []event.SearchSource
	Block   string
	Err     error
}

// fusionK is the constant of reciprocal rank fusion: a result at rank r scores 1/(fusionK+r) per query.
const fusionK = 60

// hit is one URL across the queries: the best-ranked appearance and the summed score.
type hit struct {
	result web.Result
	rank   int
	score  float64
}

// resultKey makes URLs that differ only by #fragment or a trailing slash one source.
func resultKey(u string) string {
	u, _, _ = strings.Cut(u, "#")
	return strings.TrimSuffix(u, "/")
}

// Collect searches each query in order, merges the results by reciprocal rank fusion (one per URL, ties in
// first-appearance order, the first web.MaxResults kept; a failing query is skipped), reads the first pages in
// parallel for at most readDeadline and writes the block within maxTokens. onReading, when not nil, gets the
// number of pages about to be read. It publishes and logs nothing. question is not used yet.
func Collect(ctx context.Context, src Source, queries []string, question string, maxTokens int, onReading func(pages int)) Collected {
	_ = question
	var (
		firstErr error
		answered bool
		merged   = map[string]*hit{}
		order    []string
	)
	for _, q := range queries {
		found, err := src.Search(ctx, q, web.MaxResults)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		answered = true
		seenHere := map[string]bool{}
		for i, r := range found {
			key := resultKey(r.URL)
			if seenHere[key] {
				continue
			}
			seenHere[key] = true
			rank := i + 1
			h := merged[key]
			if h == nil {
				h = &hit{result: r, rank: rank}
				merged[key] = h
				order = append(order, key)
			} else if rank < h.rank {
				h.result, h.rank = r, rank
			}
			h.score += 1 / float64(fusionK+rank)
		}
	}
	slices.SortStableFunc(order, func(a, b string) int { return cmp.Compare(merged[b].score, merged[a].score) })
	results := make([]web.Result, 0, web.MaxResults)
	for _, key := range order[:min(len(order), web.MaxResults)] {
		results = append(results, merged[key].result)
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
		type answer struct {
			i    int
			text string
		}
		// buffered for every fetch, so one that answers after the deadline never blocks
		answers := make(chan answer, len(texts))
		readCtx, stop := context.WithTimeout(ctx, readDeadline)
		defer stop()
		for i := range texts {
			go func() {
				a := answer{i: i}
				if page, err := src.Fetch(readCtx, sources[i].URL); err == nil {
					a.text = strings.TrimSpace(page.Text)
				}
				answers <- a
			}()
		}
		for range texts {
			select {
			case a := <-answers:
				texts[a.i] = a.text
			case <-readCtx.Done():
			}
			if readCtx.Err() != nil {
				break
			}
		}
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
