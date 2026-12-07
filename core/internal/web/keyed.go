package web

import "net/http"

// KeyedConfig configures a searcher that needs an API key (Serper, Tavily).
type KeyedConfig struct {
	BaseURL   string       // "" = the provider's API; --search-base in e2e
	Key       string       // "" = every Search returns ErrNoKey
	Client    *http.Client // nil = a client with a 10 s timeout
	UserAgent string
}
