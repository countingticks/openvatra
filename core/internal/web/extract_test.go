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

// long returns a sentence-like text of 220 runes made of one word.
func long(word string) string {
	return strings.Repeat(word, 220/len(word)+1)[:220]
}

func TestExtractRoot(t *testing.T) {
	cases := map[string]struct{ page, want string }{
		"text outside main is not read": {
			page: `<p>before</p><main><p>` + long("inside") + `</p></main><p>after</p>`,
			want: long("inside"),
		},
		"first long main wins over short one": {
			page: `<main><p>short</p></main><div role="main"><p>` + long("second") + `</p></div>`,
			want: long("second"),
		},
		"largest article when no main": {
			page: `<article><p>small</p></article><article><p>` + long("big") + `</p></article>`,
			want: long("big"),
		},
		"short main and article fall back to body": {
			page: `<header>head</header><main><p>tiny</p></main><article><p>small</p></article><p>rest</p><footer>foot</footer>`,
			want: "tiny\nsmall\nrest",
		},
		"article root keeps its header and footer": {
			page: `<header>site</header><article><header><h1>Title</h1><p>1 Jan</p></header><p>` + long("body") + `</p><footer>end</footer></article>`,
			want: "# Title\n1 Jan\n" + long("body") + "\nend",
		},
		"hidden main is no candidate": {
			page: `<div hidden><main><p>` + long("secret") + `</p></main></div><p>shown</p>`,
			want: "shown",
		},
		"main inside nav has size 0": {
			page: `<nav><main><p>` + long("menu") + `</p></main></nav><p>` + long("body") + `</p><p>` + long("more") + `</p>`,
			want: long("body") + "\n" + long("more"),
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, text := Extract(tc.page); text != tc.want {
				t.Errorf("text = %q, want %q", text, tc.want)
			}
		})
	}
}

func TestExtractSkips(t *testing.T) {
	body := long("main")
	cases := map[string]struct{ page, want string }{
		"roles and modal": {
			page: `<main><p>` + body + `</p><div role="dialog">d</div><div role="navigation">n</div><div role="banner">b</div>` +
				`<div aria-modal="true">m</div><div role="note">kept</div></main>`,
			want: body + "\nkept",
		},
		"boilerplate names": {
			page: `<main><p>` + body + `</p><div class="Cookie-Banner">c</div><div id="newsletter-signup">n</div>` +
				`<div class="share-bar">s</div><div class="related-posts">r</div></main>`,
			want: body,
		},
		"root with a boilerplate name is read": {
			page: `<main class="has-sidebar"><p>` + body + `</p></main>`,
			want: body,
		},
		"a wrapper with a boilerplate name is read through": {
			page: `<div class="sidebar-layout"><main><p>` + body + `</p></main></div>`,
			want: body,
		},
		"rules that leave nothing keep the old text": {
			page: `<div id="comments">` + long("comment") + long("again") + `</div>`,
			want: long("comment") + long("again"),
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, text := Extract(tc.page); text != tc.want {
				t.Errorf("text = %q, want %q", text, tc.want)
			}
		})
	}
}
