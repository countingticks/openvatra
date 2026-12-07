package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/countingticks/openvatra/core/internal/search"
)

// stubSearch answers with its fields and records what it was asked.
type stubSearch struct {
	status  search.SearchStatus
	result  search.SearchTestResult
	err     error    // from SetKey and DeleteKey
	keys    []string // provider=key
	deletes []string
	tests   int
}

func (s *stubSearch) Status() search.SearchStatus { return s.status }

func (s *stubSearch) SetKey(provider, key string) error {
	s.keys = append(s.keys, provider+"="+key)
	return s.err
}

func (s *stubSearch) DeleteKey(provider string) error {
	s.deletes = append(s.deletes, provider)
	return s.err
}

func (s *stubSearch) Test(context.Context) search.SearchTestResult {
	s.tests++
	return s.result
}

func searchCall(t *testing.T, stub *stubSearch, method, path, body, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "127.0.0.1:53121"
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	testHandler(t, Deps{Search: stub}).ServeHTTP(rec, req)
	return rec
}

func TestGetSearchNeverHasAKey(t *testing.T) {
	url := "http://localhost:8888"
	stub := &stubSearch{status: search.SearchStatus{Provider: "searxng", SearxngURL: &url, KeySet: true}}
	rec := searchCall(t, stub, http.MethodGet, "/api/search", "", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["provider"] != "searxng" || body["searxngUrl"] != url || body["keySet"] != true {
		t.Errorf("body %s, want the stub's status", rec.Body)
	}
	if _, ok := body["key"]; ok {
		t.Errorf("body has a key field: %s", rec.Body)
	}
}

func TestSetSearchKey(t *testing.T) {
	stub := &stubSearch{}
	rec := searchCall(t, stub, http.MethodPut, "/api/search/keys/tavily", `{"key":"abc"}`, testToken)
	if rec.Code != http.StatusNoContent || len(stub.keys) != 1 || stub.keys[0] != "tavily=abc" {
		t.Fatalf("status %d, keys %q, body %s", rec.Code, stub.keys, rec.Body)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("204 with a body: %s", rec.Body)
	}

	stub = &stubSearch{err: search.ErrBadKey}
	rec = searchCall(t, stub, http.MethodPut, "/api/search/keys/brave", `{"key":"a b"}`, testToken)
	if rec.Code != http.StatusBadRequest || errorBody(t, rec)["error"] != "invalid_key" {
		t.Fatalf("bad key: status %d, body %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "a b") {
		t.Errorf("the error echoes the key: %s", rec.Body)
	}

	stub = &stubSearch{err: search.ErrKeyProvider}
	rec = searchCall(t, stub, http.MethodPut, "/api/search/keys/duckduckgo", `{"key":"abc"}`, testToken)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("keyless provider: status %d, body %s", rec.Code, rec.Body)
	}
}

func TestDeleteSearchKey(t *testing.T) {
	stub := &stubSearch{}
	rec := searchCall(t, stub, http.MethodDelete, "/api/search/keys/google", "", testToken)
	if rec.Code != http.StatusNoContent || len(stub.deletes) != 1 || stub.deletes[0] != "google" {
		t.Fatalf("status %d, deletes %q, body %s", rec.Code, stub.deletes, rec.Body)
	}
}

func TestTestSearchPassesTheResultThrough(t *testing.T) {
	stub := &stubSearch{result: search.SearchTestResult{OK: false, Message: "Brave Search refused the key."}}
	rec := searchCall(t, stub, http.MethodPost, "/api/search/test", "", testToken)
	if rec.Code != http.StatusOK || stub.tests != 1 {
		t.Fatalf("status %d, tests %d, body %s", rec.Code, stub.tests, rec.Body)
	}
	var got search.SearchTestResult
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got != stub.result {
		t.Errorf("body %s (%v), want %+v", rec.Body, err, stub.result)
	}
}

func TestSearchRoutesNeedTheToken(t *testing.T) {
	for _, r := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/search", ""},
		{http.MethodPut, "/api/search/keys/brave", `{"key":"abc"}`},
		{http.MethodDelete, "/api/search/keys/brave", ""},
		{http.MethodPost, "/api/search/test", ""},
	} {
		stub := &stubSearch{}
		rec := searchCall(t, stub, r.method, r.path, r.body, "")
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a token = %d, want 401", r.method, r.path, rec.Code)
		}
		if len(stub.keys)+len(stub.deletes)+stub.tests != 0 {
			t.Errorf("%s %s without a token reached the service", r.method, r.path)
		}
	}
}
