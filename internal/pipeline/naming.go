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

func sanitizeVarValue(s string) string {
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
	return b.String()
}

func sanitizeRaw(s string) string {
	return strings.TrimRight(sanitizeVarValue(s), " .")
}

// Sanitize makes a single path component safe on Windows, macOS, and Linux.
func Sanitize(s string) string {
	return sanitizeComponent(s, false)
}

func sanitizeComponent(s string, keepExt bool) string {
	out := sanitizeRaw(s)
	if out == "" {
		out = "unknown"
	}
	if reservedNames[strings.ToUpper(out)] {
		out = "_" + out
	}
	// Keep components well under common filesystem limits while preserving the
	// file extension on the final filename component.
	if utf8.RuneCountInString(out) > 120 {
		if keepExt {
			ext := filepath.Ext(out)
			extLen := utf8.RuneCountInString(ext)
			if ext != "" && extLen < 20 {
				stem := strings.TrimSuffix(out, ext)
				stemRunes := []rune(stem)
				maxStem := 120 - extLen
				if maxStem < 1 {
					maxStem = 1
				}
				if len(stemRunes) > maxStem {
					stem = strings.TrimRight(string(stemRunes[:maxStem]), " .")
				}
				if stem == "" {
					stem = "unknown"
				}
				return stem + ext
			}
		}
		runes := []rune(out)
		out = strings.TrimRight(string(runes[:120]), " .")
		if out == "" {
			out = "unknown"
		}
	}
	return out
}

func expandSegmentSinglePass(seg string, vars map[string]string) string {
	var b strings.Builder
	for i := 0; i < len(seg); {
		if seg[i] == '{' {
			if end := strings.IndexByte(seg[i+1:], '}'); end >= 0 {
				key := seg[i+1 : i+1+end]
				if val, ok := vars[key]; ok {
					b.WriteString(sanitizeVarValue(val))
				}
				i += 1 + end + 1
				continue
			}
		}
		b.WriteByte(seg[i])
		i++
	}
	return b.String()
}

// RenderNaming expands a slash-separated template and sanitizes each component.
// Supported placeholders: {author}, {title}, {parentTitle}, {asin}, {series}, {seriesPart}, {part}.
func RenderNaming(tmpl string, vars map[string]string) string {
	rawParts := strings.Split(tmpl, "/")
	var parts []string
	for i, rawSeg := range rawParts {
		isLast := i == len(rawParts)-1
		expanded := expandSegmentSinglePass(rawSeg, vars)
		if sanitizeRaw(expanded) == "" {
			if !isLast {
				continue
			}
			parts = append(parts, "unknown.m4b")
			continue
		}
		parts = append(parts, sanitizeComponent(expanded, isLast))
	}
	if len(parts) == 0 {
		return "unknown.m4b"
	}
	return filepath.Join(parts...)
}

// DefaultNaming is the v1 output layout.
const DefaultNaming = "{author}/{title}/{title}.m4b"

// PartNaming is used for each part of a MultiPartBook.
const PartNaming = "{author}/{parentTitle}/{parentTitle} - Part {part}.m4b"
