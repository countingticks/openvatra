package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/countingticks/openvatra/core/internal/provider"
	runpkg "github.com/countingticks/openvatra/core/internal/run"
)

// llmTimeout is long because a model may have to load before it answers.
const llmTimeout = 120 * time.Second

// llmClient asks a local OpenAI-compatible server (llama-swap) for the queries a chat would write.
type llmClient struct {
	base, model string // base without /v1
	http        *http.Client
}

func newLLM(base, model string) *llmClient {
	base = strings.TrimSuffix(strings.TrimSuffix(base, "/"), "/v1")
	return &llmClient{base: base, model: model, http: &http.Client{Timeout: llmTimeout}}
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// queries is the queries for text: the model's, or what a chat falls back to when it gives none or fails.
func (c *llmClient) queries(ctx context.Context, history []turn, text string) []string {
	turns := make([]runpkg.QueryTurn, len(history))
	for i, t := range history {
		turns[i] = runpkg.QueryTurn{Role: t.Role, Text: t.Text}
	}
	answer, err := c.complete(ctx, runpkg.QueriesRequest(c.model, time.Now(), turns, text))
	if err != nil {
		answer = ""
	}
	return runpkg.QueriesFrom(answer, text)
}

func (c *llmClient) complete(ctx context.Context, req provider.Request) (string, error) {
	msgs := make([]chatMessage, len(req.Messages))
	for i, m := range req.Messages {
		var text strings.Builder
		for _, p := range m.Parts {
			if p.Kind == provider.PartText {
				text.WriteString(p.Text)
			}
		}
		msgs[i] = chatMessage{Role: m.Role, Content: text.String()}
	}
	body, err := json.Marshal(map[string]any{
		"model":                req.Model,
		"messages":             msgs,
		"max_tokens":           req.MaxOut,
		"stream":               false,
		"chat_template_kwargs": map[string]any{"enable_thinking": !req.NoThinking},
	})
	if err != nil {
		return "", err
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	hr.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(hr)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("status %d", resp.StatusCode)
	}
	var out struct {
		Choices []struct {
			Message chatMessage `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	if len(out.Choices) == 0 {
		return "", fmt.Errorf("no choices")
	}
	return out.Choices[0].Message.Content, nil
}
