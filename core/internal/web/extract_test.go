package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func readTestdata(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestExtractArticle(t *testing.T) {
	title, text := Extract(readTestdata(t, "article.html"))
	if title != "A test article" {
		t.Errorf("title = %q", title)
	}
	want := strings.Join([]string{
		"# Heading",
		"The first paragraph, with a link and bold words.",
		"## Sub heading",
		"The second paragraph.",
		"- first item",
		"- second item",
		"The third paragraph.",
	}, "\n")
	if text != want {
		t.Errorf("text =\n%s\nwant\n%s", text, want)
	}
	for _, chrome := range []string{"Header", "Nav", "Footer", "Aside", "Form", "script", "stylesheet", "Noscript", "A test"} {
		if strings.Contains(text, chrome) {
			t.Errorf("text contains %q", chrome)
		}
	}
}

func TestExtractTable(t *testing.T) {
	title, text := Extract(readTestdata(t, "table.html"))
	if title != "Prices" {
		t.Errorf("title = %q", title)
	}
	want := "Item\tPrice\nApple\t1.20\nPear tree\t3.40"
	if text != want {
		t.Errorf("text = %q, want %q", text, want)
	}
}

func TestExtractText(t *testing.T) {
	bad := string(utf8.RuneError)
	cases := map[string]struct{ page, title, text string }{
		"hidden elements": {
			page: `<p>shown <span aria-hidden="true">icon</span>text</p><div hidden>secret</div><p aria-hidden="false">visible</p>`,
			text: "shown text\nvisible",
		},
		"whitespace and entities": {page: "<p>a  \n  b</p><p>&amp; c</p>", text: "a b\n& c"},
		"truncated":               {page: "<p>cut here", text: "cut here"},
		"invalid utf-8":           {page: "<title>t\xffx</title><p>a\xfe\xffb</p>", title: "t" + bad + "x", text: "a" + bad + "b"}, // a run of bad bytes is one U+FFFD
		"inline stays in line":    {page: "<div>one <em>two</em> <a>three</a></div><br>four<br>five", text: "one two three\nfour\nfive"},
		"heading levels":          {page: "<h3>Three</h3><h6>Six</h6>", text: "### Three\n###### Six"},
		"empty":                   {page: "", text: ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			title, text := Extract(tc.page)
			if title != tc.title || text != tc.text {
				t.Errorf("Extract = %q, %q; want %q, %q", title, text, tc.title, tc.text)
			}
		})
	}
}
