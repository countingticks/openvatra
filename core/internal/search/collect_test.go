package search_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/countingticks/openvatra/core/internal/budget"
	"github.com/countingticks/openvatra/core/internal/search"
	"github.com/countingticks/openvatra/core/internal/web"
)

type fakeSource struct {
	results map[string][]web.Result
	errs    map[string]error
	pages   map[string]web.Page
	onFetch func()

	mu      sync.Mutex
	fetched []string
}

func (f *fakeSource) Search(_ context.Context, q string, _ int) ([]web.Result, error) {
	if err := f.errs[q]; err != nil {
		return nil, err
	}
	return f.results[q], nil
}

func (f *fakeSource) Fetch(_ context.Context, url string) (web.Page, error) {
	if f.onFetch != nil {
		f.onFetch()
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

func TestCollectMergesInQueryOrder(t *testing.T) {
	src := &fakeSource{results: map[string][]web.Result{
		"a": results("https://x/1", "https://x/2#x", "https://x/3", "https://x/4", "https://x/5"),
		"b": results("https://x/2", "https://x/6", "https://x/7", "https://x/8", "https://x/9", "https://x/10"),
	}}
	c := search.Collect(context.Background(), src, []string{"a", "b"}, "q", 4000, nil)
	if c.Err != nil {
		t.Fatal(c.Err)
	}
	var urls []string
	for i, s := range c.Sources {
		if s.N != i+1 {
			t.Errorf("source %d numbered %d", i, s.N)
		}
		urls = append(urls, s.URL)
	}
	want := []string{"https://x/1", "https://x/2#x", "https://x/3", "https://x/4", "https://x/5", "https://x/6",
		"https://x/7", "https://x/8"}
	if !slices.Equal(urls, want) {
		t.Errorf("urls = %v, want %v", urls, want)
	}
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

func TestCollectReadsFirstThreePages(t *testing.T) {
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
	slices.Sort(src.fetched)
	if want := []string{"https://x/1", "https://x/2", "https://x/3"}; !slices.Equal(src.fetched, want) {
		t.Errorf("fetched %v", src.fetched)
	}
	if !slices.Equal(reading, []int{3}) {
		t.Errorf("onReading = %v", reading)
	}
	got := []bool{c.Sources[0].Fetched, c.Sources[1].Fetched, c.Sources[2].Fetched, c.Sources[3].Fetched}
	if !slices.Equal(got, []bool{true, false, true, false}) {
		t.Errorf("fetched flags = %v", got)
	}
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
