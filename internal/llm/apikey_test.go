package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/mochow13/keen-code/internal/config"
	"github.com/mochow13/keen-code/internal/llm/core"
	"github.com/mochow13/keen-code/internal/llm/providerconfig"
)

func TestOpenAICompatibleClient_APIKeyHelperRefreshesOnUnauthorized(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(keyFile, []byte("first-key"), 0o600); err != nil {
		t.Fatalf("failed to write key file: %v", err)
	}

	var mu sync.Mutex
	var authHeaders []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		authHeaders = append(authHeaders, r.Header.Get("Authorization"))
		attempt := len(authHeaders)
		mu.Unlock()

		if attempt == 1 {
			if err := os.WriteFile(keyFile, []byte("second-key"), 0o600); err != nil {
				t.Errorf("failed to rotate key file: %v", err)
			}
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer server.Close()

	client, err := NewOpenAICompatibleClient(&providerconfig.ClientConfig{
		Provider:     providerconfig.Provider(config.ProviderDeepSeek),
		APIKey:       "stale-key",
		APIKeyHelper: fmt.Sprintf("cat %q", keyFile),
		Model:        "deepseek-v4-pro",
		BaseURL:      server.URL,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	eventCh, err := client.StreamChat(context.Background(), []core.Message{{Role: core.RoleUser, Content: "hi"}}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for event := range eventCh {
		if event.Type == core.StreamEventTypeError {
			t.Fatalf("unexpected stream error: %v", event.Error)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	want := []string{"Bearer first-key", "Bearer second-key"}
	if !slices.Equal(authHeaders, want) {
		t.Fatalf("expected Authorization headers %v, got %v", want, authHeaders)
	}
}
