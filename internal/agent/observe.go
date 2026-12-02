package agent

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sirbhq/sirb/internal/adapter"
	"github.com/sirbhq/sirb/internal/gitx"
	"github.com/sirbhq/sirb/internal/notify"
	"github.com/sirbhq/sirb/internal/tmux"
	"github.com/sirbhq/sirb/internal/usage"
)

// send shows a desktop notification. Tests replace it.
var send = notify.Send

// doneAfter is how long a screen must stay unchanged before an Agent whose
// CLI has no hooks counts as done.
const doneAfter = 15 * time.Second

// captureLines is how much of the pane the watcher reads.
const captureLines = 60

// transition moves r to state to and returns what to do once the record is
// saved and the lock released: entering done, blocked or stopped commits the
// Worktree (a plain tab has none: nothing is committed), entering done or
// blocked also writes its Checkpoint refs, entering blocked notifies.
// Entering done marks it unseen. A same-state transition does nothing and
// returns nil. A failed commit is reported by
// the returned func; the state change stands.
func transition(r *Record, to State) func() error {
	if r.State == to {
		return nil
	}
	from := r.State
	r.State = to
	r.UpdatedAt = time.Now()
	if to == Done {
		r.Seen = false
	}
	if to == Lost {
		name, ws, m := r.Name, r.Workspace, r.Machine
		return func() error {
			_ = send(name+" is lost", m+" is not answering; press r to restart it elsewhere · "+ws)
			return nil
		}
	}
	if to != Done && to != Blocked && to != Stopped {
		return nil
	}
	what := summary(*r)
	id, name, ws, worktree, branch := r.ID(), r.Name, r.Workspace, r.Worktree, r.Branch
	if r.Remote() {
		worktree = "" // the Machine Helper commits there
	}
	rec := *r
	return func() error {
		// First, so the user hears of it before any git work.
		if to == Blocked && from != Lost { // back from lost: it already notified
			// A failed notification is not worth reporting.
			_ = send(name+" needs you", what+ws)
		}
		if to == Done && from != Lost && what != "" { // a bare shell tab finishing nothing is noise
			_ = send(name+" finished", what+ws)
		}
		var err error
		if worktree != "" { // a plain tab or remote Agent: nothing to commit here
			if _, cerr := gitx.CommitAll(worktree, branch, fmt.Sprintf("sirb: %s %s", name, to)); cerr != nil {
				err = fmt.Errorf("commit %s: %w", id, cerr)
			}
			if to != Stopped {
				err = errors.Join(err, saveCheckpoint(rec))
			}
		}
		return err
	}
}

// update runs fn on the record under the lock, then runs the func fn
// returns (if any) after the lock is released.
func update(id string, fn func(*Record) func() error) error {
	var post func() error
	if err := Update(id, func(r *Record) { post = fn(r) }); err != nil {
		return err
	}
	if post != nil {
		return post()
	}
	return nil
}

// Hook applies a hook event from an Agent CLI to the Agent's record. Events:
// working, blocked, done, subagent-start, subagent-stop. Hooks for a stopped
// Agent are ignored (and reported).
func Hook(id, event string) error {
	switch event {
	case "working", "blocked", "done", "subagent-start", "subagent-stop":
	default:
		return fmt.Errorf("unknown hook event %q", event)
	}
	var ignored bool
	err := update(id, func(r *Record) func() error {
		if r.State == Stopped {
			ignored = true
			return nil
		}
		switch event {
		case "working":
			return transition(r, Working)
		case "blocked":
			return transition(r, Blocked)
		case "done":
			return transition(r, Done)
		case "subagent-start":
			r.SubAgents++
		case "subagent-stop":
			if r.SubAgents > 0 {
				r.SubAgents--
			}
		}
		return nil
	})
	if err == nil && ignored {
		return fmt.Errorf("%s is stopped; ignoring hook %s", id, event)
	}
	return err
}

type screenState struct {
	hash    [sha256.Size]byte
	changed time.Time
}

// Watcher keeps what Observe needs between passes: per Agent, the last screen
// and when it last changed.
type Watcher struct {
	seen map[string]screenState
	// gone counts consecutive passes that found no Agent CLI in a shell tab
	// whose record still has one: a single empty process listing (gopsutil
	// returns none on a transient error) must not flip the tab to idle.
	gone map[string]int
	// stale is, per shell tab, the pane title its Agent CLI left behind on
	// exit: not taken as a Title again until it changes.
	stale map[string]string
	// checkpointed is, per Agent, when its last Checkpoint was written (or
	// when this Watcher first saw it).
	checkpointed map[string]time.Time
	// beforeUpdate, when set, runs between reading the records and writing a
	// State change. Tests use it to race the watcher.
	beforeUpdate func(id string)
	// Restore: on the next pass, reopen the Agents and tabs whose windows
	// vanished (sirb watch sets it when it starts, so after tmux or the Mac
	// restarted everything comes back by itself).
	Restore bool
}

// session keeps a shell tab's Session on the conversation its claude runs.
func (w *Watcher) session(c *tmux.Client, r Record, change func(func(*Record) func() error) error) error {
	pid, err := c.PanePID(r.PaneID)
	if err != nil {
		return err
	}
	ps, err := procs(pid)
	if err != nil {
		return err
	}
	var newest usage.Proc
	for _, p := range ps {
		if runs(p, "claude") && p.Started.After(newest.Started) {
			newest = p
		}
	}
	id, _ := usage.ClaudeSession(newest.Pid)
	if newest.Pid == 0 || id == "" || id == r.Session {
		return nil
	}
	return change(func(cur *Record) func() error { cur.Session = id; return nil })
}

// restore reopens every local Agent and tab that vanished; a tab whose
// claude had a conversation gets `claude --resume <it>` typed in.
// ponytail: a window closed with tmux kill-window while sirb watch was down also comes back.
func (w *Watcher) restore(c *tmux.Client) error {
	recs, err := List()
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range recs {
		if r.State != Stopped || !r.Vanished || r.Remote() {
			continue
		}
		if err := ResumeWith(c, r.ID(), nil); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r.ID(), err))
			continue
		}
		if r.CLI != Shell || r.Session == "" {
			continue
		}
		if n, err := Load(r.ID()); err == nil {
			_, err = c.Run("send-keys", "-t", n.PaneID, "-l", " claude --resume "+r.Session) // leading space: kept out of history where the shell ignores such lines
			if err == nil {
				_, err = c.Run("send-keys", "-t", n.PaneID, "Enter")
			}
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Observe does one pass over every record that is not stopped. A dead pane
// means stopped. For CLIs without hooks the screen decides: a permission
// prompt is blocked, a changing screen is working, and a screen unchanged for
// 15s while working is done. For CLIs with hooks that is all it checks.
func (w *Watcher) Observe(c *tmux.Client, now time.Time) error {
	if w.seen == nil {
		w.seen = map[string]screenState{}
	}
	recs, err := List()
	if err != nil {
		return err
	}
	panes, err := c.Panes()
	if err != nil {
		return err // tmux failed; try again next pass
	}
	var errs []error
	live := map[string]bool{}
	for _, r := range recs {
		// No pane yet: Start is still opening the window. The Follower
		// owns remote Agents.
		if r.State == Stopped || r.PaneID == "" || r.Remote() {
			continue
		}
		live[r.ID()] = true
		if err := w.observeOne(c, panes, r, now); err != nil {
			errs = append(errs, err)
		}
		if err := w.checkpointEvery(r, now); err != nil {
			errs = append(errs, err)
		}
	}
	if w.Restore {
		w.Restore = false
		errs = append(errs, w.restore(c))
	}
	for id := range w.checkpointed {
		if !live[id] {
			delete(w.checkpointed, id)
		}
	}
	for id := range w.seen {
		if !live[id] {
			delete(w.seen, id)
		}
	}
	for id := range w.stale {
		if !live[id] {
			delete(w.stale, id)
		}
	}
	return errors.Join(errs...)
}

func (w *Watcher) observeOne(c *tmux.Client, panes map[string]tmux.PaneInfo, r Record, now time.Time) error {
	// change applies fn, but only if the record is still as it was when
	// this pass read it; otherwise a hook or a restart won.
	change := func(fn func(*Record) func() error) error {
		if w.beforeUpdate != nil {
			w.beforeUpdate(r.ID())
		}
		return update(r.ID(), func(cur *Record) func() error {
			if cur.State != r.State || cur.PaneID != r.PaneID || cur.Detected != r.Detected {
				return nil
			}
			return fn(cur)
		})
	}
	// set moves the Agent to a new State.
	set := func(to State) error {
		return change(func(cur *Record) func() error { return transition(cur, to) })
	}
	wrap := func(err error) error {
		if err == nil {
			return nil
		}
		return fmt.Errorf("%s: %w", r.ID(), err)
	}
	// Alive means the pane exists, is not dead, and is still this Agent's:
	// pane ids restart on a new server, so a reused id carries another tag.
	if p, ok := panes[r.PaneID]; !ok || p.Agent != r.ID() {
		return wrap(change(func(cur *Record) func() error {
			cur.Vanished = true
			return transition(cur, Stopped)
		}))
	} else if p.Dead {
		return wrap(set(Stopped))
	}
	if r.Plain() {
		if err := w.place(c, r, change); err != nil {
			return wrap(err)
		}
	}
	cli := r.CLI
	if r.CLI == Shell {
		found, err := w.detect(c, r)
		if err != nil {
			return wrap(err)
		}
		if found != "" || r.Detected == "" {
			delete(w.gone, r.ID())
		} else {
			if w.gone == nil {
				w.gone = map[string]int{}
			}
			if w.gone[r.ID()]++; w.gone[r.ID()] < 2 {
				found = r.Detected // wait for a second empty pass
			}
		}
		if found != r.Detected {
			if err := wrap(w.redetect(r, found, panes[r.PaneID].Title, change)); err != nil || found == "" {
				return err
			}
			// Read back what was written: the screen rules below must
			// compare against the record as it is now.
			if r, err = Load(r.ID()); err != nil || r.Detected != found {
				return wrap(err)
			}
		}
		if r.Detected == "" {
			return nil // a plain shell: nothing to watch
		}
		cli = r.Detected
		if cli == "claude" {
			if err := w.session(c, r, change); err != nil {
				return wrap(err)
			}
		}
	}
	// Only an Agent CLI names the work: a shell tab takes a title only while
	// one runs in it.
	if err := w.title(r, panes[r.PaneID].Title, change); err != nil {
		return wrap(err)
	}
	ad, err := adapter.Get(cli)
	if err != nil {
		return wrap(err)
	}
	// A hand-started Agent CLI in a shell tab has no sirb hooks: the
	// screen decides, whatever the CLI supports.
	screen, err := c.Capture(r.PaneID, captureLines)
	if err != nil {
		return wrap(err)
	}
	// Hooks report the work, but no hook fires for a question asked before
	// it starts (a folder-trust prompt): the screen still marks it blocked.
	if ad.HasHooks() && !r.Container && r.CLI != Shell {
		if ad.Blocked(screen) {
			return wrap(set(Blocked))
		}
		return nil
	}
	h := sha256.Sum256([]byte(screen))
	prev, known := w.seen[r.ID()]
	changed := known && prev.hash != h
	if !known || changed {
		w.seen[r.ID()] = screenState{hash: h, changed: now}
		prev.changed = now
	}
	switch {
	case ad.Blocked(screen):
		return wrap(set(Blocked))
	case changed:
		return wrap(set(Working))
	case r.State == Working && now.Sub(prev.changed) >= doneAfter:
		return wrap(set(Done))
	}
	return nil
}

// procs lists a pane's process tree. Tests replace it.
var procs = usage.Procs

// detectOrder is the Agent CLIs a shell tab watches for, first match wins.
var detectOrder = []string{"claude", "codex", "gemini", "opencode"}

// detectCLI returns the Agent CLI running among ps, or "". A process counts
// when its executable name, argv[0] or argv[1] (a script's interpreter
// runs it: `node …/gemini`, `sh …/claude`) has the CLI's base name.
func detectCLI(ps []usage.Proc) string {
	for _, cli := range detectOrder {
		for _, p := range ps {
			if runs(p, cli) {
				return cli
			}
		}
	}
	return ""
}

// runs reports whether process p is the Agent CLI cli.
func runs(p usage.Proc, cli string) bool {
	names := []string{p.Name}
	for i := 0; i < len(p.Args) && i < 2; i++ {
		names = append(names, p.Args[i])
	}
	for _, n := range names {
		if n != "" && filepath.Base(n) == cli {
			return true
		}
	}
	return false
}

// detect returns the Agent CLI running in shell tab r's pane, or "".
func (w *Watcher) detect(c *tmux.Client, r Record) (string, error) {
	pid, err := c.PanePID(r.PaneID)
	if err != nil {
		return "", err
	}
	ps, err := procs(pid)
	if err != nil {
		return "", err
	}
	return detectCLI(ps), nil
}

// place keeps plain tab r's Dir and Place on its shell's current directory.
// Place is worked out again only when the directory changed.
func (w *Watcher) place(c *tmux.Client, r Record, change func(func(*Record) func() error) error) error {
	dir, err := c.PanePath(r.PaneID)
	if err != nil || dir == "" || (dir == r.Dir && r.Place != "") {
		return err
	}
	place := placeOf(dir)
	return change(func(cur *Record) func() error {
		cur.Dir, cur.Place = dir, place
		return nil
	})
}

// redetect records that shell tab r now runs found ("" when the Agent CLI
// exited). A new Agent CLI starts working; one that exited leaves the tab
// idle with its Worktree checkpointed (a plain tab has none) and drops the
// automatic Title it gave the tab; paneTitle, what it left as the pane's
// title, is not taken again. The screen is watched afresh.
func (w *Watcher) redetect(r Record, found, paneTitle string, change func(func(*Record) func() error) error) error {
	delete(w.seen, r.ID())
	if found == "" {
		if w.stale == nil {
			w.stale = map[string]string{}
		}
		w.stale[r.ID()] = paneTitle
	}
	return change(func(cur *Record) func() error {
		cur.Detected = found
		cur.UpdatedAt = time.Now()
		if found != "" {
			cur.State = Working
			return nil
		}
		cur.State = Idle
		if !cur.TitleSet {
			cur.Title = ""
		}
		done := *cur
		return func() error { return Checkpoint(done) }
	})
}

// checkpointInterval is how often the Watcher writes each Agent's Checkpoint.
const checkpointInterval = 5 * time.Minute

// checkpointEvery writes r's Checkpoint when checkpointInterval has passed
// since the last one; the clock starts when this Watcher first sees r. A
// plain tab has no Worktree: nothing to do.
func (w *Watcher) checkpointEvery(r Record, now time.Time) error {
	if r.Plain() {
		return nil
	}
	if w.checkpointed == nil {
		w.checkpointed = map[string]time.Time{}
	}
	last, ok := w.checkpointed[r.ID()]
	if !ok {
		w.checkpointed[r.ID()] = now
		return nil
	}
	if now.Sub(last) < checkpointInterval {
		return nil
	}
	w.checkpointed[r.ID()] = now
	if cur, err := Load(r.ID()); err == nil {
		r = cur // a shell tab's Detected may have just changed
	}
	return saveCheckpoint(r)
}

// sessionHome is where Agent CLIs keep their conversations. Tests replace it.
var sessionHome = os.UserHomeDir

// saveCheckpoint writes rec's Worktree to refs/sirb/checkpoints/<name> and, on
// a Machine Helper, its Agent CLI's conversation, if it keeps one sirb can
// move, to refs/sirb/sessions/<name>. A remote Agent is the Machine Helper's to
// checkpoint; a missing Worktree has nothing left to save.
func saveCheckpoint(rec Record) error {
	return SaveCheckpoint(rec)
}

// SaveCheckpoint is saveCheckpoint, for the Helper to call before a stop.
func SaveCheckpoint(rec Record) error {
	if rec.Worktree == "" || rec.Remote() || rec.State == Stopped {
		return nil
	}
	if _, err := os.Stat(rec.Worktree); err != nil {
		return nil
	}
	if _, _, err := gitx.CheckpointRef(rec.Worktree, rec.Name); err != nil {
		return fmt.Errorf("checkpoint %s: %w", rec.ID(), err)
	}
	if !OnHelper() {
		// Only a remote Agent can be lost and need its conversation
		// elsewhere; the laptop's repo is spared a blob every 5 minutes.
		return nil
	}
	cli := rec.CLI
	if cli == Shell {
		cli = rec.Detected
	}
	if cli == "" {
		return nil // a shell tab with no Agent CLI running
	}
	ad, err := adapter.Get(cli)
	if err != nil {
		return err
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
	if err != nil {
		return fmt.Errorf("save %s's conversation: %w", rec.ID(), err)
	}
	return nil
}

// summary is what an Agent is working on, for a notification: its title,
// else the first line of its Task, cut to 60 characters, then " · ". It is
// "" for a shell tab with no Agent CLI in it.
func summary(r Record) string {
	if r.CLI == Shell && r.Detected == "" {
		return ""
	}
	s := r.Title
	if s == "" {
		s, _, _ = strings.Cut(strings.TrimSpace(r.Task), "\n")
	}
	if s == "" {
		return r.CLI + " · "
	}
	if len([]rune(s)) > 60 {
		s = string([]rune(s)[:59]) + "…"
	}
	return s + " · "
}
