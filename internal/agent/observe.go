package agent

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/sirbhq/sirb/internal/adapter"
	"github.com/sirbhq/sirb/internal/gitx"
	"github.com/sirbhq/sirb/internal/notify"
	"github.com/sirbhq/sirb/internal/tmux"
)

// send shows a desktop notification. Tests replace it.
var send = notify.Send

// doneAfter is how long a screen must stay unchanged before an Agent whose
// CLI has no hooks counts as done.
const doneAfter = 15 * time.Second

// captureLines is how much of the pane the watcher reads.
const captureLines = 60

// transition moves r to state to. Entering done or blocked commits the
// Worktree; entering blocked notifies; entering done marks it unseen. A
// same-state transition does nothing. A failed commit is returned but the
// state change stands.
func transition(r *Record, to State) error {
	if r.State == to {
		return nil
	}
	r.State = to
	r.UpdatedAt = time.Now()
	var err error
	if to == Done || to == Blocked {
		if _, cerr := gitx.CommitAll(r.Worktree, fmt.Sprintf("sirb: %s %s", r.Name, to)); cerr != nil {
			err = fmt.Errorf("commit %s: %w", r.ID(), cerr)
		}
	}
	switch to {
	case Blocked:
		// A failed notification is not worth reporting.
		_ = send(r.Name+" needs you", r.Workspace)
	case Done:
		r.Seen = false
	}
	return err
}

// Hook applies a hook event from an Agent CLI to the Agent's record. Events:
// working, blocked, done, subagent-start, subagent-stop.
func Hook(id, event string) error {
	switch event {
	case "working", "blocked", "done", "subagent-start", "subagent-stop":
	default:
		return fmt.Errorf("unknown hook event %q", event)
	}
	var terr error
	err := Update(id, func(r *Record) {
		switch event {
		case "working":
			terr = transition(r, Working)
		case "blocked":
			terr = transition(r, Blocked)
		case "done":
			terr = transition(r, Done)
		case "subagent-start":
			r.SubAgents++
		case "subagent-stop":
			if r.SubAgents > 0 {
				r.SubAgents--
			}
		}
	})
	return errors.Join(err, terr)
}

type screenState struct {
	hash    [sha256.Size]byte
	changed time.Time
}

// Watcher keeps what Observe needs between passes: per Agent, the last screen
// and when it last changed.
type Watcher struct {
	seen map[string]screenState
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
	var errs []error
	live := map[string]bool{}
	for _, r := range recs {
		if r.State == Stopped {
			continue
		}
		live[r.ID()] = true
		if err := w.observeOne(c, r, now); err != nil {
			errs = append(errs, err)
		}
	}
	for id := range w.seen {
		if !live[id] {
			delete(w.seen, id)
		}
	}
	return errors.Join(errs...)
}

func (w *Watcher) observeOne(c *tmux.Client, r Record, now time.Time) error {
	set := func(to State) error {
		var terr error
		err := Update(r.ID(), func(cur *Record) { terr = transition(cur, to) })
		return errors.Join(err, terr)
	}
	if !c.PaneAlive(r.PaneID) {
		return set(Stopped)
	}
	ad, err := adapter.Get(r.CLI)
	if err != nil {
		return err
	}
	if ad.HasHooks() {
		return nil
	}
	screen, err := c.Capture(r.PaneID, captureLines)
	if err != nil {
		return err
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
		return set(Blocked)
	case changed:
		return set(Working)
	case r.State == Working && now.Sub(prev.changed) >= doneAfter:
		return set(Done)
	}
	return nil
}
