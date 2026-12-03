package gitchanges

import (
	"bytes"
	"context"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Status byte

const (
	StatusModified  Status = 'M'
	StatusAdded     Status = 'A'
	StatusDeleted   Status = 'D'
	StatusUntracked Status = '?'
	StatusConflict  Status = 'U'
)

const (
	maxCountBytes       = 1 << 20
	maxExpandedDirFiles = 50
	maxDirChildren      = 200
	numstatBatchSize    = 500
	binarySniffBytes    = 8000
)

type File struct {
	Path        string
	Status      Status
	HeadOID     string
	Added       int
	Removed     int
	CountsKnown bool
	Binary      bool
	Dir         bool
	ChildCount  int
	Children    []string
	Size        int64
	ModTime     time.Time
}

type FileKey struct {
	status     Status
	headOID    string
	size       int64
	modTime    int64
	added      int
	removed    int
	childCount int
}

func (f File) Key() FileKey {
	return FileKey{
		status:     f.Status,
		headOID:    f.HeadOID,
		size:       f.Size,
		modTime:    f.ModTime.UnixNano(),
		added:      f.Added,
		removed:    f.Removed,
		childCount: f.ChildCount,
	}
}

func (r *Repo) Scan(ctx context.Context, paths []string) ([]File, error) {
	args := []string{"status", "--porcelain=v2", "-z", "--untracked-files=normal", "--no-renames", "--ignore-submodules=all", "--"}
	if len(paths) == 0 {
		args = append(args, r.scopePathspec())
	} else {
		for _, p := range paths {
			args = append(args, literalPathspec(p))
		}
	}
	out, err := r.git(ctx, args...)
	if err != nil {
		return nil, err
	}
	files := parseStatus(out)
	files, err = r.expandUntrackedDirs(ctx, files)
	if err != nil {
		return nil, err
	}
	if err := r.fillTrackedCounts(ctx, files); err != nil {
		return nil, err
	}
	for i := range files {
		r.fillFileInfo(&files[i])
	}
	if len(paths) == 0 {
		r.pruneCounts(files)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

func Merge(existing []File, requested []string, scanned []File) []File {
	req := make(map[string]bool, len(requested))
	for _, p := range requested {
		req[p] = true
	}
	var dirs []string
	merged := make([]File, 0, len(existing)+len(scanned))
	for _, f := range existing {
		if req[f.Path] {
			continue
		}
		merged = append(merged, f)
		if f.Dir {
			dirs = append(dirs, f.Path)
		}
	}
	for _, f := range scanned {
		if f.Status == StatusUntracked && underAny(f.Path, dirs) {
			continue
		}
		merged = append(merged, f)
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].Path < merged[j].Path })
	return merged
}

func underAny(path string, dirs []string) bool {
	for _, d := range dirs {
		if strings.HasPrefix(path, d) {
			return true
		}
	}
	return false
}

func parseStatus(out []byte) []File {
	var files, untracked []File
	for _, record := range bytes.Split(out, []byte{0}) {
		rec := string(record)
		if len(rec) < 2 {
			continue
		}
		switch rec[0] {
		case '1':
			if f, ok := parseChanged(rec); ok {
				files = append(files, f)
			}
		case 'u':
			fields := strings.SplitN(rec, " ", 11)
			if len(fields) == 11 && !isSubmodule(fields[2]) {
				files = append(files, File{Path: fields[10], Status: StatusConflict})
			}
		case '?':
			path := rec[2:]
			untracked = append(untracked, File{Path: path, Status: StatusUntracked, Dir: strings.HasSuffix(path, "/")})
		}
	}
	// `git rm --cached f` reports f both as a staged deletion and as
	// untracked. Show it once, as what a commit would record: the deletion.
	tracked := make(map[string]bool, len(files))
	for _, f := range files {
		tracked[f.Path] = true
	}
	for _, f := range untracked {
		if !tracked[f.Path] {
			files = append(files, f)
		}
	}
	return files
}

// parseChanged parses "1 XY sub mH mI mW hH hI path".
// --no-renames, so rename records ("2 …") never occur.
func parseChanged(rec string) (File, bool) {
	fields := strings.SplitN(rec, " ", 9)
	if len(fields) != 9 || len(fields[1]) != 2 || isSubmodule(fields[2]) {
		return File{}, false
	}
	x, y := fields[1][0], fields[1][1]
	f := File{Path: fields[8], HeadOID: fields[6]}
	if strings.Trim(f.HeadOID, "0") == "" {
		f.HeadOID = ""
	}
	switch {
	case x == 'A' && y == 'D':
		return File{}, false
	case x == 'D' || y == 'D':
		f.Status = StatusDeleted
	case x == 'A':
		f.Status = StatusAdded
	default:
		f.Status = StatusModified
	}
	return f, true
}

func isSubmodule(field string) bool {
	return strings.HasPrefix(field, "S")
}

func (r *Repo) expandUntrackedDirs(ctx context.Context, files []File) ([]File, error) {
	var dirs []string
	for _, f := range files {
		if f.Dir {
			dirs = append(dirs, f.Path)
		}
	}
	if len(dirs) == 0 {
		return files, nil
	}
	args := []string{"ls-files", "--others", "--exclude-standard", "-z", "--"}
	for _, d := range dirs {
		args = append(args, literalPathspec(d))
	}
	out, err := r.git(ctx, args...)
	if err != nil {
		return nil, err
	}
	children := make(map[string][]string, len(dirs))
	for _, rec := range bytes.Split(out, []byte{0}) {
		path := string(rec)
		if path == "" {
			continue
		}
		for _, d := range dirs {
			if strings.HasPrefix(path, d) {
				children[d] = append(children[d], path)
				break
			}
		}
	}
	expanded := make([]File, 0, len(files))
	for _, f := range files {
		if !f.Dir {
			expanded = append(expanded, f)
			continue
		}
		kids := children[f.Path]
		if len(kids) <= maxExpandedDirFiles {
			for _, k := range kids {
				expanded = append(expanded, File{Path: k, Status: StatusUntracked})
			}
			continue
		}
		sort.Strings(kids)
		f.ChildCount = len(kids)
		f.Children = kids[:min(len(kids), maxDirChildren)]
		expanded = append(expanded, f)
	}
	return expanded, nil
}

func (r *Repo) fillTrackedCounts(ctx context.Context, files []File) error {
	index := make(map[string]int)
	var paths []string
	for i, f := range files {
		if f.Status == StatusModified || f.Status == StatusAdded || f.Status == StatusDeleted {
			index[f.Path] = i
			paths = append(paths, f.Path)
		}
	}
	if len(paths) == 0 {
		return nil
	}
	base, err := r.diffBase(ctx)
	if err != nil {
		return err
	}
	for start := 0; start < len(paths); start += numstatBatchSize {
		batch := paths[start:min(start+numstatBatchSize, len(paths))]
		args := []string{"diff", "--numstat", "-z", "--no-renames", "--ignore-submodules=all", base, "--"}
		for _, p := range batch {
			args = append(args, literalPathspec(p))
		}
		out, err := r.git(ctx, args...)
		if err != nil {
			r.hasHead.Store(false)
			return err
		}
		for rec := range bytes.SplitSeq(out, []byte{0}) {
			parts := strings.SplitN(string(rec), "\t", 3)
			if len(parts) != 3 {
				continue
			}
			i, ok := index[parts[2]]
			if !ok {
				continue
			}
			if parts[0] == "-" && parts[1] == "-" {
				files[i].Binary = true
				continue
			}
			files[i].Added, _ = strconv.Atoi(parts[0])
			files[i].Removed, _ = strconv.Atoi(parts[1])
			files[i].CountsKnown = true
		}
	}
	return nil
}

func (r *Repo) diffBase(ctx context.Context) (string, error) {
	if r.hasHead.Load() {
		return "HEAD", nil
	}
	if _, err := r.git(ctx, "rev-parse", "--verify", "-q", "HEAD"); err == nil {
		r.hasHead.Store(true)
		return "HEAD", nil
	}
	out, err := r.git(ctx, "hash-object", "-t", "tree", os.DevNull)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func (r *Repo) fillFileInfo(f *File) {
	abs := r.AbsPath(f.Path)
	info, err := os.Lstat(abs)
	if err != nil {
		return
	}
	f.Size, f.ModTime = info.Size(), info.ModTime()
	if f.Status != StatusUntracked || f.Dir || !info.Mode().IsRegular() || info.Size() > maxCountBytes {
		return
	}
	c, ok := r.cachedCount(f.Path, f.Size, f.ModTime)
	if !ok {
		data, err := os.ReadFile(abs)
		if err != nil {
			return
		}
		c = lineCount{size: f.Size, modTime: f.ModTime, binary: isBinary(data)}
		if !c.binary {
			c.lines = countLines(data)
		}
		r.storeCount(f.Path, c)
	}
	if c.binary {
		f.Binary = true
		return
	}
	f.Added, f.CountsKnown = c.lines, true
}

func (r *Repo) cachedCount(path string, size int64, modTime time.Time) (lineCount, bool) {
	r.countsMu.Lock()
	defer r.countsMu.Unlock()
	c, ok := r.counts[path]
	return c, ok && c.size == size && c.modTime.Equal(modTime)
}

func (r *Repo) storeCount(path string, c lineCount) {
	r.countsMu.Lock()
	defer r.countsMu.Unlock()
	if r.counts == nil {
		r.counts = make(map[string]lineCount)
	}
	r.counts[path] = c
}

func (r *Repo) pruneCounts(files []File) {
	listed := make(map[string]bool, len(files))
	for _, f := range files {
		listed[f.Path] = true
	}
	r.countsMu.Lock()
	defer r.countsMu.Unlock()
	for path := range r.counts {
		if !listed[path] {
			delete(r.counts, path)
		}
	}
}

func isBinary(data []byte) bool {
	return bytes.IndexByte(data[:min(len(data), binarySniffBytes)], 0) >= 0
}

func countLines(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	n := bytes.Count(data, []byte{'\n'})
	if data[len(data)-1] != '\n' {
		n++
	}
	return n
}
