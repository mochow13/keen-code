package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mochow13/keen-code/internal/config"
	"github.com/mochow13/keen-code/internal/llm/core"
	"github.com/mochow13/keen-code/internal/llm/providerconfig"
	"github.com/mochow13/keen-code/internal/tools"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/respjson"
	"github.com/openai/openai-go/v3/shared"
)

type fakeChatStream struct {
	chunks []openai.ChatCompletionChunk
	idx    int
	err    error
}

func (s *fakeChatStream) Next() bool {
	if s.idx >= len(s.chunks) {
		return false
	}
	s.idx++
	return true
}

func (s *fakeChatStream) Current() openai.ChatCompletionChunk {
	if s.idx == 0 || s.idx > len(s.chunks) {
		return openai.ChatCompletionChunk{}
	}
	return s.chunks[s.idx-1]
}

func (s *fakeChatStream) Err() error {
	return s.err
}

func (s *fakeChatStream) Close() error { return nil }

type successToolOAI struct{}

func (t *successToolOAI) Name() string {
	return "read_file"
}

func (t *successToolOAI) Description() string {
	return "reads a file"
}

func (t *successToolOAI) InputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{"type": "string"},
		},
	}
}

func (t *successToolOAI) Execute(ctx context.Context, input any) (any, error) {
	return map[string]any{"content": "module github.com/user/keen-code"}, nil
}

func makeToolCallChunk() openai.ChatCompletionChunk {
	chunk := openai.ChatCompletionChunk{
		Choices: []openai.ChatCompletionChunkChoice{
			{
				Index: 0,
				Delta: openai.ChatCompletionChunkChoiceDelta{
					Role: "assistant",
					ToolCalls: []openai.ChatCompletionChunkChoiceDeltaToolCall{
						{
							Index: 0,
							ID:    "call_1",
							Type:  "function",
							Function: openai.ChatCompletionChunkChoiceDeltaToolCallFunction{
								Name:      "read_file",
								Arguments: `{"path":"go.mod"}`,
							},
						},
					},
				},
				FinishReason: "tool_calls",
			},
		},
	}
	chunk.Choices[0].Delta.JSON.ExtraFields = map[string]respjson.Field{
		"reasoning_content": respjson.NewField(`"reasoning-step"`),
	}
	return chunk
}

func makeToolCallChunkWithReasoningField() openai.ChatCompletionChunk {
	chunk := makeToolCallChunkWithoutReasoning()
	chunk.Choices[0].Delta.JSON.ExtraFields = map[string]respjson.Field{
		"reasoning": respjson.NewField(`"kimi-reasoning"`),
	}
	return chunk
}

func makeToolCallChunkWithoutReasoning() openai.ChatCompletionChunk {
	return openai.ChatCompletionChunk{
		Choices: []openai.ChatCompletionChunkChoice{
			{
				Index: 0,
				Delta: openai.ChatCompletionChunkChoiceDelta{
					Role: "assistant",
					ToolCalls: []openai.ChatCompletionChunkChoiceDeltaToolCall{
						{
							Index: 0,
							ID:    "call_1",
							Type:  "function",
							Function: openai.ChatCompletionChunkChoiceDeltaToolCallFunction{
								Name:      "read_file",
								Arguments: `{"path":"go.mod"}`,
							},
						},
					},
				},
				FinishReason: "tool_calls",
			},
		},
	}
}

func makeContentChunk(content string) openai.ChatCompletionChunk {
	return openai.ChatCompletionChunk{
		Choices: []openai.ChatCompletionChunkChoice{
			{
				Index: 0,
				Delta: openai.ChatCompletionChunkChoiceDelta{
					Role:    "assistant",
					Content: content,
				},
				FinishReason: "stop",
			},
		},
	}
}

func TestNewOpenAICompatibleClient_DeepSeek(t *testing.T) {
	client, err := NewOpenAICompatibleClient(&providerconfig.ClientConfig{
		Provider: providerconfig.Provider(config.ProviderDeepSeek),
		APIKey:   "test-key",
		Model:    "deepseek-chat",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if client == nil {
		t.Fatal("expected client")
	}
	if client.model != "deepseek-chat" {
		t.Fatalf("expected model deepseek-chat, got %s", client.model)
	}
}

func TestNewOpenAICompatibleClient_OpenAIProviderRejected(t *testing.T) {
	client, err := NewOpenAICompatibleClient(&providerconfig.ClientConfig{
		Provider: providerconfig.Provider(config.ProviderOpenAI),
		APIKey:   "test-key",
		Model:    "gpt-4.1-mini",
	})
	if err == nil {
		t.Fatalf("expected error, got client: %+v", client)
	}
}

func TestOpenAICompatibleClient_StreamChat_CustomHeaders(t *testing.T) {
	var gotHeaders http.Header

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeaders = r.Header
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer server.Close()

	client := &OpenAICompatibleClient{
		provider: providerconfig.Provider(config.ProviderDeepSeek),
		model:    "deepseek-v4-pro",
		client:   openai.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test-key")),
		headers:  map[string]string{"x-custom-header": "custom-value"},
	}
	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		return &sdkChatStream{stream: client.client.Chat.Completions.NewStreaming(ctx, params, opts...)}
	}

	eventCh, err := client.StreamChat(context.Background(), []core.Message{{Role: core.RoleUser, Content: "hi"}}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for range eventCh {
	}

	if gotHeaders.Get("x-custom-header") != "custom-value" {
		t.Fatalf("expected x-custom-header %q, got %q", "custom-value", gotHeaders.Get("x-custom-header"))
	}
}

func TestOpenAICompatibleClient_StreamChat_OpenCodeGoSessionHeader(t *testing.T) {
	const sessionID = "f71b869f-bfbb-46ad-a7b4-99a94261f9e9"
	const expectedSessionHeader = "f71b869fbfbb46ada7b499a94261f9e9"
	var gotSessionHeader string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSessionHeader = r.Header.Get("x-opencode-session")
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer server.Close()

	client := &OpenAICompatibleClient{
		provider: providerconfig.Provider(config.ProviderOpenCodeGo),
		model:    "glm-5.1",
		client:   openai.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test-key")),
	}
	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		return &sdkChatStream{stream: client.client.Chat.Completions.NewStreaming(ctx, params, opts...)}
	}

	eventCh, err := client.StreamChat(context.Background(), []core.Message{{Role: core.RoleUser, Content: "hi"}}, nil, core.StreamOptions{SessionID: sessionID})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for range eventCh {
	}

	if gotSessionHeader != expectedSessionHeader {
		t.Fatalf("expected x-opencode-session %q, got %q", expectedSessionHeader, gotSessionHeader)
	}
}

func TestOpenAICompatibleClient_StreamChat_InjectsReasoningContentAcrossToolTurns(t *testing.T) {
	testOpenAIReasoningToolLoop(t, config.ProviderDeepSeek, "deepseek-reasoner")
}

func TestOpenAICompatibleClient_NewModels_ReasoningToolLoop(t *testing.T) {
	for _, tt := range []struct{ provider, model string }{
		{config.ProviderDeepSeek, "deepseek-flash"},
		{config.ProviderZAI, "glm-5.3-flashx"},
	} {
		t.Run(tt.provider+"/"+tt.model, func(t *testing.T) {
			testOpenAIReasoningToolLoop(t, tt.provider, tt.model)
		})
	}
}

func testOpenAIReasoningToolLoop(t *testing.T, provider, model string) {
	t.Helper()
	client := &OpenAICompatibleClient{
		provider: providerconfig.Provider(provider),
		model:    model,
	}

	var requests []string
	callCount := 0
	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		body, err := json.Marshal(params)
		if err != nil {
			t.Fatalf("failed to marshal params: %v", err)
		}
		requests = append(requests, string(body))

		callCount++
		if callCount == 1 {
			return &fakeChatStream{
				chunks: []openai.ChatCompletionChunk{
					makeToolCallChunk(),
				},
			}
		}
		return &fakeChatStream{
			chunks: []openai.ChatCompletionChunk{
				makeContentChunk("done"),
			},
		}
	}

	registry := tools.NewRegistry()
	if err := registry.Register(&successToolOAI{}); err != nil {
		t.Fatalf("register tool: %v", err)
	}

	eventCh, err := client.StreamChat(context.Background(), []core.Message{
		{Role: core.RoleUser, Content: "read go.mod"},
	}, registry)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var hasDone bool
	var toolStartCount int
	var toolEndCount int
	var streamed strings.Builder
	var reasoning strings.Builder
	for ev := range eventCh {
		switch ev.Type {
		case core.StreamEventTypeDone:
			hasDone = true
		case core.StreamEventTypeChunk:
			streamed.WriteString(ev.Content)
		case core.StreamEventTypeReasoningChunk:
			reasoning.WriteString(ev.Content)
		case core.StreamEventTypeToolStart:
			toolStartCount++
		case core.StreamEventTypeToolEnd:
			toolEndCount++
		case core.StreamEventTypeError:
			t.Fatalf("unexpected stream error: %v", ev.Error)
		}
	}

	if !hasDone {
		t.Fatal("expected done event")
	}
	if toolStartCount != 1 || toolEndCount != 1 {
		t.Fatalf("expected 1 tool start/end, got start=%d end=%d", toolStartCount, toolEndCount)
	}
	if len(requests) != 2 {
		t.Fatalf("expected two requests, got %d", len(requests))
	}
	if !strings.Contains(requests[1], `"reasoning_content":"reasoning-step"`) {
		t.Fatalf("expected reasoning_content in second request, got: %s", requests[1])
	}
	if reasoning.String() != "reasoning-step" {
		t.Fatalf("expected reasoning stream, got: %q", reasoning.String())
	}
	if streamed.String() != "done" {
		t.Fatalf("expected assistant-only chunk stream, got: %q", streamed.String())
	}
}

func TestOpenAICompatibleClient_StreamChat_CapturesReasoningFieldAcrossToolTurns(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider:       providerconfig.Provider(config.ProviderOpenCodeGo),
		model:          "kimi-k2.6",
		thinkingEffort: "enabled",
	}

	var requests []string
	callCount := 0
	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		body, err := json.Marshal(params)
		if err != nil {
			t.Fatalf("failed to marshal params: %v", err)
		}
		requests = append(requests, string(body))

		callCount++
		if callCount == 1 {
			return &fakeChatStream{
				chunks: []openai.ChatCompletionChunk{
					makeToolCallChunkWithReasoningField(),
				},
			}
		}
		return &fakeChatStream{
			chunks: []openai.ChatCompletionChunk{
				makeContentChunk("done"),
			},
		}
	}

	registry := tools.NewRegistry()
	if err := registry.Register(&successToolOAI{}); err != nil {
		t.Fatalf("register tool: %v", err)
	}

	eventCh, err := client.StreamChat(context.Background(), []core.Message{
		{Role: core.RoleUser, Content: "read go.mod"},
	}, registry)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var reasoning strings.Builder
	for ev := range eventCh {
		switch ev.Type {
		case core.StreamEventTypeReasoningChunk:
			reasoning.WriteString(ev.Content)
		case core.StreamEventTypeError:
			t.Fatalf("unexpected stream error: %v", ev.Error)
		}
	}

	if len(requests) != 2 {
		t.Fatalf("expected two requests, got %d", len(requests))
	}
	if !strings.Contains(requests[1], `"reasoning_content":"kimi-reasoning"`) {
		t.Fatalf("expected reasoning field serialized as reasoning_content in second request, got: %s", requests[1])
	}
	if reasoning.String() != "kimi-reasoning" {
		t.Fatalf("expected reasoning stream, got %q", reasoning.String())
	}
}

func TestNewOpenAICompatibleClient_ZAI(t *testing.T) {
	client, err := NewOpenAICompatibleClient(&providerconfig.ClientConfig{
		Provider: providerconfig.Provider(config.ProviderZAI),
		APIKey:   "test-key",
		Model:    "glm-4-plus",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if client == nil {
		t.Fatal("expected client")
	}
	if client.model != "glm-4-plus" {
		t.Fatalf("expected model glm-4-plus, got %s", client.model)
	}
}

func TestNewOpenAICompatibleClient_OpenCodeGo(t *testing.T) {
	client, err := NewOpenAICompatibleClient(&providerconfig.ClientConfig{
		Provider: providerconfig.Provider(config.ProviderOpenCodeGo),
		APIKey:   "test-key",
		Model:    "kimi-k2.6",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if client == nil {
		t.Fatal("expected client")
	}
	if client.provider != providerconfig.Provider(config.ProviderOpenCodeGo) {
		t.Fatalf("expected provider opencode-go, got %s", client.provider)
	}
	if client.model != "kimi-k2.6" {
		t.Fatalf("expected model kimi-k2.6, got %s", client.model)
	}
}

func TestOpenAICompatibleBaseURL_OpenCodeGo(t *testing.T) {
	baseURL, err := openAICompatibleBaseURL(providerconfig.Provider(config.ProviderOpenCodeGo))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	expected := openCodeGoBaseURL + "/v1/"
	if baseURL != expected {
		t.Fatalf("expected %q, got %q", expected, baseURL)
	}
}

func TestOpenAICompatibleBaseURL_YoloAuto(t *testing.T) {
	baseURL, err := openAICompatibleBaseURL(providerconfig.Provider(config.ProviderYoloAuto))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if baseURL != yoloAutoBaseURL {
		t.Fatalf("expected %q, got %q", yoloAutoBaseURL, baseURL)
	}
}

func TestOpenAICompatibleClient_StoresThinkingEffort(t *testing.T) {
	client, err := NewOpenAICompatibleClient(&providerconfig.ClientConfig{
		Provider:       providerconfig.Provider(config.ProviderDeepSeek),
		APIKey:         "test-key",
		Model:          "deepseek-v4-pro",
		ThinkingEffort: "high",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if client.thinkingEffort != "high" {
		t.Errorf("expected thinkingEffort 'high' stored, got %q", client.thinkingEffort)
	}
}

func TestOpenAICompatibleClient_DeepSeek_ThinkingEffort(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider:       providerconfig.Provider(config.ProviderDeepSeek),
		model:          "deepseek-v4-pro",
		thinkingEffort: "high",
	}

	var capturedParams openai.ChatCompletionNewParams
	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		capturedParams = params
		return &fakeChatStream{
			chunks: []openai.ChatCompletionChunk{makeContentChunk("hello")},
		}
	}

	eventCh, err := client.StreamChat(context.Background(), []core.Message{
		{Role: core.RoleUser, Content: "test"},
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for range eventCh {
	}

	if string(capturedParams.ReasoningEffort) != "high" {
		t.Fatalf("expected reasoning_effort 'high', got %q", capturedParams.ReasoningEffort)
	}
	extra := capturedParams.ExtraFields()
	if extra == nil {
		t.Fatal("expected extra fields with enabled thinking config")
	}
	thinking, ok := extra["thinking"]
	if !ok {
		t.Fatal("expected 'thinking' in extra fields")
	}
	thinkingMap, ok := thinking.(map[string]any)
	if !ok {
		t.Fatalf("expected thinking to be map[string]any, got %T", thinking)
	}
	if thinkingMap["type"] != "enabled" {
		t.Fatalf("expected thinking type 'enabled', got %v", thinkingMap["type"])
	}
}

func TestOpenAICompatibleClient_OpenAICompatibleProvider_IgnoresThinkingEffort(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider:       providerconfig.Provider(config.ProviderOpenAICompatible),
		model:          "custom-reasoning-model",
		thinkingEffort: "high",
	}

	var capturedParams openai.ChatCompletionNewParams
	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		capturedParams = params
		return &fakeChatStream{
			chunks: []openai.ChatCompletionChunk{makeContentChunk("hello")},
		}
	}

	eventCh, err := client.StreamChat(context.Background(), []core.Message{
		{Role: core.RoleUser, Content: "test"},
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for range eventCh {
	}

	if capturedParams.ReasoningEffort != "" {
		t.Fatalf("expected no reasoning_effort for openai-compatible, got %q", capturedParams.ReasoningEffort)
	}
	if extra := capturedParams.ExtraFields(); len(extra) != 0 {
		t.Fatalf("expected no extra thinking fields for openai-compatible, got %v", extra)
	}
}

func TestOpenAICompatibleClient_DeepSeek_ThinkingDisabled(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider:       providerconfig.Provider(config.ProviderDeepSeek),
		model:          "deepseek-v4-pro",
		thinkingEffort: "disabled",
	}

	var capturedParams openai.ChatCompletionNewParams
	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		capturedParams = params
		return &fakeChatStream{
			chunks: []openai.ChatCompletionChunk{makeContentChunk("hello")},
		}
	}

	eventCh, err := client.StreamChat(context.Background(), []core.Message{
		{Role: core.RoleUser, Content: "test"},
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for range eventCh {
	}

	if capturedParams.ReasoningEffort != "" {
		t.Fatalf("expected empty reasoning_effort when thinking is disabled, got %q", capturedParams.ReasoningEffort)
	}
	extra := capturedParams.ExtraFields()
	if extra == nil {
		t.Fatal("expected extra fields with disabled thinking config")
	}
	thinking, ok := extra["thinking"]
	if !ok {
		t.Fatal("expected 'thinking' in extra fields")
	}
	thinkingMap, ok := thinking.(map[string]any)
	if !ok {
		t.Fatalf("expected thinking to be map[string]any, got %T", thinking)
	}
	if thinkingMap["type"] != "disabled" {
		t.Fatalf("expected thinking type 'disabled', got %v", thinkingMap["type"])
	}
}

func TestOpenAICompatibleClient_ZAI_ThinkingEnabled(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider:       providerconfig.Provider(config.ProviderZAI),
		model:          "glm-5.1",
		thinkingEffort: "enabled",
	}

	var capturedParams openai.ChatCompletionNewParams
	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		capturedParams = params
		return &fakeChatStream{
			chunks: []openai.ChatCompletionChunk{makeContentChunk("hello")},
		}
	}

	eventCh, err := client.StreamChat(context.Background(), []core.Message{
		{Role: core.RoleUser, Content: "test"},
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for range eventCh {
	}

	extra := capturedParams.ExtraFields()
	if extra == nil {
		t.Fatal("expected extra fields with thinking config")
	}
	thinking, ok := extra["thinking"]
	if !ok {
		t.Fatal("expected 'thinking' in extra fields")
	}
	thinkingMap, ok := thinking.(map[string]any)
	if !ok {
		t.Fatalf("expected thinking to be map[string]any, got %T", thinking)
	}
	if thinkingMap["type"] != "enabled" {
		t.Fatalf("expected thinking type 'enabled', got %v", thinkingMap["type"])
	}
}

func TestOpenAICompatibleClient_ZAI_ThinkingDisabled(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider:       providerconfig.Provider(config.ProviderZAI),
		model:          "glm-5.1",
		thinkingEffort: "",
	}

	var capturedParams openai.ChatCompletionNewParams
	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		capturedParams = params
		return &fakeChatStream{
			chunks: []openai.ChatCompletionChunk{makeContentChunk("hello")},
		}
	}

	eventCh, err := client.StreamChat(context.Background(), []core.Message{
		{Role: core.RoleUser, Content: "test"},
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for range eventCh {
	}

	extra := capturedParams.ExtraFields()
	if extra != nil {
		if _, ok := extra["thinking"]; ok {
			t.Fatal("expected no thinking config when thinkingEffort is empty")
		}
	}
}

func TestOpenAICompatibleClient_OpenCodeGoDeepSeekThinkingEffort(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider:       providerconfig.Provider(config.ProviderOpenCodeGo),
		model:          "deepseek-v4-pro",
		thinkingEffort: "max",
	}

	params := client.buildChatParams(nil, nil)

	if string(params.ReasoningEffort) != "max" {
		t.Fatalf("expected reasoning_effort max, got %q", params.ReasoningEffort)
	}
	extra := params.ExtraFields()
	thinking, ok := extra["thinking"].(map[string]any)
	if !ok {
		t.Fatalf("expected thinking map, got %#v", extra["thinking"])
	}
	if thinking["type"] != "enabled" {
		t.Fatalf("expected thinking enabled, got %#v", thinking)
	}
}

func TestOpenAICompatibleClient_OpenCodeGoDeepSeekThinkingDisabled(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider:       providerconfig.Provider(config.ProviderOpenCodeGo),
		model:          "deepseek-v4-flash",
		thinkingEffort: "disabled",
	}

	params := client.buildChatParams(nil, nil)

	if params.ReasoningEffort != "" {
		t.Fatalf("expected empty reasoning_effort, got %q", params.ReasoningEffort)
	}
	extra := params.ExtraFields()
	thinking, ok := extra["thinking"].(map[string]any)
	if !ok {
		t.Fatalf("expected thinking map, got %#v", extra["thinking"])
	}
	if thinking["type"] != "disabled" {
		t.Fatalf("expected thinking disabled, got %#v", thinking)
	}
}

func TestOpenAICompatibleClient_OpenCodeGoGLMThinkingEnabled(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider:       providerconfig.Provider(config.ProviderOpenCodeGo),
		model:          "glm-5.1",
		thinkingEffort: "enabled",
	}

	params := client.buildChatParams(nil, nil)

	extra := params.ExtraFields()
	thinking, ok := extra["thinking"].(map[string]any)
	if !ok {
		t.Fatalf("expected thinking map, got %#v", extra["thinking"])
	}
	if thinking["type"] != "enabled" {
		t.Fatalf("expected thinking enabled, got %#v", thinking)
	}
}

func TestOpenAICompatibleClient_OpenCodeGoLongCatThinkingDisabled(t *testing.T) {
	params := (&OpenAICompatibleClient{
		provider:       providerconfig.Provider(config.ProviderOpenCodeGo),
		model:          "longcat-2.0",
		thinkingEffort: "disabled",
	}).buildChatParams(nil, nil)

	thinking, ok := params.ExtraFields()["thinking"].(map[string]any)
	if !ok {
		t.Fatalf("expected thinking map, got %#v", params.ExtraFields()["thinking"])
	}
	if thinking["type"] != "disabled" {
		t.Fatalf("expected thinking disabled, got %#v", thinking)
	}
}

func TestOpenAICompatibleClient_OpenCodeGoReasoningEffortModels(t *testing.T) {
	for _, model := range []string{"grok-4.5", "glm-5.2", "glm-5.3", "glm-5.3-flash", "glm-5.3-fast", "kimi-k3", "kimi-k3.1-pro", "kimi-k3.1-pro-fast", "kimi-k3.2-flash", "hy3", "hy4-preview", "subq-savant-1.4", "subq-savant-1.5"} {
		t.Run(model, func(t *testing.T) {
			params := (&OpenAICompatibleClient{
				provider:       providerconfig.Provider(config.ProviderOpenCodeGo),
				model:          model,
				thinkingEffort: "max",
			}).buildChatParams(nil, nil)

			if params.ReasoningEffort != shared.ReasoningEffort("max") {
				t.Fatalf("expected reasoning_effort max, got %q", params.ReasoningEffort)
			}
			if extra := params.ExtraFields(); extra != nil {
				t.Fatalf("expected no additional thinking fields, got %#v", extra)
			}
		})
	}
}

func TestOpenAICompatibleClient_MoonshotThinkingParameters(t *testing.T) {
	k3 := (&OpenAICompatibleClient{
		provider:       providerconfig.Provider(config.ProviderMoonshotAI),
		model:          "kimi-k3",
		thinkingEffort: "high",
	}).buildChatParams(nil, nil)
	if k3.ReasoningEffort != shared.ReasoningEffort("high") {
		t.Fatalf("expected Kimi K3 reasoning_effort high, got %q", k3.ReasoningEffort)
	}

	k26 := (&OpenAICompatibleClient{
		provider:       providerconfig.Provider(config.ProviderMoonshotAI),
		model:          "kimi-k2.6",
		thinkingEffort: "disabled",
	}).buildChatParams(nil, nil)
	thinking := k26.ExtraFields()["thinking"].(map[string]any)
	if thinking["type"] != "disabled" {
		t.Fatalf("expected Kimi K2.6 disabled thinking, got %#v", thinking)
	}
}

func TestOpenAICompatibleClient_MoonshotK32FlashAndK31ProReasoningEffort(t *testing.T) {
	for _, model := range []string{"kimi-k3.1-pro", "kimi-k3.2-flash"} {
		t.Run(model, func(t *testing.T) {
			params := (&OpenAICompatibleClient{
				provider:       providerconfig.Provider(config.ProviderMoonshotAI),
				model:          model,
				thinkingEffort: "high",
			}).buildChatParams(nil, nil)
			if params.ReasoningEffort != shared.ReasoningEffort("high") {
				t.Fatalf("expected %s reasoning_effort high, got %q", model, params.ReasoningEffort)
			}
			if extra := params.ExtraFields(); extra != nil {
				t.Fatalf("expected no additional thinking fields, got %#v", extra)
			}
		})
	}
}

func TestOpenAICompatibleClient_ZAIGLM52AndGLM53ThinkingParameters(t *testing.T) {
	for _, model := range []string{"glm-5.2", "glm-5.3", "glm-5.3-flashx"} {
		t.Run(model, func(t *testing.T) {
			params := (&OpenAICompatibleClient{
				provider:       providerconfig.Provider(config.ProviderZAI),
				model:          model,
				thinkingEffort: "max",
			}).buildChatParams(nil, nil)
			thinking := params.ExtraFields()["thinking"].(map[string]any)
			if thinking["type"] != "enabled" || params.ReasoningEffort != shared.ReasoningEffort("max") {
				t.Fatalf("unexpected %s thinking params: thinking=%#v effort=%q", model, thinking, params.ReasoningEffort)
			}
		})
	}
}

func TestOpenAICompatibleClient_OpenCodeGoKimiThinkingDisabled(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider:       providerconfig.Provider(config.ProviderOpenCodeGo),
		model:          "kimi-k2.6",
		thinkingEffort: "disabled",
	}

	params := client.buildChatParams(nil, nil)

	extra := params.ExtraFields()
	thinking, ok := extra["thinking"].(map[string]any)
	if !ok {
		t.Fatalf("expected thinking map, got %#v", extra["thinking"])
	}
	if thinking["type"] != "disabled" {
		t.Fatalf("expected thinking disabled, got %#v", thinking)
	}
}

func TestOpenAICompatibleClient_OpenCodeGoMiMoOmitsThinkingConfig(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider:       providerconfig.Provider(config.ProviderOpenCodeGo),
		model:          "mimo-v2-pro",
		thinkingEffort: "enabled",
	}

	params := client.buildChatParams(nil, nil)

	if extra := params.ExtraFields(); extra != nil {
		t.Fatalf("expected no thinking extra fields for MiMo, got %#v", extra)
	}
}

func TestToOpenAIMessages_RendersTurnMemoryForAssistant(t *testing.T) {
	messages := toOpenAIMessages([]core.Message{
		{
			Role:    core.RoleAssistant,
			Content: "done",
			TurnMemory: &core.TurnMemory{
				ToolActivity: []core.HistoricalToolActivity{{Tool: "read_file", Input: map[string]any{"path": "a.go"}, Status: "success"}},
			},
		},
	}, "")

	body, err := json.Marshal(messages)
	if err != nil {
		t.Fatalf("marshal messages: %v", err)
	}
	if !strings.Contains(string(body), `\"path\":\"a.go\"`) || strings.Contains(string(body), "Tool memory:") {
		t.Fatalf("expected input in OpenAI tool call, got %s", string(body))
	}
}

func TestToOpenAIMessagesRetainsAskUserInputAndOutput(t *testing.T) {
	messages := toOpenAIMessages([]core.Message{{
		Role: core.RoleAssistant,
		TurnMemory: &core.TurnMemory{ToolActivity: []core.HistoricalToolActivity{{
			Tool:           "ask_user",
			Input:          map[string]any{"questions": []any{map[string]any{"question": "Database?", "options": []any{"PostgreSQL", "SQLite"}}}},
			Status:         "success",
			RetainedOutput: map[string]any{"answers": []string{"PostgreSQL"}, "cancelled": false},
		}}},
	}}, "")

	body, err := json.Marshal(messages)
	if err != nil {
		t.Fatalf("marshal messages: %v", err)
	}
	encoded := string(body)
	for _, want := range []string{"ask_user", "Database?", "PostgreSQL", "cancelled"} {
		if !strings.Contains(encoded, want) {
			t.Fatalf("expected %q in OpenAI history, got %s", want, encoded)
		}
	}
	if strings.Contains(encoded, `\"tool\":\"ask_user\"`) {
		t.Fatalf("ask_user result leaked an internal marker: %s", encoded)
	}
}

func TestFunctionToolCalls(t *testing.T) {
	toolCalls := []openai.ChatCompletionMessageToolCallUnion{
		{
			ID:   "call_1",
			Type: "function",
			Function: openai.ChatCompletionMessageFunctionToolCallFunction{
				Name:      "read_file",
				Arguments: `{"path":"go.mod"}`,
			},
		},
		{
			ID:   "call_2",
			Type: "function",
		},
		{
			ID:   "call_3",
			Type: "custom",
		},
		{
			ID: "call_4",
			Function: openai.ChatCompletionMessageFunctionToolCallFunction{
				Name:      "grep",
				Arguments: `{"pattern":"test"}`,
			},
		},
	}

	got := functionToolCalls(toolCalls)
	if len(got) != 2 {
		t.Fatalf("expected two named function calls, got %#v", got)
	}
	if got[0].ID != "call_1" || got[0].Function.Name != "read_file" {
		t.Fatalf("unexpected first function call: %#v", got[0])
	}
	if got[1].ID != "call_4" || got[1].Function.Name != "grep" {
		t.Fatalf("unexpected second function call: %#v", got[1])
	}
}

func TestOpenAICompatibleClient_buildAssistantMessage_AttachesReasoningWithoutToolCalls(t *testing.T) {
	client := &OpenAICompatibleClient{}

	msg := openai.ChatCompletionMessage{
		Role:    "assistant",
		Content: "answer",
	}

	assistant := client.buildAssistantMessage(msg, "reasoning-step", nil)
	extra := assistant.ExtraFields()
	if extra == nil {
		t.Fatal("expected extra fields to be set")
	}
	v, ok := extra["reasoning_content"]
	if !ok {
		t.Fatalf("expected reasoning_content in extra fields, got: %#v", extra)
	}
	if got, _ := v.(string); got != "reasoning-step" {
		t.Fatalf("expected reasoning_content=reasoning-step, got %#v", v)
	}
}

func TestOpenAICompatibleClient_StreamChat_RetriesOnRetryableError(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider:   providerconfig.Provider(config.ProviderDeepSeek),
		model:      "deepseek-chat",
		maxRetries: 3,
	}

	callCount := 0
	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		callCount++
		if callCount <= 2 {
			return &fakeChatStream{err: fmt.Errorf("connection reset")}
		}
		return &fakeChatStream{
			chunks: []openai.ChatCompletionChunk{makeContentChunk("recovered")},
		}
	}

	eventCh, err := client.StreamChat(context.Background(), []core.Message{
		{Role: core.RoleUser, Content: "test"},
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var retryEvents []core.StreamEvent
	var streamed strings.Builder
	var hasDone bool
	for ev := range eventCh {
		switch ev.Type {
		case core.StreamEventTypeRetry:
			retryEvents = append(retryEvents, ev)
		case core.StreamEventTypeChunk:
			streamed.WriteString(ev.Content)
		case core.StreamEventTypeDone:
			hasDone = true
		case core.StreamEventTypeError:
			t.Fatalf("unexpected error event: %v", ev.Error)
		}
	}

	if !hasDone {
		t.Fatal("expected done event")
	}
	if callCount != 3 {
		t.Fatalf("expected 3 calls (2 retries + 1 success), got %d", callCount)
	}
	if len(retryEvents) != 2 {
		t.Fatalf("expected 2 retry events, got %d", len(retryEvents))
	}
	if retryEvents[0].Attempt != 1 || retryEvents[1].Attempt != 2 {
		t.Fatalf("expected retry attempts 1,2; got %d,%d", retryEvents[0].Attempt, retryEvents[1].Attempt)
	}
	if streamed.String() != "recovered" {
		t.Fatalf("expected 'recovered', got %q", streamed.String())
	}
}

func TestOpenAICompatibleClient_StreamChat_NoRetryOnNonRetryableError(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider: providerconfig.Provider(config.ProviderDeepSeek),
		model:    "deepseek-chat",
	}

	callCount := 0
	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		callCount++
		return &fakeChatStream{err: &openai.Error{StatusCode: 401}}
	}

	eventCh, err := client.StreamChat(context.Background(), []core.Message{
		{Role: core.RoleUser, Content: "test"},
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var hasError bool
	var retryCount int
	for ev := range eventCh {
		switch ev.Type {
		case core.StreamEventTypeRetry:
			retryCount++
		case core.StreamEventTypeError:
			hasError = true
		}
	}

	if !hasError {
		t.Fatal("expected error event")
	}
	if callCount != 1 {
		t.Fatalf("expected 1 call (no retry), got %d", callCount)
	}
	if retryCount != 0 {
		t.Fatalf("expected 0 retry events, got %d", retryCount)
	}
}

func TestOpenAICompatibleClient_PendingState_ErrorMidLoop(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider:   providerconfig.Provider(config.ProviderDeepSeek),
		model:      "deepseek-chat",
		maxRetries: 1,
	}

	callCount := 0
	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		callCount++
		if callCount == 1 {
			return &fakeChatStream{chunks: []openai.ChatCompletionChunk{makeToolCallChunk()}}
		}
		return &fakeChatStream{err: &openai.Error{StatusCode: 500}}
	}

	registry := tools.NewRegistry()
	if err := registry.Register(&successToolOAI{}); err != nil {
		t.Fatalf("register tool: %v", err)
	}

	eventCh, err := client.StreamChat(context.Background(), []core.Message{
		{Role: core.RoleUser, Content: "read go.mod"},
	}, registry)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var hasIncomplete bool
	var incompleteErr error
	for ev := range eventCh {
		if ev.Type == core.StreamEventTypeIncomplete {
			hasIncomplete = true
			incompleteErr = ev.Error
		}
		if ev.Type == core.StreamEventTypeError {
			t.Fatalf("expected incomplete, got error: %v", ev.Error)
		}
	}

	if !hasIncomplete {
		t.Fatal("expected incomplete event")
	}
	if incompleteErr == nil {
		t.Fatal("expected error on incomplete event")
	}
	if len(client.pendingState) == 0 {
		t.Fatal("expected pending state to be saved")
	}
}

func TestOpenAICompatibleClient_PendingState_InjectedOnNextCall(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider:   providerconfig.Provider(config.ProviderDeepSeek),
		model:      "deepseek-chat",
		maxRetries: 1,
	}

	callCount := 0
	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		callCount++
		if callCount == 1 {
			return &fakeChatStream{chunks: []openai.ChatCompletionChunk{makeToolCallChunk()}}
		}
		if callCount == 2 {
			return &fakeChatStream{err: &openai.Error{StatusCode: 500}}
		}
		return &fakeChatStream{chunks: []openai.ChatCompletionChunk{makeContentChunk("recovered")}}
	}

	registry := tools.NewRegistry()
	if err := registry.Register(&successToolOAI{}); err != nil {
		t.Fatalf("register tool: %v", err)
	}

	// First call: tool call succeeds, then API error on second iteration
	eventCh, err := client.StreamChat(context.Background(), []core.Message{
		{Role: core.RoleUser, Content: "read go.mod"},
	}, registry)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for range eventCh {
	}

	if len(client.pendingState) == 0 {
		t.Fatal("expected pending state after failed turn")
	}
	savedLen := len(client.pendingState)

	// Second call: pending state should be injected, model recovers
	var capturedParams openai.ChatCompletionNewParams
	origStreamImpl := client.streamImpl
	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		capturedParams = params
		return origStreamImpl(ctx, params, opts...)
	}

	eventCh, err = client.StreamChat(context.Background(), []core.Message{
		{Role: core.RoleUser, Content: "read go.mod"},
		{Role: core.RoleUser, Content: "continue"},
	}, registry)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var hasDone bool
	var streamed strings.Builder
	for ev := range eventCh {
		switch ev.Type {
		case core.StreamEventTypeDone:
			hasDone = true
		case core.StreamEventTypeChunk:
			streamed.WriteString(ev.Content)
		case core.StreamEventTypeError:
			t.Fatalf("unexpected error: %v", ev.Error)
		}
	}

	if !hasDone {
		t.Fatal("expected done event on recovery")
	}
	if streamed.String() != "recovered" {
		t.Fatalf("expected 'recovered', got %q", streamed.String())
	}
	if len(client.pendingState) != 0 {
		t.Fatal("expected pending state to be cleared after injection")
	}
	// The injected messages should include the original user message + pending state + "continue"
	// Original: [user:"read go.mod"] + pending (assistant+tool = savedLen) + [user:"continue"]
	expectedMsgCount := 1 + savedLen + 1
	if len(capturedParams.Messages) != expectedMsgCount {
		t.Fatalf("expected %d messages after injection, got %d", expectedMsgCount, len(capturedParams.Messages))
	}
}

func TestOpenAICompatibleClient_PendingState_PreservedWhenRecoveryFailsBeforeProgress(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider:   providerconfig.Provider(config.ProviderDeepSeek),
		model:      "deepseek-chat",
		maxRetries: 1,
		pendingState: []openai.ChatCompletionMessageParamUnion{
			openai.ToolMessage("old result 1", "call_old_1"),
			openai.ToolMessage("old result 2", "call_old_2"),
		},
	}

	wantPending, err := json.Marshal(client.pendingState)
	if err != nil {
		t.Fatalf("marshal pending state: %v", err)
	}

	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		return &fakeChatStream{err: &openai.Error{StatusCode: 500}}
	}

	eventCh, err := client.StreamChat(context.Background(), []core.Message{
		{Role: core.RoleUser, Content: "read go.mod"},
		{Role: core.RoleUser, Content: "continue"},
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var hasIncomplete bool
	for ev := range eventCh {
		switch ev.Type {
		case core.StreamEventTypeIncomplete:
			hasIncomplete = true
		case core.StreamEventTypeError:
			t.Fatalf("expected incomplete, got error: %v", ev.Error)
		}
	}

	if !hasIncomplete {
		t.Fatal("expected incomplete event")
	}

	gotPending, err := json.Marshal(client.pendingState)
	if err != nil {
		t.Fatalf("marshal saved pending state: %v", err)
	}
	if string(gotPending) != string(wantPending) {
		t.Fatalf("expected pending state to be preserved\nwant: %s\n got: %s", wantPending, gotPending)
	}
}

func TestOpenAICompatibleClient_PendingState_NoAccumulation_EmitsError(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider: providerconfig.Provider(config.ProviderDeepSeek),
		model:    "deepseek-chat",
	}

	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		return &fakeChatStream{err: &openai.Error{StatusCode: 401}}
	}

	eventCh, err := client.StreamChat(context.Background(), []core.Message{
		{Role: core.RoleUser, Content: "test"},
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var hasError bool
	for ev := range eventCh {
		if ev.Type == core.StreamEventTypeError {
			hasError = true
		}
		if ev.Type == core.StreamEventTypeIncomplete {
			t.Fatal("expected error, not incomplete")
		}
	}

	if !hasError {
		t.Fatal("expected error event")
	}
	if len(client.pendingState) != 0 {
		t.Fatal("expected no pending state when nothing accumulated")
	}
}

func TestOpenAICompatibleClient_PendingState_EmptyResponseMidLoop(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider:   providerconfig.Provider(config.ProviderDeepSeek),
		model:      "deepseek-chat",
		maxRetries: 1,
	}

	callCount := 0
	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		callCount++
		if callCount == 1 {
			return &fakeChatStream{chunks: []openai.ChatCompletionChunk{makeToolCallChunk()}}
		}
		return &fakeChatStream{chunks: nil}
	}

	registry := tools.NewRegistry()
	if err := registry.Register(&successToolOAI{}); err != nil {
		t.Fatalf("register tool: %v", err)
	}

	eventCh, err := client.StreamChat(context.Background(), []core.Message{
		{Role: core.RoleUser, Content: "read go.mod"},
	}, registry)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var hasIncomplete bool
	for ev := range eventCh {
		if ev.Type == core.StreamEventTypeIncomplete {
			hasIncomplete = true
		}
	}

	if !hasIncomplete {
		t.Fatal("expected incomplete event for empty response mid-loop")
	}
	if len(client.pendingState) == 0 {
		t.Fatal("expected pending state to be saved")
	}
}

func TestOpenAICompatibleClient_PendingState_ClearedOnSuccess(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider: providerconfig.Provider(config.ProviderDeepSeek),
		model:    "deepseek-chat",
		pendingState: []openai.ChatCompletionMessageParamUnion{
			openai.ToolMessage("old result", "call_old"),
		},
	}

	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		return &fakeChatStream{chunks: []openai.ChatCompletionChunk{makeContentChunk("hello")}}
	}

	eventCh, err := client.StreamChat(context.Background(), []core.Message{
		{Role: core.RoleUser, Content: "original"},
		{Role: core.RoleUser, Content: "continue"},
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var hasDone bool
	for ev := range eventCh {
		if ev.Type == core.StreamEventTypeDone {
			hasDone = true
		}
	}

	if !hasDone {
		t.Fatal("expected done event")
	}
	if len(client.pendingState) != 0 {
		t.Fatal("expected pending state to be cleared after successful completion")
	}
}

func TestOpenAICompatibleClient_DisableToolCallsRejectsToolUse(t *testing.T) {
	callCount := 0
	var seenParams []openai.ChatCompletionNewParams

	client := &OpenAICompatibleClient{
		provider: providerconfig.Provider(config.ProviderDeepSeek),
		model:    "deepseek-v4-pro",
	}
	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		callCount++
		seenParams = append(seenParams, params)
		if callCount == 1 {
			return &fakeChatStream{chunks: []openai.ChatCompletionChunk{makeToolCallChunk()}}
		}
		return &fakeChatStream{chunks: []openai.ChatCompletionChunk{makeContentChunk("summary from history")}}
	}

	registry := tools.NewRegistry()
	if err := registry.Register(&successToolOAI{}); err != nil {
		t.Fatalf("register tool: %v", err)
	}

	eventCh, err := client.StreamChat(context.Background(), []core.Message{{Role: core.RoleUser, Content: "summarize"}}, registry, core.StreamOptions{DisableToolCalls: true})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var toolEnds []core.ToolCall
	var text string
	for event := range eventCh {
		switch event.Type {
		case core.StreamEventTypeChunk:
			text += event.Content
		case core.StreamEventTypeToolEnd:
			toolEnds = append(toolEnds, *event.ToolCall)
		case core.StreamEventTypeError:
			t.Fatalf("unexpected error: %v", event.Error)
		}
	}

	if callCount != 2 {
		t.Fatalf("expected 2 stream calls, got %d", callCount)
	}
	if len(toolEnds) != 1 || toolEnds[0].Error != toolCallsDisabledMessage || toolEnds[0].Output != nil {
		t.Fatalf("expected a rejected tool end without output, got %#v", toolEnds)
	}
	if text != "summary from history" {
		t.Fatalf("expected summary after rejection, got %q", text)
	}
	body, err := json.Marshal(seenParams[1])
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	if !strings.Contains(string(body), toolCallsDisabledMessage) {
		t.Fatalf("expected rejection message in follow-up request, got %s", string(body))
	}
}

func TestOpenAICompatibleClient_ReportsCacheReadAndWriteTokens(t *testing.T) {
	client := &OpenAICompatibleClient{
		provider: providerconfig.Provider(config.ProviderDeepSeek),
		model:    "deepseek-chat",
	}
	client.streamImpl = func(ctx context.Context, params openai.ChatCompletionNewParams, opts ...option.RequestOption) chatStream {
		return &fakeChatStream{chunks: []openai.ChatCompletionChunk{
			makeContentChunk("done"),
			{
				Usage: openai.CompletionUsage{
					PromptTokens:     100,
					CompletionTokens: 10,
					TotalTokens:      110,
					PromptTokensDetails: openai.CompletionUsagePromptTokensDetails{
						CachedTokens:     20,
						CacheWriteTokens: 30,
					},
				},
			},
		}}
	}

	events, err := client.StreamChat(context.Background(), []core.Message{{Role: core.RoleUser, Content: "hello"}}, nil)
	if err != nil {
		t.Fatalf("StreamChat() failed: %v", err)
	}
	for event := range events {
		if event.Type != core.StreamEventTypeUsage {
			continue
		}
		if event.Usage.CacheReadTokens != 20 || event.Usage.CacheWriteTokens != 30 || event.Usage.CachedTokens != 50 {
			t.Fatalf("unexpected cache token usage: %+v", event.Usage)
		}
		return
	}
	t.Fatal("expected usage event")
}

func openAIHistoryFixture() []core.Message {
	return []core.Message{
		{Role: core.RoleSystem, Content: "agent prompt"},
		{Role: core.RoleUser, Content: "continue this task"},
		{Role: core.RoleAssistant, Content: "previous work", TurnMemory: &core.TurnMemory{
			ToolActivity: []core.HistoricalToolActivity{{
				Tool: "read_file", Status: "success", HasRawOutput: true,
				Input:          map[string]any{"path": "old.go", "options": []any{map[string]any{"nested": true}}},
				RawOutput:      map[string]any{"rows": []any{map[string]any{"text": "raw"}}},
				RetainedOutput: map[string]any{"summary": []any{"retained"}},
			}},
		}},
	}
}

func TestOpenAIStreamChatPreservesInputHistory(t *testing.T) {
	for _, mode := range []string{"disabled", "success", "failure", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			// Include an occupied slot beyond len to detect writes through shared spare capacity.
			backing := append(openAIHistoryFixture(), core.Message{Role: core.RoleUser, Content: "sentinel"})
			messages := backing[:len(backing)-1]
			before := core.CloneMessages(backing)
			client := &OpenAICompatibleClient{model: "test", contextWindowTokenCount: 1, maxRetries: 1}
			var requests []openai.ChatCompletionNewParams
			client.streamImpl = func(_ context.Context, params openai.ChatCompletionNewParams, _ ...option.RequestOption) chatStream {
				requests = append(requests, params)
				switch len(requests) {
				case 1:
					return &fakeChatStream{chunks: []openai.ChatCompletionChunk{makeToolCallChunkWithoutReasoning()}}
				case 2:
					switch mode {
					case "success":
						return &fakeChatStream{chunks: []openai.ChatCompletionChunk{makeContentChunk("compacted summary")}}
					case "failure":
						return &fakeChatStream{err: errors.New("compaction failed")}
					case "cancelled":
						return &fakeChatStream{err: context.Canceled}
					}
				}
				return &fakeChatStream{chunks: []openai.ChatCompletionChunk{makeContentChunk("done")}}
			}
			registry := tools.NewRegistry()
			registry.Register(&successToolOAI{})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			events, err := client.StreamChat(ctx, messages, registry, core.StreamOptions{DisableAutoCompaction: mode == "disabled"})
			if err != nil {
				t.Fatal(err)
			}
			var applied, failed, cancelled, done bool
			for event := range events {
				switch event.Type {
				case core.StreamEventTypeAutoCompactionApplied:
					applied = true
				case core.StreamEventTypeAutoCompactionFailed:
					failed = true
				case core.StreamEventTypeAutoCompactionCancelled:
					cancelled = true
				case core.StreamEventTypeDone:
					done = true
				case core.StreamEventTypeError, core.StreamEventTypeIncomplete:
					t.Errorf("unexpected terminal event: %+v", event)
				}
			}
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			if !done || applied != (mode == "success") || failed != (mode == "failure") || cancelled != (mode == "cancelled") {
				t.Fatalf("unexpected events: done=%v applied=%v failed=%v cancelled=%v", done, applied, failed, cancelled)
			}
			if !reflect.DeepEqual(backing, before) {
				t.Fatal("streaming mutated input history, nested tool memory, or spare capacity")
			}
			wantRequests := 3
			if mode == "disabled" {
				wantRequests = 2
			}
			if len(requests) != wantRequests {
				t.Fatalf("requests = %d, want %d", len(requests), wantRequests)
			}
			if mode != "disabled" {
				// The compaction request must contain both old and newly executed tool results.
				request := requests[1].Messages
				var results []string
				for _, message := range request {
					if message.OfTool != nil {
						results = append(results, message.OfTool.Content.OfString.Value)
					}
				}
				if len(results) != 2 || !strings.Contains(results[0], "retained") || !strings.Contains(results[1], "module github.com/user/keen-code") {
					t.Fatalf("compaction lost historical or current tool results: %v", results)
				}
			}
		})
	}
}

var openAIHistorySink []core.Message

func BenchmarkOpenAICompactionHistoryCopy(b *testing.B) {
	messages := make([]core.Message, 1000)
	for i := range messages {
		messages[i] = core.CloneMessage(openAIHistoryFixture()[2])
	}
	b.Run("deep", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			openAIHistorySink = core.CloneMessages(messages)
		}
	})
	b.Run("shallow", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			openAIHistorySink = slices.Clone(messages)
		}
	})
}

func TestLogOpenAIMessageOrder(t *testing.T) {
	previousLogger := slog.Default()
	defer slog.SetDefault(previousLogger)

	messages := []openai.ChatCompletionMessageParamUnion{openai.UserMessage("test prompt")}
	var logs bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo})))
	if allocs := testing.AllocsPerRun(100, func() { logOpenAIMessageOrder(messages) }); allocs != 0 {
		t.Fatalf("disabled debug logging allocated %v times, want zero", allocs)
	}
	if logs.Len() != 0 {
		t.Fatal("disabled debug logging emitted output")
	}

	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	logOpenAIMessageOrder(messages)
	if !strings.Contains(logs.String(), "OpenAI message order:") || !strings.Contains(logs.String(), "test prompt") {
		t.Fatalf("missing debug message dump: %s", logs.String())
	}
}

func TestOpenAICompatibleClient_MoonshotKimiK31ProReasoningEffort(t *testing.T) {
	params := (&OpenAICompatibleClient{
		provider:       providerconfig.Provider(config.ProviderMoonshotAI),
		model:          "kimi-k3.1-pro",
		thinkingEffort: "low",
	}).buildChatParams(nil, nil)
	if params.ReasoningEffort != shared.ReasoningEffort("low") {
		t.Fatalf("expected Kimi K3.1 Pro reasoning_effort low, got %q", params.ReasoningEffort)
	}
	if extra := params.ExtraFields(); extra != nil {
		t.Fatalf("expected no additional thinking fields, got %#v", extra)
	}
}
