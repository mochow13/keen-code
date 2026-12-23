package llm

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	anthropic "github.com/anthropics/anthropic-sdk-go"
	anthropicoption "github.com/anthropics/anthropic-sdk-go/option"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	brtypes "github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"
	"github.com/mochow13/keen-code/internal/auth"
	"github.com/mochow13/keen-code/internal/llm/core"
	"github.com/mochow13/keen-code/internal/tools"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/responses"
)

var steeringProviders = []string{"anthropic", "openai", "responses", "codex", "bedrock", "genkit"}

func steeringTestClient(t *testing.T, provider string, next func(any) (bool, string, error)) LLMClient {
	t.Helper()
	switch provider {
	case "anthropic":
		c := &AnthropicClient{model: "test", maxRetries: 1}
		c.streamImpl = func(_ context.Context, params anthropic.MessageNewParams, _ ...anthropicoption.RequestOption) anthropicStream {
			tool, text, err := next(params.Messages)
			events := []anthropic.MessageStreamEventUnion{makeTextDeltaEvent(0, text), makeContentBlockStopEvent(0)}
			if tool {
				events = []anthropic.MessageStreamEventUnion{makeToolUseStartEvent(0, "new_call", "success_tool"), makeInputJSONDeltaEvent(0, `{}`), makeContentBlockStopEvent(0)}
				events = append(events, makeToolUseStartEvent(1, "new_call_two", "success_tool"), makeInputJSONDeltaEvent(1, `{}`), makeContentBlockStopEvent(1))
			}
			return &mockAnthropicStream{events: events, err: err}
		}
		return c
	case "bedrock":
		c := &BedrockClient{model: "test", maxRetries: 1}
		c.streamImpl = func(_ context.Context, params *bedrockruntime.ConverseStreamInput) (bedrockStream, error) {
			tool, text, err := next(params.Messages)
			if err != nil {
				return nil, err
			}
			events := []brtypes.ConverseStreamOutput{makeBedrockTextDelta(0, text), makeBedrockContentBlockStop(0)}
			if tool {
				events = []brtypes.ConverseStreamOutput{makeBedrockToolUseStart(0, "new_call", "success_tool"), makeBedrockToolUseDelta(0, `{}`), makeBedrockContentBlockStop(0)}
				events = append(events, makeBedrockToolUseStart(1, "new_call_two", "success_tool"), makeBedrockToolUseDelta(1, `{}`), makeBedrockContentBlockStop(1))
			}
			return &mockBedrockStream{events: events}, nil
		}
		return c
	case "openai":
		c := &OpenAICompatibleClient{model: "test", maxRetries: 1}
		c.streamImpl = func(_ context.Context, params openai.ChatCompletionNewParams, _ ...option.RequestOption) chatStream {
			tool, text, err := next(params.Messages)
			var chunk openai.ChatCompletionChunk
			raw := `{"choices":[{"index":0,"delta":{"role":"assistant","content":` + mustMarshalJSON(text) + `},"finish_reason":"stop"}]}`
			if tool {
				raw = `{"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"new_call","type":"function","function":{"name":"success_tool","arguments":"{}"}},{"index":1,"id":"new_call_two","type":"function","function":{"name":"success_tool","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`
			}
			if e := json.Unmarshal([]byte(raw), &chunk); e != nil {
				t.Error(e)
			}
			return &fakeChatStream{chunks: []openai.ChatCompletionChunk{chunk}, err: err}
		}
		return c
	case "responses", "codex":
		stream := func(_ context.Context, params responses.ResponseNewParams, _ ...option.RequestOption) responseStream {
			tool, text, err := next(params.Input.OfInputItemList)
			if err != nil {
				return &fakeResponseStream{err: err}
			}
			output := `[{"type":"message","id":"msg","role":"assistant","status":"completed","content":[{"type":"output_text","text":` + mustMarshalJSON(text) + `,"annotations":[]}]}]`
			if tool {
				output = `[{"type":"function_call","id":"fc","call_id":"new_call","name":"success_tool","arguments":"{}","status":"completed"},{"type":"function_call","id":"fc_two","call_id":"new_call_two","name":"success_tool","arguments":"{}","status":"completed"}]`
			}
			return &fakeResponseStream{events: []responses.ResponseStreamEventUnion{mustResponseEvent(t, `{"type":"response.completed","sequence_number":1,"response":{"id":"resp","status":"completed","output":`+output+`}}`)}}
		}
		if provider == "responses" {
			return &OpenAIResponsesClient{model: "test", maxRetries: 1, responseStreamImpl: stream}
		}
		c := newTestCodexClient(t)
		c.maxRetries = 1
		c.responseStreamImpl = stream
		return c
	case "genkit":
		t.Setenv("GENKIT_ENV", "test")
		t.Setenv("GENKIT_REFLECTION_ENABLED", "false")
		t.Setenv("GENKIT_LOG_LEVEL", "")
		g := genkit.Init(t.Context(), genkit.WithPromptFS(fstest.MapFS{}), genkit.WithPromptDir("."))
		genkit.DefineModel(g, "test/steering", &ai.ModelOptions{Supports: &ai.ModelSupports{Multiturn: true, Tools: true, SystemRole: true}}, func(ctx context.Context, request *ai.ModelRequest, stream func(context.Context, *ai.ModelResponseChunk) error) (*ai.ModelResponse, error) {
			tool, text, err := next(request.Messages)
			if err != nil {
				return nil, err
			}
			parts := []*ai.Part{ai.NewTextPart(text)}
			if tool {
				parts = []*ai.Part{ai.NewToolRequestPart(&ai.ToolRequest{Name: "success_tool", Ref: "new_call", Input: map[string]any{}})}
				parts = append(parts, ai.NewToolRequestPart(&ai.ToolRequest{Name: "success_tool", Ref: "new_call_two", Input: map[string]any{}}))
			}
			if text != "" && stream != nil {
				if err := stream(ctx, &ai.ModelResponseChunk{Content: []*ai.Part{ai.NewTextPart(text)}}); err != nil {
					return nil, err
				}
			}
			return &ai.ModelResponse{FinishReason: ai.FinishReasonStop, Message: &ai.Message{Role: ai.RoleModel, Content: parts}}, nil
		})
		return &GenkitClient{g: g, model: "test/steering", maxRetries: 1, streamImpl: genkit.GenerateStream}
	}
	t.Fatalf("unknown provider %s", provider)
	return nil
}

func TestProvidersSteeringAfterFinalAnswer(t *testing.T) {
	for _, provider := range steeringProviders {
		t.Run(provider, func(t *testing.T) {
			steering := make(chan string, 1)
			calls := 0
			client := steeringTestClient(t, provider, func(request any) (bool, string, error) {
				calls++
				switch calls {
				case 1:
					steering <- "redirect-one"
					return false, "original-answer", nil
				case 2:
					if request != nil {
						encoded := mustMarshalJSON(request)
						a, b := strings.Index(encoded, "original-answer"), strings.Index(encoded, "redirect-one")
						if a < 0 || b <= a || strings.Count(encoded, "redirect-one") != 1 {
							t.Errorf("wrong continuation order: %s", encoded)
						}
					}
					steering <- "redirect-two"
					return false, "second-answer", nil
				case 3:
					if request != nil {
						encoded := mustMarshalJSON(request)
						if strings.Index(encoded, "redirect-two") <= strings.Index(encoded, "second-answer") {
							t.Errorf("second continuation order: %s", encoded)
						}
					}
					return false, "final-answer", nil
				default:
					t.Errorf("extra request %d", calls)
					return false, "", errors.New("extra request")
				}
			})
			events, err := client.StreamChat(context.Background(), []core.Message{{Role: core.RoleUser, Content: "task"}}, nil, core.StreamOptions{Steering: steering})
			if err != nil {
				t.Fatal(err)
			}
			sent := 0
			var text strings.Builder
			for event := range events {
				switch event.Type {
				case core.StreamEventTypeSteeringSent:
					sent++
					if event.Content == "" {
						t.Error("missing steering content")
					}
				case core.StreamEventTypeChunk:
					text.WriteString(event.Content)
				case core.StreamEventTypeError, core.StreamEventTypeIncomplete:
					t.Errorf("unexpected failure: %v", event.Error)
				}
			}
			if calls != 3 || sent != 2 || text.String() != "original-answersecond-answerfinal-answer" {
				t.Fatalf("calls=%d sent=%d text=%q", calls, sent, text.String())
			}
		})
	}
}

func TestProvidersSteeringAfterCompleteToolBatch(t *testing.T) {
	for _, provider := range steeringProviders {
		t.Run(provider, func(t *testing.T) {
			steering := make(chan string, 1)
			calls := 0
			registry := tools.NewRegistry()
			if err := registry.Register(&successTool{}); err != nil {
				t.Fatal(err)
			}
			client := steeringTestClient(t, provider, func(request any) (bool, string, error) {
				calls++
				if calls == 1 {
					return true, "", nil
				}
				if request != nil {
					encoded := mustMarshalJSON(request)
					resultCount := strings.Count(encoded, "processed: ")
					if provider == "bedrock" {
						resultCount = strings.Count(encoded, `"Status":"success"`)
					}
					if strings.Count(encoded, "steer-after-tools") != 1 || strings.LastIndex(encoded, "steer-after-tools") < strings.LastIndex(encoded, "new_call_two") || resultCount != 2 {
						t.Errorf("wrong tool/request order: %s", encoded)
					}
				}
				return false, "done", nil
			})
			events, _ := client.StreamChat(context.Background(), []core.Message{{Role: core.RoleUser, Content: "task"}}, registry, core.StreamOptions{Steering: steering})
			toolStarts, toolEnds, sent := 0, 0, 0
			for event := range events {
				switch event.Type {
				case core.StreamEventTypeToolStart:
					toolStarts++
					if toolStarts == 1 {
						steering <- "steer-after-tools"
					}
				case core.StreamEventTypeToolEnd:
					toolEnds++
					if event.ToolCall == nil || event.ToolCall.Error != "" || mustMarshalJSON(event.ToolCall.Output) != `{"result":"processed: "}` {
						t.Errorf("tool result changed: %#v", event.ToolCall)
					}
				case core.StreamEventTypeSteeringSent:
					sent++
					if toolEnds != 2 {
						t.Error("steering sent before tool result")
					}
				}
			}
			if calls != 2 || sent != 1 || toolEnds != 2 {
				t.Fatalf("calls=%d sent=%d ends=%d", calls, sent, toolEnds)
			}
		})
	}
}

func TestProvidersSteeringFailureAndOneShot(t *testing.T) {
	for _, provider := range steeringProviders {
		for _, mode := range []string{"failure", "one-shot"} {
			t.Run(provider+"/"+mode, func(t *testing.T) {
				steering := make(chan string, 1)
				calls := 0
				client := steeringTestClient(t, provider, func(any) (bool, string, error) {
					calls++
					steering <- "unsent"
					if mode == "failure" {
						return false, "", errors.New("transport failed")
					}
					return false, "done", nil
				})
				events, _ := client.StreamChat(context.Background(), []core.Message{{Role: core.RoleUser, Content: "task"}}, nil, core.StreamOptions{Steering: steering, OneShot: mode == "one-shot"})
				for event := range events {
					if event.Type == core.StreamEventTypeSteeringSent {
						t.Error("steering unexpectedly sent")
					}
				}
				if calls != 1 {
					t.Fatal("failure/auxiliary turn sent steering")
				}
				if pending := drainSteering(steering); pending != "unsent" {
					t.Fatalf("pending message lost: %q", pending)
				}
			})
		}
	}
}

func configureSteeringTestClient(client LLMClient, retries, contextWindow int) {
	switch c := client.(type) {
	case *AnthropicClient:
		c.maxRetries = retries
		c.contextWindowTokenCount = contextWindow
	case *OpenAICompatibleClient:
		c.maxRetries = retries
		c.contextWindowTokenCount = contextWindow
	case *OpenAIResponsesClient:
		c.maxRetries = retries
		c.contextWindowTokenCount = contextWindow
	case *OpenAICodexClient:
		c.maxRetries = retries
		c.contextWindowTokenCount = contextWindow
	case *BedrockClient:
		c.maxRetries = retries
		c.contextWindowTokenCount = contextWindow
	case *GenkitClient:
		c.maxRetries = retries
		c.contextWindowTokenCount = contextWindow
	}
}

func TestProvidersSteeringTransportRetryIsNotReinjected(t *testing.T) {
	for _, provider := range steeringProviders {
		t.Run(provider, func(t *testing.T) {
			steering := make(chan string, 1)
			calls := 0
			client := steeringTestClient(t, provider, func(request any) (bool, string, error) {
				calls++
				if calls == 1 {
					steering <- "redirect"
					return false, "original", nil
				}
				if strings.Count(mustMarshalJSON(request), "redirect") != 1 {
					t.Error("retry duplicated or omitted steering")
				}
				if calls == 2 {
					return false, "", errors.New("temporary transport failure")
				}
				return false, "done", nil
			})
			configureSteeringTestClient(client, 2, 0)
			events, _ := client.StreamChat(context.Background(), []core.Message{{Role: core.RoleUser, Content: "task"}}, nil, core.StreamOptions{Steering: steering})
			sent, retries := 0, 0
			for event := range events {
				if event.Type == core.StreamEventTypeSteeringSent {
					sent++
				}
				if event.Type == core.StreamEventTypeRetry {
					retries++
				}
			}
			if calls != 3 || sent != 1 || retries != 1 {
				t.Fatalf("calls=%d sent=%d retries=%d", calls, sent, retries)
			}
		})
	}
}

func TestProvidersSteeredFailureDoesNotSaveCheckpointedNativeHistory(t *testing.T) {
	for _, provider := range steeringProviders {
		t.Run(provider, func(t *testing.T) {
			steering := make(chan string, 1)
			calls := 0
			client := steeringTestClient(t, provider, func(any) (bool, string, error) {
				calls++
				switch calls {
				case 1:
					steering <- "redirect"
					return false, "original", nil
				case 2:
					return true, "", nil
				default:
					return false, "", errors.New("transport failed")
				}
			})
			registry := tools.NewRegistry()
			if err := registry.Register(&successTool{}); err != nil {
				t.Fatal(err)
			}
			events, _ := client.StreamChat(context.Background(), []core.Message{{Role: core.RoleUser, Content: "task"}}, registry, core.StreamOptions{Steering: steering})
			for range events {
			}
			pending := 0
			switch c := client.(type) {
			case *AnthropicClient:
				pending = len(c.pendingState)
			case *OpenAICompatibleClient:
				pending = len(c.pendingState)
			case *OpenAIResponsesClient:
				pending = len(c.pendingState)
			case *OpenAICodexClient:
				pending = len(c.pendingState)
			case *BedrockClient:
				pending = len(c.pendingState)
			case *GenkitClient:
				pending = len(c.pendingState)
			}
			if pending != 0 {
				t.Fatal("checkpointed native history would be injected again on resume")
			}
		})
	}
}

func TestProvidersSteeringAndAutomaticCompaction(t *testing.T) {
	for _, provider := range steeringProviders {
		t.Run(provider, func(t *testing.T) {
			steering := make(chan string, 1)
			calls := 0
			client := steeringTestClient(t, provider, func(request any) (bool, string, error) {
				calls++
				switch calls {
				case 1:
					steering <- "sent-before-compaction"
					return false, "original", nil
				case 2:
					return true, "", nil
				case 3:
					encoded := mustMarshalJSON(request)
					if !strings.Contains(encoded, "sent-before-compaction") || !strings.Contains(encoded, "success_tool") {
						t.Errorf("compaction lost sent history: %s", encoded)
					}
					steering <- "pending-during-compaction"
					return false, "compacted summary", nil
				default:
					encoded := mustMarshalJSON(request)
					if !strings.Contains(encoded, "compacted summary") || !strings.Contains(encoded, "pending-during-compaction") {
						t.Errorf("wrong post-compaction input: %s", encoded)
					}
					return false, "done", nil
				}
			})
			configureSteeringTestClient(client, 1, 1)
			registry := tools.NewRegistry()
			if err := registry.Register(&successTool{}); err != nil {
				t.Fatal(err)
			}
			events, _ := client.StreamChat(context.Background(), []core.Message{{Role: core.RoleUser, Content: "task"}}, registry, core.StreamOptions{Steering: steering})
			sent, compacted := 0, 0
			for event := range events {
				if event.Type == core.StreamEventTypeSteeringSent {
					sent++
				}
				if event.Type == core.StreamEventTypeAutoCompactionApplied {
					compacted++
				}
				if event.Type == core.StreamEventTypeError || event.Type == core.StreamEventTypeAutoCompactionFailed {
					t.Errorf("failure: %v", event.Error)
				}
			}
			if calls != 4 || sent != 2 || compacted != 1 {
				t.Fatalf("calls=%d sent=%d compactions=%d", calls, sent, compacted)
			}
		})
	}
}

func TestProvidersSteeringCancellationBeforeRequest(t *testing.T) {
	for _, provider := range steeringProviders {
		t.Run(provider, func(t *testing.T) {
			steering := make(chan string, 1)
			steering <- "unsent"
			calls := 0
			client := steeringTestClient(t, provider, func(any) (bool, string, error) { calls++; return false, "unexpected", nil })
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			events, _ := client.StreamChat(ctx, []core.Message{{Role: core.RoleUser, Content: "task"}}, nil, core.StreamOptions{Steering: steering})
			for range events {
			}
			if calls != 0 || drainSteering(steering) != "unsent" {
				t.Fatal("cancelled preparation sent or lost input")
			}
		})
	}
}

func TestSteeringAtToolTurnLimitRemainsPending(t *testing.T) {
	for _, finalAnswer := range []bool{false, true} {
		t.Run(map[bool]string{true: "final-answer", false: "tool-batch"}[finalAnswer], func(t *testing.T) {
			steering := make(chan string, 1)
			calls := 0
			client := steeringTestClient(t, "openai", func(any) (bool, string, error) {
				calls++
				if calls == maxToolTurns {
					steering <- "pending-at-limit"
					if finalAnswer {
						return false, "final answer", nil
					}
				}
				return true, "", nil
			})
			registry := tools.NewRegistry()
			if err := registry.Register(&successTool{}); err != nil {
				t.Fatal(err)
			}
			events, _ := client.StreamChat(context.Background(), []core.Message{{Role: core.RoleUser, Content: "task"}}, registry, core.StreamOptions{Steering: steering, DisableAutoCompaction: true})
			for event := range events {
				if event.Type == core.StreamEventTypeSteeringSent {
					t.Error("limit-exhausted request marked sent")
				}
			}
			if calls != maxToolTurns || drainSteering(steering) != "pending-at-limit" {
				t.Fatal("turn limit lost or delivered pending steering")
			}
			if strings.Contains(mustMarshalJSON(client.(*OpenAICompatibleClient).pendingState), "pending-at-limit") {
				t.Fatal("unsent steering was saved for native replay")
			}
		})
	}
}

func TestProvidersSteeringBeforeFirstRequest(t *testing.T) {
	for _, provider := range steeringProviders {
		t.Run(provider, func(t *testing.T) {
			steering := make(chan string, 1)
			steering <- "initial redirect"
			calls := 0
			client := steeringTestClient(t, provider, func(request any) (bool, string, error) {
				calls++
				if strings.Count(mustMarshalJSON(request), "initial redirect") != 1 {
					t.Error("request did not include steering exactly once")
				}
				return false, "answer", nil
			})
			events, _ := client.StreamChat(context.Background(), []core.Message{{Role: core.RoleUser, Content: "task"}}, nil, core.StreamOptions{Steering: steering})
			sent := 0
			for event := range events {
				if event.Type == core.StreamEventTypeSteeringSent {
					sent++
					if event.Content != "initial redirect" {
						t.Errorf("steering event content = %q", event.Content)
					}
				}
				if event.Type == core.StreamEventTypeChunk && sent != 1 {
					t.Error("assistant output preceded steering event")
				}
			}
			if calls != 1 || sent != 1 || len(steering) != 0 {
				t.Fatalf("calls=%d sent=%d pending=%d", calls, sent, len(steering))
			}
		})
	}
}

func TestCodexSteeringPreparationFailureRetainsAppliedEvent(t *testing.T) {
	steering := make(chan string, 1)
	steering <- "redirect"
	calls := 0
	client := steeringTestClient(t, "codex", func(any) (bool, string, error) { calls++; return false, "unexpected", nil }).(*OpenAICodexClient)
	client.authManager = auth.NewOAuthManager(auth.NewStoreAt(filepath.Join(t.TempDir(), "missing-auth.json")))
	events, _ := client.StreamChat(context.Background(), []core.Message{{Role: core.RoleUser, Content: "task"}}, nil, core.StreamOptions{Steering: steering})
	applied, failed := 0, 0
	for event := range events {
		if event.Type == core.StreamEventTypeSteeringSent {
			applied++
		}
		if event.Type == core.StreamEventTypeIncomplete || event.Type == core.StreamEventTypeError {
			failed++
		}
	}
	if calls != 0 || applied != 1 || failed != 1 || len(client.pendingState) != 0 {
		t.Fatalf("calls=%d applied=%d failed=%d pending=%d", calls, applied, failed, len(client.pendingState))
	}
}
