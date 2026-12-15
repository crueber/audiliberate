package pipeline

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRenderNamingPreservesM4BExtension(t *testing.T) {
	longTitle := strings.Repeat("Very Long Audiobook Title ", 8)
	rel := RenderNaming(DefaultNaming, map[string]string{
		"author": "Jane Author",
		"title":  longTitle,
	})
	if !strings.HasSuffix(rel, ".m4b") {
		t.Fatalf("expected .m4b suffix, got %q", rel)
	}
	base := filepath.Base(rel)
	if utf8.RuneCountInString(base) > 120 {
		t.Fatalf("filename rune count %d > 120: %q", utf8.RuneCountInString(base), base)
	}
}

func TestRenderNamingSkipsEmptySeriesSegment(t *testing.T) {
	rel := RenderNaming("{author}/{series}/{title}/{title}.m4b", map[string]string{
		"author": "Brandon Sanderson",
		"series": "",
		"title":  "The Way of Kings",
	})
	want := filepath.Join("Brandon Sanderson", "The Way of Kings", "The Way of Kings.m4b")
	if rel != want {
		t.Fatalf("got %q, want %q", rel, want)
	}
}

func TestSanitizeReservedAndIllegalChars(t *testing.T) {
	if got := Sanitize("CON"); got != "_CON" {
		t.Fatalf("Sanitize(CON)=%q, want _CON", got)
	}
	if got := Sanitize(`Book: Part 1? * <Test>`); got != "Book_ Part 1_ _ _Test_" {
		t.Fatalf("unexpected sanitize output: %q", got)
	}
	if got := Sanitize("   "); got != "unknown" {
		t.Fatalf("Sanitize(blank)=%q, want unknown", got)
	}
	longWithDots := strings.Repeat("a", 118) + "...bbb"
	if got := Sanitize(longWithDots); strings.HasSuffix(got, ".") {
		t.Fatalf("truncated name still ends with dot: %q", got)
	}
}

func TestRenderNamingSinglePassAndSlashSanitization(t *testing.T) {
	rel := RenderNaming(DefaultNaming, map[string]string{
		"author": "AC/DC",
		"title":  "Book {asin}",
		"asin":   "B000123",
	})
	want := filepath.Join("AC_DC", "Book {asin}", "Book {asin}.m4b")
	if rel != want {
		t.Fatalf("got %q, want %q", rel, want)
	}
}
