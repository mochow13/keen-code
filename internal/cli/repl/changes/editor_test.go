package changes

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestIsGUIEditor(t *testing.T) {
	cases := map[string]bool{
		"code --wait":           true,
		"/usr/local/bin/cursor": true,
		"zed":                   true,
		"subl -w":               true,
		"vim":                   false,
		"nvim":                  false,
		"vim -g":                true,
		"nano":                  false,
		"emacs -nw":             false,
		"emacsclient -t":        false,
		"emacsclient -c":        true,
		"hx":                    false,
		"some-unknown-editor":   false,
	}
	for editor, want := range cases {
		if got := isGUIEditor(strings.Fields(editor)); got != want {
			t.Errorf("isGUIEditor(%q) = %v, want %v", editor, got, want)
		}
	}
}

func TestGUIEditorRunsWithoutTakingTheTerminal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "opened")
	script := filepath.Join(dir, "code")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho \"$1\" > \""+marker+"\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd, err := editorCmd([]string{script}, "main.go")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cmd().(editorDoneMsg); !ok {
		t.Fatal("GUI editor command should report editorDoneMsg directly, not hand over the terminal")
	}
	if got, _ := os.ReadFile(marker); string(got) != "main.go\n" {
		t.Fatalf("editor received %q", got)
	}
}

func TestMissingGUIEditorReportsError(t *testing.T) {
	if _, err := editorCmd([]string{filepath.Join(t.TempDir(), "code")}, "main.go"); err == nil {
		t.Fatal("expected an error for a missing editor binary")
	}
}
