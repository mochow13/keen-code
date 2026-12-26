package tools

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/mochow13/keen-code/internal/filesystem"
)

const maxMatchLimit = 1000

type searchConfig struct {
	pattern     string
	regex       *regexp.Regexp
	basePath    string
	includeGlob string
	outputMode  string
}

type searchResult struct {
	files   []string
	matches []map[string]any
	count   int
}

type GrepTool struct {
	guard               *filesystem.Guard
	permissionRequester PermissionRequester
}

func NewGrepTool(guard *filesystem.Guard, permissionRequester PermissionRequester) *GrepTool {
	return &GrepTool{
		guard:               guard,
		permissionRequester: permissionRequester,
	}
}

func (t *GrepTool) Name() string {
	return GrepToolName
}

func (t *GrepTool) Description() string {
	return `Search file contents recursively for a regex.

Use this through the tool API whenever you say you will search, grep, look for references, find definitions, inspect usages, or check where something appears. Do not merely describe searching in assistant text.

- This is the way to find specific content, including inside one large file, log, or data file: set path to that file, then read_file only the matching range with offset and limit.
- Narrow with path and include. Use output_mode=file when you only need candidate files. Results are capped at 1000 matches.
- Escape regex metacharacters for literal searches. Batch related searches in parallel. Do not grep repeatedly to exhaust every match unless asked.
- Matches are grouped under each file as "N:HASH|line", the same LINE:HASH anchors read_file gives, usable directly in edit_file. When a "Paths under <dir>" line leads the result, file paths are relative to that directory.`
}

func (t *GrepTool) InputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"pattern": map[string]any{
				"type":        "string",
				"description": "Regular expression (Go RE2 syntax), e.g. 'fmt\\.Println'",
			},
			"path": map[string]any{
				"type":        "string",
				"description": "Optional file or directory to search (defaults to the working directory)",
			},
			"include": map[string]any{
				"type":        "string",
				"description": "Optional glob filter for file paths, e.g. '*.go' or '**/*.md'",
			},
			"output_mode": map[string]any{
				"type":        "string",
				"enum":        []string{"file", "content"},
				"description": "'content' (default) returns matching lines; 'file' returns only matching file paths",
			},
		},
		"required":             []string{"pattern"},
		"additionalProperties": false,
	}
}

func (t *GrepTool) ValidateInput(_ context.Context, input any) error {
	_, err := t.parseSearchConfig(input)
	return err
}

func (t *GrepTool) Execute(ctx context.Context, input any) (any, error) {
	params := input.(map[string]any)
	pattern := params["pattern"].(string)
	includeGlob, _ := t.extractIncludeGlob(params)
	outputMode, _ := t.extractOutputMode(params)
	config := &searchConfig{
		pattern:     pattern,
		regex:       regexp.MustCompile(pattern),
		basePath:    t.extractBasePath(params),
		includeGlob: includeGlob,
		outputMode:  outputMode,
	}

	resolvedPath, err := t.guard.ResolvePath(config.basePath)
	if err != nil {
		return nil, fmt.Errorf("path resolution failed: %w", err)
	}

	if err := t.checkPermission(ctx, config.basePath, resolvedPath); err != nil {
		return nil, err
	}

	result, err := t.searchFiles(resolvedPath, config)
	if err != nil {
		return nil, err
	}

	return t.formatResult(config, result), nil
}

func (t *GrepTool) parseSearchConfig(input any) (*searchConfig, error) {
	params, ok := input.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("invalid input: expected map[string]any, got %T", input)
	}

	pattern, err := t.extractPattern(params)
	if err != nil {
		return nil, err
	}

	regex, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fmt.Errorf("invalid pattern: %v", err)
	}

	includeGlob, err := t.extractIncludeGlob(params)
	if err != nil {
		return nil, err
	}

	outputMode, err := t.extractOutputMode(params)
	if err != nil {
		return nil, err
	}

	return &searchConfig{
		pattern:     pattern,
		regex:       regex,
		basePath:    t.extractBasePath(params),
		includeGlob: includeGlob,
		outputMode:  outputMode,
	}, nil
}

func (t *GrepTool) extractPattern(params map[string]any) (string, error) {
	patternValue, ok := params["pattern"]
	if !ok {
		return "", missingRequiredParameter(
			GrepToolName,
			"pattern",
			`{"pattern":"<Go/RE2 regular expression>"}`,
			"Use path or include to narrow the search when possible",
		)
	}

	pattern, ok := patternValue.(string)
	if !ok || pattern == "" {
		return "", fmt.Errorf("invalid input: pattern must be a non-empty string")
	}

	return pattern, nil
}

func (t *GrepTool) extractBasePath(params map[string]any) string {
	if pathValue, exists := params["path"]; exists {
		if pathStr, ok := pathValue.(string); ok {
			return pathStr
		}
	}
	return ""
}

func (t *GrepTool) extractIncludeGlob(params map[string]any) (string, error) {
	includeValue, exists := params["include"]
	if !exists {
		return "", nil
	}

	includeStr, ok := includeValue.(string)
	if !ok || includeStr == "" {
		return "", nil
	}

	if !doublestar.ValidatePattern(includeStr) {
		return "", fmt.Errorf("invalid include: malformed glob pattern %q", includeStr)
	}

	return includeStr, nil
}

func (t *GrepTool) extractOutputMode(params map[string]any) (string, error) {
	modeValue, exists := params["output_mode"]
	if !exists {
		return "content", nil
	}

	modeStr, ok := modeValue.(string)
	if !ok {
		return "content", nil
	}

	switch modeStr {
	case "file", "content":
		return modeStr, nil
	default:
		return "", fmt.Errorf("invalid output_mode: %q (must be 'file' or 'content')", modeStr)
	}
}

func (t *GrepTool) checkPermission(ctx context.Context, basePath, resolvedPath string) error {
	permission := t.guard.CheckPath(resolvedPath, "read")

	switch permission {
	case filesystem.PermissionDenied:
		return fmt.Errorf("permission denied by policy: path %q is blocked", basePath)
	case filesystem.PermissionPending:
		return t.requestPermission(ctx, basePath, resolvedPath)
	}

	return nil
}

func (t *GrepTool) requestPermission(ctx context.Context, basePath, resolvedPath string) error {
	if t.permissionRequester == nil {
		return fmt.Errorf("permission denied: user approval required but not available")
	}

	allowed, err := t.permissionRequester.RequestPermission(ctx, t.Name(), basePath, resolvedPath, false)
	if err != nil {
		return fmt.Errorf("permission request failed: %w", err)
	}

	if !allowed {
		return fmt.Errorf("permission denied by user: read access rejected for path %q", basePath)
	}

	return nil
}

func (t *GrepTool) searchFiles(basePath string, config *searchConfig) (*searchResult, error) {
	searcher := &fileSearcher{
		guard:      t.guard,
		basePath:   basePath,
		config:     config,
		result:     &searchResult{},
		matchLimit: maxMatchLimit,
	}

	err := filepath.WalkDir(basePath, searcher.walkFn)
	if err != nil {
		return nil, fmt.Errorf("search failed: %w", err)
	}

	return searcher.result, nil
}

type fileSearcher struct {
	guard      *filesystem.Guard
	basePath   string
	config     *searchConfig
	result     *searchResult
	matchLimit int
}

func (s *fileSearcher) walkFn(path string, d fs.DirEntry, err error) error {
	if err != nil {
		return err
	}

	if d.IsDir() {
		return s.handleDirectory(path)
	}

	return s.handleFile(path)
}

func (s *fileSearcher) handleDirectory(path string) error {
	if s.guard.IsBlocked(path) {
		return fs.SkipDir
	}
	return nil
}

func (s *fileSearcher) handleFile(path string) error {
	if s.guard.IsBlocked(path) {
		return nil
	}

	if !s.matchesIncludeGlob(path) {
		return nil
	}

	matches, err := s.searchInFile(path)
	if err != nil || len(matches) == 0 {
		return nil
	}

	return s.addMatches(path, matches)
}

func (s *fileSearcher) matchesIncludeGlob(path string) bool {
	if s.config.includeGlob == "" {
		return true
	}

	relPath, err := filepath.Rel(s.basePath, path)
	if err != nil {
		return false
	}

	matched, err := doublestar.Match(s.config.includeGlob, filepath.ToSlash(relPath))
	if err != nil {
		return false
	}

	return matched
}

func (s *fileSearcher) addMatches(path string, matches []map[string]any) error {
	if s.config.outputMode == "file" {
		return s.addFileMatch(path)
	}
	return s.addContentMatches(matches)
}

func (s *fileSearcher) addFileMatch(path string) error {
	if s.result.count >= s.matchLimit {
		return fmt.Errorf("search too broad: found more than %d matches", s.matchLimit)
	}
	s.result.files = append(s.result.files, path)
	s.result.count++
	return nil
}

func (s *fileSearcher) addContentMatches(matches []map[string]any) error {
	for _, m := range matches {
		if s.result.count >= s.matchLimit {
			return fmt.Errorf("search too broad: found more than %d matches", s.matchLimit)
		}
		s.result.matches = append(s.result.matches, m)
		s.result.count++
	}
	return nil
}

func (s *fileSearcher) searchInFile(path string) ([]map[string]any, error) {
	content, err := readFileContent(path)
	if err != nil {
		return nil, nil
	}

	return s.scanContentForMatches(path, content)
}

func (s *fileSearcher) scanContentForMatches(path string, content []byte) ([]map[string]any, error) {
	var matches []map[string]any
	scanner := bufio.NewScanner(bytes.NewReader(content))
	lineNumber := 0

	for scanner.Scan() {
		lineNumber++
		line := scanner.Text()

		if s.config.regex.MatchString(line) {
			if s.config.outputMode == "file" {
				return []map[string]any{{}}, nil
			}
			matches = append(matches, map[string]any{
				"file":        path,
				"line_number": lineNumber,
				"line":        line,
				"line_hash":   computeLineHash([]byte(line)),
			})
		}
	}

	return matches, nil
}

func (t *GrepTool) formatResult(config *searchConfig, result *searchResult) any {
	if config.outputMode == "file" {
		return map[string]any{"files": result.files}
	}
	return map[string]any{"matches": result.matches}
}
