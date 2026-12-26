package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/mochow13/keen-code/internal/filesystem"
	"github.com/mochow13/keen-code/internal/linediff"
	"github.com/mochow13/keen-code/internal/memory"
)

type TextEdit struct {
	OldText string
	NewText string
}

type EditFileTool struct {
	guard               *filesystem.Guard
	diffEmitter         DiffEmitter
	permissionRequester PermissionRequester
}

func NewEditFileTool(guard *filesystem.Guard, diffEmitter DiffEmitter, permissionRequester PermissionRequester) *EditFileTool {
	return &EditFileTool{
		guard:               guard,
		diffEmitter:         diffEmitter,
		permissionRequester: permissionRequester,
	}
}

func (t *EditFileTool) Name() string {
	return EditFileToolName
}

func (t *EditFileTool) Description() string {
	return `Edit an existing file by exact text replacement. Use write_file to create a file or replace all of it.

- Each edits[].old_text must match exactly one region of the original file, including whitespace and indentation, and must not overlap another edit. Every edit is matched against the original file, not applied in sequence.
- Put every change to one file in one call. Merge nearby changes into one edit; keep old_text short but unique, without large unchanged regions.
- Copy old_text from file content without read_file or grep line-number prefixes.`
}

func (t *EditFileTool) InputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "Absolute or relative path to the file to edit",
			},
			"edits": map[string]any{
				"type":     "array",
				"minItems": 1,
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"old_text": map[string]any{
							"type":        "string",
							"description": "Exact text to replace; unique in the original file",
						},
						"new_text": map[string]any{
							"type":        "string",
							"description": "Replacement text; empty deletes old_text",
						},
					},
					"required":             []string{"old_text", "new_text"},
					"additionalProperties": false,
				},
			},
		},
		"required":             []string{"path", "edits"},
		"additionalProperties": false,
	}
}

func (t *EditFileTool) ValidateInput(_ context.Context, input any) error {
	params, ok := input.(map[string]any)
	if !ok {
		return fmt.Errorf("invalid input: expected map[string]any, got %T", input)
	}
	path, ok := params["path"].(string)
	if !ok || path == "" {
		if _, exists := params["path"]; !exists {
			return missingEditFileParameter("path")
		}
		return fmt.Errorf("invalid input: path must be a non-empty string")
	}
	if _, exists := params["edits"]; !exists {
		return missingEditFileParameter("edits")
	}
	if _, err := parseTextEdits(params["edits"]); err != nil {
		return err
	}
	return nil
}

func missingEditFileParameter(name string) error {
	return missingRequiredParameter(
		EditFileToolName,
		name,
		`{"path":"<existing file path>","edits":[{"old_text":"<exact current text>","new_text":"<replacement text>"}]}`,
		"Put all edits to one file in one edits array; each old_text must be unique in the file",
	)
}

func parseTextEdits(input any) ([]TextEdit, error) {
	items, ok := input.([]any)
	if !ok {
		return nil, fmt.Errorf("invalid input: edits must be an array of {old_text, new_text} objects")
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("invalid input: edits must contain at least one edit")
	}
	edits := make([]TextEdit, 0, len(items))
	for i, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("invalid input: edits[%d] must be an object with old_text and new_text", i)
		}
		oldText, ok := obj["old_text"].(string)
		if !ok {
			return nil, fmt.Errorf("invalid input: edits[%d].old_text must be a string", i)
		}
		if oldText == "" {
			return nil, fmt.Errorf("invalid input: edits[%d].old_text must not be empty", i)
		}
		newText, ok := obj["new_text"].(string)
		if !ok {
			return nil, fmt.Errorf("invalid input: edits[%d].new_text must be a string", i)
		}
		for key := range obj {
			if key != "old_text" && key != "new_text" {
				return nil, fmt.Errorf("invalid input: edits[%d] has unknown field %q", i, key)
			}
		}
		edits = append(edits, TextEdit{OldText: oldText, NewText: newText})
	}
	return edits, nil
}

type matchedEdit struct {
	index int
	start int
	end   int
	text  string
}

func applyTextEdits(content []byte, edits []TextEdit) ([]byte, error) {
	original := string(content)
	// Match in LF space so edits written with \n apply to CRLF files.
	crlf := strings.Contains(original, "\r\n")
	base := original
	if crlf {
		base = strings.ReplaceAll(original, "\r\n", "\n")
	}

	matches := make([]matchedEdit, 0, len(edits))
	for i, edit := range edits {
		oldText := strings.ReplaceAll(edit.OldText, "\r\n", "\n")
		newText := strings.ReplaceAll(edit.NewText, "\r\n", "\n")
		switch count := strings.Count(base, oldText); count {
		case 0:
			return nil, fmt.Errorf("edits[%d]: old_text not found; it must match the current file exactly, including whitespace and indentation", i)
		case 1:
		default:
			return nil, fmt.Errorf("edits[%d]: old_text matches %d places; add surrounding lines to make it unique", i, count)
		}
		start := strings.Index(base, oldText)
		matches = append(matches, matchedEdit{index: i, start: start, end: start + len(oldText), text: newText})
	}

	sort.Slice(matches, func(i, j int) bool { return matches[i].start < matches[j].start })
	for i := 1; i < len(matches); i++ {
		if matches[i].start < matches[i-1].end {
			return nil, fmt.Errorf("edits[%d] and edits[%d] overlap; merge them into one edit", matches[i-1].index, matches[i].index)
		}
	}

	var sb strings.Builder
	last := 0
	for _, m := range matches {
		sb.WriteString(base[last:m.start])
		sb.WriteString(m.text)
		last = m.end
	}
	sb.WriteString(base[last:])
	result := sb.String()
	if result == base {
		return nil, fmt.Errorf("edits made no change to the file")
	}
	if crlf {
		result = strings.ReplaceAll(result, "\n", "\r\n")
	}
	return []byte(result), nil
}

func (t *EditFileTool) Execute(ctx context.Context, input any) (any, error) {
	params := input.(map[string]any)

	requestJSON, err := json.MarshalIndent(params, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal edit_file request: %w", err)
	}
	slog.Debug(EditFileToolName, "request", string(requestJSON))

	path := params["path"].(string)
	edits, err := parseTextEdits(params["edits"])
	if err != nil {
		return nil, err
	}

	resolvedPath, err := t.guard.ResolvePath(path)
	if err != nil {
		return nil, fmt.Errorf("path resolution failed: %w", err)
	}

	permission := t.guard.CheckPath(path, "edit")
	if permission == filesystem.PermissionDenied {
		return nil, fmt.Errorf("permission denied by policy: path %q is blocked", path)
	}

	contentBytes, err := readFileContent(resolvedPath)
	if err != nil {
		return nil, err
	}
	oldContent := string(contentBytes)

	finalContent, err := applyTextEdits(contentBytes, edits)
	if err != nil {
		return nil, err
	}
	newContent := string(finalContent)

	if t.guard.IsMemoryPath(resolvedPath) && memory.ContainsSecret(newContent) {
		return nil, fmt.Errorf("refusing to write memory file: content appears to contain a secret, token, or credential")
	}

	t.diffEmitter.EmitDiff(computeEditDiff(oldContent, newContent))

	if permission == filesystem.PermissionPending {
		if t.permissionRequester == nil {
			return nil, fmt.Errorf("permission denied: user approval required but not available")
		}
		allowed, err := t.permissionRequester.RequestPermission(ctx, t.Name(), path, resolvedPath, false)
		if err != nil {
			return nil, fmt.Errorf("permission request failed: %w", err)
		}
		if !allowed {
			return nil, fmt.Errorf("permission denied by user: edit access rejected for path %q", path)
		}
	}

	if err := writeFileAtomic(resolvedPath, finalContent); err != nil {
		return nil, err
	}

	return map[string]any{
		"edited": true,
	}, nil
}

func computeEditDiff(oldContent, newContent string) []EditDiffLine {
	var out []EditDiffLine
	for _, hunk := range linediff.Compute(oldContent, newContent, 3) {
		out = append(out, EditDiffLine{
			Kind:    DiffLineHunk,
			Content: fmt.Sprintf("@@ -%d,%d +%d,%d @@", hunk.OldStart, hunk.OldCount, hunk.NewStart, hunk.NewCount),
		})
		for _, l := range hunk.Lines {
			switch l.Kind {
			case linediff.Equal:
				out = append(out, EditDiffLine{Kind: DiffLineContext, OldLineNum: l.Old, NewLineNum: l.New, Content: l.Text})
			case linediff.Delete:
				out = append(out, EditDiffLine{Kind: DiffLineRemoved, OldLineNum: l.Old, Content: l.Text})
			case linediff.Insert:
				out = append(out, EditDiffLine{Kind: DiffLineAdded, NewLineNum: l.New, Content: l.Text})
			}
		}
	}
	return out
}
