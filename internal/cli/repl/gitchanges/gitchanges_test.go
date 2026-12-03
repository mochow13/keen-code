package gitchanges

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func gitCmd(t *testing.T, dir string, args ...string) {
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
	gitCmd(t, dir, "init", "-q")
	return dir
}

func commitAll(t *testing.T, dir string) {
	t.Helper()
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-q", "-m", "c")
}

func byPath(files []File) map[string]File {
	m := make(map[string]File, len(files))
	for _, f := range files {
		m[f.Path] = f
	}
	return m
}

func TestOpenOutsideRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	if _, err := Open(context.Background(), t.TempDir()); err == nil {
		t.Fatal("expected error outside a git repository")
	}
}

func TestScanReportsStatusesAndCounts(t *testing.T) {
	dir := newRepo(t)
	writeFile(t, dir, "keep.go", "package a\n")
	writeFile(t, dir, "mod.go", "a\nb\nc\n")
	writeFile(t, dir, "gone.go", "x\ny\n")
	commitAll(t, dir)

	writeFile(t, dir, "mod.go", "a\nB\nc\nd\n")
	if err := os.Remove(filepath.Join(dir, "gone.go")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "new.txt", "1\n2\n3")
	writeFile(t, dir, "staged.go", "s\n")
	gitCmd(t, dir, "add", "staged.go")

	repo, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	files, err := repo.Scan(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := byPath(files)
	if len(got) != 4 {
		t.Fatalf("files = %+v", files)
	}
	check := func(path string, status Status, added, removed int) {
		t.Helper()
		f, ok := got[path]
		if !ok {
			t.Fatalf("missing %s in %+v", path, files)
		}
		if f.Status != status || f.Added != added || f.Removed != removed || !f.CountsKnown {
			t.Fatalf("%s = %+v, want %c +%d -%d", path, f, status, added, removed)
		}
	}
	check("mod.go", StatusModified, 2, 1)
	check("gone.go", StatusDeleted, 0, 2)
	check("new.txt", StatusUntracked, 3, 0)
	check("staged.go", StatusAdded, 1, 0)
}

func TestScanRepoWithoutCommits(t *testing.T) {
	dir := newRepo(t)
	writeFile(t, dir, "a.go", "a\nb\n")
	gitCmd(t, dir, "add", "a.go")
	repo, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	files, err := repo.Scan(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Status != StatusAdded || files[0].Added != 2 {
		t.Fatalf("files = %+v", files)
	}
}

func TestScanIsScopedToWorkingDirectory(t *testing.T) {
	dir := newRepo(t)
	writeFile(t, dir, "root.go", "r\n")
	writeFile(t, dir, "sub/in.go", "i\n")
	repo, err := Open(context.Background(), filepath.Join(dir, "sub"))
	if err != nil {
		t.Fatal(err)
	}
	files, err := repo.Scan(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Path != "sub/in.go" {
		t.Fatalf("files = %+v", files)
	}
	if got := repo.DisplayPath(files[0].Path); got != "in.go" {
		t.Fatalf("display path = %q", got)
	}
	if _, ok := repo.RepoPath(filepath.Join(dir, "sub"), "../root.go"); ok {
		t.Fatal("path outside working directory should be rejected")
	}
	if p, ok := repo.RepoPath(filepath.Join(dir, "sub"), "in.go"); !ok || p != "sub/in.go" {
		t.Fatalf("RepoPath = %q, %v", p, ok)
	}
}

func TestScanUntrackedDirectories(t *testing.T) {
	dir := newRepo(t)
	writeFile(t, dir, "small/a.go", "a\n")
	writeFile(t, dir, "small/b.go", "b\n")
	for i := 0; i < maxExpandedDirFiles+5; i++ {
		writeFile(t, dir, fmt.Sprintf("big/f%03d.txt", i), "x\n")
	}
	repo, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	files, err := repo.Scan(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := byPath(files)
	if _, ok := got["small/a.go"]; !ok {
		t.Fatalf("small dir should expand: %+v", files)
	}
	big, ok := got["big/"]
	if !ok || !big.Dir || big.ChildCount != maxExpandedDirFiles+5 {
		t.Fatalf("big dir should stay collapsed: %+v", files)
	}
}

func TestScanLimitedPathsAndMerge(t *testing.T) {
	dir := newRepo(t)
	writeFile(t, dir, "a.go", "a\n")
	writeFile(t, dir, "b.go", "b\n")
	commitAll(t, dir)
	writeFile(t, dir, "a.go", "a2\n")
	writeFile(t, dir, "b.go", "b2\n")

	repo, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	existing, err := repo.Scan(context.Background(), nil)
	if err != nil || len(existing) != 2 {
		t.Fatalf("existing = %+v, %v", existing, err)
	}

	writeFile(t, dir, "a.go", "a\n")
	writeFile(t, dir, "c.go", "c\n")
	requested := []string{"a.go", "c.go"}
	scanned, err := repo.Scan(context.Background(), requested)
	if err != nil {
		t.Fatal(err)
	}
	merged := Merge(existing, requested, scanned)
	var paths []string
	for _, f := range merged {
		paths = append(paths, f.Path)
	}
	if strings.Join(paths, ",") != "b.go,c.go" {
		t.Fatalf("merged paths = %v", paths)
	}
}

func TestMergeKeepsCollapsedDirectory(t *testing.T) {
	existing := []File{{Path: "big/", Status: StatusUntracked, Dir: true, ChildCount: 60}}
	scanned := []File{{Path: "big/new.go", Status: StatusUntracked}}
	merged := Merge(existing, []string{"big/new.go"}, scanned)
	if len(merged) != 1 || merged[0].Path != "big/" {
		t.Fatalf("merged = %+v", merged)
	}
}

func TestLoadDiff(t *testing.T) {
	dir := newRepo(t)
	var b strings.Builder
	b.WriteString("package a\n\nfunc Foo() {\n")
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&b, "\tline%d()\n", i)
	}
	b.WriteString("}\n")
	writeFile(t, dir, "a.go", b.String())
	commitAll(t, dir)
	writeFile(t, dir, "a.go", strings.Replace(b.String(), "\tline15()\n", "\tchanged()\n", 1))
	writeFile(t, dir, "bin.dat", "a\x00b")

	repo, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	files, err := repo.Scan(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := byPath(files)

	d, err := repo.LoadDiff(context.Background(), got["a.go"], false)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Hunks) != 1 {
		t.Fatalf("hunks = %+v", d.Hunks)
	}
	h := d.Hunks[0]
	if h.Function != "func Foo()" {
		t.Fatalf("function = %q", h.Function)
	}
	if h.GapBefore != 14 || d.GapAfter != 3 {
		t.Fatalf("gaps = %d/%d", h.GapBefore, d.GapAfter)
	}
	var added, removed int
	for _, l := range h.Lines {
		switch l.Kind {
		case LineAdded:
			added++
			if l.Text != "\tchanged()" || l.New != 18 {
				t.Fatalf("added line = %+v", l)
			}
		case LineRemoved:
			removed++
		}
	}
	if added != 1 || removed != 1 {
		t.Fatalf("added=%d removed=%d", added, removed)
	}

	bin := got["bin.dat"]
	if !bin.Binary {
		t.Fatalf("bin.dat should be binary: %+v", bin)
	}
	d, err = repo.LoadDiff(context.Background(), bin, false)
	if err != nil || !d.Binary {
		t.Fatalf("binary diff = %+v, %v", d, err)
	}
}

func TestParseStatusSkipsSubmodulesAndStagedThenDeleted(t *testing.T) {
	out := strings.Join([]string{
		"1 .M N... 100644 100644 100644 aaaa aaaa mod.go",
		"1 AD N... 000000 100644 000000 0000 bbbb ghost.go",
		"1 .M SC.. 160000 160000 160000 cccc cccc sub",
		"? new dir/",
		"? file with space.go",
		"",
	}, "\x00")
	files := parseStatus([]byte(out))
	if len(files) != 3 {
		t.Fatalf("files = %+v", files)
	}
	if files[0].Path != "mod.go" || files[0].Status != StatusModified || files[0].HeadOID != "aaaa" {
		t.Fatalf("mod.go = %+v", files[0])
	}
	if !files[1].Dir || files[1].Path != "new dir/" {
		t.Fatalf("dir = %+v", files[1])
	}
	if files[2].Path != "file with space.go" {
		t.Fatalf("spaced path = %+v", files[2])
	}
}

func TestLoadDiffLargeFiles(t *testing.T) {
	dir := newRepo(t)
	big := strings.Repeat("line\n", MaxDiffBytes/5+10)
	writeFile(t, dir, "big.txt", big)
	writeFile(t, dir, "big.bin", "\x00"+big)

	repo, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	files, err := repo.Scan(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := byPath(files)

	d, err := repo.LoadDiff(context.Background(), got["big.txt"], false)
	if err != nil || !d.TooLarge || d.NewSize != int64(len(big)) || len(d.Hunks) != 0 {
		t.Fatalf("large text diff = %+v, %v", d, err)
	}
	d, err = repo.LoadDiff(context.Background(), got["big.bin"], false)
	if err != nil || !d.Binary {
		t.Fatalf("large binary should be detected from its first bytes: %+v, %v", d, err)
	}
	d, err = repo.LoadDiff(context.Background(), got["big.txt"], true)
	if err != nil || d.TooLarge || len(d.Hunks) != 1 {
		t.Fatalf("forced load should diff the whole file: TooLarge=%v hunks=%d err=%v", d.TooLarge, len(d.Hunks), err)
	}
}

func TestScanRmCachedListsFileOnce(t *testing.T) {
	dir := newRepo(t)
	writeFile(t, dir, "a.go", "a\n")
	commitAll(t, dir)
	gitCmd(t, dir, "rm", "-q", "--cached", "a.go")
	repo, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	files, err := repo.Scan(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Status != StatusDeleted {
		t.Fatalf("files = %+v", files)
	}
}

func TestRepoPathThroughSymlinkedWorkDir(t *testing.T) {
	dir := newRepo(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	repo, err := Open(context.Background(), link)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"a.go", filepath.Join(link, "sub", "b.go")} {
		writeFile(t, dir, "sub/b.go", "b\n")
		if _, ok := repo.RepoPath(link, p); !ok {
			t.Fatalf("hint %q dropped", p)
		}
	}
}

func TestLoadDiffDoesNotFollowSymlinksOrOpenSpecialFiles(t *testing.T) {
	dir := newRepo(t)
	if err := os.Symlink("/dev/zero", filepath.Join(dir, "zero")); err != nil {
		t.Skip(err)
	}
	repo, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	d, err := repo.LoadDiff(context.Background(), File{Path: "zero", Status: StatusUntracked}, false)
	if err != nil || len(d.Hunks) != 1 || d.Hunks[0].Lines[0].Text != "/dev/zero" {
		t.Fatalf("symlink should diff as its target path: %+v, %v", d, err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "fifo"), 0o644); err != nil {
		t.Skip(err)
	}
	if _, err := repo.LoadDiff(context.Background(), File{Path: "fifo", Status: StatusUntracked}, false); err == nil {
		t.Fatal("a FIFO must be refused, not opened")
	}
}

func TestLoadDiffLargeHeadBlobIsNotLoaded(t *testing.T) {
	dir := newRepo(t)
	big := strings.Repeat("line\n", MaxDiffBytes/5+10)
	writeFile(t, dir, "big.txt", big)
	commitAll(t, dir)
	writeFile(t, dir, "big.txt", big+"more\n")
	repo, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	files, err := repo.Scan(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	old, size, err := repo.headContent(context.Background(), files[0], MaxDiffBytes)
	if err != nil || size != int64(len(big)) || len(old) != binarySniffBytes {
		t.Fatalf("head read %d of %d bytes, err %v", len(old), size, err)
	}
	d, err := repo.LoadDiff(context.Background(), files[0], false)
	if err != nil || !d.TooLarge || d.OldSize != int64(len(big)) {
		t.Fatalf("diff = %+v, %v", d, err)
	}
	if d, err = repo.LoadDiff(context.Background(), files[0], true); err != nil || len(d.Hunks) != 1 {
		t.Fatalf("forced diff = %+v, %v", d, err)
	}
}
