package passages_test

import (
	"math"
	"slices"
	"testing"

	"github.com/countingticks/openvatra/core/internal/passages"
)

func testDocs() [][]string {
	return [][]string{{"go", "go", "lang"}, {"rust", "lang"}, {"go"}}
}

func TestBM25Score(t *testing.T) {
	got := passages.NewBM25(testDocs()).Score([]string{"go"})
	if got[0] <= 0 || got[2] <= 0 || got[1] != 0 {
		t.Fatalf("scores = %v", got)
	}
	// N=3, df=2, avgdl=2; doc 2 has tf=1, len=1
	idf := math.Log(1 + (3-2+0.5)/(2+0.5))
	want := idf * 1 * 2.2 / (1 + 1.2*(1-0.75+0.75*1/2.0))
	if math.Abs(got[2]-want) > 1e-9 {
		t.Errorf("doc 2 = %v, want %v", got[2], want)
	}
}

func TestBM25RarerTermOutweighs(t *testing.T) {
	got := passages.NewBM25(testDocs()).Score([]string{"rust"})
	if got[1] <= got[0] || got[1] <= got[2] {
		t.Errorf("scores = %v", got)
	}
}

func TestBM25QueryRepeatCountsOnce(t *testing.T) {
	x := passages.NewBM25(testDocs())
	if a, b := x.Score([]string{"go", "go"}), x.Score([]string{"go"}); !slices.Equal(a, b) {
		t.Errorf("%v != %v", a, b)
	}
}

func TestBM25LongerDocsScoreLower(t *testing.T) {
	got := passages.NewBM25([][]string{{"go", "x", "y", "z"}, {"go"}}).Score([]string{"go"})
	if got[0] >= got[1] {
		t.Errorf("scores = %v", got)
	}
}

func TestBM25Degenerate(t *testing.T) {
	if got := passages.NewBM25(testDocs()).Score(nil); !slices.Equal(got, []float64{0, 0, 0}) {
		t.Errorf("empty query = %v", got)
	}
	if got := passages.NewBM25(nil).Score([]string{"go"}); got == nil || len(got) != 0 {
		t.Errorf("no docs = %#v", got)
	}
	if got := passages.NewBM25([][]string{{}, nil}).Score([]string{"go"}); !slices.Equal(got, []float64{0, 0}) {
		t.Errorf("empty docs = %v", got)
	}
}

func TestBM25CopiesDocs(t *testing.T) {
	docs := testDocs()
	x := passages.NewBM25(docs)
	before := x.Score([]string{"go"})
	docs[1][0] = "go"
	docs[2][0] = "rust"
	if after := x.Score([]string{"go"}); !slices.Equal(before, after) {
		t.Errorf("%v != %v", before, after)
	}
}
