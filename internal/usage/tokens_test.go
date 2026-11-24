package usage

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestClaudeTokens(t *testing.T) {
	projects := t.TempDir()
	old := ClaudeDir
	ClaudeDir = func() string { return projects }
	t.Cleanup(func() { ClaudeDir = old })

	dir := t.TempDir()
	real, _ := filepath.EvalSymlinks(dir)
	proj := filepath.Join(projects, notAlnum.ReplaceAllString(real, "-"))
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, ok := ClaudeTokens(dir, start); ok {
		t.Fatal("no transcript yet: want ok false")
	}
	line := func(id string, in, out, cr, cw int) string {
		return `{"type":"assistant","message":{"id":"` + id + `","usage":{"input_tokens":` + itoa(in) +
			`,"output_tokens":` + itoa(out) + `,"cache_read_input_tokens":` + itoa(cr) + `,"cache_creation_input_tokens":` + itoa(cw) + `}}}` + "\n"
	}
	old1 := filepath.Join(proj, "old.jsonl")
	os.WriteFile(old1, []byte(line("x", 999, 999, 0, 0)), 0o644)
	os.Chtimes(old1, start.Add(-time.Hour), start.Add(-time.Hour)) // an earlier session

	cur := filepath.Join(proj, "cur.jsonl")
	// m1 is written twice (two content blocks): count it once.
	os.WriteFile(cur, []byte(`{"type":"user"}`+"\n"+line("m1", 2, 100, 1000, 500)+line("m1", 2, 100, 1000, 500)), 0o644)
	got, ok := ClaudeTokens(dir, start.Add(-time.Second))
	if want := (Tokens{2, 100, 1000, 500}); !ok || got != want {
		t.Fatalf("got %+v %v, want %+v", got, ok, want)
	}
	f, _ := os.OpenFile(cur, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(line("m2", 1, 50, 0, 0) + `{"partial":`) // a line still being written
	f.Close()
	got, _ = ClaudeTokens(dir, start.Add(-time.Second))
	if want := (Tokens{3, 150, 1000, 500}); got != want {
		t.Fatalf("after append: got %+v, want %+v", got, want)
	}
	if s := got.Short(); s != "1k" {
		t.Fatalf("Short = %q", s)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
