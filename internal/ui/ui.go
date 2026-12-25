package ui

import (
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

// Style holds ANSI escape sequences and output formatting configuration.
// It strictly uses single-width Unicode status symbols (no emojis) so that
// terminal columns align cleanly with Czech diacritics.
type Style struct {
	Reset  string
	Bold   string
	Dim    string
	Green  string
	Yellow string
	Red    string
	Cyan   string
}

// NewStyle creates a Style with ANSI colors enabled unless disabled by
// noColorFlag, the NO_COLOR environment variable, or non-TTY output.
func NewStyle(noColorFlag bool, out *os.File) Style {
	if noColorFlag || os.Getenv("NO_COLOR") != "" || !isTerminal(out) {
		return Style{}
	}
	return Style{
		Reset:  "\033[0m",
		Bold:   "\033[1m",
		Dim:    "\033[2m",
		Green:  "\033[32m",
		Yellow: "\033[33m",
		Red:    "\033[31m",
		Cyan:   "\033[36m",
	}
}

func isTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

// Color wraps text with color and reset codes when color is non-empty.
func (s Style) Color(color, text string) string {
	if color == "" || s.Reset == "" {
		return text
	}
	return color + text + s.Reset
}

// FormatCell returns text colored and right-padded with spaces to exact visual
// character width (counting runes, not bytes).
func (s Style) FormatCell(width int, color, text string) string {
	charLen := utf8.RuneCountInString(text)
	pad := width - charLen
	if pad < 0 {
		pad = 0
	}
	return s.Color(color, text) + strings.Repeat(" ", pad)
}

// PrintCell writes a formatted, padded cell to w.
func (s Style) PrintCell(w io.Writer, width int, color, text string) {
	fmt.Fprint(w, s.FormatCell(width, color, text))
}

// PrintCheck writes one aligned checklist line (28-character label column).
func (s Style) PrintCheck(w io.Writer, symColor, sym, label, val string) {
	fmt.Fprintf(w, "  %s %s %s\n",
		s.Color(symColor, sym),
		s.FormatCell(28, "", label),
		val,
	)
}

// Truncate shortens text to at most maxLen runes, appending '…' if truncated.
func Truncate(text string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= maxLen {
		return text
	}
	if maxLen == 1 {
		return "…"
	}
	return string(runes[:maxLen-1]) + "…"
}

// Rule returns a horizontal box-drawing rule of the given character width.
func Rule(width int) string {
	return strings.Repeat("─", width)
}
