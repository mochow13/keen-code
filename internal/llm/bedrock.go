package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/document"
	brtypes "github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"github.com/aws/smithy-go/auth/bearer"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/mochow13/keen-code/internal/llm/compaction"
	"github.com/mochow13/keen-code/internal/llm/core"
	"github.com/mochow13/keen-code/internal/llm/history"
	"github.com/mochow13/keen-code/internal/llm/providerconfig"
	"github.com/mochow13/keen-code/internal/llm/retry"
	"github.com/mochow13/keen-code/internal/tools"
)

const bedrockMaxTokens int32 = 64000

type bedrockStream interface {
	Events() <-chan brtypes.ConverseStreamOutput
	Close() error
	Err() error
}

type bedrockStreamFactory func(ctx context.Context, params *bedrockruntime.ConverseStreamInput) (bedrockStream, error)

func bedrockHeaderMiddleware(headers map[string]string) func(*middleware.Stack) error {
	return func(stack *middleware.Stack) error {
		return stack.Build.Add(middleware.BuildMiddlewareFunc("CustomHeaders", func(ctx context.Context, in middleware.BuildInput, next middleware.BuildHandler) (middleware.BuildOutput, middleware.Metadata, error) {
			if req, ok := in.Request.(*smithyhttp.Request); ok {
				for k, v := range headers {
					req.Header.Set(k, v)
				}
			}
			return next.HandleBuild(ctx, in)
		}), middleware.After)
	}
}

type BedrockClient struct {
	client                  *bedrockruntime.Client
	model                   string
	maxRetries              int
	streamImpl              bedrockStreamFactory
	pendingState            []brtypes.Message
	contextWindowTokenCount int
	thinkingEffort          string
	headers                 map[string]string
}

type bedrockContentBlockState struct {
	blockType   string
	id          string
	name        string
	text        string
	thinking    string
	signature   string
	data        []byte
	inputBuffer string
}

func NewBedrockClient(cfg *providerconfig.ClientConfig) (*BedrockClient, error) {
	awsCfg, err := awsconfig.LoadDefaultConfig(context.Background())
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}
	if awsCfg.Region == "" {
		awsCfg.Region = "us-east-1"
	}
	if cfg.APIKey != "" {
		awsCfg.BearerAuthTokenProvider = bearer.StaticTokenProvider{
			Token: bearer.Token{Value: cfg.APIKey},
		}
		awsCfg.AuthSchemePreference = []string{"httpBearerAuth"}
	}

	client := bedrockruntime.NewFromConfig(awsCfg, func(o *bedrockruntime.Options) {
		if cfg.BaseURL != "" {
			o.BaseEndpoint = aws.String(cfg.BaseURL)
		}
		if len(cfg.Headers) > 0 {
			o.APIOptions = append(o.APIOptions, bedrockHeaderMiddleware(cfg.Headers))
		}
	})

	c := &BedrockClient{
		client:                  client,
		model:                   cfg.Model,
		maxRetries:              retry.Count(cfg.MaxRetries),
		contextWindowTokenCount: cfg.ContextWindowTokens,
		thinkingEffort:          cfg.ThinkingEffort,
		headers:                 cfg.Headers,
	}
	c.streamImpl = func(ctx context.Context, params *bedrockruntime.ConverseStreamInput) (bedrockStream, error) {
		out, err := c.client.ConverseStream(ctx, params)
		if err != nil {
			return nil, err
		}
		return out.GetStream(), nil
	}
	return c, nil
}

func toBedrockMessages(messages []core.Message, replaySource string) ([]brtypes.SystemContentBlock, []brtypes.Message) {
	var system []brtypes.SystemContentBlock
	var result []brtypes.Message

	for messageIndex, m := range messages {
		content := history.FormatMessage(m)
		switch m.Role {
		case core.RoleSystem:
			if content != "" {
				system = append(system, &brtypes.SystemContentBlockMemberText{Value: content})
			}
		case core.RoleUser:
			if content != "" {
				result = append(result, bedrockTextMessage(brtypes.ConversationRoleUser, content))
			}
		case core.RoleAssistant:
			for _, step := range history.MessageSteps(messageIndex, m, replaySource) {
				if step.Replay != nil {
					if blocks, ok := bedrockBlocksFromReplay(step.Replay.Message); ok {
						result = append(result, brtypes.Message{Role: brtypes.ConversationRoleAssistant, Content: blocks})
						resultBlocks := make([]brtypes.ContentBlock, 0, len(step.Activities))
						for _, invocation := range step.Activities {
							status := brtypes.ToolResultStatusSuccess
							if invocation.Activity.Status != "success" {
								status = brtypes.ToolResultStatusError
							}
							resultBlocks = append(resultBlocks, bedrockToolResultBlock(invocation.ID, history.ReplayOutput(invocation.Activity), status))
						}
						result = append(result, brtypes.Message{Role: brtypes.ConversationRoleUser, Content: resultBlocks})
						continue
					}
				}
				blocks := make([]brtypes.ContentBlock, 0, len(step.Activities)+1)
				if step.Text != "" {
					blocks = append(blocks, &brtypes.ContentBlockMemberText{Value: step.Text})
				}
				for _, invocation := range step.Activities {
					blocks = append(blocks, &brtypes.ContentBlockMemberToolUse{Value: brtypes.ToolUseBlock{
						ToolUseId: aws.String(invocation.ID),
						Name:      aws.String(invocation.Activity.Tool),
						Input:     document.NewLazyDocument(history.ToolInput(invocation.Activity)),
					}})
				}
				if len(blocks) > 0 {
					result = append(result, brtypes.Message{Role: brtypes.ConversationRoleAssistant, Content: blocks})
				}
				if len(step.Activities) > 0 {
					resultBlocks := make([]brtypes.ContentBlock, 0, len(step.Activities))
					for _, invocation := range step.Activities {
						status := brtypes.ToolResultStatusSuccess
						if invocation.Activity.Status != "success" {
							status = brtypes.ToolResultStatusError
						}
						resultBlocks = append(resultBlocks, &brtypes.ContentBlockMemberToolResult{Value: brtypes.ToolResultBlock{
							ToolUseId: aws.String(invocation.ID),
							Content: []brtypes.ToolResultContentBlock{
								&brtypes.ToolResultContentBlockMemberText{Value: history.ToolResult(invocation.Activity)},
							},
							Status: status,
						}})
					}
					result = append(result, brtypes.Message{Role: brtypes.ConversationRoleUser, Content: resultBlocks})
				}
			}
		}
	}

	return system, result
}

func bedrockTextMessage(role brtypes.ConversationRole, text string) brtypes.Message {
	return brtypes.Message{
		Role: role,
		Content: []brtypes.ContentBlock{
			&brtypes.ContentBlockMemberText{Value: text},
		},
	}
}

func bedrockThinkingFields(effort string) document.Interface {
	switch effort {
	case "low", "medium", "high", "xhigh", "max":
		return document.NewLazyDocument(map[string]any{
			"thinking":      map[string]any{"type": "adaptive"},
			"output_config": map[string]any{"effort": effort},
		})
	default:
		return nil
	}
}

func bedrockCachePoint() brtypes.CachePointBlock {
	return brtypes.CachePointBlock{Type: brtypes.CachePointTypeDefault}
}

func applyBedrockPromptCaching(system []brtypes.SystemContentBlock, toolConfig *brtypes.ToolConfiguration) []brtypes.SystemContentBlock {
	if len(system) > 0 {
		system = append(system, &brtypes.SystemContentBlockMemberCachePoint{Value: bedrockCachePoint()})
	}
	if toolConfig != nil && len(toolConfig.Tools) > 0 {
		toolConfig.Tools = append(toolConfig.Tools, &brtypes.ToolMemberCachePoint{Value: bedrockCachePoint()})
	}
	return system
}

func applyBedrockMessageCaching(messages []brtypes.Message, stableMessageCount int) []brtypes.Message {
	result := append([]brtypes.Message(nil), messages...)
	if len(result) == 0 {
		return result
	}

	stableIdx := stableMessageCount - 1
	if stableIdx >= 0 && stableIdx < len(result) {
		result = addBedrockMessageCachePoint(result, stableIdx)
	}
	lastIdx := len(result) - 1
	if lastIdx != stableIdx {
		result = addBedrockMessageCachePoint(result, lastIdx)
	}
	return result
}

func addBedrockMessageCachePoint(messages []brtypes.Message, idx int) []brtypes.Message {
	messages[idx].Content = append([]brtypes.ContentBlock(nil), messages[idx].Content...)
	messages[idx].Content = append(messages[idx].Content, &brtypes.ContentBlockMemberCachePoint{Value: bedrockCachePoint()})
	return messages
}

func toBedrockTools(registry *tools.Registry) *brtypes.ToolConfiguration {
	if registry == nil {
		return nil
	}

	all := registry.All()
	if len(all) == 0 {
		return nil
	}

	result := make([]brtypes.Tool, 0, len(all))
	for _, t := range all {
		description := t.Description()
		name := t.Name()
		result = append(result, &brtypes.ToolMemberToolSpec{
			Value: brtypes.ToolSpecification{
				Name:        aws.String(name),
				Description: aws.String(description),
				InputSchema: &brtypes.ToolInputSchemaMemberJson{Value: document.NewLazyDocument(t.InputSchema())},
			},
		})
	}

	return &brtypes.ToolConfiguration{Tools: result}
}

func (c *BedrockClient) StreamChat(
	ctx context.Context,
	messages []core.Message,
	toolRegistry *tools.Registry,
	opts ...core.StreamOptions,
) (<-chan core.StreamEvent, error) {
	eventCh := make(chan core.StreamEvent)
	streamOpts := streamOptions(opts)

	go func() {
		defer close(eventCh)

		system, msgParams := toBedrockMessages(messages, c.replaySource())
		oneShot := streamOpts.OneShot
		var injectedPending []brtypes.Message
		if !oneShot {
			msgParams, injectedPending = c.injectPendingState(msgParams)
		}
		turnStartLen := len(msgParams)
		toolConfig := toBedrockTools(toolRegistry)
		compactionHistory := slices.Clone(messages)
		steering := newSteeringState(streamOpts)
		autoCompactOff := false
		hasNewToolTurns := false

		for turn := range maxToolTurns {
			if err := c.proactivelyCompactHistory(
				ctx, &compactionHistory, &msgParams, &injectedPending, &turnStartLen,
				streamOpts, toolRegistry, hasNewToolTurns, autoCompactOff, eventCh,
			); err != nil {
				autoCompactOff = true
			}

			if err := ctx.Err(); err != nil {
				c.exitIncomplete(ctx, eventCh, msgParams, turnStartLen, injectedPending, err, oneShot || steering.applied)
				return
			}
			if message := steering.receive(); message != "" {
				_, user := toBedrockMessages([]core.Message{{Role: core.RoleUser, Content: message}}, "")
				msgParams = append(msgParams, user...)
				if !steering.apply(ctx, eventCh, &compactionHistory) {
					return
				}
			}
			turnToolConfig := cloneBedrockToolConfig(toolConfig)
			turnSystem := append([]brtypes.SystemContentBlock(nil), system...)
			turnSystem = applyBedrockPromptCaching(turnSystem, turnToolConfig)
			turnMessages := applyBedrockMessageCaching(msgParams, turnStartLen)

			params := &bedrockruntime.ConverseStreamInput{
				ModelId:                      aws.String(c.model),
				Messages:                     turnMessages,
				AdditionalModelRequestFields: bedrockThinkingFields(c.thinkingEffort),
				InferenceConfig: &brtypes.InferenceConfiguration{
					MaxTokens: aws.Int32(bedrockMaxTokens),
				},
			}
			if len(turnSystem) > 0 {
				params.System = turnSystem
			}
			if turnToolConfig != nil && len(turnToolConfig.Tools) > 0 {
				params.ToolConfig = turnToolConfig
			}

			assistantBlocks, toolUses, usage, err := c.collectTurnWithRetry(ctx, params, eventCh)
			if err != nil {
				c.exitIncomplete(ctx, eventCh, msgParams, turnStartLen, injectedPending, err, oneShot || steering.applied)
				return
			}

			if usage != nil {
				slog.Debug(
					"Bedrock usage emitted",
					"input_tokens", usage.InputTokens,
					"output_tokens", usage.OutputTokens,
					"total_tokens", usage.TotalTokens,
					"cached_tokens", usage.CachedTokens,
				)
				sendStreamEvent(ctx, eventCh, core.StreamEvent{Type: core.StreamEventTypeUsage, Usage: usage})
			}

			msgParams = append(msgParams, brtypes.Message{Role: brtypes.ConversationRoleAssistant, Content: assistantBlocks})
			if len(toolUses) == 0 {
				if turn+1 < maxToolTurns && steering.receive() != "" {
					compactionHistory = append(compactionHistory, core.Message{Role: core.RoleAssistant, Content: bedrockAssistantText(assistantBlocks)})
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
			callIDs := make([]string, len(toolUses))
			for i, tu := range toolUses {
				callIDs[i] = tu.id
			}
			replay := toolStepReplay(c.replaySource(), callIDs, bedrockReplayBlocks(assistantBlocks, toolUses))
			toolResults, activities := c.executeTools(ctx, toolUses, replay, execRegistry, eventCh)
			msgParams = append(msgParams, brtypes.Message{Role: brtypes.ConversationRoleUser, Content: toolResults})
			compactionHistory = append(compactionHistory, core.Message{
				Role:       core.RoleAssistant,
				Content:    bedrockAssistantText(assistantBlocks),
				TurnMemory: &core.TurnMemory{ToolActivity: activities},
			})
			hasNewToolTurns = true
			autoCompactOff = false
		}

		c.exitIncomplete(ctx, eventCh, msgParams, turnStartLen, injectedPending, nil, oneShot || steering.applied)
	}()

	return eventCh, nil
}

func (c *BedrockClient) proactivelyCompactHistory(
	ctx context.Context,
	compactionHistory *[]core.Message,
	msgParams *[]brtypes.Message,
	injectedPending *[]brtypes.Message,
	turnStartLen *int,
	streamOpts core.StreamOptions,
	toolRegistry *tools.Registry,
	hasNewToolTurns bool,
	autoCompactOff bool,
	eventCh chan<- core.StreamEvent,
) error {
	if streamOpts.DisableAutoCompaction || streamOpts.OneShot || !hasNewToolTurns || autoCompactOff || len(*injectedPending) > 0 ||
		!core.ShouldAutoCompact(
			estimateBedrockInput(*msgParams),
			core.ContextInputBudget(c.contextWindowTokenCount),
		) {
		return nil
	}
	return c.compactHistory(ctx, compactionHistory, msgParams, injectedPending, turnStartLen, toolRegistry, streamOpts.SessionID, eventCh)
}

func estimateBedrockInput(messages []brtypes.Message) int {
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

func (c *BedrockClient) compactHistory(
	ctx context.Context,
	compactionHistory *[]core.Message,
	msgParams *[]brtypes.Message,
	injectedPending *[]brtypes.Message,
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

	_, *msgParams = toBedrockMessages(replacement, c.replaySource())
	*compactionHistory = replacement
	*injectedPending = nil
	*turnStartLen = len(*msgParams)
	c.pendingState = nil
	sendStreamEvent(ctx, eventCh, core.StreamEvent{Type: core.StreamEventTypeAutoCompactionApplied, AutoCompaction: &core.AutoCompactionEvent{Replacement: replacement, Usage: usage}})
	return nil
}

func bedrockAssistantText(assistant []brtypes.ContentBlock) string {
	var text strings.Builder
	for _, block := range assistant {
		if block, ok := block.(*brtypes.ContentBlockMemberText); ok {
			text.WriteString(block.Value)
		}
	}
	return text.String()
}

func cloneBedrockToolConfig(toolConfig *brtypes.ToolConfiguration) *brtypes.ToolConfiguration {
	if toolConfig == nil {
		return nil
	}
	cloned := &brtypes.ToolConfiguration{
		ToolChoice: toolConfig.ToolChoice,
	}
	if len(toolConfig.Tools) > 0 {
		cloned.Tools = append([]brtypes.Tool(nil), toolConfig.Tools...)
	}
	return cloned
}

func (c *BedrockClient) collectTurnWithRetry(ctx context.Context, params *bedrockruntime.ConverseStreamInput, eventCh chan<- core.StreamEvent) ([]brtypes.ContentBlock, []toolUseEntry, *core.TokenUsage, error) {
	var blocks []brtypes.ContentBlock
	var uses []toolUseEntry
	var usage *core.TokenUsage
	err := retry.Run(ctx, c.maxRetries, func(attempt, maxRetries int, err error) {
		slog.Debug("Bedrock stream error, retrying", "attempt", attempt, "maxRetries", maxRetries, "backoff", time.Duration(attempt)*time.Second, "error", err)
		sendStreamEvent(ctx, eventCh, core.StreamEvent{Type: core.StreamEventTypeRetry, Error: err, Attempt: attempt})
	}, func() error {
		var err error
		blocks, uses, usage, err = c.collectTurn(ctx, params, eventCh)
		return err
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return blocks, uses, usage, nil
}

func (c *BedrockClient) collectTurn(
	ctx context.Context,
	params *bedrockruntime.ConverseStreamInput,
	eventCh chan<- core.StreamEvent,
) ([]brtypes.ContentBlock, []toolUseEntry, *core.TokenUsage, error) {
	stream, err := c.streamImpl(ctx, params)
	if err != nil {
		return nil, nil, nil, err
	}
	defer stream.Close()

	blockStates := map[int32]*bedrockContentBlockState{}
	var assistantBlocks []brtypes.ContentBlock
	var toolUses []toolUseEntry
	var usage *core.TokenUsage
	var cacheReadInputTokens int32

	for ev := range stream.Events() {
		switch e := ev.(type) {
		case *brtypes.ConverseStreamOutputMemberContentBlockStart:
			idx := aws.ToInt32(e.Value.ContentBlockIndex)
			state := blockStates[idx]
			if state == nil {
				state = &bedrockContentBlockState{}
				blockStates[idx] = state
			}
			switch start := e.Value.Start.(type) {
			case *brtypes.ContentBlockStartMemberToolUse:
				state.blockType = "tool_use"
				state.id = aws.ToString(start.Value.ToolUseId)
				state.name = aws.ToString(start.Value.Name)
			}

		case *brtypes.ConverseStreamOutputMemberContentBlockDelta:
			idx := aws.ToInt32(e.Value.ContentBlockIndex)
			state := blockStates[idx]
			if state == nil {
				state = &bedrockContentBlockState{}
				blockStates[idx] = state
			}
			switch delta := e.Value.Delta.(type) {
			case *brtypes.ContentBlockDeltaMemberText:
				state.blockType = "text"
				state.text += delta.Value
				sendStreamEvent(ctx, eventCh, core.StreamEvent{Type: core.StreamEventTypeChunk, Content: delta.Value})
			case *brtypes.ContentBlockDeltaMemberReasoningContent:
				switch reasoning := delta.Value.(type) {
				case *brtypes.ReasoningContentBlockDeltaMemberText:
					state.blockType = "reasoning"
					state.thinking += reasoning.Value
					sendStreamEvent(ctx, eventCh, core.StreamEvent{Type: core.StreamEventTypeReasoningChunk, Content: reasoning.Value})
				case *brtypes.ReasoningContentBlockDeltaMemberSignature:
					state.blockType = "reasoning"
					state.signature += reasoning.Value
				case *brtypes.ReasoningContentBlockDeltaMemberRedactedContent:
					state.blockType = "redacted_reasoning"
					state.data = append(state.data, reasoning.Value...)
				}
			case *brtypes.ContentBlockDeltaMemberToolUse:
				state.blockType = "tool_use"
				state.inputBuffer += aws.ToString(delta.Value.Input)
			}

		case *brtypes.ConverseStreamOutputMemberContentBlockStop:
			idx := aws.ToInt32(e.Value.ContentBlockIndex)
			state := blockStates[idx]
			if state == nil {
				continue
			}
			switch state.blockType {
			case "text":
				if state.text != "" {
					assistantBlocks = append(assistantBlocks, &brtypes.ContentBlockMemberText{Value: state.text})
				}
			case "reasoning":
				if state.thinking != "" || state.signature != "" {
					var signature *string
					if state.signature != "" {
						signature = aws.String(state.signature)
					}
					assistantBlocks = append(assistantBlocks, &brtypes.ContentBlockMemberReasoningContent{
						Value: &brtypes.ReasoningContentBlockMemberReasoningText{
							Value: brtypes.ReasoningTextBlock{
								Text:      aws.String(state.thinking),
								Signature: signature,
							},
						},
					})
				}
			case "redacted_reasoning":
				if len(state.data) > 0 {
					assistantBlocks = append(assistantBlocks, &brtypes.ContentBlockMemberReasoningContent{
						Value: &brtypes.ReasoningContentBlockMemberRedactedContent{Value: append([]byte(nil), state.data...)},
					})
				}
			case "tool_use":
				input := bedrockToolInput(state.inputBuffer)
				assistantBlocks = append(assistantBlocks, &brtypes.ContentBlockMemberToolUse{
					Value: brtypes.ToolUseBlock{
						ToolUseId: aws.String(state.id),
						Name:      aws.String(state.name),
						Input:     document.NewLazyDocument(input),
					},
				})
				toolUses = append(toolUses, toolUseEntry{
					id:    state.id,
					name:  state.name,
					input: input,
				})
			}
			delete(blockStates, idx)

		case *brtypes.ConverseStreamOutputMemberMetadata:
			if e.Value.Usage != nil {
				slog.Debug(
					"Bedrock stream usage",
					"event_type", "metadata",
					"input_tokens", aws.ToInt32(e.Value.Usage.InputTokens),
					"output_tokens", aws.ToInt32(e.Value.Usage.OutputTokens),
					"total_tokens", aws.ToInt32(e.Value.Usage.TotalTokens),
					"cache_read_input_tokens", aws.ToInt32(e.Value.Usage.CacheReadInputTokens),
					"cache_write_input_tokens", aws.ToInt32(e.Value.Usage.CacheWriteInputTokens),
				)
				cacheReadInputTokens = aws.ToInt32(e.Value.Usage.CacheReadInputTokens)
			}
			usage = bedrockUsage(e.Value.Usage)
		}
	}

	if err := stream.Err(); err != nil {
		return nil, nil, nil, fmt.Errorf("stream error: %w", err)
	}
	slog.Debug("Bedrock prompt cache hit", "cache_read_input_tokens", cacheReadInputTokens)

	return assistantBlocks, toolUses, usage, nil
}

func bedrockToolInput(raw string) map[string]any {
	if raw == "" {
		return map[string]any{}
	}
	var input map[string]any
	if err := json.Unmarshal([]byte(raw), &input); err != nil {
		return map[string]any{}
	}
	return input
}

func bedrockUsage(usage *brtypes.TokenUsage) *core.TokenUsage {
	if usage == nil {
		return nil
	}
	inputTokens := int(aws.ToInt32(usage.InputTokens))
	outputTokens := int(aws.ToInt32(usage.OutputTokens))
	cacheReadTokens := int(aws.ToInt32(usage.CacheReadInputTokens))
	cacheWriteTokens := int(aws.ToInt32(usage.CacheWriteInputTokens))
	totalInputTokens := inputTokens + cacheReadTokens + cacheWriteTokens
	return &core.TokenUsage{
		InputTokens:      totalInputTokens,
		OutputTokens:     outputTokens,
		TotalTokens:      totalInputTokens + outputTokens,
		CachedTokens:     cacheReadTokens + cacheWriteTokens,
		CacheReadTokens:  cacheReadTokens,
		CacheWriteTokens: cacheWriteTokens,
	}
}

func (c *BedrockClient) replaySource() string {
	return "bedrock:" + c.model
}

func (c *BedrockClient) Reset() {
	c.pendingState = nil
}

func (c *BedrockClient) injectPendingState(msgParams []brtypes.Message) ([]brtypes.Message, []brtypes.Message) {
	if len(c.pendingState) == 0 {
		return msgParams, nil
	}

	injectedPending := append([]brtypes.Message(nil), c.pendingState...)
	if len(msgParams) > 0 {
		last := msgParams[len(msgParams)-1]
		msgParams = append(msgParams[:len(msgParams)-1], injectedPending...)
		msgParams = append(msgParams, last)
	} else {
		msgParams = append(msgParams, injectedPending...)
	}
	c.pendingState = nil
	return msgParams, injectedPending
}

func (c *BedrockClient) savePendingIfAccumulated(msgParams []brtypes.Message, turnStartLen int, injectedPending []brtypes.Message) {
	if len(injectedPending) == 0 && len(msgParams) <= turnStartLen {
		return
	}

	newDelta := []brtypes.Message(nil)
	if len(msgParams) > turnStartLen {
		newDelta = msgParams[turnStartLen:]
	}

	c.pendingState = make([]brtypes.Message, 0, len(injectedPending)+len(newDelta))
	c.pendingState = append(c.pendingState, injectedPending...)
	c.pendingState = append(c.pendingState, newDelta...)
}

func (c *BedrockClient) emitTerminalEvent(
	ctx context.Context,
	eventCh chan<- core.StreamEvent,
	msgParams []brtypes.Message,
	turnStartLen int,
	injectedPending []brtypes.Message,
	err error,
) {
	if len(injectedPending) > 0 || len(msgParams) > turnStartLen {
		sendStreamEvent(ctx, eventCh, core.StreamEvent{Type: core.StreamEventTypeIncomplete, Error: err})
	} else if err != nil {
		sendStreamEvent(ctx, eventCh, core.StreamEvent{Type: core.StreamEventTypeError, Error: err})
	} else {
		sendStreamEvent(ctx, eventCh, core.StreamEvent{Type: core.StreamEventTypeDone})
	}
}

func (c *BedrockClient) exitIncomplete(
	ctx context.Context,
	eventCh chan<- core.StreamEvent,
	msgParams []brtypes.Message,
	turnStartLen int,
	injectedPending []brtypes.Message,
	err error,
	skipPendingState bool,
) {
	if !skipPendingState {
		c.savePendingIfAccumulated(msgParams, turnStartLen, injectedPending)
	}
	c.emitTerminalEvent(ctx, eventCh, msgParams, turnStartLen, injectedPending, err)
}

func (c *BedrockClient) executeTools(
	ctx context.Context,
	toolUses []toolUseEntry,
	replay *core.ToolStepReplay,
	registry *tools.Registry,
	eventCh chan<- core.StreamEvent,
) ([]brtypes.ContentBlock, []core.HistoricalToolActivity) {
	resultBlocks := make([]brtypes.ContentBlock, 0, len(toolUses))
	activities := make([]core.HistoricalToolActivity, 0, len(toolUses))

	for i, tu := range toolUses {
		slog.Debug("Tool request", "tool", tu.name, "input", tu.input)
		execution := executeTool(ctx, registry, tu.name, tu.id, replayForCall(replay, i), tu.input, eventCh)
		status := brtypes.ToolResultStatusSuccess
		output := execution.LLMOutput
		if execution.Err != nil {
			status = brtypes.ToolResultStatusError
			output = map[string]any{"error": execution.Err.Error()}
		} else if output == nil {
			output = map[string]any{}
		}
		resultBlocks = append(resultBlocks, bedrockToolResultBlock(tu.id, output, status))
		activities = append(activities, execution.Activity)
	}

	return resultBlocks, activities
}

func bedrockToolResultBlock(id string, output any, status brtypes.ToolResultStatus) brtypes.ContentBlock {
	var content brtypes.ToolResultContentBlock = &brtypes.ToolResultContentBlockMemberJson{Value: document.NewLazyDocument(output)}
	if text, ok := output.(string); ok {
		content = &brtypes.ToolResultContentBlockMemberText{Value: text}
	}
	return &brtypes.ContentBlockMemberToolResult{
		Value: brtypes.ToolResultBlock{
			ToolUseId: aws.String(id),
			Content:   []brtypes.ToolResultContentBlock{content},
			Status:    status,
		},
	}
}

// Bedrock SDK content blocks don't marshal to JSON.
type bedrockReplayBlock struct {
	Text      *string         `json:"text,omitempty"`
	Reasoning *string         `json:"reasoning,omitempty"`
	Signature *string         `json:"signature,omitempty"`
	Redacted  []byte          `json:"redacted,omitempty"`
	ToolUseID *string         `json:"tool_use_id,omitempty"`
	ToolName  *string         `json:"tool_name,omitempty"`
	ToolInput json.RawMessage `json:"tool_input,omitempty"`
}

func bedrockReplayBlocks(blocks []brtypes.ContentBlock, toolUses []toolUseEntry) []bedrockReplayBlock {
	result := make([]bedrockReplayBlock, 0, len(blocks))
	toolIndex := 0
	for _, block := range blocks {
		switch block := block.(type) {
		case *brtypes.ContentBlockMemberText:
			result = append(result, bedrockReplayBlock{Text: aws.String(block.Value)})
		case *brtypes.ContentBlockMemberReasoningContent:
			switch reasoning := block.Value.(type) {
			case *brtypes.ReasoningContentBlockMemberReasoningText:
				result = append(result, bedrockReplayBlock{Reasoning: reasoning.Value.Text, Signature: reasoning.Value.Signature})
			case *brtypes.ReasoningContentBlockMemberRedactedContent:
				result = append(result, bedrockReplayBlock{Redacted: reasoning.Value})
			}
		case *brtypes.ContentBlockMemberToolUse:
			if toolIndex >= len(toolUses) {
				return nil
			}
			input, err := json.Marshal(toolUses[toolIndex].input)
			if err != nil {
				return nil
			}
			toolIndex++
			result = append(result, bedrockReplayBlock{ToolUseID: block.Value.ToolUseId, ToolName: block.Value.Name, ToolInput: input})
		}
	}
	return result
}

func bedrockBlocksFromReplay(raw json.RawMessage) ([]brtypes.ContentBlock, bool) {
	var replay []bedrockReplayBlock
	if err := json.Unmarshal(raw, &replay); err != nil || len(replay) == 0 {
		return nil, false
	}
	blocks := make([]brtypes.ContentBlock, 0, len(replay))
	for _, block := range replay {
		switch {
		case block.Text != nil:
			blocks = append(blocks, &brtypes.ContentBlockMemberText{Value: *block.Text})
		case block.Reasoning != nil:
			blocks = append(blocks, &brtypes.ContentBlockMemberReasoningContent{
				Value: &brtypes.ReasoningContentBlockMemberReasoningText{
					Value: brtypes.ReasoningTextBlock{Text: block.Reasoning, Signature: block.Signature},
				},
			})
		case block.Redacted != nil:
			blocks = append(blocks, &brtypes.ContentBlockMemberReasoningContent{
				Value: &brtypes.ReasoningContentBlockMemberRedactedContent{Value: block.Redacted},
			})
		case block.ToolUseID != nil:
			blocks = append(blocks, &brtypes.ContentBlockMemberToolUse{Value: brtypes.ToolUseBlock{
				ToolUseId: block.ToolUseID,
				Name:      block.ToolName,
				Input:     document.NewLazyDocument(bedrockToolInput(string(block.ToolInput))),
			}})
		default:
			return nil, false
		}
	}
	return blocks, true
}
