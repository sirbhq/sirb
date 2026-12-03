// Package dash runs the dashboard: tmux session `dash`, whose window 0 holds
// the sidebar on the left and one or more slots. A slot is a placeholder pane
// running `sirb blank`; showing an Agent swaps the Agent's pane into the
// slot's place and its placeholder into the Agent's home window in `agents`.
// The slots live in $SIRB_HOME/dash.json, changed only under agent.WithLock.
package dash

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/tmux"
)

// SidebarWidth is the sidebar's width in columns.
const SidebarWidth = 34

// BlankText is what an empty slot shows.
const BlankText = "pick an agent or tab on the left (↑↓ enter, c new shell tab) · q quit"

// SirbBinary is the sirb the sidebar and placeholder panes run. Tests replace it.
var SirbBinary = agent.SirbBinary

// State is dash.json: placeholder pane id -> the Agent pane shown in its
// place, or "" when the slot shows its placeholder.
type State struct {
	Slots map[string]string `json:"slots"`
}

func statePath() string    { return filepath.Join(config.Home(), "dash.json") }
func selectedPath() string { return filepath.Join(config.Home(), "selected") }

func loadState() State {
	st := State{Slots: map[string]string{}}
	if b, err := os.ReadFile(statePath()); err == nil {
		json.Unmarshal(b, &st) // a broken file is an empty dash; heal rebuilds it
	}
	if st.Slots == nil {
		st.Slots = map[string]string{}
	}
	return st
}

func saveState(st State) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(statePath(), append(b, '\n'))
}

func writeAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	if cerr := f.Close(); werr == nil {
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

// SetSelected records the Agent highlighted in the sidebar.
func SetSelected(id string) error {
	return writeAtomic(selectedPath(), []byte(id+"\n"))
}

// order returns the slots' placeholders in creation order (pane ids grow).
func (st State) order() []string {
	ids := make([]string, 0, len(st.Slots))
	for ph := range st.Slots {
		ids = append(ids, ph)
	}
	sort.Slice(ids, func(i, j int) bool { return paneNum(ids[i]) < paneNum(ids[j]) })
	return ids
}

func paneNum(id string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(id, "%"))
	return n
}

// visible returns the pane a slot currently shows.
func (st State) visible(ph string) string {
	if p := st.Slots[ph]; p != "" {
		return p
	}
	return ph
}

type pane struct {
	session      string
	window       string
	dead, active bool
	last         bool
	slot         bool
	sidebar      bool
	agent        string
}

func (p pane) inDash() bool { return p.session == "dash" && p.window == "0" }

// listPanes lists every pane on the server; no server means no panes.
func listPanes(c *tmux.Client) (map[string]pane, error) {
	out, err := c.Run("list-panes", "-a", "-F",
		"#{pane_id}\t#{session_name}\t#{window_index}\t#{pane_dead}\t#{pane_active}\t#{pane_last}\t#{@sirb_slot}\t#{@sirb_sidebar}\t#{@sirb_agent}")
	if err != nil {
		if _, lerr := c.Run("list-sessions"); lerr != nil {
			return map[string]pane{}, nil
		}
		return nil, err
	}
	ps := map[string]pane{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 9 {
			continue
		}
		ps[f[0]] = pane{
			session: f[1], window: f[2], dead: f[3] == "1", active: f[4] == "1", last: f[5] == "1",
			slot: f[6] == "1", sidebar: f[7] == "1", agent: f[8],
		}
	}
	return ps, nil
}

// envArgs passes sirb's own settings to the dashboard's panes.
func envArgs() []string {
	var args []string
	for _, k := range []string{"SIRB_HOME", "SIRB_KEYCHAIN_SERVICE", "SIRB_TMUX_SOCKET", "PATH"} {
		if v := os.Getenv(k); v != "" {
			args = append(args, "-e", k+"="+v)
		}
	}
	return args
}

// newSlot splits target and starts a placeholder in the new pane. focus
// makes the new pane the active one.
func newSlot(c *tmux.Client, target string, vertical, focus bool) (string, error) {
	sirb, err := SirbBinary()
	if err != nil {
		return "", err
	}
	dir := "-h"
	if vertical {
		dir = "-v"
	}
	args := []string{"split-window", dir, "-t", target, "-P", "-F", "#{pane_id}"}
	if !focus {
		args = append(args, "-d")
	}
	args = append(append(args, envArgs()...), "--", sirb, "blank")
	out, err := c.Run(args...)
	if err != nil {
		return "", err
	}
	ph := strings.TrimSpace(out)
	if _, err := c.Run("set-option", "-p", "-t", ph, "@sirb_slot", "1"); err != nil {
		return "", errors.Join(err, c.Kill(ph))
	}
	return ph, nil
}

// build creates session `dash` from scratch: the sidebar and one empty slot.
func build(c *tmux.Client) (State, error) {
	sirb, err := SirbBinary()
	if err != nil {
		return State{}, err
	}
	args := append([]string{"new-session", "-d", "-s", "dash", "-n", "dash", "-x", "200", "-y", "50", "-P", "-F", "#{pane_id}"}, envArgs()...)
	out, err := c.Run(append(args, "--", sirb, "sidebar")...)
	if err != nil {
		return State{}, err
	}
	sb := strings.TrimSpace(out)
	if _, err := c.Run("set-option", "-p", "-t", sb, "@sirb_sidebar", "1"); err != nil {
		return State{}, err
	}
	ph, err := newSlot(c, sb, false, false)
	if err != nil {
		return State{}, err
	}
	if _, err := c.Run("resize-pane", "-t", sb, "-x", strconv.Itoa(SidebarWidth)); err != nil {
		return State{}, err
	}
	// Keep the sidebar at its width whatever size the terminal is.
	if _, err := c.Run("set-hook", "-w", "-t", "=dash:0", "window-resized", "resize-pane -t "+sb+" -x "+strconv.Itoa(SidebarWidth)); err != nil {
		return State{}, err
	}
	st := State{Slots: map[string]string{ph: ""}}
	return st, saveState(st)
}

// sendHome moves an Agent pane that sits in the dash outside any slot back
// to a window of its own in `agents`.
func sendHome(c *tmux.Client, id string, p pane) error {
	_, err := c.Run("break-pane", "-d", "-s", id, "-t", "=agents:", "-n", p.agent)
	return err
}

// heal makes the dash and dash.json agree with tmux, creating the dash when
// it is missing and create is set. It returns the state and the panes as
// they are afterwards; with no dash and !create the state is empty.
// Callers hold agent.WithLock.
func heal(c *tmux.Client, create bool) (State, map[string]pane, error) {
	ps, err := listPanes(c)
	if err != nil {
		return State{}, nil, err
	}
	var sidebar string
	hasDash := false
	for id, p := range ps {
		if p.session == "dash" {
			hasDash = true
		}
		if p.sidebar && p.inDash() {
			sidebar = id
		}
	}
	if hasDash && sidebar == "" {
		// No sidebar: start over, after sending any Agent in the dash home.
		for id, p := range ps {
			if p.session == "dash" && p.agent != "" {
				if err := sendHome(c, id, p); err != nil {
					return State{}, nil, err
				}
			}
		}
		if _, err := c.Run("kill-session", "-t", "=dash"); err != nil {
			return State{}, nil, err
		}
		hasDash = false
	}
	if !hasDash {
		if !create {
			return State{Slots: map[string]string{}}, ps, nil
		}
		st, err := build(c)
		if err != nil {
			return State{}, nil, err
		}
		ps, err = listPanes(c)
		return st, ps, err
	}

	st := loadState()
	changed := false
	if ps[sidebar].dead {
		if _, err := c.Run("respawn-pane", "-k", "-t", sidebar); err != nil {
			return State{}, nil, err
		}
	}
	for ph, shown := range st.Slots {
		p, ok := ps[ph]
		if !ok || !p.slot {
			delete(st.Slots, ph)
			changed = true
			continue
		}
		if shown != "" {
			a, ok := ps[shown]
			if ok && a.inDash() && !p.inDash() {
				if live(a, shown) {
					continue
				}
				// Dead, or no longer its Agent's pane (resumed elsewhere): send it home.
				if err := c.Swap(shown, ph); err != nil {
					return State{}, nil, err
				}
				a.session, a.window, p.session, p.window = p.session, p.window, a.session, a.window
				ps[shown], ps[ph] = a, p
				if a.dead && !current(a, shown) {
					if err := c.Kill(shown); err != nil {
						return State{}, nil, err
					}
					delete(ps, shown)
				}
			}
			st.Slots[ph] = "" // not where dash.json says
			changed = true
		}
		if p.inDash() && p.dead {
			if err := respawnBlank(c, ph); err != nil {
				return State{}, nil, err
			}
		}
		if !p.inDash() {
			// Stranded outside the dash, e.g. its Agent's pane was killed while shown.
			if err := c.Kill(ph); err != nil {
				return State{}, nil, err
			}
			delete(st.Slots, ph)
			delete(ps, ph)
			changed = true
		}
	}
	shown := map[string]bool{}
	for _, a := range st.Slots {
		shown[a] = true
	}
	for id, p := range ps {
		switch {
		case p.slot && !hasKey(st.Slots, id) && !shown[id]:
			if p.inDash() {
				st.Slots[id] = ""
			} else if err := c.Kill(id); err != nil {
				return State{}, nil, err
			}
			changed = true
		case p.agent != "" && p.session == "dash" && !shown[id]:
			if err := sendHome(c, id, p); err != nil {
				return State{}, nil, err
			}
			changed = true
		}
	}
	if len(st.Slots) == 0 {
		ph, err := newSlot(c, sidebar, false, false)
		if err != nil {
			return State{}, nil, err
		}
		c.Run("resize-pane", "-t", sidebar, "-x", strconv.Itoa(SidebarWidth))
		st.Slots[ph] = ""
		changed = true
	}
	if changed {
		if err := saveState(st); err != nil {
			return State{}, nil, err
		}
		if ps, err = listPanes(c); err != nil {
			return State{}, nil, err
		}
	}
	return st, ps, nil
}

// current reports whether the pane is still the PaneID of the Agent it is tagged with.
func current(p pane, id string) bool {
	rec, err := agent.Load(p.agent)
	return err == nil && rec.PaneID == id
}

// live reports whether an Agent pane is running and still its Agent's pane.
func live(p pane, id string) bool { return !p.dead && p.agent != "" && current(p, id) }

// respawnBlank restarts a dead placeholder.
func respawnBlank(c *tmux.Client, ph string) error {
	sirb, err := SirbBinary()
	if err != nil {
		return err
	}
	args := append(append([]string{"respawn-pane", "-k", "-t", ph}, envArgs()...), "--", sirb, "blank")
	_, err = c.Run(args...)
	return err
}

func hasKey(m map[string]string, k string) bool {
	_, ok := m[k]
	return ok
}

// target is the slot new content goes into: the one showing the active pane
// of `dash:0`, else the one showing its last-active pane, else the first.
func target(st State, ps map[string]pane) string {
	order := st.order()
	for _, pick := range []func(pane) bool{
		func(p pane) bool { return p.active },
		func(p pane) bool { return p.last },
	} {
		for _, ph := range order {
			if p, ok := ps[st.visible(ph)]; ok && p.inDash() && pick(p) {
				return ph
			}
		}
	}
	return order[0]
}

// prepare makes sure the dash exists and is consistent.
func prepare(c *tmux.Client) error {
	return agent.WithLock(func() error {
		_, _, err := heal(c, true)
		return err
	})
}

// Open makes sure the dash exists, then shows it: attach-session from
// outside tmux, switch-client from inside sirb's own tmux, and a nested
// attach from inside another tmux server.
func Open(c *tmux.Client) error {
	if err := c.Ensure(); err != nil {
		return err
	}
	if err := prepare(c); err != nil {
		return err
	}
	tmuxEnv := os.Getenv("TMUX")
	verb := "attach-session"
	if c.Inside(tmuxEnv) {
		verb = "switch-client"
	}
	cmd := exec.Command(tmux.ClientBinary(), "-L", c.Socket, "-f", c.ConfPath, verb, "-t", "=dash")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if tmuxEnv != "" && !c.Inside(tmuxEnv) {
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "TMUX=") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
	}
	return cmd.Run()
}

// Show puts the Agent's pane into the target slot and marks it seen. An
// Agent already shown in some slot just gets that slot focused.
func Show(c *tmux.Client, agentID string) error { return showIn(c, agentID, "") }

// showIn is Show into slot ph, or into the target slot when ph is "" or no
// longer a slot.
func showIn(c *tmux.Client, agentID, ph string) error {
	rec, err := agent.Load(agentID)
	if err != nil {
		return err
	}
	err = agent.WithLock(func() error {
		st, ps, err := heal(c, true)
		if err != nil {
			return err
		}
		if p, ok := ps[rec.PaneID]; !ok || p.dead || p.agent != agentID {
			return fmt.Errorf("%s is not running; resume it first", agentID)
		}
		for _, shown := range st.Slots {
			if shown == rec.PaneID {
				_, err := c.Run("select-pane", "-t", rec.PaneID)
				return err
			}
		}
		if !hasKey(st.Slots, ph) {
			ph = target(st, ps)
		}
		if cur := st.Slots[ph]; cur != "" {
			if err := c.Swap(cur, ph); err != nil {
				return err
			}
			st.Slots[ph] = ""
			if err := saveState(st); err != nil {
				return err
			}
		}
		if err := c.Swap(rec.PaneID, ph); err != nil {
			return err
		}
		st.Slots[ph] = rec.PaneID
		if err := saveState(st); err != nil {
			return err
		}
		_, err = c.Run("select-pane", "-t", rec.PaneID)
		return err
	})
	if err != nil {
		return err
	}
	return agent.MarkSeen(agentID)
}

// Resume resumes a stopped Agent, or restarts a lost one elsewhere. If its
// old pane was shown, the old pane goes home and the new one takes its slot.
// A restart's notes go to warn.
func Resume(c *tmux.Client, agentID, on string, warn io.Writer) error {
	rec, err := agent.Load(agentID)
	if err != nil {
		return err
	}
	// Checked before releasing: a running Agent must stay where it is shown.
	if rec.State != agent.Stopped && rec.State != agent.Lost {
		return fmt.Errorf("%s is %s, not stopped", agentID, rec.State)
	}
	ph, err := release(c, rec.PaneID)
	if err != nil {
		return err
	}
	if err := agent.ResumeOn(c, agentID, on, warn); err != nil {
		return err
	}
	if ph == "" {
		return nil
	}
	return showIn(c, agentID, ph)
}

// Split splits the target slot's visible pane (vertical: one above the
// other) and adds the new pane as an empty slot, focused.
func Split(c *tmux.Client, vertical bool) error {
	return agent.WithLock(func() error {
		st, ps, err := heal(c, true)
		if err != nil {
			return err
		}
		ph, err := newSlot(c, st.visible(target(st, ps)), vertical, true)
		if err != nil {
			return err
		}
		st.Slots[ph] = ""
		return saveState(st)
	})
}

// Release sends a shown pane home. A pane that isn't shown is left alone.
func Release(c *tmux.Client, paneID string) error {
	_, err := release(c, paneID)
	return err
}

// release is Release, returning the slot the pane was shown in, or "". It
// looks the pane up before healing, which would clear a dead pane's slot.
func release(c *tmux.Client, paneID string) (slot string, err error) {
	if paneID == "" {
		return "", nil
	}
	err = agent.WithLock(func() error {
		st := loadState()
		ps, err := listPanes(c)
		if err != nil {
			return err
		}
		for ph, shown := range st.Slots {
			if shown != paneID {
				continue
			}
			if p, ok := ps[paneID]; ok && p.inDash() {
				if _, ok := ps[ph]; ok {
					if err := c.Swap(paneID, ph); err != nil {
						return err
					}
					st.Slots[ph] = ""
					if err := saveState(st); err != nil {
						return err
					}
					slot = ph
				}
			}
			break
		}
		_, _, err = heal(c, false)
		return err
	})
	return slot, err
}

// Selected is the Agent shown in the active slot of the dash or, when the
// active pane isn't an Agent, the one highlighted in the sidebar.
func Selected(c *tmux.Client) (string, error) {
	ps, err := listPanes(c)
	if err != nil {
		return "", err
	}
	st := loadState()
	for _, shown := range st.Slots {
		if p, ok := ps[shown]; ok && shown != "" && p.inDash() && p.active && p.agent != "" {
			return p.agent, nil
		}
	}
	b, err := os.ReadFile(selectedPath())
	if id := strings.TrimSpace(string(b)); err == nil && id != "" {
		return id, nil
	}
	return "", errors.New("no Agent selected")
}
