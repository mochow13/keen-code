package llm

import (
	"fmt"
	"strings"

	"github.com/mochow13/keen-code/internal/config"
	"github.com/mochow13/keen-code/internal/llm/core"
	"github.com/mochow13/keen-code/internal/llm/providerconfig"
	"github.com/mochow13/keen-code/internal/providers"
)

const (
	deepSeekBaseURL         = "https://api.deepseek.com/"
	moonshotAIBaseURL       = "https://api.moonshot.ai/v1/"
	zaiBaseURL              = "https://api.z.ai/api/paas/v4/"
	miniMaxBaseURL          = "https://api.minimax.io/anthropic"
	openCodeGoBaseURL       = "https://opencode.ai/zen/go"
	openCodeGoGoogleBaseURL = "https://opencode.ai/inference/go/google/"
	yoloAutoBaseURL         = "https://yolo-auto.com/v1/"
)

func NewClient(cfg *config.ResolvedConfig) (LLMClient, error) {
	if config.RequiresAPIKey(cfg.Provider) && cfg.APIKey == "" {
		return nil, fmt.Errorf("API key is required. %s", config.ConfigFixHint)
	}
	if cfg.Model == "" {
		return nil, fmt.Errorf("model is required. %s", config.ConfigFixHint)
	}
	thinkingEffort, err := providers.ResolveThinkingEffort(cfg.Provider, cfg.Model, cfg.ThinkingEffort)
	if err != nil {
		return nil, err
	}
	resolved := *cfg
	resolved.ThinkingEffort = thinkingEffort
	cfg = &resolved

	contextWindowTokenCount := contextWindowForProviderModel(providerconfig.Provider(cfg.Provider), cfg.Model)

	switch cfg.Provider {
	case config.ProviderAnthropic:
		return NewAnthropicClient(&providerconfig.ClientConfig{
			Provider:            providerconfig.Provider(cfg.Provider),
			APIKey:              cfg.APIKey,
			APIKeyHelper:        cfg.APIKeyHelper,
			Model:               cfg.Model,
			ThinkingEffort:      cfg.ThinkingEffort,
			BaseURL:             cfg.BaseURL,
			ContextWindowTokens: contextWindowTokenCount,
			Headers:             cfg.Headers,
		})
	case config.ProviderMiniMax:
		return NewAnthropicClient(&providerconfig.ClientConfig{
			Provider:            providerconfig.Provider(cfg.Provider),
			APIKey:              cfg.APIKey,
			Model:               cfg.Model,
			ThinkingEffort:      cfg.ThinkingEffort,
			BaseURL:             cfg.BaseURL,
			ContextWindowTokens: contextWindowTokenCount,
			Headers:             cfg.Headers,
		})
	case config.ProviderGoogleAI:
		return NewGenkitClient(&providerconfig.ClientConfig{
			Provider:            providerconfig.Provider(cfg.Provider),
			APIKey:              cfg.APIKey,
			Model:               cfg.Model,
			ThinkingEffort:      cfg.ThinkingEffort,
			BaseURL:             cfg.BaseURL,
			ContextWindowTokens: contextWindowTokenCount,
			Headers:             cfg.Headers,
		})
	case config.ProviderOpenAI:
		return NewOpenAIResponsesClient(&providerconfig.ClientConfig{
			Provider:            providerconfig.Provider(cfg.Provider),
			APIKey:              cfg.APIKey,
			Model:               cfg.Model,
			ThinkingEffort:      cfg.ThinkingEffort,
			BaseURL:             cfg.BaseURL,
			ContextWindowTokens: contextWindowTokenCount,
			Headers:             cfg.Headers,
		})
	case config.ProviderOpenAICodex:
		return NewOpenAICodexClient(&providerconfig.ClientConfig{
			Provider:            providerconfig.Provider(cfg.Provider),
			Model:               cfg.Model,
			ThinkingEffort:      cfg.ThinkingEffort,
			ContextWindowTokens: contextWindowTokenCount,
			Headers:             cfg.Headers,
		})
	case config.ProviderBedrock:
		return NewBedrockClient(&providerconfig.ClientConfig{
			Provider:            providerconfig.Provider(cfg.Provider),
			APIKey:              cfg.APIKey,
			Model:               cfg.Model,
			BaseURL:             cfg.BaseURL,
			ThinkingEffort:      cfg.ThinkingEffort,
			ContextWindowTokens: contextWindowTokenCount,
			Headers:             cfg.Headers,
		})
	case config.ProviderDeepSeek,
		config.ProviderMoonshotAI,
		config.ProviderZAI,
		config.ProviderYoloAuto,
		config.ProviderOpenAICompatible:
		return NewOpenAICompatibleClient(&providerconfig.ClientConfig{
			Provider:            providerconfig.Provider(cfg.Provider),
			APIKey:              cfg.APIKey,
			APIKeyHelper:        cfg.APIKeyHelper,
			Model:               cfg.Model,
			ThinkingEffort:      cfg.ThinkingEffort,
			BaseURL:             cfg.BaseURL,
			ContextWindowTokens: contextWindowTokenCount,
			Headers:             cfg.Headers,
		})
	case config.ProviderOpenCodeGo:
		if isOpenCodeGoGeminiModel(cfg.Model) {
			baseURL := cfg.BaseURL
			if baseURL == "" {
				baseURL = openCodeGoGoogleBaseURL
			}
			return NewGenkitClient(&providerconfig.ClientConfig{
				Provider:            providerconfig.Provider(cfg.Provider),
				APIKey:              cfg.APIKey,
				Model:               cfg.Model,
				ThinkingEffort:      cfg.ThinkingEffort,
				BaseURL:             baseURL,
				ContextWindowTokens: contextWindowTokenCount,
				Headers:             cfg.Headers,
			})
		}
		if isOpenCodeGoResponsesModel(cfg.Model) {
			baseURL := cfg.BaseURL
			if baseURL == "" {
				baseURL = openCodeGoBaseURL + "/v1/"
			}
			return NewOpenAIResponsesClient(&providerconfig.ClientConfig{
				Provider:            providerconfig.Provider(cfg.Provider),
				APIKey:              cfg.APIKey,
				Model:               cfg.Model,
				ThinkingEffort:      cfg.ThinkingEffort,
				BaseURL:             baseURL,
				ContextWindowTokens: contextWindowTokenCount,
				Headers:             cfg.Headers,
			})
		}
		if isOpenCodeGoAnthropicModel(cfg.Model) {
			return NewAnthropicClient(&providerconfig.ClientConfig{
				Provider:            providerconfig.Provider(cfg.Provider),
				APIKey:              cfg.APIKey,
				Model:               cfg.Model,
				BaseURL:             cfg.BaseURL,
				ThinkingEffort:      cfg.ThinkingEffort,
				ContextWindowTokens: contextWindowTokenCount,
				Headers:             cfg.Headers,
			})
		}
		return NewOpenAICompatibleClient(&providerconfig.ClientConfig{
			Provider:            providerconfig.Provider(cfg.Provider),
			APIKey:              cfg.APIKey,
			APIKeyHelper:        cfg.APIKeyHelper,
			Model:               cfg.Model,
			ThinkingEffort:      cfg.ThinkingEffort,
			BaseURL:             cfg.BaseURL,
			ContextWindowTokens: contextWindowTokenCount,
			Headers:             cfg.Headers,
		})
	default:
		return nil, fmt.Errorf("unsupported provider: %s. %s", cfg.Provider, config.ConfigFixHint)
	}
}

func contextWindowForProviderModel(provider providerconfig.Provider, model string) int {
	registry, err := providers.Load()
	if err != nil {
		return core.DefaultContextWindowTokenCount
	}
	contextWindowTokenCount, ok := registry.GetModelContextWindow(string(provider), model)
	if !ok {
		return core.DefaultContextWindowTokenCount
	}
	return contextWindowTokenCount
}

func isOpenCodeGoMiniMaxModel(model string) bool {
	return strings.HasPrefix(model, "minimax-")
}

func isOpenCodeGoAnthropicModel(model string) bool {
	return (isOpenCodeGoMiniMaxModel(model) && model != "minimax-m3.1-flash") || isOpenCodeGoQwenModel(model) || strings.HasPrefix(model, "claude-")
}

func isOpenCodeGoDeepSeekModel(model string) bool {
	return strings.HasPrefix(model, "deepseek-")
}

func isOpenCodeGoGLMModel(model string) bool {
	return strings.HasPrefix(model, "glm-")
}

func isOpenCodeGoLongCatModel(model string) bool {
	return strings.HasPrefix(model, "longcat-")
}

func isOpenCodeGoGeminiModel(model string) bool {
	return strings.HasPrefix(model, "gemini-")
}

func isOpenCodeGoKimiModel(model string) bool {
	return strings.HasPrefix(model, "kimi-")
}

func isOpenCodeGoQwenModel(model string) bool {
	return strings.HasPrefix(model, "qwen")
}

func isOpenCodeGoReasoningEffortModel(model string) bool {
	return model == "grok-4.5" ||
		model == "glm-5.2" || model == "glm-5.3" || model == "glm-5.3-flash" || model == "glm-5.3-fast" ||
		model == "kimi-k3" || model == "kimi-k3.1-pro" || model == "kimi-k3.1-pro-fast" || model == "kimi-k3.2-flash" ||
		model == "hy3" || model == "hy4-preview" ||
		model == "minimax-m3.1-flash" || model == "subq-savant-1.4" || model == "subq-savant-1.5"
}

func isOpenCodeGoResponsesModel(model string) bool {
	return model == "gpt-6-luna" ||
		model == "gpt-5.6-luna" ||
		model == "grok-4.7" ||
		model == "grok-4.6" ||
		model == "muse-spark-1.2-contributor" ||
		model == "muse-spark-1.3-contributor"
}
