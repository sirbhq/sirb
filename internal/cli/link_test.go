package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/tmux"
)

func TestLinkAt(t *testing.T) {
	line := "⏺ see https://example.com/a?b=1, or http://x.io/p)."
	for _, c := range []struct {
		hyper string
		x     int
		want  string
	}{
		{"", 6, "https://example.com/a?b=1"}, // ⏺ is one column wide
		{"", 30, "https://example.com/a?b=1"},
		{"", 31, ""}, // the comma after it
		{"", 40, "http://x.io/p"},
		{"", 2, ""},
		{"https://docs.example.com", 2, "https://docs.example.com"},
		{"file:///etc/passwd", 2, ""},
		{"javascript:alert(1)", 6, "https://example.com/a?b=1"},
	} {
		if got := linkAt(c.hyper, line, c.x); got != c.want {
			t.Errorf("linkAt(%q, x=%d) = %q, want %q", c.hyper, c.x, got, c.want)
		}
	}
}

// A double-click on a URL in a pane runs sirb open-link with the click's
// column and the line, through a real client (a second tmux attached).
func TestDoubleClickOpensLink(t *testing.T) {
	tm := isolate(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "args")
	sirb := filepath.Join(dir, "sirb")
	os.WriteFile(sirb, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" >> '"+out+"'\n"), 0o755)
	tm.ConfText = tmux.Conf(sirb)
	if err := tm.Ensure(); err != nil {
		t.Fatal(err)
	}
	pane, err := tm.NewWindow("agents", "p", dir, []string{"sh", "-c", "printf 'see https://example.com/x now'; sleep 60"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tm.Run("select-window", "-t", pane)
	outer := &tmux.Client{Socket: tm.Socket + "-outer", ConfPath: tm.ConfPath}
	t.Cleanup(func() { outer.Run("kill-server") })
	if _, err := outer.Run("new-session", "-d", "-s", "o", "-x", "80", "-y", "24", "--",
		"env", "-u", "TMUX", "tmux", "-L", tm.Socket, "attach", "-t", "agents"); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		if s, _ := outer.Run("capture-pane", "-p", "-t", "o"); strings.Contains(s, "example.com") {
			break
		}
		if i > 100 {
			t.Fatal("no client")
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Column 10 (1-based 11) is inside the URL: two quick SGR clicks.
	click := "\x1b[<0;11;1M\x1b[<0;11;1m"
	outer.Run("send-keys", "-t", "o", "-l", click+click)
	want := "open-link\n10\nsee https://example.com/x now\n"
	for i := 0; ; i++ {
		if b, _ := os.ReadFile(out); string(b) == want {
			return
		} else if i > 100 {
			t.Fatalf("args = %q, want %q", b, want)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
