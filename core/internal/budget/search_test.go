package budget

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSearchBlock(t *testing.T) {
	long := strings.Repeat("lorem ipsum dolor ", 50)
	sources := []WebSource{
		{N: 1, Title: "A", URL: "https://a.example/", Snippet: "snippet a", Text: "page a"},
		{N: 2, Title: "B", URL: "https://b.example/", Snippet: "snippet b", Text: "page b"},
		{N: 3, Title: "C", URL: "https://c.example/", Snippet: "snippet c"},
	}

	t.Run("two fetched and one snippet-only source fit as written", func(t *testing.T) {
		want := "Web results for this message (the app lists them under your answer; don't cite them inline or list them):\n" +
			"[1] A — https://a.example/\npage a\n\n" +
			"[2] B — https://b.example/\npage b\n\n" +
			"[3] C — https://c.example/\nsnippet c"
		if got := SearchBlock(sources, 1000); got != want {
			t.Errorf("block =\n%s\nwant\n%s", got, want)
		}
	})
	t.Run("a small budget cuts the page texts evenly and keeps every snippet", func(t *testing.T) {
		big := []WebSource{sources[0], sources[1], sources[2]}
		big[0].Text, big[1].Text = long, long
		base := SearchBlock([]WebSource{{N: 1, Title: "A", URL: "https://a.example/", Snippet: "snippet a"},
			{N: 2, Title: "B", URL: "https://b.example/", Snippet: "snippet b"}, sources[2]}, 1000)
		room := EstimateTokens(base) + 20 // 10 tokens, 35 runes, per page
		got := SearchBlock(big, room)
		if EstimateTokens(got) > room {
			t.Errorf("block costs %d, over %d", EstimateTokens(got), room)
		}
		bodies := strings.Split(got, "\n\n")
		if len(bodies) != 3 {
			t.Fatalf("block = %q", got)
		}
		for i, b := range bodies[:2] {
			body := b[strings.LastIndex(b, "\n")+1:]
			if !strings.HasSuffix(body, " …") || utf8.RuneCountInString(body) > 35 || !strings.HasPrefix(body, "lorem ipsum") {
				t.Errorf("page %d = %q, want cut to 35 runes with ' …'", i+1, body)
			}
			if strings.HasSuffix(strings.TrimSuffix(body, " …"), " ") {
				t.Errorf("page %d = %q cut mid-space", i+1, body)
			}
		}
		if !strings.HasSuffix(bodies[2], "\nsnippet c") {
			t.Errorf("source 3 = %q, want its snippet", bodies[2])
		}
	})
	t.Run("a page whose share is shorter than its snippet shows the snippet", func(t *testing.T) {
		one := []WebSource{{N: 1, Title: "A", URL: "https://a.example/", Snippet: strings.Repeat("s", 40), Text: long}}
		room := EstimateTokens(SearchBlock([]WebSource{{N: 1, Title: "A", URL: "https://a.example/", Snippet: one[0].Snippet}}, 1000)) + 2
		if got := SearchBlock(one, room); !strings.HasSuffix(got, "\n"+one[0].Snippet) {
			t.Errorf("block = %q, want the snippet", got)
		}
	})
	t.Run("a tiny budget drops sources from the end", func(t *testing.T) {
		first := "Web results for this message (the app lists them under your answer; don't cite them inline or list them):\n[1] A — https://a.example/\nsnippet a"
		if got := SearchBlock(sources, EstimateTokens(first)); got != first {
			t.Errorf("block = %q, want only the first source's snippet", got)
		}
		if got := SearchBlock(sources, 3); got != "" {
			t.Errorf("block = %q, want none", got)
		}
	})
	t.Run("no sources write nothing", func(t *testing.T) {
		if got := SearchBlock(nil, 1000); got != "" {
			t.Errorf("block = %q", got)
		}
	})
}
