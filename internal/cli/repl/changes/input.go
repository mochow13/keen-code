package changes

import (
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// Cycle skips split view in narrow terminals.
func (p *Panel) Cycle() Result {
	if p.repo == nil {
		return Result{}
	}
	if p.suspended {
		return Result{Handled: true}
	}
	p.follow = false
	var r Result
	switch {
	case p.FullVisible():
		p.mode = modeHidden
		r.FocusInput = p.focused
	case p.SplitVisible():
		p.mode = modeFull
		r = p.takeFocus()
	default:
		if p.canSplit() {
			p.mode = modeSplit
		} else {
			p.mode = modeFull
			r = p.takeFocus()
		}
	}
	p.reconcileSelection()
	r.Handled = true
	return r
}

func (p *Panel) takeFocus() Result {
	p.Focus()
	return Result{FocusPanel: true}
}

func (p *Panel) leave() Result {
	if p.FullVisible() {
		if p.canSplit() {
			p.mode = modeSplit
			return Result{Handled: true}
		}
		p.mode = modeHidden
	}
	return Result{Handled: true, FocusInput: true}
}

// HandleKey lets the host handle unrecognized keys.
func (p *Panel) HandleKey(msg tea.KeyPressMsg) Result {
	p.follow = false
	switch msg.String() {
	case "up", "k":
		p.moveSelection(-1)
	case "down", "j":
		p.moveSelection(1)
	case "left", "h":
		p.collapseSelection()
	case "right", "l":
		p.setSelectedDirCollapsed(false)
	case "enter", " ", "space":
		if p.selected.isDir() {
			p.setSelectedDirCollapsed(!p.collapsed[p.selected.path])
			return Result{Handled: true}
		}
		return Result{Handled: true, Cmd: p.ensureSelectedDiff(true)}
	case "n":
		p.jumpHunk(1)
	case "p":
		p.jumpHunk(-1)
	case "pgdown":
		p.scrollDiff(max(p.currentLayout().diffH/2, 1))
	case "pgup":
		p.scrollDiff(-max(p.currentLayout().diffH/2, 1))
	case "shift+down":
		p.scrollDiff(1)
	case "shift+up":
		p.scrollDiff(-1)
	case "home":
		p.diffOffset = 0
	case "end":
		p.diffOffset = p.maxDiffOffset()
	case "t":
		p.flat = !p.flat
		p.invalidateRows()
		p.reconcileSelection()
	case "r":
		p.RequestFullScan()
	case "?":
		p.help = !p.help
	case "y":
		return Result{Handled: true, Copy: p.selectedDisplayPath()}
	case "@":
		if path := p.selectedDisplayPath(); path != "" {
			return Result{Handled: true, Mention: sanitize(path), FocusInput: true}
		}
	case "o":
		return p.openInEditor()
	case "esc":
		return p.leave()
	default:
		return Result{}
	}
	return Result{Handled: true}
}

func (p *Panel) setSelectedDirCollapsed(collapsed bool) {
	if !p.selected.isDir() {
		return
	}
	if p.collapsed == nil {
		p.collapsed = make(map[string]bool)
	}
	if collapsed {
		p.collapsed[p.selected.path] = true
	} else {
		delete(p.collapsed, p.selected.path)
	}
	p.invalidateRows()
	p.reconcileSelection()
}

func (p *Panel) collapseSelection() {
	if p.selected.isDir() && !p.collapsed[p.selected.path] {
		p.setSelectedDirCollapsed(true)
		return
	}
	rows := p.rows()
	if p.selIndex >= len(rows) {
		return
	}
	depth := rows[p.selIndex].depth
	for i := p.selIndex - 1; i >= 0; i-- {
		if rows[i].key.isDir() && rows[i].depth < depth {
			p.selectRow(rows[i].key)
			return
		}
	}
}

func (p *Panel) selectedDisplayPath() string {
	if p.repo == nil || p.selected == (rowKey{}) {
		return ""
	}
	if !p.selected.isDir() {
		return p.repo.DisplayPath(p.selected.path)
	}
	return p.selected.path
}

func (p *Panel) openInEditor() Result {
	if p.selected == (rowKey{}) || p.selected.isDir() || p.repo == nil {
		return Result{Handled: true}
	}
	editor := strings.Fields(os.Getenv("VISUAL"))
	if len(editor) == 0 {
		editor = strings.Fields(os.Getenv("EDITOR"))
	}
	if len(editor) == 0 {
		return Result{Handled: true, Notify: "Set $EDITOR to open files"}
	}
	cmd, err := editorCmd(editor, p.repo.AbsPath(p.selected.path))
	if err != nil {
		return Result{Handled: true, Notify: "Could not open editor: " + err.Error()}
	}
	return Result{Handled: true, Cmd: cmd}
}

func (p *Panel) selectedDiff() *diffEntry {
	if p.selected.isDir() {
		return nil
	}
	if entry := p.diffs[p.selected.path]; entry != nil && entry.diff != nil {
		return entry
	}
	return nil
}

func (p *Panel) diffLineCount() int {
	if entry := p.selectedDiff(); entry != nil {
		lines, _ := p.diffBody(entry, p.currentLayout().diffW)
		return len(lines)
	}
	return 0
}

func (p *Panel) scrollDiff(delta int) {
	p.diffOffset += delta
	p.clampDiffOffset()
}

func (p *Panel) maxDiffOffset() int {
	return max(p.diffLineCount()-p.currentLayout().diffH, 0)
}

func (p *Panel) clampDiffOffset() {
	p.diffOffset = clamp(p.diffOffset, 0, p.maxDiffOffset())
}

// jumpHunk moves to the adjacent file when no further hunk exists.
func (p *Panel) jumpHunk(direction int) {
	if entry := p.selectedDiff(); entry != nil {
		_, hunkRows := p.diffBody(entry, p.currentLayout().diffW)
		if direction > 0 {
			limit := p.maxDiffOffset()
			for _, row := range hunkRows {
				if row > p.diffOffset {
					if row <= limit {
						p.diffOffset = row
						return
					}
					p.diffOffset = limit
					break
				}
			}
		} else {
			for i := len(hunkRows) - 1; i >= 0; i-- {
				if hunkRows[i] < p.diffOffset {
					p.diffOffset = hunkRows[i]
					return
				}
			}
		}
	}
	p.moveFile(direction)
}

func (p *Panel) Contains(x, y int) bool {
	return p.Visible() && y >= 0 && y < p.height && x >= p.X() && x < p.width
}

func (p *Panel) Click(x, y int) Result {
	x -= p.X()
	rows := p.rows()
	l := p.layoutFor(len(rows))
	p.follow = false
	r := Result{Handled: true, FocusPanel: !p.focused}
	if !p.focused {
		p.Focus()
	}
	if l.inList(x, y) {
		i := p.listOffset + y - l.listY
		if i < len(rows) {
			p.selectRow(rows[i].key)
			if rows[i].key.isDir() {
				p.setSelectedDirCollapsed(!rows[i].collapsed)
			}
		}
	}
	return r
}

func (p *Panel) Wheel(x, y, delta int) {
	if p.currentLayout().inList(x-p.X(), y) {
		p.listOffset += delta
		p.clampListOffset()
		return
	}
	p.scrollDiff(delta)
}
