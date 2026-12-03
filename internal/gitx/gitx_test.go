package gitx

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func isolate(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

// initRepo makes a repo on branch main without any commit.
func initRepo(t *testing.T) string {
	t.Helper()
	isolate(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-b", "main")
	git(t, dir, "config", "user.name", "Test")
	git(t, dir, "config", "user.email", "test@example.com")
	git(t, dir, "config", "commit.gpgsign", "false")
	return dir
}

// newRepo makes a repo with one commit containing a.txt.
func newRepo(t *testing.T) string {
	t.Helper()
	dir := initRepo(t)
	write(t, dir, "a.txt", "one\ntwo\nthree\n")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-m", "init")
	return dir
}

func head(t *testing.T, dir string) string {
	return strings.TrimSpace(git(t, dir, "rev-parse", "HEAD"))
}

func TestBaseCleanIsHEAD(t *testing.T) {
	dir := newRepo(t)
	base, err := Base(dir)
	if err != nil {
		t.Fatal(err)
	}
	if base != head(t, dir) {
		t.Fatalf("base %s != HEAD %s", base, head(t, dir))
	}
}

func TestBaseIncludesUntrackedAndLeavesIndexAlone(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, ".gitignore", ".env\n")
	git(t, dir, "add", ".gitignore")
	git(t, dir, "commit", "-m", "ignore")
	write(t, dir, "stashed.txt", "x\n")
	git(t, dir, "add", "stashed.txt")
	git(t, dir, "stash")

	write(t, dir, "a.txt", "one\nTWO\nthree\n") // modified tracked, unstaged
	write(t, dir, "staged.txt", "staged\n")
	git(t, dir, "add", "staged.txt")
	write(t, dir, "notes.md", "notes\n")
	write(t, dir, ".env", "SECRET=1\n")

	snap := func() []string {
		return []string{
			git(t, dir, "status", "--porcelain"),
			git(t, dir, "diff", "--cached"),
			git(t, dir, "ls-files", "-s"),
			git(t, dir, "stash", "list"),
			git(t, dir, "rev-parse", "refs/stash"),
			git(t, dir, "rev-parse", "HEAD"),
		}
	}
	before := snap()

	base, err := Base(dir)
	if err != nil {
		t.Fatal(err)
	}
	if base == head(t, dir) {
		t.Fatal("base should be a temp commit, not HEAD")
	}
	if got := git(t, dir, "show", base+":a.txt"); got != "one\nTWO\nthree\n" {
		t.Fatalf("modification missing: %q", got)
	}
	files := git(t, dir, "ls-tree", "-r", "--name-only", base)
	for _, want := range []string{"staged.txt", "notes.md"} {
		if !strings.Contains(files, want) {
			t.Errorf("%s missing from base tree:\n%s", want, files)
		}
	}
	if strings.Contains(files, ".env") {
		t.Errorf(".env must not be in base tree:\n%s", files)
	}
	if parent := strings.TrimSpace(git(t, dir, "rev-parse", base+"^")); parent != head(t, dir) {
		t.Errorf("parent %s != HEAD", parent)
	}
	if subj := strings.TrimSpace(git(t, dir, "log", "-1", "--format=%s", base)); subj != "sirb: uncommitted changes" {
		t.Errorf("subject %q", subj)
	}

	after := snap()
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("repo state changed\nbefore: %q\nafter:  %q", before, after)
	}
}

func TestBaseNoCommits(t *testing.T) {
	dir := initRepo(t)
	_, err := Base(dir)
	if !errors.Is(err, ErrNoCommits) {
		t.Fatalf("got %v", err)
	}
	if !strings.Contains(err.Error(), "make a first commit, then run sirb again") {
		t.Fatalf("message: %v", err)
	}
}

func TestWorktreeOnBranch(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "a.txt", "changed\n")
	base, err := Base(dir)
	if err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(t.TempDir(), "wt")
	if err := AddWorktree(dir, wt, "sirb/x", base); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatal(err)
	}
	if b := strings.TrimSpace(git(t, wt, "rev-parse", "--abbrev-ref", "HEAD")); b != "sirb/x" {
		t.Fatalf("branch %q", b)
	}
	got, _ := os.ReadFile(filepath.Join(wt, "a.txt"))
	if string(got) != "changed\n" {
		t.Fatalf("content %q", got)
	}
	if err := RemoveWorktree(dir, wt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatalf("worktree still exists: %v", err)
	}
}

func TestCommitAllNoop(t *testing.T) {
	dir := newRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	if err := AddWorktree(dir, wt, "sirb/x", head(t, dir)); err != nil {
		t.Fatal(err)
	}
	ok, err := CommitAll(wt, "sirb/x", "msg")
	if err != nil || ok {
		t.Fatalf("clean: %v %v", ok, err)
	}
	write(t, wt, "new.txt", "n\n")
	ok, err = CommitAll(wt, "sirb/x", "agent work")
	if err != nil || !ok {
		t.Fatalf("dirty: %v %v", ok, err)
	}
	if s := strings.TrimSpace(git(t, wt, "log", "-1", "--format=%s")); s != "agent work" {
		t.Fatalf("subject %q", s)
	}
}

// agentSetup: user has uncommitted U, agent commits A1 and A2 in a worktree.
func agentSetup(t *testing.T) (dir, base string) {
	dir = newRepo(t)
	write(t, dir, "u.txt", "user work\n") // U, uncommitted
	base, err := Base(dir)
	if err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(t.TempDir(), "wt")
	if err := AddWorktree(dir, wt, "sirb/x", base); err != nil {
		t.Fatal(err)
	}
	write(t, wt, "a1.txt", "a1\n")
	if ok, err := CommitAll(wt, "sirb/x", "A1"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	write(t, wt, "a2.txt", "a2\n")
	if ok, err := CommitAll(wt, "sirb/x", "A2"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	return dir, base
}

func TestMergeOnlyAgentCommits(t *testing.T) {
	for _, squash := range []bool{false, true} {
		t.Run("squash="+strconv.FormatBool(squash), func(t *testing.T) {
			dir, base := agentSetup(t)
			start := head(t, dir)
			if err := Merge(dir, base, "sirb/x", squash); err != nil {
				t.Fatal(err)
			}
			n := strings.TrimSpace(git(t, dir, "rev-list", "--count", start+"..HEAD"))
			want := "2"
			if squash {
				want = "1"
			}
			if n != want {
				t.Fatalf("new commits = %s, want %s", n, want)
			}
			files := strings.Fields(git(t, dir, "diff", "--name-only", start, "HEAD"))
			if !reflect.DeepEqual(files, []string{"a1.txt", "a2.txt"}) {
				t.Fatalf("combined diff files %v", files)
			}
			for f, want := range map[string]string{"a1.txt": "a1\n", "a2.txt": "a2\n"} {
				if got := git(t, dir, "show", "HEAD:"+f); got != want {
					t.Fatalf("%s = %q, want %q", f, got, want)
				}
			}
			if squash {
				if s := strings.TrimSpace(git(t, dir, "log", "-1", "--format=%s")); s != "sirb: sirb/x" {
					t.Fatalf("subject %q", s)
				}
			}
			if strings.Contains(git(t, dir, "ls-tree", "-r", "--name-only", "HEAD"), "u.txt") {
				t.Fatal("U was committed")
			}
			if _, err := os.Stat(filepath.Join(dir, "u.txt")); err != nil {
				t.Fatal("U vanished")
			}
		})
	}
}

func TestMergeNothingToDo(t *testing.T) {
	dir := newRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	base := head(t, dir)
	if err := AddWorktree(dir, wt, "sirb/x", base); err != nil {
		t.Fatal(err)
	}
	if err := Merge(dir, base, "sirb/x", true); err != nil {
		t.Fatal(err)
	}
	if head(t, dir) != base {
		t.Fatal("HEAD moved")
	}
}

func TestMergeConflictAbortsCleanly(t *testing.T) {
	for _, squash := range []bool{false, true} {
		t.Run("squash="+strconv.FormatBool(squash), func(t *testing.T) {
			dir := newRepo(t)
			base := head(t, dir)
			wt := filepath.Join(t.TempDir(), "wt")
			if err := AddWorktree(dir, wt, "sirb/x", base); err != nil {
				t.Fatal(err)
			}
			write(t, wt, "b.txt", "fine\n")
			mustCommit(t, wt, "A1")
			write(t, wt, "a.txt", "one\nagent\nthree\n")
			mustCommit(t, wt, "A2")

			write(t, dir, "a.txt", "one\nuser\nthree\n")
			git(t, dir, "commit", "-am", "user edit")
			start := head(t, dir)
			before := git(t, dir, "status", "--porcelain")

			err := Merge(dir, base, "sirb/x", squash)
			var ce *ConflictError
			if !errors.As(err, &ce) {
				t.Fatalf("got %v", err)
			}
			if !reflect.DeepEqual(ce.Files, []string{"a.txt"}) {
				t.Fatalf("files %v", ce.Files)
			}
			if after := git(t, dir, "status", "--porcelain"); after != before {
				t.Fatalf("status changed: %q -> %q", before, after)
			}
			if head(t, dir) != start {
				t.Fatal("HEAD moved")
			}
			for _, f := range []string{"CHERRY_PICK_HEAD"} {
				if exec.Command("git", "-C", dir, "rev-parse", "--verify", "-q", f).Run() == nil {
					t.Fatalf("%s still present", f)
				}
			}
			if _, err := os.Stat(filepath.Join(dir, ".git", "sequencer")); err == nil {
				t.Fatal("sequencer still present")
			}
		})
	}
}

func TestMergeDirtyTreeSurfacesGitError(t *testing.T) {
	dir := newRepo(t)
	base := head(t, dir)
	wt := filepath.Join(t.TempDir(), "wt")
	if err := AddWorktree(dir, wt, "sirb/x", base); err != nil {
		t.Fatal(err)
	}
	write(t, wt, "a.txt", "one\nagent\nthree\n")
	mustCommit(t, wt, "A1")
	write(t, dir, "a.txt", "one\nuser dirty\nthree\n")
	err := Merge(dir, base, "sirb/x", false)
	if err == nil {
		t.Fatal("expected error")
	}
	var ce *ConflictError
	if errors.As(err, &ce) {
		t.Fatalf("should not be conflict error: %v", err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(got) != "one\nuser dirty\nthree\n" {
		t.Fatalf("user file changed: %q", got)
	}
}

func TestDiffStat(t *testing.T) {
	dir := newRepo(t)
	base := head(t, dir)
	wt := filepath.Join(t.TempDir(), "wt")
	if err := AddWorktree(dir, wt, "sirb/x", base); err != nil {
		t.Fatal(err)
	}
	write(t, wt, "a.txt", "one\nTWO\nthree\nfour\nfive\n") // -1 (two) +3
	mustCommit(t, wt, "edit")
	a, r, err := DiffStat(dir, base, "sirb/x")
	if err != nil || a != 3 || r != 1 {
		t.Fatalf("got %d %d %v", a, r, err)
	}
	d, err := Diff(dir, base, "sirb/x")
	if err != nil || !strings.Contains(d, "+TWO") {
		t.Fatalf("diff %q %v", d, err)
	}
}

func mustCommit(t *testing.T, wt, msg string) {
	t.Helper()
	if ok, err := CommitAll(wt, "sirb/x", msg); err != nil || !ok {
		t.Fatalf("CommitAll: %v %v", ok, err)
	}
}

func state(t *testing.T, dir string) []string {
	t.Helper()
	return []string{
		git(t, dir, "rev-parse", "HEAD"),
		git(t, dir, "status", "--porcelain"),
		git(t, dir, "diff", "--cached"),
		git(t, dir, "diff"),
	}
}

func assertNoPickInProgress(t *testing.T, dir string) {
	t.Helper()
	if exec.Command("git", "-C", dir, "rev-parse", "--verify", "-q", "CHERRY_PICK_HEAD").Run() == nil {
		t.Fatal("CHERRY_PICK_HEAD present")
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "sequencer")); err == nil {
		t.Fatal("sequencer present")
	}
}

func agentWorktree(t *testing.T, dir, base string) string {
	t.Helper()
	wt := filepath.Join(t.TempDir(), "wt")
	if err := AddWorktree(dir, wt, "sirb/x", base); err != nil {
		t.Fatal(err)
	}
	return wt
}

func TestMergeRefusesStagedChanges(t *testing.T) {
	for _, squash := range []bool{false, true} {
		t.Run("squash="+strconv.FormatBool(squash), func(t *testing.T) {
			dir := newRepo(t)
			base := head(t, dir)
			wt := agentWorktree(t, dir, base)
			write(t, wt, "b.txt", "b\n")
			mustCommit(t, wt, "A1")
			write(t, dir, "s.txt", "staged\n")
			git(t, dir, "add", "s.txt")
			before := state(t, dir)
			err := Merge(dir, base, "sirb/x", squash)
			if err == nil || !strings.Contains(err.Error(), "you have staged changes in "+dir+"; commit or unstage them, then merge again") {
				t.Fatalf("got %v", err)
			}
			if !reflect.DeepEqual(before, state(t, dir)) {
				t.Fatal("state changed")
			}
			assertNoPickInProgress(t, dir)
		})
	}
}

func TestMergeBlockedLaterCommitRollsBack(t *testing.T) {
	for _, squash := range []bool{false, true} {
		t.Run("squash="+strconv.FormatBool(squash), func(t *testing.T) {
			dir := newRepo(t)
			write(t, dir, "c.txt", "c\n")
			git(t, dir, "add", "c.txt")
			git(t, dir, "commit", "-m", "c")
			base := head(t, dir)
			wt := agentWorktree(t, dir, base)
			write(t, wt, "b.txt", "b\n")
			mustCommit(t, wt, "A1")
			write(t, wt, "c.txt", "agent c\n")
			mustCommit(t, wt, "A2")
			write(t, dir, "c.txt", "user dirty\n")
			before := state(t, dir)
			err := Merge(dir, base, "sirb/x", squash)
			if err == nil {
				t.Fatal("expected error")
			}
			var ce *ConflictError
			if errors.As(err, &ce) {
				t.Fatalf("not a conflict: %v", err)
			}
			if !reflect.DeepEqual(before, state(t, dir)) {
				t.Fatalf("state changed: %v", err)
			}
			assertNoPickInProgress(t, dir)
			if got, _ := os.ReadFile(filepath.Join(dir, "c.txt")); string(got) != "user dirty\n" {
				t.Fatalf("c.txt %q", got)
			}
			if _, err := os.Stat(filepath.Join(dir, "b.txt")); err == nil {
				t.Fatal("b.txt leaked")
			}
		})
	}
}

func TestMergeConflictKeepsUnstagedAndUntracked(t *testing.T) {
	for _, squash := range []bool{false, true} {
		t.Run("squash="+strconv.FormatBool(squash), func(t *testing.T) {
			dir := newRepo(t)
			write(t, dir, "other.txt", "o\n")
			git(t, dir, "add", "other.txt")
			git(t, dir, "commit", "-m", "other")
			base := head(t, dir)
			wt := agentWorktree(t, dir, base)
			write(t, wt, "a.txt", "one\nagent\nthree\n")
			mustCommit(t, wt, "A1")
			write(t, dir, "a.txt", "one\nuser\nthree\n")
			git(t, dir, "commit", "-am", "user edit")
			write(t, dir, "other.txt", "o edited\n")
			write(t, dir, "untracked.txt", "u\n")
			before := state(t, dir)
			err := Merge(dir, base, "sirb/x", squash)
			var ce *ConflictError
			if !errors.As(err, &ce) || !reflect.DeepEqual(ce.Files, []string{"a.txt"}) {
				t.Fatalf("got %v", err)
			}
			if !reflect.DeepEqual(before, state(t, dir)) {
				t.Fatal("state changed")
			}
			assertNoPickInProgress(t, dir)
			if got, _ := os.ReadFile(filepath.Join(dir, "other.txt")); string(got) != "o edited\n" {
				t.Fatalf("other.txt %q", got)
			}
			if got, _ := os.ReadFile(filepath.Join(dir, "untracked.txt")); string(got) != "u\n" {
				t.Fatalf("untracked.txt %q", got)
			}
		})
	}
}

func TestMerged(t *testing.T) {
	cases := map[string]func(dir, base string){
		"unmerged":    func(dir, base string) {},
		"cherry-pick": func(dir, base string) { Merge(dir, base, "sirb/x", false) },
		"squash":      func(dir, base string) { Merge(dir, base, "sirb/x", true) },
		"ff":          func(dir, base string) { git(t, dir, "merge", "-q", "--ff-only", "sirb/x") },
		// An external diff tool that prints nothing must not make work look merged.
		"unmerged, diff.external": func(dir, base string) { git(t, dir, "config", "diff.external", "true") },
	}
	for name, merge := range cases {
		t.Run(name, func(t *testing.T) {
			dir := newRepo(t)
			base := head(t, dir)
			wt := agentWorktree(t, dir, base)
			write(t, wt, "b.txt", "b\n")
			mustCommit(t, wt, "A1")
			merge(dir, base)
			ok, err := Merged(dir, base, "sirb/x")
			if err != nil {
				t.Fatal(err)
			}
			if want := !strings.HasPrefix(name, "unmerged"); ok != want {
				t.Fatalf("Merged = %v, want %v", ok, want)
			}
		})
	}
}

func TestMergedNoAgentCommits(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "u.txt", "user work\n") // base is a snapshot commit, not the agent's work
	base, err := Base(dir)
	if err != nil {
		t.Fatal(err)
	}
	agentWorktree(t, dir, base)
	if ok, err := Merged(dir, base, "sirb/x"); err != nil || !ok {
		t.Fatalf("Merged = %v, %v", ok, err)
	}
}

func TestDirty(t *testing.T) {
	dir := newRepo(t)
	if d, err := Dirty(dir); err != nil || d {
		t.Fatalf("clean: %v %v", d, err)
	}
	write(t, dir, "n.txt", "n\n")
	if d, err := Dirty(dir); err != nil || !d {
		t.Fatalf("untracked: %v %v", d, err)
	}
}

// A git operation the user has in progress in Root must not be touched: the
// rollback's cherry-pick --abort / reset --merge would clobber it.
func TestMergeRefusesOperationInProgress(t *testing.T) {
	cases := map[string]func(t *testing.T, dir string){
		"cherry-pick": func(t *testing.T, dir string) {
			git(t, dir, "checkout", "-q", "-b", "other")
			write(t, dir, "a.txt", "other\n")
			git(t, dir, "commit", "-q", "-am", "other")
			git(t, dir, "checkout", "-q", "main")
			write(t, dir, "a.txt", "mine\n")
			git(t, dir, "commit", "-q", "-am", "mine")
			if exec.Command("git", "-C", dir, "cherry-pick", "other").Run() == nil {
				t.Fatal("cherry-pick did not stop")
			}
		},
		"rebase": func(t *testing.T, dir string) {
			git(t, dir, "checkout", "-q", "-b", "other")
			write(t, dir, "a.txt", "other\n")
			git(t, dir, "commit", "-q", "-am", "other")
			git(t, dir, "checkout", "-q", "main")
			write(t, dir, "a.txt", "mine\n")
			git(t, dir, "commit", "-q", "-am", "mine")
			git(t, dir, "checkout", "-q", "other")
			if exec.Command("git", "-C", dir, "rebase", "main").Run() == nil {
				t.Fatal("rebase did not stop")
			}
		},
		// Stopped without a conflict: the index is clean.
		"rebase/clean-stop": func(t *testing.T, dir string) {
			git(t, dir, "checkout", "-q", "-b", "other")
			write(t, dir, "o.txt", "other\n")
			git(t, dir, "add", "o.txt")
			git(t, dir, "commit", "-q", "-m", "other")
			git(t, dir, "checkout", "-q", "main")
			write(t, dir, "m.txt", "mine\n")
			git(t, dir, "add", "m.txt")
			git(t, dir, "commit", "-q", "-m", "mine")
			git(t, dir, "checkout", "-q", "other")
			if exec.Command("git", "-C", dir, "rebase", "--exec", "false", "main").Run() == nil {
				t.Fatal("rebase did not stop")
			}
		},
	}
	for name, begin := range cases {
		op, _, _ := strings.Cut(name, "/")
		t.Run(name, func(t *testing.T) {
			dir := newRepo(t)
			base := head(t, dir)
			wt := agentWorktree(t, dir, base)
			write(t, wt, "b.txt", "b\n")
			mustCommit(t, wt, "A1")
			begin(t, dir)
			before := state(t, dir)
			err := Merge(dir, base, "sirb/x", false)
			want := "a git " + op + " is in progress in " + dir + "; finish or abort it, then merge again"
			if err == nil || err.Error() != want {
				t.Fatalf("err = %v, want %q", err, want)
			}
			if !reflect.DeepEqual(before, state(t, dir)) {
				t.Fatal("state changed")
			}
		})
	}
}

func TestCommitAllRefusesOtherBranch(t *testing.T) {
	dir := newRepo(t)
	wt := agentWorktree(t, dir, head(t, dir))
	git(t, wt, "checkout", "-q", "-b", "elsewhere")
	write(t, wt, "n.txt", "n\n")
	if ok, err := CommitAll(wt, "sirb/x", "snap"); err == nil || ok {
		t.Fatalf("committed on the wrong branch: %v %v", ok, err)
	}
	if n := strings.TrimSpace(git(t, wt, "rev-list", "--count", "elsewhere")); n != "1" {
		t.Fatalf("elsewhere has %s commits", n)
	}
}

func TestCommitAllConcurrent(t *testing.T) {
	dir := newRepo(t)
	wt := agentWorktree(t, dir, head(t, dir))
	errs := make(chan error, 8)
	for i := range 8 {
		go func() {
			write(t, wt, fmt.Sprintf("f%d.txt", i), "x\n")
			_, err := CommitAll(wt, "sirb/x", "snap")
			errs <- err
		}()
	}
	for range 8 {
		if err := <-errs; err != nil {
			t.Fatal(err) // e.g. index.lock exists
		}
	}
}

func TestCheckpointRefLeavesWorktreeAlone(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "staged.txt", "s\n")
	git(t, dir, "add", "staged.txt")
	write(t, dir, "a.txt", "edited\n")
	write(t, dir, "new.txt", "untracked\n")
	write(t, dir, ".gitignore", "ignored.txt\n")
	write(t, dir, "ignored.txt", "x\n")
	h, status := head(t, dir), git(t, dir, "status", "--porcelain")

	sha, changed, err := CheckpointRef(dir, "x")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if got := strings.TrimSpace(git(t, dir, "rev-parse", "refs/sirb/checkpoints/x")); got != sha {
		t.Fatalf("ref %s, returned %s", got, sha)
	}
	if p := strings.TrimSpace(git(t, dir, "rev-parse", sha+"^")); p != h {
		t.Fatalf("parent %s, HEAD %s", p, h)
	}
	for name, want := range map[string]string{"staged.txt": "s\n", "a.txt": "edited\n", "new.txt": "untracked\n"} {
		if got := git(t, dir, "show", sha+":"+name); got != want {
			t.Fatalf("%s = %q, want %q", name, got, want)
		}
	}
	if files := git(t, dir, "ls-tree", "--name-only", sha); strings.Contains(files, "ignored.txt") {
		t.Fatalf("ignored file checkpointed: %s", files)
	}
	if head(t, dir) != h || git(t, dir, "status", "--porcelain") != status {
		t.Fatal("HEAD or status changed")
	}
	if b := strings.TrimSpace(git(t, dir, "symbolic-ref", "HEAD")); b != "refs/heads/main" {
		t.Fatalf("on %s", b)
	}

	sha2, changed, err := CheckpointRef(dir, "x")
	if err != nil || changed || sha2 != sha {
		t.Fatalf("second call: sha=%s changed=%v err=%v", sha2, changed, err)
	}

	// A commit of the same tree (CommitAll on done) moves the parent.
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "done")
	c := head(t, dir)
	sha3, changed, err := CheckpointRef(dir, "x")
	if err != nil || !changed {
		t.Fatalf("after commit: changed=%v err=%v", changed, err)
	}
	if p := strings.TrimSpace(git(t, dir, "rev-parse", sha3+"^")); p != c {
		t.Fatalf("parent %s, want new HEAD %s", p, c)
	}
	if _, changed, err := CheckpointRef(dir, "x"); err != nil || changed {
		t.Fatalf("again: changed=%v err=%v", changed, err)
	}
}

func TestCheckpointRefUnbornHEAD(t *testing.T) {
	dir := initRepo(t)
	write(t, dir, "a.txt", "a\n")
	if sha, changed, err := CheckpointRef(dir, "x"); err != nil || changed || sha != "" {
		t.Fatalf("sha=%q changed=%v err=%v", sha, changed, err)
	}
}

func TestSessionRef(t *testing.T) {
	dir := newRepo(t)
	files := map[string][]byte{".claude/projects/-a/1.jsonl": []byte("one\n"), ".codex/x.jsonl": []byte("two\n")}
	changed, err := SessionRef(dir, "x", files)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	first := strings.TrimSpace(git(t, dir, "rev-parse", "refs/sirb/sessions/x"))
	if got := git(t, dir, "show", "refs/sirb/sessions/x:.claude/projects/-a/1.jsonl"); got != "one\n" {
		t.Fatalf("file = %q", got)
	}
	if changed, err := SessionRef(dir, "x", files); err != nil || changed {
		t.Fatalf("same files: changed=%v err=%v", changed, err)
	}
	files[".codex/x.jsonl"] = []byte("three\n")
	if changed, err := SessionRef(dir, "x", files); err != nil || !changed {
		t.Fatalf("new files: changed=%v err=%v", changed, err)
	}
	if p := strings.TrimSpace(git(t, dir, "rev-parse", "refs/sirb/sessions/x^")); p != first {
		t.Fatalf("parent %s, want %s", p, first)
	}
	if s := git(t, dir, "status", "--porcelain"); s != "" {
		t.Fatalf("status = %q", s)
	}
	if _, err := SessionRef(dir, "x", map[string][]byte{"../evil": nil}); err == nil {
		t.Fatal("a path outside home was accepted")
	}
}
