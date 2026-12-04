package changes

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/mochow13/keen-code/internal/cli/repl/gitchanges"
	replsyntax "github.com/mochow13/keen-code/internal/cli/repl/syntax"
	repltheme "github.com/mochow13/keen-code/internal/cli/repl/theme"
)

func (p *Panel) renderDiffTitle(width int) string {
	rule := repltheme.RuleStyle
	path := p.selectedDisplayPath()
	if path == "" {
		return rule.Render(strings.Repeat("─", width))
	}
	left := rule.Render("─ ") + repltheme.ChangesTitleStyle.Render(sanitize(path))
	if !p.selected.isDir() {
		if f, ok := p.file(p.selected.path); ok {
			left += " " + statusStyle(f.Status).Render(string(f.Status))
		}
	}
	right := ""
	if entry := p.selectedDiff(); entry != nil && len(entry.diff.Hunks) > 0 {
		_, hunkRows := p.diffBody(entry, width)
		current := 1
		for i, row := range hunkRows {
			if row <= p.diffOffset {
				current = i + 1
			}
		}
		right = repltheme.TipStyle.Render(fmt.Sprintf("hunk %d/%d", current, len(hunkRows)))
	}
	used := ansi.StringWidth(left) + ansi.StringWidth(right) + 4
	if used > width {
		return fitLine(left, width)
	}
	return left + " " + rule.Render(strings.Repeat("─", width-used)) + " " + right + rule.Render(" ─")
}

func (p *Panel) renderDiffView(width, height int) []string {
	if height <= 0 {
		return nil
	}
	if p.help {
		lines := helpLines()
		return lines[:min(len(lines), height)]
	}
	lines := p.diffViewLines(width)
	start := clamp(p.diffOffset, 0, max(len(lines)-height, 0))
	return lines[start:min(start+height, len(lines))]
}

func (p *Panel) diffViewLines(width int) []string {
	dim := repltheme.TipStyle
	message := func(text string) []string { return []string{"", "  " + dim.Render(text)} }
	if p.selected == (rowKey{}) {
		return nil
	}
	if p.selected.isDir() {
		return message("Folder · enter to collapse or expand")
	}
	file, ok := p.file(p.selected.path)
	if !ok {
		return nil
	}
	if file.Dir {
		lines := message(fmt.Sprintf("Untracked folder · %d files", file.ChildCount))
		lines = append(lines, "")
		for _, child := range file.Children {
			lines = append(lines, "    "+dim.Render(sanitize(p.repo.DisplayPath(child))))
		}
		if more := file.ChildCount - len(file.Children); more > 0 {
			lines = append(lines, "    "+dim.Render(fmt.Sprintf("… and %d more", more)))
		}
		return lines
	}
	entry := p.diffs[p.selected.path]
	switch {
	case entry == nil || (entry.diff == nil && entry.err == nil):
		return message("Loading diff…")
	case entry.err != nil:
		return []string{"", "  " + repltheme.ErrorStyle.Render(sanitize(entry.err.Error()))}
	case entry.diff.Binary:
		return message(fmt.Sprintf("Binary file · %s → %s", formatSize(entry.diff.OldSize), formatSize(entry.diff.NewSize)))
	case entry.diff.TooLarge:
		return message(fmt.Sprintf("Large file (%s) · enter to load the diff", formatSize(max(entry.diff.OldSize, entry.diff.NewSize))))
	case len(entry.diff.Hunks) == 0:
		return message("No content changes (mode or whitespace only)")
	}
	lines, _ := p.diffBody(entry, width)
	return lines
}

func formatSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func (p *Panel) diffBody(entry *diffEntry, width int) ([]string, []int) {
	if entry.lines != nil && entry.renderWidth == width && entry.themeRevision == repltheme.Revision() {
		return entry.lines, entry.hunkRows
	}
	if entry.highlighted == nil || entry.highlightedRevision != repltheme.Revision() {
		entry.highlighted = nil
		if entry.diff != nil {
			entry.highlighted = highlightGitDiff(entry.diff, p.selected.path)
		}
		entry.highlightedRevision = repltheme.Revision()
	}
	entry.lines, entry.hunkRows = renderDiff(entry.diff, entry.highlighted, width)
	entry.renderWidth = width
	entry.themeRevision = repltheme.Revision()
	return entry.lines, entry.hunkRows
}

func renderDiff(d *gitchanges.Diff, highlighted []replsyntax.SpanLine, width int) ([]string, []int) {
	if d == nil {
		return []string{}, nil
	}
	maxLine := 0
	for _, h := range d.Hunks {
		maxLine = max(maxLine, h.OldStart+h.OldCount, h.NewStart+h.NewCount)
	}
	numWidth := max(len(fmt.Sprint(maxLine)), 3)
	dim := repltheme.TipStyle

	lines := make([]string, 0, 64)
	hunkRows := make([]int, 0, len(d.Hunks))
	lineIndex := 0
	for _, h := range d.Hunks {
		if h.GapBefore > 0 {
			lines = append(lines, renderGap(h.GapBefore, width))
		}
		hunkRows = append(hunkRows, len(lines))
		header := dim.Render(fmt.Sprintf("@@ -%d,%d +%d,%d @@", hunkHeaderStart(h.OldStart, h.OldCount), h.OldCount, hunkHeaderStart(h.NewStart, h.NewCount), h.NewCount))
		if h.Function != "" {
			header += " " + repltheme.HighlightStyle.Render(sanitize(h.Function))
		}
		lines = append(lines, fitLine(" "+header, width))
		for _, l := range h.Lines {
			lines = append(lines, renderDiffLine(l, numWidth, width, highlighted[lineIndex])...)
			lineIndex++
		}
	}
	if d.GapAfter > 0 {
		lines = append(lines, renderGap(d.GapAfter, width))
	}
	return lines, hunkRows
}

func highlightGitDiff(d *gitchanges.Diff, path string) []replsyntax.SpanLine {
	oldLines := make([]replsyntax.SourceLine, 0, 64)
	newLines := make([]replsyntax.SourceLine, 0, 64)
	type sourceRef struct{ old, new int }
	refs := make([]sourceRef, 0, 64)
	kinds := make([]replsyntax.LineKind, 0, 64)
	for _, hunk := range d.Hunks {
		for _, line := range hunk.Lines {
			kinds = append(kinds, syntaxKind(line.Kind))
			ref := sourceRef{old: -1, new: -1}
			text := strings.ReplaceAll(line.Text, "\t", strings.Repeat(" ", tabWidth))
			if line.Kind != gitchanges.LineAdded {
				ref.old = len(oldLines)
				oldLines = append(oldLines, replsyntax.SourceLine{Number: line.Old, Text: text})
			}
			if line.Kind != gitchanges.LineRemoved {
				ref.new = len(newLines)
				newLines = append(newLines, replsyntax.SourceLine{Number: line.New, Text: text})
			}
			refs = append(refs, ref)
		}
	}
	oldHighlighted, newHighlighted := replsyntax.HighlightDiff(path, oldLines, newLines)
	highlighted := make([]replsyntax.SpanLine, len(refs))
	for i, ref := range refs {
		if ref.old >= 0 {
			highlighted[i] = oldHighlighted[ref.old]
		} else if ref.new >= 0 {
			highlighted[i] = newHighlighted[ref.new]
		}
	}
	replsyntax.EmphasizeChanges(highlighted, kinds)
	return highlighted
}

func syntaxKind(kind gitchanges.LineKind) replsyntax.LineKind {
	switch kind {
	case gitchanges.LineAdded:
		return replsyntax.LineAdded
	case gitchanges.LineRemoved:
		return replsyntax.LineRemoved
	}
	return replsyntax.LineContext
}

// hunkHeaderStart follows git: an empty range names the line before it.
func hunkHeaderStart(start, count int) int {
	if count == 0 {
		return max(start-1, 0)
	}
	return start
}

func renderGap(n int, width int) string {
	text := fmt.Sprintf(" %d unchanged line", n)
	if n != 1 {
		text += "s"
	}
	text += " "
	side := max((width-ansi.StringWidth(text))/2, 1)
	rest := max(width-side-ansi.StringWidth(text), 0)
	return repltheme.ToolMetaStyle.Render(strings.Repeat("┄", side) + text + strings.Repeat("┄", rest))
}

func renderDiffLine(l gitchanges.Line, numWidth, width int, content replsyntax.SpanLine) []string {
	oldNum, newNum, sign := fmt.Sprint(l.Old), fmt.Sprint(l.New), " "
	numStyle, signStyle, textStyle := repltheme.DiffLineNumStyle, repltheme.DiffContextStyle, repltheme.DiffContextStyle
	switch l.Kind {
	case gitchanges.LineAdded:
		oldNum, sign = "", "+"
		signStyle, textStyle = repltheme.DiffAddStyle, repltheme.DiffAddLineStyle
	case gitchanges.LineRemoved:
		newNum, sign = "", "-"
		signStyle, textStyle = repltheme.DiffRemoveStyle, repltheme.DiffRemoveLineStyle
	}
	tinted := l.Kind != gitchanges.LineContext
	if tinted {
		bg := textStyle.GetBackground()
		numStyle, signStyle = numStyle.Background(bg), signStyle.Background(bg)
	}
	gutter := fmt.Sprintf("%*s %*s ", numWidth, oldNum, numWidth, newNum)
	contentWidth := max(width-ansi.StringWidth(gutter)-2, 1)
	chunks := []replsyntax.SpanLine{replsyntax.Truncate(content, contentWidth)}
	if tinted {
		chunks = replsyntax.Wrap(content, contentWidth)
	}
	rows := make([]string, 0, len(chunks))
	for i, chunk := range chunks {
		g, s := gutter, sign
		if i > 0 {
			g, s = strings.Repeat(" ", ansi.StringWidth(gutter)), " "
		}
		row := numStyle.Render(g) + signStyle.Render(s+" ") + replsyntax.Render(chunk, textStyle)
		if fill := contentWidth - replsyntax.Width(chunk); fill > 0 && tinted {
			row += textStyle.Render(strings.Repeat(" ", fill))
		}
		rows = append(rows, row)
	}
	return rows
}

func helpLines() []string {
	key := repltheme.TipCodeStyle
	desc := repltheme.ChangesHelpDescStyle
	entries := [][2]string{
		{"↑ ↓  j k", "select file"},
		{"← →  h l", "collapse / expand folder"},
		{"enter", "toggle folder · load a large diff"},
		{"n  p", "next / previous hunk"},
		{"pgup pgdn", "scroll diff (shift+↑↓ by line)"},
		{"home end", "diff top / bottom"},
		{"t", "tree / flat list"},
		{"@  y", "mention in prompt · copy path"},
		{"o  r", "open in $EDITOR · refresh"},
		{"tab  esc", "move focus · back"},
		{"ctrl+g", "split · full screen · hidden"},
		{"?", "close this help"},
	}
	lines := []string{"", "  " + repltheme.ChangesTitleStyle.Render("Changes panel keys"), ""}
	for _, e := range entries {
		lines = append(lines, "  "+key.Render(fmt.Sprintf("%-11s", e[0]))+" "+desc.Render(e[1]))
	}
	return lines
}
