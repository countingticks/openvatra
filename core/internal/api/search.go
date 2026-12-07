package api

import (
	"context"
	"net/http"

	"github.com/countingticks/openvatra/core/internal/search"
)

// Search is what the search routes need; *search.Service implements it.
type Search interface {
	Status() search.SearchStatus
	SetKey(key string) error
	DeleteKey() error
	Test(ctx context.Context) search.SearchTestResult
}

type SearchKeyBody struct {
	Key string `json:"key" doc:"the Brave Search API key; 1 to 200 printable characters once trimmed"`
}

// searchRoutes set up web search; the key goes in and never comes back out.
func searchRoutes(s Search) []Route {
	return []Route{
		JSON(http.MethodGet, "/api/search", UI, "getSearch", "The web search setup and whether a key is saved",
			func(context.Context, struct{}) (search.SearchStatus, error) { return s.Status(), nil }),
		JSON(http.MethodPut, "/api/search/key", UI, "setSearchKey", "Save the Brave Search key, encrypted",
			func(_ context.Context, in SearchKeyBody) (NoContent, error) { return NoContent{}, s.SetKey(in.Key) }).
			WithErrors("invalid_request", "invalid_key", "internal"),
		JSON(http.MethodDelete, "/api/search/key", UI, "deleteSearchKey", "Remove the saved Brave Search key",
			func(context.Context, struct{}) (NoContent, error) { return NoContent{}, s.DeleteKey() }).
			WithErrors("internal"),
		JSON(http.MethodPost, "/api/search/test", UI, "testSearch", "Run one test search with the configured provider",
			func(ctx context.Context, _ struct{}) (search.SearchTestResult, error) { return s.Test(ctx), nil }),
	}
}
