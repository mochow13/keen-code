package tools

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mochow13/keen-code/internal/filesystem"
)

const (
	bashTimeout             = 300 * time.Second
	maxInlineOutputSize     = 32 * 1024
	outputPreviewHeadSize   = 4 * 1024
	outputPreviewTailSize   = 24 * 1024
	truncatedOutputFileMode = 0600
)

type BashTool struct {
	guard               *filesystem.Guard
	permissionRequester PermissionRequester
}

func NewBashTool(guard *filesystem.Guard, permissionRequester PermissionRequester) *BashTool {
	return &BashTool{
		guard:               guard,
		permissionRequester: permissionRequester,
	}
}

func (t *BashTool) Name() string {
	return BashToolName
}

func (t *BashTool) Description() string {
	return `Execute a bash command in the working directory. Use this through the tool API whenever you say you will run, execute, test, build, install, or invoke a shell command. Do not merely describe command execution in assistant text.

Use it for tests, builds, git, installing dependencies, and other shell-native work. For files, prefer read_file, grep, glob, edit_file, and write_file. A short read-only command is fine for a summary those tools cannot give, such as a line count or a jq or python query over a large data file.

isDangerous (always prompts the user):
- Set true for destructive, irreversible, or secret-exposing commands: permanently deleting files or data, discarding history or changes (git reset --hard, force push), irreversible system or configuration changes, killing processes that could lose data, or printing environment variables, credentials, tokens, or keys.
- Leave false for recoverable work: project-local edits, git add or commit, lint, tests, builds, running the project, installing dependencies.
- When unsure, set true.

- Commands time out after 300 seconds. Quote paths that may contain spaces.
- Prefer single commands. Run independent commands as parallel tool calls instead of chaining with &&.
- Output over 32 KB per stream is truncated to its first 4 KB and last 24 KB, and the full stream is saved to stdout_file or stderr_file. Stderr is returned only on a non-zero exit.
- Keep output small: filter with grep, head, tail, or quieter flags instead of dumping large output.
- If truncated is true, do not rerun the same broad command. Narrow it, or grep the saved file.`
}

func (t *BashTool) InputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command": map[string]any{
				"type":        "string",
				"description": "The bash command to execute. Quote paths with spaces. Prefer simple single commands over long chains.",
			},
			"isDangerous": map[string]any{
				"type":        "boolean",
				"description": "Whether the command requires user permission for destructive, irreversible, or secret-exposing actions.",
			},
			"summary": map[string]any{
				"type":        "string",
				"description": "A brief 5-10 word description of what the command does",
			},
		},
		"required":             []string{"command"},
		"additionalProperties": false,
	}
}

func (t *BashTool) ValidateInput(_ context.Context, input any) error {
	params, ok := input.(map[string]any)
	if !ok {
		return fmt.Errorf("invalid input: expected map[string]any, got %T", input)
	}
	command, ok := params["command"].(string)
	if !ok || command == "" {
		if _, exists := params["command"]; !exists {
			return missingRequiredParameter(BashToolName, "command", `{"command":"<shell command>"}`, "Provide the exact command to execute; include isDangerous when it may modify files or system state")
		}
		return fmt.Errorf("invalid input: command must be a non-empty string")
	}
	return nil
}

func (t *BashTool) Execute(ctx context.Context, input any) (any, error) {
	params := input.(map[string]any)
	command := params["command"].(string)

	isDangerous := false
	if isDangerousValue, exists := params["isDangerous"]; exists {
		if isDangerousBool, ok := isDangerousValue.(bool); ok {
			isDangerous = isDangerousBool
		}
	}

	summary := ""
	if summaryValue, exists := params["summary"]; exists {
		if summaryStr, ok := summaryValue.(string); ok {
			summary = summaryStr
		}
	}

	permission := t.guard.CheckPath(".", "read")

	switch permission {
	case filesystem.PermissionDenied:
		return nil, fmt.Errorf("permission denied by policy")
	case filesystem.PermissionPending:
		if t.permissionRequester == nil {
			return nil, fmt.Errorf("permission denied: user approval required but not available")
		}
		resolvedPath, _ := t.guard.ResolvePath(".")
		allowed, err := t.permissionRequester.RequestPermission(ctx, t.Name(), ".", resolvedPath, false)
		if err != nil {
			return nil, fmt.Errorf("permission request failed: %w", err)
		}
		if !allowed {
			return nil, fmt.Errorf("permission denied by user: bash execution rejected")
		}
	}

	if isDangerous || IsDangerousCommand(command) {
		if t.permissionRequester == nil {
			return nil, fmt.Errorf("permission denied: user approval required for dangerous command but not available")
		}
		allowed, err := t.permissionRequester.RequestPermission(ctx, t.Name(), command, "", true)
		if err != nil {
			return nil, fmt.Errorf("permission request failed: %w", err)
		}
		if !allowed {
			return nil, fmt.Errorf("permission denied by user: dangerous command execution rejected")
		}
	}

	return t.executeCommand(ctx, command, summary)
}

func (t *BashTool) executeCommand(ctx context.Context, command, summary string) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, bashTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "bash", "-c", command)

	stdout, err := cmd.Output()

	exitCode := 0
	var stderr []byte

	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("command timed out after %v", bashTimeout)
		}
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
			stderr = exitErr.Stderr
		} else {
			return nil, fmt.Errorf("command execution failed: %w", err)
		}
	}

	stdoutResult, err := summarizeCommandOutput("stdout", stdout)
	if err != nil {
		return nil, err
	}
	stderrResult, err := summarizeCommandOutput("stderr", stderr)
	if err != nil {
		return nil, err
	}

	result := map[string]any{
		"exit_code": exitCode,
		"stdout":    stdoutResult.content,
		"truncated": stdoutResult.truncated || stderrResult.truncated,
	}
	if stderrResult.content != "" {
		result["stderr"] = stderrResult.content
	}
	if stdoutResult.file != "" {
		result["stdout_file"] = stdoutResult.file
	}
	if stderrResult.file != "" {
		result["stderr_file"] = stderrResult.file
	}

	return result, nil
}

type commandOutputSummary struct {
	content   string
	file      string
	truncated bool
}

func summarizeCommandOutput(stream string, data []byte) (commandOutputSummary, error) {
	if len(data) <= maxInlineOutputSize {
		return commandOutputSummary{content: string(data)}, nil
	}

	file, err := writeCommandOutputFile(stream, data)
	if err != nil {
		return commandOutputSummary{}, err
	}

	// Keep most of the preview from the end, where failures and summaries usually are.
	head := previewHead(data, outputPreviewHeadSize)
	tail := previewTail(data[head:], outputPreviewTailSize)
	omitted := data[head : len(data)-tail]

	content := fmt.Sprintf(
		"%s\n\n... (%d lines, %d bytes omitted; full %s saved to %s) ...\n\n%s",
		strings.TrimSuffix(string(data[:head]), "\n"),
		bytes.Count(omitted, []byte("\n")),
		len(omitted),
		stream,
		file,
		string(data[len(data)-tail:]),
	)

	return commandOutputSummary{
		content:   content,
		file:      file,
		truncated: true,
	}, nil
}

// previewHead returns the length of the longest prefix within limit that ends on
// a line boundary, or on a rune boundary when the first line is longer than limit.
func previewHead(data []byte, limit int) int {
	if len(data) <= limit {
		return len(data)
	}
	if i := bytes.LastIndexByte(data[:limit], '\n'); i >= 0 {
		return i + 1
	}
	n := limit
	for n > 0 && !utf8.RuneStart(data[n]) {
		n--
	}
	return n
}

// previewTail returns the length of the longest suffix within limit that starts
// on a line boundary, or on a rune boundary when the last line is longer than limit.
func previewTail(data []byte, limit int) int {
	if len(data) <= limit {
		return len(data)
	}
	start := len(data) - limit
	if i := bytes.IndexByte(data[start:], '\n'); i >= 0 && start+i+1 < len(data) {
		return len(data) - (start + i + 1)
	}
	for start < len(data) && !utf8.RuneStart(data[start]) {
		start++
	}
	return len(data) - start
}

func writeCommandOutputFile(stream string, data []byte) (string, error) {
	dir, err := filesystem.KeenBashOutputDir()
	if err != nil {
		return "", fmt.Errorf("failed to resolve bash output directory: %w", err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", fmt.Errorf("failed to create bash output directory %q: %w", dir, err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return "", fmt.Errorf("failed to secure bash output directory %q: %w", dir, err)
	}

	file, err := os.CreateTemp(dir, "keen-bash-*"+"."+stream)
	if err != nil {
		return "", fmt.Errorf("failed to create %s output file: %w", stream, err)
	}
	path := file.Name()
	defer file.Close()

	if err := file.Chmod(truncatedOutputFileMode); err != nil {
		return "", fmt.Errorf("failed to secure %s output file %q: %w", stream, path, err)
	}
	if _, err := file.Write(data); err != nil {
		return "", fmt.Errorf("failed to write %s output file %q: %w", stream, path, err)
	}
	return path, nil
}
