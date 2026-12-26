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
		return fileListText(result, "No files found.")
	case tools.GrepToolName:
		if _, ok := result["files"]; ok {
			return fileListText(result, "No matching files.")
		}
		return grepMatchesText(result)
	case tools.BashToolName:
		return bashText(result)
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

const maxMatchLineLength = 500

func fileListText(result map[string]any, empty string) any {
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
	return pathsHeader(prefix) + strings.Join(relative, "\n")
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
	for i, match := range matches {
		lineNumber, numberOK := match["line_number"].(int)
		line, lineOK := match["line"].(string)
		hash, hashOK := match["line_hash"].(string)
		if !numberOK || !lineOK || !hashOK {
			return result
		}
		if i == 0 || relative[i] != relative[i-1] {
			if i > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(relative[i])
			sb.WriteString("\n")
		}
		if runes := []rune(line); len(runes) > maxMatchLineLength {
			line = string(runes[:maxMatchLineLength]) + "... (line truncated)"
		}
		fmt.Fprintf(&sb, "%d:%s|%s\n", lineNumber, hash, line)
	}
	return strings.TrimSuffix(sb.String(), "\n")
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
