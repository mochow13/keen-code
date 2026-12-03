package changes

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/mochow13/keen-code/internal/cli/repl/gitchanges"
	repltheme "github.com/mochow13/keen-code/internal/cli/repl/theme"
)

func (p *Panel) Separator() string {
	line := repltheme.RuleStyle.Render("│")
	return strings.TrimSuffix(strings.Repeat(line+"\n", max(p.height, 0)), "\n")
}

func (p *Panel) View() string {
	rows := p.rows()
	l := p.layoutFor(len(rows))
	if l.height <= 0 || l.width <= 0 {
		return ""
	}
	lines := make([]string, 0, l.height)
	set := func(y int, line string) {
		for len(lines) <= y {
			lines = append(lines, "")
		}
		if y >= 0 && y < l.height {
			lines[y] = fitLine(line, l.width)
		}
	}
	set(0, p.renderHeader(l.width))

	list := p.renderList(rows, l.listW, l.listH)
	title := p.renderDiffTitle(l.diffW)
	body := p.renderDiffView(l.diffW, l.diffH)
	if l.full {
		sep := repltheme.RuleStyle.Render("│")
		right := append([]string{title}, body...)
		for y := 0; y < l.listH; y++ {
			left, r := "", ""
			if y < len(list) {
				left = list[y]
			}
			if y < len(right) {
				r = right[y]
			}
			set(l.listY+y, fitLine(left, l.listW)+sep+fitLine(r, l.diffW))
		}
	} else {
		for y, line := range list {
			set(l.listY+y, line)
		}
		set(l.titleY, title)
		for y, line := range body {
			set(l.diffY+y, line)
		}
	}
	if l.height > 2 {
		set(l.footerY, p.renderFooter(l.full))
	}
	return PadBlock(strings.Join(lines, "\n"), l.width, l.height)
}

func fitLine(line string, width int) string {
	line = ansi.Truncate(line, width, "…")
	if pad := width - ansi.StringWidth(line); pad > 0 {
		line += strings.Repeat(" ", pad)
	}
	return line
}

func (p *Panel) renderHeader(width int) string {
	titleStyle := repltheme.ChangesHeaderStyle
	if p.focused {
		titleStyle = repltheme.PrimaryBoldStyle
	}
	dim := repltheme.TipStyle
	left := " " + titleStyle.Render("Changes")
	if p.scanning {
		left += " " + dim.Render("⟳")
	}
	if p.err != nil {
		left += " " + repltheme.ErrorStyle.Render("· git error")
	}
	right := dim.Render("clean") + " "
	if n := len(p.files); n > 0 {
		added, removed := p.totals()
		right = dim.Render(pluralizeFiles(n)) + "  " + renderCounts(added, removed) + " "
	}
	gap := width - ansi.StringWidth(left) - ansi.StringWidth(right)
	if gap < 1 {
		return left
	}
	return left + strings.Repeat(" ", gap) + right
}

func pluralizeFiles(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

func renderCounts(added, removed int) string {
	var parts []string
	if added > 0 || removed == 0 {
		parts = append(parts, repltheme.DiffAddStyle.Render(fmt.Sprintf("+%d", added)))
	}
	if removed > 0 {
		parts = append(parts, repltheme.DiffRemoveStyle.Render(fmt.Sprintf("−%d", removed)))
	}
	return strings.Join(parts, " ")
}

func statusStyle(status gitchanges.Status) lipgloss.Style {
	switch status {
	case gitchanges.StatusAdded:
		return repltheme.DiffAddStyle
	case gitchanges.StatusDeleted:
		return repltheme.DiffRemoveStyle
	case gitchanges.StatusConflict:
		return repltheme.ChangesConflictStyle
	case gitchanges.StatusUntracked:
		return repltheme.TipStyle
	default:
		return repltheme.AccentStyle
	}
}

func (p *Panel) renderList(rows []row, width, height int) []string {
	dim := repltheme.TipStyle
	if len(rows) == 0 {
		msg := "  ✓ Working tree clean"
		if p.err != nil {
			msg = "  " + sanitize(p.err.Error())
		}
		return []string{dim.Render(msg)}
	}
	maxTotal := 0
	for _, f := range p.files {
		maxTotal = max(maxTotal, f.Added+f.Removed)
	}
	end := min(p.listOffset+height, len(rows))
	lines := make([]string, 0, end-p.listOffset)
	for i := p.listOffset; i < end; i++ {
		lines = append(lines, p.renderRow(rows[i], i == p.selIndex, width, maxTotal))
	}
	return lines
}

func (p *Panel) renderRow(row row, selected bool, width, maxTotal int) string {
	dim := repltheme.TipStyle
	marker := " "
	nameStyle := repltheme.ChangesPathStyle
	if selected {
		markerStyle := dim
		nameStyle = repltheme.ChangesSelectedPathStyle
		if p.focused {
			markerStyle = repltheme.PrimaryBoldStyle
			nameStyle = repltheme.TipCodeStyle
		}
		marker = markerStyle.Render("›")
	}
	indent := strings.Repeat("  ", row.depth)
	if row.key.isDir() {
		glyph := "▾"
		if row.collapsed {
			glyph = "▸"
		}
		dirStyle := dim
		if selected {
			dirStyle = nameStyle
		}
		return marker + " " + indent + dim.Render(glyph) + " " + dirStyle.Render(sanitize(row.label)+"/")
	}

	f := p.files[row.fileIndex]
	touched := " "
	if p.touched[f.Path] {
		touched = repltheme.AccentStyle.Render("●")
	}
	left := marker + touched + statusStyle(f.Status).Render(string(f.Status)) + " " + indent

	var right string
	switch {
	case f.Dir:
		right = dim.Render(fmt.Sprintf("%d files", f.ChildCount))
	case f.Binary:
		right = dim.Render("bin")
	case f.CountsKnown:
		right = renderCounts(f.Added, f.Removed)
		if width >= barMinWidth {
			right += " " + renderBar(f.Added, f.Removed, maxTotal)
		}
	}
	right += " "

	nameWidth := max(width-ansi.StringWidth(left)-ansi.StringWidth(right)-1, 1)
	label := sanitize(row.label)
	if p.flat {
		label = truncateMiddle(label, nameWidth)
	} else {
		label = ansi.Truncate(label, nameWidth, "…")
	}
	gap := max(width-ansi.StringWidth(left)-ansi.StringWidth(label)-ansi.StringWidth(right), 1)
	return left + nameStyle.Render(label) + strings.Repeat(" ", gap) + right
}

func renderBar(added, removed, maxTotal int) string {
	total := added + removed
	filled := 0
	if total > 0 && maxTotal > 0 {
		filled = clamp((total*barCells+maxTotal-1)/maxTotal, 1, barCells)
	}
	green := 0
	if total > 0 {
		green = (filled*added + total/2) / total
	}
	return repltheme.DiffAddStyle.Render(strings.Repeat("▰", green)) +
		repltheme.DiffRemoveStyle.Render(strings.Repeat("▰", filled-green)) +
		repltheme.RuleStyle.Render(strings.Repeat("▱", barCells-filled))
}

func truncateMiddle(path string, width int) string {
	if ansi.StringWidth(path) <= width || width < 5 {
		return ansi.Truncate(path, width, "…")
	}
	keep := width - 1
	head := keep / 3
	tail := keep - head
	return ansi.Truncate(path, head, "") + "…" + ansi.TruncateLeft(path, tail, "")
}

func (p *Panel) renderFooter(full bool) string {
	var hints string
	switch {
	case p.focused && full:
		hints = "↑↓ file · n/p hunk · t tree · @ mention · esc back · ? keys"
	case p.focused:
		hints = "↑↓ file · n/p hunk · @ mention · ^G full · ? keys"
	case full:
		hints = "tab focus panel · ^G hide"
	default:
		hints = "tab focus · ^G full screen"
	}
	return " " + repltheme.ToolMetaStyle.Render(hints)
}

func (p *Panel) Indicator() string {
	if p.repo == nil || len(p.files) == 0 || p.Visible() {
		return ""
	}
	added, removed := p.totals()
	return repltheme.AccentStyle.Render(fmt.Sprintf("◆ %d changed", len(p.files))) +
		" " + renderCounts(added, removed) +
		" " + repltheme.MetaLabelStyle.Render("^G")
}

func PadBlock(block string, width, height int) string {
	lines := strings.Split(block, "\n")
	out := make([]string, height)
	for i := range out {
		line := ""
		if i < len(lines) {
			line = lines[i]
		}
		out[i] = fitLine(line, width)
	}
	return strings.Join(out, "\n")
}
