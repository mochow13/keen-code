package syntax

import (
	"reflect"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	repltheme "github.com/mochow13/keen-code/internal/cli/repl/theme"
)

func TestHighlightDiffDetectsLanguageAndPreservesText(t *testing.T) {
	oldLines := []SourceLine{{Number: 1, Text: "package main"}}
	newLines := []SourceLine{
		{Number: 1, Text: "package main"},
		{Number: 2, Text: `func main() { println("ok") }`},
	}
	oldHighlighted, newHighlighted := HighlightDiff("main.go", oldLines, newLines)
	if len(oldHighlighted) != 1 || len(newHighlighted) != 2 {
		t.Fatalf("highlighted lengths = %d, %d", len(oldHighlighted), len(newHighlighted))
	}
	if got := plainText(newHighlighted[1]); got != newLines[1].Text {
		t.Fatalf("highlighted text = %q, want %q", got, newLines[1].Text)
	}
	if !hasForeground(oldHighlighted[0]) || !hasForeground(newHighlighted[1]) {
		t.Fatal("Go keywords and functions should receive syntax colors")
	}
}

func TestWrapKeepsSyntaxColorsAndResetsEachRow(t *testing.T) {
	line := SpanLine{{Text: "if ", Foreground: lipgloss.Color("#ff00ff")}, {Text: `segment.ToolCall.Name == "edit_file"`}}
	rows := Wrap(line, 12)
	if len(rows) < 2 {
		t.Fatalf("wrapped rows = %d, want multiple", len(rows))
	}
	base := lipgloss.NewStyle().Background(lipgloss.Color("#112233"))
	var rendered strings.Builder
	for i, row := range rows {
		if got := ansi.StringWidth(plainText(row)); got > 12 {
			t.Fatalf("row %d width = %d, want <= 12", i, got)
		}
		rendered.WriteString(Render(row, base))
		if i < len(rows)-1 {
			rendered.WriteByte('\n')
		}
	}
	for i, row := range strings.Split(rendered.String(), "\n") {
		if !strings.HasSuffix(row, "\x1b[m") && !strings.HasSuffix(row, "\x1b[0m") {
			t.Fatalf("row %d leaves background active: %q", i, row)
		}
	}
	if got := ansi.Strip(strings.ReplaceAll(rendered.String(), "\n", "")); got != "if segment.ToolCall.Name == \"edit_file\"" {
		t.Fatalf("wrapped text = %q", got)
	}
}

func TestWrapHandlesWideCharacters(t *testing.T) {
	rows := Wrap(SpanLine{{Text: "界界面"}}, 4)
	if len(rows) != 2 || plainText(rows[0]) != "界界" || plainText(rows[1]) != "面" {
		t.Fatalf("wide-character rows = %#v", rows)
	}
}

func TestTruncateHighlightedLine(t *testing.T) {
	line := SpanLine{{Text: "package ", Foreground: lipgloss.Color("#ff00ff")}, {Text: "main"}}
	if got := plainText(Truncate(line, 8)); got != "package…" {
		t.Fatalf("truncated text = %q", got)
	}
}

func TestHighlightDiffFallsBackToSanitizedPlainText(t *testing.T) {
	_, lines := HighlightDiff("notes.unknown", nil, []SourceLine{{Number: 1, Text: "\x1b[31mred\x00"}})
	if got, want := plainText(lines[0]), "␛[31mred␀"; got != want {
		t.Fatalf("plain text = %q, want %q", got, want)
	}
	if hasForeground(lines[0]) {
		t.Fatal("unknown file types should remain unhighlighted")
	}
}

func TestRenderKeepsDiffBackground(t *testing.T) {
	_, lines := HighlightDiff("main.go", nil, []SourceLine{{Number: 1, Text: "package main"}})
	rendered := Render(lines[0], lipgloss.NewStyle().Background(lipgloss.Color("#112233")))
	if !strings.Contains(rendered, "\x1b[48;") {
		t.Fatalf("rendered line lost its background: %q", rendered)
	}
	if got := ansi.Strip(rendered); got != "package main" {
		t.Fatalf("rendered text = %q", got)
	}
}

func TestHighlightDiffUsesAdaptiveThemeColors(t *testing.T) {
	previous := repltheme.CurrentThemeName
	t.Cleanup(func() { repltheme.ApplyTheme(previous) })
	line := []SourceLine{{Number: 1, Text: "package main"}}

	repltheme.ApplyTheme("default")
	_, defaultLines := HighlightDiff("main.go", nil, line)
	defaultColor := defaultLines[0][0].Foreground
	if !reflect.DeepEqual(defaultColor, repltheme.SecondaryColor) {
		t.Fatalf("keyword color = %#v, want active secondary color", defaultColor)
	}

	repltheme.ApplyTheme("dracula")
	_, draculaLines := HighlightDiff("main.go", nil, line)
	draculaColor := draculaLines[0][0].Foreground
	if !reflect.DeepEqual(draculaColor, repltheme.SecondaryColor) {
		t.Fatalf("keyword color = %#v, want updated secondary color", draculaColor)
	}
	if reflect.DeepEqual(defaultColor, draculaColor) {
		t.Fatal("different themes should provide different syntax colors")
	}
}

func TestTruncateNeverExceedsWidth(t *testing.T) {
	cases := []struct {
		line  SpanLine
		width int
	}{
		{SpanLine{{Text: "abc"}}, 1},
		{SpanLine{{Text: "界abc"}}, 2},
		{SpanLine{{Text: "package main"}}, 5},
	}
	for _, c := range cases {
		if got := Width(Truncate(c.line, c.width)); got > c.width {
			t.Errorf("Truncate(%q, %d) width = %d", plainText(c.line), c.width, got)
		}
	}
}

func TestHighlightDiffDoesNotPadLargeLineOffsets(t *testing.T) {
	lines, indices := expandSource([]SourceLine{{Number: 200000, Text: "a"}, {Number: 200001, Text: "b"}, {Number: 300000, Text: "c"}})
	if len(lines) != 4 || !reflect.DeepEqual(indices, []int{0, 1, 3}) {
		t.Fatalf("lines = %q, indices = %v", lines, indices)
	}
}

func TestUnknownFilesAreNotGuessedFromContent(t *testing.T) {
	_, lines := HighlightDiff("notes.txt", nil, []SourceLine{{Number: 1, Text: "#!/bin/sh"}, {Number: 2, Text: "<?php echo 1; ?>"}})
	for _, line := range lines {
		if hasForeground(line) {
			t.Fatalf("unknown file content should not be highlighted: %#v", line)
		}
	}
}

func TestHighlightDiffSkipsOversizedDiffs(t *testing.T) {
	lines := make([]SourceLine, maxHighlightLines+1)
	for i := range lines {
		lines[i] = SourceLine{Number: i + 1, Text: "package main"}
	}
	_, highlighted := HighlightDiff("main.go", nil, lines)
	if len(highlighted) != len(lines) || hasForeground(highlighted[0]) {
		t.Fatal("oversized diffs should render as plain text")
	}
	if plainText(highlighted[0]) != "package main" {
		t.Fatalf("plain text = %q", plainText(highlighted[0]))
	}
}

func BenchmarkHighlightDiff(b *testing.B) {
	oldLines := make([]SourceLine, 200)
	newLines := make([]SourceLine, 200)
	for i := range oldLines {
		oldLines[i] = SourceLine{Number: i + 1, Text: `func example() { println("old") }`}
		newLines[i] = SourceLine{Number: i + 1, Text: `func example() { println("new") }`}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		HighlightDiff("main.go", oldLines, newLines)
	}
}
func plainText(line SpanLine) string {
	var out strings.Builder
	for _, span := range line {
		out.WriteString(span.Text)
	}
	return out.String()
}

func hasForeground(line SpanLine) bool {
	for _, span := range line {
		if span.Foreground != nil {
			return true
		}
	}
	return false
}
