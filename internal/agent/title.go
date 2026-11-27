package agent

import (
	"os"
	"strings"
	"time"
	"unicode"
)

// maxTitle is the most runes an automatic Title keeps.
const maxTitle = 60

// SetTitle names the Agent or tab: the user's title, which the watcher never
// overwrites. An empty (or blank) text clears it, and the watcher takes the
// title from the Agent CLI again.
func SetTitle(id, text string) error {
	return Update(id, func(r *Record) {
		r.Title, r.TitleSet = text, strings.TrimSpace(text) != ""
		if !r.TitleSet {
			r.Title = ""
		}
		r.UpdatedAt = time.Now()
	})
}

// shells are the names tmux shows as a shell's pane title.
var shells = map[string]bool{"sh": true, "bash": true, "zsh": true, "fish": true, "dash": true, "ksh": true, "tcsh": true, "csh": true}

// cleanTitle turns a pane title into an automatic Title, or "" when it says
// nothing: tmux's default (the hostname), a shell's name, a path, or an
// Agent CLI's own name. Leading status glyphs and spinners are dropped and
// the rest cut to maxTitle runes.
func cleanTitle(s string) string {
	s = noControl(s)
	s = strings.TrimLeftFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.Is(unicode.So, r) || (r >= 0x2800 && r <= 0x28ff) || r == '*' || r == '·'
	})
	s = strings.TrimSpace(s)
	if s == "" || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~") || shells[strings.TrimPrefix(s, "-")] {
		return ""
	}
	if host, err := os.Hostname(); err == nil {
		short, _, _ := strings.Cut(host, ".")
		if strings.EqualFold(s, host) || strings.EqualFold(s, short) {
			return ""
		}
	}
	if strings.EqualFold(s, "Claude Code") {
		return ""
	}
	for _, cli := range detectOrder {
		if strings.EqualFold(s, cli) {
			return ""
		}
	}
	// Cut last: a long hostname must still match before it is cut.
	if r := []rune(s); len(r) > maxTitle {
		s = strings.TrimSpace(string(r[:maxTitle]))
	}
	return s
}

// title keeps r's automatic Title on its pane's title. A pane title left
// over from an Agent CLI that exited (w.stale) is ignored until it changes.
func (w *Watcher) title(r Record, pane string, change func(func(*Record) func() error) error) error {
	if stale, ok := w.stale[r.ID()]; ok {
		if pane == stale {
			return nil
		}
		delete(w.stale, r.ID())
	}
	t := cleanTitle(pane)
	if r.TitleSet || t == "" || t == r.Title {
		return nil
	}
	return change(func(cur *Record) func() error {
		if !cur.TitleSet {
			cur.Title = t
		}
		return nil
	})
}

// noControl drops control characters, ESC included.
func noControl(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// cleanText is s from another Machine, safe to store and show: no control
// characters, at most n runes.
func cleanText(s string, n int) string {
	s = noControl(s)
	if r := []rune(s); len(r) > n {
		s = string(r[:n])
	}
	return s
}
