package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/countingticks/openvatra/core/internal/web"
)

const (
	userAgent    = "OpenVatra/searcheval"
	maxNewPages  = 24 // per question
	fetchWorkers = 4
	searchPause  = 2 * time.Second // between searches, so DuckDuckGo doesn't turn them away
)

// recorder searches the web for the questions that have no recording yet and saves what came back.
type recorder struct {
	llm      *llmClient
	searcher web.Searcher
	get      func(ctx context.Context, url string) (web.Raw, error)
	pause    time.Duration
}

// record writes questions[i].Queries into questions.json, then serp/<id>.json and the pages of every search
// question of qs that has no serp/ file yet, in file order. The serp file is written last, so its existence means
// the question is complete.
func (r *recorder) record(ctx context.Context, fx *fixtures, qs []question, stderr io.Writer) int {
	var todo []question
	for _, q := range qs {
		if !q.Search {
			continue
		}
		if _, err := os.Stat(fx.serpPath(q.ID)); err == nil {
			continue
		}
		todo = append(todo, q)
	}
	searched := 0
	for k, q := range todo {
		queries := r.llm.queries(ctx, q.History, q.Text)
		for i := range fx.questions {
			if fx.questions[i].ID == q.ID {
				fx.questions[i].Queries = queries
			}
		}
		if err := writeJSONFile(filepath.Join(fx.dir, "questions.json"), fx.questions); err != nil {
			writeLine(stderr, "questions.json: "+err.Error())
			return 1
		}

		s := serp{}
		failed := false
		for _, query := range queries {
			if searched > 0 && r.pause > 0 {
				select {
				case <-time.After(r.pause):
				case <-ctx.Done():
				}
			}
			searched++
			results, err := r.searcher.Search(ctx, query, web.MaxResults)
			if errors.Is(err, web.ErrTurnedAway) {
				writeLine(stderr, fmt.Sprintf("DuckDuckGo turned the search away; %d questions left, run --record again later",
					len(todo)-k))
				return 0
			}
			if err != nil {
				writeLine(stderr, q.ID+": "+err.Error())
				failed = true
				break
			}
			s[query] = results
		}
		if failed {
			continue
		}
		if err := r.savePages(ctx, fx, queries, s); err != nil {
			writeLine(stderr, q.ID+": "+err.Error())
			return 1
		}
		if err := writeJSONFile(fx.serpPath(q.ID), s); err != nil {
			writeLine(stderr, q.ID+": "+err.Error())
			return 1
		}
	}
	return 0
}

// savePages fetches the result pages not in the index yet, 4 at a time, and writes the index.
func (r *recorder) savePages(ctx context.Context, fx *fixtures, queries []string, s serp) error {
	var urls []string
	seen := map[string]bool{}
	for _, query := range queries {
		for _, res := range s[query] {
			if _, known := fx.index[res.URL]; !known && !seen[res.URL] && len(urls) < maxNewPages {
				seen[res.URL] = true
				urls = append(urls, res.URL)
			}
		}
	}
	entries := make([]pageEntry, len(urls))
	var (
		wg  sync.WaitGroup
		sem = make(chan struct{}, fetchWorkers)
		mu  sync.Mutex
		err error
	)
	for i, u := range urls {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			e, werr := r.fetchOne(ctx, fx.dir, u)
			mu.Lock()
			entries[i] = e
			if werr != nil && err == nil {
				err = werr
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	if err != nil {
		return err
	}
	for i, u := range urls {
		fx.index[u] = entries[i]
	}
	return writeJSONFile(filepath.Join(fx.dir, "pages", "index.json"), fx.index)
}

// fetchOne reads one page; only a failure to write its file is an error.
func (r *recorder) fetchOne(ctx context.Context, dir, url string) (pageEntry, error) {
	raw, err := r.get(ctx, url)
	if err != nil {
		return pageEntry{Error: err.Error()}, nil
	}
	e := pageEntry{Status: raw.Status, ContentType: raw.ContentType}
	if raw.Status >= 200 && raw.Status <= 299 && len(raw.Body) > 0 {
		e.File = pageFile(url)
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		if _, err := zw.Write(raw.Body); err != nil {
			return e, err
		}
		if err := zw.Close(); err != nil {
			return e, err
		}
		if err := writeFileAll(filepath.Join(dir, "pages", e.File), buf.Bytes()); err != nil {
			return e, err
		}
	}
	return e, nil
}

// live prints the queries the model writes now for every question, and how often it searched or skipped as
// expected. It writes nothing and searches nothing.
func (r *recorder) live(ctx context.Context, qs []question, stdout io.Writer) {
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	var searchN, searched, skipN, skipped int
	for _, q := range qs {
		queries := r.llm.queries(ctx, q.History, q.Text)
		got, want := "skip", "skip"
		if len(queries) > 0 {
			got = strings.Join(queries, " · ")
		}
		if q.Search {
			want = "search"
			searchN++
			if len(queries) > 0 {
				searched++
			}
		} else {
			skipN++
			if len(queries) == 0 {
				skipped++
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", q.ID, q.Category, want, got)
	}
	tw.Flush()
	fmt.Fprintf(stdout, "searched %d/%d of the search questions, skipped %d/%d of the no-search ones\n",
		searched, searchN, skipped, skipN)
}

func writeJSONFile(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAll(path, append(b, '\n'))
}

func writeFileAll(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}
