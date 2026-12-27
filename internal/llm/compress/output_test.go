package compress

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mochow13/keen-code/internal/tools"
)

func TestForLLM_ReadFileReturnsPlainText(t *testing.T) {
	tests := []struct {
		name   string
		output map[string]any
		want   string
	}{
		{
			name:   "whole file",
			output: map[string]any{"content": "1|package main", "offset": 1, "lines_read": 1, "total_lines": 1, "truncated": false},
			want:   "1|package main",
		},
		{
			name:   "truncated",
			output: map[string]any{"content": "1|a\n2|b", "offset": 1, "lines_read": 2, "total_lines": 9, "truncated": true, "next_offset": 3},
			want:   "1|a\n2|b\n\n[Showing lines 1-2 of 9. Use offset=3 to continue, or grep for the specific content you need.]",
		},
		{
			name:   "range at end",
			output: map[string]any{"content": "8|a\n9|b", "offset": 8, "lines_read": 2, "total_lines": 9, "truncated": false},
			want:   "8|a\n9|b\n\n[Showing lines 8-9 of 9.]",
		},
		{
			name:   "empty file",
			output: map[string]any{"content": "", "offset": 1, "lines_read": 0, "total_lines": 0, "truncated": false},
			want:   "(empty file)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ForLLM(tools.ReadFileToolName, tt.output); got != tt.want {
				t.Fatalf("ForLLM() = %#v, want %q", got, tt.want)
			}
		})
	}
}

func TestForLLM_ReadFileDoesNotModifyOriginal(t *testing.T) {
	original := map[string]any{"content": "1|package main", "offset": 1, "bytes_read": 18, "lines_read": 1, "total_lines": 2, "truncated": true}
	_ = ForLLM(tools.ReadFileToolName, original)
	if original["bytes_read"] != 18 || original["lines_read"] != 1 || len(original) != 6 {
		t.Fatalf("original was modified: %#v", original)
	}
}

func TestForLLM_FileListsArePlainText(t *testing.T) {
	tests := []struct {
		name   string
		tool   string
		output map[string]any
		want   string
	}{
		{
			name:   "glob shared directory",
			tool:   tools.GlobToolName,
			output: map[string]any{"files": []string{"/repo/internal/llm/openai.go", "/repo/internal/llm/genkit.go"}},
			want:   "Paths under /repo/internal/llm/\nopenai.go\ngenkit.go",
		},
		{
			name:   "glob without shared directory",
			tool:   tools.GlobToolName,
			output: map[string]any{"files": []string{"one.go", "two.go"}},
			want:   "one.go\ntwo.go",
		},
		{
			name:   "glob empty",
			tool:   tools.GlobToolName,
			output: map[string]any{"files": []string{}},
			want:   "No files found.",
		},
		{
			name:   "grep file mode",
			tool:   tools.GrepToolName,
			output: map[string]any{"files": []string{"/repo/a.go", "/repo/b/c.go"}},
			want:   "Paths under /repo/\na.go\nb/c.go",
		},
		{
			name:   "grep file mode empty",
			tool:   tools.GrepToolName,
			output: map[string]any{"files": []string{}},
			want:   "No matching files.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ForLLM(tt.tool, tt.output); got != tt.want {
				t.Fatalf("ForLLM() = %#v, want %q", got, tt.want)
			}
		})
	}
}

func TestForLLM_GrepMatchesAreGroupedPlainText(t *testing.T) {
	long := strings.Repeat("x", maxMatchLineLength+10)
	got := ForLLM(tools.GrepToolName, map[string]any{
		"matches": []map[string]any{
			{"file": "/repo/internal/llm/openai.go", "line_number": 10, "line": "first"},
			{"file": "/repo/internal/llm/openai.go", "line_number": 20, "line": `say "hi"`},
			{"file": "/repo/internal/llm/genkit.go", "line_number": 30, "line": long},
		},
	})
	want := "Paths under /repo/internal/llm/\nopenai.go\n10|first\n20|say \"hi\"\n\ngenkit.go\n30|" +
		strings.Repeat("x", maxMatchLineLength) + "... (line truncated)"
	if got != want {
		t.Fatalf("ForLLM() = %q, want %q", got, want)
	}
	if got := ForLLM(tools.GrepToolName, map[string]any{"matches": []map[string]any{}}); got != "No matches." {
		t.Fatalf("empty grep = %#v", got)
	}
}

func TestForLLM_BashIsPlainText(t *testing.T) {
	tests := []struct {
		name   string
		output map[string]any
		want   string
	}{
		{
			name:   "stdout",
			output: map[string]any{"exit_code": 0, "stdout": "PASS\nok  pkg 0.1s\n", "truncated": false},
			want:   "exit_code: 0\nPASS\nok  pkg 0.1s",
		},
		{
			name:   "success with stderr",
			output: map[string]any{"exit_code": 0, "stdout": "", "stderr": "Ran 6 tests\nOK\n", "truncated": false},
			want:   "exit_code: 0\nstderr:\nRan 6 tests\nOK",
		},
		{
			name:   "failure with stderr",
			output: map[string]any{"exit_code": 1, "stdout": "", "stderr": "boom\n", "truncated": false},
			want:   "exit_code: 1\nstderr:\nboom",
		},
		{
			name:   "no output",
			output: map[string]any{"exit_code": 0, "stdout": "", "truncated": false},
			want:   "exit_code: 0\n(no output)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ForLLM(tools.BashToolName, tt.output); got != tt.want {
				t.Fatalf("ForLLM() = %#v, want %q", got, tt.want)
			}
		})
	}
}

func TestForLLM_UnexpectedShapesPassThrough(t *testing.T) {
	original := map[string]any{"unexpected": true}
	for _, tool := range []string{tools.GlobToolName, tools.GrepToolName, tools.BashToolName} {
		if got := ForLLM(tool, original); !reflect.DeepEqual(got, original) {
			t.Fatalf("%s: ForLLM() = %#v, want passthrough", tool, got)
		}
	}
}

func TestForLLM_TruncatedResultsSayHowToNarrow(t *testing.T) {
	glob := ForLLM(tools.GlobToolName, map[string]any{"files": []string{"a.go", "b.go"}, "truncated": true})
	if glob != "a.go\nb.go\n\n[Showing the first 2 files. Narrow the pattern or path to see the rest.]" {
		t.Fatalf("glob = %q", glob)
	}

	var matches []map[string]any
	for i := 1; i <= 100; i++ {
		matches = append(matches, map[string]any{"file": "a.go", "line_number": i, "line": strings.Repeat("x", maxMatchLineLength)})
	}
	grep := ForLLM(tools.GrepToolName, map[string]any{"matches": matches}).(string)
	body, note, ok := strings.Cut(grep, "\n\n[Showing the first ")
	if !ok || len(body) > maxMatchTextBytes || !strings.HasSuffix(note, " matches. Narrow pattern, path, or include to see the rest.]") {
		t.Fatalf("grep over the byte budget must stop with a note, got %d bytes ending %q", len(grep), grep[len(grep)-100:])
	}
}

func TestForLLM_FetchedResultsArePlainText(t *testing.T) {
	tests := []struct {
		tool   string
		output map[string]any
		want   string
	}{
		{tools.WebFetchToolName, map[string]any{"status_code": 200, "content": `# Title "quoted"`}, `# Title "quoted"`},
		{tools.WebFetchToolName, map[string]any{"status_code": 404, "content": "Not Found"}, "HTTP status 404\n\nNot Found"},
		{tools.CallMCPToolName, map[string]any{"content": "result", "cached_at": "2026-12-26T10:00:00Z"}, "result\n\n[Cached result from 2026-12-26T10:00:00Z.]"},
		{tools.CallMCPToolName, map[string]any{"content": ""}, "(empty result)"},
	}
	for _, tt := range tests {
		if got := ForLLM(tt.tool, tt.output); got != tt.want {
			t.Fatalf("%s: ForLLM() = %#v, want %q", tt.tool, got, tt.want)
		}
	}
}
