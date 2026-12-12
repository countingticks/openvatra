package event

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestInputParts(t *testing.T) {
	file := Attachment{ID: "a1", Kind: "text", Name: "a.txt", Size: 3, Mime: "text/plain", Tokens: 2}
	tests := []struct {
		name   string
		text   string
		quotes []Quote
		files  []Attachment
		want   []MessagePart
	}{
		{"with a quote", "t", []Quote{{Text: "q"}}, nil, []MessagePart{{Kind: "quote", Text: "q"}, {Kind: "text", Text: "t"}}},
		{"InputParts puts every quote first, in order", "t", []Quote{{Text: "q1"}, {Text: "q2"}}, nil,
			[]MessagePart{{Kind: "quote", Text: "q1"}, {Kind: "quote", Text: "q2"}, {Kind: "text", Text: "t"}}},
		{"InputParts puts the reply on its quote part, and leaves a blank text out", " ", []Quote{{Text: "q", Reply: "why?"}}, nil,
			[]MessagePart{{Kind: "quote", Text: "q", Reply: "why?"}}},
		{"without", "t", nil, nil, []MessagePart{{Kind: "text", Text: "t"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := InputParts(tt.text, tt.quotes, tt.files); !slices.Equal(got, tt.want) {
				t.Errorf("InputParts = %v, want %v", got, tt.want)
			}
		})
	}
	t.Run("InputParts puts attachments first, then quotes, then the text", func(t *testing.T) {
		got := InputParts("t", []Quote{{Text: "q"}}, []Attachment{file, {ID: "a2", Name: "b.md"}})
		kinds := []string{}
		for _, p := range got {
			kinds = append(kinds, p.Kind)
		}
		if !slices.Equal(kinds, []string{"attachment", "attachment", "quote", "text"}) {
			t.Fatalf("kinds = %v", kinds)
		}
		if got[0].Attachment == nil || *got[0].Attachment != file || got[0].Text != "" || got[1].Attachment.ID != "a2" {
			t.Errorf("attachment parts = %+v, %+v", got[0], got[1])
		}
	})
}

func TestAttachmentsOf(t *testing.T) {
	t.Run("AttachmentsOf round-trips what InputParts stored, in order", func(t *testing.T) {
		want := []Attachment{{ID: "a1", Kind: "text", Name: "a.txt", Size: 3, Mime: "text/plain", Tokens: 2}, {ID: "a2", Name: "b.md"}}
		if got := AttachmentsOf(InputParts("t", []Quote{{Text: "q"}}, want)); !slices.Equal(got, want) {
			t.Errorf("AttachmentsOf = %v, want %v", got, want)
		}
	})
	t.Run("nil without attachments", func(t *testing.T) {
		if got := AttachmentsOf(InputParts("t", nil, nil)); got != nil {
			t.Errorf("AttachmentsOf without attachments = %v", got)
		}
	})
}

func TestQuotesOf(t *testing.T) {
	t.Run("QuotesOf lists the quote parts in order, with their replies", func(t *testing.T) {
		want := []Quote{{Text: "q1", Reply: "r1"}, {Text: "q2"}}
		if got := QuotesOf(InputParts("t", want, nil)); !slices.Equal(got, want) {
			t.Errorf("QuotesOf = %v, want %v", got, want)
		}
	})
	t.Run("nil without a quote", func(t *testing.T) {
		if got := QuotesOf(InputParts("t", nil, nil)); got != nil {
			t.Errorf("QuotesOf without a quote = %q", got)
		}
	})
}

func TestSearchShapes(t *testing.T) {
	t.Run("chat.options without search decodes to false", func(t *testing.T) {
		var got ChatOptions
		if err := json.Unmarshal([]byte(`{"thinking":true,"effort":"medium","preset":"default","instructions":""}`), &got); err != nil {
			t.Fatal(err)
		}
		if got.Search {
			t.Errorf("Search = true, want false")
		}
	})
	t.Run("a search part round-trips with its outcome", func(t *testing.T) {
		want := MessagePart{Kind: "search", Search: &WebSearch{
			Queries: []string{"go 1.26"},
			Sources: []SearchSource{{N: 1, Title: "Go", URL: "https://go.dev/", Snippet: "s", Fetched: true}},
			Failed:  "",
		}}
		b, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		var got MessagePart
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		if got.Kind != "search" || got.Search == nil || !slices.Equal(got.Search.Queries, want.Search.Queries) ||
			!slices.Equal(got.Search.Sources, want.Search.Sources) || got.Search.Failed != "" {
			t.Errorf("decoded %+v from %s", got, b)
		}
	})
}

func TestQuoteDecodes(t *testing.T) {
	t.Run("a Quote decodes from a bare string, and from an object with a reply", func(t *testing.T) {
		var got []Quote
		if err := json.Unmarshal([]byte(`["old",{"text":"new","reply":"why?"},{"text":"plain"}]`), &got); err != nil {
			t.Fatal(err)
		}
		if want := []Quote{{Text: "old"}, {Text: "new", Reply: "why?"}, {Text: "plain"}}; !slices.Equal(got, want) {
			t.Errorf("decoded %v, want %v", got, want)
		}
	})
	t.Run("a quote of another JSON type is an error", func(t *testing.T) {
		var got Quote
		if err := json.Unmarshal([]byte(`5`), &got); err == nil {
			t.Errorf("decoded %v from a number", got)
		}
	})
}

func TestChatOptionsEqualFollowsTheSamplingPointers(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	mk := func(temp float64) ChatOptions {
		return ChatOptions{Effort: "low", Preset: "custom", Sampling: &ChatSampling{Temperature: f(temp)}}
	}
	for name, tc := range map[string]struct {
		a, b ChatOptions
		want bool
	}{
		"equal values in separate pointers": {mk(0.4), mk(0.4), true},
		"one field differs":                 {mk(0.4), mk(0.5), false},
		"only one has sampling":             {mk(0.4), ChatOptions{Effort: "low", Preset: "custom"}, false},
		"neither has sampling":              {ChatOptions{Effort: "low"}, ChatOptions{Effort: "low"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			if got := tc.a.Equal(tc.b); got != tc.want {
				t.Errorf("Equal = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestChatOptionsWithoutSamplingDecodeToNilAndMarshalWithoutTheKey(t *testing.T) {
	var o ChatOptions
	if err := json.Unmarshal([]byte(`{"thinking":true,"effort":"low","preset":"default","instructions":""}`), &o); err != nil {
		t.Fatal(err)
	}
	if o.Sampling != nil {
		t.Errorf("sampling = %+v, want nil", o.Sampling)
	}
	b, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if _, has := m["sampling"]; has {
		t.Errorf("marshalled %s", b)
	}
}
