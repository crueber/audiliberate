package pipeline

import (
	"path/filepath"
	"strings"
	"unicode/utf8"
)

var reservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// Sanitize makes a single path component safe on Windows, macOS, and Linux.
func Sanitize(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		switch {
		case r < 0x20 || r == 0x7f:
			b.WriteRune('_')
		case strings.ContainsRune(`<>:"/\|?*`, r):
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimRight(b.String(), " .")
	if out == "" {
		out = "unknown"
	}
	if reservedNames[strings.ToUpper(out)] {
		out = "_" + out
	}
	// Keep components well under common filesystem limits.
	if utf8.RuneCountInString(out) > 120 {
		runes := []rune(out)
		out = string(runes[:120])
	}
	return out
}

// RenderNaming expands a slash-separated template and sanitizes each component.
// Supported placeholders: {author}, {title}, {parentTitle}, {asin}, {part}.
func RenderNaming(tmpl string, vars map[string]string) string {
	for k, v := range vars {
		tmpl = strings.ReplaceAll(tmpl, "{"+k+"}", v)
	}
	// Drop any unresolved placeholders rather than creating literal braces.
	for {
		start := strings.IndexByte(tmpl, '{')
		if start < 0 {
			break
		}
		end := strings.IndexByte(tmpl[start:], '}')
		if end < 0 {
			break
		}
		tmpl = tmpl[:start] + tmpl[start+end+1:]
	}
	parts := strings.Split(tmpl, "/")
	for i, p := range parts {
		parts[i] = Sanitize(p)
	}
	return filepath.Join(parts...)
}

// DefaultNaming is the v1 output layout.
const DefaultNaming = "{author}/{title}/{title}.m4b"

// PartNaming is used for each part of a MultiPartBook.
const PartNaming = "{author}/{parentTitle}/{parentTitle} - Part {part}.m4b"
