package changes

import (
	"context"
	"sort"

	tea "charm.land/bubbletea/v2"
	"github.com/mochow13/keen-code/internal/agentcore"
	"github.com/mochow13/keen-code/internal/cli/repl/gitchanges"
)

type openedMsg struct {
	repo  *gitchanges.Repo
	files []gitchanges.File
	err   error
}

type scannedMsg struct {
	paths []string
	files []gitchanges.File
	mark  bool
	err   error
}

type diffMsg struct {
	path string
	key  gitchanges.FileKey
	diff *gitchanges.Diff
	err  error
}

type editorDoneMsg struct{}

func (p *Panel) OpenCmd() tea.Cmd {
	workDir := p.workDir
	return func() tea.Msg {
		repo, err := gitchanges.Open(context.Background(), workDir)
		if err != nil {
			return openedMsg{err: err}
		}
		files, err := repo.Scan(context.Background(), nil)
		return openedMsg{repo: repo, files: files, err: err}
	}
}

func scanCmd(repo *gitchanges.Repo, paths []string, mark bool) tea.Cmd {
	return func() tea.Msg {
		files, err := repo.Scan(context.Background(), paths)
		return scannedMsg{paths: paths, files: files, mark: mark, err: err}
	}
}

func loadDiffCmd(repo *gitchanges.Repo, file gitchanges.File, force bool) tea.Cmd {
	return func() tea.Msg {
		diff, err := repo.LoadDiff(context.Background(), file, force)
		return diffMsg{path: file.Path, key: file.Key(), diff: diff, err: err}
	}
}

func (p *Panel) Update(msg tea.Msg) bool {
	switch msg := msg.(type) {
	case openedMsg:
		p.scanning = false
		if msg.repo != nil {
			p.repo = msg.repo
			p.applyScan(nil, msg.files, false, msg.err)
		}
		return true
	case scannedMsg:
		p.scanning = false
		p.applyScan(msg.paths, msg.files, msg.mark, msg.err)
		return true
	case diffMsg:
		entry := p.diffs[msg.path]
		if entry == nil || entry.key != msg.key {
			return true
		}
		*entry = diffEntry{key: msg.key, diff: msg.diff, err: msg.err, forced: entry.forced}
		p.clampDiffOffset()
		return true
	case editorDoneMsg:
		p.RequestFullScan()
		return true
	case tea.FocusMsg:
		p.RequestFullScan()
	}
	return false
}

// ObserveActivity remembers edit paths from tool-start events because
// subagent tool-end events omit tool input.
func (p *Panel) ObserveActivity(activity agentcore.ToolActivity) {
	call := activity.Event.ToolCall
	if p.repo == nil || call == nil {
		return
	}
	key := activity.RunID + "/" + activity.CallID
	switch activity.Event.Type {
	case agentcore.StreamEventTypeToolStart:
		if path, ok := editedPath(call); ok {
			if p.pendingEdits == nil {
				p.pendingEdits = make(map[string]string)
			}
			p.pendingEdits[key] = path
		}
	case agentcore.StreamEventTypeToolEnd:
		if path, ok := p.pendingEdits[key]; ok {
			delete(p.pendingEdits, key)
			p.addEditedPath(path)
			return
		}
		p.ObserveToolCall(call)
	}
}

// ObserveToolCall treats tool inputs only as refresh hints; git provides the data.
func (p *Panel) ObserveToolCall(toolCall *agentcore.ToolCall) {
	if p.repo == nil || toolCall == nil {
		return
	}
	if path, ok := editedPath(toolCall); ok {
		p.addEditedPath(path)
		return
	}
	switch toolCall.Name {
	case agentcore.ToolNameBash, agentcore.ToolNameCallMCP:
		p.turnNeedsFull = true
	}
}

func editedPath(call *agentcore.ToolCall) (string, bool) {
	if call.Name != agentcore.ToolNameWriteFile && call.Name != agentcore.ToolNameEditFile {
		return "", false
	}
	path, _ := call.Input["path"].(string)
	return path, path != ""
}

func (p *Panel) addEditedPath(path string) {
	repoPath, ok := p.repo.RepoPath(p.workDir, path)
	if !ok {
		return
	}
	if p.wantPaths == nil {
		p.wantPaths = make(map[string]bool)
	}
	p.wantPaths[repoPath] = true
	p.markNext = true
}

func (p *Panel) RequestFullScan() {
	p.requestFullScan(false)
}

func (p *Panel) requestFullScan(mark bool) {
	if p.repo == nil {
		return
	}
	p.wantFull = true
	p.markNext = p.markNext || mark
}

// SetTurnActive schedules a full scan after turns that ran bash or MCP tools.
func (p *Panel) SetTurnActive(active bool) {
	switch {
	case active && !p.turnActive:
		p.turnActive = true
		p.turnNeedsFull = false
		p.touched = nil
		p.pendingEdits = nil
		p.follow = true
	case !active && p.turnActive:
		p.turnActive = false
		p.follow = false
		if p.turnNeedsFull {
			p.turnNeedsFull = false
			p.requestFullScan(true)
		}
	}
}

// Tick starts pending scans and diff loads and reports a split-layout change.
func (p *Panel) Tick() (tea.Cmd, bool) {
	var diff tea.Cmd
	if p.Visible() {
		diff = p.ensureSelectedDiff(false)
	}
	return tea.Batch(p.startScan(), diff), p.updateSplitLayout()
}

func (p *Panel) startScan() tea.Cmd {
	if p.repo == nil || p.scanning || (!p.wantFull && len(p.wantPaths) == 0) {
		return nil
	}
	var paths []string
	if !p.wantFull {
		for path := range p.wantPaths {
			paths = append(paths, path)
		}
		sort.Strings(paths)
	}
	mark := p.turnActive || p.markNext
	p.wantFull, p.wantPaths, p.markNext = false, nil, false
	p.scanning = true
	return scanCmd(p.repo, paths, mark)
}

func (p *Panel) applyScan(paths []string, files []gitchanges.File, mark bool, err error) {
	p.err = err
	if err != nil {
		return
	}
	previous := make(map[string]gitchanges.FileKey, len(p.files))
	for _, f := range p.files {
		previous[f.Path] = f.Key()
	}
	if paths == nil {
		p.files = files
	} else {
		p.files = gitchanges.Merge(p.files, paths, files)
	}
	p.invalidateRows()

	current := make(map[string]gitchanges.FileKey, len(p.files))
	lastTouched := ""
	for _, f := range p.files {
		current[f.Path] = f.Key()
		if mark && previous[f.Path] != f.Key() {
			if p.touched == nil {
				p.touched = make(map[string]bool)
			}
			p.touched[f.Path] = true
			lastTouched = f.Path
		}
	}
	for path, entry := range p.diffs {
		if current[path] != entry.key {
			delete(p.diffs, path)
		}
	}
	for path := range p.touched {
		if _, ok := current[path]; !ok {
			delete(p.touched, path)
		}
	}
	if p.follow && lastTouched != "" {
		p.selectRow(rowKey{path: lastTouched})
	}
	p.reconcileSelection()
}

func (p *Panel) file(path string) (gitchanges.File, bool) {
	i := sort.Search(len(p.files), func(i int) bool { return p.files[i].Path >= path })
	if i < len(p.files) && p.files[i].Path == path {
		return p.files[i], true
	}
	return gitchanges.File{}, false
}

func (p *Panel) ensureSelectedDiff(force bool) tea.Cmd {
	if p.selected.isDir() || p.repo == nil {
		return nil
	}
	file, ok := p.file(p.selected.path)
	if !ok || file.Dir {
		return nil
	}
	key := file.Key()
	entry := p.diffs[p.selected.path]
	if entry != nil && entry.key == key && (!force || entry.forced) {
		return nil
	}
	if p.diffs == nil {
		p.diffs = make(map[string]*diffEntry)
	}
	p.diffs[p.selected.path] = &diffEntry{key: key, forced: force}
	return loadDiffCmd(p.repo, file, force)
}

func (p *Panel) totals() (added, removed int) {
	for _, f := range p.files {
		added += f.Added
		removed += f.Removed
	}
	return added, removed
}
