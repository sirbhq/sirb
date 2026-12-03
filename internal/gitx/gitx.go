// Package gitx wraps the git operations sirb needs: Worktree base, Result
// Branch commit, diff and merge. It never modifies the user's index, stash or
// working tree except through an explicit Merge.
package gitx

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ErrNoCommits is returned when the repository has no commit to base a Worktree on.
var ErrNoCommits = errors.New("this repository has no commits yet: make a first commit, then run sirb again")

// ConflictError reports a merge that conflicted and was aborted.
type ConflictError struct{ Files []string }

func (e *ConflictError) Error() string {
	return "merge conflict in " + strings.Join(e.Files, ", ")
}

// run executes git in dir with extra environment and returns raw stdout.
// Errors include git's stderr.
func run(dir string, env []string, args ...string) (string, error) {
	return runTimeout(0, dir, env, args...)
}

// runTimeout is run with a deadline; 0 means none.
func runTimeout(timeout time.Duration, dir string, env []string, args ...string) (string, error) {
	return runStdin(timeout, dir, env, nil, args...)
}

// runStdin is runTimeout with stdin.
func runStdin(timeout time.Duration, dir string, env []string, stdin []byte, args ...string) (string, error) {
	ctx := context.Background()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func out(dir string, args ...string) (string, error) {
	s, err := run(dir, nil, args...)
	return strings.TrimSpace(s), err
}

// Base returns the commit a Worktree starts from: HEAD when the working tree
// is clean, otherwise a commit (child of HEAD) that snapshots tracked changes,
// staged changes and untracked, non-ignored files. The user's index, working
// tree and stash are left untouched.
func Base(root string) (string, error) {
	if _, err := run(root, nil, "rev-parse", "--verify", "-q", "HEAD"); err != nil {
		return "", ErrNoCommits
	}
	headSHA, err := out(root, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	headTree, err := out(root, "rev-parse", "HEAD^{tree}")
	if err != nil {
		return "", err
	}
	tree, err := snapshotTree(root, 0)
	if err != nil {
		return "", err
	}
	if tree == headTree {
		return headSHA, nil
	}
	return out(root, "commit-tree", tree, "-p", headSHA, "-m", "sirb: uncommitted changes")
}

// snapshotTree writes the tree of dir's working state (tracked changes,
// staged changes and untracked, non-ignored files) through a copy of its
// index, so the real index and the files are left untouched. Each git call
// is bounded by timeout (0: none).
func snapshotTree(dir string, timeout time.Duration) (string, error) {
	tmp, err := os.CreateTemp("", "sirb-index-*")
	if err != nil {
		return "", err
	}
	tmp.Close()
	defer os.Remove(tmp.Name())

	idx, err := out(dir, "rev-parse", "--git-path", "index")
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(idx) {
		idx = filepath.Join(dir, idx)
	}
	if data, err := os.ReadFile(idx); err == nil {
		if err := os.WriteFile(tmp.Name(), data, 0o600); err != nil {
			return "", err
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}

	env := []string{"GIT_INDEX_FILE=" + tmp.Name()}
	if _, err := runTimeout(timeout, dir, env, "add", "-A"); err != nil {
		return "", err
	}
	tree, err := runTimeout(timeout, dir, env, "write-tree")
	return strings.TrimSpace(tree), err
}

// CheckpointRef writes worktree's full state, untracked non-ignored files
// included, as a commit whose parent is HEAD to refs/sirb/checkpoints/<agent>.
// It writes nothing (changed false) when the ref already holds that tree on
// that HEAD, or when HEAD has no commit yet. The branch, the real index and
// the files are left untouched.
func CheckpointRef(worktree, agent string) (sha string, changed bool, err error) {
	unlock, err := lockWorktree(worktree)
	if err != nil {
		return "", false, err
	}
	defer unlock()
	head, err := runTimeout(commitTimeout, worktree, nil, "rev-parse", "--verify", "-q", "HEAD")
	if err != nil {
		return "", false, nil // unborn HEAD: nothing to be a child of
	}
	head = strings.TrimSpace(head)
	ref := "refs/sirb/checkpoints/" + agent
	tree, err := snapshotTree(worktree, commitTimeout)
	if err != nil {
		return "", false, err
	}
	if old, ok := refTree(worktree, ref); ok && old.tree == tree && old.parents == head {
		return old.sha, false, nil
	}
	sha, err = commitRef(worktree, ref, tree, "sirb: "+agent+" checkpoint", head)
	return sha, err == nil, err
}

// SessionRef writes files (paths relative to the CLI's home) as a commit on
// refs/sirb/sessions/<agent> whose parent is the previous one. It writes
// nothing (changed false) when the tree is already the ref's. Neither the
// Worktree's index nor its files are touched.
func SessionRef(worktree, agent string, files map[string][]byte) (changed bool, err error) {
	var list strings.Builder
	for p, b := range files {
		if !filepath.IsLocal(p) || strings.ContainsAny(p, "\n\t") {
			return false, fmt.Errorf("session file %q is not a plain path inside home", p)
		}
		blob, err := runStdin(commitTimeout, worktree, nil, b, "hash-object", "-w", "--stdin")
		if err != nil {
			return false, err
		}
		fmt.Fprintf(&list, "100644 blob %s\t%s\n", strings.TrimSpace(blob), filepath.ToSlash(p))
	}
	unlock, err := lockWorktree(worktree)
	if err != nil {
		return false, err
	}
	defer unlock()
	tmp, err := os.MkdirTemp("", "sirb-index-*")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(tmp, "index")}
	if _, err := runStdin(commitTimeout, worktree, env, []byte(list.String()), "update-index", "--add", "--index-info"); err != nil {
		return false, err
	}
	tree, err := runTimeout(commitTimeout, worktree, env, "write-tree")
	if err != nil {
		return false, err
	}
	tree = strings.TrimSpace(tree)
	ref := "refs/sirb/sessions/" + agent
	old, ok := refTree(worktree, ref)
	if ok && old.tree == tree {
		return false, nil
	}
	var parents []string
	if ok {
		parents = append(parents, old.sha)
	}
	_, err = commitRef(worktree, ref, tree, "sirb: "+agent+" session", parents...)
	return err == nil, err
}

type commitTree struct{ sha, tree, parents string }

// refTree returns the commit ref points at, its tree and its parents
// (space-separated); false when ref does not exist.
func refTree(dir, ref string) (commitTree, bool) {
	s, err := runTimeout(commitTimeout, dir, nil, "log", "-1", "--format=%H %T %P", ref, "--")
	f := strings.Fields(s)
	if err != nil || len(f) < 2 {
		return commitTree{}, false
	}
	return commitTree{f[0], f[1], strings.Join(f[2:], " ")}, true
}

// commitRef commits tree with parents and points ref at it. Like CommitAll it
// is a sirb snapshot: never signed.
func commitRef(dir, ref, tree, msg string, parents ...string) (string, error) {
	args := []string{"commit-tree", "--no-gpg-sign", tree, "-m", msg}
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	sha, err := runTimeout(commitTimeout, dir, nil, args...)
	if err != nil {
		return "", err
	}
	sha = strings.TrimSpace(sha)
	if _, err := runTimeout(commitTimeout, dir, nil, "update-ref", ref, sha); err != nil {
		return "", err
	}
	return sha, nil
}

// Refs maps each ref under patterns (for-each-ref patterns: a full name or a
// prefix ending in /) to its SHA, in one git call.
func Refs(dir string, patterns ...string) (map[string]string, error) {
	s, err := out(dir, append([]string{"for-each-ref", "--format=%(refname) %(objectname)"}, patterns...)...)
	if err != nil {
		return nil, err
	}
	refs := map[string]string{}
	for _, l := range strings.Split(s, "\n") {
		if name, sha, ok := strings.Cut(l, " "); ok {
			refs[name] = sha
		}
	}
	return refs, nil
}

// DeleteRefs removes the Checkpoint and saved-session refs of agent from the
// repo at dir. Missing refs are fine.
func DeleteRefs(dir, agent string) error {
	_, err := runStdin(commitTimeout, dir, nil, []byte(DeleteRefsInput(agent)), "update-ref", "--stdin")
	return err
}

// DeleteRefsInput is the `git update-ref --stdin` input that deletes agent's
// Checkpoint and saved-session refs.
func DeleteRefsInput(agent string) string {
	return "delete refs/sirb/checkpoints/" + agent + "\ndelete refs/sirb/sessions/" + agent + "\n"
}

// AddWorktree creates a Worktree at path on a new branch started at base.
func AddWorktree(root, path, branch, base string) error {
	_, err := run(root, nil, "worktree", "add", "-b", branch, path, base)
	return err
}

// RemoveWorktree deletes the Worktree at path (the branch is kept). Callers
// must CommitAll first: --force discards uncommitted edits.
func RemoveWorktree(root, path string) error {
	if _, err := run(root, nil, "worktree", "remove", "--force", path); err != nil {
		return err
	}
	_, err := run(root, nil, "worktree", "prune")
	return err
}

// commitTimeout bounds each git call CommitAll makes.
const commitTimeout = 60 * time.Second

// CommitAll commits everything in the worktree to branch; false when there
// was nothing to commit. It is a sirb snapshot, not the user's commit: it
// skips signing and hooks, and each git call is bounded by commitTimeout.
// It refuses when the worktree is not on branch (the Agent checked out
// another one), and takes a per-worktree lock so two sirb processes (the
// watcher and a stop) never race for git's index.lock.
func CommitAll(worktree, branch, message string) (bool, error) {
	unlock, err := lockWorktree(worktree)
	if err != nil {
		return false, err
	}
	defer unlock()
	if cur, err := runTimeout(commitTimeout, worktree, nil, "symbolic-ref", "--quiet", "HEAD"); err != nil || strings.TrimSpace(cur) != "refs/heads/"+branch {
		return false, fmt.Errorf("%s is not on %s (it is on %q): not committing", worktree, branch, strings.TrimPrefix(strings.TrimSpace(cur), "refs/heads/"))
	}
	if _, err := runTimeout(commitTimeout, worktree, nil, "add", "-A"); err != nil {
		return false, err
	}
	if _, err := runTimeout(commitTimeout, worktree, nil, "diff", "--cached", "--quiet"); err == nil {
		return false, nil
	} else if !isExit1(err) {
		return false, err
	}
	if _, err := runTimeout(commitTimeout, worktree, nil, "-c", "commit.gpgsign=false", "commit", "--no-verify", "-m", message); err != nil {
		return false, err
	}
	return true, nil
}

// lockWorktree takes an exclusive lock for worktree, shared by every sirb
// process on this machine.
func lockWorktree(worktree string) (func(), error) {
	sum := sha256.Sum256([]byte(filepath.Clean(worktree)))
	f, err := os.OpenFile(filepath.Join(os.TempDir(), fmt.Sprintf("sirb-commit-%x.lock", sum[:8])), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

func isExit1(err error) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee) && ee.ExitCode() == 1
}

// Diff returns the patch from base to branch.
func Diff(root, base, branch string) (string, error) {
	return run(root, nil, "diff", base, branch)
}

// DiffStat returns added and removed line counts from base to branch.
func DiffStat(root, base, branch string) (added, removed int, err error) {
	s, err := run(root, nil, "diff", "--numstat", base, branch)
	if err != nil {
		return 0, 0, err
	}
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		a, errA := strconv.Atoi(f[0]) // binary files show "-"
		r, errR := strconv.Atoi(f[1])
		if errA == nil {
			added += a
		}
		if errR == nil {
			removed += r
		}
	}
	return added, removed, nil
}

// Merged reports whether the agent's work (base..branch) is already in
// root's HEAD: its commits are ancestors of HEAD, or, after a cherry-pick or
// squash merge gave them other ids, the whole patch base..branch is in HEAD's
// tree (it reverse-applies cleanly). No agent commits counts as merged.
func Merged(root, base, branch string) (bool, error) {
	n, err := out(root, "rev-list", "--count", "HEAD.."+branch, "^"+base)
	if err != nil {
		return false, err
	}
	if n == "0" {
		return true, nil
	}
	// Merging branch into HEAD changes nothing iff its work is already there
	// (fast-forwarded, cherry-picked or squashed). merge-tree never runs the
	// user's diff.external or textconv, which could hide changes.
	merged, err := run(root, nil, "merge-tree", "--write-tree", "--merge-base="+base, "HEAD", branch)
	if err != nil {
		return false, nil // conflicts: HEAD lacks or contradicts the work
	}
	tree, err := out(root, "rev-parse", "HEAD^{tree}")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(merged) == tree, nil
}

// Dirty reports whether the worktree has uncommitted changes, untracked
// non-ignored files included.
func Dirty(worktree string) (bool, error) {
	s, err := out(worktree, "status", "--porcelain")
	return s != "", err
}

// Merge applies only the agent's commits (base..branch) onto the branch
// checked out in root, as individual commits or, with squash, one commit
// "sirb: <branch>". It is all-or-nothing: it refuses up front when the index
// has staged changes or a git operation (cherry-pick, revert, merge, rebase)
// is in progress, and on any failure the branch tip, index and working
// tree are restored. A conflict returns *ConflictError; any other git failure
// is returned as is. If the rollback itself fails, the error says the repo
// needs attention.
func Merge(root, base, branch string, squash bool) error {
	if op, err := inProgress(root); err != nil {
		return err
	} else if op != "" {
		return fmt.Errorf("a git %s is in progress in %s; finish or abort it, then merge again", op, root)
	}
	n, err := out(root, "rev-list", "--count", base+".."+branch)
	if err != nil {
		return err
	}
	if n == "0" {
		return nil
	}
	if _, err := run(root, nil, "diff", "--cached", "--quiet"); err == nil {
		// index clean
	} else if isExit1(err) {
		return fmt.Errorf("you have staged changes in %s; commit or unstage them, then merge again", root)
	} else {
		return err
	}
	start, err := out(root, "rev-parse", "HEAD")
	if err != nil {
		return err
	}

	args := []string{"cherry-pick"}
	if squash {
		args = append(args, "-n")
	}
	_, pickErr := run(root, nil, append(args, base+".."+branch)...)
	if pickErr == nil && squash {
		if _, err := run(root, nil, "diff", "--cached", "--quiet"); err == nil {
			return nil // agent commits net to nothing
		}
		_, pickErr = run(root, nil, "commit", "-m", "sirb: "+branch)
	}
	if pickErr == nil {
		return nil
	}

	files, filesErr := out(root, "diff", "--name-only", "--diff-filter=U")
	if rbErr := rollback(root, start); rbErr != nil {
		return fmt.Errorf("repository %s needs attention, merge failed (%v) and rollback failed: %w", root, pickErr, rbErr)
	}
	if filesErr == nil && files != "" {
		return &ConflictError{Files: strings.Split(files, "\n")}
	}
	return pickErr
}

// inProgress names the git operation the user has under way in root
// (cherry-pick, revert, merge, rebase), or "".
func inProgress(root string) (string, error) {
	for _, st := range []struct{ path, op string }{
		{"CHERRY_PICK_HEAD", "cherry-pick"},
		{"REVERT_HEAD", "revert"},
		{"MERGE_HEAD", "merge"},
		{"rebase-merge", "rebase"},
		{"rebase-apply", "rebase"},
		{"sequencer", "cherry-pick or revert"},
	} {
		p, err := out(root, "rev-parse", "--git-path", st.path)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, p)
		}
		if _, err := os.Stat(p); err == nil {
			return st.op, nil
		} else if !os.IsNotExist(err) {
			return "", err
		}
	}
	return "", nil
}

// rollback returns root to start with a clean index and verifies it.
func rollback(root, start string) error {
	run(root, nil, "cherry-pick", "--abort") // errors when nothing is in progress
	if !restored(root, start) {
		if _, err := run(root, nil, "reset", "--merge", start); err != nil {
			return err
		}
		run(root, nil, "cherry-pick", "--quit")
	}
	if !restored(root, start) {
		return errors.New("HEAD, index or cherry-pick state differs from before the merge")
	}
	return nil
}

func restored(root, start string) bool {
	if h, err := out(root, "rev-parse", "HEAD"); err != nil || h != start {
		return false
	}
	if _, err := run(root, nil, "diff", "--cached", "--quiet"); err != nil {
		return false
	}
	if u, err := out(root, "diff", "--name-only", "--diff-filter=U"); err != nil || u != "" {
		return false
	}
	if _, err := run(root, nil, "rev-parse", "--verify", "-q", "CHERRY_PICK_HEAD"); err == nil {
		return false
	}
	sp, err := out(root, "rev-parse", "--git-path", "sequencer")
	if err != nil {
		return false
	}
	if !filepath.IsAbs(sp) {
		sp = filepath.Join(root, sp)
	}
	_, err = os.Stat(sp)
	return os.IsNotExist(err)
}
