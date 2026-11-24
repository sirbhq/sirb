package workspace

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
)

func TestSlug(t *testing.T) {
	cases := []struct {
		in   string
		max  int
		want string
	}{
		{"fix the login bug", 3, "fix-the-login"},
		{`Add "quotes" & stuff!`, 5, "add-quotes-stuff"},
		{"🚀 deploy", 5, "deploy"},
		{"إصلاح الدخول", 5, "agent"},
		{"", 5, "agent"},
	}
	re := regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	for _, c := range cases {
		got := Slug(c.in, c.max)
		if got != c.want {
			t.Errorf("Slug(%q,%d)=%q want %q", c.in, c.max, got, c.want)
		}
		if !re.MatchString(got) {
			t.Errorf("Slug(%q)=%q does not match pattern", c.in, got)
		}
	}
	long := Slug("aaaaaaaaaaaaaaaaaaaa bbbbbbbbbbbbbbbbbbbb cccccccccccccccccccc", 10)
	if !re.MatchString(long) || long[len(long)-1] == '-' {
		t.Errorf("long slug %q invalid", long)
	}
}

func TestUniqueName(t *testing.T) {
	set := func(names ...string) func(string) bool {
		return func(s string) bool {
			for _, n := range names {
				if n == s {
					return true
				}
			}
			return false
		}
	}
	if got := UniqueName("fix", set("fix")); got != "fix-2" {
		t.Errorf("got %q", got)
	}
	if got := UniqueName("fix", set("fix", "fix-2")); got != "fix-3" {
		t.Errorf("got %q", got)
	}
	if got := UniqueName("fix", set()); got != "fix" {
		t.Errorf("got %q", got)
	}
}

func newRepo(t *testing.T, parent, name string) string {
	t.Helper()
	dir := filepath.Join(parent, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	return dir
}

func TestDetectNotGit(t *testing.T) {
	t.Setenv("SIRB_HOME", t.TempDir())
	_, err := Detect(t.TempDir())
	if !errors.Is(err, ErrNotGit) {
		t.Fatalf("err=%v want ErrNotGit", err)
	}
}

func TestDetectSubdir(t *testing.T) {
	t.Setenv("SIRB_HOME", t.TempDir())
	repo := newRepo(t, t.TempDir(), "My Repo")
	sub := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	ws, err := Detect(sub)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(repo)
	if ws.Root != want {
		t.Errorf("Root=%q want %q", ws.Root, want)
	}
	if ws.Name != "my-repo" {
		t.Errorf("Name=%q", ws.Name)
	}
}

func TestDetectNameCollision(t *testing.T) {
	t.Setenv("SIRB_HOME", t.TempDir())
	a := newRepo(t, t.TempDir(), "api")
	b := newRepo(t, t.TempDir(), "api")
	wa, err := Detect(a)
	if err != nil {
		t.Fatal(err)
	}
	wb, err := Detect(b)
	if err != nil {
		t.Fatal(err)
	}
	if wa.Name != "api" || wb.Name != "api-2" {
		t.Errorf("names %q %q", wa.Name, wb.Name)
	}
	again, err := Detect(b)
	if err != nil || again.Name != "api-2" {
		t.Errorf("re-detect: %+v %v", again, err)
	}
}
