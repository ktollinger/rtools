package ui

import (
	"testing"
	"unicode/utf8"
)

func TestFormatCellRunePadding(t *testing.T) {
	s := Style{} // no ANSI codes

	got := s.FormatCell(15, "", "✓ čistý")
	if utf8.RuneCountInString(got) != 15 {
		t.Fatalf("expected 15 runes, got %d (%q)", utf8.RuneCountInString(got), got)
	}

	gotCzech := s.FormatCell(12, "", "DALŠÍ VĚTVE")
	if utf8.RuneCountInString(gotCzech) != 12 {
		t.Fatalf("expected 12 runes, got %d (%q)", utf8.RuneCountInString(gotCzech), gotCzech)
	}
}

func TestTruncate(t *testing.T) {
	cases := []struct {
		in     string
		maxLen int
		want   string
	}{
		{"short", 10, "short"},
		{"exact", 5, "exact"},
		{"příliš-dlouhý-název", 10, "příliš-dl…"},
		{"abc", 1, "…"},
		{"abc", 0, ""},
	}
	for _, tc := range cases {
		if got := Truncate(tc.in, tc.maxLen); got != tc.want {
			t.Errorf("Truncate(%q, %d) = %q, want %q", tc.in, tc.maxLen, got, tc.want)
		}
	}
}
