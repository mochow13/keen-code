package repl

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/mochow13/keen-code/internal/config"
)

func changesGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func changesWrite(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newChangesRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	changesGit(t, dir, "init", "-q")
	var b strings.Builder
	b.WriteString("package main\n\nfunc Run() {\n")
	for i := 0; i < 20; i++ {
		b.WriteString("\tstep()\n")
	}
	b.WriteString("}\n")
	changesWrite(t, dir, "main.go", b.String())
	changesGit(t, dir, "add", "-A")
	changesGit(t, dir, "commit", "-q", "-m", "init")
	changesWrite(t, dir, "main.go", strings.Replace(b.String(), "\tstep()\n}\n", "\tdone()\n}\n", 1))
	changesWrite(t, dir, "internal/cli/repl/panel.go", "package repl\n")
	return dir
}

func isChangesMsg(msg tea.Msg) bool {
	return strings.HasPrefix(fmt.Sprintf("%T", msg), "changes.")
}

func runChangesCmd(t *testing.T, m replModel, cmd tea.Cmd) replModel {
	t.Helper()
	if cmd == nil {
		return m
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	var msg tea.Msg
	select {
	case msg = <-done:
	case <-time.After(5 * time.Second):
		return m
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			m = runChangesCmd(t, m, c)
		}
		return m
	}
	if isChangesMsg(msg) {
		return updateChanges(t, m, msg)
	}
	return m
}

func updateChanges(t *testing.T, m replModel, msg tea.Msg) replModel {
	t.Helper()
	model, cmd := m.Update(msg)
	return runChangesCmd(t, *model.(*replModel), cmd)
}

func newChangesModel(t *testing.T, dir string, width int) replModel {
	t.Helper()
	m := newInitialModelTest(&replContext{workingDir: dir, cfg: &config.ResolvedConfig{}})
	m = updateChanges(t, m, tea.WindowSizeMsg{Width: width, Height: 40})
	return runChangesCmd(t, m, m.changes.OpenCmd())
}

var (
	ctrlGKey = tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl}
	tabKey   = tea.KeyPressMsg{Code: tea.KeyTab}
)

func runeKey(r rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: r, Text: string(r)} }

func plainView(m replModel) string { return ansi.Strip(m.View().Content) }

func TestChangesPanelSplitLayoutOnWideTerminal(t *testing.T) {
	m := newChangesModel(t, newChangesRepo(t), 160)

	if !m.changes.SplitVisible() {
		t.Fatal("split panel should appear on its own when changes exist")
	}
	if got, want := m.outputWidth(), 160-(159/2)-1; got != want || m.viewport.Width() != want {
		t.Fatalf("output width = %d, viewport = %d, want %d", got, m.viewport.Width(), want)
	}
	view := plainView(m)
	for _, want := range []string{"Changes", "2 files", "main.go", "internal/cli/repl", "panel.go"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view missing %q:\n%s", want, view)
		}
	}
	for _, line := range strings.Split(m.View().Content, "\n") {
		if w := ansi.StringWidth(line); w > 160 {
			t.Fatalf("line wider than terminal (%d): %q", w, ansi.Strip(line))
		}
	}
}

func TestChangesPanelSplitKeepsHeightWhileStatusRowsShow(t *testing.T) {
	m := newChangesModel(t, newChangesRepo(t), 160)
	panelHeight := func() int { return strings.Count(m.changes.Separator(), "\n") + 1 }
	before, viewLines := panelHeight(), len(strings.Split(m.View().Content, "\n"))

	m.loading.showSpinner = true
	m.loading.text = "Thinking"
	m.queuedInputs = []string{"next task"}
	m.adjustTextareaHeight()
	m.afterChangesUpdate()

	if m.statusRowsHeight() == 0 {
		t.Fatal("status rows should be visible")
	}
	if got := panelHeight(); got != before {
		t.Fatalf("panel height = %d while status rows show, want %d", got, before)
	}
	if got := len(strings.Split(m.View().Content, "\n")); got != viewLines {
		t.Fatalf("view has %d lines, want %d", got, viewLines)
	}
	view := plainView(m)
	for _, line := range strings.Split(view, "\n") {
		if strings.Contains(line, "Thinking") || strings.Contains(line, "next task") {
			if !strings.Contains(line, "│") {
				t.Fatalf("status row should sit beside the panel: %q", line)
			}
		}
	}
}

func TestChangesPanelCtrlGCyclesModes(t *testing.T) {
	m := newChangesModel(t, newChangesRepo(t), 160)

	m = updateChanges(t, m, ctrlGKey)
	if !m.changes.FullVisible() || !m.changes.Focused() || m.textarea.Focused() {
		t.Fatal("expected focused full screen")
	}
	if m.outputWidth() != 160 {
		t.Fatalf("full screen should not shrink output width: %d", m.outputWidth())
	}
	m = updateChanges(t, m, ctrlGKey)
	if m.changes.Visible() || m.changes.Focused() || !m.textarea.Focused() {
		t.Fatal("expected hidden panel with input focused")
	}
	if status := ansi.Strip(m.inputMetaStatusLine()); !strings.Contains(status, "◆ 2 changed") {
		t.Fatalf("status line should show changes indicator: %q", status)
	}
	m = updateChanges(t, m, ctrlGKey)
	if !m.changes.SplitVisible() {
		t.Fatal("expected split view again")
	}
}

func TestChangesPanelNarrowTerminalSkipsSplit(t *testing.T) {
	m := newChangesModel(t, newChangesRepo(t), 100)
	if m.changes.Visible() {
		t.Fatal("split view needs a wide terminal")
	}
	if !strings.Contains(ansi.Strip(m.inputMetaStatusLine()), "◆ 2 changed") {
		t.Fatal("indicator should show when split is unavailable")
	}
	m = updateChanges(t, m, ctrlGKey)
	if !m.changes.FullVisible() {
		t.Fatal("ctrl+g should open full screen on narrow terminals")
	}
	m = updateChanges(t, m, ctrlGKey)
	if m.changes.Visible() {
		t.Fatal("second ctrl+g should hide the panel")
	}
}

func TestChangesPanelDisabledOutsideGitRepo(t *testing.T) {
	m := newChangesModel(t, t.TempDir(), 160)
	if m.changes.Enabled() {
		t.Fatal("expected no repository")
	}
	m = updateChanges(t, m, ctrlGKey)
	if m.changes.Visible() || m.changes.Indicator() != "" {
		t.Fatal("panel must stay disabled outside a git repository")
	}
}

func TestChangesPanelShowsSelectedDiff(t *testing.T) {
	m := newChangesModel(t, newChangesRepo(t), 160)
	m = updateChanges(t, m, ctrlGKey)
	m = updateChanges(t, m, runeKey('j'))
	view := plainView(m)
	for _, want := range []string{"─ main.go M", "@@ -20,5 +20,5 @@ func Run()", "19 unchanged lines", "done()", "hunk 1/1"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view missing %q:\n%s", want, view)
		}
	}
}

func TestChangesPanelMentionInsertsPath(t *testing.T) {
	m := newChangesModel(t, newChangesRepo(t), 160)
	m = updateChanges(t, m, ctrlGKey)
	m = updateChanges(t, m, runeKey('j'))
	m.textarea.SetValue("look at")
	m = updateChanges(t, m, runeKey('@'))
	if got := m.textarea.Value(); got != "look at @main.go " {
		t.Fatalf("textarea = %q", got)
	}
	if m.changes.Focused() || !m.textarea.Focused() {
		t.Fatal("mention should return focus to the input")
	}
}

func TestChangesPanelTabCyclesFocus(t *testing.T) {
	m := newChangesModel(t, newChangesRepo(t), 160)
	m = updateChanges(t, m, tabKey)
	if m.textarea.Focused() || m.changes.Focused() {
		t.Fatal("first tab should focus the output viewport")
	}
	m = updateChanges(t, m, tabKey)
	if !m.changes.Focused() {
		t.Fatal("second tab should focus the Changes panel")
	}
	m = updateChanges(t, m, tabKey)
	if m.changes.Focused() || !m.textarea.Focused() {
		t.Fatal("third tab should return to the input")
	}
}

func TestChangesPanelEscReturnsFromFullScreen(t *testing.T) {
	m := newChangesModel(t, newChangesRepo(t), 160)
	m = updateChanges(t, m, ctrlGKey)
	m = updateChanges(t, m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if !m.changes.SplitVisible() || !m.changes.Focused() {
		t.Fatal("esc in full screen should return to a focused split view")
	}
	m = updateChanges(t, m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.changes.Focused() || !m.textarea.Focused() {
		t.Fatal("esc in split view should return focus to the input")
	}
}

func TestChangesPanelClickSelectsRow(t *testing.T) {
	m := newChangesModel(t, newChangesRepo(t), 160)
	x := m.changes.X() + 5
	m = updateChanges(t, m, tea.MouseClickMsg{X: x, Y: 3, Button: tea.MouseLeft})
	if !m.changes.Focused() || m.textarea.Focused() {
		t.Fatal("clicking the panel should focus it")
	}
	if !strings.Contains(plainView(m), "─ main.go M") {
		t.Fatalf("clicked row should be selected:\n%s", plainView(m))
	}
}

func TestChangesPanelFullScreenStepsAsideForPrompts(t *testing.T) {
	m := newChangesModel(t, newChangesRepo(t), 160)
	m = updateChanges(t, m, ctrlGKey)
	m.taskHint.active = true
	m = updateChanges(t, m, tea.FocusMsg{})
	if m.changes.FullVisible() {
		t.Fatal("full-screen panel should hide while a prompt is active")
	}
	if strings.Contains(plainView(m), "─ main.go") {
		t.Fatal("view should show the conversation, not the panel")
	}
	m.taskHint.active = false
	m = updateChanges(t, m, tea.FocusMsg{})
	if !m.changes.FullVisible() {
		t.Fatal("full screen should come back after the prompt")
	}
}

func TestChangesPanelViewportClickBlursPanel(t *testing.T) {
	m := newChangesModel(t, newChangesRepo(t), 160)
	m = updateChanges(t, m, tabKey)
	m = updateChanges(t, m, tabKey)
	if !m.changes.Focused() {
		t.Fatal("setup: panel should be focused")
	}
	m = updateChanges(t, m, tea.MouseClickMsg{X: 5, Y: 3, Button: tea.MouseLeft})
	if m.changes.Focused() {
		t.Fatal("clicking the conversation should take focus from the panel")
	}
}
