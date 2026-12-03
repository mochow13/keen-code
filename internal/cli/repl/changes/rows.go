package changes

import (
	"sort"
	"strings"
)

type rowKey struct {
	path string
	dir  bool
}

func (k rowKey) isDir() bool { return k.dir }

type row struct {
	key       rowKey
	depth     int
	label     string
	fileIndex int
	collapsed bool
}

type treeNode struct {
	dirs  map[string]*treeNode
	files []int
}

func (p *Panel) rows() []row {
	if p.rowCache == nil && p.repo != nil {
		p.rowCache = p.buildRows()
	}
	return p.rowCache
}

func (p *Panel) invalidateRows() { p.rowCache = nil }

func (p *Panel) buildRows() []row {
	rows := make([]row, 0, len(p.files))
	if p.flat {
		for i, f := range p.files {
			rows = append(rows, row{key: rowKey{path: f.Path}, label: p.repo.DisplayPath(f.Path), fileIndex: i})
		}
		return rows
	}
	root := &treeNode{}
	for i, f := range p.files {
		parts := strings.Split(strings.TrimSuffix(p.repo.DisplayPath(f.Path), "/"), "/")
		node := root
		for _, part := range parts[:len(parts)-1] {
			if node.dirs == nil {
				node.dirs = make(map[string]*treeNode)
			}
			child := node.dirs[part]
			if child == nil {
				child = &treeNode{}
				node.dirs[part] = child
			}
			node = child
		}
		node.files = append(node.files, i)
	}
	return p.appendTreeRows(rows, root, 0, "")
}

func (p *Panel) appendTreeRows(rows []row, node *treeNode, depth int, prefix string) []row {
	names := make([]string, 0, len(node.dirs))
	for name := range node.dirs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		child, label, full := node.dirs[name], name, prefix+name+"/"
		for len(child.files) == 0 && len(child.dirs) == 1 {
			for onlyName, only := range child.dirs {
				label += "/" + onlyName
				full += onlyName + "/"
				child = only
			}
		}
		key := rowKey{path: full, dir: true}
		collapsed := p.collapsed[full]
		rows = append(rows, row{key: key, depth: depth, label: label, fileIndex: -1, collapsed: collapsed})
		if !collapsed {
			rows = p.appendTreeRows(rows, child, depth+1, full)
		}
	}
	for _, i := range node.files {
		f := p.files[i]
		label := f.Path[strings.LastIndex(strings.TrimSuffix(f.Path, "/"), "/")+1:]
		rows = append(rows, row{key: rowKey{path: f.Path}, depth: depth, label: label, fileIndex: i})
	}
	return rows
}

func rowIndex(rows []row, key rowKey) int {
	for i, r := range rows {
		if r.key == key {
			return i
		}
	}
	return -1
}

func (p *Panel) reconcileSelection() {
	rows := p.rows()
	if len(rows) == 0 {
		p.selected, p.selIndex = rowKey{}, 0
		return
	}
	if i := rowIndex(rows, p.selected); i >= 0 {
		p.selIndex = i
	} else {
		i := clamp(p.selIndex, 0, len(rows)-1)
		if p.selected == (rowKey{}) {
			i = firstFileRow(rows)
		}
		p.selected, p.selIndex = rows[i].key, i
		p.diffOffset = 0
	}
	p.ensureSelectionVisible()
}

func firstFileRow(rows []row) int {
	for i, r := range rows {
		if !r.key.isDir() {
			return i
		}
	}
	return 0
}

func (p *Panel) selectRow(key rowKey) {
	if !key.isDir() && p.repo != nil {
		display := p.repo.DisplayPath(key.path)
		for dir := range p.collapsed {
			if strings.HasPrefix(display, dir) {
				delete(p.collapsed, dir)
				p.invalidateRows()
			}
		}
	}
	if key != p.selected {
		p.diffOffset = 0
	}
	p.selected = key
	if i := rowIndex(p.rows(), key); i >= 0 {
		p.selIndex = i
	}
	p.ensureSelectionVisible()
}

func (p *Panel) moveSelection(delta int) {
	rows := p.rows()
	if len(rows) == 0 {
		return
	}
	i := ((p.selIndex+delta)%len(rows) + len(rows)) % len(rows)
	p.selectRow(rows[i].key)
}

func (p *Panel) moveFile(delta int) bool {
	rows := p.rows()
	for i := p.selIndex + delta; i >= 0 && i < len(rows); i += delta {
		if !rows[i].key.isDir() {
			p.selectRow(rows[i].key)
			return true
		}
	}
	return false
}

func (p *Panel) ensureSelectionVisible() {
	l := p.currentLayout()
	if l.listH <= 0 {
		return
	}
	if p.selIndex < p.listOffset {
		p.listOffset = p.selIndex
	}
	if p.selIndex >= p.listOffset+l.listH {
		p.listOffset = p.selIndex - l.listH + 1
	}
	p.clampListOffset()
}

func (p *Panel) clampListOffset() {
	rows := len(p.rows())
	l := p.layoutFor(rows)
	p.listOffset = clamp(p.listOffset, 0, max(rows-l.listH, 0))
}
