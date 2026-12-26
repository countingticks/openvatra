package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/countingticks/openvatra/core/internal/prompts"
)

// promptsFixture is the routes over an empty folder that isn't made yet; trash is what deleting answers.
type promptsFixture struct {
	t     *testing.T
	h     http.Handler
	dir   string
	trash error
}

func newPromptsFixture(t *testing.T) *promptsFixture {
	t.Helper()
	f := &promptsFixture{t: t, dir: filepath.Join(t.TempDir(), "prompts")}
	f.h = testHandler(t, Deps{Prompts: prompts.New(prompts.Config{Dir: f.dir, Trash: func(path string) error {
		if f.trash != nil {
			return f.trash
		}
		return os.Remove(path)
	}})})
	return f
}

// call sends a request and decodes a successful answer into out.
func (f *promptsFixture) call(method, path, body string, status int, out any) {
	f.t.Helper()
	rec := callHandler(f.h, method, path, body)
	if rec.Code != status {
		f.t.Fatalf("%s %s = %d %s, want %d", method, path, rec.Code, rec.Body, status)
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			f.t.Fatal(err)
		}
	}
}

func TestPromptRoutesListMakeRenameAndDelete(t *testing.T) {
	f := newPromptsFixture(t)
	if rec := callHandler(f.h, http.MethodGet, "/api/prompts", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"prompts":[]`) {
		t.Fatalf("GET without a folder = %d %s, want an empty list", rec.Code, rec.Body)
	}

	var made, got PromptItem
	f.call(http.MethodPost, "/api/prompts", `{"name":"rezumă","description":"d","body":"Sum up","persona":false}`,
		http.StatusCreated, &made)
	if made.Name != "rezumă" || made.Description != "d" || made.Body != "Sum up" || made.Persona || made.UpdatedAt == 0 || made.Problem != nil {
		t.Errorf("POST = %+v", made)
	}

	f.call(http.MethodPut, "/api/prompts/rezum%C4%83", `{"name":"rezumă","description":"","body":"Shorter","persona":true}`,
		http.StatusOK, &got)
	if got.Body != "Shorter" || got.Description != "" || !got.Persona {
		t.Errorf("PUT = %+v", got)
	}
	f.call(http.MethodPut, "/api/prompts/rezum%C4%83", `{"name":"sum","description":"","body":"Shorter","persona":true}`,
		http.StatusOK, &got)
	if got.Name != "sum" {
		t.Errorf("PUT with another name = %+v", got)
	}

	var list PromptList
	f.call(http.MethodGet, "/api/prompts", "", http.StatusOK, &list)
	if len(list.Prompts) != 1 || list.Prompts[0] != got {
		t.Errorf("GET = %+v, want only %+v", list, got)
	}

	f.call(http.MethodDelete, "/api/prompts/sum", "", http.StatusNoContent, nil)
	f.call(http.MethodGet, "/api/prompts", "", http.StatusOK, &list)
	if len(list.Prompts) != 0 {
		t.Errorf("GET after DELETE = %+v", list)
	}
}

func TestPromptRoutesSayWhyAFileCantBeUsed(t *testing.T) {
	f := newPromptsFixture(t)
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"a.md": "---\nnope\n---\nx", "b.md": ""} {
		if err := os.WriteFile(filepath.Join(f.dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rec := callHandler(f.h, http.MethodGet, "/api/prompts", "")
	var list PromptList
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Prompts) != 2 {
		t.Fatalf("GET = %d %s", rec.Code, rec.Body)
	}
	want := PromptProblem{Message: `This line isn't "key: value".`, Line: 2}
	if p := list.Prompts[0].Problem; p == nil || *p != want {
		t.Errorf("problem = %+v, want %+v", p, want)
	}
	if !strings.Contains(rec.Body.String(), `"problem":{"message":"There is no text under the frontmatter."}`) {
		t.Errorf("a problem without a line: %s", rec.Body)
	}
}

func TestPromptRoutesAnswerErrors(t *testing.T) {
	const body = `{"name":"a","description":"","body":"x","persona":false}`
	cases := map[string]struct {
		method, path, body string
		trash              error
		status             int
		code, message      string
	}{
		"a name in use": {http.MethodPost, "/api/prompts", body, nil, 409, "prompt_exists", "There is already a prompt or persona with this name."},
		"a rename onto a name in use": {http.MethodPut, "/api/prompts/b", body, nil, 409, "prompt_exists",
			"There is already a prompt or persona with this name."},
		"an empty text": {http.MethodPost, "/api/prompts", `{"name":"c","description":"","body":"","persona":false}`, nil,
			400, "bad_prompt", "The text is empty."},
		"a bad name": {http.MethodPut, "/api/prompts/a", `{"name":"A","description":"","body":"x","persona":false}`, nil,
			400, "bad_prompt", ""},
		"a missing field": {http.MethodPost, "/api/prompts", `{"name":"c"}`, nil, 400, "invalid_request", ""},
		"changing none":   {http.MethodPut, "/api/prompts/none", body, nil, 404, "prompt_not_found", "No prompt with that name."},
		"deleting none":   {http.MethodDelete, "/api/prompts/none", "", nil, 404, "prompt_not_found", "No prompt with that name."},
		"no Recycle Bin": {http.MethodDelete, "/api/prompts/a", "", errors.New("no bin"), 500, "trash_failed",
			"The prompt couldn't be moved to the Recycle Bin."},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPromptsFixture(t)
			for _, n := range []string{"a", "b"} {
				f.call(http.MethodPost, "/api/prompts", strings.Replace(body, `"a"`, `"`+n+`"`, 1), http.StatusCreated, nil)
			}
			f.trash = tc.trash
			var got ErrorBody
			rec := callHandler(f.h, tc.method, tc.path, tc.body)
			if rec.Code != tc.status {
				t.Fatalf("got %d %s, want %d", rec.Code, rec.Body, tc.status)
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Error != tc.code || (tc.message != "" && got.Message != tc.message) {
				t.Errorf("error = %+v, want %s %q", got, tc.code, tc.message)
			}
		})
	}
}
