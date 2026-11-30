package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/testenv"
)

// A remote Agent whose Machine is down: diff shows the fetched Result Branch
// and says how old it is; rm refuses without --force. The laptop happens to
// have a directory at the remote Worktree's path: it is never touched.
func TestDiffWhileUnreachable(t *testing.T) {
	isolate(t)
	gitIdentity(t)
	home := testenv.FakeSSH(t)
	if err := config.AddMachine(config.Machine{Name: "homebox", SSH: "me@homebox"}); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(home) // the fake ssh now fails: unreachable
	rec, root := repoWithAgent(t, "a", agent.Working, map[string]string{"a.txt": "fetched work\n"})
	rec.Machine = "homebox"
	if err := agent.Save(rec); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(rec.Worktree, "local.txt"), []byte("not the Agent's\n"), 0o644)
	dir := config.AgentDir(rec.Workspace, rec.Name)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "fetched"), []byte(time.Now().Add(-7*time.Minute).Format(time.RFC3339)), 0o644)

	out, err := runErr(t, "diff", "a")
	if err != nil {
		t.Fatalf("diff: %v\n%s", err, out)
	}
	if !strings.Contains(out, "fetched work") || !strings.Contains(out, "homebox is unreachable; showing the work fetched 7 min ago") {
		t.Fatalf("diff output:\n%s", out)
	}
	if strings.Contains(out, "local.txt") {
		t.Fatalf("diff committed the local path:\n%s", out)
	}

	if out, err := runErr(t, "rm", "a"); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("rm without --force: %v\n%s", err, out)
	}
	if _, err := agent.Load(rec.ID()); err != nil {
		t.Fatalf("record gone after refused rm: %v", err)
	}
	if out, err := runErr(t, "rm", "--force", "a"); err != nil || !strings.Contains(out, "homebox is unreachable; its Agent may still be running there") {
		t.Fatalf("rm --force: %v\n%s", err, out)
	}
	if _, err := agent.Load(rec.ID()); err == nil {
		t.Fatal("record survived rm --force")
	}
	if _, err := os.Stat(filepath.Join(rec.Worktree, "local.txt")); err != nil {
		t.Fatalf("local path at the remote Worktree's path was touched: %v", err)
	}
	if b := git(t, root, "branch", "--list", "sirb/a"); b == "" {
		t.Fatal("Result Branch deleted")
	}
}

// An Abandoned copy's work kept to the side is named on diff, until the
// Branch holds it.
func TestDiffNamesKeptCopy(t *testing.T) {
	isolate(t)
	gitIdentity(t)
	rec, root := repoWithAgent(t, "a", agent.Working, map[string]string{"a.txt": "restarted\n"})
	git(t, root, "update-ref", "refs/sirb/abandoned/a/homebox/branch", git(t, root, "commit-tree", "-p", rec.Base, "-m", "old copy", rec.Base+"^{tree}"))
	want := "warning: an old copy of a, from before its restart, has work of its own in refs/sirb/abandoned/a/homebox/branch"
	if out, err := runErr(t, "diff", "a"); err != nil || !strings.Contains(out, want) {
		t.Fatalf("diff: %v\n%s", err, out)
	}
	git(t, root, "update-ref", "refs/sirb/abandoned/a/homebox/branch", rec.Base)
	if out, _ := runErr(t, "diff", "a"); strings.Contains(out, "old copy") {
		t.Fatalf("diff still warns:\n%s", out)
	}
}

// rm --delete-branch also drops the kept copies of Abandoned Machines.
func TestRmDeleteBranchDropsKeptCopies(t *testing.T) {
	isolate(t)
	gitIdentity(t)
	rec, root := repoWithAgent(t, "a", agent.Working, map[string]string{"a.txt": "restarted\n"})
	git(t, root, "update-ref", "refs/sirb/abandoned/a/homebox/branch", rec.Base)
	if out, err := runErr(t, "rm", "--delete-branch", "--force", "a"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if refs := git(t, root, "for-each-ref", "refs/sirb/abandoned/"); refs != "" {
		t.Fatalf("kept copies survived: %q", refs)
	}
}
