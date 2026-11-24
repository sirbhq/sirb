package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sirbhq/sirb/internal/agent"
)

func gitIdentity(t *testing.T) {
	t.Helper()
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "t")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "t@t")
	}
}

// An Agent that is still working (or was stopped by the watcher) has edits
// nobody committed yet; merge must include them.
func TestMergeCommitsWorktreeFirst(t *testing.T) {
	isolate(t)
	gitIdentity(t)
	rec, root := repoWithAgent(t, "x", agent.Working, map[string]string{"a.txt": "a\n"})
	os.WriteFile(filepath.Join(rec.Worktree, "late.txt"), []byte("late\n"), 0o644)

	if _, err := runErr(t, "merge", rec.Name); err != nil {
		t.Fatal(err)
	}
	if got := git(t, root, "show", "HEAD:late.txt"); got != "late" {
		t.Fatalf("uncommitted work not merged: %q", got)
	}
	if msg := git(t, rec.Worktree, "log", "-1", "--format=%s"); msg != "sirb: x checkpoint" {
		t.Fatalf("worktree commit = %q", msg)
	}
}

func TestDiffCommitsWorktreeFirst(t *testing.T) {
	isolate(t)
	gitIdentity(t)
	rec, _ := repoWithAgent(t, "x", agent.Working, map[string]string{"a.txt": "a\n"})
	os.WriteFile(filepath.Join(rec.Worktree, "late.txt"), []byte("late\n"), 0o644)

	var got map[string]string
	if err := json.Unmarshal([]byte(run(t, "diff", "--json", rec.Name)), &got); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got["diff"], "late.txt") {
		t.Fatalf("diff misses uncommitted work:\n%s", got["diff"])
	}
}

func TestRmDeleteBranchRefusesUnmergedWork(t *testing.T) {
	isolate(t)
	gitIdentity(t)
	rec, root := repoWithAgent(t, "x", agent.Stopped, map[string]string{"a.txt": "a\n"})

	_, err := runErr(t, "rm", "--delete-branch", rec.Name)
	if err == nil || err.Error() != "sirb/x has unmerged work; merge it first or pass --force" {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(rec.Worktree); err != nil {
		t.Fatal("worktree removed")
	}
	if _, err := agent.Load(rec.ID()); err != nil {
		t.Fatal("record removed")
	}
	if b := git(t, root, "branch", "--list", "sirb/x"); b == "" {
		t.Fatal("branch deleted")
	}

	if _, err := runErr(t, "rm", "--delete-branch", "--force", rec.Name); err != nil {
		t.Fatal(err)
	}
	if b := git(t, root, "branch", "--list", "sirb/x"); b != "" {
		t.Fatalf("branch kept with --force: %q", b)
	}
}

// Uncommitted edits in the Worktree count as unmerged work too.
func TestRmDeleteBranchRefusesUncommittedWork(t *testing.T) {
	isolate(t)
	gitIdentity(t)
	rec, _ := repoWithAgent(t, "x", agent.Stopped, map[string]string{"a.txt": "a\n"})
	git(t, rec.Root, "merge", "-q", "--ff-only", rec.Branch)
	os.WriteFile(filepath.Join(rec.Worktree, "late.txt"), []byte("late\n"), 0o644)
	if _, err := runErr(t, "rm", "--delete-branch", rec.Name); err == nil || !strings.Contains(err.Error(), "unmerged work") {
		t.Fatalf("err = %v", err)
	}
}

// After a merge, by cherry-pick or squash, the branch's work is in HEAD under
// other commit ids; deleting the branch is fine.
func TestRmDeleteBranchAfterMerge(t *testing.T) {
	for _, squash := range []bool{false, true} {
		isolate(t)
		gitIdentity(t)
		rec, root := repoWithAgent(t, "x", agent.Stopped, map[string]string{"a.txt": "a\n"})
		args := []string{"merge", rec.Name}
		if squash {
			args = append(args, "--squash")
		}
		if _, err := runErr(t, args...); err != nil {
			t.Fatal(err)
		}
		if _, err := runErr(t, "rm", "--delete-branch", rec.Name); err != nil {
			t.Fatalf("squash=%v: %v", squash, err)
		}
		if b := git(t, root, "branch", "--list", "sirb/x"); b != "" {
			t.Fatalf("branch kept: %q", b)
		}
	}
}
