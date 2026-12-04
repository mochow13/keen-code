package changes

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// guiEditors open their own window, so they must not take over the terminal:
// handing it over would blank the REPL until the launcher returns.
var guiEditors = []string{
	"code", "code-insiders", "codium", "cursor", "windsurf", "zed", "zeditor",
	"subl", "sublime_text", "mate", "atom", "bbedit", "gedit", "kate", "gvim", "mvim",
	"idea", "goland", "pycharm", "webstorm", "clion", "rustrover", "fleet", "open", "xdg-open",
}

func isGUIEditor(editor []string) bool {
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(editor[0])), ".exe")
	if slices.Contains(guiEditors, name) {
		return true
	}
	switch name {
	case "vim", "nvim":
		return slices.Contains(editor[1:], "-g")
	case "emacsclient":
		return slices.ContainsFunc(editor[1:], func(arg string) bool {
			return arg == "-c" || arg == "--create-frame"
		})
	}
	return false
}

// editorCmd runs terminal editors in the foreground and GUI editors in the
// background; either way the panel rescans once the editor process exits.
func editorCmd(editor []string, path string) (tea.Cmd, error) {
	cmd := exec.Command(editor[0], append(editor[1:], path)...)
	done := func(error) tea.Msg { return editorDoneMsg{} }
	if !isGUIEditor(editor) {
		return tea.ExecProcess(cmd, done), nil
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() tea.Msg { return done(cmd.Wait()) }, nil
}
