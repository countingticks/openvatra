package budget

import (
	"strings"
	"testing"
)

func TestEstimateTokens(t *testing.T) {
	t.Run("EstimateTokens rounds up", func(t *testing.T) {
		for in, want := range map[string]int{"": 0, "abcdefg": 2, "abcdefgh": 3, strings.Repeat("x", 35): 10, "ăîș": 1} {
			if got := EstimateTokens(in); got != want {
				t.Errorf("EstimateTokens(%q) = %d, want %d", in, got, want)
			}
		}
	})
}

func TestFileBlockFenceIsLongerThanAnyInside(t *testing.T) {
	for name, tc := range map[string]struct{ text, want string }{
		"plain text gets 4": {"hello\nworld", "File: a.md\n````\nhello\nworld\n````"},
		"5 backticks get 6": {"x ````` y ``` z", "File: a.md\n``````\nx ````` y ``` z\n``````"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := FileBlock("a.md", tc.text); got != tc.want {
				t.Errorf("FileBlock = %q, want %q", got, tc.want)
			}
		})
	}
}
