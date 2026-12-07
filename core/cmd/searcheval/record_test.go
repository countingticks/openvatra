package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	runpkg "github.com/countingticks/openvatra/core/internal/run"
	"github.com/countingticks/openvatra/core/internal/web"
)

// fakeLLM answers every request with answer (HTTP status status) and keeps the last request body.
type fakeLLM struct {
	srv    *httptest.Server
	answer string
	status int
	last   []byte
	calls  atomic.Int32
}

func newFakeLLM(t *testing.T, answer string) *fakeLLM {
	t.Helper()
	f := &fakeLLM{answer: answer, status: http.StatusOK}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		f.last, _ = io.ReadAll(r.Body)
		if f.status != http.StatusOK {
			w.WriteHeader(f.status)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": f.answer}}}})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

type fakeSearcher struct {
	results map[string][]web.Result
	errs    map[string]error
	calls   []string
}

func (s *fakeSearcher) Search(_ context.Context, query string, _ int) ([]web.Result, error) {
	s.calls = append(s.calls, query)
	if err := s.errs[query]; err != nil {
		return nil, err
	}
	return s.results[query], nil
}

type fakeGet struct {
	raws map[string]web.Raw
	errs map[string]error
}

func (g fakeGet) get(_ context.Context, url string) (web.Raw, error) {
	if err := g.errs[url]; err != nil {
		return web.Raw{}, err
	}
	return g.raws[url], nil
}

func (g fakeGet) env(s web.Searcher) env { return env{searcher: s, get: g.get} }

func recordArgs(dir string, llm *fakeLLM, extra ...string) []string {
	return append([]string{"--fixtures", dir, "--llm", llm.srv.URL + "/v1/", "--model", "m"}, extra...)
}

func htmlRaw(body string) web.Raw {
	return web.Raw{Status: 200, ContentType: "text/html", Body: []byte(body)}
}

func recordQuestion(id string) question {
	return question{ID: id, Category: "facts", Text: "question " + id, Search: true, Expect: []string{"x"}}
}

func TestRecordWritesTheRecording(t *testing.T) {
	llm := newFakeLLM(t, `["q1","q2"]`)
	dir := writeFixture(t, fixture{questions: []question{recordQuestion("a")}})
	s := &fakeSearcher{results: map[string][]web.Result{"q1": hits(u1, u2), "q2": hits(u2, "https://three.example/c")}}
	g := fakeGet{raws: map[string]web.Raw{
		u1: htmlRaw("<p>one</p>"), u2: htmlRaw("<p>two</p>"), "https://three.example/c": htmlRaw("<p>three</p>"),
	}}
	var out, errOut bytes.Buffer
	if code := runWith(append([]string{"--record"}, recordArgs(dir, llm)...), &out, &errOut, g.env(s)); code != 0 {
		t.Fatalf("code %d: %s", code, errOut.String())
	}

	// the request
	var req struct {
		MaxTokens int `json:"max_tokens"`
		Stream    bool
		Kwargs    struct {
			EnableThinking bool `json:"enable_thinking"`
		} `json:"chat_template_kwargs"`
		Messages []struct{ Role, Content string }
	}
	if err := json.Unmarshal(llm.last, &req); err != nil {
		t.Fatal(err)
	}
	// the tool dates the prompt with the day it runs, so compare what follows the date
	_, wantRest, _ := strings.Cut(runpkg.QueriesRequest("m", time.Now(), nil, "question a").Messages[0].Parts[0].Text, ". ")
	_, gotRest, _ := strings.Cut(req.Messages[0].Content, ". ")
	if req.MaxTokens != 100 || req.Kwargs.EnableThinking || req.Stream || len(req.Messages) != 2 ||
		req.Messages[0].Role != "system" || gotRest != wantRest ||
		!strings.HasPrefix(req.Messages[0].Content, "Today is ") {
		t.Errorf("request: %s", llm.last)
	}

	// the recording
	fx, err := loadFixtures(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := fx.questions[0].Queries; len(got) != 2 || got[0] != "q1" || got[1] != "q2" {
		t.Errorf("queries = %v", got)
	}
	recorded, ok, err := fx.loadSerp("a")
	if err != nil || !ok || len(recorded["q1"]) != 2 || len(recorded["q2"]) != 2 {
		t.Errorf("serp = %v, %v, %v", recorded, ok, err)
	}
	if len(fx.index) != 3 {
		t.Errorf("index has %d entries", len(fx.index))
	}
	for url, e := range fx.index {
		if e.Status != 200 || e.File != pageFile(url) {
			t.Errorf("%s: %+v", url, e)
		}
		if body, err := readGzip(filepath.Join(dir, "pages", e.File)); err != nil || !strings.HasPrefix(string(body), "<p>") {
			t.Errorf("%s: %q, %v", url, body, err)
		}
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "serp", "a.json"))
	if !strings.Contains(string(raw), `"title"`) {
		t.Errorf("serp keys: %s", raw)
	}
}

func TestRecordFallsBackWhenTheModelFails(t *testing.T) {
	llm := newFakeLLM(t, "")
	llm.status = http.StatusInternalServerError
	dir := writeFixture(t, fixture{questions: []question{recordQuestion("a")}})
	s := &fakeSearcher{results: map[string][]web.Result{"question a": hits(u1)}}
	g := fakeGet{raws: map[string]web.Raw{u1: htmlRaw("<p>one</p>")}}
	var errOut bytes.Buffer
	if code := runWith(append([]string{"--record"}, recordArgs(dir, llm)...), io.Discard, &errOut, g.env(s)); code != 0 {
		t.Fatalf("code %d: %s", code, errOut.String())
	}
	fx, _ := loadFixtures(dir)
	if got := fx.questions[0].Queries; len(got) != 1 || got[0] != "question a" {
		t.Errorf("queries = %v", got)
	}
}

func TestRecordIndexesFailedPages(t *testing.T) {
	llm := newFakeLLM(t, `["q1"]`)
	dir := writeFixture(t, fixture{questions: []question{recordQuestion("a")}})
	s := &fakeSearcher{results: map[string][]web.Result{"q1": hits(u1, u2)}}
	g := fakeGet{
		raws: map[string]web.Raw{u1: {Status: 404, ContentType: "text/html"}},
		errs: map[string]error{u2: errors.New("connection reset")},
	}
	runWith(append([]string{"--record"}, recordArgs(dir, llm)...), io.Discard, io.Discard, g.env(s))
	fx, _ := loadFixtures(dir)
	if e := fx.index[u1]; e.Status != 404 || e.File != "" || e.ContentType != "text/html" {
		t.Errorf("404: %+v", e)
	}
	if e := fx.index[u2]; e.Status != 0 || e.File != "" || e.Error != "connection reset" {
		t.Errorf("error: %+v", e)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "pages", "*.gz")); len(files) != 0 {
		t.Errorf("files written: %v", files)
	}
}

func TestRecordStopsWhenTurnedAway(t *testing.T) {
	llm := newFakeLLM(t, `["q1"]`)
	dir := writeFixture(t, fixture{questions: []question{recordQuestion("a"), recordQuestion("b"), recordQuestion("c")}})
	s := &fakeSearcher{results: map[string][]web.Result{"q1": hits(u1)}}
	// the first search answers, the next is turned away
	g := fakeGet{raws: map[string]web.Raw{u1: htmlRaw("<p>one</p>")}}
	e := g.env(&turnedAwayAfterFirst{fakeSearcher: s})
	var errOut bytes.Buffer
	code := runWith(append([]string{"--record"}, recordArgs(dir, llm)...), io.Discard, &errOut, e)
	if code != 0 {
		t.Errorf("code %d", code)
	}
	if _, err := os.Stat(filepath.Join(dir, "serp", "a.json")); err != nil {
		t.Errorf("first question: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "serp", "b.json")); err == nil {
		t.Error("second question has a serp file")
	}
	if want := "DuckDuckGo turned the search away; 2 questions left, run --record again later"; !strings.Contains(errOut.String(), want) {
		t.Errorf("stderr = %q", errOut.String())
	}
}

type turnedAwayAfterFirst struct{ *fakeSearcher }

func (s *turnedAwayAfterFirst) Search(ctx context.Context, query string, n int) ([]web.Result, error) {
	if len(s.calls) >= 1 {
		return nil, web.ErrTurnedAway
	}
	return s.fakeSearcher.Search(ctx, query, n)
}

func TestRecordSkipsWhatIsRecorded(t *testing.T) {
	llm := newFakeLLM(t, `["q1"]`)
	dir := writeFixture(t, fixture{
		questions: []question{recordQuestion("a"), recordQuestion("b")},
		serp:      map[string]serp{"a": {"q1": hits(u1)}},
	})
	s := &fakeSearcher{results: map[string][]web.Result{"q1": hits(u1)}}
	runWith(append([]string{"--record"}, recordArgs(dir, llm)...), io.Discard, io.Discard,
		fakeGet{raws: map[string]web.Raw{u1: htmlRaw("<p>x</p>")}}.env(s))
	if llm.calls.Load() != 1 {
		t.Errorf("the model was asked %d times, want 1 (only b)", llm.calls.Load())
	}
}

func TestQueriesLive(t *testing.T) {
	llm := newFakeLLM(t, `["one","two"]`)
	skip := question{ID: "chat", Category: "talk", Text: "hello", Search: false}
	dir := writeFixture(t, fixture{questions: []question{recordQuestion("a"), skip}})
	s := &fakeSearcher{}
	var out bytes.Buffer
	code := runWith(recordArgs(dir, llm, "--queries", "live"), &out, io.Discard, fakeGet{}.env(s))
	if code != 0 || len(s.calls) != 0 {
		t.Fatalf("code %d, searches %v", code, s.calls)
	}
	for _, want := range []string{"a", "search", "one · two", "searched 1/1 of the search questions, skipped 0/1 of the no-search ones"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "serp")); err == nil {
		t.Error("serp folder written")
	}
	if fx, _ := loadFixtures(dir); len(fx.questions[0].Queries) != 0 {
		t.Error("questions.json changed")
	}
}

func TestRecordNeedsTheModel(t *testing.T) {
	var errOut bytes.Buffer
	if code := run([]string{"--record", "--llm", "http://127.0.0.1:1"}, io.Discard, &errOut); code != 2 || !strings.Contains(errOut.String(), "usage") {
		t.Errorf("code %d, %q", code, errOut.String())
	}
}

func TestLiveSendsTheQuestionsHistory(t *testing.T) {
	llm := newFakeLLM(t, `["q"]`)
	q := recordQuestion("a")
	q.History = []turn{{Role: "user", Text: "population of Germany"}, {Role: "assistant", Text: "About 84 million."}}
	q.Text = "and in Romania?"
	dir := writeFixture(t, fixture{questions: []question{q}})
	var out bytes.Buffer
	if code := runWith(recordArgs(dir, llm, "--queries", "live"), &out, io.Discard, fakeGet{}.env(&fakeSearcher{})); code != 0 {
		t.Fatalf("code %d", code)
	}
	var req struct {
		Messages []struct{ Role, Content string }
	}
	if err := json.Unmarshal(llm.last, &req); err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) != 2 || !strings.HasPrefix(req.Messages[0].Content, "Today is ") ||
		!strings.Contains(req.Messages[1].Content, "Conversation so far:") ||
		!strings.Contains(req.Messages[1].Content, "User: population of Germany") {
		t.Errorf("request: %s", llm.last)
	}
}

func TestQueriesLiveCountsSkips(t *testing.T) {
	llm := newFakeLLM(t, "[]")
	skip := question{ID: "chat", Category: "talk", Text: "hello", Search: false}
	dir := writeFixture(t, fixture{questions: []question{recordQuestion("a"), skip}})
	var out bytes.Buffer
	if code := runWith(recordArgs(dir, llm, "--queries", "live"), &out, io.Discard, fakeGet{}.env(&fakeSearcher{})); code != 0 {
		t.Fatalf("code %d", code)
	}
	for _, want := range []string{"skip", "searched 0/1 of the search questions, skipped 1/1 of the no-search ones"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
}

func TestRecordOfASkippedQuestion(t *testing.T) {
	llm := newFakeLLM(t, "[]")
	dir := writeFixture(t, fixture{questions: []question{recordQuestion("a")}})
	s := &fakeSearcher{}
	var errOut bytes.Buffer
	if code := runWith(append([]string{"--record"}, recordArgs(dir, llm)...), io.Discard, &errOut, fakeGet{}.env(s)); code != 0 {
		t.Fatalf("code %d: %s", code, errOut.String())
	}
	fx, err := loadFixtures(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := fx.questions[0].Queries; got == nil || len(got) != 0 {
		t.Errorf("queries = %#v, want an empty list", got)
	}
	b, err := os.ReadFile(filepath.Join(dir, "serp", "a.json"))
	if err != nil || strings.TrimSpace(string(b)) != "{}" || len(s.calls) != 0 {
		t.Errorf("serp %q (%v), searches %v", b, err, s.calls)
	}
}
