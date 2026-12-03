// Package agent stores Agent records: one JSON file per Agent under
// $SIRB_HOME/agents/<workspace>/<agent>.json.
package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/sirbhq/sirb/internal/config"
)

// State is an Agent State.
type State string

const (
	Blocked State = "blocked"
	Working State = "working"
	Done    State = "done"
	Idle    State = "idle"
	Stopped State = "stopped"
	Lost    State = "lost"
)

// Shell is Record.CLI of a shell tab: a plain shell in its own Worktree where
// the user starts an Agent CLI by hand.
const Shell = "shell"

// Tabs is the Workspace every plain tab belongs to, so its ID never changes
// when the user cds elsewhere: tabs/shell, tabs/shell-2, ...
const Tabs = "tabs"

// Record is what sirb knows about one Agent.
type Record struct {
	Workspace string `json:"workspace"`
	Name      string `json:"name"`
	CLI       string `json:"cli"` // an Agent CLI, or Shell for a shell tab
	// Detected is the Agent CLI running in a shell tab's pane right now, ""
	// when none. Always "" for other Agents.
	Detected string `json:"detected,omitempty"`
	// Place is where the sidebar, ls and the overview group a plain tab:
	// the Workspace of the git repo its shell is in, else the directory's
	// base name ("~" for $HOME). Dir is that shell's current directory.
	// Both follow the shell's cd; both are "" for other Agents.
	Place string `json:"place,omitempty"`
	Dir   string `json:"dir,omitempty"`
	Task  string `json:"task"`
	// Title says what the Agent or tab is about: what its Agent CLI set as
	// the terminal title (glyphs stripped), or, when TitleSet, what the user
	// named it (sirb title), which the watcher never overwrites.
	Title    string `json:"title,omitempty"`
	TitleSet bool   `json:"title_set,omitempty"`
	Machine  string `json:"machine"`
	Root     string `json:"root"`
	Worktree string `json:"worktree"`
	Branch   string `json:"branch"`
	Base     string `json:"base"`
	PaneID   string `json:"pane_id"`
	State    State  `json:"state"`
	Seen     bool   `json:"seen"`
	// Container: the CLI runs in a dev container, where sirb's hooks can't
	// reach, so the screen is watched instead.
	Container bool `json:"container,omitempty"`
	SubAgents int  `json:"sub_agents"`
	// Abandoned are Machines still holding a copy of this Agent from before
	// it was restarted elsewhere; the Follower removes it once one answers.
	Abandoned []string `json:"abandoned,omitempty"`
	// Restarting is the claim ("<pid>:<nonce>") of the sirb restarting this
	// lost Agent; another restart is refused while that pid is alive.
	Restarting string `json:"restarting,omitempty"`
	// Session is the Claude Code conversation a shell tab's claude runs, so
	// the tab can come back to it after a restart.
	Session string `json:"session,omitempty"`
	// Vanished: stopped because its tmux window disappeared (tmux or the
	// Mac restarted), not by the user. sirb watch reopens it on start.
	Vanished  bool      `json:"vanished,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ID is the Agent's "<workspace>/<name>".
func (r Record) ID() string { return r.Workspace + "/" + r.Name }

// Remote reports whether r runs on an Owned Machine. On the Machine Helper
// itself Machine is empty: there the Agent is local.
func (r Record) Remote() bool { return r.Machine != "" && r.Machine != config.Laptop }

// Plain reports whether r is a plain tab: a shell with no Worktree, no
// branch and no commits (a shell tab with a Worktree is not plain).
func (r Record) Plain() bool { return r.CLI == Shell && r.Worktree == "" }

// Group is where r is shown: its Place when it has one, else its Workspace.
func (r Record) Group() string {
	if r.Place != "" {
		return r.Place
	}
	return r.Workspace
}

// PlainErr is the error for a Result Branch command run on a plain tab.
func PlainErr(r Record) error {
	return fmt.Errorf("%s is a plain tab: no Result Branch (use sirb new for an Agent with its own Worktree)", r.Name)
}

// splitID splits "<workspace>/<name>"; both parts must be names (nameRe), so
// an id never points outside sirb's agents directory.
func splitID(id string) (ws, name string, err error) {
	ws, name, ok := strings.Cut(id, "/")
	if !ok || !nameRe.MatchString(ws) || !nameRe.MatchString(name) {
		return "", "", fmt.Errorf("bad agent id %q (want <workspace>/<name>)", id)
	}
	return ws, name, nil
}

// Save writes r atomically: a temp file in the same directory, then rename.
func Save(r Record) error {
	if _, _, err := splitID(r.ID()); err != nil {
		return err
	}
	path := config.RecordPath(r.Workspace, r.Name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+r.Name+".*.tmp")
	if err != nil {
		return err
	}
	_, werr := f.Write(append(b, '\n'))
	cerr := f.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(f.Name(), path)
	}
	if werr != nil {
		os.Remove(f.Name())
	}
	return werr
}

// Load reads one Agent record.
func Load(id string) (Record, error) {
	ws, name, err := splitID(id)
	if err != nil {
		return Record{}, err
	}
	return readRecord(config.RecordPath(ws, name))
}

func readRecord(path string) (Record, error) {
	var r Record
	b, err := os.ReadFile(path)
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, fmt.Errorf("%s: %w", path, err)
	}
	return r, nil
}

// List returns every Agent record: blocked first, then by Group (Workspace,
// or a plain tab's Place), then by CreatedAt.
func List() ([]Record, error) {
	paths, err := filepath.Glob(filepath.Join(config.Home(), "agents", "*", "*.json"))
	if err != nil {
		return nil, err
	}
	var out []Record
	for _, p := range paths {
		if strings.HasPrefix(filepath.Base(p), ".") {
			continue
		}
		r, err := readRecord(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue // deleted since the Glob
		}
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.State == Blocked) != (b.State == Blocked) {
			return a.State == Blocked
		}
		if a.Group() != b.Group() {
			return a.Group() < b.Group()
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.Name < b.Name
	})
	return out, nil
}

// Delete removes the Agent's record and its generated-files directory.
func Delete(id string) error {
	ws, name, err := splitID(id)
	if err != nil {
		return err
	}
	if err := os.Remove(config.RecordPath(ws, name)); err != nil {
		return err
	}
	return os.RemoveAll(config.AgentDir(ws, name))
}

// WithLock runs fn while holding an exclusive flock on $SIRB_HOME/lock, the
// lock that serialises every change to sirb's state files across processes.
// It is not reentrant: fn must not call WithLock or Update.
func WithLock(fn func() error) error {
	if err := os.MkdirAll(config.Home(), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(config.Home(), "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	return fn()
}

// Update does a read-modify-write of one record under WithLock, so
// concurrent sirb processes (hooks, watcher, CLI) don't lose each other's
// changes.
func Update(id string, fn func(*Record)) error {
	return WithLock(func() error {
		r, err := Load(id)
		if err != nil {
			return err
		}
		fn(&r)
		return Save(r)
	})
}
