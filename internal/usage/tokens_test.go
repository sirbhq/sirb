package usage

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestClaudeTokens(t *testing.T) {
	home := t.TempDir()
	old := ClaudeHome
	ClaudeHome = func() string { return home }
	t.Cleanup(func() { ClaudeHome = old })
	write := func(path, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	line := func(id string, in, out, cr, cw int) string {
		n := strconv.Itoa
		return `{"type":"assistant","message":{"id":"` + id + `","usage":{"input_tokens":` + n(in) +
			`,"output_tokens":` + n(out) + `,"cache_read_input_tokens":` + n(cr) + `,"cache_creation_input_tokens":` + n(cw) + `}}}` + "\n"
	}
	if _, ok := ClaudeTokens(42); ok {
		t.Fatal("no session file: want ok false")
	}
	proj := filepath.Join(home, "projects", "-w-my-app")
	write(filepath.Join(home, "sessions", "42.json"), `{"pid":42,"sessionId":"5e55a1d0-0000-4000-8000-000000000001","cwd":"/w/my.app"}`)
	// Another session in the same folder, written later: not ours.
	write(filepath.Join(proj, "s2.jsonl"), line("x", 999, 999, 0, 0))
	// m1 is written twice (two content blocks): count it once.
	cur := filepath.Join(proj, "5e55a1d0-0000-4000-8000-000000000001.jsonl")
	write(cur, `{"type":"user"}`+"\n"+line("m1", 2, 100, 1000, 500)+line("m1", 2, 100, 1000, 500))
	got, ok := ClaudeTokens(42)
	if want := (Tokens{2, 100, 1000, 500}); !ok || got != want {
		t.Fatalf("got %+v %v, want %+v", got, ok, want)
	}
	f, _ := os.OpenFile(cur, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(line("m2", 1, 50, 0, 0) + `{"partial":`) // a line still being written
	f.Close()
	got, _ = ClaudeTokens(42)
	if want := (Tokens{3, 150, 1000, 500}); got != want {
		t.Fatalf("after append: got %+v, want %+v", got, want)
	}
	if s := got.Short(); s != "1k" {
		t.Fatalf("Short = %q", s)
	}
	write(filepath.Join(home, "sessions", "43.json"), `{"pid":43,"sessionId":"../x","cwd":"/w"}`)
	if _, ok := ClaudeTokens(43); ok {
		t.Fatal("a session ID with a path in it must be refused")
	}
}
