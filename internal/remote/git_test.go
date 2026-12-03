package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/gitx"
	"github.com/sirbhq/sirb/internal/testenv"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func localRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	git(t, dir, "init", "-b", "main")
	git(t, dir, "config", "user.name", "T")
	git(t, dir, "config", "user.email", "t@e.com")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644)
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-m", "init")
	return dir
}

func TestPushBaseWithUncommittedChanges(t *testing.T) {
	home := testenv.FakeSSH(t)
	root := localRepo(t)
	os.WriteFile(filepath.Join(root, "dirty.txt"), []byte("wip\n"), 0o644)
	base, err := gitx.Base(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := PushBase(conn(), root, "ws", "a", base); err != nil {
		t.Fatal(err)
	}
	if err := PushBase(conn(), root, "ws", "a", base); err != nil {
		t.Fatalf("second push: %v", err)
	}
	os.WriteFile(filepath.Join(root, "dirty.txt"), []byte("wip2\n"), 0o644)
	base2, err := gitx.Base(root)
	if err != nil || base2 == base {
		t.Fatalf("new base %q err %v", base2, err)
	}
	if err := PushBase(conn(), root, "ws", "a", base2); err != nil {
		t.Fatalf("push of a diverged base: %v", err)
	}
	base = base2
	bare := filepath.Join(home, RepoPath("ws"))
	if got := git(t, bare, "rev-parse", "refs/sirb/base/a"); got != base {
		t.Fatalf("base ref %s, want %s", got, base)
	}
	if got := git(t, bare, "show", "refs/sirb/base/a:dirty.txt"); got != "wip2" {
		t.Fatalf("dirty file %q", got)
	}
}

// remoteCommit makes a commit on branch sirb/a in the remote bare repo.
func remoteCommit(t *testing.T, bare, base, msg string, amend bool) string {
	t.Helper()
	wt := filepath.Join(filepath.Dir(bare), "wt")
	if !amend {
		git(t, bare, "worktree", "add", "-b", "sirb/a", wt, base)
		git(t, wt, "config", "user.name", "T")
		git(t, wt, "config", "user.email", "t@e.com")
	}
	os.WriteFile(filepath.Join(wt, "r.txt"), []byte(msg), 0o644)
	git(t, wt, "add", "-A")
	if amend {
		git(t, wt, "commit", "--amend", "-m", msg)
	} else {
		git(t, wt, "commit", "-m", msg)
	}
	return git(t, wt, "rev-parse", "HEAD")
}

func TestFetchResults(t *testing.T) {
	home := testenv.FakeSSH(t)
	root := localRepo(t)
	base := git(t, root, "rev-parse", "HEAD")
	if err := PushBase(conn(), root, "ws", "a", base); err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join(home, RepoPath("ws"))
	c1 := remoteCommit(t, bare, base, "first", false)

	// no checkpoint, no sessions ref: not an error
	at, err := FetchResults(conn(), root, "ws", "a")
	if err != nil {
		t.Fatal(err)
	}
	if got := git(t, root, "rev-parse", "sirb/a"); got != c1 {
		t.Fatalf("sirb/a %s, want %s", got, c1)
	}
	b, err := os.ReadFile(filepath.Join(config.AgentDir("ws", "a"), "fetched"))
	if pt, perr := time.Parse(time.RFC3339, string(b)); err != nil || perr != nil || pt.Unix() != at.Unix() {
		t.Fatalf("fetched file %q err %v", b, err)
	}
	if _, err := exec.Command("git", "-C", root, "rev-parse", "--verify", "-q", "refs/sirb/sessions/a").Output(); err == nil {
		t.Fatal("sessions ref should be absent")
	}

	// checkpoint + sessions present, and the branch force-amended
	git(t, bare, "update-ref", "refs/sirb/checkpoints/a", c1)
	git(t, bare, "update-ref", "refs/sirb/sessions/a", base)
	c2 := remoteCommit(t, bare, base, "amended", true)
	if _, err := FetchResults(conn(), root, "ws", "a"); err != nil {
		t.Fatal(err)
	}
	if got := git(t, root, "rev-parse", "sirb/a"); got != c2 {
		t.Fatalf("after amend sirb/a %s, want %s", got, c2)
	}
	if got := git(t, root, "rev-parse", "refs/sirb/checkpoints/a"); got != c1 {
		t.Fatalf("checkpoint %s", got)
	}
	if got := git(t, root, "rev-parse", "refs/sirb/sessions/a"); got != base {
		t.Fatalf("sessions %s", got)
	}
}

// An Abandoned copy's refs land beside the live ones, never over them.
func TestFetchAbandoned(t *testing.T) {
	home := testenv.FakeSSH(t)
	root := localRepo(t)
	base := git(t, root, "rev-parse", "HEAD")
	if err := PushBase(conn(), root, "ws", "a", base); err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join(home, RepoPath("ws"))
	c1 := remoteCommit(t, bare, base, "old copy", false)
	git(t, bare, "update-ref", "refs/sirb/checkpoints/a", c1)
	git(t, root, "branch", "sirb/a", base)
	if err := FetchAbandoned(conn(), root, "ws", "a"); err != nil {
		t.Fatal(err)
	}
	p := AbandonedPrefix("a", "homebox")
	if got := git(t, root, "rev-parse", p+"branch"); got != c1 {
		t.Fatalf("%sbranch = %s, want %s", p, got, c1)
	}
	if got := git(t, root, "rev-parse", p+"checkpoint"); got != c1 {
		t.Fatalf("%scheckpoint = %s", p, got)
	}
	if got := git(t, root, "rev-parse", "sirb/a"); got != base {
		t.Fatalf("live sirb/a moved to %s", got)
	}
}
