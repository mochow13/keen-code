package changes

import (
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/mochow13/keen-code/internal/agentcore"
	"github.com/mochow13/keen-code/internal/cli/repl/gitchanges"
	replsyntax "github.com/mochow13/keen-code/internal/cli/repl/syntax"
	repltheme "github.com/mochow13/keen-code/internal/cli/repl/theme"
)

func gitRun(t *testing.T, dir string, args ...string) {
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

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "init", "-q")
	writeFile(t, dir, "main.go", "package main\n\nfunc main() {}\n")
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-q", "-m", "init")
	writeFile(t, dir, "main.go", "package main\n\nfunc main() { run() }\n")
	writeFile(t, dir, "internal/cli/repl/panel.go", "package repl\n")
	return dir
}

func run(p *Panel, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			run(p, c)
		}
	case openedMsg, scannedMsg, diffMsg:
		p.Update(msg)
		cmd, _ := p.Tick()
		run(p, cmd)
	}
}

func newPanel(t *testing.T, dir string) *Panel {
	t.Helper()
	p := New(dir)
	p.SetSize(160, 40)
	run(&p, p.OpenCmd())
	if !p.Enabled() {
		t.Fatal("panel should find the repository")
	}
	return &p
}

func TestTreeRowsCompactFolders(t *testing.T) {
	p := newPanel(t, newRepo(t))
	var labels []string
	for _, r := range p.rows() {
		labels = append(labels, r.label)
	}
	if strings.Join(labels, ",") != "internal/cli/repl,panel.go,main.go" {
		t.Fatalf("rows = %v", labels)
	}
	p.HandleKey(tea.KeyPressMsg{Code: 't', Text: "t"})
	rows := p.rows()
	if len(rows) != 2 || rows[0].label != "internal/cli/repl/panel.go" {
		t.Fatalf("flat rows = %+v", rows)
	}
}

func TestToolHintsScheduleScans(t *testing.T) {
	p := newPanel(t, newRepo(t))

	p.ObserveToolCall(&agentcore.ToolCall{Name: agentcore.ToolNameEditFile, Input: map[string]any{"path": "main.go"}})
	p.ObserveToolCall(&agentcore.ToolCall{Name: agentcore.ToolNameWriteFile, Input: map[string]any{"path": "/elsewhere/x.go"}})
	if len(p.wantPaths) != 1 || !p.wantPaths["main.go"] {
		t.Fatalf("wantPaths = %v", p.wantPaths)
	}
	p.SetTurnActive(true)
	p.ObserveToolCall(&agentcore.ToolCall{Name: agentcore.ToolNameBash, Input: map[string]any{"command": "go generate"}})
	if !p.turnNeedsFull || p.wantFull {
		t.Fatal("bash should defer a full scan to the end of the turn")
	}
	p.SetTurnActive(false)
	if !p.wantFull || !p.markNext {
		t.Fatal("turn end after bash should request a marked full scan")
	}
}

func TestTurnWithoutBashSkipsFullScan(t *testing.T) {
	p := newPanel(t, newRepo(t))
	p.SetTurnActive(true)
	p.ObserveToolCall(&agentcore.ToolCall{Name: agentcore.ToolNameEditFile, Input: map[string]any{"path": "main.go"}})
	p.SetTurnActive(false)
	if p.wantFull {
		t.Fatal("a turn with only file edits should not trigger a full scan")
	}
}

func TestScanMarksTouchedFilesAndFollows(t *testing.T) {
	dir := newRepo(t)
	p := newPanel(t, dir)
	p.selectRow(rowKey{path: "main.go"})
	p.follow = true

	writeFile(t, dir, "internal/cli/repl/panel.go", "package repl\n\nfunc New() {}\n")
	paths := []string{"internal/cli/repl/panel.go"}
	files, err := p.repo.Scan(t.Context(), paths)
	if err != nil {
		t.Fatal(err)
	}
	p.applyScan(paths, files, true, nil)

	if !p.touched["internal/cli/repl/panel.go"] || p.touched["main.go"] {
		t.Fatalf("touched = %v", p.touched)
	}
	if p.selected != (rowKey{path: "internal/cli/repl/panel.go"}) {
		t.Fatalf("follow mode should select the changed file, got %v", p.selected)
	}
	if !strings.Contains(ansi.Strip(p.View()), "●") {
		t.Fatal("touched marker should render")
	}
}

func TestMergeDropsCleanFile(t *testing.T) {
	dir := newRepo(t)
	p := newPanel(t, dir)
	gitRun(t, dir, "checkout", "--", "main.go")
	files, err := p.repo.Scan(t.Context(), []string{"main.go"})
	if err != nil {
		t.Fatal(err)
	}
	p.applyScan([]string{"main.go"}, files, false, nil)
	if _, ok := p.file("main.go"); ok {
		t.Fatal("reverted file should leave the list")
	}
	if len(p.files) != 1 {
		t.Fatalf("files = %+v", p.files)
	}
}

func TestOnlyOneScanRunsAtATime(t *testing.T) {
	p := newPanel(t, newRepo(t))
	p.RequestFullScan()
	if p.startScan() == nil || !p.scanning {
		t.Fatal("expected a scan to start")
	}
	p.RequestFullScan()
	if p.startScan() != nil {
		t.Fatal("a second scan must wait for the first")
	}
	if !p.wantFull {
		t.Fatal("the pending request should be kept for later")
	}
}

func TestRenderBar(t *testing.T) {
	if bar := ansi.Strip(renderBar(3, 1, 4)); bar != "▰▰▰▰▰" {
		t.Fatalf("full bar = %q", bar)
	}
	if bar := ansi.Strip(renderBar(1, 0, 100)); bar != "▰▱▱▱▱" {
		t.Fatalf("small change bar = %q", bar)
	}
}

func TestRenderDiffWrapsChangesAndTruncatesContext(t *testing.T) {
	long := strings.Repeat("x", 80)
	d := &gitchanges.Diff{Hunks: []gitchanges.Hunk{{
		OldStart: 1, OldCount: 2, NewStart: 1, NewCount: 2,
		Lines: []gitchanges.Line{
			{Kind: gitchanges.LineContext, Old: 1, New: 1, Text: long},
			{Kind: gitchanges.LineAdded, New: 2, Text: long},
		},
	}}}
	lines, hunks := renderDiff(d, highlightGitDiff(d, "main.go"), 40)
	if len(hunks) != 1 || hunks[0] != 0 || len(lines) < 4 {
		t.Fatalf("lines=%d hunks=%v", len(lines), hunks)
	}
	if !strings.Contains(ansi.Strip(lines[1]), "…") {
		t.Fatalf("context line should be truncated: %q", ansi.Strip(lines[1]))
	}
	shown := 0
	for _, line := range lines[2:] {
		if ansi.StringWidth(line) > 40 {
			t.Fatalf("line too wide: %q", ansi.Strip(line))
		}
		shown += strings.Count(ansi.Strip(line), "x")
	}
	if shown != 80 {
		t.Fatalf("wrapped added line should show all 80 characters, got %d", shown)
	}
}

func TestListSelectionWrapsAround(t *testing.T) {
	p := newPanel(t, newRepo(t))
	rows := p.rows()
	last := rows[len(rows)-1].key
	p.selectRow(last)
	p.moveSelection(1)
	if p.selected != rows[0].key {
		t.Fatalf("down from the last row should wrap to the first, got %v", p.selected)
	}
	p.moveSelection(-1)
	if p.selected != last {
		t.Fatalf("up from the first row should wrap to the last, got %v", p.selected)
	}
}

func TestHunkHeaderStartFollowsGit(t *testing.T) {
	if hunkHeaderStart(1, 0) != 0 || hunkHeaderStart(5, 3) != 5 {
		t.Fatal("empty ranges should name the preceding line")
	}
}

func TestSubagentEditsScheduleScansFromToolStart(t *testing.T) {
	p := newPanel(t, newRepo(t))
	start := agentcore.ToolActivity{RunID: "r1", CallID: "tool-1", Event: agentcore.StreamEvent{
		Type: agentcore.StreamEventTypeToolStart, ToolCall: &agentcore.ToolCall{Name: agentcore.ToolNameEditFile, Input: map[string]any{"path": "main.go"}},
	}}
	end := start
	end.Event = agentcore.StreamEvent{Type: agentcore.StreamEventTypeToolEnd, ToolCall: &agentcore.ToolCall{Name: agentcore.ToolNameEditFile}}
	p.ObserveActivity(start)
	if len(p.wantPaths) != 0 {
		t.Fatal("nothing should be scheduled before the edit finishes")
	}
	p.ObserveActivity(end)
	if !p.wantPaths["main.go"] || len(p.pendingEdits) != 0 {
		t.Fatalf("wantPaths = %v pending = %v", p.wantPaths, p.pendingEdits)
	}
}

func TestQueuedEditKeepsMarkAfterTurnEnds(t *testing.T) {
	dir := newRepo(t)
	p := newPanel(t, dir)
	p.SetTurnActive(true)
	p.RequestFullScan()
	inFlight := p.startScan()
	p.ObserveToolCall(&agentcore.ToolCall{Name: agentcore.ToolNameEditFile, Input: map[string]any{"path": "main.go"}})
	writeFile(t, dir, "main.go", "package main\n\nfunc main() { run(); again() }\n")
	p.SetTurnActive(false)
	run(p, inFlight)
	if !p.touched["main.go"] {
		t.Fatalf("queued edit should be marked after the turn ends, touched = %v", p.touched)
	}
}

func TestSuspendedHidesFullScreen(t *testing.T) {
	p := newPanel(t, newRepo(t))
	p.Cycle()
	p.SetSuspended(true)
	if p.FullVisible() || p.Contains(10, 5) {
		t.Fatal("full screen must step aside while a prompt is shown")
	}
	if r := p.Cycle(); !r.Handled || p.mode != modeFull {
		t.Fatal("ctrl+g must not change mode while suspended")
	}
	p.SetSuspended(false)
	if !p.FullVisible() {
		t.Fatal("full screen should return after the prompt")
	}
}

func TestCycleIsIgnoredWhileSuspended(t *testing.T) {
	for _, width := range []int{160, 100} {
		p := newPanel(t, newRepo(t))
		p.SetSize(width, 40)
		start := p.mode
		p.SetSuspended(true)
		r := p.Cycle()
		if !r.Handled || r.FocusPanel || p.mode != start || p.Focused() {
			t.Fatalf("width %d: mode %d → %d, result %+v", width, start, p.mode, r)
		}
	}
}

func TestPanelTracksSplitLayoutChanges(t *testing.T) {
	p := newPanel(t, newRepo(t))
	if _, changed := p.Tick(); changed {
		t.Fatal("layout should be stable after opening the panel")
	}
	if !p.SetSize(100, 40) || p.SplitVisible() {
		t.Fatal("narrowing the panel should hide the split")
	}
	if !p.SetSize(160, 40) || !p.SplitVisible() {
		t.Fatal("widening the panel should restore the split")
	}
	if p.SetSize(160, 40) {
		t.Fatal("unchanged dimensions should not report a layout change")
	}
	p.Cycle()
	if _, changed := p.Tick(); !changed {
		t.Fatal("switching to full-screen mode should report a layout change")
	}
}

func TestTruncateMiddleUsesCellWidth(t *testing.T) {
	const path = "dir/界面/主文件.go"
	const width = 14
	got := truncateMiddle(path, width)
	if got != "dir/…主文件.go" {
		t.Fatalf("truncateMiddle(%q, %d) = %q", path, width, got)
	}
	if cellWidth := ansi.StringWidth(got); cellWidth != width {
		t.Fatalf("truncated width = %d, want %d", cellWidth, width)
	}
}

func TestChangesPanelPadBlock(t *testing.T) {
	block := PadBlock("ab\ncdef", 3, 3)
	if block != "ab \ncd…\n   " {
		t.Fatalf("block = %q", block)
	}
}

func TestRenderDiffSyntaxHighlightsSelectedFile(t *testing.T) {
	d := &gitchanges.Diff{Hunks: []gitchanges.Hunk{{
		OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 2,
		Lines: []gitchanges.Line{
			{Kind: gitchanges.LineContext, Old: 1, New: 1, Text: "package main"},
			{Kind: gitchanges.LineAdded, New: 2, Text: `func main() { println("ok") }`},
		},
	}}}
	lines, _ := renderDiff(d, highlightGitDiff(d, "main.go"), 100)
	rendered := strings.Join(lines, "\n")
	keyword := lipgloss.NewStyle().Foreground(repltheme.SecondaryColor).Render("package")
	if !strings.Contains(rendered, keyword) {
		t.Fatalf("Go keyword should use syntax color: %q", rendered)
	}
	if !strings.Contains(rendered, "\x1b[48;") {
		t.Fatalf("syntax highlighting should preserve diff backgrounds: %q", rendered)
	}
}

func TestPanelDiffCacheRefreshesOnThemeChange(t *testing.T) {
	previous := repltheme.CurrentThemeName
	t.Cleanup(func() { repltheme.ApplyTheme(previous) })
	d := &gitchanges.Diff{Hunks: []gitchanges.Hunk{{
		OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
		Lines: []gitchanges.Line{{Kind: gitchanges.LineContext, Old: 1, New: 1, Text: "package main"}},
	}}}
	p := &Panel{selected: rowKey{path: "main.go"}}
	entry := &diffEntry{diff: d}

	repltheme.ApplyTheme("default")
	beforeLines, _ := p.diffBody(entry, 100)
	before := strings.Join(beforeLines, "\n")
	repltheme.ApplyTheme("dracula")
	afterLines, _ := p.diffBody(entry, 100)
	after := strings.Join(afterLines, "\n")
	if before == after {
		t.Fatal("cached diff should use the new theme without a width change")
	}
	if entry.themeRevision != repltheme.Revision() {
		t.Fatal("panel should record the theme revision used for its cache")
	}
}

func TestPanelDiffResizeReusesHighlights(t *testing.T) {
	d := &gitchanges.Diff{Hunks: []gitchanges.Hunk{{
		OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
		Lines: []gitchanges.Line{{Kind: gitchanges.LineContext, Old: 1, New: 1, Text: "package main"}},
	}}}
	p := &Panel{selected: rowKey{path: "main.go"}}
	entry := &diffEntry{diff: d}
	p.diffBody(entry, 100)
	first := &entry.highlighted[0]
	p.diffBody(entry, 60)
	if &entry.highlighted[0] != first {
		t.Fatal("a width change should not re-highlight the diff")
	}
}

func TestWrappedAddedLineDoesNotLeakBackgroundAcrossSplitRows(t *testing.T) {
	line := gitchanges.Line{Kind: gitchanges.LineAdded, New: 301, Text: `if segment.ToolCall.Name == "edit_file" || segment.ToolCall.Name == "write_file" {`}
	_, highlighted := replsyntax.HighlightDiff("handler.go", nil, []replsyntax.SourceLine{{Number: line.New, Text: line.Text}})
	rows := renderDiffLine(line, 3, 54, highlighted[0])
	if len(rows) < 2 {
		t.Fatalf("rendered rows = %d, want a wrapped line", len(rows))
	}
	joined := lipgloss.JoinHorizontal(lipgloss.Top, "main panel\nnext row", "│\n│", strings.Join(rows, "\n"))
	for i, row := range strings.Split(joined, "\n") {
		if !strings.HasSuffix(row, "\x1b[m") && !strings.HasSuffix(row, "\x1b[0m") {
			t.Fatalf("split row %d leaves a background active: %q", i, row)
		}
	}
}

var sgrPattern = regexp.MustCompile("\x1b\\[([0-9;:]*)m")

// backgroundRuns returns the visible text drawn with the given background.
func backgroundRuns(t *testing.T, rendered string, bg color.Color) []string {
	t.Helper()
	probe := lipgloss.NewStyle().Background(bg).Render("x")
	m := sgrPattern.FindStringSubmatch(probe)
	if m == nil {
		t.Fatalf("no SGR in probe %q", probe)
	}
	want := m[1]
	var runs []string
	active, inRun := false, false
	pos := 0
	for _, loc := range append(sgrPattern.FindAllStringSubmatchIndex(rendered, -1), []int{len(rendered), len(rendered), len(rendered), len(rendered)}) {
		if text := ansi.Strip(rendered[pos:loc[0]]); text != "" {
			switch {
			case !active:
				inRun = false
			case inRun:
				runs[len(runs)-1] += text
			default:
				runs, inRun = append(runs, text), true
			}
		}
		if loc[0] == len(rendered) {
			break
		}
		params := rendered[loc[2]:loc[3]]
		switch {
		case strings.Contains(params, want):
			active = true
		case params == "" || params == "0" || strings.Contains(params, "48;") || strings.Contains(params, "49"):
			active = false
		}
		pos = loc[1]
	}
	return runs
}

func TestRenderDiffEmphasizesChangedWords(t *testing.T) {
	d := &gitchanges.Diff{Hunks: []gitchanges.Hunk{{
		OldStart: 1, OldCount: 3, NewStart: 1, NewCount: 3,
		Lines: []gitchanges.Line{
			{Kind: gitchanges.LineContext, Old: 1, New: 1, Text: "func load(name string) error {"},
			{Kind: gitchanges.LineRemoved, Old: 2, Text: `	return fmt.Errorf("load %s: %w", name, err)`},
			{Kind: gitchanges.LineAdded, New: 2, Text: `	return fmt.Errorf("read config %s: %w", path, err)`},
			{Kind: gitchanges.LineContext, Old: 3, New: 3, Text: "}"},
		},
	}}}
	lines, _ := renderDiff(d, highlightGitDiff(d, "main.go"), 100)
	removed := backgroundRuns(t, lines[2], repltheme.DiffRemoveEmphasisBgColor)
	added := backgroundRuns(t, lines[3], repltheme.DiffAddEmphasisBgColor)
	if strings.Join(removed, "|") != "load|name" || strings.Join(added, "|") != "read config|path" {
		t.Fatalf("emphasis removed=%q added=%q", removed, added)
	}
	for _, i := range []int{1, 4} {
		if runs := backgroundRuns(t, lines[i], repltheme.DiffAddEmphasisBgColor); runs != nil {
			t.Fatalf("context line %d should not be emphasized: %q", i, runs)
		}
	}
}
