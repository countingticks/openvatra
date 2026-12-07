package passages

import "math"

const (
	k1 = 1.2
	b  = 0.75
)

// BM25 scores documents (lists of terms) against a query.
type BM25 struct {
	tf    []map[string]int // term counts per document
	lens  []int
	df    map[string]int
	avgdl float64
}

// NewBM25 indexes docs; it copies what it needs, so changing docs afterwards changes nothing.
func NewBM25(docs [][]string) *BM25 {
	x := &BM25{tf: make([]map[string]int, len(docs)), lens: make([]int, len(docs)), df: map[string]int{}}
	total := 0
	for i, d := range docs {
		x.tf[i] = map[string]int{}
		for _, t := range d {
			x.tf[i][t]++
		}
		for t := range x.tf[i] {
			x.df[t]++
		}
		x.lens[i] = len(d)
		total += len(d)
	}
	if len(docs) > 0 {
		x.avgdl = float64(total) / float64(len(docs))
	}
	return x
}

// Score returns one score per document, in the order of NewBM25's docs. A query term counts once.
func (x *BM25) Score(query []string) []float64 {
	scores := make([]float64, len(x.tf))
	if x.avgdl == 0 {
		return scores
	}
	n := float64(len(x.tf))
	seen := map[string]bool{}
	for _, t := range query {
		if seen[t] {
			continue
		}
		seen[t] = true
		df := float64(x.df[t])
		if df == 0 {
			continue
		}
		idf := math.Log(1 + (n-df+0.5)/(df+0.5))
		for i, tf := range x.tf {
			f := float64(tf[t])
			if f == 0 {
				continue
			}
			scores[i] += idf * f * (k1 + 1) / (f + k1*(1-b+b*float64(x.lens[i])/x.avgdl))
		}
	}
	return scores
}
