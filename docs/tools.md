# Tools

Keen Code provides a set of built-in tools that the LLM can use to interact with the codebase. Tools are registered in a central registry and exposed to the LLM with their schemas.

## Tool Registry

```go
// internal/tools/tool.go
type Tool interface {
    Name() string
    Description() string
    InputSchema() map[string]any
    Execute(ctx context.Context, input any) (any, error)
}

type Registry struct {
    tools map[string]Tool
}
```

The registry manages all available tools and converts them to provider-specific tool formats (Anthropic, OpenAI, etc.).

## Available Tools

| Tool | Purpose | Key Parameters |
|------|---------|----------------|
| `read_file` | Read file contents | `path`, `offset`, `limit` |
| `write_file` | Create/overwrite files | `path`, `content` |
| `edit_file` | Exact text replacements | `path`, `edits` |
| `glob` | Find files by pattern | `pattern`, `path` |
| `grep` | Search file contents | `pattern`, `path`, `include` |
| `bash` | Execute shell commands | `command`, `isDangerous`, `summary` |
| `web_fetch` | Fetch content from a URL | `url` |
| `todo_write` | Create or update the agent's task list | `todos` |
| `call_mcp_tool` | Call a tool on an MCP server | `server`, `tool`, `arguments` |
| `delegate_task` | Delegate a task to a configured subagent | `profile`, `task` |

## read_file

Reads a UTF-8 text file with permission checks and validation.

```go
type ReadFileTool struct {
    guard               *filesystem.Guard
    permissionRequester PermissionRequester
}
```

**Parameters:**
- `path` (string, required): Absolute or relative path to the file
- `offset` (integer, optional): 1-based line number to start reading from (defaults to 1)
- `limit` (integer, optional): Maximum number of lines to return (defaults to 1000)

Each call returns at most `limit` lines and at most 32 KB of formatted output, always at least one line. The description steers the model toward surgical retrieval: `grep` (which also accepts a single file as `path`) to locate content, then a narrow `offset`/`limit` read, rather than reading a whole large file, log, or data file.

**Validation:**
- File must be valid UTF-8 text
- File must be under 25MB; `offset` and `limit` bound returned lines, not the initial file-size check
- Binary files are rejected
- Long lines are truncated to 1000 runes to keep tool results bounded

Every displayed line is prefixed with `N|`, its 1-based line number. A terminal line ending creates no extra empty line, and a CRLF `\r` is not displayed.

**Returns:**
```json
{
  "content": "1|package main\n2|\n3|import \"fmt\"",
  "offset": 1,
  "bytes_read": 34,
  "lines_read": 3,
  "total_lines": 10,
  "truncated": true,
  "next_offset": 4
}
```

`next_offset` is present only when `truncated` is true. This map drives the UI. The model instead receives plain text, the `content` lines without JSON escaping, plus a footer when the read was partial, for example `[Showing lines 1-3 of 10. Use offset=4 to continue, or grep for the specific content you need.]`.

Files under `~/.keen/bash/` can be read without an extra permission prompt. Use the returned `stdout_file` and `stderr_file` paths from `bash` rather than guessing artifact names.

## write_file

Creates a new file or overwrites existing content.

```go
type WriteFileTool struct {
    guard               *filesystem.Guard
    diffEmitter         DiffEmitter
    permissionRequester PermissionRequester
}
```

**Parameters:**
- `path` (string, required): Target file path
- `content` (string, required): Content to write

**Behavior:**
- Creates parent directories if needed
- Overwrites existing files completely
- Emits diff for display via `DiffEmitter`

**Returns:**
```json
{
  "created": true
}
```

## edit_file

Edits an existing file by exact text replacement.

```go
type EditFileTool struct {
    guard               *filesystem.Guard
    diffEmitter         DiffEmitter
    permissionRequester PermissionRequester
}
```

**Parameters:**
- `path` (string, required): Target file path
- `edits` (array, required, non-empty): `{old_text, new_text}` replacements for this one file

**Behavior:**
- File must already exist
- Every `old_text` is matched against the original file, not applied in sequence. Each must be non-empty, match exactly one place, and not overlap another edit; otherwise the whole call fails and nothing is written
- Matching is exact; for a CRLF file, `\n` in `old_text`/`new_text` matches and writes `\r\n`
- An edit set that leaves the file unchanged is rejected
- The final content is written atomically (temporary file + rename)
- A full-file unified diff is emitted via `DiffEmitter` before any permission prompt and before writing
- Memory files are secret-scanned before permission and writing

**Example:**

```json
{
  "path": "internal/tools/example.go",
  "edits": [
    {"old_text": "\treturn name", "new_text": "\treturn fmt.Sprintf(\"Hello, %s!\", name)"},
    {"old_text": "// TODO: remove\n", "new_text": ""}
  ]
}
```

**Errors** name the failing edit:

```
Error: edits[1]: old_text matches 2 places; add surrounding lines to make it unique
```

**Returns:**
```json
{
  "edited": true
}
```

## glob

Finds files matching a glob pattern.

```go
type GlobTool struct {
    guard               *filesystem.Guard
    permissionRequester PermissionRequester
}
```

**Parameters:**
- `pattern` (string, required): Glob pattern (e.g., `*.go`, `**/*.md`)
- `path` (string, optional): Base directory (defaults to working directory)

**Limits:**
- Stops at 200 files and sets `truncated: true`; the model is told to narrow the pattern or path

**Returns:**
```json
{
  "files": ["/project/main.go", "/project/pkg/foo.go"]
}
```

## grep

Searches file contents using regular expressions.

```go
type GrepTool struct {
    guard               *filesystem.Guard
    permissionRequester PermissionRequester
}
```

**Parameters:**
- `pattern` (string, required): Regex pattern (Go/RE2 syntax)
- `path` (string, optional): Base directory
- `include` (string, optional): Glob filter for file types
- `output_mode` (string, optional): `"file"` or `"content"` (default)

**Limits:**
- Stops at 100 matches (or matching files) and sets `truncated: true`
- The text sent to the model is capped at 32 KB, ending with a note on how to narrow the search

**Returns (content mode):**
```json
{
  "matches": [
    {"file": "/project/main.go", "line_number": 10, "line": "func foo() {"},
    {"file": "/project/main.go", "line_number": 25, "line": "func foo() error {"}
  ]
}
```

This map drives the UI. The model receives plain text instead: matches grouped under each file as `N|line`, with paths relative to a leading `Paths under <dir>` line when the paths share a directory, and match lines over 500 characters shortened:

```
Paths under /project/
main.go
10|func foo() {
25|func foo() error {
```

`glob` results and grep's `file` mode use the same header with one path per line, and `bash` results reach the model as `exit_code: N` followed by the raw stdout and, when present, `stderr:` and its output.

## bash

Executes shell commands with timeout and bounded inline output. Large stdout is saved to an artifact file so the model can inspect it later without flooding the prompt.

The REPL shows the last 16 lines of each command's output, cutting lines longer than 200 characters; press Ctrl+O to expand every bash block to its last 200 lines and 2,000 characters per line, and again to collapse.

```go
type BashTool struct {
    guard               *filesystem.Guard
    permissionRequester PermissionRequester
}
```

**Parameters:**
- `command` (string, required): Bash command to execute
- `isDangerous` (boolean, optional): Always prompts for permission if true
- `summary` (string, optional): Brief description for the UI

**Limits:**
- Timeout: 300 seconds
- Inline output: 32KB max per stream before truncation
- Truncated output preview: the first 4KB and last 24KB, cut on line boundaries, with omitted line and byte counts. The tail gets most of the budget because failures and summaries usually appear at the end
- Full truncated stdout is written to randomly named files under `~/.keen/bash/`, such as `keen-bash-*.stdout`
- Stderr is returned only when the command exits non-zero; large captured stderr may be saved to `stderr_file`

When `truncated` is true, the agent should not rerun the same broad command just to see more output. It should inspect any returned `stdout_file` or `stderr_file` with `read_file` using targeted `offset`/`limit` values, or use `grep` for targeted follow-up.

**Dangerous commands (always prompt):**
- File removal (`rm`, `rm -rf`)
- Git operations that modify repo (`git commit`, `git push`, `git reset`, `git rebase`)
- Process termination (`kill`)
- System modifications

**Returns:**
```json
{
  "exit_code": 0,
  "stdout": "PASS\nok      github.com/user/keen-code    0.015s",
  "truncated": false
}
```

**Returns (truncated output):**
```json
{
  "exit_code": 0,
  "stdout": "first preview...\n\n... (20480 lines, 1048576 bytes omitted; full stdout saved to /Users/alice/.keen/bash/keen-bash-abc123.stdout) ...\n\nlast preview...",
  "truncated": true,
  "stdout_file": "/Users/alice/.keen/bash/keen-bash-abc123.stdout"
```

## todo_write

Replaces the agent's task list for multi-step work. Each call sends the complete, ordered list; an empty list clears it. The REPL shows the list in a compact panel above the input (Ctrl+T collapses it), the spinner shows the active task, and the list is restored on session resume and carried across context compaction. Subagents do not get this tool.

**Parameters:**
- `todos` (array, required, at most 30): items with
  - `content` (string): imperative description, e.g. "Run the tests"
  - `status` (string): `pending`, `in_progress`, or `completed`; at most one item may be `in_progress`

## web_fetch

Fetches content from a URL and returns it as text.

```go
type WebFetchTool struct{}
```

**Parameters:**
- `url` (string, required): The URL to fetch

**Behavior:**
- HTML pages are automatically converted to Markdown for readability
- Other content types (JSON, plain text, XML) are returned as-is
- JavaScript-rendered pages (SPAs) return the pre-JS skeleton only

**Limits:**
- Timeout: 30 seconds
- Maximum response size: 128KB (truncated if exceeded)

**Returns:**
```json
{
  "status_code": 200,
  "content": "markdown or raw content..."
}
```

## call_mcp_tool

Calls a tool on a connected MCP (Model Context Protocol) server.

```go
type CallMCPTool struct {
    manager             keenmcp.Runtime
    permissionRequester PermissionRequester
    cache               *lru.Cache[string, mcpCacheEntry]
}
```

**Parameters:**
- `server` (string, required): The MCP server name as configured
- `tool` (string, required): The exact tool name to call on the server
- `arguments` (object, optional): Key-value arguments matching the tool's input schema
- `checkCache` (boolean, optional): Set true when the same call was made recently and the result is not expected to have changed; reuses the cached result. Set false or omit to call the server and refresh the cache

**Behavior:**
- Requires user permission before execution (a `checkCache` hit is served locally without prompting)
- Server name must match a configured MCP server
- Arguments must match the tool's input schema exactly
- Skill file at `~/.keen/skills/mcp:<server>/SKILL.md` describes available tools
- Schema file at `~/.keen/skills/mcp:<server>/schemas/<tool>.json` describes required arguments
- Successful responses are cached under a deterministic key (SHA-256 of server, tool, and JSON-encoded arguments): results up to 16 KiB in an in-memory LRU (512 entries, session-scoped), larger results on disk at `~/.keen/mcp-artifacts/keen-mcp-<hash>.txt` (pruned by `/cleanup` after 7 days)
- With `checkCache: true`, the memory cache is checked first, then disk; on a miss the server is called normally and the result is cached, so the flag never fails. Fresh calls always refresh the cache; errors are never cached

**Returns:**
```json
{
  "content": "tool output text"
}
```

Results over 32 KB return a preview plus the on-disk cache file; the preview's omitted-output marker names that file:

```json
{
  "content": "preview with head and tail...",
  "truncated": true,
  "artifact_path": "~/.keen/mcp-artifacts/keen-mcp-<hash>.txt"
}
```

The model receives the content as plain text (with a cached-result note on cache hits), so it reads the saved path from the marker and inspects it with grep or read_file offset/limit. `web_fetch` results are sent the same way, prefixed with the HTTP status when it is not 200.

## DiffEmitter

The `DiffEmitter` interface allows tools to emit diff output for display:

```go
// internal/tools/diff.go
type DiffEmitter interface {
    EmitDiff(lines []EditDiffLine)
}

type EditDiffLine struct {
    Kind       EditDiffLineKind
    OldLineNum int
    NewLineNum int
    Content    string
}

const (
    DiffLineContext EditDiffLineKind = iota
    DiffLineAdded
    DiffLineRemoved
    DiffLineHunk
)
```

## Permission Integration

All tools integrate with the permission system through `PermissionRequester`:

```go
// internal/tools/permission.go
type PermissionRequester interface {
    RequestPermission(ctx context.Context, toolName, path, resolvedPath string, isDangerous bool) (bool, error)
}
```

Tools check permissions before execution and may request user approval for:
- Paths outside the working directory
- Dangerous operations (marked with `isDangerous=true`)
- First-time access to certain paths
