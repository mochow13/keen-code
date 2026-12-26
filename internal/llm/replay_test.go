package llm

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/aws/aws-sdk-go-v2/aws"
	brtypes "github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"github.com/firebase/genkit/go/ai"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/responses"

	"github.com/mochow13/keen-code/internal/llm/core"
)

const replayTestSource = "test:provider/model"

const replayTestError = `{"error":"no match"}`

func replayedTurn(replay *core.ToolStepReplay, callID, secondCallID string) []core.Message {
	return []core.Message{
		{Role: core.RoleUser, Content: "read it"},
		{Role: core.RoleAssistant, Content: "Reading.Done.", TurnMemory: &core.TurnMemory{ToolActivity: []core.HistoricalToolActivity{{
			TextOffset:     len("Reading."),
			Tool:           "read_file",
			Input:          map[string]any{"path": "a.txt"},
			Status:         "success",
			HasRawOutput:   true,
			RetainedOutput: "1:ab|alpha",
			CallID:         callID,
			Replay:         replay,
		}, {
			TextOffset:     len("Reading."),
			Tool:           "grep",
			Input:          map[string]any{"pattern": "beta"},
			Status:         "error",
			HasRawOutput:   true,
			RetainedOutput: map[string]any{"error": "no match"},
			CallID:         secondCallID,
		}}}},
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestReplay_RebuildsToolStepsAsSent(t *testing.T) {
	t.Run("openai chat", func(t *testing.T) {
		live := openai.ChatCompletionAssistantMessageParam{}
		live.Content.OfString = openai.String("Reading.")
		live.ToolCalls = []openai.ChatCompletionMessageToolCallUnionParam{{OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
			ID:       "call_1",
			Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{Name: "read_file", Arguments: `{"path": "a.txt"}`},
		}}, {OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
			ID:       "call_2",
			Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{Name: "grep", Arguments: `{"pattern": "beta"}`},
		}}}
		live.SetExtraFields(map[string]any{"reasoning_content": "think"})
		liveMessages := []openai.ChatCompletionMessageParamUnion{{OfAssistant: &live}, openai.ToolMessage("1:ab|alpha", "call_1"), openai.ToolMessage(replayTestError, "call_2")}
		replay := toolStepReplay(replayTestSource, []string{"call_1", "call_2"}, liveMessages[0])

		rebuilt := toOpenAIMessages(replayedTurn(replay, "call_1", "call_2"), replayTestSource)
		if got, want := mustJSON(t, rebuilt[1:4]), mustJSON(t, liveMessages); got != want {
			t.Fatalf("rebuilt step differs\n got: %s\nwant: %s", got, want)
		}
		if got := mustJSON(t, toOpenAIMessages(replayedTurn(replay, "call_1", "call_2"), "other:model")[1]); got == mustJSON(t, liveMessages[0]) {
			t.Fatalf("replay from another source should not be used: %s", got)
		}
	})

	t.Run("anthropic", func(t *testing.T) {
		live := anthropic.NewAssistantMessage(
			anthropic.NewThinkingBlock("sig", "think"),
			anthropic.NewTextBlock("Reading."),
			anthropic.NewToolUseBlock("toolu_1", json.RawMessage(`{"path":"a.txt"}`), "read_file"),
			anthropic.NewToolUseBlock("toolu_2", json.RawMessage(`{"pattern":"beta"}`), "grep"),
		)
		liveMessages := []anthropic.MessageParam{live, anthropic.NewUserMessage(
			anthropic.NewToolResultBlock("toolu_1", "1:ab|alpha", false),
			anthropic.NewToolResultBlock("toolu_2", replayTestError, true),
		)}
		replay := toolStepReplay(replayTestSource, []string{"toolu_1", "toolu_2"}, live)

		_, rebuilt := toAnthropicMessages(replayedTurn(replay, "toolu_1", "toolu_2"), replayTestSource)
		if got, want := mustJSON(t, rebuilt[1:3]), mustJSON(t, liveMessages); got != want {
			t.Fatalf("rebuilt step differs\n got: %s\nwant: %s", got, want)
		}
	})

	t.Run("openai responses", func(t *testing.T) {
		call := responses.ResponseInputItemParamOfFunctionCall(`{"path": "a.txt"}`, "call_1", "read_file")
		call.OfFunctionCall.ID = openai.String("fc_1")
		liveItems := []responses.ResponseInputItemUnionParam{
			responses.ResponseInputItemParamOfMessage("Reading.", responses.EasyInputMessageRoleAssistant),
			call,
			responses.ResponseInputItemParamOfFunctionCall(`{"pattern": "beta"}`, "call_2", "grep"),
		}
		replay := responseStepReplay(replayTestSource, []responses.ResponseFunctionToolCall{{CallID: "call_1"}, {CallID: "call_2"}}, liveItems)
		liveItems = append(liveItems,
			responses.ResponseInputItemParamOfFunctionCallOutput("call_1", "1:ab|alpha"),
			responses.ResponseInputItemParamOfFunctionCallOutput("call_2", replayTestError),
		)

		rebuilt := toOpenAIResponseInput(replayedTurn(replay, "call_1", "call_2"), replayTestSource)
		if got, want := mustJSON(t, rebuilt[1:6]), mustJSON(t, liveItems); got != want {
			t.Fatalf("rebuilt step differs\n got: %s\nwant: %s", got, want)
		}
	})

	t.Run("bedrock", func(t *testing.T) {
		uses := []toolUseEntry{
			{id: "tool_1", name: "read_file", input: map[string]any{"path": "a.txt"}},
			{id: "tool_2", name: "grep", input: map[string]any{"pattern": "beta"}},
		}
		liveBlocks := []brtypes.ContentBlock{
			&brtypes.ContentBlockMemberReasoningContent{Value: &brtypes.ReasoningContentBlockMemberReasoningText{
				Value: brtypes.ReasoningTextBlock{Text: aws.String("think"), Signature: aws.String("sig")},
			}},
			&brtypes.ContentBlockMemberText{Value: "Reading."},
			&brtypes.ContentBlockMemberToolUse{Value: brtypes.ToolUseBlock{ToolUseId: aws.String("tool_1"), Name: aws.String("read_file")}},
			&brtypes.ContentBlockMemberToolUse{Value: brtypes.ToolUseBlock{ToolUseId: aws.String("tool_2"), Name: aws.String("grep")}},
		}
		replay := toolStepReplay(replayTestSource, []string{"tool_1", "tool_2"}, bedrockReplayBlocks(liveBlocks, uses))

		_, rebuilt := toBedrockMessages(replayedTurn(replay, "tool_1", "tool_2"), replayTestSource)
		if !reflect.DeepEqual(rebuilt[1].Content[:2], liveBlocks[:2]) {
			t.Fatalf("rebuilt blocks differ: %#v", rebuilt[1].Content)
		}
		for i, use := range uses {
			toolUse, ok := rebuilt[1].Content[2+i].(*brtypes.ContentBlockMemberToolUse)
			if !ok || aws.ToString(toolUse.Value.ToolUseId) != use.id || aws.ToString(toolUse.Value.Name) != use.name {
				t.Fatalf("rebuilt tool use differs: %#v", rebuilt[1].Content[2+i])
			}
		}
		want := []brtypes.ContentBlock{
			bedrockToolResultBlock("tool_1", "1:ab|alpha", brtypes.ToolResultStatusSuccess),
			bedrockToolResultBlock("tool_2", map[string]any{"error": "no match"}, brtypes.ToolResultStatusError),
		}
		if !reflect.DeepEqual(rebuilt[2].Content, want) {
			t.Fatalf("rebuilt results differ: %#v", rebuilt[2].Content)
		}
	})

	t.Run("genkit", func(t *testing.T) {
		live := &ai.Message{Role: ai.RoleModel, Content: []*ai.Part{
			ai.NewReasoningPart("think", []byte("sig")),
			ai.NewTextPart("Reading."),
			ai.NewToolRequestPart(&ai.ToolRequest{Name: "read_file", Ref: "ref_1", Input: map[string]any{"path": "a.txt"}}),
			ai.NewToolRequestPart(&ai.ToolRequest{Name: "grep", Ref: "ref_2", Input: map[string]any{"pattern": "beta"}}),
		}}
		liveMessages := []*ai.Message{live, {Role: ai.RoleTool, Content: []*ai.Part{
			ai.NewToolResponsePart(&ai.ToolResponse{Name: "read_file", Ref: "ref_1", Output: "1:ab|alpha"}),
			ai.NewToolResponsePart(&ai.ToolResponse{Name: "grep", Ref: "ref_2", Output: map[string]any{"error": "no match"}}),
		}}}
		replay := toolStepReplay(replayTestSource, []string{"ref_1", "ref_2"}, live)

		rebuilt := toGenkitMessages(replayedTurn(replay, "ref_1", "ref_2"), replayTestSource)
		if got, want := mustJSON(t, rebuilt[1:3]), mustJSON(t, liveMessages); got != want {
			t.Fatalf("rebuilt step differs\n got: %s\nwant: %s", got, want)
		}
	})
}
