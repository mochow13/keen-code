package history

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mochow13/keen-code/internal/llm/core"
)

type MessageStep struct {
	Text       string
	Activities []ToolInvocation
	Replay     *core.ToolStepReplay
}

type ToolInvocation struct {
	ID       string
	Activity core.HistoricalToolActivity
}

func FormatMessage(message core.Message) string {
	return message.Content
}

func MessageSteps(messageIndex int, message core.Message, replaySource string) []MessageStep {
	if message.Role != core.RoleAssistant || message.TurnMemory == nil || len(message.TurnMemory.ToolActivity) == 0 {
		return []MessageStep{{Text: FormatMessage(message)}}
	}

	steps := make([]MessageStep, 0, len(message.TurnMemory.ToolActivity)+1)
	cursor := 0
	activityIndex := 0
	for _, activity := range message.TurnMemory.ToolActivity {
		if activity.TextOffset < cursor || activity.TextOffset > len(message.Content) || activity.Tool == "" {
			continue
		}
		if activity.TextOffset > 0 && activity.TextOffset < len(message.Content) && !utf8.RuneStart(message.Content[activity.TextOffset]) {
			continue
		}

		invocation := ToolInvocation{
			ID:       "historical_" + strconv.Itoa(messageIndex) + "_" + strconv.Itoa(activityIndex),
			Activity: activity,
		}
		activityIndex++

		if len(steps) > 0 && activity.TextOffset == cursor && len(steps[len(steps)-1].Activities) > 0 && activity.Replay == nil {
			steps[len(steps)-1].Activities = append(steps[len(steps)-1].Activities, invocation)
			continue
		}

		steps = append(steps, MessageStep{
			Text:       message.Content[cursor:activity.TextOffset],
			Activities: []ToolInvocation{invocation},
		})
		cursor = activity.TextOffset
	}

	if len(steps) == 0 {
		return []MessageStep{{Text: FormatMessage(message)}}
	}
	for i := range steps {
		applyReplay(&steps[i], replaySource)
	}

	finalMessage := message
	finalMessage.Content = message.Content[cursor:]
	steps = append(steps, MessageStep{Text: FormatMessage(finalMessage)})
	return steps
}

func applyReplay(step *MessageStep, replaySource string) {
	replay := step.Activities[0].Activity.Replay
	if replay == nil || replaySource == "" || replay.Source != replaySource || len(replay.CallIDs) != len(step.Activities) {
		return
	}
	for i, invocation := range step.Activities {
		if invocation.Activity.CallID != replay.CallIDs[i] {
			return
		}
	}
	for i := range step.Activities {
		step.Activities[i].ID = replay.CallIDs[i]
	}
	step.Replay = replay
}

func ToolInput(activity core.HistoricalToolActivity) map[string]any {
	if activity.Input == nil {
		return map[string]any{}
	}
	return activity.Input
}

func ToolArguments(activity core.HistoricalToolActivity) string {
	return SerializeJSON(ToolInput(activity))
}

func ToolResult(activity core.HistoricalToolActivity) string {
	if activity.RetainedOutput != nil {
		return ToolOutputText(activity.RetainedOutput)
	}
	if activity.HasRawOutput {
		return SerializeJSON(activity.RawOutput)
	}

	outcome := "Succeeded"
	if activity.Status != "success" {
		outcome = "Failed"
	}
	if activity.ExitCode != nil {
		if activity.Status == "success" {
			outcome = "Exit " + strconv.Itoa(*activity.ExitCode)
		} else {
			outcome += " (exit " + strconv.Itoa(*activity.ExitCode) + ")"
		}
	}
	return outcome + "; output omitted to save context."
}

func ReplayOutput(activity core.HistoricalToolActivity) any {
	if activity.RetainedOutput == nil {
		return map[string]any{}
	}
	return activity.RetainedOutput
}

func ToolOutputText(v any) string {
	if text, ok := v.(string); ok {
		return text
	}
	return SerializeJSON(v)
}

func SerializeJSON(v any) string {
	if v == nil {
		v = map[string]any{}
	}

	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(v); err != nil {
		return "{}"
	}
	return strings.TrimSuffix(buf.String(), "\n")
}
