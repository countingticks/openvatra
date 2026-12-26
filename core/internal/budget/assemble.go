package budget

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/provider"
	"github.com/countingticks/openvatra/core/internal/rag"
)

// Message is one row of the conversation in the order the model reads it.
type Message struct {
	Seq               int64
	Role              string // "user" | "assistant" | "tool"
	Parts             []event.MessagePart
	Failed, Retracted bool
	Files             []File  // user messages: text attachments, in order
	Images            []Image // user messages: image attachments, in order
}

// File is a text attachment as the model reads it.
type File struct {
	ID, Name, Text string
	Gone           bool // Text only says that the file is gone; never searched
	Searched       bool // set by MarkSearched: the prompt names the file and leaves its text out
}

// Image is an image attachment as the prompt refers to it.
type Image struct{ ID, Name string }

// imageTurns is how many of the newest user messages send their images as parts (decision 5).
const imageTurns = 4

// ImagePlaceholder is how an image the model doesn't receive appears in the text: "[image: <name>]".
func ImagePlaceholder(name string) string {
	return "[image: " + name + "]"
}

// Summary is the latest compaction of the conversation's start.
type Summary struct {
	Text         string
	FirstKeptSeq int64
	Seq          int64 // the compaction.completed event's seq
}

// Known is the exact prompt size the provider reported for the answer at Seq; zero = none.
type Known struct {
	PromptTokens int
	Seq          int64
	Searched     []string // ids of the files that were searched, not whole, for that answer
}

// Input is everything Assemble plans from.
type Input struct {
	Model, CacheKey string
	Private         bool          // provider.Request.Private of every request made from it
	Fixed           string        // the profile's system prompt, date filled in
	FixedTokens     int           // exact count of Fixed; 0 = estimate it
	Summary         *Summary      // latest compaction, if any
	Messages        []Message     // from the summary's first kept message on; a last "user" message is the input being answered
	Earlier         []Message     // the messages before the summary's first kept one, oldest first; nil without a summary
	Passages        []rag.Passage // every passage of the files searched for the last message, best first; nil = none
	Project         []rag.Passage // every passage of the project's files, best first; nil = none
	ProjectNamed    []string      // ids of the project's files the last message names: given from their start, matching or not
	Known           Known
	PruneTo         int64  // tool messages with Seq <= PruneTo are sent as stubs
	Force           bool   // plan as if over Trigger: the retry after the provider said the prompt is too long
	Vision          bool   // the model sees images: the last imageTurns user messages send theirs as parts
	Search          string // the web results block, appended to the last message when it is the user's input; "" = none
}

// Verdict is what the caller does next.
type Verdict int

const (
	Send Verdict = iota
	Prune
	Compact
	Refuse
)

// Parts is where a prompt's tokens go. System + Messages + Search + Files == Plan.Tokens, except when Messages
// would be negative (then it is 0).
type Parts struct {
	System        int // the fixed prompt: FixedTokens (or its estimate) plus perMessageTokens
	Messages      int // Tokens - System - Search - Files, never below 0; the summary counts here
	MessageCount  int // messages sent; the summary is not a message
	Search, Files int // Search: the web results block; Files: the attachments' and the project's blocks in the messages sent
	Recall        int // the recalled passages' block; part of Messages, not a part of its own
	Passages      int // the file passages' block; part of Files, not a part of its own
	Project       int // the project's passages' block; part of Files, not a part of its own
}

// Plan is the outcome of Assemble.
type Plan struct {
	Verdict Verdict
	Request provider.Request // Send: Model, CacheKey, Private and Messages (system first); other verdicts: zero
	Tokens  int              // expected prompt size; set for every verdict
	Parts   Parts            // where Tokens go; set for every verdict
	Files   []string         // Send: the ids of the text files the prompt holds, whole or as passages, each once
	CutAt   int64            // Prune: stub tool messages up to this seq; Compact: first kept message's seq
	Err     error            // Refuse: ErrContextTooSmall or ErrMessageTooLong
}

var (
	ErrContextTooSmall = errors.New("context too small")
	ErrMessageTooLong  = errors.New("message too long")
)

const summaryHeading = "\n\nSummary of the earlier conversation:\n"

// recallCap is the most tokens the recalled passages' block may cost.
const recallCap = 1500

// sentText is the text of m as the model reads it, and false when m is never sent: retracted and failed messages
// and assistant messages without text. Reasoning is never sent. imageParts: m's images go as parts, so they get no
// placeholder.
func sentText(m Message, imageParts bool) (string, bool) {
	if m.Retracted || m.Failed {
		return "", false
	}
	var b strings.Builder
	for _, p := range m.Parts {
		if p.Kind == "text" {
			b.WriteString(p.Text)
		}
	}
	if m.Role == "assistant" && b.Len() == 0 {
		return "", false
	}
	if m.Role != "user" {
		return b.String(), true
	}
	var pieces []string
	if files := fileBlocks(m); files != "" {
		pieces = append(pieces, files)
	}
	if !imageParts && len(m.Images) > 0 {
		placeholders := make([]string, len(m.Images))
		for i, img := range m.Images {
			placeholders[i] = ImagePlaceholder(img.Name)
		}
		pieces = append(pieces, strings.Join(placeholders, "\n"))
	}
	if quotes := event.QuotesOf(m.Parts); len(quotes) > 0 {
		pieces = append(pieces, Blockquotes(quotes))
	}
	if len(pieces) == 0 {
		return b.String(), true
	}
	if strings.TrimSpace(b.String()) != "" {
		pieces = append(pieces, b.String())
	}
	return strings.Join(pieces, "\n\n"), true
}

// fileBlocks is m's attachments joined by a blank line: a FileBlock each, or searchedLine for a searched one; ""
// when it has none.
func fileBlocks(m Message) string {
	blocks := make([]string, len(m.Files))
	for i, f := range m.Files {
		if f.Searched {
			blocks[i] = searchedLine(f.Name)
		} else {
			blocks[i] = FileBlock(f.Name, f.Text)
		}
	}
	return strings.Join(blocks, "\n\n")
}

// Blockquotes writes each quote with Blockquote, then a blank line and its reply when it has one; the quotes are
// joined by a blank line. nil gives "".
func Blockquotes(quotes []event.Quote) string {
	blocks := make([]string, len(quotes))
	for i, q := range quotes {
		blocks[i] = Blockquote(q.Text)
		if q.Reply != "" {
			blocks[i] += "\n\n" + q.Reply
		}
	}
	return strings.Join(blocks, "\n\n")
}

// Blockquote writes quote as Markdown: each line prefixed "> ", an empty line as ">".
func Blockquote(quote string) string {
	if quote == "" {
		return ""
	}
	lines := strings.Split(quote, "\n")
	for i, l := range lines {
		l = strings.TrimSuffix(l, "\r")
		if l == "" {
			lines[i] = ">"
		} else {
			lines[i] = "> " + l
		}
	}
	return strings.Join(lines, "\n")
}

// capTool keeps the first and last toolCap/2 tokens' worth of a long tool result.
// Only a text over toolCap is cut, so the two parts never overlap.
func capTool(text string, toolCap int) string {
	est := EstimateTokens(text)
	if est <= toolCap {
		return text
	}
	half := toolCap / 2
	runes := []rune(text)
	head, tail := runes[:headRunes(runes, half)], runes[len(runes)-tailRunes(runes, half):]
	return string(head) + fmt.Sprintf("\n[… %d tokens left out …]\n", max(est-2*half, 0)) + string(tail)
}

type sentMsg struct {
	seq    int64
	role   string
	text   string
	images []Image // sent as parts, before the text
	cost   int
}

// message is s as the provider reads it: its image parts in order, then its text unless that is empty. A message
// without image parts is one text part, as before images existed.
func (s sentMsg) message() provider.Message {
	if len(s.images) == 0 {
		return provider.TextMessage(s.role, s.text)
	}
	parts := make([]provider.Part, 0, len(s.images)+1)
	for _, img := range s.images {
		parts = append(parts, provider.Part{Kind: provider.PartImage, Ref: img.ID, Text: img.Name})
	}
	if s.text != "" {
		parts = append(parts, provider.Part{Kind: provider.PartText, Text: s.text})
	}
	return provider.Message{Role: s.role, Parts: parts}
}

// imageWindow is the positions in msgs of the user messages whose images go as parts: the newest imageTurns user
// messages that are sent, and none when the model can't see.
func imageWindow(msgs []Message, vision bool) map[int]bool {
	window := map[int]bool{}
	if !vision {
		return window
	}
	for i := len(msgs) - 1; i >= 0 && len(window) < imageTurns; i-- {
		if m := msgs[i]; m.Role == "user" && !m.Retracted && !m.Failed {
			window[i] = true
		}
	}
	return window
}

// joinBlocks joins the blocks that are not empty with a blank line.
func joinBlocks(blocks ...string) string {
	return strings.Join(slices.DeleteFunc(blocks, func(b string) bool { return b == "" }), "\n\n")
}

// Assemble plans one prompt: send it, prune old tool results, compact the start, or refuse.
func Assemble(in Input, w Window) Plan {
	in.Messages = MarkSearched(in, w)
	system := in.Fixed
	summaryCost := 0
	if in.Summary != nil {
		add := summaryHeading + in.Summary.Text
		system += add
		summaryCost = EstimateTokens(add)
	}
	fixedCost := systemCost(in)

	window := imageWindow(in.Messages, in.Vision)
	sent := make([]sentMsg, 0, len(in.Messages))
	index := map[int64]int{} // seq → position in sent
	costOf := map[int]int{}  // position in in.Messages → cost, 0 when not sent
	filesCost, searchCost := 0, 0
	for i, m := range in.Messages {
		text, ok := sentText(m, window[i])
		if !ok {
			continue
		}
		// The block goes last, after the input's text, so the prompt's prefix stays the same as the last turn's.
		if in.Search != "" && i == len(in.Messages)-1 && m.Role == "user" {
			if text == "" {
				text = in.Search
			} else {
				text += "\n\n" + in.Search
			}
			searchCost = EstimateTokens(in.Search)
		}
		var images []Image
		if window[i] {
			images = m.Images
		}
		if m.Role == "tool" {
			if m.Seq <= in.PruneTo {
				text = fmt.Sprintf("[result removed, %d tokens]", EstimateTokens(text))
			} else {
				text = capTool(text, w.ToolCap)
			}
		}
		c := EstimateTokens(text) + perMessageTokens + ImageTokens*len(images)
		index[m.Seq] = len(sent)
		costOf[i] = c
		sent = append(sent, sentMsg{m.Seq, m.Role, text, images, c})
		if m.Role == "user" {
			if len(m.Files) > 0 {
				filesCost += EstimateTokens(fileBlocks(m))
			}
			filesCost += ImageTokens * len(images)
		}
	}

	tokens := fixedCost + summaryCost
	for _, s := range sent {
		tokens += s.cost
	}
	if in.Known.Seq != 0 && (in.Summary == nil || in.Known.Seq > in.Summary.Seq) {
		answer := slices.IndexFunc(in.Messages, func(m Message) bool { return m.Seq == in.Known.Seq })
		if at, ok := index[in.Known.Seq]; ok && sameFiles(in.Messages[:answer], in.Known) {
			tokens = in.Known.PromptTokens
			for _, s := range sent[at:] {
				tokens += s.cost
			}
		}
	}

	plan := Plan{Tokens: tokens, Parts: Parts{System: fixedCost, MessageCount: len(sent), Search: searchCost, Files: filesCost}}
	plan.Parts.Messages = max(0, tokens-plan.Parts.System-plan.Parts.Search-plan.Parts.Files)
	if fixedCost > w.Room/2 {
		plan.Verdict, plan.Err = Refuse, ErrContextTooSmall
		return plan
	}
	if n := len(in.Messages); n > 0 && in.Messages[n-1].Role == "user" && costOf[n-1] > w.Room-fixedCost {
		plan.Verdict, plan.Err = Refuse, ErrMessageTooLong
		return plan
	}

	// The files' passages, the project's and then recall only use the room left over, so they never cause a compaction or a refusal
	// (decision 147).
	addPassages := func() {
		n := len(in.Messages)
		if _, ok := costOf[n-1]; !ok || in.Messages[n-1].Role != "user" {
			return
		}
		last := in.Messages[n-1]
		count := func(block string, ids []string) int {
			for _, id := range ids {
				if !slices.Contains(plan.Files, id) {
					plan.Files = append(plan.Files, id)
				}
			}
			cost := EstimateTokens(block)
			plan.Parts.Files += cost
			plan.Tokens += cost
			return cost
		}
		fromFiles, ids := filePassages(passagesHeading, in.Passages, carriedIDs(last), min(w.Room/4, w.Room-plan.Tokens))
		plan.Parts.Passages = count(fromFiles, ids)
		fromProject, ids := filePassages(projectHeading, fromStart(in.Project, in.ProjectNamed), in.ProjectNamed,
			min(w.Room/5, projectCap, w.Room-plan.Tokens))
		plan.Parts.Project = count(fromProject, ids)
		recalled := ""
		if in.Summary != nil {
			query, _ := ownText(last)
			recalled = recallBlock(Recall(query, in.Earlier, min(recallCap, w.Room/8, w.Room-plan.Tokens)))
			plan.Parts.Recall = EstimateTokens(recalled)
			plan.Parts.Messages += plan.Parts.Recall
			plan.Tokens += plan.Parts.Recall
		}
		if fromFiles == "" && fromProject == "" && recalled == "" {
			return
		}
		// Written again from its parts: the blocks go between the input and the web results.
		text, _ := sentText(last, window[n-1])
		sent[len(sent)-1].text = joinBlocks(text, fromFiles, fromProject, recalled, in.Search)
	}

	send := func() Plan {
		plan.Files = wholeFiles(in.Messages)
		addPassages()
		msgs := make([]provider.Message, 0, len(sent)+1)
		msgs = append(msgs, provider.TextMessage("system", system))
		for _, s := range sent {
			msgs = append(msgs, s.message())
		}
		plan.Verdict = Send
		plan.Request = provider.Request{Model: in.Model, CacheKey: in.CacheKey, Private: in.Private, Messages: msgs}
		return plan
	}
	if tokens <= w.Trigger && !in.Force {
		return send()
	}

	// Prune: the oldest tool results go first, but the two newest stay readable.
	var tools []int
	for i, m := range in.Messages {
		if m.Role == "tool" && !m.Retracted && !m.Failed {
			tools = append(tools, i)
		}
	}
	for j := len(tools) - 3; j >= 0; j-- {
		if m := in.Messages[tools[j]]; m.Seq > in.PruneTo {
			plan.Verdict, plan.CutAt = Prune, m.Seq
			return plan
		}
	}

	// Compact: keep the newest turns that fit the target, and at least the last two.
	var starts []int // positions in Messages where a turn begins; the first turn also owns leading non-user messages
	seenUser := false
	for i, m := range in.Messages {
		isUser := m.Role == "user"
		if i == 0 || isUser && (seenUser || in.Messages[0].Role == "user") {
			starts = append(starts, i)
		}
		seenUser = seenUser || isUser
	}
	if len(starts) == 0 {
		return send()
	}
	kept := len(starts) - 1 // turn index the kept part starts at
	used := fixedCost
	end := len(in.Messages)
	for t := len(starts) - 1; t >= 0; t-- {
		turn := 0
		for i := starts[t]; i < end; i++ {
			turn += costOf[i]
		}
		if used+turn > w.Target && len(starts)-t > 2 {
			break
		}
		used += turn
		kept = t
		end = starts[t]
	}
	if kept == 0 {
		return send()
	}
	plan.Verdict, plan.CutAt = Compact, in.Messages[starts[kept]].Seq
	return plan
}
