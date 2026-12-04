package changes

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/mochow13/keen-code/internal/cli/repl/gitchanges"
)

func TestSanitize(t *testing.T) {
	cases := map[string]string{
		"plain text, ünïcödé 世界": "plain text, ünïcödé 世界",
		"\x1b[2Jclear":           "␛[2Jclear",
		"a\rb\x00c\x7f":          "a␍b␀c␡",
		"bad\xffutf8":            "bad�utf8",
		"c1\u009bx":              "c1�x",
		"tab\there":              "tab␉here",
	}
	for in, want := range cases {
		if got := sanitize(in); got != want {
			t.Errorf("sanitize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSanitizeCleanTextIsUnchanged(t *testing.T) {
	s := "func main() { fmt.Println(\"héllo\") }"
	if got := sanitize(s); got != s {
		t.Fatalf("got %q", got)
	}
}

func TestDiffLineEscapesAreNeutralized(t *testing.T) {
	line := gitchanges.Line{Kind: gitchanges.LineAdded, New: 1, Text: "\tcolor := \"\x1b[31mred\x1b[0m\"\r"}
	diff := &gitchanges.Diff{Hunks: []gitchanges.Hunk{{Lines: []gitchanges.Line{line}}}}
	rows := renderDiffLine(line, 3, 60, highlightGitDiff(diff, "main.go")[0])
	if len(rows) != 1 {
		t.Fatalf("rows = %q", rows)
	}
	plain := ansi.Strip(rows[0])
	if !strings.Contains(plain, "␛[31mred␛[0m") || !strings.Contains(plain, "␍") {
		t.Fatalf("escape bytes should be shown, got %q", plain)
	}
	if w := ansi.StringWidth(rows[0]); w > 60 {
		t.Fatalf("row width %d exceeds panel width", w)
	}
}
