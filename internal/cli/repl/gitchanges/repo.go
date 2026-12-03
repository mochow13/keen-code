// Package gitchanges reads working-tree changes from git for the REPL's
// Changes panel. Everything comes from the git CLI and the files on disk; it
// never writes to the repository or its index.
package gitchanges

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const commandTimeout = 30 * time.Second

type Repo struct {
	root   string
	prefix string

	hasHead atomic.Bool

	// Size and mtime avoid rereading unchanged untracked files.
	countsMu sync.Mutex
	counts   map[string]lineCount
}

type lineCount struct {
	size    int64
	modTime time.Time
	lines   int
	binary  bool
}

func Open(ctx context.Context, workDir string) (*Repo, error) {
	out, err := runGit(ctx, workDir, "rev-parse", "--show-toplevel", "--show-prefix")
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	if len(lines) == 0 || lines[0] == "" {
		return nil, errors.New("gitchanges: not a git work tree")
	}
	prefix := ""
	if len(lines) > 1 {
		prefix = lines[1]
	}
	return &Repo{root: filepath.Clean(lines[0]), prefix: prefix, counts: make(map[string]lineCount)}, nil
}

// RepoPath rejects paths outside the scoped working directory.
func (r *Repo) RepoPath(workDir, path string) (string, bool) {
	if path == "" {
		return "", false
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(workDir, path)
	}
	path = filepath.Clean(path)
	// git reports the root with symlinks resolved (e.g. /var → /private/var on
	// macOS). Resolve only the directory: a symlinked file is tracked as itself.
	if dir, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		path = filepath.Join(dir, filepath.Base(path))
	}
	rel, err := filepath.Rel(r.root, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	if !strings.HasPrefix(rel, r.prefix) {
		return "", false
	}
	return rel, true
}

func (r *Repo) DisplayPath(repoPath string) string {
	return strings.TrimPrefix(repoPath, r.prefix)
}

func (r *Repo) AbsPath(repoPath string) string {
	return filepath.Join(r.root, filepath.FromSlash(strings.TrimSuffix(repoPath, "/")))
}

func (r *Repo) scopePathspec() string {
	if r.prefix == "" {
		return "."
	}
	return literalPathspec(r.prefix)
}

func (r *Repo) git(ctx context.Context, args ...string) ([]byte, error) {
	return runGit(ctx, r.root, args...)
}

func literalPathspec(path string) string {
	return ":(literal)" + path
}

func (r *Repo) readBlob(ctx context.Context, oid string, limit int64) ([]byte, int64, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := gitCommand(ctx, r.root, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(oid + "\n")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, 0, err
	}
	if err := cmd.Start(); err != nil {
		return nil, 0, fmt.Errorf("git cat-file: %w", err)
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()
	out := bufio.NewReader(stdout)
	header, err := out.ReadString('\n')
	if err != nil {
		return nil, 0, fmt.Errorf("git cat-file: %w", err)
	}
	fields := strings.Fields(header)
	if len(fields) != 3 {
		return nil, 0, fmt.Errorf("git cat-file: %s", strings.TrimSpace(header))
	}
	size, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil {
		return nil, 0, fmt.Errorf("git cat-file: bad header %q", strings.TrimSpace(header))
	}
	n := size
	if size > limit {
		n = min(size, binarySniffBytes)
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(out, data); err != nil {
		return nil, 0, fmt.Errorf("git cat-file: %w", err)
	}
	return data, size, nil
}

func gitCommand(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	// Optional locks would let a read-only status refresh the index and race
	// with git commands the user or agent is running.
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	return cmd
}

func runGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := gitCommand(ctx, dir, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return nil, fmt.Errorf("git %s: %w", args[0], err)
		}
		return nil, fmt.Errorf("git %s: %s", args[0], msg)
	}
	return out, nil
}
