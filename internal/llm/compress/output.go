package compress

import (
	"fmt"
	"maps"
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
		return compactGlob(result)
	case tools.GrepToolName:
		return compactGrep(result)
	default:
		return output
	}
}

// readFileText sends file content as plain text: JSON-escaping every quote and
// newline inflates token counts, especially for data and log files.
func readFileText(result map[string]any) any {
	content, ok := result["content"].(string)
	if !ok {
		return result
	}
	total, ok := intValue(result["total_lines"])
	if !ok {
		return result
	}
	if total == 0 {
		return "(empty file)"
	}
	lines, hasLines := intValue(result["lines_read"])
	offset, hasOffset := intValue(result["offset"])
	if !hasLines || !hasOffset {
		lines, offset = strings.Count(content, "\n")+1, firstLineNumber(content)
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

func firstLineNumber(content string) int {
	n := 0
	for _, r := range content {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return max(n, 1)
}

func intValue(value any) (int, bool) {
	switch v := value.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), v == float64(int(v))
	default:
		return 0, false
	}
}

func compactGlob(result map[string]any) any {
	files, ok := result["files"].([]string)
	if !ok {
		return result
	}

	prefix, relative := commonPathPrefix(files)
	if prefix == "" {
		return result
	}
	compact := cloneMap(result)
	compact["common_prefix"] = prefix
	compact["files"] = relative
	return compact
}

func compactGrep(result map[string]any) any {
	if _, ok := result["files"]; ok {
		return compactGlob(result)
	}

	matches, ok := result["matches"].([]map[string]any)
	if !ok {
		return result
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
		return result
	}

	grouped := make(map[string][]map[string]any)
	for i, match := range matches {
		entry := cloneMap(match)
		delete(entry, "file")
		grouped[relative[i]] = append(grouped[relative[i]], entry)
	}
	compact := cloneMap(result)
	compact["common_prefix"] = prefix
	compact["matches"] = grouped
	return compact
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

func cloneMap(source map[string]any) map[string]any {
	clone := make(map[string]any, len(source))
	maps.Copy(clone, source)
	return clone
}
