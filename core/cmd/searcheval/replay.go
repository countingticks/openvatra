package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/countingticks/openvatra/core/internal/budget"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/search"
	"github.com/countingticks/openvatra/core/internal/web"
)

// replaySource answers a question's searches and page reads from the recording; it never touches the network.
type replaySource struct {
	serp  serp
	index map[string]pageEntry
	dir   string

	mu     sync.Mutex // Collect reads pages in parallel
	served []string   // the text of every page read
}

func (r *replaySource) Search(_ context.Context, query string, n int) ([]web.Result, error) {
	results, ok := r.serp[query]
	if !ok {
		return nil, errors.New("query not recorded")
	}
	return results[:min(n, len(results))], nil
}

func (r *replaySource) Fetch(_ context.Context, url string) (web.Page, error) {
	e, ok := r.index[url]
	if !ok {
		return web.Page{}, errors.New("page not recorded")
	}
	if e.Status < 200 || e.Status > 299 || e.File == "" {
		return web.Page{}, errors.New("recorded failure")
	}
	body, err := readGzip(filepath.Join(r.dir, "pages", e.File))
	if err != nil {
		return web.Page{}, err
	}
	p, err := web.PageFrom(e.ContentType, body)
	if err != nil {
		return web.Page{}, err
	}
	r.mu.Lock()
	r.served = append(r.served, p.Text)
	r.mu.Unlock()
	return p, nil
}

func readGzip(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return io.ReadAll(zr)
}

// row is one replayed question.
type row struct {
	id, category     string
	sources, pages   int
	tokens           int
	inPages, inBlock bool
	rank             int // 0 = none
}

// replayAll runs every question and prints the report. A fixture that doesn't parse ends it with exit 1.
func replayAll(questions []question, fx *fixtures, contextSize int, stdout, stderr io.Writer) int {
	var rep report
	rep.context = contextSize
	for _, q := range questions {
		if !q.Search {
			rep.noSearch = append(rep.noSearch, q)
			continue
		}
		s, ok, err := fx.loadSerp(q.ID)
		if err != nil {
			writeLine(stderr, err.Error())
			return 1
		}
		if !ok {
			rep.notRecorded = append(rep.notRecorded, q)
			continue
		}
		rep.rows = append(rep.rows, replayOne(q, s, fx, contextSize/5))
	}
	rep.write(stdout)
	return 0
}

func replayOne(q question, s serp, fx *fixtures, blockCap int) row {
	src := &replaySource{serp: s, index: fx.index, dir: fx.dir}
	c := search.Collect(context.Background(), src, q.Queries, q.Text, blockCap, nil)
	r := row{id: q.ID, category: q.Category, sources: len(c.Sources), tokens: budget.EstimateTokens(c.Block)}
	for _, s := range c.Sources {
		if s.Fetched {
			r.pages++
		}
	}
	for _, text := range src.served {
		if holds(text, q.Expect) {
			r.inPages = true
		}
	}
	r.inBlock = holds(c.Block, q.Expect)
	r.rank = rank(c, q.Expect)
	return r
}

// norm lowercases s and collapses its whitespace, so a match survives line breaks.
func norm(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }

// holds reports whether text contains any of the expected strings.
func holds(text string, expect []string) bool {
	text = norm(text)
	for _, e := range expect {
		if e = norm(e); e != "" && strings.Contains(text, e) {
			return true
		}
	}
	return false
}

// rank is the lowest source number whose section of the block holds an expected string: a section runs from its
// "[n] title — url" line to the next source's line. 0 when none does.
func rank(c search.Collected, expect []string) int {
	type span struct{ n, from int }
	var spans []span
	at := 0
	for _, s := range c.Sources {
		i := strings.Index(c.Block[at:], header(s))
		if i < 0 {
			break // the block dropped this source and the ones after it
		}
		at += i
		spans = append(spans, span{s.N, at})
		at += len(header(s))
	}
	for i, sp := range spans {
		end := len(c.Block)
		if i+1 < len(spans) {
			end = spans[i+1].from
		}
		if holds(c.Block[sp.from:end], expect) {
			return sp.n
		}
	}
	return 0
}

func header(s event.SearchSource) string {
	return "[" + strconv.Itoa(s.N) + "] " + s.Title + " — " + s.URL
}
