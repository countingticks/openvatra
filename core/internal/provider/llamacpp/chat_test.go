package llamacpp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/countingticks/openvatra/core/internal/provider"
)

// upstream is a fake llama-server: a scripted /v1/chat/completions.
type upstream struct {
	mu       sync.Mutex
	requests []string                                            // completion request bodies, in order
	handler  func(n int, w http.ResponseWriter, r *http.Request) // n = 0 for the first completion request
}

func (u *upstream) start(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		u.mu.Lock()
		n := len(u.requests)
		u.requests = append(u.requests, string(body))
		u.mu.Unlock()
		u.handler(n, w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (u *upstream) bodies() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.requests)
}

func sse(w http.ResponseWriter, lines ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, l := range lines {
		fmt.Fprintf(w, "data: %s\n\n", l)
	}
	w.(http.Flusher).Flush()
}

// completeWith runs one Complete for model "qwen" against up and collects the deltas.
func completeWith(t *testing.T, up *upstream, req provider.Request) ([]provider.Delta, provider.Result, error) {
	t.Helper()
	url := up.start(t)
	p := newServerProvider(&eventLog{}, func(string) string { return url })
	if req.Model == "" {
		req.Model = "qwen"
	}
	var deltas []provider.Delta
	res, err := p.Complete(context.Background(), req, func(d provider.Delta) { deltas = append(deltas, d) })
	return deltas, res, err
}

func hello() provider.Request {
	return provider.Request{Messages: []provider.Message{provider.TextMessage("user", "hi")}}
}

func textOf(parts []provider.Part) string {
	var b strings.Builder
	for _, p := range parts {
		if p.Kind == provider.PartText {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

func TestCompleteStreamsReasoningThenText(t *testing.T) {
	up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) {
		sse(w,
			`{"choices":[{"delta":{"reasoning_content":"hmm "}}]}`,
			`{"choices":[{"delta":{"reasoning_content":"ok"}}]}`,
			`{"choices":[{"delta":{"content":"Hel"}}]}`,
			`{"choices":[{"delta":{"content":"lo"}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":7},"timings":{"predicted_per_second":42.5}}`,
			`[DONE]`)
	}}
	deltas, res, err := completeWith(t, up, hello())
	if err != nil {
		t.Fatal(err)
	}
	wantDeltas := []provider.Delta{
		{Kind: provider.PartReasoning, Text: "hmm "}, {Kind: provider.PartReasoning, Text: "ok"},
		{Kind: provider.PartText, Text: "Hel"}, {Kind: provider.PartText, Text: "lo"},
	}
	if !slices.Equal(deltas, wantDeltas) {
		t.Fatalf("deltas = %+v", deltas)
	}
	wantParts := []provider.Part{{Kind: provider.PartReasoning, Text: "hmm ok"}, {Kind: provider.PartText, Text: "Hello"}}
	if !slices.Equal(res.Parts, wantParts) {
		t.Fatalf("parts = %+v", res.Parts)
	}
	u := res.Usage
	if !u.Exact || u.PromptTokens != 20 || u.AnswerTokens != 7 || u.TokensPerSecond != 42.5 || res.Stop != provider.StopEnd {
		t.Fatalf("result = %+v", res)
	}
}

func TestCompleteReportsPromptProgress(t *testing.T) {
	up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) {
		sse(w,
			`{"choices":[{"index":0,"delta":{"role":"assistant","content":null}}],"prompt_progress":{"total":5050,"cache":5043,"processed":5043,"time_ms":14}}`,
			`{"choices":[{"index":0,"delta":{"role":"assistant","content":null}}],"prompt_progress":{"total":5050,"cache":5043,"processed":5050,"time_ms":20}}`,
			`{"choices":[{"delta":{"content":"ok"}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":5050,"completion_tokens":1}}`,
			`[DONE]`)
	}}
	deltas, res, err := completeWith(t, up, hello())
	if err != nil {
		t.Fatal(err)
	}
	want := []provider.Delta{
		{Progress: &provider.Progress{Processed: 5043, Total: 5050, Cached: 5043}},
		{Progress: &provider.Progress{Processed: 5050, Total: 5050, Cached: 5043}},
		{Kind: provider.PartText, Text: "ok"},
	}
	if !reflect.DeepEqual(deltas, want) {
		t.Fatalf("deltas = %+v", deltas)
	}
	if !slices.Equal(res.Parts, []provider.Part{{Kind: provider.PartText, Text: "ok"}}) {
		t.Fatalf("parts = %+v", res.Parts)
	}
	if res.Usage.CachedPromptTokens != 5043 {
		t.Fatalf("cached = %d, want 5043", res.Usage.CachedPromptTokens)
	}
}

func TestCompleteReportsCachedPromptTokens(t *testing.T) {
	progress := `{"choices":[{"delta":{"role":"assistant","content":null}}],"prompt_progress":{"total":50,"cache":30,"processed":50,"time_ms":1}}`
	timings := `{"choices":[],"timings":{"cache_n":12,"predicted_per_second":9}}`
	for _, tc := range []struct {
		name   string
		chunks []string
		want   int
	}{
		{"timings only", []string{timings, `[DONE]`}, 12},
		{"progress wins over timings", []string{progress, timings, `[DONE]`}, 30},
		{"neither", []string{`{"choices":[{"delta":{"content":"a"}}]}`, `[DONE]`}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) { sse(w, tc.chunks...) }}
			_, res, err := completeWith(t, up, hello())
			if err != nil || res.Usage.CachedPromptTokens != tc.want {
				t.Fatalf("cached = %d, err %v; want %d", res.Usage.CachedPromptTokens, err, tc.want)
			}
		})
	}
}

func TestCompleteWithoutUsageIsNotExact(t *testing.T) {
	up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) {
		sse(w, `{"choices":[{"delta":{"content":"a"}}]}`, `[DONE]`)
	}}
	_, res, err := completeWith(t, up, hello())
	if err != nil || res.Usage.Exact || res.Usage.PromptTokens != 0 || res.Usage.AnswerTokens != 0 {
		t.Fatalf("result = %+v, %v", res, err)
	}
}

func requestKeys(t *testing.T, body string) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("request body %q: %v", body, err)
	}
	return m
}

func TestCompletePlainRequestBody(t *testing.T) {
	up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) { sse(w, `[DONE]`) }}
	if _, _, err := completeWith(t, up, hello()); err != nil {
		t.Fatal(err)
	}
	m := requestKeys(t, up.bodies()[0])
	if _, ok := m["chat_template_kwargs"]; ok {
		t.Fatalf("chat_template_kwargs sent without NoThinking: %s", up.bodies()[0])
	}
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"cache_prompt", "messages", "model", "return_progress", "stream", "stream_options"}) {
		t.Fatalf("keys = %v", keys)
	}
	if string(m["model"]) != `"qwen"` || string(m["messages"]) != `[{"role":"user","content":"hi"}]` ||
		string(m["cache_prompt"]) != "false" || string(m["stream"]) != "true" || string(m["return_progress"]) != "true" || string(m["stream_options"]) != `{"include_usage":true}` {
		t.Fatalf("body = %s", up.bodies()[0])
	}
}

func TestCompleteWithACacheKeyLeavesCachingOn(t *testing.T) {
	up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) { sse(w, `[DONE]`) }}
	req := hello()
	req.CacheKey = "c1"
	if _, _, err := completeWith(t, up, req); err != nil {
		t.Fatal(err)
	}
	if _, ok := requestKeys(t, up.bodies()[0])["cache_prompt"]; ok {
		t.Fatalf("cache_prompt sent with a cache key: %s", up.bodies()[0])
	}
}

func TestCompleteNoThinkingTurnsThinkingOff(t *testing.T) {
	up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) { sse(w, `[DONE]`) }}
	req := hello()
	req.NoThinking = true
	if _, _, err := completeWith(t, up, req); err != nil {
		t.Fatal(err)
	}
	m := requestKeys(t, up.bodies()[0])
	if string(m["chat_template_kwargs"]) != `{"enable_thinking":false}` {
		t.Fatalf("body = %s", up.bodies()[0])
	}
}

func TestCompleteSendsReasoningEffort(t *testing.T) {
	tests := []struct {
		name       string
		noThinking bool
		want       string
	}{
		{"effort alone", false, `{"reasoning_effort":"high"}`},
		{"with no thinking", true, `{"enable_thinking":false,"reasoning_effort":"high"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) { sse(w, `[DONE]`) }}
			req := hello()
			req.NoThinking, req.Effort = tc.noThinking, "high"
			if _, _, err := completeWith(t, up, req); err != nil {
				t.Fatal(err)
			}
			if got := string(requestKeys(t, up.bodies()[0])["chat_template_kwargs"]); got != tc.want {
				t.Fatalf("chat_template_kwargs = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestCompleteSendsMaxOutAndTemperature(t *testing.T) {
	up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) { sse(w, `[DONE]`) }}
	temp := 0.25
	req := hello()
	req.MaxOut, req.Sampling.Temperature = 128, &temp
	if _, _, err := completeWith(t, up, req); err != nil {
		t.Fatal(err)
	}
	m := requestKeys(t, up.bodies()[0])
	if string(m["max_tokens"]) != "128" || string(m["temperature"]) != "0.25" {
		t.Fatalf("body = %s", up.bodies()[0])
	}
	if _, ok := m["top_p"]; ok {
		t.Fatalf("top_p sent though unset: %s", up.bodies()[0])
	}
}

func TestCompleteSendsEverySamplingFieldThatIsSet(t *testing.T) {
	keys := []string{"temperature", "top_p", "min_p", "repeat_penalty", "top_k", "seed"}
	f := func(v float64) *float64 { return &v }
	topK, seed := 0, int64(7)
	for name, tc := range map[string]struct {
		s    provider.Sampling
		want map[string]string
	}{
		"all set": {
			provider.Sampling{Temperature: f(0.5), TopP: f(0.9), MinP: f(0), RepeatPenalty: f(1.1), TopK: &topK, Seed: &seed},
			map[string]string{"temperature": "0.5", "top_p": "0.9", "min_p": "0", "repeat_penalty": "1.1", "top_k": "0", "seed": "7"},
		},
		"none set": {provider.Sampling{}, map[string]string{}},
	} {
		t.Run(name, func(t *testing.T) {
			up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) { sse(w, `[DONE]`) }}
			req := hello()
			req.Sampling = tc.s
			if _, _, err := completeWith(t, up, req); err != nil {
				t.Fatal(err)
			}
			m := requestKeys(t, up.bodies()[0])
			for _, k := range keys {
				if got, ok := m[k]; string(got) != tc.want[k] || ok != (tc.want[k] != "") {
					t.Fatalf("%s = %q (present %v), want %q: %s", k, got, ok, tc.want[k], up.bodies()[0])
				}
			}
		})
	}
}

func TestCompleteSendsDRYOnlyWhenAsked(t *testing.T) {
	for _, dry := range []bool{false, true} {
		up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) { sse(w, `[DONE]`) }}
		req := hello()
		req.Sampling.DRY = dry
		if _, _, err := completeWith(t, up, req); err != nil {
			t.Fatal(err)
		}
		m := requestKeys(t, up.bodies()[0])
		if !dry {
			if _, ok := m["dry_multiplier"]; ok {
				t.Fatalf("DRY sent though not asked: %s", up.bodies()[0])
			}
			continue
		}
		if string(m["dry_multiplier"]) != "0.8" || string(m["dry_base"]) != "1.75" ||
			string(m["dry_allowed_length"]) != "2" || string(m["dry_penalty_last_n"]) != "4096" {
			t.Fatalf("body = %s", up.bodies()[0])
		}
	}
}

func TestCompleteLeavesReasoningOutOfHistory(t *testing.T) {
	up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) { sse(w, `[DONE]`) }}
	req := provider.Request{Messages: []provider.Message{
		provider.TextMessage("user", "one"),
		{Role: "assistant", Parts: []provider.Part{{Kind: provider.PartReasoning, Text: "SECRET"}, {Kind: provider.PartText, Text: "a"}}},
		provider.TextMessage("user", "two"),
	}}
	if _, _, err := completeWith(t, up, req); err != nil {
		t.Fatal(err)
	}
	if b := up.bodies()[0]; strings.Contains(b, "SECRET") || !strings.Contains(b, `{"role":"assistant","content":"a"}`) {
		t.Fatalf("body = %s", b)
	}
}

func TestCompleteImagePartFailsBeforeSending(t *testing.T) {
	up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) { sse(w, `[DONE]`) }}
	req := provider.Request{Messages: []provider.Message{
		provider.TextMessage("system", "s"),
		{Role: "user", Parts: []provider.Part{{Kind: provider.PartText, Text: "look"}, {Kind: provider.PartImage, Ref: "a.png"}}},
	}}
	_, _, err := completeWith(t, up, req)
	if err == nil || err.Error() != "unsupported part kind 2 in message 1" {
		t.Fatalf("err = %v", err)
	}
	if n := len(up.bodies()); n != 0 {
		t.Fatalf("%d requests reached the server", n)
	}
}

// completeImages runs one Complete for model "qwen" against up, image parts read by image.
func completeImages(t *testing.T, up *upstream, image func(context.Context, string) (string, []byte, error), req provider.Request) error {
	t.Helper()
	p := newImageProvider(up.start(t), image)
	req.Model = "qwen"
	_, err := p.Complete(context.Background(), req, func(provider.Delta) {})
	return err
}

// lastContent is the content of the last message of a request body, as JSON.
func lastContent(t *testing.T, body string) string {
	t.Helper()
	var b struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &b); err != nil || len(b.Messages) == 0 {
		t.Fatalf("body %s: %v", body, err)
	}
	return string(b.Messages[len(b.Messages)-1].Content)
}

func TestCompleteSendsImagePartsAsDataURLs(t *testing.T) {
	png := []byte("\x89PNG fake bytes")
	image := func(_ context.Context, ref string) (string, []byte, error) {
		switch ref {
		case "a":
			return "image/png", png, nil
		case "gone":
			return "", nil, provider.ErrImageGone
		}
		return "", nil, errors.New("disk on fire")
	}
	done := func(_ int, w http.ResponseWriter, _ *http.Request) { sse(w, `[DONE]`) }
	user := func(parts ...provider.Part) provider.Request {
		return provider.Request{Messages: []provider.Message{provider.TextMessage("system", "s"), {Role: "user", Parts: parts}}}
	}
	img := func(ref string) provider.Part {
		return provider.Part{Kind: provider.PartImage, Ref: ref, Text: "a.png"}
	}
	text := func(s string) provider.Part { return provider.Part{Kind: provider.PartText, Text: s} }

	t.Run("an image then a text is a two-item content array", func(t *testing.T) {
		up := &upstream{handler: done}
		if err := completeImages(t, up, image, user(img("a"), text("look"))); err != nil {
			t.Fatal(err)
		}
		want := `[{"type":"image_url","image_url":{"url":"data:image/png;base64,` + base64.StdEncoding.EncodeToString(png) +
			`"}},{"type":"text","text":"look"}]`
		if got := lastContent(t, up.bodies()[0]); got != want {
			t.Fatalf("content = %s\nwant      %s", got, want)
		}
	})
	t.Run("text parts alone stay a plain string", func(t *testing.T) {
		up := &upstream{handler: done}
		if err := completeImages(t, up, image, user(text("one "), text("two"))); err != nil {
			t.Fatal(err)
		}
		if got := lastContent(t, up.bodies()[0]); got != `"one two"` {
			t.Fatalf("content = %s", got)
		}
	})
	t.Run("an image whose file is gone is sent as a line saying so", func(t *testing.T) {
		up := &upstream{handler: done}
		if err := completeImages(t, up, image, user(img("gone"), text("look"))); err != nil {
			t.Fatal(err)
		}
		want := `[{"type":"text","text":"[image: a.png] (this file is no longer available)"},{"type":"text","text":"look"}]`
		if got := lastContent(t, up.bodies()[0]); got != want {
			t.Fatalf("content = %s", got)
		}
	})
	t.Run("any other read error fails before sending", func(t *testing.T) {
		up := &upstream{handler: done}
		err := completeImages(t, up, image, user(img("broken"), text("look")))
		if err == nil || !strings.Contains(err.Error(), "image broken: disk on fire") {
			t.Fatalf("err = %v", err)
		}
		if n := len(up.bodies()); n != 0 {
			t.Fatalf("%d requests reached the server", n)
		}
	})
}

func TestCompleteNon200(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   func(error) bool
	}{
		{"context exceeded", http.StatusBadRequest, `{"error":{"type":"exceed_context_size_error","message":"too long"}}`,
			func(err error) bool { return errors.Is(err, provider.ErrContextExceeded) }},
		{"server error", http.StatusInternalServerError, `oops`,
			func(err error) bool { return err != nil && err.Error() == "model server answered 500" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				fmt.Fprint(w, tt.body)
			}}
			if _, _, err := completeWith(t, up, hello()); !tt.want(err) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestCompleteErrorChunkKeepsTextSoFar(t *testing.T) {
	up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) {
		sse(w, `{"choices":[{"delta":{"content":"par"}}]}`, `{"error":{"message":"boom","type":"server_error"}}`)
	}}
	_, res, err := completeWith(t, up, hello())
	if err == nil || err.Error() != "model error: boom" || textOf(res.Parts) != "par" {
		t.Fatalf("result = %+v, err = %v", res, err)
	}
}

func TestCompleteAssemblesToolCallFragments(t *testing.T) {
	up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) {
		sse(w,
			`{"choices":[{"delta":{"content":"Let me look."}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"search","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"q\":"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"cats\"}"}}]},"finish_reason":"tool_calls"}]}`,
			`[DONE]`)
	}}
	_, res, err := completeWith(t, up, hello())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Parts) != 2 || res.Parts[1].Kind != provider.PartToolCall {
		t.Fatalf("parts = %+v", res.Parts)
	}
	c := res.Parts[1].Call
	if c.ID != "call_1" || c.Name != "search" || string(c.Arguments) != `{"q":"cats"}` || res.Stop != provider.StopToolCalls {
		t.Fatalf("call = %+v, stop = %v", c, res.Stop)
	}
}

func TestCompleteFinishLengthIsStopLength(t *testing.T) {
	up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) {
		sse(w, `{"choices":[{"delta":{"content":"cut"},"finish_reason":"length"}]}`, `[DONE]`)
	}}
	if _, res, err := completeWith(t, up, hello()); err != nil || res.Stop != provider.StopLength {
		t.Fatalf("result = %+v, %v", res, err)
	}
}

func TestCompleteCancelKeepsPartialText(t *testing.T) {
	up := &upstream{handler: func(_ int, w http.ResponseWriter, r *http.Request) {
		sse(w, `{"choices":[{"delta":{"content":"half"}}]}`)
		<-r.Context().Done() // the model keeps "thinking" until we hang up
	}}
	url := up.start(t)
	p := newServerProvider(&eventLog{}, func(string) string { return url })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res, err := p.Complete(ctx, provider.Request{Model: "qwen", Messages: hello().Messages}, func(provider.Delta) { cancel() })
	if err != nil || res.Stop != provider.StopCancelled || textOf(res.Parts) != "half" {
		t.Fatalf("result = %+v, %v", res, err)
	}
}

func TestCompleteStreamCutBeforeDone(t *testing.T) {
	up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) {
		sse(w, `{"choices":[{"delta":{"content":"par"}}]}`)
	}}
	_, res, err := completeWith(t, up, hello())
	if err == nil || err.Error() != "stream ended early" || textOf(res.Parts) != "par" {
		t.Fatalf("result = %+v, %v", res, err)
	}
}

func TestCompleteUnknownModelSendsNothing(t *testing.T) {
	up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) { sse(w, `[DONE]`) }}
	req := hello()
	req.Model = "missing"
	if _, _, err := completeWith(t, up, req); !errors.Is(err, provider.ErrUnknownModel) {
		t.Fatalf("err = %v", err)
	}
	if n := len(up.bodies()); n != 0 {
		t.Fatalf("%d requests reached the server", n)
	}
}

// answerAt is a handler that finishes every answer with the speed speeds[n] (0 = no timings at all).
func answerAt(speeds ...float64) *upstream {
	return &upstream{handler: func(n int, w http.ResponseWriter, _ *http.Request) {
		last := `{"choices":[],"usage":{"prompt_tokens":1,"completion_tokens":1}}`
		if speeds[n] > 0 {
			last = fmt.Sprintf(`{"choices":[],"timings":{"predicted_per_second":%v}}`, speeds[n])
		}
		sse(w, `{"choices":[{"delta":{"content":"hi"}}]}`, last, `[DONE]`)
	}}
}

// recordingServer is a provider answering from up, with what it records collected in the returned recorder.
func recordingServer(t *testing.T, up *upstream) (*Provider, *recorder) {
	t.Helper()
	url := up.start(t)
	rec := &recorder{}
	p := newServerProvider(&eventLog{}, func(string) string { return url })
	p.cfg.Record = rec.record
	return p, rec
}

func answer(t *testing.T, p *Provider, model string) {
	t.Helper()
	req := hello()
	req.Model = model
	if _, err := p.Complete(context.Background(), req, func(provider.Delta) {}); err != nil {
		t.Fatal(err)
	}
}

func speedsOf(ms []Measurement) []float64 {
	out := make([]float64, len(ms))
	for i, m := range ms {
		out[i] = m.TokensPerSecond
	}
	return out
}

func TestCompleteRecordsTheMedianOfTheLastAnswers(t *testing.T) {
	cases := map[string]struct {
		speeds []float64
		want   []float64
	}{
		"three answers":                  {[]float64{10, 30, 20}, []float64{10, 20, 20}},
		"six answers keep the last five": {[]float64{10, 20, 30, 40, 50, 60}, []float64{10, 15, 20, 25, 30, 40}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			p, rec := recordingServer(t, answerAt(tc.speeds...))
			for range tc.speeds {
				answer(t, p, "qwen")
			}
			got := rec.all()
			if !slices.Equal(speedsOf(got), tc.want) || got[0].Spec.Model != "qwen" {
				t.Fatalf("recorded %+v, want speeds %v", got, tc.want)
			}
			// No draft_n: every answer is plain, so plain is the overall median.
			if !slices.Equal(plainSpeedsOf(got), tc.want) {
				t.Fatalf("recorded plain speeds %v, want %v", plainSpeedsOf(got), tc.want)
			}
		})
	}
}

// answerWith is answerAt that also reports drafts[n] as the answer's draft_n.
func answerWith(speeds []float64, drafts []int) *upstream {
	return &upstream{handler: func(n int, w http.ResponseWriter, _ *http.Request) {
		last := fmt.Sprintf(`{"choices":[],"timings":{"predicted_per_second":%v,"draft_n":%d}}`, speeds[n], drafts[n])
		sse(w, `{"choices":[{"delta":{"content":"hi"}}]}`, last, `[DONE]`)
	}}
}

func plainSpeedsOf(ms []Measurement) []float64 {
	out := make([]float64, len(ms))
	for i, m := range ms {
		out[i] = m.PlainTokensPerSecond
	}
	return out
}

func TestCompleteRecordsThePlainSpeedOfAnswersWithNoDrafts(t *testing.T) {
	cases := map[string]struct {
		speeds           []float64
		drafts           []int
		overall, plainly []float64
	}{
		"drafted answers stay out of plain": {[]float64{60, 400, 70}, []int{0, 120, 0},
			[]float64{60, 230, 70}, []float64{60, 60, 65}},
		"no plain answer yet": {[]float64{400}, []int{50}, []float64{400}, []float64{0}},
		"seven plain answers keep five": {[]float64{10, 20, 30, 40, 50, 60, 70}, []int{0, 0, 0, 0, 0, 0, 0},
			[]float64{10, 15, 20, 25, 30, 40, 50}, []float64{10, 15, 20, 25, 30, 40, 50}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			p, rec := recordingServer(t, answerWith(tc.speeds, tc.drafts))
			for range tc.speeds {
				answer(t, p, "qwen")
			}
			got := rec.all()
			if !slices.Equal(speedsOf(got), tc.overall) || !slices.Equal(plainSpeedsOf(got), tc.plainly) {
				t.Fatalf("recorded speeds %v, plain %v; want %v, %v", speedsOf(got), plainSpeedsOf(got), tc.overall, tc.plainly)
			}
		})
	}
}

func TestCompleteRecordsNothingForAnswersWithoutASpeed(t *testing.T) {
	up := &upstream{handler: func(n int, w http.ResponseWriter, r *http.Request) {
		switch n {
		case 0: // no timings
			sse(w, `{"choices":[{"delta":{"content":"hi"}}]}`, `[DONE]`)
		case 1: // the server fails
			http.Error(w, "boom", http.StatusInternalServerError)
		default: // cancelled mid-stream, with a speed already reported
			sse(w, `{"choices":[{"delta":{"content":"half"}}],"timings":{"predicted_per_second":50}}`)
			<-r.Context().Done()
		}
	}}
	p, rec := recordingServer(t, up)
	answer(t, p, "qwen")
	req := hello()
	req.Model = "qwen"
	if _, err := p.Complete(context.Background(), req, func(provider.Delta) {}); err == nil {
		t.Fatal("a 500 answer did not fail")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := p.Complete(ctx, req, func(provider.Delta) { cancel() }); err != nil {
		t.Fatal(err)
	}
	if got := rec.all(); len(got) != 0 {
		t.Fatalf("recorded %+v, want nothing", got)
	}
}

func TestCompleteStartsANewListAfterTheModelReloads(t *testing.T) {
	p, rec := recordingServer(t, answerAt(10, 20, 30))
	answer(t, p, "qwen")
	answer(t, p, "other") // unloads qwen
	answer(t, p, "qwen")
	if got := speedsOf(rec.all()); !slices.Equal(got, []float64{10, 20, 30}) {
		t.Fatalf("recorded speeds %v, want each answer's own", got)
	}
}

// answerOf sends an answer of the given tokens and draft_n at 70 tokens per second; tokens < 0 sends no usage.
func answerOf(tokens, drafts int) *upstream {
	return &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) {
		usage := ""
		if tokens >= 0 {
			usage = fmt.Sprintf(`"usage":{"prompt_tokens":1,"completion_tokens":%d},`, tokens)
		}
		last := fmt.Sprintf(`{"choices":[],%s"timings":{"predicted_per_second":70,"draft_n":%d}}`, usage, drafts)
		sse(w, `{"choices":[{"delta":{"content":"hi"}}]}`, last, `[DONE]`)
	}}
}

func TestCompleteRecordsLongAnswersAsSamples(t *testing.T) {
	cases := map[string]struct {
		tokens, drafts int
		sample         float64
		drafted        bool
	}{
		"64 tokens, no drafts": {64, 0, 70, false},
		"64 tokens, drafted":   {64, 10, 70, true},
		"63 tokens":            {63, 0, 0, false},
		"no usage":             {-1, 0, 0, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			p, rec := recordingServer(t, answerOf(tc.tokens, tc.drafts))
			answer(t, p, "qwen")
			got := rec.all()
			if len(got) != 1 || got[0].SampleTokensPerSecond != tc.sample || got[0].Drafted != tc.drafted || got[0].TokensPerSecond != 70 {
				t.Fatalf("recorded %+v, want sample %v drafted %v and the median 70", got, tc.sample, tc.drafted)
			}
		})
	}
}

func TestSpeculationSlower(t *testing.T) {
	plain := []float64{76, 76, 76, 76, 76}
	cases := map[string]struct {
		drafted, plain []float64
		want           bool
	}{
		"clearly slower":    {[]float64{65, 65, 65, 65, 65}, plain, true},
		"close to plain":    {[]float64{70, 70, 70, 70, 70}, plain, false},
		"one clear win":     {[]float64{60, 60, 60, 60, 600}, plain, false},
		"four drafted":      {[]float64{65, 65, 65, 65}, plain, false},
		"four plain":        {[]float64{65, 65, 65, 65, 65}, []float64{76, 76, 76, 76}, false},
		"no samples at all": {nil, nil, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := SpeculationSlower(tc.drafted, tc.plain); got != tc.want {
				t.Fatalf("SpeculationSlower = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCompleteSendsTheThinkingBudget(t *testing.T) {
	budget := func(n int) func(string) *int { return func(string) *int { return &n } }
	tests := []struct {
		name   string
		budget func(string) *int
		want   string // "" = neither key
	}{
		{"1024", budget(1024), "1024"},
		{"0", budget(0), "0"},
		{"unlimited", func(string) *int { return nil }, ""},
		{"no function", nil, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) { sse(w, `[DONE]`) }}
			p := newServerProvider(&eventLog{}, func(string) string { return up.start(t) })
			p.cfg.ThinkingBudget = tc.budget
			req := hello()
			req.Model = "qwen"
			if _, err := p.Complete(context.Background(), req, func(provider.Delta) {}); err != nil {
				t.Fatal(err)
			}
			m := requestKeys(t, up.bodies()[0])
			tokens, hasTokens := m["thinking_budget_tokens"]
			message, hasMessage := m["reasoning_budget_message"]
			if tc.want == "" {
				if hasTokens || hasMessage {
					t.Fatalf("body = %s, want neither key", up.bodies()[0])
				}
				return
			}
			if string(tokens) != tc.want || string(message) != `"Answer now."` {
				t.Fatalf("body = %s, want budget %s", up.bodies()[0], tc.want)
			}
		})
	}
	t.Run("asked about the request's model", func(t *testing.T) {
		up := &upstream{handler: func(_ int, w http.ResponseWriter, _ *http.Request) { sse(w, `[DONE]`) }}
		p := newServerProvider(&eventLog{}, func(string) string { return up.start(t) })
		var asked []string
		p.cfg.ThinkingBudget = func(model string) *int { asked = append(asked, model); return nil }
		req := hello()
		req.Model = "qwen"
		if _, err := p.Complete(context.Background(), req, func(provider.Delta) {}); err != nil {
			t.Fatal(err)
		}
		if !equal(asked, []string{"qwen"}) {
			t.Fatalf("asked about %v, want [qwen]", asked)
		}
	})
}
