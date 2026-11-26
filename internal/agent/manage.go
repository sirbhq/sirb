package agent

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sirbhq/sirb/internal/gitx"
	"github.com/sirbhq/sirb/internal/tmux"
)

// sirbBinary finds the sirb that resumed windows run. Tests replace it.
var sirbBinary = Binary

// Resolve finds one Agent by full ID ("<workspace>/<name>") or by bare name.
// A bare name that more than one Workspace has is an error listing the IDs.
func Resolve(nameOrID string) (Record, error) {
	if strings.Contains(nameOrID, "/") {
		r, err := Load(nameOrID)
		if errors.Is(err, os.ErrNotExist) {
			return Record{}, fmt.Errorf("no agent named %s", nameOrID)
		}
		return r, err
	}
	recs, err := List()
	if err != nil {
		return Record{}, err
	}
	var hits []Record
	for _, r := range recs {
		if r.Name == nameOrID {
			hits = append(hits, r)
		}
	}
	switch len(hits) {
	case 0:
		return Record{}, fmt.Errorf("no agent named %s", nameOrID)
	case 1:
		return hits[0], nil
	}
	ids := make([]string, len(hits))
	for i, r := range hits {
		ids[i] = r.ID()
	}
	return Record{}, fmt.Errorf("%s is ambiguous: use one of %s", nameOrID, strings.Join(ids, ", "))
}

// exitWait is how long Stop waits for the CLI to exit after its pane is
// killed, so work it saves on the way out is in the commit.
const exitWait = 2 * time.Second

// Stop kills the Agent's pane, waits up to exitWait for the CLI's processes
// to exit, commits its Worktree ("sirb: <name> stopped") and marks it
// stopped. Stopping a stopped Agent only drops its dead pane, if one is left.
// If the commit fails the Agent is still stopped (its pane is gone) and the
// error returned.
func Stop(c *tmux.Client, id string) error {
	rec, err := Load(id)
	if err != nil {
		return err
	}
	var pane tmux.PaneInfo
	var hasPane bool
	if rec.PaneID != "" {
		panes, err := c.Panes()
		if err != nil {
			return err
		}
		// Only this Agent's pane: a reused pane id is someone else's.
		p, ok := panes[rec.PaneID]
		pane, hasPane = p, ok && p.Agent == id
	}
	if rec.State == Stopped {
		if hasPane && pane.Dead {
			return c.Kill(rec.PaneID)
		}
		return nil
	}
	if hasPane {
		var procs []int
		if pid, err := c.PanePID(rec.PaneID); err == nil && !pane.Dead {
			procs = processTree(pid)
		}
		if err := c.Kill(rec.PaneID); err != nil {
			return err
		}
		waitExit(procs, exitWait)
	}
	var commitErr error
	if rec.Worktree != "" { // a plain tab has nothing to commit
		_, commitErr = gitx.CommitAll(rec.Worktree, rec.Branch, "sirb: "+rec.Name+" stopped")
	}
	if err := Update(id, func(r *Record) {
		r.State = Stopped
		r.Detected = ""
		r.UpdatedAt = time.Now()
	}); err != nil {
		return errors.Join(commitErr, err)
	}
	if commitErr != nil {
		return fmt.Errorf("commit %s: %w", id, commitErr)
	}
	return nil
}

// processTree returns pid and every process below it.
func processTree(pid int) []int {
	all := []int{pid}
	for i := 0; i < len(all); i++ {
		out, _ := exec.Command("pgrep", "-P", strconv.Itoa(all[i])).Output()
		for _, f := range strings.Fields(string(out)) {
			if n, err := strconv.Atoi(f); err == nil {
				all = append(all, n)
			}
		}
	}
	return all
}

// waitExit polls until none of pids is alive, or timeout.
func waitExit(pids []int, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for _, pid := range pids {
		for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
	}
}

// Resume reopens a stopped Agent's window in its same Worktree; the CLI
// continues its last session (SIRB_RESUME=1). A shell tab gets a new shell,
// idle. The old pane, if it is still
// there and dead, is closed.
func Resume(c *tmux.Client, id string) error { return ResumeWith(c, id, nil) }

// ResumeWith is Resume with extraEnv added to the window's env (non-secret
// only, as for Launch).
func ResumeWith(c *tmux.Client, id string, extraEnv map[string]string) error {
	rec, err := Load(id)
	if err != nil {
		return err
	}
	if rec.State != Stopped {
		return fmt.Errorf("%s is %s, not stopped", id, rec.State)
	}
	if _, err := os.Stat(rec.Worktree); err != nil && !rec.Plain() {
		return fmt.Errorf("%s: its Worktree is gone (%s)", id, rec.Worktree)
	}
	sirb, err := sirbBinary()
	if err != nil {
		return err
	}
	env, state := map[string]string{"SIRB_RESUME": "1"}, Working
	if rec.CLI == Shell {
		env, state = nil, Idle // a fresh shell; nothing to continue
	}
	for k, v := range extraEnv {
		if env == nil {
			env = map[string]string{}
		}
		env[k] = v
	}
	if _, err = openWindow(c, rec, sirb, env, func(r *Record) {
		r.State = state
		r.Detected = ""
		r.Seen = false
		r.UpdatedAt = time.Now()
	}); err != nil {
		return err
	}
	// The CLI may have exited by itself, leaving a dead pane (remain-on-exit)
	// and its window behind. Drop it, but never a live pane.
	if rec.PaneID != "" {
		if panes, err := c.Panes(); err == nil {
			if p, ok := panes[rec.PaneID]; ok && p.Dead && p.Agent == id {
				return c.Kill(rec.PaneID)
			}
		}
	}
	return nil
}

// Checkpoint commits the Agent's Worktree ("sirb: <name> checkpoint"), so its
// Result Branch holds everything it has done so far. A missing Worktree is
// not an error: there is nothing left to commit. Nor is a plain tab, which
// has none.
func Checkpoint(rec Record) error {
	if rec.Worktree == "" {
		return nil
	}
	if _, err := os.Stat(rec.Worktree); err != nil {
		return nil
	}
	if _, err := gitx.CommitAll(rec.Worktree, rec.Branch, "sirb: "+rec.Name+" checkpoint"); err != nil {
		return fmt.Errorf("commit %s: %w", rec.ID(), err)
	}
	return nil
}

// CheckMerged returns an error when the Agent's Result Branch holds work that
// is not in its Root's HEAD yet, uncommitted edits in its Worktree included.
// A plain tab has no Result Branch: nil.
func CheckMerged(rec Record) error {
	if rec.Plain() {
		return nil
	}
	if _, err := os.Stat(rec.Worktree); err == nil {
		dirty, err := gitx.Dirty(rec.Worktree)
		if err != nil {
			return err
		}
		if dirty {
			return unmergedErr(rec)
		}
	}
	ok, err := gitx.Merged(rec.Root, rec.Base, rec.Branch)
	if err != nil {
		return err
	}
	if !ok {
		return unmergedErr(rec)
	}
	return nil
}

func unmergedErr(rec Record) error {
	return fmt.Errorf("%s has unmerged work; merge it first or pass --force", rec.Branch)
}

// Remove stops the Agent, deletes its Worktree and record. The branch (the
// Result Branch) is kept unless deleteBranch; deleting a branch whose work is
// not merged yet needs force. A Worktree whose work could not be committed is
// never removed. A plain tab has neither: its record is all there is, and
// deleteBranch is ignored.
func Remove(c *tmux.Client, id string, deleteBranch, force bool) error {
	rec, err := Load(id)
	if err != nil {
		return err
	}
	if deleteBranch && !force {
		if err := CheckMerged(rec); err != nil {
			return err
		}
	}
	if err := Stop(c, id); err != nil {
		return err
	}
	if _, err := os.Stat(rec.Worktree); err == nil {
		// Stop of an already stopped Agent commits nothing, so commit here.
		if _, err := gitx.CommitAll(rec.Worktree, rec.Branch, "sirb: "+rec.Name+" stopped"); err != nil {
			return fmt.Errorf("commit %s: %w", id, err)
		}
		// The Agent may have written more between the check and Stop.
		if deleteBranch && !force {
			if err := CheckMerged(rec); err != nil {
				return err
			}
		}
		if err := gitx.RemoveWorktree(rec.Root, rec.Worktree); err != nil {
			return err
		}
	}
	if deleteBranch && !rec.Plain() {
		if out, err := exec.Command("git", "-C", rec.Root, "branch", "-D", rec.Branch).CombinedOutput(); err != nil {
			return fmt.Errorf("git branch -D %s: %w: %s", rec.Branch, err, strings.TrimSpace(string(out)))
		}
	}
	return Delete(id)
}

// MarkSeen turns a done Agent into idle and records that the user has seen it.
func MarkSeen(id string) error {
	return Update(id, func(r *Record) {
		if r.State == Done {
			r.Seen = true
			r.State = Idle
			r.UpdatedAt = time.Now()
		}
	})
}
