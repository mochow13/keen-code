package syntax

import (
	"github.com/charmbracelet/x/ansi"
	"image/color"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	repltheme "github.com/mochow13/keen-code/internal/cli/repl/theme"
)

// SourceLine identifies a line in one version of a file. Number is one-based.
type SourceLine struct {
	Number int
	Text   string
}

// Span is terminal-safe source text with optional syntax attributes.
type Span struct {
	Text       string
	Foreground color.Color
	Bold       bool
	Italic     bool
	Underline  bool
	Background color.Color
}

type palette struct {
	comment, keyword, keywordType color.Color
	string, number                color.Color
	builtin, class, function      color.Color
	tag, operator, heading        color.Color
	inserted, deleted             color.Color
}

func currentPalette() palette {
	return palette{
		comment: repltheme.MutedColor, keyword: repltheme.SecondaryColor,
		keywordType: repltheme.AccentColor, string: repltheme.DiffAddColor,
		number: repltheme.AccentColor, builtin: repltheme.SecondaryColor,
		class: repltheme.AccentColor, function: repltheme.PrimaryLightColor,
		tag: repltheme.DiffRemoveColor, operator: repltheme.SecondaryColor,
		heading: repltheme.PrimaryLightColor, inserted: repltheme.DiffAddColor,
		deleted: repltheme.DiffRemoveColor,
	}
}

func tokenColors(p palette) map[chroma.TokenType]color.Color {
	return map[chroma.TokenType]color.Color{
		chroma.Comment: p.comment, chroma.Keyword: p.keyword,
		chroma.KeywordType: p.keywordType, chroma.LiteralString: p.string,
		chroma.LiteralNumber: p.number, chroma.NameBuiltin: p.builtin,
		chroma.NameClass: p.class, chroma.NameDecorator: p.class,
		chroma.NameFunction: p.function, chroma.NameTag: p.tag,
		chroma.Operator: p.operator, chroma.GenericHeading: p.heading,
		chroma.GenericInserted: p.inserted, chroma.GenericDeleted: p.deleted,
	}
}

var diffStyle = chroma.MustNewStyle("keen-diff", chroma.StyleEntries{
	chroma.Comment:          "italic",
	chroma.GenericHeading:   "bold",
	chroma.GenericEmph:      "italic",
	chroma.GenericStrong:    "bold",
	chroma.GenericUnderline: "underline",
})

type lexerMatch struct {
	lexer chroma.Lexer
}

var lexerCache sync.Map

// HighlightDiff highlights the old and new versions independently, keeping
// syntax context across hunks of the same version.
func HighlightDiff(path string, oldLines, newLines []SourceLine) (old, new []SpanLine) {
	var lexer chroma.Lexer
	if withinHighlightLimit(oldLines, newLines) {
		lexer = resolveLexer(path)
	}
	colors := tokenColors(currentPalette())
	return highlightSource(oldLines, lexer, colors), highlightSource(newLines, lexer, colors)
}

// Tokenising costs roughly 20µs per line and runs during rendering, so very
// large diffs are shown as plain text instead of stalling the UI.
const (
	maxHighlightLines = 2000
	maxHighlightBytes = 256 << 10
)

func withinHighlightLimit(sources ...[]SourceLine) bool {
	lines, bytes := 0, 0
	for _, source := range sources {
		lines += len(source)
		for _, line := range source {
			bytes += len(line.Text)
		}
		if lines > maxHighlightLines || bytes > maxHighlightBytes {
			return false
		}
	}
	return true
}

// SpanLine is one highlighted source line, split at syntax token boundaries.
type SpanLine []Span

// Render applies syntax attributes without losing the diff row's base style.
func Render(line SpanLine, base lipgloss.Style) string {
	var out strings.Builder
	for _, span := range line {
		style := base
		if span.Foreground != nil {
			style = style.Foreground(span.Foreground)
		}
		if span.Background != nil {
			style = style.Background(span.Background)
		}
		style = style.Bold(span.Bold).Italic(span.Italic).Underline(span.Underline)
		out.WriteString(style.Render(span.Text))
	}
	return out.String()
}

// Sanitize makes repository text safe to draw without changing printable text.
func Sanitize(s string) string {
	if isClean(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	for _, r := range strings.ToValidUTF8(s, "�") {
		switch {
		case r < 0x20:
			b.WriteRune(0x2400 + r)
		case r == 0x7f:
			b.WriteRune('␡')
		case r >= 0x80 && r <= 0x9f:
			b.WriteRune('�')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func highlightSource(source []SourceLine, lexer chroma.Lexer, colors map[chroma.TokenType]color.Color) []SpanLine {
	lines, indices := expandSource(source)
	plain := make([]SpanLine, len(lines))
	for i, line := range lines {
		plain[i] = SpanLine{{Text: line}}
	}
	if lexer == nil || lexer.Config().Name == "plaintext" {
		return selectLines(plain, indices)
	}
	iterator, err := lexer.Tokenise(&chroma.TokeniseOptions{State: "root", EnsureLF: false}, strings.Join(lines, "\n"))
	if err != nil {
		return selectLines(plain, indices)
	}

	highlighted := make([]SpanLine, len(lines))
	line := 0
	for token := iterator(); token != chroma.EOF; token = iterator() {
		parts := strings.Split(token.Value, "\n")
		for i, part := range parts {
			if i > 0 {
				line++
			}
			if part == "" || line >= len(highlighted) {
				continue
			}
			entry := diffStyle.Get(token.Type)
			highlighted[line] = append(highlighted[line], Span{
				Text:       part,
				Foreground: tokenColor(token.Type, colors),
				Bold:       entry.Bold == chroma.Yes,
				Italic:     entry.Italic == chroma.Yes,
				Underline:  entry.Underline == chroma.Yes,
			})
		}
	}
	for i := range highlighted {
		if len(highlighted[i]) == 0 {
			highlighted[i] = plain[i]
		}
	}
	return selectLines(highlighted, indices)
}

// resolveLexer matches by file name only; unknown files stay plain text rather
// than being guessed from content.
func resolveLexer(path string) chroma.Lexer {
	key := filepath.Base(path)
	if cached, ok := lexerCache.Load(key); ok {
		return cached.(lexerMatch).lexer
	}
	lexer := lexers.Match(key)
	if lexer != nil {
		lexer = chroma.Coalesce(lexer)
	}
	lexerCache.Store(key, lexerMatch{lexer: lexer})
	return lexer
}

func tokenColor(token chroma.TokenType, colors map[chroma.TokenType]color.Color) color.Color {
	for token != 0 {
		if color := colors[token]; color != nil {
			return color
		}
		token = token.Parent()
	}
	return nil
}

// expandSource separates non-adjacent lines with a single blank line; padding
// every missing line would make highlighting cost grow with the file offset.
func expandSource(source []SourceLine) (lines []string, indices []int) {
	lines = make([]string, 0, len(source))
	indices = make([]int, 0, len(source))
	for i, line := range source {
		if i > 0 && line.Number > source[i-1].Number+1 {
			lines = append(lines, "")
		}
		lines = append(lines, Sanitize(line.Text))
		indices = append(indices, len(lines)-1)
	}
	return lines, indices
}

func selectLines(lines []SpanLine, indices []int) []SpanLine {
	selected := make([]SpanLine, len(indices))
	for i, index := range indices {
		selected[i] = lines[index]
	}
	return selected
}

func isClean(s string) bool {
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			if c < 0x20 || c == 0x7f {
				return false
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 || r >= 0x80 && r <= 0x9f {
			return false
		}
		i += size
	}
	return true
}

// Wrap splits highlighted text at display-cell boundaries without carrying
// terminal styles across physical lines.
func Wrap(line SpanLine, width int) []SpanLine {
	width = max(width, 1)
	rows := []SpanLine{{}}
	rowWidth := 0
	for _, span := range line {
		for text := span.Text; text != ""; {
			available := width - rowWidth
			consumed, consumedWidth := 0, 0
			for remaining := text; remaining != ""; {
				cluster, clusterWidth := ansi.FirstGraphemeCluster(remaining, ansi.GraphemeWidth)
				if consumedWidth > 0 && consumedWidth+clusterWidth > available || consumedWidth == 0 && rowWidth > 0 && clusterWidth > available {
					break
				}
				consumed += len(cluster)
				consumedWidth += clusterWidth
				remaining = remaining[len(cluster):]
			}
			piece := span
			piece.Text = text[:consumed]
			row := &rows[len(rows)-1]
			if len(*row) > 0 && sameStyle((*row)[len(*row)-1], span) {
				(*row)[len(*row)-1].Text += piece.Text
			} else {
				*row = append(*row, piece)
			}
			rowWidth += consumedWidth
			text = text[consumed:]
			if text != "" {
				rows = append(rows, SpanLine{})
				rowWidth = 0
			}
		}
	}
	return rows
}

func sameStyle(a, b Span) bool {
	return a.Foreground == b.Foreground && a.Background == b.Background && a.Bold == b.Bold && a.Italic == b.Italic && a.Underline == b.Underline
}

// Truncate limits highlighted text to width cells and adds an ellipsis when
// content does not fit.
func Truncate(line SpanLine, width int) SpanLine {
	if width < 1 {
		return SpanLine{}
	}
	if Width(line) <= width {
		return line
	}
	if width == 1 {
		return SpanLine{{Text: "…"}}
	}
	head := Wrap(line, width-1)[0]
	if Width(head) > width-1 {
		return SpanLine{{Text: "…"}}
	}
	return append(head, Span{Text: "…"})
}

// Width returns the display-cell width of highlighted text.
func Width(line SpanLine) int {
	width := 0
	for _, span := range line {
		width += ansi.StringWidth(span.Text)
	}
	return width
}
