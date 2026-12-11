package budget

import (
	"strings"

	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/provider"
)

const cutMark = "[…]"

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
			// Cut at a rune boundary; the label stays, the text ends with the mark.
			keep := max(int(float64(limit)*charsPerToken)-len([]rune(cutMark)), 0)
			text, _ := sentText(m, false)
			prefix := len([]rune(l)) - len([]rune(text))
			runes := []rune(text)
			m.Parts = []event.MessagePart{{Kind: "text", Text: string(runes[:max(min(keep-prefix, len(runes)), 0)]) + cutMark}}
			// The cut text already holds the file blocks; kept, line would render them again.
			m.Files = nil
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
// focus on ("" = none).
func CompactRequest(model, cacheKey, system, prev, focus string, piece []Message, w Window) provider.Request {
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
	}
}
