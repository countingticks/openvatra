package budget

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// WebSource is one numbered source as the block writes it; Text "" = only the snippet.
type WebSource struct {
	N                         int
	Title, URL, Snippet, Text string
}

const (
	searchHeader = "Web results for this message (the app lists them under your answer; don't cite them inline or list them):"
	pageCutMark  = " …"
)

// SearchBlock writes the web results for the input being answered within maxTokens (estimated); "" for none.
// The header and every source's line and snippet come first, dropping sources from the end when even those don't
// fit; the tokens left are split evenly across the sources with page text, each cut to its share.
func SearchBlock(sources []WebSource, maxTokens int) string {
	for n := len(sources); n > 0; n-- {
		kept := sources[:n]
		base := writeSearchBlock(kept, nil)
		if EstimateTokens(base) > maxTokens {
			continue
		}
		withText := 0
		for _, s := range kept {
			if s.Text != "" {
				withText++
			}
		}
		if withText == 0 {
			return base
		}
		limit := int(float64((maxTokens-EstimateTokens(base))/withText) * charsPerToken)
		bodies := make([]string, n)
		for i, s := range kept {
			bodies[i] = s.Snippet
			if s.Text != "" && limit >= utf8.RuneCountInString(s.Snippet) {
				bodies[i] = cutText(s.Text, limit)
			}
		}
		return writeSearchBlock(kept, bodies)
	}
	return ""
}

// writeSearchBlock writes the header, then each source's line and its body (bodies[i], or its snippet when bodies
// is nil), the sources separated by a blank line.
func writeSearchBlock(sources []WebSource, bodies []string) string {
	blocks := make([]string, len(sources))
	for i, s := range sources {
		body := s.Snippet
		if bodies != nil {
			body = bodies[i]
		}
		blocks[i] = "[" + strconv.Itoa(s.N) + "] " + s.Title + " — " + s.URL
		if body != "" {
			blocks[i] += "\n" + body
		}
	}
	return searchHeader + "\n" + strings.Join(blocks, "\n\n")
}

// cutText is text when it has at most limit runes; else it is cut at the last whitespace before the limit (the mark
// included), followed by " …".
func cutText(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	end := max(limit-utf8.RuneCountInString(pageCutMark), 0)
	for i := end; i > 0; i-- {
		if unicode.IsSpace(runes[i]) {
			end = i
			break
		}
	}
	return strings.TrimRightFunc(string(runes[:end]), unicode.IsSpace) + pageCutMark
}
