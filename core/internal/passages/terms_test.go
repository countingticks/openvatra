package passages_test

import (
	"slices"
	"testing"

	"github.com/countingticks/openvatra/core/internal/passages"
)

func TestTerms(t *testing.T) {
	tests := []struct {
		name, in string
		want     []string
	}{
		{"stop words and single runes", "The Price of Go 1.24, in 2026!", []string{"price", "go", "24", "2026"}},
		{"romanian folds", "Știri: Ţara și Țările", []string{"stiri", "tara", "tarile"}},
		{"other diacritics", "Straße café niño über", []string{"strasse", "cafe", "nino", "uber"}},
		{"repeats kept", "go go go", []string{"go", "go", "go"}},
		{"punctuation only", "!? ... --", nil},
		{"empty", "", nil},
		{"digits and letters", "gpt4o", []string{"gpt4o"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := passages.Terms(tt.in); !slices.Equal(got, tt.want) {
				t.Errorf("Terms(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
