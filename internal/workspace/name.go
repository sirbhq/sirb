package workspace

import (
	"fmt"
	"strings"
)

const maxSlugLen = 40

// Slug turns text into a lowercase, hyphen-joined name from its first maxWords
// ASCII [a-z0-9] runs, at most 40 characters. Empty results become "agent".
func Slug(task string, maxWords int) string {
	return slug(task, maxWords, "agent")
}

func slug(s string, maxWords int, fallback string) string {
	var words []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			words = append(words, cur.String())
			cur.Reset()
		}
	}
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	if maxWords > 0 && len(words) > maxWords {
		words = words[:maxWords]
	}
	out := strings.Join(words, "-")
	if len(out) > maxSlugLen {
		out = strings.TrimRight(out[:maxSlugLen], "-")
	}
	if out == "" {
		return fallback
	}
	return out
}

// UniqueName returns base, or base-2, base-3, ... until taken reports false.
func UniqueName(base string, taken func(string) bool) string {
	if !taken(base) {
		return base
	}
	for i := 2; ; i++ {
		if n := fmt.Sprintf("%s-%d", base, i); !taken(n) {
			return n
		}
	}
}
