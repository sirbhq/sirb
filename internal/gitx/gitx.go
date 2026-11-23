// Package gitx wraps the git operations sirb needs: Worktree base, Result
// Branch commit, diff and merge. It never modifies the user's index, stash or
// working tree except through an explicit Merge.
package gitx

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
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

	tmp, err := os.CreateTemp("", "sirb-index-*")
	if err != nil {
		return "", err
	}
	tmp.Close()
	defer os.Remove(tmp.Name())

	idx, err := out(root, "rev-parse", "--git-path", "index")
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(idx) {
		idx = filepath.Join(root, idx)
	}
	if data, err := os.ReadFile(idx); err == nil {
		if err := os.WriteFile(tmp.Name(), data, 0o600); err != nil {
			return "", err
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}

	env := []string{"GIT_INDEX_FILE=" + tmp.Name()}
	if _, err := run(root, env, "add", "-A"); err != nil {
		return "", err
	}
	tree, err := run(root, env, "write-tree")
	if err != nil {
		return "", err
	}
	tree = strings.TrimSpace(tree)
	if tree == headTree {
		return headSHA, nil
	}
	return out(root, "commit-tree", tree, "-p", headSHA, "-m", "sirb: uncommitted changes")
}

// AddWorktree creates a Worktree at path on a new branch started at base.
func AddWorktree(root, path, branch, base string) error {
	_, err := run(root, nil, "worktree", "add", "-b", branch, path, base)
	return err
}

// RemoveWorktree deletes the Worktree at path (the branch is kept).
func RemoveWorktree(root, path string) error {
	if _, err := run(root, nil, "worktree", "remove", "--force", path); err != nil {
		return err
	}
	_, err := run(root, nil, "worktree", "prune")
	return err
}

// CommitAll commits everything in the worktree; false when there was nothing to commit.
func CommitAll(worktree, message string) (bool, error) {
	if _, err := run(worktree, nil, "add", "-A"); err != nil {
		return false, err
	}
	if _, err := run(worktree, nil, "diff", "--cached", "--quiet"); err == nil {
		return false, nil
	} else if !isExit1(err) {
		return false, err
	}
	if _, err := run(worktree, nil, "commit", "-m", message); err != nil {
		return false, err
	}
	return true, nil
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

// Merge applies only the agent's commits (base..branch) onto the branch
// checked out in root, as individual commits or, with squash, one commit
// "sirb: <branch>". On conflict everything is rolled back and a *ConflictError
// is returned. Any other git failure is surfaced as is.
func Merge(root, base, branch string, squash bool) error {
	n, err := out(root, "rev-list", "--count", base+".."+branch)
	if err != nil {
		return err
	}
	if n == "0" {
		return nil
	}
	rng := base + ".." + branch
	args := []string{"cherry-pick"}
	if squash {
		args = append(args, "-n")
	}
	if _, pickErr := run(root, nil, append(args, rng)...); pickErr != nil {
		files, _ := out(root, "diff", "--name-only", "--diff-filter=U")
		if files == "" {
			// Dirty files in the way: nothing was started, leave as is. If a
			// pick is half done for another reason, roll it back.
			if _, err := run(root, nil, "rev-parse", "--verify", "-q", "CHERRY_PICK_HEAD"); err == nil {
				run(root, nil, "cherry-pick", "--abort")
			}
			return pickErr
		}
		run(root, nil, "cherry-pick", "--abort") // best effort: clears sequencer state
		if squash {
			run(root, nil, "reset", "--merge")
		}
		return &ConflictError{Files: strings.Split(files, "\n")}
	}
	if !squash {
		return nil
	}
	if _, err := run(root, nil, "diff", "--cached", "--quiet"); err == nil {
		return nil // agent commits net to nothing
	}
	_, err = run(root, nil, "commit", "-m", "sirb: "+branch)
	return err
}
