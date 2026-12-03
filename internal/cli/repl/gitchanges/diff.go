package gitchanges

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"strings"

	udiff "github.com/aymanbagabas/go-udiff"
)

const (
	MaxDiffBytes = 1 << 20
	diffContext  = 3
)

type LineKind uint8

const (
	LineContext LineKind = iota
	LineAdded
	LineRemoved
)

type Line struct {
	Kind LineKind
	Old  int
	New  int
	Text string
}

type Hunk struct {
	OldStart, OldCount int
	NewStart, NewCount int
	Function           string
	GapBefore          int
	Lines              []Line
}

type Diff struct {
	Hunks    []Hunk
	GapAfter int
	Binary   bool
	TooLarge bool
	OldSize  int64
	NewSize  int64
}

func (r *Repo) LoadDiff(ctx context.Context, f File, force bool) (*Diff, error) {
	limit := int64(MaxDiffBytes)
	if force {
		limit = math.MaxInt64
	}
	oldContent, oldSize, err := r.headContent(ctx, f, limit)
	if err != nil {
		return nil, err
	}
	newContent, newSize, err := r.diskContent(f, limit)
	if err != nil {
		return nil, err
	}
	d := &Diff{OldSize: oldSize, NewSize: newSize}
	if isBinary(oldContent) || isBinary(newContent) {
		d.Binary = true
		return d, nil
	}
	if oldSize > limit || newSize > limit {
		d.TooLarge = true
		return d, nil
	}
	buildHunks(d, string(oldContent), string(newContent))
	return d, nil
}

func (r *Repo) headContent(ctx context.Context, f File, limit int64) ([]byte, int64, error) {
	if f.HeadOID == "" {
		return nil, 0, nil
	}
	return r.readBlob(ctx, f.HeadOID, limit)
}

// Non-regular files are not opened: a FIFO or device could block forever.
func (r *Repo) diskContent(f File, limit int64) ([]byte, int64, error) {
	if f.Status == StatusDeleted {
		return nil, 0, nil
	}
	path := r.AbsPath(f.Path)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		return []byte(target), int64(len(target)), err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%s is not a regular file", f.Path)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer file.Close()
	if info.Size() > limit {
		head := make([]byte, binarySniffBytes)
		n, err := io.ReadFull(file, head)
		if err != nil && err != io.ErrUnexpectedEOF {
			return nil, 0, err
		}
		return head[:n], info.Size(), nil
	}
	data, err := io.ReadAll(file)
	return data, int64(len(data)), err
}

func buildHunks(d *Diff, oldContent, newContent string) {
	edits := udiff.Lines(oldContent, newContent)
	unified, err := udiff.ToUnifiedDiff("old", "new", oldContent, edits, diffContext)
	if err != nil {
		return
	}
	oldLines := splitLines(oldContent)
	prevEnd := 0
	for _, uh := range unified.Hunks {
		h := Hunk{OldStart: uh.FromLine, NewStart: uh.ToLine}
		oldLine, newLine := uh.FromLine, uh.ToLine
		for _, l := range uh.Lines {
			text := strings.TrimRight(l.Content, "\r\n")
			switch l.Kind {
			case udiff.Delete:
				h.Lines = append(h.Lines, Line{Kind: LineRemoved, Old: oldLine, Text: text})
				oldLine++
				h.OldCount++
			case udiff.Insert:
				h.Lines = append(h.Lines, Line{Kind: LineAdded, New: newLine, Text: text})
				newLine++
				h.NewCount++
			default:
				h.Lines = append(h.Lines, Line{Kind: LineContext, Old: oldLine, New: newLine, Text: text})
				oldLine++
				newLine++
				h.OldCount++
				h.NewCount++
			}
		}
		h.GapBefore = max(h.OldStart-1-prevEnd, 0)
		h.Function = functionContext(oldLines, h.OldStart-1)
		prevEnd = h.OldStart - 1 + h.OldCount
		d.Hunks = append(d.Hunks, h)
	}
	if len(d.Hunks) > 0 {
		d.GapAfter = max(len(oldLines)-prevEnd, 0)
	}
}

func functionContext(lines []string, index int) string {
	for i := min(index, len(lines)) - 1; i >= 0; i-- {
		line := lines[i]
		if line == "" {
			continue
		}
		c := line[0]
		if c == '_' || c == '$' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			return strings.TrimRight(line, " \t\r{")
		}
	}
	return ""
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}
