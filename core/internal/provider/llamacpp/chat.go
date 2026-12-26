package llamacpp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/countingticks/openvatra/core/internal/provider"
)

var _ provider.Chat = (*Provider)(nil)

type wireMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"` // a string, or []wireContent when the message has image parts
}

// wireContent is one item of an OpenAI content array: a text or an image_url.
type wireContent struct {
	Type     string   `json:"type"`
	Text     string   `json:"text,omitempty"`
	ImageURL *wireURL `json:"image_url,omitempty"`
}

type wireURL struct {
	URL string `json:"url"`
}

type wireUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

type wireTimings struct {
	PredictedPerSecond float64 `json:"predicted_per_second"`
	DraftN             int     `json:"draft_n"`   // tokens drafted for this answer; absent = 0
	CacheN             int     `json:"cache_n"`   // prompt tokens read from the server's cache
	PromptN            int     `json:"prompt_n"`  // prompt tokens read, without the cached ones
	PromptMs           float64 `json:"prompt_ms"` // how long reading them took
}

type wireToolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type chunk struct {
	Choices []struct {
		Delta struct {
			Content   string         `json:"content"`
			Reasoning string         `json:"reasoning_content"`
			ToolCalls []wireToolCall `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	PromptProgress *struct {
		Total     int `json:"total"`
		Cache     int `json:"cache"`
		Processed int `json:"processed"`
	} `json:"prompt_progress"`
	Usage   *wireUsage   `json:"usage"`
	Timings *wireTimings `json:"timings"`
	Error   *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

// dryWindow is how many of the last tokens DRY looks back over.
const dryWindow = 4096

// Complete streams one answer from llama-server. It holds the chat slot for req.Model until it returns, so the model
// is never swapped out mid-answer.
func (p *Provider) Complete(ctx context.Context, req provider.Request, emit func(provider.Delta)) (provider.Result, error) {
	msgs, err := wireMessages(ctx, req.Messages, p.cfg.Image)
	if err != nil {
		return provider.Result{}, err
	}
	var thinkingBudget *int
	if p.cfg.ThinkingBudget != nil {
		thinkingBudget = p.cfg.ThinkingBudget(req.Model)
	}
	l, release, err := p.acquire(ctx, provider.KindChat, req.Model)
	if err != nil {
		return provider.Result{}, err
	}
	defer release()
	if err := p.beginCall(ctx, l, req.CacheKey, req.Private, req.ChatFollows); err != nil {
		return provider.Result{}, err
	}
	s, ok := &stream{emit: emit}, false
	defer func() { p.endCall(l, req, s, ok) }()
	base := l.inst.BaseURL()

	body := map[string]any{
		"model": req.Model, "messages": msgs, "stream": true,
		"stream_options": map[string]bool{"include_usage": true}, "return_progress": true,
	}
	if req.CacheKey == "" {
		body["cache_prompt"] = false // one-off calls would push the chats' prompts out of the server's cache
	}
	if req.MaxOut > 0 {
		body["max_tokens"] = req.MaxOut
	}
	if thinkingBudget != nil {
		// llama.cpp ignores these for a model without thinking tags and while thinking is off.
		body["thinking_budget_tokens"] = *thinkingBudget
		body["reasoning_budget_message"] = "Answer now."
	}
	kwargs := map[string]any{}
	if req.NoThinking {
		kwargs["enable_thinking"] = false
	}
	if req.Effort != "" {
		kwargs["reasoning_effort"] = req.Effort
	}
	if len(kwargs) > 0 {
		body["chat_template_kwargs"] = kwargs
	}
	if req.Sampling.Temperature != nil {
		body["temperature"] = *req.Sampling.Temperature
	}
	if req.Sampling.TopP != nil {
		body["top_p"] = *req.Sampling.TopP
	}
	if req.Sampling.MinP != nil {
		body["min_p"] = *req.Sampling.MinP
	}
	if req.Sampling.RepeatPenalty != nil {
		body["repeat_penalty"] = *req.Sampling.RepeatPenalty
	}
	if req.Sampling.TopK != nil {
		body["top_k"] = *req.Sampling.TopK
	}
	if req.Sampling.Seed != nil {
		body["seed"] = *req.Sampling.Seed
	}
	if req.Sampling.DRY {
		// llama.cpp's suggested DRY values; the window covers a long repeated block, its default of 64 tokens does not.
		body["dry_multiplier"], body["dry_base"], body["dry_allowed_length"] = 0.8, 1.75, 2
		body["dry_penalty_last_n"] = dryWindow
	}
	if len(req.Schema) > 0 {
		// llama-server constrains the answer's text to the schema; a server that refuses it fails the call.
		body["response_format"] = map[string]any{"type": "json_schema", "json_schema": map[string]any{"schema": req.Schema}}
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, len(req.Tools))
		for i, t := range req.Tools {
			tools[i] = map[string]any{"type": "function", "function": map[string]any{
				"name": t.Name, "description": t.Description, "parameters": t.Parameters,
			}}
		}
		body["tools"] = tools
	}
	b, _ := json.Marshal(body)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/chat/completions", bytes.NewReader(b))
	if err != nil {
		return provider.Result{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")

	s.sent = time.Now()
	err = s.read(p.cfg.Client, httpReq)
	res := s.result()
	ok = err == nil || ctx.Err() != nil
	if ctx.Err() != nil {
		// Stop: what arrived so far is the answer. The request context closed the connection, so the server sees it.
		res.Stop = provider.StopCancelled
		return res, nil
	}
	if err == nil && res.Usage.TokensPerSecond > 0 {
		p.recordSpeed(l, res.Usage.TokensPerSecond, s.drafts, res.Usage.AnswerTokens)
	}
	return res, err
}

// wireMessages flattens messages to llama-server's role/content form: a string, or a content array in part order
// when a message has image parts. image reads an image part's bytes; nil = image parts are unsupported. Reasoning is
// never sent back to the model.
func wireMessages(ctx context.Context, in []provider.Message, image func(ctx context.Context, ref string) (string, []byte, error)) ([]wireMessage, error) {
	out := make([]wireMessage, len(in))
	for i, m := range in {
		var items []wireContent
		var text strings.Builder
		hasImage := false
		flush := func() {
			if text.Len() > 0 {
				items = append(items, wireContent{Type: "text", Text: text.String()})
				text.Reset()
			}
		}
		for _, part := range m.Parts {
			switch {
			case part.Kind == provider.PartText:
				text.WriteString(part.Text)
			case part.Kind == provider.PartReasoning:
			case part.Kind == provider.PartImage && image != nil:
				hasImage = true
				mime, data, err := image(ctx, part.Ref)
				if err != nil && !errors.Is(err, provider.ErrImageGone) {
					return nil, fmt.Errorf("image %s: %w", part.Ref, err)
				}
				flush()
				if err != nil {
					items = append(items, wireContent{Type: "text", Text: "[image: " + part.Text + "] (this file is no longer available)"})
					continue
				}
				url := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
				items = append(items, wireContent{Type: "image_url", ImageURL: &wireURL{URL: url}})
			default:
				return nil, fmt.Errorf("unsupported part kind %d in message %d", part.Kind, i)
			}
		}
		if !hasImage {
			out[i] = wireMessage{Role: m.Role, Content: text.String()}
			continue
		}
		flush()
		out[i] = wireMessage{Role: m.Role, Content: items}
	}
	return out, nil
}

// stream is one answer being read.
type stream struct {
	sent   time.Time
	emit   func(provider.Delta)
	parts  []provider.Part
	first  time.Time // first reasoning or text delta
	usage  *wireUsage
	tps    float64
	drafts int // the last timings' draft_n: tokens drafted for this answer
	// cachedProgress is the last prompt_progress' cache (progress says whether one came); cachedTimings the last
	// timings' cache_n.
	cachedProgress, cachedTimings int
	progress                      bool
	processed                     int     // the last prompt_progress' processed
	timed                         bool    // timings came; promptN and promptMs are the last ones'
	promptN                       int     // prompt tokens read, without the cached ones
	promptMs                      float64 // how long reading them took
	finish                        string
	calls                         map[int]*provider.ToolCall
	args                          map[int]*strings.Builder
}

func (s *stream) send(d provider.Delta) {
	if d.Kind != provider.PartToolCall && s.first.IsZero() {
		s.first = time.Now()
	}
	s.parts = provider.AppendDelta(s.parts, d)
	s.emit(d)
}

func (s *stream) read(client *http.Client, req *http.Request) error {
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if exceedsContext(b) {
			return provider.ErrContextExceeded
		}
		return fmt.Errorf("model server answered %d", resp.StatusCode)
	}

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue // blank separators and comments
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			s.flushCalls()
			return nil
		}
		var c chunk
		if err := json.Unmarshal([]byte(data), &c); err != nil {
			continue // a malformed line is not worth losing the answer over
		}
		if c.Error != nil {
			if exceedsContext([]byte(c.Error.Type + " " + c.Error.Message)) {
				return provider.ErrContextExceeded
			}
			return fmt.Errorf("model error: %s", c.Error.Message)
		}
		if c.Usage != nil {
			s.usage = c.Usage
		}
		if c.Timings != nil {
			s.tps, s.drafts, s.cachedTimings = c.Timings.PredictedPerSecond, c.Timings.DraftN, c.Timings.CacheN
			s.timed, s.promptN, s.promptMs = true, c.Timings.PromptN, c.Timings.PromptMs
		}
		if pp := c.PromptProgress; pp != nil {
			s.cachedProgress, s.processed, s.progress = pp.Cache, pp.Processed, true
			// Not s.send: a report is neither the first token nor a part of the answer.
			s.emit(provider.Delta{Progress: &provider.Progress{Processed: pp.Processed, Total: pp.Total, Cached: pp.Cache}})
		}
		for _, ch := range c.Choices {
			if r := ch.Delta.Reasoning; r != "" {
				s.send(provider.Delta{Kind: provider.PartReasoning, Text: r})
			}
			if t := ch.Delta.Content; t != "" {
				s.send(provider.Delta{Kind: provider.PartText, Text: t})
			}
			for _, tc := range ch.Delta.ToolCalls {
				s.addCall(tc)
			}
			if ch.FinishReason != "" {
				s.finish = ch.FinishReason
			}
		}
	}
	// A cancelled request surfaces as a read error; Complete checks ctx to tell Stop from a failure.
	if err := sc.Err(); err != nil {
		return err
	}
	return errors.New("stream ended early")
}

// addCall folds one tool-call fragment into the call at its index.
func (s *stream) addCall(tc wireToolCall) {
	if s.calls == nil {
		s.calls, s.args = map[int]*provider.ToolCall{}, map[int]*strings.Builder{}
	}
	c, ok := s.calls[tc.Index]
	if !ok {
		c = &provider.ToolCall{}
		s.calls[tc.Index], s.args[tc.Index] = c, &strings.Builder{}
	}
	if c.ID == "" {
		c.ID = tc.ID
	}
	if c.Name == "" {
		c.Name = tc.Function.Name
	}
	s.args[tc.Index].WriteString(tc.Function.Arguments)
}

// flushCalls emits the assembled tool calls in index order.
func (s *stream) flushCalls() {
	idx := make([]int, 0, len(s.calls))
	for i := range s.calls {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	for _, i := range idx {
		c := s.calls[i]
		c.Arguments = json.RawMessage(s.args[i].String())
		s.send(provider.Delta{Kind: provider.PartToolCall, Call: c})
	}
	s.calls = nil
}

// cachedTokens is how many prompt tokens the server reused from its cache; 0 = none or not reported.
func (s *stream) cachedTokens() int {
	if s.progress {
		return s.cachedProgress
	}
	return s.cachedTimings
}

func (s *stream) result() provider.Result {
	res := provider.Result{Parts: s.parts, Usage: provider.Usage{TokensPerSecond: s.tps, CachedPromptTokens: s.cachedTokens()}}
	if s.usage != nil {
		res.Usage.PromptTokens, res.Usage.AnswerTokens, res.Usage.Exact = s.usage.PromptTokens, s.usage.CompletionTokens, true
	}
	if !s.first.IsZero() {
		res.Usage.FirstTokenMs = s.first.Sub(s.sent).Milliseconds()
	}
	switch s.finish {
	case "tool_calls":
		res.Stop = provider.StopToolCalls
	case "length":
		res.Stop = provider.StopLength
	default:
		res.Stop = provider.StopEnd
	}
	return res
}

// exceedsContext recognises llama-server's "prompt is longer than the context" reply.
func exceedsContext(b []byte) bool {
	s := strings.ToLower(string(b))
	return strings.Contains(s, "exceed_context_size") || strings.Contains(s, "exceeds the available context")
}
