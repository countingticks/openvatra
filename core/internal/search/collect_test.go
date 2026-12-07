package search_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/budget"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/search"
	"github.com/countingticks/openvatra/core/internal/web"
)

type fakeSource struct {
	results map[string][]web.Result
	errs    map[string]error
	pages   map[string]web.Page
	onFetch func()
	hold    map[string]chan struct{} // Fetch waits for the channel to close and ignores its context
	waitCtx map[string]bool          // Fetch blocks until its context ends

	mu      sync.Mutex
	fetched []string
}

func (f *fakeSource) Search(_ context.Context, q string, _ int) ([]web.Result, error) {
	if err := f.errs[q]; err != nil {
		return nil, err
	}
	return f.results[q], nil
}

func (f *fakeSource) Fetch(ctx context.Context, url string) (web.Page, error) {
	if f.onFetch != nil {
		f.onFetch()
	}
	if ch, ok := f.hold[url]; ok {
		<-ch
	}
	if f.waitCtx[url] {
		<-ctx.Done()
		return web.Page{}, ctx.Err()
	}
	f.mu.Lock()
	f.fetched = append(f.fetched, url)
	f.mu.Unlock()
	p, ok := f.pages[url]
	if !ok {
		return web.Page{}, errors.New("no page")
	}
	return p, nil
}

func results(urls ...string) []web.Result {
	out := make([]web.Result, len(urls))
	for i, u := range urls {
		out[i] = web.Result{Title: "T " + u, URL: u, Snippet: "S " + u}
	}
	return out
}

func collectURLs(t *testing.T, src *fakeSource, queries ...string) []event.SearchSource {
	t.Helper()
	c := search.Collect(context.Background(), src, queries, "q", 4000, nil)
	if c.Err != nil {
		t.Fatal(c.Err)
	}
	for i, s := range c.Sources {
		if s.N != i+1 {
			t.Errorf("source %d numbered %d", i, s.N)
		}
	}
	return c.Sources
}

func urlsOf(sources []event.SearchSource) []string {
	var out []string
	for _, s := range sources {
		out = append(out, s.URL)
	}
	return out
}

func TestCollectMerge(t *testing.T) {
	t.Run("a URL both queries agree on outranks the first query's top hit", func(t *testing.T) {
		src := &fakeSource{results: map[string][]web.Result{
			"a": results("https://x/a1", "https://x/a2", "https://x/shared"),
			"b": results("https://x/b1", "https://x/b2", "https://x/shared"),
		}}
		got := urlsOf(collectURLs(t, src, "a", "b"))
		if got[0] != "https://x/shared" {
			t.Errorf("urls = %v", got)
		}
	})

	t.Run("equal scores keep query order, then rank", func(t *testing.T) {
		src := &fakeSource{results: map[string][]web.Result{
			"a": results("https://x/a1", "https://x/a2", "https://x/a3"),
			"b": results("https://x/b1", "https://x/b2", "https://x/b3"),
		}}
		want := []string{"https://x/a1", "https://x/b1", "https://x/a2", "https://x/b2", "https://x/a3", "https://x/b3"}
		if got := urlsOf(collectURLs(t, src, "a", "b")); !slices.Equal(got, want) {
			t.Errorf("urls = %v, want %v", got, want)
		}
	})

	t.Run("fragment and trailing slash do not make a new source; the best-ranked URL is kept", func(t *testing.T) {
		src := &fakeSource{results: map[string][]web.Result{
			"a": results("https://x/o1", "https://x/o2", "https://x/p/", "https://x/p"),
			"b": results("https://x/p#s"),
		}}
		got := urlsOf(collectURLs(t, src, "a", "b"))
		if want := []string{"https://x/p#s", "https://x/o1", "https://x/o2"}; !slices.Equal(got, want) {
			t.Errorf("urls = %v, want %v", got, want)
		}
	})

	t.Run("a URL repeated inside one list counts once", func(t *testing.T) {
		src := &fakeSource{results: map[string][]web.Result{
			"a": results("https://x/rep", "https://x/rep", "https://x/rep", "https://x/two"),
			"b": results("https://x/b1", "https://x/two"),
		}}
		got := urlsOf(collectURLs(t, src, "a", "b"))
		if got[0] != "https://x/two" {
			t.Errorf("repeat outranked a URL found by two queries: %v", got)
		}
	})

	t.Run("title and snippet come from the best-ranked appearance", func(t *testing.T) {
		src := &fakeSource{results: map[string][]web.Result{
			"a": append(results("https://x/1", "https://x/2", "https://x/3"),
				web.Result{Title: "first copy", URL: "https://x/p", Snippet: "first snippet"}),
			"b": {{Title: "second copy", URL: "https://x/p", Snippet: "second snippet"}},
		}}
		s := collectURLs(t, src, "a", "b")[0]
		if s.Title != "second copy" || s.Snippet != "second snippet" {
			t.Errorf("source = %+v", s)
		}
	})

	t.Run("ten distinct results keep eight", func(t *testing.T) {
		var urls []string
		for i := 1; i <= 10; i++ {
			urls = append(urls, "https://x/"+strings.Repeat("n", i))
		}
		src := &fakeSource{results: map[string][]web.Result{"a": results(urls...)}}
		if got := urlsOf(collectURLs(t, src, "a")); !slices.Equal(got, urls[:8]) {
			t.Errorf("urls = %v", got)
		}
	})
}

func TestCollectSkipsFailingQuery(t *testing.T) {
	src := &fakeSource{
		errs:    map[string]error{"bad": errors.New("boom")},
		results: map[string][]web.Result{"good": results("https://x/1")},
	}
	c := search.Collect(context.Background(), src, []string{"bad", "good"}, "q", 4000, nil)
	if c.Err != nil || len(c.Sources) != 1 {
		t.Errorf("err = %v, sources = %d", c.Err, len(c.Sources))
	}
}

func TestCollectAllQueriesFail(t *testing.T) {
	first := errors.New("first")
	src := &fakeSource{errs: map[string]error{"a": first, "b": errors.New("second")}}
	c := search.Collect(context.Background(), src, []string{"a", "b"}, "q", 4000, nil)
	if !errors.Is(c.Err, first) || c.Sources != nil || c.Block != "" || len(src.fetched) != 0 {
		t.Errorf("%+v, fetched %v", c, src.fetched)
	}
}

func TestCollectReadsFirstSixPages(t *testing.T) {
	var urls []string
	pages := map[string]web.Page{}
	for i := 1; i <= 8; i++ {
		u := fmt.Sprintf("https://x/%d", i)
		urls = append(urls, u)
		pages[u] = web.Page{Text: "page " + u}
	}
	src := &fakeSource{results: map[string][]web.Result{"a": results(urls...)}, pages: pages}
	var reading []int
	c := search.Collect(context.Background(), src, []string{"a"}, "q", 4000, func(n int) { reading = append(reading, n) })
	if c.Err != nil {
		t.Fatal(c.Err)
	}
	slices.Sort(src.fetched)
	if !slices.Equal(src.fetched, urls[:6]) {
		t.Errorf("fetched %v", src.fetched)
	}
	if !slices.Equal(reading, []int{6}) {
		t.Errorf("onReading = %v", reading)
	}
	var got []bool
	for _, s := range c.Sources {
		got = append(got, s.Fetched)
	}
	if want := []bool{true, true, true, true, true, true, false, false}; !slices.Equal(got, want) {
		t.Errorf("fetched flags = %v", got)
	}
}

func TestCollectBlankPageIsNotFetched(t *testing.T) {
	src := &fakeSource{
		results: map[string][]web.Result{"a": results("https://x/1", "https://x/2", "https://x/3", "https://x/4")},
		pages: map[string]web.Page{
			"https://x/1": {Text: "page one"},
			"https://x/2": {Text: "  \n "},
			"https://x/3": {Text: "page three"},
			"https://x/4": {Text: "page four"},
		},
	}
	var reading []int
	c := search.Collect(context.Background(), src, []string{"a"}, "q", 4000, func(n int) { reading = append(reading, n) })
	if c.Err != nil {
		t.Fatal(c.Err)
	}
	if !slices.Equal(reading, []int{4}) {
		t.Errorf("onReading = %v", reading)
	}
	var got []bool
	for _, s := range c.Sources {
		got = append(got, s.Fetched)
	}
	if !slices.Equal(got, []bool{true, false, true, true}) {
		t.Errorf("fetched flags = %v", got)
	}
}

func TestCollectReadingDeadline(t *testing.T) {
	t.Run("a page that is not in by the deadline keeps its snippet", func(t *testing.T) {
		search.SetReadDeadline(t, 50*time.Millisecond)
		hold := make(chan struct{})
		t.Cleanup(func() { close(hold) })
		src := &fakeSource{
			results: map[string][]web.Result{"a": results("https://x/1", "https://x/2", "https://x/3")},
			pages: map[string]web.Page{
				"https://x/1": {Text: "page one"}, "https://x/2": {Text: "page two"}, "https://x/3": {Text: "page three"},
			},
			hold: map[string]chan struct{}{"https://x/2": hold},
		}
		c := search.Collect(context.Background(), src, []string{"a"}, "q", 4000, nil)
		if c.Err != nil {
			t.Fatal(c.Err)
		}
		got := []bool{c.Sources[0].Fetched, c.Sources[1].Fetched, c.Sources[2].Fetched}
		if !slices.Equal(got, []bool{true, false, true}) {
			t.Errorf("fetched flags = %v", got)
		}
		if !strings.Contains(c.Block, "S https://x/2") || strings.Contains(c.Block, "page two") {
			t.Errorf("block = %q", c.Block)
		}
	})

	t.Run("a fetch that waits on its context is ended by the deadline", func(t *testing.T) {
		search.SetReadDeadline(t, 50*time.Millisecond)
		src := &fakeSource{
			results: map[string][]web.Result{"a": results("https://x/1")},
			pages:   map[string]web.Page{"https://x/1": {Text: "page one"}},
			waitCtx: map[string]bool{"https://x/1": true},
		}
		c := search.Collect(context.Background(), src, []string{"a"}, "q", 4000, nil)
		if c.Err != nil || len(c.Sources) != 1 || c.Sources[0].Fetched {
			t.Errorf("%+v", c)
		}
	})
}

func TestCollectCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	src := &fakeSource{
		results: map[string][]web.Result{"a": results("https://x/1")},
		onFetch: cancel,
	}
	c := search.Collect(ctx, src, []string{"a"}, "q", 4000, nil)
	if !errors.Is(c.Err, context.Canceled) || c.Block != "" {
		t.Errorf("%+v", c)
	}
}

func TestCollectBlock(t *testing.T) {
	src := &fakeSource{
		results: map[string][]web.Result{"a": results("https://x/1", "https://x/2")},
		pages:   map[string]web.Page{"https://x/1": {Text: "the page text"}},
	}
	c := search.Collect(context.Background(), src, []string{"a"}, "q", 4000, nil)
	want := budget.SearchBlock([]budget.WebSource{
		{N: 1, Title: "T https://x/1", URL: "https://x/1", Snippet: "S https://x/1", Text: "the page text"},
		{N: 2, Title: "T https://x/2", URL: "https://x/2", Snippet: "S https://x/2"},
	}, 4000)
	if c.Block != want || !strings.Contains(c.Block, "the page text") {
		t.Errorf("block = %q, want %q", c.Block, want)
	}
}
