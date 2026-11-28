package schedule

import (
	"regexp"
	"strings"
)

var noteSplitRegex = regexp.MustCompile(`\r?\n|\s+/\s+`)

// MergeSpecialNotes combines primary and secondary note strings by splitting
// slash/newline-delimited items, deduplicating exact matches while preserving
// insertion order.
func MergeSpecialNotes(primary, secondary string) string {
	seen := make(map[string]bool)
	var out []string

	appendFrom := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		for _, part := range noteSplitRegex.Split(trimmed, -1) {
			p := strings.TrimSpace(part)
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			out = append(out, p)
		}
	}

	appendFrom(primary)
	appendFrom(secondary)
	return strings.Join(out, " / ")
}
