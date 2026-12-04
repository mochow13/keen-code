// Package changes implements the REPL's Changes panel: a live view of the
// working tree's git changes shown beside, or instead of, the conversation.
package changes

import (
	tea "charm.land/bubbletea/v2"
	"github.com/mochow13/keen-code/internal/cli/repl/gitchanges"
	replsyntax "github.com/mochow13/keen-code/internal/cli/repl/syntax"
)

const (
	splitMinWidth = 140

	barCells    = 5
	barMinWidth = 44
	tabWidth    = 4
)

type mode uint8

const (
	modeSplit mode = iota
	modeFull
	modeHidden
)

// The zero value is a disabled Panel; use New.
type Panel struct {
	workDir string
	width   int
	height  int

	repo  *gitchanges.Repo
	files []gitchanges.File
	err   error

	// Only one scan runs at a time; new requests run after it finishes.
	scanning  bool
	wantFull  bool
	wantPaths map[string]bool
	markNext  bool

	turnActive    bool
	turnNeedsFull bool
	pendingEdits  map[string]string
	touched       map[string]bool
	follow        bool

	mode       mode
	split      bool
	suspended  bool
	focused    bool
	selected   rowKey
	selIndex   int
	collapsed  map[string]bool
	flat       bool
	help       bool
	listOffset int
	diffOffset int

	diffs map[string]*diffEntry

	rowCache []row
}

type diffEntry struct {
	key    gitchanges.FileKey
	diff   *gitchanges.Diff
	err    error
	forced bool

	renderWidth   int
	themeRevision uint64
	lines         []string
	hunkRows      []int

	// highlighted is width-independent, so resizing reuses it.
	highlighted         []replsyntax.SpanLine
	highlightedRevision uint64
}

// Result tells the host what to do after the panel handled an input.
type Result struct {
	Handled    bool
	Cmd        tea.Cmd
	FocusPanel bool
	FocusInput bool
	Mention    string
	Copy       string
	Notify     string
}

// New returns a disabled panel until OpenCmd finds a repository.
func New(workDir string) Panel {
	return Panel{workDir: workDir, scanning: true}
}

func (p *Panel) Enabled() bool { return p.repo != nil }

// SetSize updates the panel dimensions and reports a split-layout change.
func (p *Panel) SetSize(width, height int) bool {
	p.width, p.height = width, height
	return p.updateSplitLayout()
}

func (p *Panel) updateSplitLayout() bool {
	split := p.SplitVisible()
	changed := split != p.split
	p.split = split
	return changed
}

func (p *Panel) SplitVisible() bool {
	return p.repo != nil && p.mode == modeSplit && p.canSplit()
}

func (p *Panel) canSplit() bool {
	return p.width >= splitMinWidth && len(p.files) > 0
}

func (p *Panel) FullVisible() bool {
	return p.repo != nil && p.mode == modeFull && !p.suspended
}

// Full-screen mode must not cover a prompt in the conversation area.
func (p *Panel) SetSuspended(suspended bool) { p.suspended = suspended }

func (p *Panel) Visible() bool {
	return p.SplitVisible() || p.FullVisible()
}

func (p *Panel) Focused() bool { return p.focused }

// Focus requires the host to blur its own input.
func (p *Panel) Focus() {
	p.focused = true
	p.reconcileSelection()
}

func (p *Panel) Blur() { p.focused = false }

func (p *Panel) OutputWidth() int {
	if p.SplitVisible() {
		return p.width - p.panelWidth() - 1
	}
	return p.width
}

func (p *Panel) panelWidth() int {
	if p.SplitVisible() {
		return (p.width - 1) / 2
	}
	return p.width
}

func (p *Panel) X() int {
	if p.SplitVisible() {
		return p.OutputWidth() + 1
	}
	return 0
}

type layout struct {
	width, height int
	full          bool
	listY         int
	listW, listH  int
	diffX, titleY int
	diffY, diffW  int
	diffH         int
	footerY       int
}

func (l layout) inList(x, y int) bool {
	return y >= l.listY && y < l.listY+l.listH && x >= 0 && x < l.listW
}

func (p *Panel) layoutFor(rowCount int) layout {
	w, h := p.panelWidth(), p.height
	l := layout{width: w, height: h, full: p.FullVisible(), listY: 1, footerY: max(h-1, 0)}
	if l.full {
		l.listW = clamp(w*30/100, 24, 48)
		l.listH = max(h-2, 0)
		l.diffX = l.listW + 1
		l.diffW = max(w-l.diffX, 1)
		l.titleY = 1
		l.diffY = 2
		l.diffH = max(h-3, 0)
		return l
	}
	l.listW, l.diffW = w, w
	maxList := max(3, (h-4)*2/5)
	l.listH = clamp(rowCount, 1, maxList)
	l.titleY = 1 + l.listH
	l.diffY = l.titleY + 1
	l.diffH = max(l.footerY-l.diffY, 0)
	return l
}

func (p *Panel) currentLayout() layout {
	return p.layoutFor(len(p.rows()))
}

func clamp(v, low, high int) int {
	return min(high, max(low, v))
}
