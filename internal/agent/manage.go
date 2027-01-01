package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sirbhq/sirb/internal/adapter"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/gitx"
	"github.com/sirbhq/sirb/internal/remote"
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
	// A local Agent can be marked Stopped while its pane still runs (a watch
	// tick that listed panes before this one was tagged). Then stop it below.
	if rec.State == Stopped && (rec.Remote() || !hasPane || pane.Dead) {
		if hasPane && pane.Dead {
			return c.Kill(rec.PaneID)
		}
		return nil
	}
	if rec.Remote() { // first, so a Machine that can't be reached stops nothing
		if err := helperRun(rec, nil, "stop"); err != nil {
			return err
		}
	}
	if hasPane {
		var procs []int
		if pid, err := c.PanePID(rec.PaneID); err == nil && !pane.Dead {
			procs = processTree(pid)
		}
		// Marked first: a watch pass that finds the pane gone would otherwise
		// call the Agent vanished, and restore would resume it.
		if !rec.Remote() {
			if err := Update(id, func(r *Record) {
				r.State = Stopped
				r.Vanished = false
				r.UpdatedAt = time.Now()
			}); err != nil {
				return err
			}
		}
		if err := c.Kill(rec.PaneID); err != nil {
			return err
		}
		waitExit(procs, exitWait)
	}
	var commitErr error
	if rec.Worktree != "" && !rec.Remote() { // a plain tab has nothing to commit; the Helper commits a remote one
		_, commitErr = gitx.CommitAll(rec.Worktree, rec.Branch, "sirb: "+rec.Name+" stopped")
	}
	var respawned string // a pane the Follower opened while this ran
	if err := Update(id, func(r *Record) {
		if r.PaneID != rec.PaneID {
			respawned = r.PaneID
		}
		r.State = Stopped
		r.Detected = ""
		r.Vanished = false
		r.UpdatedAt = time.Now()
	}); err != nil {
		return errors.Join(commitErr, err)
	}
	if respawned != "" {
		c.Kill(respawned)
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
// idle. A lost Agent is restarted elsewhere instead (Restart). The old pane, if it is still
// there and dead, is closed.
func Resume(c *tmux.Client, id string) error { return ResumeWarn(c, id, os.Stderr) }

// ResumeWarn is Resume, writing notes (a restart's) to warn.
func ResumeWarn(c *tmux.Client, id string, warn io.Writer) error { return ResumeOn(c, id, "", warn) }

// ResumeOn is ResumeWarn; a lost Agent restarts on Machine on (RestartOn).
// on is an error for an Agent that is not lost. A stopped Agent whose Cloud
// Machine is gone restarts from its Checkpoint, placed as a lost one is.
func ResumeOn(c *tmux.Client, id, on string, warn io.Writer) error {
	if rec, err := Load(id); err == nil && rec.State == Stopped && rec.Remote() && on == "" && cloudGone(rec.Machine) {
		return RestartOn(c, id, "", warn)
	}
	if rec, err := Load(id); err == nil && rec.State == Lost {
		return RestartOn(c, id, on, warn)
	} else if err == nil && on != "" && rec.State == Stopped && rec.Remote() && on != rec.Machine {
		// A move: its latest work and conversation first, then start it on `on`.
		if err := FetchRemote(rec); err != nil {
			return err
		}
		return RestartOn(c, id, on, warn)
	} else if err == nil && on != "" && on != config.Laptop && rec.State == Stopped && !rec.Remote() && !rec.Plain() {
		// A move off the laptop: commit its Worktree and save its
		// conversation to the refs a restart reads, then start it on `on`.
		if err := saveForMove(rec); err != nil {
			return err
		}
		return RestartOn(c, id, on, warn)
	} else if err == nil && on != "" && on != rec.Machine {
		return fmt.Errorf("%s is not lost: --on only picks where a lost Agent restarts, or where a stopped Agent on a server moves", id)
	}
	err := resumeWith(c, id, nil, warn)
	if errors.Is(err, errGone) && on == "" {
		return RestartOn(c, id, "", warn)
	}
	return err
}

// ResumeWith is Resume with extraEnv added to the window's env (non-secret
// only, as for Launch).
func ResumeWith(c *tmux.Client, id string, extraEnv map[string]string) error {
	return resumeWith(c, id, extraEnv, os.Stderr)
}

// resumeWith is ResumeWith, writing notes (starting a stopped Cloud
// Machine first) to warn.
func resumeWith(c *tmux.Client, id string, extraEnv map[string]string, warn io.Writer) error {
	rec, err := Load(id)
	if err != nil {
		return err
	}
	if rec.State != Stopped {
		return fmt.Errorf("%s is %s, not stopped", id, rec.State)
	}
	if rec.Remote() {
		// Its Cloud Machine stopped when Idle: start it, same Worktree.
		if err := startIfStopped(rec.Machine, func(s string) { fmt.Fprintln(warn, s) }); err != nil {
			return err
		}
		if err := resumeRemote(rec); err != nil {
			return err
		}
	} else if _, err := os.Stat(rec.Worktree); err != nil && !rec.Plain() {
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
	if _, err = openWindow(c, rec, sirb, env, func(r *Record) bool {
		r.State = state
		r.Detected = ""
		r.Vanished = false
		r.Seen = false
		r.UpdatedAt = time.Now()
		return true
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
	if rec.Worktree == "" || rec.Remote() { // the Helper checkpoints a remote one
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
	if _, err := os.Stat(rec.Worktree); err == nil && !rec.Remote() {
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

// Remove stops the Agent, deletes its Worktree, record, Checkpoint and saved
// conversation refs. The branch (the Result Branch) is kept unless
// deleteBranch; deleting a branch whose work is not merged yet needs force. A Worktree whose work could not be committed is
// never removed. A plain tab has neither: its record is all there is, and
// deleteBranch is ignored.
func Remove(c *tmux.Client, id string, deleteBranch, force bool) error {
	return RemoveWarn(c, id, deleteBranch, force, os.Stderr)
}

// RemoveWarn is Remove, writing warnings to warn.
func RemoveWarn(c *tmux.Client, id string, deleteBranch, force bool, warn io.Writer) error {
	rec, err := Load(id)
	if err != nil {
		return err
	}
	if deleteBranch && !force {
		if err := CheckMerged(rec); err != nil {
			return err
		}
	}
	if rec.Remote() {
		return removeRemote(c, rec, deleteBranch, force, warn)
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
	if !rec.Plain() {
		gitx.DeleteRefs(rec.Root, rec.Name) // best effort: only Checkpoint refs
	}
	if deleteBranch && !rec.Plain() {
		dropKept(rec)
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

// helperRun runs `sirb helper <verb> <id>` on rec's Machine with stdin in.
func helperRun(rec Record, in []byte, verb string) error {
	c, err := conn(rec)
	if err != nil {
		return err
	}
	_, err = c.Run(bytes.NewReader(in), remote.HelperPath, "helper", verb, rec.ID())
	return err
}

// resumeRemote has the Machine Helper resume rec with the Provider Login
// from the keychain.
func resumeRemote(rec Record) error {
	login, err := loginEnv(rec.CLI, os.Stderr)
	if err != nil {
		return err
	}
	in, err := json.Marshal(struct{ Login map[string]string }{login})
	if err != nil {
		return err
	}
	return helperRun(rec, in, "resume")
}

// removeRemote has the Helper stop rec (which commits its Worktree there),
// fetches its results, checks the merge, then has the Helper remove it and
// its base, Checkpoint and session refs, and drops the local window, record
// and fetched Checkpoint refs. The local Result Branch stays unless
// deleteBranch. The remote Worktree path is never touched here: the laptop
// may have its own file there. An unreachable Machine is refused unless
// force: its Worktree can't be checked; with force, `helper rm` is still
// tried, its error ignored.
func removeRemote(c *tmux.Client, rec Record, deleteBranch, force bool, warn io.Writer) error {
	err := helperRun(rec, nil, "stop")
	if err == nil {
		err = FetchRemote(rec)
	}
	reached := err == nil
	if !reached {
		if !force {
			return fmt.Errorf("%s is unreachable, so %s's work can't be checked; pass --force to remove it anyway: %w", rec.Machine, rec.Name, err)
		}
		fmt.Fprintf(warn, "%s is unreachable; its Agent may still be running there\n", rec.Machine)
	} else if deleteBranch && !force {
		if err := CheckMerged(rec); err != nil {
			return err
		}
	}
	if rc, err := conn(rec); err == nil {
		var d time.Duration // no limit when reachable: a big Worktree takes a while
		if !reached {
			d = pollTimeout
		}
		if _, err := rc.RunTimeout(d, nil, remote.HelperPath, "helper", "rm", rec.ID()); err != nil {
			if reached {
				return err
			}
		} else {
			refs := "delete refs/sirb/base/" + rec.Name + "\n" + gitx.DeleteRefsInput(rec.Name)
			rc.Run(strings.NewReader(refs), "git", "--git-dir", remote.RepoPath(rec.Workspace), "update-ref", "--stdin")
		}
	}
	gitx.DeleteRefs(rec.Root, rec.Name) // the fetched copies; best effort
	if rec.PaneID != "" {
		if panes, err := c.Panes(); err == nil {
			if p, ok := panes[rec.PaneID]; ok && p.Agent == rec.ID() {
				c.Kill(rec.PaneID) // the remote side is gone: drop the record anyway
			}
		}
	}
	if deleteBranch {
		dropKept(rec)
		if out, err := exec.Command("git", "-C", rec.Root, "branch", "-D", rec.Branch).CombinedOutput(); err != nil {
			return fmt.Errorf("git branch -D %s: %w: %s", rec.Branch, err, strings.TrimSpace(string(out)))
		}
	}
	return Delete(rec.ID())
}

// dropKept deletes the kept copies of rec's Abandoned Machines
// (refs/sirb/abandoned/<name>/); best effort.
func dropKept(rec Record) {
	refs, _ := gitx.Refs(rec.Root, "refs/sirb/abandoned/"+rec.Name+"/")
	var in strings.Builder
	for ref := range refs {
		in.WriteString("delete " + ref + "\n")
	}
	if in.Len() > 0 {
		cmd := exec.Command("git", "-C", rec.Root, "update-ref", "--stdin")
		cmd.Stdin = strings.NewReader(in.String())
		cmd.Run()
	}
}

// saveForMove commits a stopped laptop Agent's Worktree to its Checkpoint
// and its CLI's conversation to refs/sirb/sessions/<name>, as a server does
// before a stop, so RestartOn carries both.
func saveForMove(rec Record) error {
	if _, _, err := gitx.CheckpointRef(rec.Worktree, rec.Name); err != nil {
		return fmt.Errorf("checkpoint %s: %w", rec.ID(), err)
	}
	cli := rec.CLI
	if cli == Shell {
		cli = rec.Detected
	}
	ad, err := adapter.Get(cli)
	if err != nil {
		return nil // a shell tab: no conversation to carry
	}
	home, err := sessionHome()
	if err != nil {
		return err
	}
	files, err := ad.SaveSession(home, rec.Worktree)
	if errors.Is(err, adapter.ErrNoSession) {
		return nil
	}
	if err == nil {
		_, err = gitx.SessionRef(rec.Worktree, rec.Name, files)
	}
	return err
}
