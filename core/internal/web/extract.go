package web

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// skipped elements hold no text a reader wants: code, styling, navigation and page chrome.
var skipped = map[string]bool{
	"script": true, "style": true, "noscript": true, "template": true, "svg": true, "iframe": true,
	"nav": true, "header": true, "footer": true, "aside": true, "form": true,
}

// blocks end the line they are in.
var blocks = map[string]bool{
	"p": true, "div": true, "section": true, "article": true, "main": true, "blockquote": true, "pre": true,
	"ul": true, "ol": true, "table": true, "br": true, "dd": true, "dt": true,
}

var headings = map[string]string{"h1": "# ", "h2": "## ", "h3": "### ", "h4": "#### ", "h5": "##### ", "h6": "###### "}

// Extract reads an HTML page: its <title> and its readable text.
func Extract(page string) (title, text string) {
	doc, _ := html.Parse(strings.NewReader(strings.ToValidUTF8(page, string(utf8.RuneError)))) // a strings.Reader never fails
	e := &extractor{}
	e.walk(doc)
	e.flush()
	return e.title, strings.Join(e.lines, "\n")
}

// extractor builds the text line by line; a table row's line holds one segment per cell.
type extractor struct {
	title    string
	gotTitle bool
	lines    []string
	prefix   string
	segs     []*strings.Builder
	inRow    int
}

func (e *extractor) walk(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		e.write(n.Data)
		return
	case html.ElementNode:
		if skipped[n.Data] || hidden(n) {
			return
		}
		if n.Data == "title" {
			if !e.gotTitle {
				e.title, e.gotTitle = collapse(textOf(n)), true
			}
			return
		}
	case html.DocumentNode:
	default:
		return
	}

	if e.inRow > 0 {
		// inside a table row everything stays on the row's line; a cell starts a segment
		if n.Data == "td" || n.Data == "th" {
			e.segs = append(e.segs, &strings.Builder{})
		} else if blocks[n.Data] {
			e.write(" ")
		}
		if n.Data == "tr" {
			e.inRow++
			defer func() { e.inRow-- }()
		}
		e.children(n)
		return
	}

	switch {
	case n.Data == "tr":
		e.flush()
		e.inRow++
		e.children(n)
		e.inRow--
		e.flush()
	case headings[n.Data] != "":
		e.flush()
		e.prefix = headings[n.Data]
		e.children(n)
		e.flush()
	case n.Data == "li":
		e.flush()
		e.prefix = "- "
		e.children(n)
		e.flush()
	case blocks[n.Data]:
		e.flush()
		e.children(n)
		e.flush()
	default:
		e.children(n)
	}
}

func (e *extractor) children(n *html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		e.walk(c)
	}
}

func (e *extractor) write(s string) {
	if len(e.segs) == 0 {
		if e.inRow > 0 && strings.TrimSpace(s) == "" {
			return // the markup's indentation before a row's first cell is no cell
		}
		e.segs = append(e.segs, &strings.Builder{})
	}
	e.segs[len(e.segs)-1].WriteString(s)
}

// flush ends the current line: a row's cells are joined by a tab, an empty line is dropped.
func (e *extractor) flush() {
	cells := make([]string, len(e.segs))
	empty := true
	for i, s := range e.segs {
		cells[i] = collapse(s.String())
		empty = empty && cells[i] == ""
	}
	if !empty {
		e.lines = append(e.lines, e.prefix+strings.Join(cells, "\t"))
	}
	e.prefix, e.segs = "", nil
}

func hidden(n *html.Node) bool {
	for _, a := range n.Attr {
		if a.Namespace != "" {
			continue
		}
		if a.Key == "hidden" || (a.Key == "aria-hidden" && strings.EqualFold(strings.TrimSpace(a.Val), "true")) {
			return true
		}
	}
	return false
}

func textOf(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

// collapse turns every run of whitespace into one space and trims the ends.
func collapse(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
