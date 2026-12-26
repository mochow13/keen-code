package tools

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/mochow13/keen-code/internal/filesystem"
)

const (
	maxFileSize   = 25 * 1024 * 1024 // 25MB
	defaultLimit  = 1000
	maxLineLength = 1000
	maxReadBytes  = 32 * 1024
)

type ReadFileTool struct {
	guard               *filesystem.Guard
	permissionRequester PermissionRequester
}

func NewReadFileTool(guard *filesystem.Guard, permissionRequester PermissionRequester) *ReadFileTool {
	return &ReadFileTool{
		guard:               guard,
		permissionRequester: permissionRequester,
	}
}

func (t *ReadFileTool) Name() string {
	return ReadFileToolName
}

func (t *ReadFileTool) Description() string {
	return `Read a UTF-8 text file.

Each call returns at most 1000 lines or 32 KB, whichever comes first.

- Retrieve surgically. For large files, logs, and data files, grep for the lines you need, then read only that range with offset and limit. Do not read a whole large file to skim or summarize it.
- Use glob when you are unsure of the path. Read several known files in parallel.
- If the result ends with a truncation note, continue from the offset it gives only when you need the rest.
- Every line is prefixed "N|" with its 1-based line number; never copy the prefix into file content. Lines over 1000 characters are shortened for display.
- Binary files, invalid UTF-8, and files over 25 MB are rejected.`
}

func (t *ReadFileTool) InputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "Absolute or relative path to the file to read",
			},
			"offset": map[string]any{
				"type":        "integer",
				"description": "Optional 1-based line number to start from (defaults to 1)",
			},
			"limit": map[string]any{
				"type":        "integer",
				"description": "Optional maximum number of lines to return (defaults to 1000)",
			},
		},
		"required":             []string{"path"},
		"additionalProperties": false,
	}
}

func (t *ReadFileTool) ValidateInput(_ context.Context, input any) error {
	params, ok := input.(map[string]any)
	if !ok {
		return fmt.Errorf("invalid input: expected map[string]any, got %T", input)
	}
	path, ok := params["path"].(string)
	if !ok || path == "" {
		if _, exists := params["path"]; !exists {
			return missingRequiredParameter(
				ReadFileToolName,
				"path",
				`{"path":"<file path>"}`,
				"Provide an absolute or relative file path; offset and limit are optional",
			)
		}
		return fmt.Errorf("invalid input: path must be a non-empty string")
	}
	if _, err := optionalPositiveInt(params, "offset", 1); err != nil {
		return err
	}
	_, err := optionalPositiveInt(params, "limit", defaultLimit)
	return err
}

func (t *ReadFileTool) Execute(ctx context.Context, input any) (any, error) {
	params := input.(map[string]any)
	path := params["path"].(string)
	offset, _ := optionalPositiveInt(params, "offset", 1)
	limit, _ := optionalPositiveInt(params, "limit", defaultLimit)

	resolvedPath, err := t.guard.ResolvePath(path)
	if err != nil {
		return nil, fmt.Errorf("path resolution failed: %w", err)
	}

	permission := t.guard.CheckPath(path, "read")

	switch permission {
	case filesystem.PermissionDenied:
		return nil, fmt.Errorf("permission denied by policy: path %q is blocked", path)
	case filesystem.PermissionPending:
		if t.permissionRequester == nil {
			return nil, fmt.Errorf("permission denied: user approval required but not available")
		}
		allowed, err := t.permissionRequester.RequestPermission(ctx, t.Name(), path, resolvedPath, false)
		if err != nil {
			return nil, fmt.Errorf("permission request failed: %w", err)
		}
		if !allowed {
			return nil, fmt.Errorf("permission denied by user: read access rejected for path %q", path)
		}
	}

	rawContent, err := readFileContent(resolvedPath)
	if err != nil {
		return nil, err
	}

	content, totalLines, linesRead, bytesRead, truncated, err := formatFileContent(rawContent, offset, limit)
	if err != nil {
		return nil, err
	}

	result := map[string]any{
		"content":     content,
		"offset":      offset,
		"bytes_read":  bytesRead,
		"lines_read":  linesRead,
		"total_lines": totalLines,
		"truncated":   truncated,
	}
	if truncated {
		result["next_offset"] = offset + linesRead
	}
	return result, nil
}

func optionalPositiveInt(params map[string]any, name string, defaultValue int) (int, error) {
	value, exists := params[name]
	if !exists {
		return defaultValue, nil
	}

	switch v := value.(type) {
	case int:
		if v > 0 {
			return v, nil
		}
	case int64:
		if v > 0 {
			return int(v), nil
		}
	case float64:
		i := int(v)
		if v == float64(i) && i > 0 {
			return i, nil
		}
	}

	return 0, fmt.Errorf("invalid input: %s must be a positive integer", name)
}

func readFileContent(path string) ([]byte, error) {
	stat, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("not found: file %q does not exist", path)
		}
		return nil, fmt.Errorf("not accessible: %w", err)
	}

	if stat.IsDir() {
		return nil, fmt.Errorf("not a file: %q is a directory", path)
	}

	if stat.Size() > maxFileSize {
		return nil, fmt.Errorf("file too large: %q is %d bytes (max %d)", path, stat.Size(), maxFileSize)
	}

	content, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("not found: file %q does not exist", path)
		}
		return nil, fmt.Errorf("read failed: %w", err)
	}

	if containsNullByte(content) {
		return nil, fmt.Errorf("not a text file: %q contains null bytes (likely binary)", path)
	}

	if !utf8.Valid(content) {
		return nil, fmt.Errorf("not a text file: %q contains invalid UTF-8", path)
	}

	return content, nil
}

func containsNullByte(content []byte) bool {
	return slices.Contains(content, 0x00)
}

func splitRawLines(content []byte) [][]byte {
	if len(content) == 0 {
		return nil
	}
	lines := make([][]byte, 0, bytes.Count(content, []byte("\n"))+1)
	start := 0
	for i := range content {
		if content[i] == '\n' {
			end := i
			if end > start && content[end-1] == '\r' {
				end--
			}
			lines = append(lines, content[start:end])
			start = i + 1
		}
	}
	if start < len(content) {
		lines = append(lines, content[start:])
	}
	return lines
}

func formatFileContent(content []byte, offset, limit int) (formatted string, total, linesRead, bytesRead int, truncated bool, err error) {
	lines := splitRawLines(content)
	total = len(lines)
	if total == 0 {
		if offset > 1 {
			return "", total, 0, 0, false, fmt.Errorf("offset %d is out of range for empty file", offset)
		}
		return "", total, 0, 0, false, nil
	}
	if offset > total {
		return "", total, 0, 0, false, fmt.Errorf("offset %d is out of range for file with %d lines", offset, total)
	}

	start := offset - 1
	end := min(start+limit, total)
	numbered := make([]string, 0, end-start)
	outputBytes := 0
	for i, line := range lines[start:end] {
		display := string(line)
		if runes := []rune(display); len(runes) > maxLineLength {
			display = string(runes[:maxLineLength]) + "... (line truncated)"
		}
		entry := fmt.Sprintf("%d|%s", start+i+1, display)
		// Always return at least one line so the caller can make progress.
		if len(numbered) > 0 && outputBytes+len(entry)+1 > maxReadBytes {
			break
		}
		outputBytes += len(entry) + 1
		bytesRead += len(line)
		numbered = append(numbered, entry)
	}
	truncated = start+len(numbered) < total

	return strings.Join(numbered, "\n"), total, len(numbered), bytesRead, truncated, nil
}
