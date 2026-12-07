package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/countingticks/openvatra/core/internal/web"
)

// question is one recorded question; Queries are what the model wrote for it.
type question struct {
	ID       string   `json:"id"`
	Category string   `json:"category"`
	History  []turn   `json:"history"`
	Text     string   `json:"text"`
	Search   bool     `json:"search"`
	Expect   []string `json:"expect"`
	Queries  []string `json:"queries"`
}

type turn struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// serp is a question's recorded search results by query.
type serp map[string][]web.Result

// MarshalJSON writes results with the lowercase names the fixtures use; web.Result has no tags.
func (s serp) MarshalJSON() ([]byte, error) {
	type result struct {
		Title   string `json:"title"`
		URL     string `json:"url"`
		Snippet string `json:"snippet"`
	}
	out := make(map[string][]result, len(s))
	for q, results := range s {
		out[q] = make([]result, len(results))
		for i, r := range results {
			out[q][i] = result{r.Title, r.URL, r.Snippet}
		}
	}
	return json.Marshal(out)
}

// pageEntry is one recorded page in pages/index.json, keyed by URL.
type pageEntry struct {
	File        string `json:"file"`
	Status      int    `json:"status"`
	ContentType string `json:"contentType"`
	Error       string `json:"error,omitempty"`
}

// fixtures is a loaded fixture folder.
type fixtures struct {
	dir       string
	questions []question
	index     map[string]pageEntry
}

func (f *fixtures) find(id string) (question, bool) {
	for _, q := range f.questions {
		if q.ID == id {
			return q, true
		}
	}
	return question{}, false
}

func (f *fixtures) serpPath(id string) string { return filepath.Join(f.dir, "serp", id+".json") }

// pageFile is the name of a URL's recorded page under pages/.
func pageFile(url string) string {
	sum := sha256.Sum256([]byte(url))
	return hex.EncodeToString(sum[:])[:16] + ".html.gz"
}

// loadFixtures reads questions.json and the page index; a missing folder or questions.json is "no fixtures".
func loadFixtures(dir string) (*fixtures, error) {
	f := &fixtures{dir: dir, index: map[string]pageEntry{}}
	if err := readJSON(filepath.Join(dir, "questions.json"), &f.questions); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("no fixtures at %s", dir)
		}
		return nil, fmt.Errorf("questions.json: %w", err)
	}
	if err := readJSON(filepath.Join(dir, "pages", "index.json"), &f.index); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("pages/index.json: %w", err)
	}
	return f, nil
}

// loadSerp reads a question's recorded search; ok is false when it was never recorded.
func (f *fixtures) loadSerp(id string) (s serp, ok bool, err error) {
	if err := readJSON(f.serpPath(id), &s); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("serp/%s.json: %w", id, err)
	}
	return s, true, nil
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
