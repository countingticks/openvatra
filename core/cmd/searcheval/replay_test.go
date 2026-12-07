package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	u1 = "https://one.example/a"
	u2 = "https://two.example/b"
)

// replay runs the tool on dir and returns stdout, stderr and the exit code.
func replay(t *testing.T, dir string, args ...string) (string, string, int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := run(append([]string{"--fixtures", dir}, args...), &out, &errOut)
	return out.String(), errOut.String(), code
}

// fields returns the columns of the line that starts with word, or fails.
func fields(t *testing.T, out, word string) []string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) > 0 && f[0] == word && !strings.HasPrefix(line, " ") {
			return f
		}
	}
	t.Fatalf("no line for %q in:\n%s", word, out)
	return nil
}

func oneQuestion(expect ...string) question {
	return question{ID: "q1", Category: "facts", Text: "what is it", Search: true, Expect: expect, Queries: []string{"find it"}}
}

func TestReplayAnswerInSecondPage(t *testing.T) {
	dir := writeFixture(t, fixture{
		questions: []question{oneQuestion("the secret value")},
		serp:      map[string]serp{"q1": {"find it": hits(u1, u2)}},
		pages: map[string]testPage{
			u1: page200(htmlPage("nothing useful here")),
			u2: page200(htmlPage("the secret value is 42")),
		},
	})
	out, _, code := replay(t, dir)
	f := fields(t, out, "q1") // id category sources pages tokens inPages inBlock rank
	if code != 0 || f[2] != "2" || f[3] != "2" || f[5] != "yes" || f[6] != "yes" || f[7] != "2" {
		t.Errorf("code %d, row %v\n%s", code, f, out)
	}
}

func TestReplayAnswerCutOffByTheBlock(t *testing.T) {
	filler := strings.Repeat("filler words go on and on. ", 300)
	dir := writeFixture(t, fixture{
		questions: []question{oneQuestion("needle phrase")},
		serp:      map[string]serp{"q1": {"find it": hits(u1)}},
		pages:     map[string]testPage{u1: page200(htmlPage(filler, "the needle phrase ends it"))},
	})
	out, _, _ := replay(t, dir, "--context", "2000")
	f := fields(t, out, "q1")
	if f[5] != "yes" || f[6] != "no" || f[7] != "-" {
		t.Errorf("row %v\n%s", f, out)
	}
}

func TestReplayMatching(t *testing.T) {
	for name, expect := range map[string][]string{
		"case and line breaks": {"the ANSWER is 42"},
		"second alternative":   {"not on the page", "answer is 42"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeFixture(t, fixture{
				questions: []question{oneQuestion(expect...)},
				serp:      map[string]serp{"q1": {"find it": hits(u1)}},
				pages:     map[string]testPage{u1: page200(htmlPage("The Answer", "is   42"))},
			})
			out, _, _ := replay(t, dir)
			if f := fields(t, out, "q1"); f[5] != "yes" || f[6] != "yes" || f[7] != "1" {
				t.Errorf("row %v", f)
			}
		})
	}
}

func TestReplayFailedPageIsNotRead(t *testing.T) {
	dir := writeFixture(t, fixture{
		questions: []question{oneQuestion("x")},
		serp:      map[string]serp{"q1": {"find it": hits(u1, u2)}},
		pages: map[string]testPage{
			u1: {status: 404, contentType: "text/html"},
			u2: page200(htmlPage("some text")),
		},
	})
	out, _, _ := replay(t, dir)
	if f := fields(t, out, "q1"); f[2] != "2" || f[3] != "1" {
		t.Errorf("row %v", f)
	}
}

func TestReplayUnrecordedQuery(t *testing.T) {
	q := oneQuestion("found")
	q.Queries = []string{"find it", "never recorded"}
	dir := writeFixture(t, fixture{
		questions: []question{q},
		serp:      map[string]serp{"q1": {"find it": hits(u1)}},
		pages:     map[string]testPage{u1: page200(htmlPage("found it"))},
	})
	out, _, _ := replay(t, dir)
	if f := fields(t, out, "q1"); f[2] != "1" || f[6] != "yes" {
		t.Errorf("row %v", f)
	}
}

func TestReplayNotRecordedAndNoSearch(t *testing.T) {
	skip := question{ID: "chat", Category: "talk", Text: "hello there, how are you today", Search: false}
	missing := question{ID: "later", Category: "facts", Text: "not recorded yet", Search: true, Expect: []string{"x"}}
	dir := writeFixture(t, fixture{
		questions: []question{oneQuestion("found"), skip, missing},
		serp:      map[string]serp{"q1": {"find it": hits(u1)}},
		pages:     map[string]testPage{u1: page200(htmlPage("found it"))},
	})
	out, _, _ := replay(t, dir)
	_, rest, _ := strings.Cut(out, "No search needed:")
	noSearch, notRecorded, _ := strings.Cut(rest, "Not recorded:")
	if !strings.Contains(noSearch, "chat") || !strings.Contains(noSearch, "hello there") || strings.Contains(noSearch, "later") {
		t.Errorf("no search section:\n%s", noSearch)
	}
	if !strings.Contains(notRecorded, "later") || strings.Contains(notRecorded, "chat") {
		t.Errorf("not recorded section:\n%s", notRecorded)
	}
	if f := fields(t, out, "total"); f[1] != "1" {
		t.Errorf("total %v", f)
	}
}

func TestReplaySummary(t *testing.T) {
	mk := func(id, category string, expect string) question {
		return question{ID: id, Category: category, Text: id, Search: true, Expect: []string{expect}, Queries: []string{"find it"}}
	}
	dir := writeFixture(t, fixture{
		questions: []question{mk("a1", "alpha", "found"), mk("a2", "alpha", "absent"), mk("b1", "beta", "found")},
		serp: map[string]serp{
			"a1": {"find it": hits(u1)}, "a2": {"find it": hits(u1)}, "b1": {"find it": hits(u1)},
		},
		pages: map[string]testPage{u1: page200(htmlPage("found it"))},
	})
	out, _, _ := replay(t, dir)
	tokens := fields(t, out, "a1")[4]
	for category, want := range map[string][]string{
		"alpha": {"alpha", "2", "50%", "50%", tokens},
		"beta":  {"beta", "1", "100%", "100%", tokens},
		"total": {"total", "3", "67%", "67%", tokens},
	} {
		if got := fields(t, out, category); strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("%s: %v, want %v", category, got, want)
		}
	}
}

func TestReplayOnly(t *testing.T) {
	q2 := oneQuestion("found")
	q2.ID = "q2"
	dir := writeFixture(t, fixture{
		questions: []question{oneQuestion("found"), q2},
		serp:      map[string]serp{"q1": {"find it": hits(u1)}, "q2": {"find it": hits(u1)}},
		pages:     map[string]testPage{u1: page200(htmlPage("found it"))},
	})
	out, _, code := replay(t, dir, "--only", "q2")
	if code != 0 || strings.Contains(out, "q1 ") || !strings.Contains(out, "q2 ") {
		t.Errorf("code %d\n%s", code, out)
	}
	_, errOut, code := replay(t, dir, "--only", "nope")
	if code != 1 || strings.TrimSpace(errOut) != "unknown question: nope" {
		t.Errorf("unknown: code %d, %q", code, errOut)
	}
}

func TestReplayBadFixtures(t *testing.T) {
	dir := writeFixture(t, fixture{questions: []question{oneQuestion("x")}})
	if err := os.WriteFile(filepath.Join(dir, "questions.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, errOut, code := replay(t, dir)
	if code != 1 || !strings.HasPrefix(errOut, "questions.json: ") {
		t.Errorf("broken: code %d, %q", code, errOut)
	}

	missing := filepath.Join(t.TempDir(), "absent")
	_, errOut, code = replay(t, missing)
	if code != 1 || strings.TrimSpace(errOut) != "no fixtures at "+missing {
		t.Errorf("missing: code %d, %q", code, errOut)
	}
}
