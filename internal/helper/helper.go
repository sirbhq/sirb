// Package helper is the Machine Helper: the sirb on an Owned Machine that
// runs Agents in its own tmux, records and watcher. The laptop drives it over
// ssh (`sirb helper ...`). Everything here runs with SIRB_HELPER=1.
package helper

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/sirbhq/sirb/internal/adapter"
	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/gitx"
	"github.com/sirbhq/sirb/internal/handoff"
	"github.com/sirbhq/sirb/internal/tmux"
	"github.com/sirbhq/sirb/internal/usage"
)

// StartReq is one Agent to start, read as JSON on stdin by `sirb helper start`.
type StartReq struct {
	Workspace, Name, CLI, Task, Branch, Base string
	Login                                    map[string]string
	Resume                                   bool // continue the CLI's last session
	// A restart: the Worktree is made at Start (not Base), and Session, the
	// conversation saved for OldWorktree on another Machine, is restored for
	// it and continued. When the CLI can't restore it, the Agent starts
	// fresh with agent.RestartNote added to its Task.
	Start, OldWorktree string
	Session            map[string][]byte
	Extra              map[string]agent.ExtraFile // Extra Files, by Worktree-relative path
}

// AgentStatus is one Agent as `sirb helper status` reports it.
type AgentStatus = agent.RemoteAgent

// Status is what `sirb helper status` prints.
type Status = agent.RemoteStatus

// Helper drives the Machine Helper's tmux server.
type Helper struct {
	Tmux *tmux.Client
	Sirb string // the sirb Agent windows run
}

// New returns the Helper with its tmux server running: HelperConf, and the
// watcher (`sirb watch`) in session _sirb.
func New() (*Helper, error) {
	sirb, err := agent.Binary()
	if err != nil {
		return nil, err
	}
	tm, err := tmux.New()
	if err != nil {
		return nil, err
	}
	tm.ConfPath = filepath.Join(config.Home(), "helper-tmux.conf")
	tm.ConfText, tm.ConfIfMissing = tmux.HelperConf(sirb), false
	tm.WatchCmd = []string{sirb, "watch"}
	return &Helper{Tmux: tm, Sirb: sirb}, tm.Ensure()
}

// Repo is the Workspace's bare repo on this Machine.
func Repo(ws string) string { return filepath.Join(config.Home(), "repos", ws+".git") }

// Start makes the Agent's Worktree from Base (from Start, for a restart) in
// the Workspace's bare repo on a new Branch and runs its CLI in session
// a_<ws>_<agent>.
func (h *Helper) Start(req StartReq) (agent.Record, error) {
	id := req.Workspace + "/" + req.Name
	if err := agent.ValidID(id); err != nil {
		return agent.Record{}, err
	}
	if req.Base == "" {
		return agent.Record{}, errors.New("no Base commit")
	}
	// Not while the Idle decision runs: it must see this Agent, or finish
	// before it exists.
	unlock, err := lockIdle()
	if err != nil {
		return agent.Record{}, err
	}
	defer unlock()
	if req.Branch == "" {
		req.Branch = "sirb/" + req.Name
	}
	ad, err := adapter.Get(req.CLI)
	if err != nil {
		return agent.Record{}, err
	}
	// A missing CLI is fine here: Exec installs it in the pane.
	if _, err := agent.Load(id); err == nil {
		return agent.Record{}, fmt.Errorf("%s already exists", id)
	}
	root := Repo(req.Workspace)
	if _, err := os.Stat(root); err != nil {
		return agent.Record{}, fmt.Errorf("no repo for Workspace %s: %w", req.Workspace, err)
	}
	now := time.Now()
	rec := agent.Record{
		Workspace: req.Workspace, Name: req.Name, CLI: req.CLI, Task: req.Task,
		Root: root, Worktree: config.WorktreeDir(req.Workspace, req.Name), Branch: req.Branch,
		Base: req.Base, State: agent.Working, CreatedAt: now, UpdatedAt: now,
	}
	from := req.Base
	if req.Start != "" {
		from = req.Start
	}
	if err := gitx.AddWorktree(root, rec.Worktree, rec.Branch, from); err != nil {
		return agent.Record{}, err
	}
	undo := func(err error) (agent.Record, error) {
		return agent.Record{}, errors.Join(err, gitx.RemoveWorktree(root, rec.Worktree),
			exec.Command("git", "-C", root, "branch", "-D", rec.Branch).Run())
	}
	if err := writeExtra(rec.Worktree, req.Extra); err != nil {
		return undo(err)
	}
	if len(req.Session) > 0 {
		home, err := os.UserHomeDir()
		if err == nil {
			err = ad.RestoreSession(home, req.OldWorktree, rec.Worktree, req.Session)
		}
		if errors.Is(err, adapter.ErrNoSession) {
			rec.Task += agent.RestartNote
		} else if err != nil {
			return undo(fmt.Errorf("restore the conversation: %w", err))
		}
		req.Resume = err == nil
	}
	env := map[string]string{}
	if req.Resume {
		env["SIRB_RESUME"] = "1"
	}
	// After the checkout, so a big one can't use up loginTimeout.
	wait, err := serveLogin(req.Login, env)
	if err != nil {
		return undo(err)
	}
	if rec, err = agent.Launch(h.Tmux, rec, h.Sirb, env); err != nil {
		return rec, errors.Join(err, wait(false))
	}
	if err := wait(true); err != nil {
		return agent.Record{}, errors.Join(err, h.Rm(id))
	}
	return rec, nil
}

// loginTimeout is how long an Agent's exec-agent has to take its login.
var loginTimeout = 30 * time.Second

// serveLogin hands login, when there is one, to the Agent's exec-agent over
// a one-shot socket (SIRB_LOGIN_SOCK, added to env). wait(true) blocks until
// it was taken; wait(false), for a window that never opened, takes it back.
func serveLogin(login, env map[string]string) (wait func(launched bool) error, err error) {
	if len(login) == 0 {
		return func(bool) error { return nil }, nil
	}
	sock, done, err := handoff.Serve(login, loginTimeout)
	if err != nil {
		return nil, err
	}
	env["SIRB_LOGIN_SOCK"] = sock
	return func(launched bool) error {
		if !launched {
			handoff.Receive(sock) // nobody will: close it now
		}
		// A same-uid racer that takes the login first makes this succeed
		// while the Agent's exec-agent fails and exits without it: that
		// fails closed, and a same-uid process can read the env anyway.
		if err := <-done; err != nil && launched {
			return fmt.Errorf("the Agent never took its Provider Login: %w", err)
		}
		return nil
	}, nil
}

// Status measures the Machine and every Agent on it. Version is the caller's.
func (h *Helper) Status() (Status, error) {
	m, err := usage.Machine()
	if err != nil {
		return Status{}, err
	}
	m.Name, _ = os.Hostname()
	recs, err := agent.List()
	if err != nil {
		return Status{}, err
	}
	p := agent.NewProbe(h.Tmux)
	p.DiffStat = nil // the laptop diffs its fetched Result Branch
	idle := readIdleState()
	st := Status{Machine: m, Agents: []AgentStatus{}, Armed: idle.Armed, IdleSince: idle.IdleSince}
	refs := map[string]map[string]string{} // by bare repo: one git call each
	for _, r := range recs {
		row := p.BuildRow(r)
		rr, ok := refs[r.Root]
		if !ok {
			rr, _ = gitx.Refs(r.Root, "refs/heads/sirb/", "refs/sirb/checkpoints/", "refs/sirb/sessions/")
			refs[r.Root] = rr
		}
		st.Agents = append(st.Agents, AgentStatus{
			ID: r.ID(), State: r.State, Detected: r.Detected, Title: r.Title, SubAgents: r.SubAgents,
			CPU: row.CPU, MemMB: row.Mem, Tokens: row.Tokens,
			Head: rr["refs/heads/"+r.Branch], Checkpoint: rr["refs/sirb/checkpoints/"+r.Name], Session: rr["refs/sirb/sessions/"+r.Name],
		})
	}
	return st, nil
}

// Stop saves a Checkpoint and the conversation first, so a move (or a
// restart elsewhere) continues from this moment, then stops the Agent.
func (h *Helper) Stop(id string) error {
	if rec, err := agent.Load(id); err == nil {
		agent.SaveCheckpoint(rec) // best effort: Stop still commits the Worktree
	}
	return agent.Stop(h.Tmux, id)
}

// ResumeReq is read as JSON on stdin by `sirb helper resume`; empty stdin is
// no Login.
type ResumeReq struct{ Login map[string]string }

// Resume reopens a stopped Agent, handing it login like Start. If the Agent
// never takes it, the Agent is stopped again: it never runs without it.
func (h *Helper) Resume(id string, login map[string]string) error {
	unlock, err := lockIdle() // like Start: a resumed Agent keeps the Machine up
	if err != nil {
		return err
	}
	defer unlock()
	env := map[string]string{}
	wait, err := serveLogin(login, env)
	if err != nil {
		return err
	}
	if err := agent.ResumeWith(h.Tmux, id, env); err != nil {
		return errors.Join(err, wait(false))
	}
	if err := wait(true); err != nil {
		return errors.Join(err, h.Stop(id))
	}
	return nil
}

// Rm stops the Agent and deletes its session, Worktree, Branch and record.
// The laptop has fetched what it wants to keep first.
func (h *Helper) Rm(id string) error { return agent.Remove(h.Tmux, id, true, true) }

// Attach replaces this process with a tmux client on the Agent's session.
func (h *Helper) Attach(id string) error {
	rec, err := agent.Load(id)
	if err != nil {
		return err
	}
	bin, err := exec.LookPath("tmux")
	if err != nil {
		return err
	}
	os.Unsetenv("TMUX")
	return syscall.Exec(bin, []string{"tmux", "-L", h.Tmux.Socket, "-f", h.Tmux.ConfPath,
		"attach-session", "-t", "=" + agent.HelperSession(rec)}, os.Environ())
}

// writeExtra writes Extra Files into the Worktree. A key must be relative,
// clean and inside it.
func writeExtra(worktree string, files map[string]agent.ExtraFile) error {
	for rel, f := range files {
		if rel == "" || filepath.IsAbs(rel) || filepath.Clean(rel) != rel || !filepath.IsLocal(rel) {
			return fmt.Errorf("extra file %q is not a path inside the Worktree", rel)
		}
		dst := filepath.Join(worktree, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, f.Data, f.Mode); err != nil {
			return err
		}
		if err := os.Chmod(dst, f.Mode); err != nil {
			return err
		}
	}
	return nil
}
