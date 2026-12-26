package compress

import (
	"fmt"
	"strings"

	"github.com/mochow13/keen-code/internal/tools"
)

func ForLLM(name string, output any) any {
	result, ok := output.(map[string]any)
	if !ok {
		return output
	}

	switch name {
	case tools.ReadFileToolName:
		return readFileText(result)
	case tools.GlobToolName:
		return fileListText(result, "No files found.", "files", "the pattern or path")
	case tools.GrepToolName:
		if _, ok := result["files"]; ok {
			return fileListText(result, "No matching files.", "matching files", "pattern, path, or include")
		}
		return grepMatchesText(result)
	case tools.BashToolName:
		return bashText(result)
	case tools.WebFetchToolName, tools.CallMCPToolName:
		return fetchedText(result)
	default:
		return output
	}
}

// JSON-escaping quotes and newlines inflates tokens, especially for data and logs.
func readFileText(result map[string]any) any {
	content, ok := result["content"].(string)
	if !ok {
		return result
	}
	total, totalOK := result["total_lines"].(int)
	lines, linesOK := result["lines_read"].(int)
	offset, offsetOK := result["offset"].(int)
	if !totalOK || !linesOK || !offsetOK {
		return result
	}
	if total == 0 {
		return "(empty file)"
	}
	end := offset + lines - 1
	truncated, _ := result["truncated"].(bool)
	switch {
	case truncated:
		return fmt.Sprintf("%s\n\n[Showing lines %d-%d of %d. Use offset=%d to continue, or grep for the specific content you need.]", content, offset, end, total, end+1)
	case offset > 1:
		return fmt.Sprintf("%s\n\n[Showing lines %d-%d of %d.]", content, offset, end, total)
	default:
		return content
	}
}

const (
	maxMatchLineLength = 500
	maxMatchTextBytes  = 32 * 1024
)

func fileListText(result map[string]any, empty, noun, narrow string) any {
	files, ok := result["files"].([]string)
	if !ok {
		return result
	}
	if len(files) == 0 {
		return empty
	}
	prefix, relative := commonPathPrefix(files)
	if prefix == "" {
		relative = files
	}
	text := pathsHeader(prefix) + strings.Join(relative, "\n")
	if truncated, _ := result["truncated"].(bool); truncated {
		text += truncationNote(len(files), noun, narrow)
	}
	return text
}

func truncationNote(shown int, noun, narrow string) string {
	return fmt.Sprintf("\n\n[Showing the first %d %s. Narrow %s to see the rest.]", shown, noun, narrow)
}

// Grouping by file avoids repeating the path and JSON keys for every match.
func grepMatchesText(result map[string]any) any {
	matches, ok := result["matches"].([]map[string]any)
	if !ok {
		return result
	}
	if len(matches) == 0 {
		return "No matches."
	}
	paths := make([]string, len(matches))
	for i, match := range matches {
		path, ok := match["file"].(string)
		if !ok {
			return result
		}
		paths[i] = path
	}
	prefix, relative := commonPathPrefix(paths)
	if prefix == "" {
		relative = paths
	}
	var sb strings.Builder
	sb.WriteString(pathsHeader(prefix))
	truncated, _ := result["truncated"].(bool)
	shown := 0
	for i, match := range matches {
		lineNumber, numberOK := match["line_number"].(int)
		line, lineOK := match["line"].(string)
		hash, hashOK := match["line_hash"].(string)
		if !numberOK || !lineOK || !hashOK {
			return result
		}
		var entry strings.Builder
		if i == 0 || relative[i] != relative[i-1] {
			if i > 0 {
				entry.WriteString("\n")
			}
			entry.WriteString(relative[i])
			entry.WriteString("\n")
		}
		if runes := []rune(line); len(runes) > maxMatchLineLength {
			line = string(runes[:maxMatchLineLength]) + "... (line truncated)"
		}
		fmt.Fprintf(&entry, "%d:%s|%s\n", lineNumber, hash, line)
		if shown > 0 && sb.Len()+entry.Len() > maxMatchTextBytes {
			truncated = true
			break
		}
		sb.WriteString(entry.String())
		shown++
	}
	text := strings.TrimSuffix(sb.String(), "\n")
	if truncated {
		text += truncationNote(shown, "matches", "pattern, path, or include")
	}
	return text
}

// Saved-output paths already appear in the truncation markers.
func bashText(result map[string]any) any {
	exitCode, ok := result["exit_code"].(int)
	if !ok {
		return result
	}
	stdout, _ := result["stdout"].(string)
	stderr, _ := result["stderr"].(string)
	var sb strings.Builder
	fmt.Fprintf(&sb, "exit_code: %d", exitCode)
	if stdout == "" && stderr == "" {
		sb.WriteString("\n(no output)")
		return sb.String()
	}
	if stdout != "" {
		sb.WriteString("\n")
		sb.WriteString(strings.TrimSuffix(stdout, "\n"))
	}
	if stderr != "" {
		sb.WriteString("\nstderr:\n")
		sb.WriteString(strings.TrimSuffix(stderr, "\n"))
	}
	return sb.String()
}

// Saved-result paths already appear in the preview markers.
func fetchedText(result map[string]any) any {
	content, ok := result["content"].(string)
	if !ok {
		return result
	}
	var sb strings.Builder
	if status, ok := result["status_code"].(int); ok && status != 200 {
		fmt.Fprintf(&sb, "HTTP status %d\n\n", status)
	}
	if content == "" {
		content = "(empty result)"
	}
	sb.WriteString(content)
	if cachedAt, ok := result["cached_at"].(string); ok {
		fmt.Fprintf(&sb, "\n\n[Cached result from %s.]", cachedAt)
	}
	return sb.String()
}

func pathsHeader(prefix string) string {
	if prefix == "" {
		return ""
	}
	return "Paths under " + prefix + "\n"
}

func commonPathPrefix(paths []string) (string, []string) {
	if len(paths) == 0 {
		return "", nil
	}

	prefix := paths[0]
	for _, path := range paths[1:] {
		for !strings.HasPrefix(path, prefix) {
			if prefix == "" {
				return "", nil
			}
			prefix = prefix[:len(prefix)-1]
		}
	}

	boundary := strings.LastIndexAny(prefix, "/\\")
	if boundary < 0 {
		return "", nil
	}
	prefix = prefix[:boundary+1]
	if prefix == "" {
		return "", nil
	}

	relative := make([]string, len(paths))
	for i, path := range paths {
		relative[i] = strings.TrimPrefix(path, prefix)
	}
	return prefix, relative
}
