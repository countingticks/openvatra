package importer

import (
	"cmp"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// ChatGPT is the Source of a ChatGPT conversation, and the model of one that names none.
const ChatGPT = "chatgpt"

// What we know of ChatGPT's export comes from importers in use: OpenAI documents none of it. So the outer shape must
// fit, and a field inside a message that has another type than expected is only left out.

type gptConversation struct {
	ID             string             `json:"id"`
	ConversationID string             `json:"conversation_id"`
	Title          string             `json:"title"`
	CreateTime     seconds            `json:"create_time"`
	UpdateTime     seconds            `json:"update_time"`
	CurrentNode    string             `json:"current_node"`
	IsArchived     bool               `json:"is_archived"`
	Model          string             `json:"default_model_slug"`
	Mapping        map[string]gptNode `json:"mapping"`
}

// gptNode is one place in the tree of messages; the root's Message is null.
type gptNode struct {
	Parent  string          `json:"parent"`
	Message json.RawMessage `json:"message"`
}

type gptMessage struct {
	Author struct {
		Role string `json:"role"`
	} `json:"author"`
	Recipient  string  `json:"recipient"`
	CreateTime seconds `json:"create_time"`
	Content    struct {
		Type     string            `json:"content_type"`
		Parts    []json.RawMessage `json:"parts"`
		Text     string            `json:"text"`
		Language string            `json:"language"`
	} `json:"content"`
	Metadata struct {
		Hidden      bool   `json:"is_visually_hidden_from_conversation"`
		Model       string `json:"model_slug"`
		Attachments []struct {
			Name  string `json:"name"`
			Mime  string `json:"mime_type"`
			Mime2 string `json:"mimeType"` // older exports
		} `json:"attachments"`
	} `json:"metadata"`
}

// notShown are the content types ChatGPT keeps to itself or shows apart from the conversation.
var notShown = []string{"thoughts", "reasoning_recap", "execution_output", "user_editable_context",
	"model_editable_context", "tether_browsing_display", "tether_quote", "system_error"}

// readChatGPT is the conversation in raw as its last branch shows it.
func readChatGPT(raw []byte, now time.Time) (Chat, error) {
	var c gptConversation
	if err := json.Unmarshal(raw, &c); err != nil {
		return Chat{}, err
	}
	shown, err := c.shown(now)
	if err != nil {
		return Chat{}, err
	}
	chat := Chat{Source: ChatGPT, ID: conversationID(raw, c.ConversationID, c.ID), Title: c.Title, Archived: c.IsArchived}
	return withTurns(chat, shown, c.CreateTime.ms(now), c.UpdateTime.ms(now), shortName(c.Model), now), nil
}

// shown is the messages to import, from the first to the last of the branch the user saw.
func (c *gptConversation) shown(now time.Time) ([]message, error) {
	id := c.CurrentNode
	if _, ok := c.Mapping[id]; !ok {
		var err error
		if id, err = c.newestLeaf(now); err != nil {
			return nil, err
		}
	}
	var out []message
	seen := map[string]bool{}
	for !seen[id] {
		node, ok := c.Mapping[id]
		if !ok {
			break
		}
		seen[id] = true
		m, err := node.message()
		if err != nil {
			return nil, err
		}
		if text, left := m.shownText(); text != "" || len(left) > 0 {
			out = append(out, message{answer: m.Author.Role == "assistant", text: text, left: left,
				model: shortName(m.Metadata.Model), at: m.CreateTime.ms(now)})
		}
		id = node.Parent
	}
	slices.Reverse(out)
	return out, nil
}

// newestLeaf is the last message, by its time, that nothing follows; "" when there is none.
func (c *gptConversation) newestLeaf(now time.Time) (string, error) {
	followed := map[string]bool{}
	for _, node := range c.Mapping {
		followed[node.Parent] = true
	}
	newest, newestAt := "", int64(-1)
	for id, node := range c.Mapping {
		if followed[id] {
			continue
		}
		m, err := node.message()
		if err != nil {
			return "", err
		}
		// The ids decide between equal times, so that the same file gives the same chat again.
		if at := m.CreateTime.ms(now); at > newestAt || at == newestAt && id > newest {
			newest, newestAt = id, at
		}
	}
	return newest, nil
}

func (n gptNode) message() (gptMessage, error) {
	var m gptMessage
	if n.Message == nil {
		return m, nil
	}
	err := lenient(n.Message, &m)
	return m, err
}

// shownText is the message as text and the names of what it had besides; neither when it isn't imported.
func (m *gptMessage) shownText() (string, []string) {
	switch m.Author.Role {
	case "user":
	case "assistant":
		if m.Recipient != "" && m.Recipient != "all" {
			return "", nil // a tool call
		}
	default:
		return "", nil
	}
	if m.Metadata.Hidden || slices.Contains(notShown, m.Content.Type) {
		return "", nil
	}

	var texts []string
	add := func(s string) {
		if s = withoutSources(s); strings.TrimSpace(s) != "" {
			texts = append(texts, s)
		}
	}
	pictures := 0
	for _, raw := range m.Content.Parts {
		var text string
		if json.Unmarshal(raw, &text) == nil {
			add(text)
			continue
		}
		var part struct {
			Type string `json:"content_type"`
			Text string `json:"text"`
		}
		if lenient(raw, &part) != nil {
			continue
		}
		if part.Type == "image_asset_pointer" {
			pictures++
		}
		add(part.Text)
	}
	if len(m.Content.Parts) == 0 {
		if m.Content.Type == "code" && strings.TrimSpace(m.Content.Text) != "" {
			texts = append(texts, fenced(m.Content.Text, m.Content.Language))
		} else {
			add(m.Content.Text)
		}
	}
	return strings.Trim(strings.Join(texts, "\n"), "\r\n"), m.notImported(pictures)
}

// notImported names the files and pictures of the message.
func (m *gptMessage) notImported(pictures int) []string {
	var names []string
	attached := 0
	for _, a := range m.Metadata.Attachments {
		if strings.HasPrefix(cmp.Or(a.Mime, a.Mime2), "image/") { // mostly there as a part too
			attached++
		} else if name := oneLine(a.Name); name != "" {
			names = append(names, name)
		}
	}
	switch pictures = max(pictures, attached); pictures {
	case 0:
	case 1:
		names = append(names, "1 picture")
	default:
		names = append(names, fmt.Sprintf("%d pictures", pictures))
	}
	return names
}

// sourceMark is where ChatGPT shows a source: private characters around its number, a private character left alone, or
// the older 【4†source】.
var sourceMark = regexp.MustCompile(`\x{E200}[^\x{E200}\x{E201}]*\x{E201}|[\x{E200}-\x{E206}]|【[^【】\n]*†[^【】\n]*】`)

// withoutSources is text without those marks. Two kinds of them hold words of the sentence, which stay:
// entity["city","Paris","capital of France"] and url, a title, an address, each behind a U+E202.
func withoutSources(text string) string {
	return sourceMark.ReplaceAllStringFunc(text, func(mark string) string {
		kind, rest, _ := strings.Cut(strings.Trim(mark, "\uE200\uE201"), "\uE202")
		switch kind {
		case "entity":
			var fields []string
			if json.Unmarshal([]byte(rest), &fields) == nil && len(fields) > 1 {
				return fields[1]
			}
		case "url":
			title, _, _ := strings.Cut(rest, "\uE202")
			return title
		}
		return ""
	})
}

var (
	backticks    = regexp.MustCompile("`{3,}")
	languageName = regexp.MustCompile(`^[A-Za-z0-9_+#.-]{1,30}$`)
)

// fenced is code as a Markdown block, its fence longer than any in the code.
func fenced(code, language string) string {
	fence := "```"
	for _, run := range backticks.FindAllString(code, -1) {
		if len(run) >= len(fence) {
			fence = run + "`"
		}
	}
	if language == "unknown" || !languageName.MatchString(language) {
		language = ""
	}
	return fence + language + "\n" + strings.Trim(code, "\r\n") + "\n" + fence
}
