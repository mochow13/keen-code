package stream

import (
	"strings"

	"github.com/mochow13/keen-code/internal/agentcore"
	replaskuser "github.com/mochow13/keen-code/internal/cli/repl/askuser"
	replpermissions "github.com/mochow13/keen-code/internal/cli/repl/permissions"
	replsyntax "github.com/mochow13/keen-code/internal/cli/repl/syntax"
)

type SegmentType string

const (
	SegmentAssistant  SegmentType = "assistant"
	SegmentReasoning  SegmentType = "reasoning"
	SegmentToolStart  SegmentType = "tool_start"
	SegmentToolEnd    SegmentType = "tool_end"
	SegmentBash       SegmentType = "bash"
	SegmentPermission SegmentType = "permission"
	SegmentDiff       SegmentType = "diff"
	SegmentSubagent   SegmentType = "subagent_tool"
	SegmentAskUser    SegmentType = "ask_user"
)

type Segment struct {
	Kind          SegmentType
	Content       string
	ToolCall      *agentcore.ToolCall
	Command       string
	Summary       string
	Output        string
	Stderr        string
	StdoutFile    string
	StderrFile    string
	PermissionReq *replpermissions.Request
	DiffLines     []agentcore.EditDiffLine
	DiffPath      string
	Agent         string
	ActivityKey   string
	EndToolCall   *agentcore.ToolCall
	AskUser       *replaskuser.Card

	renderedLines    []string
	diffCache        diffCache
	permissionCursor int
}

// diffCache holds state derived from a diff segment's DiffLines. Each part is
// valid for the theme revision it was built with.
type diffCache struct {
	// highlights are width-independent syntax spans, shared read-only by clones.
	highlights      []replsyntax.SpanLine
	highlightsTheme uint64
	// renderedTheme is the theme revision renderedLines was built with.
	renderedTheme uint64
}

func CloneSegments(segments []Segment) []Segment {
	result := make([]Segment, len(segments))
	for i, seg := range segments {
		result[i] = seg
		if seg.ToolCall != nil {
			toolCall := *seg.ToolCall
			toolCall.Input = cloneInput(seg.ToolCall.Input)
			result[i].ToolCall = &toolCall
		}
		if seg.EndToolCall != nil {
			endCall := *seg.EndToolCall
			endCall.Input = cloneInput(seg.EndToolCall.Input)
			result[i].EndToolCall = &endCall
		}
		if len(seg.DiffLines) > 0 {
			diffLines := make([]agentcore.EditDiffLine, len(seg.DiffLines))
			copy(diffLines, seg.DiffLines)
			result[i].DiffLines = diffLines
		}
		if seg.AskUser != nil {
			result[i].AskUser = seg.AskUser.Clone()
		}
		if len(seg.renderedLines) > 0 {
			rendered := make([]string, len(seg.renderedLines))
			copy(rendered, seg.renderedLines)
			result[i].renderedLines = rendered
		}
	}
	return result
}

func cloneInput(input map[string]any) map[string]any {
	if input == nil {
		return nil
	}
	result := make(map[string]any, len(input))
	for key, value := range input {
		result[key] = value
	}
	return result
}

func FinalAssistantRun(segments []Segment) string {
	start := len(segments)
	for start > 0 && segments[start-1].Kind == SegmentAssistant {
		start--
	}
	var content strings.Builder
	for _, segment := range segments[start:] {
		content.WriteString(segment.Content)
	}
	return content.String()
}

func HasNonTextActivity(segments []Segment) bool {
	for _, segment := range segments {
		if segment.Kind != SegmentAssistant && segment.Kind != SegmentReasoning {
			return true
		}
	}
	return false
}
