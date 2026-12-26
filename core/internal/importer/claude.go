package importer

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// Claude is the Source of a Claude conversation.
const Claude = "claude"

// What we know of Claude's export comes from importers in use: Anthropic documents none of it. It is read as ChatGPT's
// is: the outer shape must fit, and a field inside a message that has another type than expected is only left out.

type claudeConversation struct {
	UUID     string            `json:"uuid"`
	Name     string            `json:"name"`
	Model    string            `json:"model"`
	Created  rfc3339           `json:"created_at"`
	Updated  rfc3339           `json:"updated_at"`
	Leaf     string            `json:"current_leaf_message_uuid"`
	Messages []json.RawMessage `json:"chat_messages"`
}

type claudeMessage struct {
	UUID        string            `json:"uuid"`
	Parent      string            `json:"parent_message_uuid"` // only newer exports
	Sender      string            `json:"sender"`
	Created     rfc3339           `json:"created_at"`
	Content     []json.RawMessage `json:"content"`
	Text        string            `json:"text"`
	Attachments []claudeFile      `json:"attachments"`
	Files       []claudeFile      `json:"files"`
}

// claudeFile is one of attachments[], which has the text Claude took from it, or of files[], which has only the name.
type claudeFile struct {
	Name    string  `json:"file_name"`
	Content *string `json:"extracted_content"`
}

// rfc3339 is a time written as text; 0 = missing or not one.
type rfc3339 struct{ seconds }

func (t *rfc3339) UnmarshalJSON(b []byte) error {
	var text string
	_ = json.Unmarshal(b, &text)
	at, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		t.seconds = 0
		return nil
	}
	t.seconds = seconds(float64(at.UnixMilli()) / 1000)
	return nil
}

// readClaude is the conversation in raw as its last branch shows it.
func readClaude(raw []byte, now time.Time) (Chat, error) {
	var c claudeConversation
	if err := json.Unmarshal(raw, &c); err != nil {
		return Chat{}, err
	}
	messages := make([]claudeMessage, len(c.Messages))
	for i, m := range c.Messages {
		if err := lenient(m, &messages[i]); err != nil {
			return Chat{}, err
		}
	}
	var shown []message
	for _, m := range c.branch(messages, now) {
		if out, ok := m.shown(now); ok {
			shown = append(shown, out)
		}
	}
	chat := Chat{Source: Claude, ID: conversationID(raw, c.UUID), Title: c.Name}
	return withTurns(chat, shown, c.Created.ms(now), c.Updated.ms(now), shortName(c.Model), now), nil
}

// branch is the messages of the branch the user saw, first to last. Exports that name no parents hold one branch, in
// its order.
func (c *claudeConversation) branch(messages []claudeMessage, now time.Time) []claudeMessage {
	if !slices.ContainsFunc(messages, func(m claudeMessage) bool { return m.Parent != "" }) {
		return messages
	}
	at := map[string]int{}
	for i, m := range messages {
		if m.UUID != "" {
			at[m.UUID] = i
		}
	}
	var path []claudeMessage
	seen := make([]bool, len(messages))
	if i, ok := at[c.Leaf]; ok {
		for ok && !seen[i] {
			seen[i] = true
			path = append(path, messages[i])
			i, ok = at[messages[i].Parent]
		}
		slices.Reverse(path)
		return path
	}

	// From the root: a parent that isn't a message, as the root's placeholder is, starts a branch. The newest of each
	// parent's children is taken, the later one of equal times.
	newest := map[string]int{}
	for i, m := range messages {
		parent := m.Parent
		if _, ok := at[parent]; !ok {
			parent = ""
		}
		if j, ok := newest[parent]; !ok || m.Created.ms(now) >= messages[j].Created.ms(now) {
			newest[parent] = i
		}
	}
	i, ok := newest[""]
	for ok && !seen[i] {
		seen[i] = true
		path = append(path, messages[i])
		if messages[i].UUID == "" {
			break
		}
		i, ok = newest[messages[i].UUID]
	}
	if len(path) == 0 {
		return messages // every message names another as its parent: no tree to walk
	}
	return path
}

// shown is the message as it is imported; false when nothing of it is.
func (m *claudeMessage) shown(now time.Time) (message, bool) {
	out := message{answer: m.Sender == "assistant", text: m.shownText(), at: m.Created.ms(now)}
	if !out.answer && m.Sender != "human" {
		return message{}, false
	}
	attached := map[string]int{}
	for _, a := range m.Attachments {
		name := cmp.Or(oneLine(a.Name), "file") // pasted text has no name
		attached[oneLine(a.Name)]++
		if a.Content != nil && !out.answer {
			out.files = append(out.files, File{Name: name, Text: *a.Content})
		} else {
			out.left = append(out.left, name)
		}
	}
	for _, f := range m.Files {
		if name := oneLine(f.Name); attached[name] > 0 {
			attached[name]--
		} else {
			out.left = append(out.left, cmp.Or(name, "file"))
		}
	}
	return out, out.text != "" || len(out.left) > 0 || len(out.files) > 0
}

// shownText is the text of the message's blocks that the conversation shows, or its own text when it has no block.
func (m *claudeMessage) shownText() string {
	var texts []string
	add := func(s string) {
		if strings.TrimSpace(s) != "" {
			texts = append(texts, strings.Trim(s, "\r\n"))
		}
	}
	for _, raw := range m.Content {
		var block struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if lenient(raw, &block) == nil && (block.Type == "text" || block.Type == "voice_note") {
			add(block.Text)
		}
	}
	if len(m.Content) == 0 {
		add(m.Text)
	}
	return strings.Join(texts, "\n\n")
}
