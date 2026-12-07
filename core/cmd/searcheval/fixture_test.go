package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/countingticks/openvatra/core/internal/web"
)

// fixture describes a fixture folder: the questions, each question's recorded search and the recorded pages by URL.
type fixture struct {
	questions []question
	serp      map[string]serp
	pages     map[string]testPage
}

// testPage is a recorded page; a status outside 2xx is indexed without a file.
type testPage struct {
	status      int
	contentType string
	html        string
}

// writeFixture writes fx gzipped into a temporary folder and returns it.
func writeFixture(t *testing.T, fx fixture) string {
	t.Helper()
	dir := t.TempDir()
	writeJSON(t, filepath.Join(dir, "questions.json"), fx.questions)
	for id, s := range fx.serp {
		writeJSON(t, filepath.Join(dir, "serp", id+".json"), s)
	}
	index := map[string]pageEntry{}
	for url, p := range fx.pages {
		e := pageEntry{Status: p.status, ContentType: p.contentType}
		if p.status >= 200 && p.status <= 299 {
			e.File = pageFile(url)
			var buf bytes.Buffer
			zw := gzip.NewWriter(&buf)
			if _, err := zw.Write([]byte(p.html)); err != nil {
				t.Fatal(err)
			}
			if err := zw.Close(); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(dir, "pages", e.File), buf.Bytes())
		}
		index[url] = e
	}
	writeJSON(t, filepath.Join(dir, "pages", "index.json"), index)
	return dir
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, b)
}

func writeFile(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func htmlPage(paragraphs ...string) string {
	return "<html><head><title>Page</title></head><body><p>" + strings.Join(paragraphs, "</p><p>") + "</p></body></html>"
}

func page200(html string) testPage {
	return testPage{status: 200, contentType: "text/html", html: html}
}

func hits(urls ...string) []web.Result {
	out := make([]web.Result, len(urls))
	for i, u := range urls {
		out[i] = web.Result{Title: "Title " + u, URL: u, Snippet: "snippet of " + u}
	}
	return out
}
