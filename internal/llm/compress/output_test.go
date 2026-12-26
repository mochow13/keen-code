package compress

import (
	"reflect"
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
			output: map[string]any{"content": "1:abc|package main", "offset": 1, "lines_read": 1, "total_lines": 1, "truncated": false},
			want:   "1:abc|package main",
		},
		{
			name:   "truncated",
			output: map[string]any{"content": "1:abc|a\n2:def|b", "offset": 1, "lines_read": 2, "total_lines": 9, "truncated": true, "next_offset": 3},
			want:   "1:abc|a\n2:def|b\n\n[Showing lines 1-2 of 9. Use offset=3 to continue, or grep for the specific content you need.]",
		},
		{
			name:   "range at end",
			output: map[string]any{"content": "8:abc|a\n9:def|b", "offset": 8, "lines_read": 2, "total_lines": 9, "truncated": false},
			want:   "8:abc|a\n9:def|b\n\n[Showing lines 8-9 of 9.]",
		},
		{
			name:   "decoded session numbers",
			output: map[string]any{"content": "5:abc|a", "offset": float64(5), "lines_read": float64(1), "total_lines": float64(9), "truncated": true},
			want:   "5:abc|a\n\n[Showing lines 5-5 of 9. Use offset=6 to continue, or grep for the specific content you need.]",
		},
		{
			name:   "missing offset falls back to first anchor",
			output: map[string]any{"content": "4:abc|a\n5:def|b", "total_lines": 5, "truncated": false},
			want:   "4:abc|a\n5:def|b\n\n[Showing lines 4-5 of 5.]",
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
	original := map[string]any{"content": "1:abc|package main", "offset": 1, "bytes_read": 18, "lines_read": 1, "total_lines": 2, "truncated": true}
	_ = ForLLM(tools.ReadFileToolName, original)
	if original["bytes_read"] != 18 || original["lines_read"] != 1 || len(original) != 6 {
		t.Fatalf("original was modified: %#v", original)
	}
}

func TestForLLM_CompactsGlobFiles(t *testing.T) {
	got := ForLLM(tools.GlobToolName, map[string]any{
		"files": []string{"internal/llm/openai.go", "internal/llm/genkit.go"},
	})
	want := map[string]any{
		"common_prefix": "internal/llm/",
		"files":         []string{"openai.go", "genkit.go"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ForLLM() = %#v, want %#v", got, want)
	}
}

func TestForLLM_CompactsGrepMatchesByFile(t *testing.T) {
	got := ForLLM(tools.GrepToolName, map[string]any{
		"matches": []map[string]any{
			{"file": "internal/llm/openai.go", "line_number": 10, "line": "first", "line_hash": "aaa"},
			{"file": "internal/llm/openai.go", "line_number": 20, "line": "second", "line_hash": "bbb"},
			{"file": "internal/llm/genkit.go", "line_number": 30, "line": "third", "line_hash": "ccc"},
		},
	})
	want := map[string]any{
		"common_prefix": "internal/llm/",
		"matches": map[string][]map[string]any{
			"openai.go": {
				{"line_number": 10, "line": "first", "line_hash": "aaa"},
				{"line_number": 20, "line": "second", "line_hash": "bbb"},
			},
			"genkit.go": {
				{"line_number": 30, "line": "third", "line_hash": "ccc"},
			},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ForLLM() = %#v, want %#v", got, want)
	}
}

func TestForLLM_LeavesPathsWithoutSharedDirectoryUnchanged(t *testing.T) {
	original := map[string]any{"files": []string{"one.go", "two.go"}}
	if got := ForLLM(tools.GlobToolName, original); !reflect.DeepEqual(got, original) {
		t.Fatalf("ForLLM() = %#v, want %#v", got, original)
	}
}
