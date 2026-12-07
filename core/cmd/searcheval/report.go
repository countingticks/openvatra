package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
)

// report is everything the evaluation prints.
type report struct {
	context     int
	rows        []row
	noSearch    []question
	notRecorded []question
}

func writeLine(w io.Writer, s string) { fmt.Fprintln(w, s) }

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func (r report) write(w io.Writer) {
	fmt.Fprintf(w, "searcheval: %d questions, context %d, block cap %d\n", len(r.rows)+len(r.noSearch)+len(r.notRecorded),
		r.context, r.context/5)

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "id\tcategory\tsources\tpages\ttokens\tinPages\tinBlock\trank")
	for _, x := range r.rows {
		rk := "-"
		if x.rank > 0 {
			rk = strconv.Itoa(x.rank)
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%d\t%s\t%s\t%s\n", x.id, x.category, x.sources, x.pages, x.tokens,
			yesNo(x.inPages), yesNo(x.inBlock), rk)
	}
	tw.Flush()

	listQuestions(w, "No search needed:", r.noSearch)
	listQuestions(w, "Not recorded:", r.notRecorded)

	var categories []string
	by := map[string][]row{}
	for _, x := range r.rows {
		if _, ok := by[x.category]; !ok {
			categories = append(categories, x.category)
		}
		by[x.category] = append(by[x.category], x)
	}
	fmt.Fprintln(w)
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "category\tn\tinBlock\tinPages\tmean tokens")
	for _, c := range categories {
		summary(tw, c, by[c])
	}
	summary(tw, "total", r.rows)
	tw.Flush()
}

func listQuestions(w io.Writer, title string, qs []question) {
	if len(qs) == 0 {
		return
	}
	fmt.Fprintf(w, "\n%s\n", title)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, q := range qs {
		fmt.Fprintf(tw, "  %s\t%s\t%s\n", q.ID, q.Category, cut(q.Text, 60))
	}
	tw.Flush()
}

func cut(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func summary(w io.Writer, name string, rows []row) {
	n := len(rows)
	var inBlock, inPages, tokens int
	for _, x := range rows {
		if x.inBlock {
			inBlock++
		}
		if x.inPages {
			inPages++
		}
		tokens += x.tokens
	}
	if n == 0 {
		fmt.Fprintf(w, "%s\t0\t-\t-\t-\n", name)
		return
	}
	fmt.Fprintf(w, "%s\t%d\t%d%%\t%d%%\t%d\n", name, n, pct(inBlock, n), pct(inPages, n), (tokens+n/2)/n)
}

// pct is part of whole as a rounded percentage.
func pct(part, whole int) int { return (part*100 + whole/2) / whole }
