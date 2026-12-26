package budget

import (
	"fmt"
	"strings"

	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/provider"
)

// cutFormat is what replaces the middle of a cut message; %d is the number of characters left out.
const cutFormat = "\n[… %d characters cut …]\n"

// SummaryMax is the most tokens a summary may take: min(w.AnswerRoom, w.Target/2).
func SummaryMax(w Window) int {
	return min(w.AnswerRoom, w.Target/2)
}

// line renders a message for the compaction prompt; false when Assemble would not send it.
func line(m Message) (string, bool) {
	// Always placeholders: the summary model reads text only.
	text, ok := sentText(m, false)
	if !ok {
		return "", false
	}
	label := "Tool"
	switch m.Role {
	case "user":
		label = "User"
	case "assistant":
		label = "Assistant"
	}
	return label + ": " + text, true
}

// cutMiddle is m with its text cut so that its line, l, costs at most limit: the label stays, then the start and the
// end of the text around the mark. The end is kept because the typed text comes after the attached files.
func cutMiddle(m Message, l string, limit int) Message {
	text, _ := sentText(m, false)
	runes := []rune(text)
	// The mark's number is at most the text's length, so this is the most the label and mark can cost.
	around := strings.TrimSuffix(l, text) + fmt.Sprintf(cutFormat, len(runes))
	room := max(limit-EstimateTokens(around), 0)
	head := headRunes(runes, room*60/100)
	tail := tailRunes(runes, room-room*60/100)
	cut := string(runes[:head]) + fmt.Sprintf(cutFormat, len(runes)-head-tail) + string(runes[len(runes)-tail:])
	m.Parts = []event.MessagePart{{Kind: "text", Text: cut}}
	// The cut text already holds the file blocks and image placeholders; kept, line would render them again.
	m.Files, m.Images = nil, nil
	return m
}

// Pieces splits msgs (everything before CutAt, in Messages order) into pieces that each fit one compaction call,
// oldest first. systemTokens is the compaction profile's prompt, estimated by the caller.
func Pieces(msgs []Message, w Window, systemTokens int) [][]Message {
	limit := max(w.Room-systemTokens-2*SummaryMax(w)-2*perMessageTokens, 1)
	var pieces [][]Message
	var cur []Message
	used := 0
	flush := func() {
		if len(cur) > 0 {
			pieces = append(pieces, cur)
			cur, used = nil, 0
		}
	}
	for _, m := range msgs {
		l, ok := line(m)
		if !ok {
			continue
		}
		cost := EstimateTokens(l)
		if cost > limit {
			m = cutMiddle(m, l, limit)
			cost = limit
		}
		if used+cost > limit {
			flush()
		}
		cur = append(cur, m)
		used += cost
	}
	flush()
	return pieces
}

// NowCut is the seq of the first message kept when Compact now summarises everything before the last two turns; ok
// is false when fewer than two turns would be summarised.
func NowCut(msgs []Message) (cutAt int64, ok bool) {
	// A turn starts at each sent user message; leading messages before the first belong to the first turn, so they
	// add no turn of their own.
	var starts []int64
	for _, m := range msgs {
		if m.Role == "user" && !m.Retracted {
			starts = append(starts, m.Seq)
		}
	}
	if len(starts) < 4 {
		return 0, false
	}
	return starts[len(starts)-2], true
}

// CompactRequest is one compaction call: the previous summary ("" = none), one piece, and what the summary should
// focus on ("" = none). private is Input.Private.
func CompactRequest(model, cacheKey string, private bool, system, prev, focus string, piece []Message, w Window) provider.Request {
	if prev == "" {
		prev = "none"
	}
	var lines []string
	for _, m := range piece {
		if l, ok := line(m); ok {
			lines = append(lines, l)
		}
	}
	user := "Previous summary:\n" + prev + "\n\nConversation to summarise:\n" + strings.Join(lines, "\n\n")
	if focus != "" {
		user += "\n\nFocus the summary on: " + focus
	}
	user += "\n\nWrite the new summary."
	return provider.Request{
		Model:      model,
		Messages:   []provider.Message{provider.TextMessage("system", system), provider.TextMessage("user", user)},
		MaxOut:     SummaryMax(w),
		NoThinking: true,
		CacheKey:   cacheKey,
		Private:    private,
		Summary:    true,
	}
}
