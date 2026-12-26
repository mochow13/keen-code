package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mochow13/keen-code/internal/filesystem"
)

type mockDiffEmitter struct {
	emitted []EditDiffLine
	called  bool
}

func (m *mockDiffEmitter) EmitDiff(lines []EditDiffLine) {
	m.called = true
	m.emitted = lines
}

func TestEditFileTool_Name(t *testing.T) {
	tool := NewEditFileTool(nil, nil, nil)
	if tool.Name() != "edit_file" {
		t.Errorf("expected name 'edit_file', got %q", tool.Name())
	}
}

func TestEditFileTool_Description(t *testing.T) {
	tool := NewEditFileTool(nil, nil, nil)
	if tool.Description() == "" {
		t.Error("description should not be empty")
	}
}

func TestEditFileTool_InputSchema(t *testing.T) {
	tool := NewEditFileTool(nil, nil, nil)
	schema := tool.InputSchema()

	if schema["type"] != "object" {
		t.Error("schema type should be 'object'")
	}

	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatal("properties should be a map")
	}
	for _, key := range []string{"path", "edits"} {
		if _, ok := properties[key]; !ok {
			t.Errorf("missing property %q", key)
		}
	}
	edits, ok := properties["edits"].(map[string]any)
	if !ok || edits["type"] != "array" || edits["minItems"] != 1 {
		t.Fatalf("edits should be a non-empty array schema, got %v", properties["edits"])
	}
	items, ok := edits["items"].(map[string]any)
	if !ok {
		t.Fatal("edits items should be a map")
	}
	itemRequired, _ := items["required"].([]string)
	if len(itemRequired) != 2 || itemRequired[0] != "old_text" || itemRequired[1] != "new_text" {
		t.Errorf("expected item required [old_text new_text], got %v", itemRequired)
	}

	required, ok := schema["required"].([]string)
	if !ok {
		t.Fatal("required should be []string")
	}
	if len(required) != 2 || required[0] != "path" || required[1] != "edits" {
		t.Errorf("expected required [path edits], got %v", required)
	}

	if schema["additionalProperties"] != false {
		t.Error("additionalProperties should be false")
	}
}

func TestEditFileTool_ValidateInput_InvalidInput(t *testing.T) {
	tool := NewEditFileTool(nil, nil, nil)
	ctx := context.Background()

	tests := []struct {
		name  string
		input any
	}{
		{"nil input", nil},
		{"string input", "not a map"},
		{"missing path", map[string]any{"edits": []any{map[string]any{"old_text": "a", "new_text": "b"}}}},
		{"empty path", map[string]any{"path": "", "edits": []any{map[string]any{"old_text": "a", "new_text": "b"}}}},
		{"non-string path", map[string]any{"path": 123, "edits": []any{map[string]any{"old_text": "a", "new_text": "b"}}}},
		{"missing edits", map[string]any{"path": "/tmp/x.txt"}},
		{"non-array edits", map[string]any{"path": "/tmp/x.txt", "edits": "replace a"}},
		{"empty edits", map[string]any{"path": "/tmp/x.txt", "edits": []any{}}},
		{"edit not an object", map[string]any{"path": "/tmp/x.txt", "edits": []any{"nope"}}},
		{"missing old_text", map[string]any{"path": "/tmp/x.txt", "edits": []any{map[string]any{"new_text": "b"}}}},
		{"empty old_text", map[string]any{"path": "/tmp/x.txt", "edits": []any{map[string]any{"old_text": "", "new_text": "b"}}}},
		{"missing new_text", map[string]any{"path": "/tmp/x.txt", "edits": []any{map[string]any{"old_text": "a"}}}},
		{"non-string new_text", map[string]any{"path": "/tmp/x.txt", "edits": []any{map[string]any{"old_text": "a", "new_text": 1}}}},
		{"unknown field", map[string]any{"path": "/tmp/x.txt", "edits": []any{map[string]any{"old_text": "a", "new_text": "b", "start": "1:a3f"}}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tool.ValidateInput(ctx, tt.input)
			if err == nil {
				t.Error("expected error for invalid input")
			}
		})
	}
}

func TestEditFileTool_ValidateInput_ValidEdits(t *testing.T) {
	tool := NewEditFileTool(nil, nil, nil)
	input := map[string]any{"path": "a.go", "edits": []any{
		map[string]any{"old_text": "a", "new_text": "b"},
		map[string]any{"old_text": "c", "new_text": ""},
	}}
	if err := tool.ValidateInput(context.Background(), input); err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}
}

func TestEditFileTool_ValidateInput_MissingFieldsAreInstructional(t *testing.T) {
	tool := NewEditFileTool(nil, nil, nil)
	tests := []struct {
		name    string
		input   map[string]any
		missing string
	}{
		{name: "path", input: map[string]any{"edits": []any{map[string]any{"old_text": "a", "new_text": "b"}}}, missing: "path"},
		{name: "edits", input: map[string]any{"path": "a.go"}, missing: "edits"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tool.ValidateInput(context.Background(), tt.input)
			if err == nil {
				t.Fatal("expected validation error")
			}
			for _, want := range []string{`missing required "` + tt.missing + `" parameter`, "Retry edit_file with all required fields", `"path"`, `"edits"`, `"old_text"`, "one edits array"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error %q does not contain %q", err, want)
				}
			}
		})
	}
}

func TestEditFileTool_Execute_SingleReplacement(t *testing.T) {
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.txt")
	if err := os.WriteFile(testFile, []byte("hello world\n"), 0644); err != nil {
		t.Fatal(err)
	}

	guard := newGuard(tmpDir)
	de := &mockDiffEmitter{}
	pr := &mockPermissionRequester{allow: true}
	tool := NewEditFileTool(guard, de, pr)

	result, err := tool.Execute(context.Background(), map[string]any{
		"path":  testFile,
		"edits": []any{map[string]any{"old_text": "hello world", "new_text": "hello Go"}},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	resultMap := result.(map[string]any)
	if resultMap["edited"] != true {
		t.Errorf("expected edited=true, got %#v", resultMap)
	}

	got, _ := os.ReadFile(testFile)
	if string(got) != "hello Go\n" {
		t.Errorf("unexpected file content: %q", string(got))
	}

	if !de.called {
		t.Error("EmitDiff should have been called")
	}
}

func TestEditFileTool_Execute_MultiOpSameFileEdit(t *testing.T) {
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.txt")
	content := "one\ntwo\nthree\nfour\n"
	if err := os.WriteFile(testFile, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	tool := NewEditFileTool(newGuard(tmpDir), &mockDiffEmitter{}, &mockPermissionRequester{allow: true})

	result, err := tool.Execute(context.Background(), map[string]any{
		"path": testFile,
		"edits": []any{
			map[string]any{"old_text": "two", "new_text": "TWO"},
			map[string]any{"old_text": "four", "new_text": "FOUR"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	resultMap := result.(map[string]any)
	if resultMap["edited"] != true {
		t.Errorf("expected edited=true, got %#v", resultMap)
	}

	got, _ := os.ReadFile(testFile)
	if string(got) != "one\nTWO\nthree\nFOUR\n" {
		t.Errorf("unexpected file content: %q", string(got))
	}
}

func TestEditFileTool_Execute_MultiOpEditProducesExpectedDiff(t *testing.T) {
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.txt")
	content := "one\ntwo\nthree\nfour\n"
	if err := os.WriteFile(testFile, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	de := &mockDiffEmitter{}
	tool := NewEditFileTool(newGuard(tmpDir), de, &mockPermissionRequester{allow: true})

	_, err := tool.Execute(context.Background(), map[string]any{
		"path": testFile,
		"edits": []any{
			map[string]any{"old_text": "two", "new_text": "TWO"},
			map[string]any{"old_text": "four", "new_text": "FOUR"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !de.called {
		t.Fatal("EmitDiff should have been called")
	}

	var hasHunk, removedTwo, addedTwo, removedFour, addedFour bool
	for _, l := range de.emitted {
		switch l.Kind {
		case DiffLineHunk:
			hasHunk = true
		case DiffLineRemoved:
			removedTwo = removedTwo || l.Content == "two"
			removedFour = removedFour || l.Content == "four"
		case DiffLineAdded:
			addedTwo = addedTwo || l.Content == "TWO"
			addedFour = addedFour || l.Content == "FOUR"
		}
	}
	if !hasHunk || !removedTwo || !addedTwo || !removedFour || !addedFour {
		t.Errorf("expected unified diff to cover both ops; hunk=%v two(-%v/+%v) four(-%v/+%v)",
			hasHunk, removedTwo, addedTwo, removedFour, addedFour)
	}
}

func TestEditFileTool_Execute_FileNotFound(t *testing.T) {
	tmpDir := t.TempDir()
	guard := newGuard(tmpDir)
	tool := NewEditFileTool(guard, &mockDiffEmitter{}, &mockPermissionRequester{allow: true})

	_, err := tool.Execute(context.Background(), map[string]any{
		"path":  filepath.Join(tmpDir, "nonexistent.txt"),
		"edits": []any{map[string]any{"old_text": "foo", "new_text": "bar"}},
	})
	if err == nil {
		t.Error("expected error for non-existent file")
	}
}

func TestEditFileTool_Execute_OldTextNotFoundRejectsWithoutWriteOrPermission(t *testing.T) {
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.txt")
	original := "hello world\n"
	if err := os.WriteFile(testFile, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}

	de := &mockDiffEmitter{}
	pr := &mockPermissionRequester{allow: true}
	tool := NewEditFileTool(newGuard(tmpDir), de, pr)

	_, err := tool.Execute(context.Background(), map[string]any{
		"path":  testFile,
		"edits": []any{map[string]any{"old_text": "goodbye", "new_text": "bar"}},
	})
	if err == nil || !strings.Contains(err.Error(), "old_text not found") {
		t.Fatalf("expected old_text not found, got %v", err)
	}
	if de.called {
		t.Error("diff should not be emitted when old_text is not found")
	}
	if pr.called {
		t.Error("permission should not be requested when old_text is not found")
	}
	got, _ := os.ReadFile(testFile)
	if string(got) != original {
		t.Errorf("failed validation must not change content, got %q", string(got))
	}
}

func TestEditFileTool_Execute_PermissionDeniedByPolicy(t *testing.T) {
	tmpDir := t.TempDir()
	guard := newGuard(tmpDir)
	tool := NewEditFileTool(guard, &mockDiffEmitter{}, nil)

	_, err := tool.Execute(context.Background(), map[string]any{
		"path":  "/etc/hosts",
		"edits": []any{map[string]any{"old_text": "localhost", "new_text": "remotehost"}},
	})
	if err == nil {
		t.Error("expected error for blocked path")
	}
}

func TestEditFileTool_Execute_PermissionDeniedByUser(t *testing.T) {
	tmpDir := t.TempDir()
	otherDir := t.TempDir()
	testFile := filepath.Join(otherDir, "test.txt")
	original := "hello world\n"
	if err := os.WriteFile(testFile, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}

	guard := newGuard(tmpDir)
	de := &mockDiffEmitter{}
	pr := &mockPermissionRequester{allow: false}
	tool := NewEditFileTool(guard, de, pr)

	_, err := tool.Execute(context.Background(), map[string]any{
		"path":  testFile,
		"edits": []any{map[string]any{"old_text": "hello world", "new_text": "hello Go"}},
	})
	if err == nil {
		t.Error("expected error for denied permission")
	}

	if !de.called {
		t.Error("EmitDiff should be called before RequestPermission")
	}
	if !pr.called {
		t.Error("permission requester should have been called")
	}
	got, _ := os.ReadFile(testFile)
	if string(got) != original {
		t.Errorf("denied permission must leave content unchanged, got %q", string(got))
	}
}

func TestEditFileTool_Execute_EmitDiffBeforePermission(t *testing.T) {
	tmpDir := t.TempDir()
	otherDir := t.TempDir()
	testFile := filepath.Join(otherDir, "test.txt")
	original := "hello world\n"
	if err := os.WriteFile(testFile, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}

	callOrder := &callOrderTracker{}
	tool := NewEditFileTool(newGuard(tmpDir), callOrder, callOrder)

	tool.Execute(context.Background(), map[string]any{
		"path":  testFile,
		"edits": []any{map[string]any{"old_text": "hello world", "new_text": "hello Go"}},
	})

	if len(callOrder.calls) < 2 || callOrder.calls[0] != "diff" || callOrder.calls[1] != "permission" {
		t.Errorf("expected diff before permission, got %v", callOrder.calls)
	}
}

type callOrderTracker struct {
	calls []string
}

func (c *callOrderTracker) EmitDiff(lines []EditDiffLine) {
	c.calls = append(c.calls, "diff")
}

func (c *callOrderTracker) RequestPermission(_ context.Context, _, _, _ string, _ bool) (bool, error) {
	c.calls = append(c.calls, "permission")
	return true, nil
}

func TestComputeEditDiff_SingleLineChange(t *testing.T) {
	old := "line1\nline2\nline3\n"
	new := "line1\nchanged\nline3\n"

	lines := computeEditDiff(old, new)
	if len(lines) == 0 {
		t.Fatal("expected non-empty diff")
	}

	var hasHunk, hasRemoved, hasAdded bool
	for _, l := range lines {
		switch l.Kind {
		case DiffLineHunk:
			hasHunk = true
		case DiffLineRemoved:
			hasRemoved = true
			if l.Content != "line2" {
				t.Errorf("expected removed content 'line2', got %q", l.Content)
			}
		case DiffLineAdded:
			hasAdded = true
			if l.Content != "changed" {
				t.Errorf("expected added content 'changed', got %q", l.Content)
			}
		}
	}

	if !hasHunk {
		t.Error("expected at least one hunk header")
	}
	if !hasRemoved {
		t.Error("expected at least one removed line")
	}
	if !hasAdded {
		t.Error("expected at least one added line")
	}
}

func TestComputeEditDiff_SeparatedLongInsertions(t *testing.T) {
	old := `type Event struct {
	Seq uint64
	Kind EventKind
}

type SessionStartedPayload struct {
	SessionID string
	CreatedAt time.Time
	CWD string
}

type MessagePayload struct {
	Content string
}
`
	firstInsertion := "\tTaskClassification *TaskClassificationPayload `json:\"task_classification,omitempty\"`\n"
	lastInsertion := `
// TaskClassificationPayload is display metadata, not part of the LLM conversation.
type TaskClassificationPayload struct {
	Category string
	Probability float64
	Consequential float64
	Provider string
	Model string
	Error string
}
`
	new := strings.Replace(old, "\tKind EventKind\n", "\tKind EventKind\n"+firstInsertion, 1) + lastInsertion
	inserted := strings.Split(strings.TrimSuffix(firstInsertion+lastInsertion, "\n"), "\n")

	for _, tc := range []struct {
		name     string
		old, new string
		kind     EditDiffLineKind
	}{
		{name: "insertions", old: old, new: new, kind: DiffLineAdded},
		{name: "deletions", old: new, new: old, kind: DiffLineRemoved},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var changed []EditDiffLine
			for _, line := range computeEditDiff(tc.old, tc.new) {
				if line.Kind == DiffLineAdded || line.Kind == DiffLineRemoved {
					changed = append(changed, line)
				}
			}
			if len(changed) != len(inserted) {
				t.Fatalf("expected %d changed lines, got %d: %+v", len(inserted), len(changed), changed)
			}
			for i, line := range changed {
				if line.Kind != tc.kind || line.Content != inserted[i] {
					t.Errorf("change %d: expected kind %d and content %q, got %+v", i, tc.kind, inserted[i], line)
				}
				wantLineNum := 4
				if i > 0 {
					wantLineNum = 15 + i
				}
				if tc.kind == DiffLineAdded && (line.NewLineNum != wantLineNum || line.OldLineNum != 0) {
					t.Errorf("change %d: expected new line %d and no old line, got %+v", i, wantLineNum, line)
				}
				if tc.kind == DiffLineRemoved && (line.OldLineNum != wantLineNum || line.NewLineNum != 0) {
					t.Errorf("change %d: expected old line %d and no new line, got %+v", i, wantLineNum, line)
				}
			}
		})
	}
}

func TestEditFileTool_Execute_ProjectMemoryPathRejectsSecret(t *testing.T) {
	tmpDir := t.TempDir()
	memFile := filepath.Join(tmpDir, ".keen", "memory", "MEMORY.md")
	original := "- existing note\n"
	if err := os.MkdirAll(filepath.Dir(memFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(memFile, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}

	guard := newGuard(tmpDir)
	tool := NewEditFileTool(guard, &mockDiffEmitter{}, &mockPermissionRequester{allow: true})

	_, err := tool.Execute(context.Background(), map[string]any{
		"path":  ".keen/memory/MEMORY.md",
		"edits": []any{map[string]any{"old_text": "existing note", "new_text": "api_key: sk-1234567890abcdefghijklmnopqrstuvwxyz"}},
	})
	if err == nil {
		t.Fatal("expected error editing secret into project memory file")
	}

	got, _ := os.ReadFile(memFile)
	if string(got) != original {
		t.Errorf("secret rejection must leave content unchanged, got %q", string(got))
	}
}

// TestEditFileTool_Execute_WritesThroughSymlinkReferent verifies the atomic
// writer is used: editing via a symlink updates the referent while the symlink
// itself remains a symlink.
func TestEditFileTool_Execute_WritesThroughSymlinkReferent(t *testing.T) {
	tmpDir := t.TempDir()
	target := filepath.Join(tmpDir, "target.txt")
	link := filepath.Join(tmpDir, "link.txt")
	original := "hello world\n"
	if err := os.WriteFile(target, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	tool := NewEditFileTool(newGuard(tmpDir), &mockDiffEmitter{}, &mockPermissionRequester{allow: true})
	_, err := tool.Execute(context.Background(), map[string]any{
		"path":  link,
		"edits": []any{map[string]any{"old_text": "hello world", "new_text": "hello Go"}},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got, _ := os.ReadFile(target)
	if string(got) != "hello Go\n" {
		t.Errorf("referent not updated: %q", string(got))
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("expected %q to remain a symlink (lstat err %v)", link, err)
	}
}

func newGuard(dir string) *filesystem.Guard {
	return filesystem.NewGuard(dir, nil)
}

func TestApplyTextEdits(t *testing.T) {
	tests := []struct {
		name    string
		content string
		edits   []TextEdit
		want    string
		wantErr string
	}{
		{name: "matches against original", content: "a\nb\nc\n", edits: []TextEdit{{OldText: "c", NewText: "C"}, {OldText: "a", NewText: "b"}}, want: "b\nb\nC\n"},
		{name: "multiline and delete", content: "one\ntwo\nthree\n", edits: []TextEdit{{OldText: "one\ntwo\n", NewText: ""}}, want: "three\n"},
		{name: "crlf file", content: "one\r\ntwo\r\n", edits: []TextEdit{{OldText: "one\ntwo", NewText: "1\n2"}}, want: "1\r\n2\r\n"},
		{name: "not found", content: "a\n", edits: []TextEdit{{OldText: "z", NewText: "y"}}, wantErr: "edits[0]: old_text not found"},
		{name: "not unique", content: "x\nx\n", edits: []TextEdit{{OldText: "x", NewText: "y"}}, wantErr: "matches 2 places"},
		{name: "overlap", content: "abcdef", edits: []TextEdit{{OldText: "abc", NewText: "1"}, {OldText: "cde", NewText: "2"}}, wantErr: "edits[0] and edits[1] overlap"},
		{name: "no change", content: "a\n", edits: []TextEdit{{OldText: "a", NewText: "a"}}, wantErr: "no change"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := applyTextEdits([]byte(tt.content), tt.edits)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if string(got) != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
