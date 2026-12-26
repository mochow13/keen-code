package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mochow13/keen-code/internal/filesystem"
)

type mockGrepPermissionRequester struct {
	allow bool
}

func (m *mockGrepPermissionRequester) RequestPermission(ctx context.Context, toolName, path, resolvedPath string, isDangerous bool) (bool, error) {
	return m.allow, nil
}

func TestGrepTool_Name(t *testing.T) {
	guard := filesystem.NewGuard("/tmp", nil)
	tool := NewGrepTool(guard, nil)

	if got := tool.Name(); got != "grep" {
		t.Errorf("Name() = %q, want %q", got, "grep")
	}
}

func TestGrepTool_Description(t *testing.T) {
	guard := filesystem.NewGuard("/tmp", nil)
	tool := NewGrepTool(guard, nil)

	if got := tool.Description(); got == "" {
		t.Error("Description() should not be empty")
	}
}

func TestGrepTool_InputSchema(t *testing.T) {
	guard := filesystem.NewGuard("/tmp", nil)
	tool := NewGrepTool(guard, nil)

	schema := tool.InputSchema()
	if schema == nil {
		t.Fatal("InputSchema() returned nil")
	}

	if schema["type"] != "object" {
		t.Errorf("schema[type] = %v, want 'object'", schema["type"])
	}

	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatal("schema[properties] should be map[string]any")
	}

	if _, ok := properties["pattern"]; !ok {
		t.Error("schema should have 'pattern' property")
	}

	if _, ok := properties["path"]; !ok {
		t.Error("schema should have 'path' property")
	}

	if _, ok := properties["include"]; !ok {
		t.Error("schema should have 'include' property")
	}

	if _, ok := properties["output_mode"]; !ok {
		t.Error("schema should have 'output_mode' property")
	}

	required, ok := schema["required"].([]string)
	if !ok || len(required) != 1 || required[0] != "pattern" {
		t.Error("schema[required] should be ['pattern']")
	}
}

func TestGrepTool_ValidateInput_InvalidInput(t *testing.T) {
	tmpDir := t.TempDir()
	guard := filesystem.NewGuard(tmpDir, nil)
	tool := NewGrepTool(guard, nil)
	ctx := context.Background()

	tests := []struct {
		name  string
		input any
	}{
		{
			name:  "nil input",
			input: nil,
		},
		{
			name:  "string input",
			input: "not a map",
		},
		{
			name:  "missing pattern",
			input: map[string]any{},
		},
		{
			name:  "empty pattern",
			input: map[string]any{"pattern": ""},
		},
		{
			name:  "non-string pattern",
			input: map[string]any{"pattern": 123},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tool.ValidateInput(ctx, tt.input)
			if err == nil {
				t.Error("ValidateInput() should return error for invalid input")
			}
		})
	}
}

func TestGrepTool_ValidateInput_InvalidPattern(t *testing.T) {
	tmpDir := t.TempDir()
	guard := filesystem.NewGuard(tmpDir, nil)
	tool := NewGrepTool(guard, nil)
	ctx := context.Background()

	input := map[string]any{"pattern": "[invalid("}
	err := tool.ValidateInput(ctx, input)
	if err == nil {
		t.Error("ValidateInput() should return error for invalid regex")
	}
}

func TestGrepTool_ValidateInput_InvalidOutputMode(t *testing.T) {
	tmpDir := t.TempDir()
	guard := filesystem.NewGuard(tmpDir, nil)
	tool := NewGrepTool(guard, nil)
	ctx := context.Background()

	input := map[string]any{
		"pattern":     "test",
		"output_mode": "invalid",
	}
	err := tool.ValidateInput(ctx, input)
	if err == nil {
		t.Error("ValidateInput() should return error for invalid output_mode")
	}
}

func TestGrepTool_Execute_ContentMode(t *testing.T) {
	tmpDir := t.TempDir()
	guard := filesystem.NewGuard(tmpDir, nil)
	tool := NewGrepTool(guard, nil)
	ctx := context.Background()

	content := "line one\nfunc Test() {}\nline three\nfunc Another() {}\n"
	err := os.WriteFile(filepath.Join(tmpDir, "test.go"), []byte(content), 0644)
	if err != nil {
		t.Fatal(err)
	}

	input := map[string]any{
		"pattern":     "^func",
		"output_mode": "content",
	}
	result, err := tool.Execute(ctx, input)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	resultMap, ok := result.(map[string]any)
	if !ok {
		t.Fatal("result should be map[string]any")
	}

	matches, ok := resultMap["matches"].([]map[string]any)
	if !ok {
		t.Fatal("matches should be []map[string]any")
	}
	if len(matches) != 2 {
		t.Errorf("expected 2 matches, got %#v", resultMap)
	}
}

func TestGrepTool_Execute_ContentMode_LineHash(t *testing.T) {
	tmpDir := t.TempDir()
	guard := filesystem.NewGuard(tmpDir, nil)
	tool := NewGrepTool(guard, nil)
	ctx := context.Background()

	content := "line one\nfunc Test() {}\nline three\nfunc Another() {}\n"
	err := os.WriteFile(filepath.Join(tmpDir, "test.go"), []byte(content), 0644)
	if err != nil {
		t.Fatal(err)
	}

	input := map[string]any{
		"pattern":     "^func",
		"output_mode": "content",
	}
	result, err := tool.Execute(ctx, input)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	resultMap, ok := result.(map[string]any)
	if !ok {
		t.Fatal("result should be map[string]any")
	}

	matches, ok := resultMap["matches"].([]map[string]any)
	if !ok {
		t.Fatal("matches should be []map[string]any")
	}

	if len(matches) != 2 {
		t.Fatalf("len(matches) = %d, want 2", len(matches))
	}

	wantLineNumbers := []int{2, 4}
	for i, m := range matches {
		if m["line_number"] != wantLineNumbers[i] {
			t.Errorf("match %d line_number = %v, want %d", i, m["line_number"], wantLineNumbers[i])
		}
		line, ok := m["line"].(string)
		if !ok {
			t.Fatalf("match %d line should be string", i)
		}
		wantHash := computeLineHash([]byte(line))
		if m["line_hash"] != wantHash {
			t.Errorf("match %d line_hash = %v, want %q", i, m["line_hash"], wantHash)
		}
		if h, ok := m["line_hash"].(string); !ok || len(h) != 3 {
			t.Errorf("match %d line_hash should be a 3-character string, got %v", i, m["line_hash"])
		}
	}
}

func TestGrepTool_Execute_ContentMode_RepeatedLines(t *testing.T) {
	tmpDir := t.TempDir()
	guard := filesystem.NewGuard(tmpDir, nil)
	tool := NewGrepTool(guard, nil)
	ctx := context.Background()

	content := "return nil\nreturn nil\nreturn nil\n"
	err := os.WriteFile(filepath.Join(tmpDir, "test.go"), []byte(content), 0644)
	if err != nil {
		t.Fatal(err)
	}

	input := map[string]any{
		"pattern":     "return nil",
		"output_mode": "content",
	}
	result, err := tool.Execute(ctx, input)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	resultMap, ok := result.(map[string]any)
	if !ok {
		t.Fatal("result should be map[string]any")
	}

	matches, ok := resultMap["matches"].([]map[string]any)
	if !ok {
		t.Fatal("matches should be []map[string]any")
	}

	if len(matches) != 3 {
		t.Fatalf("len(matches) = %d, want 3", len(matches))
	}

	sharedHash := computeLineHash([]byte("return nil"))
	for i, m := range matches {
		if m["line_number"] != i+1 {
			t.Errorf("match %d line_number = %v, want %d", i, m["line_number"], i+1)
		}
		if m["line_hash"] != sharedHash {
			t.Errorf("match %d line_hash = %v, want %q (shared)", i, m["line_hash"], sharedHash)
		}
	}
}

func TestGrepTool_Execute_ContentMode_CRLFLineHash(t *testing.T) {
	tmpDir := t.TempDir()
	guard := filesystem.NewGuard(tmpDir, nil)
	tool := NewGrepTool(guard, nil)
	ctx := context.Background()

	content := "line one\r\nfunc Test() {}\r\nline three\r\n"
	err := os.WriteFile(filepath.Join(tmpDir, "test.go"), []byte(content), 0644)
	if err != nil {
		t.Fatal(err)
	}

	input := map[string]any{
		"pattern":     "^func",
		"output_mode": "content",
	}
	result, err := tool.Execute(ctx, input)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	resultMap, ok := result.(map[string]any)
	if !ok {
		t.Fatal("result should be map[string]any")
	}

	matches, ok := resultMap["matches"].([]map[string]any)
	if !ok {
		t.Fatal("matches should be []map[string]any")
	}

	if len(matches) != 1 {
		t.Fatalf("len(matches) = %d, want 1", len(matches))
	}

	// The scanner strips the CRLF delimiter, so the hash must match the
	// hash over the line content without the trailing carriage return,
	// consistent with splitRawLines used by read_file and edit_file.
	line := "func Test() {}"
	wantHash := computeLineHash([]byte(line))
	if matches[0]["line"] != line {
		t.Errorf("line = %q, want %q", matches[0]["line"], line)
	}
	if matches[0]["line_hash"] != wantHash {
		t.Errorf("line_hash = %v, want %q", matches[0]["line_hash"], wantHash)
	}
}

func TestGrepTool_Execute_FileMode(t *testing.T) {
	tmpDir := t.TempDir()
	guard := filesystem.NewGuard(tmpDir, nil)
	tool := NewGrepTool(guard, nil)
	ctx := context.Background()

	err := os.WriteFile(filepath.Join(tmpDir, "a.go"), []byte("func A() {}"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(filepath.Join(tmpDir, "b.go"), []byte("func B() {}"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(filepath.Join(tmpDir, "c.txt"), []byte("not matching"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	input := map[string]any{
		"pattern":     "func",
		"output_mode": "file",
	}
	result, err := tool.Execute(ctx, input)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	resultMap, ok := result.(map[string]any)
	if !ok {
		t.Fatal("result should be map[string]any")
	}

	files, ok := resultMap["files"].([]string)
	if !ok {
		t.Fatal("files should be []string")
	}
	if len(files) != 2 {
		t.Errorf("expected 2 files, got %#v", resultMap)
	}
}

func TestGrepTool_Execute_DefaultContentMode(t *testing.T) {
	tmpDir := t.TempDir()
	guard := filesystem.NewGuard(tmpDir, nil)
	tool := NewGrepTool(guard, nil)
	ctx := context.Background()

	err := os.WriteFile(filepath.Join(tmpDir, "test.txt"), []byte("match here"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	input := map[string]any{
		"pattern": "match",
	}
	result, err := tool.Execute(ctx, input)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	resultMap, ok := result.(map[string]any)
	if !ok {
		t.Fatal("result should be map[string]any")
	}

	matches, ok := resultMap["matches"].([]map[string]any)
	if !ok {
		t.Fatal("matches should be []map[string]any")
	}

	if len(matches) != 1 {
		t.Errorf("len(matches) = %d, want 1", len(matches))
	}
}

func TestGrepTool_Execute_IncludeFilter(t *testing.T) {
	tmpDir := t.TempDir()
	guard := filesystem.NewGuard(tmpDir, nil)
	tool := NewGrepTool(guard, nil)
	ctx := context.Background()

	err := os.WriteFile(filepath.Join(tmpDir, "a.go"), []byte("test content"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(filepath.Join(tmpDir, "b.txt"), []byte("test content"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	input := map[string]any{
		"pattern": "test",
		"include": "*.go",
	}
	result, err := tool.Execute(ctx, input)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	resultMap, ok := result.(map[string]any)
	if !ok {
		t.Fatal("result should be map[string]any")
	}

	matches, ok := resultMap["matches"].([]map[string]any)
	if !ok {
		t.Fatal("matches should be []map[string]any")
	}

	if len(matches) != 1 {
		t.Errorf("len(matches) = %d, want 1", len(matches))
	}

	if matches[0]["file"] != filepath.Join(tmpDir, "a.go") {
		t.Errorf("matched wrong file: %v", matches[0]["file"])
	}
}

func TestGrepTool_Execute_RecursiveSearch(t *testing.T) {
	tmpDir := t.TempDir()
	guard := filesystem.NewGuard(tmpDir, nil)
	tool := NewGrepTool(guard, nil)
	ctx := context.Background()

	subDir := filepath.Join(tmpDir, "subdir")
	err := os.MkdirAll(subDir, 0755)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(filepath.Join(tmpDir, "root.go"), []byte("func Root() {}"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(filepath.Join(subDir, "nested.go"), []byte("func Nested() {}"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	input := map[string]any{
		"pattern":     "func",
		"output_mode": "file",
	}
	result, err := tool.Execute(ctx, input)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	resultMap, ok := result.(map[string]any)
	if !ok {
		t.Fatal("result should be map[string]any")
	}

	files, ok := resultMap["files"].([]string)
	if !ok {
		t.Fatal("files should be []string")
	}

	if len(files) != 2 {
		t.Errorf("len(files) = %d, want 2", len(files))
	}
}

func TestGrepTool_Execute_NoMatches(t *testing.T) {
	tmpDir := t.TempDir()
	guard := filesystem.NewGuard(tmpDir, nil)
	tool := NewGrepTool(guard, nil)
	ctx := context.Background()

	err := os.WriteFile(filepath.Join(tmpDir, "test.txt"), []byte("no matching content"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	input := map[string]any{
		"pattern": "xyznotfound",
	}
	result, err := tool.Execute(ctx, input)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	resultMap, ok := result.(map[string]any)
	if !ok {
		t.Fatal("result should be map[string]any")
	}

	matches, ok := resultMap["matches"].([]map[string]any)
	if !ok {
		t.Fatal("matches should be []map[string]any")
	}

	if len(matches) != 0 {
		t.Errorf("len(matches) = %d, want 0", len(matches))
	}

}

func TestGrepTool_Execute_BinaryFileSkipped(t *testing.T) {
	tmpDir := t.TempDir()
	guard := filesystem.NewGuard(tmpDir, nil)
	tool := NewGrepTool(guard, nil)
	ctx := context.Background()

	binaryContent := []byte{0x00, 0x01, 0x02, 0x03}
	err := os.WriteFile(filepath.Join(tmpDir, "binary.bin"), binaryContent, 0644)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(filepath.Join(tmpDir, "text.txt"), []byte("test content"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	input := map[string]any{
		"pattern": "test",
	}
	result, err := tool.Execute(ctx, input)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	resultMap, ok := result.(map[string]any)
	if !ok {
		t.Fatal("result should be map[string]any")
	}

	matches, ok := resultMap["matches"].([]map[string]any)
	if !ok {
		t.Fatal("matches should be []map[string]any")
	}

	if len(matches) != 1 {
		t.Errorf("len(matches) = %d, want 1", len(matches))
	}

	if matches[0]["file"] != filepath.Join(tmpDir, "text.txt") {
		t.Errorf("matched wrong file: %v", matches[0]["file"])
	}
}

func TestGrepTool_Execute_PendingSearch_Allow(t *testing.T) {
	tmpDir := t.TempDir()
	parentDir := filepath.Dir(tmpDir)
	guard := filesystem.NewGuard(tmpDir, nil)
	requester := &mockGrepPermissionRequester{allow: true}
	tool := NewGrepTool(guard, requester)
	ctx := context.Background()

	testDir := filepath.Join(parentDir, "outside")
	err := os.MkdirAll(testDir, 0755)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(filepath.Join(testDir, "test.txt"), []byte("test content"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	relPath, err := filepath.Rel(tmpDir, testDir)
	if err != nil {
		t.Fatal(err)
	}

	input := map[string]any{
		"pattern": "test",
		"path":    relPath,
	}
	result, err := tool.Execute(ctx, input)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	resultMap, ok := result.(map[string]any)
	if !ok {
		t.Fatal("result should be map[string]any")
	}

	if matches, ok := resultMap["matches"].([]map[string]any); !ok || len(matches) != 1 {
		t.Errorf("matches = %#v, want one match", resultMap["matches"])
	}
}

func TestGrepTool_Execute_PendingSearch_Deny(t *testing.T) {
	tmpDir := t.TempDir()
	parentDir := filepath.Dir(tmpDir)
	guard := filesystem.NewGuard(tmpDir, nil)
	requester := &mockGrepPermissionRequester{allow: false}
	tool := NewGrepTool(guard, requester)
	ctx := context.Background()

	testDir := filepath.Join(parentDir, "outside")
	err := os.MkdirAll(testDir, 0755)
	if err != nil {
		t.Fatal(err)
	}

	relPath, err := filepath.Rel(tmpDir, testDir)
	if err != nil {
		t.Fatal(err)
	}

	input := map[string]any{
		"pattern": "test",
		"path":    relPath,
	}
	_, err = tool.Execute(ctx, input)
	if err == nil {
		t.Error("Execute() should return error when permission denied")
	}
}

func TestGrepTool_Execute_BlockedPath(t *testing.T) {
	tmpDir := t.TempDir()
	guard := filesystem.NewGuard(tmpDir, nil)
	tool := NewGrepTool(guard, nil)
	ctx := context.Background()

	input := map[string]any{
		"pattern": "test",
		"path":    "/etc",
	}
	_, err := tool.Execute(ctx, input)
	if err == nil {
		t.Error("Execute() should return error for blocked path")
	}
}

func TestGrepTool_Execute_TruncatesAtMatchLimit(t *testing.T) {
	tmpDir := t.TempDir()
	tool := NewGrepTool(filesystem.NewGuard(tmpDir, nil), nil)
	if err := os.WriteFile(filepath.Join(tmpDir, "many.txt"), []byte(strings.Repeat("match\n", maxMatchLimit+5)), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := tool.Execute(context.Background(), map[string]any{"pattern": "match"})
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	output := result.(map[string]any)
	if matches := output["matches"].([]map[string]any); len(matches) != maxMatchLimit || output["truncated"] != true {
		t.Fatalf("got %d matches, truncated %v; want the first %d and truncated", len(matches), output["truncated"], maxMatchLimit)
	}
}

func TestGrepTool_Execute_RelativePath(t *testing.T) {
	tmpDir := t.TempDir()
	subDir := filepath.Join(tmpDir, "subdir")
	err := os.MkdirAll(subDir, 0755)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(filepath.Join(subDir, "test.txt"), []byte("test content"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	guard := filesystem.NewGuard(tmpDir, nil)
	tool := NewGrepTool(guard, nil)
	ctx := context.Background()

	input := map[string]any{
		"pattern": "test",
		"path":    "subdir",
	}
	result, err := tool.Execute(ctx, input)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	resultMap, ok := result.(map[string]any)
	if !ok {
		t.Fatal("result should be map[string]any")
	}

	matches, ok := resultMap["matches"].([]map[string]any)
	if !ok {
		t.Fatal("matches should be []map[string]any")
	}

	if len(matches) != 1 {
		t.Errorf("len(matches) = %d, want 1", len(matches))
	}

	if matches[0]["file"] != filepath.Join(subDir, "test.txt") {
		t.Errorf("matched wrong file: %v", matches[0]["file"])
	}
}

func TestGrepTool_ValidateInput_InvalidIncludeGlob(t *testing.T) {
	tmpDir := t.TempDir()
	guard := filesystem.NewGuard(tmpDir, nil)
	tool := NewGrepTool(guard, nil)
	ctx := context.Background()

	input := map[string]any{
		"pattern": "test",
		"include": "[invalid(",
	}
	err := tool.ValidateInput(ctx, input)
	if err == nil {
		t.Error("ValidateInput() should return error for invalid include glob")
	}
}

func TestGrepTool_Execute_LargeFileSkipped(t *testing.T) {
	tmpDir := t.TempDir()
	guard := filesystem.NewGuard(tmpDir, nil)
	tool := NewGrepTool(guard, nil)
	ctx := context.Background()

	largeContent := make([]byte, maxFileSize+1)
	for i := range largeContent {
		largeContent[i] = 'x'
	}

	err := os.WriteFile(filepath.Join(tmpDir, "large.txt"), largeContent, 0644)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(filepath.Join(tmpDir, "small.txt"), []byte("test"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	input := map[string]any{
		"pattern": "x",
	}
	_, err = tool.Execute(ctx, input)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

}

func TestGrepTool_Execute_SingleFilePath(t *testing.T) {
	tmpDir := t.TempDir()
	tool := NewGrepTool(filesystem.NewGuard(tmpDir, nil), nil)
	target := filepath.Join(tmpDir, "app.log")
	if err := os.WriteFile(target, []byte("INFO ok\nWARN slow\nINFO ok\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "other.log"), []byte("WARN elsewhere\n"), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := tool.Execute(context.Background(), map[string]any{"pattern": "WARN", "path": target})
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	matches := result.(map[string]any)["matches"].([]map[string]any)
	if len(matches) != 1 || matches[0]["line_number"] != 2 {
		t.Fatalf("matches = %#v, want only line 2 of app.log", matches)
	}
}
