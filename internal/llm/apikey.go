package llm

import (
	"net/http"

	"github.com/mochow13/keen-code/internal/config"
)

type httpMiddleware = func(*http.Request, func(*http.Request) (*http.Response, error)) (*http.Response, error)

func apiKeyRefreshMiddleware(resolver *config.APIKeyResolver, setKey func(*http.Request, string)) httpMiddleware {
	return func(req *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
		key, err := resolver.Get()
		if err != nil {
			return nil, err
		}
		setKey(req, key)

		res, err := next(req)
		if err != nil || res.StatusCode != http.StatusUnauthorized {
			return res, err
		}

		res.Body.Close()
		key, err = resolver.Refresh()
		if err != nil {
			return nil, err
		}

		clone := req.Clone(req.Context())
		if req.GetBody != nil {
			clone.Body, err = req.GetBody()
			if err != nil {
				return nil, err
			}
		}
		setKey(clone, key)
		return next(clone)
	}
}

func setAnthropicAPIKey(req *http.Request, key string) {
	req.Header.Set("X-Api-Key", key)
}

func setBearerAPIKey(req *http.Request, key string) {
	req.Header.Set("Authorization", "Bearer "+key)
}
