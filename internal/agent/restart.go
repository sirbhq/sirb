package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sirbhq/sirb/internal/adapter"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/gitx"
	"github.com/sirbhq/sirb/internal/place"
	"github.com/sirbhq/sirb/internal/remote"
	"github.com/sirbhq/sirb/internal/tmux"
)

// RestartNote ends the Task of an Agent restarted without its conversation.
const RestartNote = "\n\n(Restarted from a Checkpoint: earlier work is already in this Worktree.)"

// Restart starts a lost Agent again on the first Owned Machine with room,
// the lost and Abandoned ones excluded, never on the laptop (its tree and
// conversation come from another Machine; RestartOn "laptop" asks for it): its Worktree at its latest Checkpoint (else its fetched
// Result Branch), its CLI continuing the saved conversation when there is
// one it can restore, else starting fresh on its Task plus RestartNote.
// Name, Branch and Base stay. The old copy is left alone until its Machine
// answers again; then the Follower removes it (Record.Abandoned).
func Restart(c *tmux.Client, id string) error { return RestartWarn(c, id, os.Stderr) }

// RestartWarn is Restart, writing its notes to warn.
func RestartWarn(c *tmux.Client, id string, warn io.Writer) error { return RestartOn(c, id, "", warn) }

// claimLive reports whether claim ("<pid>:<nonce>") is held by a live process.
func claimLive(claim string) bool {
	pid, err := strconv.Atoi(strings.SplitN(claim, ":", 2)[0])
	return err == nil && pid > 0 && !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

// RestartOn is RestartWarn on Machine on ("laptop" or an Owned Machine's
// name); "" picks as Restart does. The record is claimed
// first (Record.Restarting, with this process's pid), so of two restarts at
// once only one runs. Every later write of the record happens only while it
// still holds that claim; any failure puts it back as it was, lost.
func RestartOn(c *tmux.Client, id, on string, warn io.Writer) (err error) {
	token := fmt.Sprintf("%d:%d", os.Getpid(), rand.Int63())
	var rec Record
	if err := update(id, func(cur *Record) func() error {
		// A stopped server Agent may be moved: restarted on another Machine.
		// One whose Cloud Machine is gone restarts wherever Restart picks.
		if cur.State != Lost && !(cur.State == Stopped && (on != "" || cloudGone(cur.Machine))) {
			return func() error { return fmt.Errorf("%s is %s, not lost", id, cur.State) }
		}
		if cur.Restarting != "" && claimLive(cur.Restarting) {
			return func() error { return fmt.Errorf("a restart of %s is already running", id) }
		}
		rec = *cur
		rec.Restarting = ""
		cur.Restarting = token
		return nil
	}); err != nil {
		return err
	}
	// own changes the record only while it still holds our claim.
	own := func(fn func(*Record)) error {
		return update(id, func(cur *Record) func() error {
			if cur.Restarting != token {
				return func() error { return fmt.Errorf("%s: another restart took over; this one is undone", id) }
			}
			fn(cur)
			return nil
		})
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, own(func(cur *Record) { *cur = rec }))
		}
	}()
	start, err := startCommit(rec)
	if err != nil {
		return err
	}
	files, err := savedSession(rec.Root, rec.Name)
	if err != nil {
		return err
	}
	if on == rec.Machine || slices.Contains(rec.Abandoned, on) {
		// The Follower removes copies there once it answers: a new one would go too.
		return fmt.Errorf("%s still holds an old copy of %s; pick another Machine", on, rec.Name)
	}
	if on == "" {
		g, err := config.LoadGlobal()
		if err != nil {
			return err
		}
		skip := append([]string{rec.Machine}, rec.Abandoned...)
		g.Machines = slices.DeleteFunc(slices.Clone(g.Machines), func(m config.Machine) bool { return slices.Contains(skip, m.Name) })
		owned, err := ownedCandidates(g)
		if err != nil {
			return err
		}
		if on, _ = place.FirstOwned(g, owned); on == "" {
			return fmt.Errorf("no other Machine has room; to restart it on the laptop run: sirb resume %s --on laptop", id)
		}
	}
	sirb, err := sirbBinary()
	if err != nil {
		return err
	}
	next := rec
	next.Machine, next.State, next.Detected, next.Seen, next.SubAgents = on, Working, "", false, 0
	next.Abandoned, next.UpdatedAt = slices.Clone(rec.Abandoned), time.Now()
	if rec.Remote() {
		next.Abandoned = append(next.Abandoned, rec.Machine)
	}
	task := strings.TrimSuffix(rec.Task, RestartNote)
	var resumed bool
	var undo func() error
	var env map[string]string
	if on == config.Laptop {
		next.Worktree = config.WorktreeDir(rec.Workspace, rec.Name)
		resumed, undo, err = restartLocal(next, start, rec.Worktree, files)
		if resumed {
			env = map[string]string{"SIRB_RESUME": "1"}
		}
	} else {
		var m config.Machine
		if m, err = machineFor(on); err == nil {
			next.Worktree, resumed, undo, err = restartRemote(m, next, task, start, rec.Worktree, files, warn)
		}
	}
	if err != nil {
		return err
	}
	next.Task = task
	if !resumed {
		next.Task += RestartNote
		fmt.Fprintf(warn, "no saved conversation for %s; restarted with its task only\n", id)
	}
	next.Restarting = token
	if err = own(func(cur *Record) { *cur = next }); err == nil {
		_, err = openWindow(c, next, sirb, env, nil)
	}
	if err == nil {
		err = own(func(cur *Record) { cur.Restarting = "" })
	}
	if err != nil {
		return errors.Join(err, undo())
	}
	if !rec.Remote() {
		// Moved off the laptop: its work is in the Checkpoint the server
		// started from. The branch stays; fetches from the server update it.
		if _, err := git(rec.Root, "worktree", "remove", "--force", rec.Worktree); err != nil {
			fmt.Fprintf(warn, "the old Worktree %s was left: %v\n", rec.Worktree, err)
		}
	}
	if rec.PaneID != "" {
		if panes, err := c.Panes(); err == nil && panes[rec.PaneID].Agent == id {
			c.Kill(rec.PaneID) // its ssh to the lost Machine
		}
	}
	return nil
}

func git(dir string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// startCommit is the fetched Checkpoint, unless the fetched Result Branch
// has commits it lacks; then that branch's tip (Base when none was fetched).
func startCommit(rec Record) (string, error) {
	tip, err := git(rec.Root, "rev-parse", "--verify", "-q", "refs/heads/"+rec.Branch+"^{commit}")
	if err != nil {
		tip = rec.Base
	}
	cp, err := git(rec.Root, "rev-parse", "--verify", "-q", "refs/sirb/checkpoints/"+rec.Name+"^{commit}")
	if err == nil && exec.Command("git", "-C", rec.Root, "merge-base", "--is-ancestor", tip, cp).Run() == nil {
		return cp, nil
	}
	return tip, nil
}

// savedSession reads the fetched refs/sirb/sessions/<name>: its files, keyed
// by path relative to the CLI's home; nil when there is none.
func savedSession(root, name string) (map[string][]byte, error) {
	ref := "refs/sirb/sessions/" + name
	if _, err := git(root, "rev-parse", "--verify", "-q", ref); err != nil {
		return nil, nil
	}
	out, err := exec.Command("git", "-C", root, "ls-tree", "-r", "-z", ref).Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-tree %s: %w", ref, err)
	}
	files := map[string][]byte{}
	for _, e := range strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		meta, path, ok := strings.Cut(e, "\t")
		if f := strings.Fields(meta); ok && len(f) == 3 && f[1] == "blob" {
			b, err := exec.Command("git", "-C", root, "cat-file", "blob", f[2]).Output()
			if err != nil {
				return nil, fmt.Errorf("git cat-file %s: %w", f[2], err)
			}
			files[path] = b
		}
	}
	return files, nil
}

// restartLocal makes rec's Worktree on the laptop at start (its Branch moved
// there: start holds the fetched tip), copies the Extra Files and restores
// files into the user's home. undo removes the Worktree again.
func restartLocal(rec Record, start, old string, files map[string][]byte) (resumed bool, undo func() error, err error) {
	if _, err := git(rec.Root, "branch", "-f", rec.Branch, start); err != nil {
		return false, nil, err
	}
	if _, err := git(rec.Root, "worktree", "add", rec.Worktree, rec.Branch); err != nil {
		return false, nil, err
	}
	undo = func() error { return gitx.RemoveWorktree(rec.Root, rec.Worktree) }
	if cfg, err := config.LoadWorkspace(rec.Root); err == nil {
		for _, f := range cfg.Sync.ExtraFiles {
			copyExtra(rec.Root, rec.Worktree, f) // best effort, as at start
		}
	}
	if len(files) == 0 {
		return false, undo, nil
	}
	ad, err := adapter.Get(rec.CLI)
	if err != nil {
		return false, nil, errors.Join(err, undo())
	}
	home, err := sessionHome()
	if err == nil {
		err = ad.RestoreSession(home, old, rec.Worktree, files)
	}
	if errors.Is(err, adapter.ErrNoSession) {
		return false, undo, nil
	}
	if err != nil {
		return false, nil, errors.Join(fmt.Errorf("restore the conversation: %w", err), undo())
	}
	return true, undo, nil
}

// restartRemote has m's Helper start rec at start, restoring files when
// there are any. resumed is false when it couldn't: then the Helper adds
// RestartNote to the Task itself. undo runs `helper rm` there.
func restartRemote(m config.Machine, rec Record, task, start, old string, files map[string][]byte, warn io.Writer) (worktree string, resumed bool, undo func() error, err error) {
	c := remote.Dial(m)
	if err := remote.PushBase(c, rec.Root, rec.Workspace, rec.Name, start); err != nil {
		return "", false, nil, err
	}
	extra, warns := syncExtra(rec.Root)
	for _, w := range warns {
		fmt.Fprintln(warn, w)
	}
	syncProfileOnce(c, rec.CLI, func(s string) { fmt.Fprintln(warn, s) })
	login, err := loginEnv(rec.CLI, warn)
	if err != nil {
		return "", false, nil, err
	}
	if len(files) == 0 {
		task += RestartNote
	}
	in, err := json.Marshal(startReq{Workspace: rec.Workspace, Name: rec.Name, CLI: rec.CLI, Task: task,
		Branch: rec.Branch, Base: rec.Base, Login: login, Start: start, OldWorktree: old, Session: files, Extra: extra})
	if err != nil {
		return "", false, nil, err
	}
	out, err := c.Run(bytes.NewReader(in), remote.HelperPath, "helper", "start")
	undo = func() error {
		_, err := c.Run(nil, remote.HelperPath, "helper", "rm", rec.ID())
		return err
	}
	if err != nil {
		return "", false, nil, err
	}
	var r Record
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		return "", false, nil, errors.Join(fmt.Errorf("machine %s: helper start: %v", m.Name, err), undo())
	}
	if err := checkWorktree(m, r.Worktree); err != nil {
		return "", false, nil, errors.Join(err, undo())
	}
	return r.Worktree, len(files) > 0 && r.Task == task, undo, nil
}
