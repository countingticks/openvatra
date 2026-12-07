package api

import (
	"context"
	"net/http"

	"github.com/countingticks/openvatra/core/internal/search"
)

// Search is what the search routes need; *search.Service implements it.
type Search interface {
	Status() search.SearchStatus
	SetKey(provider, key string) error
	DeleteKey(provider string) error
	Test(ctx context.Context) search.SearchTestResult
}

// SearchKeyPath names the provider a key is for.
type SearchKeyPath struct {
	Provider string `path:"provider" enum:"brave,google,tavily" doc:"google is Google's results through Serper"`
}

type SearchKeyBody struct {
	Provider string `path:"provider" enum:"brave,google,tavily" doc:"google is Google's results through Serper"`
	Key      string `json:"key" doc:"the provider's API key; 1 to 200 printable characters once trimmed"`
}

// searchRoutes set up web search; the key goes in and never comes back out.
func searchRoutes(s Search) []Route {
	return []Route{
		JSON(http.MethodGet, "/api/search", UI, "getSearch", "The web search setup and whether a key is saved",
			func(context.Context, struct{}) (search.SearchStatus, error) { return s.Status(), nil }),
		JSON(http.MethodPut, "/api/search/keys/{provider}", UI, "setSearchKey", "Save a search provider's key, encrypted",
			func(_ context.Context, in SearchKeyBody) (NoContent, error) {
				return NoContent{}, s.SetKey(in.Provider, in.Key)
			}).
			WithErrors("invalid_request", "invalid_key", "internal"),
		JSON(http.MethodDelete, "/api/search/keys/{provider}", UI, "deleteSearchKey", "Remove a search provider's saved key",
			func(_ context.Context, in SearchKeyPath) (NoContent, error) {
				return NoContent{}, s.DeleteKey(in.Provider)
			}).
			WithErrors("invalid_request", "internal"),
		JSON(http.MethodPost, "/api/search/test", UI, "testSearch", "Run one test search with the configured provider",
			func(ctx context.Context, _ struct{}) (search.SearchTestResult, error) { return s.Test(ctx), nil }),
	}
}
