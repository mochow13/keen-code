package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"
	"github.com/firebase/genkit/go/plugins/googlegenai"
	"github.com/mochow13/keen-code/internal/config"
	"github.com/mochow13/keen-code/internal/llm/compaction"
	"github.com/mochow13/keen-code/internal/llm/core"
	"github.com/mochow13/keen-code/internal/llm/history"
	"github.com/mochow13/keen-code/internal/llm/providerconfig"
	"github.com/mochow13/keen-code/internal/llm/retry"
	"github.com/mochow13/keen-code/internal/tools"
	"google.golang.org/genai"
)

const maxToolTurns = 5000

type streamFunc func(ctx context.Context, g *genkit.Genkit, opts ...ai.GenerateOption) iter.Seq2[*ai.ModelStreamValue, error]

type GenkitClient struct {
	g                       *genkit.Genkit
	provider                providerconfig.Provider
	model                   string
	thinkingEffort          string
	maxRetries              int
	streamImpl              streamFunc
	pendingState            []*ai.Message
	contextWindowTokenCount int
	headers                 map[string]string
	baseURL                 string
}

func NewGenkitClient(cfg *providerconfig.ClientConfig) (*GenkitClient, error) {
	ctx := context.Background()

	var g *genkit.Genkit
	var modelName string

	switch cfg.Provider {
	case config.ProviderGoogleAI, config.ProviderOpenCodeGo:
		g = genkit.Init(ctx, genkit.WithPlugins(&googlegenai.GoogleAI{
			APIKey: cfg.APIKey,
		}))
		modelName = "googleai/" + cfg.Model
	default:
		return nil, fmt.Errorf("unsupported provider in config: %s. %s", cfg.Provider, config.ConfigFixHint)
	}

	if g == nil {
		return nil, fmt.Errorf("failed to initialize genkit")
	}

	return &GenkitClient{
		g:                       g,
		provider:                cfg.Provider,
		model:                   modelName,
		thinkingEffort:          cfg.ThinkingEffort,
		maxRetries:              retry.Count(cfg.MaxRetries),
		contextWindowTokenCount: cfg.ContextWindowTokens,
		streamImpl:              genkit.GenerateStream,
		headers:                 cfg.Headers,
		baseURL:                 cfg.BaseURL,
	}, nil
}

func toGenkitRole(role core.Role) ai.Role {
	switch role {
	case core.RoleUser:
		return ai.RoleUser
	case core.RoleAssistant:
		return ai.RoleModel
	case core.RoleSystem:
		return ai.RoleSystem
	default:
		return ai.Role(role)
	}
}

func toGenkitMessages(messages []core.Message, replaySource string) []*ai.Message {
	var aiMessages []*ai.Message
	for messageIndex, m := range messages {
		if m.Role != core.RoleAssistant {
			aiMessages = append(aiMessages, &ai.Message{
				Role:    toGenkitRole(m.Role),
				Content: []*ai.Part{ai.NewTextPart(history.FormatMessage(m))},
			})
			continue
		}

		for _, step := range history.MessageSteps(messageIndex, m, replaySource) {
			if step.Replay != nil {
				var message ai.Message
				if err := json.Unmarshal(step.Replay.Message, &message); err == nil {
					aiMessages = append(aiMessages, &message)
					responses := make([]*ai.Part, 0, len(step.Activities))
					for _, invocation := range step.Activities {
						responses = append(responses, ai.NewToolResponsePart(&ai.ToolResponse{
							Name:   invocation.Activity.Tool,
							Ref:    invocation.ID,
							Output: history.ReplayOutput(invocation.Activity),
						}))
					}
					aiMessages = append(aiMessages, &ai.Message{Role: ai.RoleTool, Content: responses})
					continue
				}
			}
			parts := make([]*ai.Part, 0, len(step.Activities)+1)
			if step.Text != "" {
				parts = append(parts, ai.NewTextPart(step.Text))
			}
			for _, invocation := range step.Activities {
				parts = append(parts, ai.NewToolRequestPart(&ai.ToolRequest{
					Name:  invocation.Activity.Tool,
					Ref:   invocation.ID,
					Input: history.ToolInput(invocation.Activity),
				}))
			}
			if len(parts) > 0 {
				aiMessages = append(aiMessages, &ai.Message{Role: ai.RoleModel, Content: parts})
			}
			if len(step.Activities) > 0 {
				responses := make([]*ai.Part, 0, len(step.Activities))
				for _, invocation := range step.Activities {
					responses = append(responses, ai.NewToolResponsePart(&ai.ToolResponse{
						Name:   invocation.Activity.Tool,
						Ref:    invocation.ID,
						Output: history.ToolResult(invocation.Activity),
					}))
				}
				aiMessages = append(aiMessages, &ai.Message{Role: ai.RoleTool, Content: responses})
			}
		}
	}
	return aiMessages
}

func thinkingLevelForEffort(effort string) genai.ThinkingLevel {
	switch effort {
	case "minimal":
		return genai.ThinkingLevelMinimal
	case "low":
		return genai.ThinkingLevelLow
	case "medium":
		return genai.ThinkingLevelMedium
	case "high":
		return genai.ThinkingLevelHigh
	default:
		return genai.ThinkingLevelUnspecified
	}
}

func genkitRequestHeaders(headers map[string]string, provider providerconfig.Provider, sessionID string) map[string]string {
	if provider != providerconfig.Provider(config.ProviderOpenCodeGo) || sessionID == "" {
		return headers
	}
	merged := make(map[string]string, len(headers)+1)
	maps.Copy(merged, headers)
	merged["x-opencode-session"] = opencodeSessionID(sessionID)
	return merged
}
func buildGenkitGenerateConfig(thinkingEffort string, provider providerconfig.Provider, baseURL string, headers map[string]string) *genai.GenerateContentConfig {
	var cfg *genai.GenerateContentConfig
	if thinkingEffort != "" && (provider == providerconfig.Provider(config.ProviderGoogleAI) || provider == providerconfig.Provider(config.ProviderOpenCodeGo)) {
		level := thinkingLevelForEffort(thinkingEffort)
		if level != genai.ThinkingLevelUnspecified {
			cfg = &genai.GenerateContentConfig{
				ThinkingConfig: &genai.ThinkingConfig{
					IncludeThoughts: true,
					ThinkingLevel:   level,
				},
			}
		}
	}
	if baseURL != "" || len(headers) > 0 {
		if cfg == nil {
			cfg = &genai.GenerateContentConfig{}
		}
		cfg.HTTPOptions = &genai.HTTPOptions{
			BaseURL: baseURL,
			Headers: make(http.Header, len(headers)),
		}
		for k, v := range headers {
			cfg.HTTPOptions.Headers.Set(k, v)
		}
	}
	return cfg
}

func (c *GenkitClient) collectTurnWithRetry(ctx context.Context, opts []ai.GenerateOption, eventCh chan<- core.StreamEvent) (*ai.ModelResponse, error) {
	var response *ai.ModelResponse
	err := retry.Run(ctx, c.maxRetries, func(attempt, maxRetries int, err error) {
		slog.Debug("LLM stream error, retrying", "attempt", attempt, "maxRetries", maxRetries, "backoff", time.Duration(attempt)*time.Second, "error", err)
		sendStreamEvent(ctx, eventCh, core.StreamEvent{Type: core.StreamEventTypeRetry, Error: err, Attempt: attempt})
	}, func() error { var err error; response, err = c.collectTurn(ctx, opts, eventCh); return err })
	if err != nil {
		return nil, err
	}
	return response, nil
}

func (c *GenkitClient) collectTurn(
	ctx context.Context,
	opts []ai.GenerateOption,
	eventCh chan<- core.StreamEvent,
) (*ai.ModelResponse, error) {
	stream := c.streamImpl(ctx, c.g, opts...)
	var modelResponse *ai.ModelResponse
	var streamedText strings.Builder

	for result, err := range stream {
		if err != nil {
			return nil, err
		}

		if result == nil {
			return nil, fmt.Errorf("model stream returned a nil event")
		}
		if result.Done {
			modelResponse = result.Response
			break
		}

		if result.Chunk != nil && len(result.Chunk.Content) > 0 {
			for _, part := range result.Chunk.Content {
				if part == nil {
					continue
				}
				if part.IsReasoning() && part.Text != "" {
					sendStreamEvent(ctx, eventCh, core.StreamEvent{
						Type:    core.StreamEventTypeReasoningChunk,
						Content: part.Text,
					})
				} else if part.IsText() && part.Text != "" {
					streamedText.WriteString(part.Text)
					sendStreamEvent(ctx, eventCh, core.StreamEvent{
						Type:    core.StreamEventTypeChunk,
						Content: part.Text,
					})
				}
			}
		}
	}

	if modelResponse == nil {
		return nil, fmt.Errorf("model stream ended without a final response")
	}
	if modelResponse.Message != nil {
		emitMissingFinalContent(ctx, eventCh, genkitAssistantText(modelResponse.Message), streamedText.String())
	}
	return modelResponse, nil
}

func (c *GenkitClient) StreamChat(
	ctx context.Context,
	messages []core.Message,
	toolRegistry *tools.Registry,
	opts ...core.StreamOptions,
) (<-chan core.StreamEvent, error) {
	eventCh := make(chan core.StreamEvent)

	go func() {
		defer close(eventCh)

		streamOpts := streamOptions(opts)
		oneShot := streamOpts.OneShot
		compactionHistory := slices.Clone(messages)
		aiMessages := toGenkitMessages(compactionHistory, c.replaySource())
		var injectedPending []*ai.Message
		if !oneShot {
			aiMessages, injectedPending = c.injectPendingState(aiMessages)
		}
		turnStartLen := len(aiMessages)
		steering := newSteeringState(streamOpts)
		autoCompactOff := false
		hasNewToolTurns := false

		var genkitTools []ai.ToolRef
		if toolRegistry != nil && toolRegistry.Count() > 0 {
			genkitTools = ToGenkitTools(toolRegistry)
		}

		for turn := range maxToolTurns {
			if err := c.proactivelyCompactHistory(
				ctx, &compactionHistory, &aiMessages, &injectedPending, &turnStartLen,
				streamOpts, toolRegistry, hasNewToolTurns, autoCompactOff, eventCh,
			); err != nil {
				autoCompactOff = true
			}

			if err := ctx.Err(); err != nil {
				c.exitIncomplete(ctx, eventCh, aiMessages, turnStartLen, injectedPending, err, oneShot || steering.applied)
				return
			}
			if message := steering.receive(); message != "" {
				aiMessages = append(aiMessages, toGenkitMessages([]core.Message{{Role: core.RoleUser, Content: message}}, "")...)
				if !steering.apply(ctx, eventCh, &compactionHistory) {
					return
				}
			}
			opts := []ai.GenerateOption{
				ai.WithModelName(c.model),
				ai.WithMessages(aiMessages...),
			}

			if genCfg := buildGenkitGenerateConfig(c.thinkingEffort, c.provider, c.baseURL, genkitRequestHeaders(c.headers, c.provider, streamOpts.SessionID)); genCfg != nil {
				opts = append(opts, ai.WithConfig(genCfg))
			}

			if len(genkitTools) > 0 {
				opts = append(opts, ai.WithTools(genkitTools...))
				opts = append(opts, ai.WithReturnToolRequests(true))
			}

			modelResponse, err := c.collectTurnWithRetry(ctx, opts, eventCh)
			if err != nil {
				c.exitIncomplete(ctx, eventCh, aiMessages, turnStartLen, injectedPending, err, oneShot || steering.applied)
				return
			}

			if modelResponse.FinishReason != "" && modelResponse.FinishReason != ai.FinishReasonStop {
				c.exitIncomplete(ctx, eventCh, aiMessages, turnStartLen, injectedPending, fmt.Errorf("model generation ended: %s %s", modelResponse.FinishReason, modelResponse.FinishMessage), oneShot || steering.applied)
				return
			}
			if modelResponse.FinishReason == "" {
				c.exitIncomplete(ctx, eventCh, aiMessages, turnStartLen, injectedPending, fmt.Errorf("model stream ended without a finish reason"), oneShot || steering.applied)
				return
			}
			if modelResponse.Message == nil {
				c.exitIncomplete(ctx, eventCh, aiMessages, turnStartLen, injectedPending, fmt.Errorf("model stream returned no message"), oneShot || steering.applied)
				return
			}

			if modelResponse.Usage != nil && (modelResponse.Usage.InputTokens > 0 || modelResponse.Usage.OutputTokens > 0 || modelResponse.Usage.ThoughtsTokens > 0) {
				sendStreamEvent(ctx, eventCh, core.StreamEvent{
					Type: core.StreamEventTypeUsage,
					Usage: &core.TokenUsage{
						InputTokens:      modelResponse.Usage.InputTokens,
						OutputTokens:     modelResponse.Usage.OutputTokens + modelResponse.Usage.ThoughtsTokens,
						TotalTokens:      modelResponse.Usage.TotalTokens,
						ReasoningTokens:  modelResponse.Usage.ThoughtsTokens,
						CachedTokens:     modelResponse.Usage.CachedContentTokens + modelResponse.Usage.CacheWriteTokens,
						CacheReadTokens:  modelResponse.Usage.CachedContentTokens,
						CacheWriteTokens: modelResponse.Usage.CacheWriteTokens,
					},
				})
			}

			toolRequests := modelResponse.ToolRequests()
			aiMessages = append(aiMessages, modelResponse.Message)
			if len(toolRequests) == 0 {
				if turn+1 < maxToolTurns && steering.receive() != "" {
					compactionHistory = append(compactionHistory, core.Message{Role: core.RoleAssistant, Content: genkitAssistantText(modelResponse.Message)})
					continue
				}
				sendStreamEvent(ctx, eventCh, core.StreamEvent{Type: core.StreamEventTypeDone})
				return
			}

			execRegistry := toolRegistry
			if streamOpts.DisableToolCalls {
				execRegistry = denyToolRegistry(toolRegistry)
			} else if streamOpts.DisableWriteToolCalls {
				execRegistry = denyWriteToolRegistry(toolRegistry)
			}
			callIDs := make([]string, len(toolRequests))
			for i, part := range toolRequests {
				callIDs[i] = part.ToolRequest.Ref
			}
			replay := toolStepReplay(c.replaySource(), callIDs, modelResponse.Message)
			toolResponseParts, activities := c.executeTools(ctx, toolRequests, replay, execRegistry, eventCh)
			if len(toolResponseParts) > 0 {
				toolMsg := &ai.Message{
					Role:    ai.RoleTool,
					Content: toolResponseParts,
				}
				aiMessages = append(aiMessages, toolMsg)
			}
			compactionHistory = append(compactionHistory, core.Message{
				Role:       core.RoleAssistant,
				Content:    genkitAssistantText(modelResponse.Message),
				TurnMemory: &core.TurnMemory{ToolActivity: activities},
			})
			hasNewToolTurns = true
			autoCompactOff = false
		}

		c.exitIncomplete(ctx, eventCh, aiMessages, turnStartLen, injectedPending, nil, oneShot || steering.applied)
	}()

	return eventCh, nil
}

func (c *GenkitClient) proactivelyCompactHistory(
	ctx context.Context,
	compactionHistory *[]core.Message,
	aiMessages *[]*ai.Message,
	injectedPending *[]*ai.Message,
	turnStartLen *int,
	streamOpts core.StreamOptions,
	toolRegistry *tools.Registry,
	hasNewToolTurns bool,
	autoCompactOff bool,
	eventCh chan<- core.StreamEvent,
) error {
	if streamOpts.DisableAutoCompaction || streamOpts.OneShot || !hasNewToolTurns || autoCompactOff || len(*injectedPending) > 0 ||
		!core.ShouldAutoCompact(estimateGenkitInput(*aiMessages), core.ContextInputBudget(c.contextWindowTokenCount)) {
		return nil
	}
	return c.compactHistory(ctx, compactionHistory, aiMessages, injectedPending, turnStartLen, toolRegistry, streamOpts.SessionID, eventCh)
}

func estimateGenkitInput(messages []*ai.Message) int {
	tokens := 0
	for _, message := range messages {
		b, err := json.Marshal(message)
		if err != nil {
			continue
		}
		tokens += core.EstimateContextTokenCount(string(b))
	}
	return tokens
}

func (c *GenkitClient) compactHistory(
	ctx context.Context,
	compactionHistory *[]core.Message,
	aiMessages *[]*ai.Message,
	injectedPending *[]*ai.Message,
	turnStartLen *int,
	toolRegistry *tools.Registry,
	sessionID string,
	eventCh chan<- core.StreamEvent,
) error {
	compactionCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	sendStreamEvent(ctx, eventCh, core.StreamEvent{Type: core.StreamEventTypeAutoCompactionStarted, AutoCompaction: &core.AutoCompactionEvent{Cancel: cancel}})
	replacement, usage, err := AutoCompact(compactionCtx, c, *compactionHistory, toolRegistry, sessionID)
	if err != nil {
		eventType := core.StreamEventTypeAutoCompactionFailed
		if compaction.IsCancellation(err) {
			eventType = core.StreamEventTypeAutoCompactionCancelled
		}
		sendStreamEvent(ctx, eventCh, core.StreamEvent{Type: eventType, AutoCompaction: &core.AutoCompactionEvent{Error: err, Usage: usage}})
		return err
	}

	*compactionHistory = replacement
	*aiMessages = toGenkitMessages(replacement, c.replaySource())
	*injectedPending = nil
	*turnStartLen = len(*aiMessages)
	c.pendingState = nil
	sendStreamEvent(ctx, eventCh, core.StreamEvent{Type: core.StreamEventTypeAutoCompactionApplied, AutoCompaction: &core.AutoCompactionEvent{Replacement: replacement, Usage: usage}})
	return nil
}

func genkitAssistantText(response *ai.Message) string {
	var text strings.Builder
	for _, part := range response.Content {
		if part != nil && part.IsText() {
			text.WriteString(part.Text)
		}
	}
	return text.String()
}

func (c *GenkitClient) replaySource() string {
	return "genkit:" + string(c.provider) + "/" + c.model
}

func (c *GenkitClient) Reset() {
	c.pendingState = nil
}

func (c *GenkitClient) injectPendingState(aiMessages []*ai.Message) ([]*ai.Message, []*ai.Message) {
	if len(c.pendingState) == 0 {
		return aiMessages, nil
	}

	injectedPending := append([]*ai.Message(nil), c.pendingState...)

	slog.Debug("Injecting pending state", "pending_messages", len(c.pendingState), "total_messages", len(aiMessages))

	if len(aiMessages) > 0 {
		last := aiMessages[len(aiMessages)-1]
		aiMessages = append(aiMessages[:len(aiMessages)-1], injectedPending...)
		aiMessages = append(aiMessages, last)
	} else {
		aiMessages = append(aiMessages, injectedPending...)
	}
	c.pendingState = nil
	return aiMessages, injectedPending
}

func (c *GenkitClient) savePendingIfAccumulated(aiMessages []*ai.Message, turnStartLen int, injectedPending []*ai.Message) {
	if len(injectedPending) == 0 && len(aiMessages) <= turnStartLen {
		return
	}

	newDelta := []*ai.Message(nil)
	if len(aiMessages) > turnStartLen {
		newDelta = aiMessages[turnStartLen:]
	}

	c.pendingState = make([]*ai.Message, 0, len(injectedPending)+len(newDelta))
	c.pendingState = append(c.pendingState, injectedPending...)
	c.pendingState = append(c.pendingState, newDelta...)
}

func (c *GenkitClient) emitTerminalEvent(
	ctx context.Context,
	eventCh chan<- core.StreamEvent,
	aiMessages []*ai.Message,
	turnStartLen int,
	injectedPending []*ai.Message,
	err error,
) {
	if len(injectedPending) > 0 || len(aiMessages) > turnStartLen {
		sendStreamEvent(ctx, eventCh, core.StreamEvent{Type: core.StreamEventTypeIncomplete, Error: err})
	} else if err != nil {
		sendStreamEvent(ctx, eventCh, core.StreamEvent{Type: core.StreamEventTypeError, Error: err})
	} else {
		sendStreamEvent(ctx, eventCh, core.StreamEvent{Type: core.StreamEventTypeDone})
	}
}

func (c *GenkitClient) exitIncomplete(
	ctx context.Context,
	eventCh chan<- core.StreamEvent,
	aiMessages []*ai.Message,
	turnStartLen int,
	injectedPending []*ai.Message,
	err error,
	skipPendingState bool,
) {
	if !skipPendingState {
		c.savePendingIfAccumulated(aiMessages, turnStartLen, injectedPending)
	}
	c.emitTerminalEvent(ctx, eventCh, aiMessages, turnStartLen, injectedPending, err)
}

func (c *GenkitClient) executeTools(
	ctx context.Context,
	toolRequests []*ai.Part,
	replay *core.ToolStepReplay,
	registry *tools.Registry,
	eventCh chan<- core.StreamEvent,
) ([]*ai.Part, []core.HistoricalToolActivity) {
	toolResponseParts := make([]*ai.Part, 0, len(toolRequests))
	activities := make([]core.HistoricalToolActivity, 0, len(toolRequests))

	for i, part := range toolRequests {
		if part == nil || part.ToolRequest == nil {
			continue
		}
		req := part.ToolRequest
		input, _ := req.Input.(map[string]any)
		if input == nil {
			if raw, ok := req.Input.(json.RawMessage); ok {
				if err := json.Unmarshal(raw, &input); err != nil {
					input = nil
				}
			}
		}
		slog.Debug("Tool request", "tool", req.Name, "input", input)
		execution := executeTool(ctx, registry, req.Name, req.Ref, replayForCall(replay, i), input, eventCh)
		output := execution.LLMOutput
		if execution.Err != nil {
			output = map[string]any{"error": execution.Err.Error()}
		} else if output == nil {
			output = map[string]any{}
		}
		toolResponseParts = append(toolResponseParts, ai.NewToolResponsePart(&ai.ToolResponse{
			Name:   req.Name,
			Ref:    req.Ref,
			Output: output,
		}))
		activities = append(activities, execution.Activity)
	}

	return toolResponseParts, activities
}
