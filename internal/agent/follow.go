package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sirbhq/sirb/internal/cloud"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/gitx"
	"github.com/sirbhq/sirb/internal/remote"
	"github.com/sirbhq/sirb/internal/tmux"
	"github.com/sirbhq/sirb/internal/usage"
)

// RemoteAgent is one Agent as `sirb helper status` reports it (helper.AgentStatus).
type RemoteAgent struct {
	ID              string
	State           State
	Detected, Title string
	SubAgents       int
	CPU             float64
	MemMB           int
	Tokens          *usage.Tokens
	// SHAs of its Branch, Checkpoint and saved-session refs ("" when none).
	Head, Checkpoint, Session string
}

// RemoteStatus is what `sirb helper status` prints (helper.Status). It lives
// here because helper imports agent.
type RemoteStatus struct {
	Machine usage.MachineStatus
	Agents  []RemoteAgent
	Version string
	// Armed: a Hetzner Cloud Machine's watch holds the token it deletes its
	// server with. A rebooted helper starts unarmed; the laptop arms it again.
	Armed bool `json:"armed"`
	// IdleSince is when a Cloud Machine became Idle; nil while busy or on an
	// Owned Machine.
	IdleSince *time.Time `json:"idle_since,omitempty"`
}

const (
	pollEvery = 3 * time.Second
	lostAfter = 60 * time.Second
	// pollTimeout bounds one `helper status`, so a hung ssh never stalls
	// following.
	pollTimeout = 15 * time.Second
)

// Follower keeps the laptop's records of remote Agents in step with their
// Machines. Poll and Fetch default to ssh; tests stub them.
type Follower struct {
	Poll  func(m config.Machine) (RemoteStatus, error)
	Fetch func(m config.Machine, r Record) error
	Rm    func(m config.Machine, id string) error // an Abandoned copy
	Keep  func(m config.Machine, r Record) error  // fetches an Abandoned copy to the side, before Rm
	// Cloud Machines only: Ask asks the provider for the instance's state,
	// Ack tells the helper what the laptop fetched, Arm hands an unarmed
	// Hetzner helper its token again.
	Ask func(m config.Machine) (cloud.State, error)
	Ack func(m config.Machine, id, checkpoint, session string) error
	Arm func(m config.Machine) error

	polled    map[string]time.Time // last poll per Machine
	failSince map[string]time.Time // first failed poll since the last answer
	have      map[string][3]string // per Agent: Branch, Checkpoint, session SHAs last fetched
	asked     map[string]time.Time // last provider Get per Cloud Machine
	cloudSt   map[string]cloud.State
	armedAt   map[string]time.Time // last re-arm per Hetzner Machine
	acked     map[string][2]string // per Agent: Checkpoint and session SHAs last acked
	waitedFor map[string]time.Time // per Hetzner Machine: the Idle spell announced
}

func pollSSH(m config.Machine) (RemoteStatus, error) { return pollWithin(m, pollTimeout) }

func pollWithin(m config.Machine, d time.Duration) (RemoteStatus, error) {
	var st RemoteStatus
	out, err := remote.Dial(m).RunTimeout(d, nil, remote.HelperPath, "helper", "status")
	if err == nil {
		err = json.Unmarshal([]byte(out), &st)
	}
	return st, err
}

func rmSSH(m config.Machine, id string) error {
	_, err := remote.Dial(m).RunTimeout(pollTimeout, nil, remote.HelperPath, "helper", "rm", id)
	return err
}

func keepSSH(m config.Machine, r Record) error {
	return remote.FetchAbandoned(remote.Dial(m), r.Root, r.Workspace, r.Name)
}

func fetchSSH(m config.Machine, r Record) error {
	_, err := remote.FetchResults(remote.Dial(m), r.Root, r.Workspace, r.Name)
	return err
}

type machineCache struct {
	RemoteStatus
	PolledAt time.Time `json:"polled_at"`
}

func machineCachePath(name string) string {
	return filepath.Join(config.Home(), "machines", name+".json")
}

// writeCache writes the Machine's cache atomically.
func writeCache(name string, mc machineCache) error {
	b, err := json.Marshal(mc)
	if err != nil {
		return err
	}
	return writeAtomic(machineCachePath(name), b)
}

// writeAtomic writes path via a temp file and rename, so a reader never
// sees half of it.
func writeAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, err = tmp.Write(b)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

// MachineStatus is the Machine's last answer to `helper status` and when it
// came, from the cache the watcher keeps.
func MachineStatus(name string) (RemoteStatus, time.Time, bool) {
	var c machineCache
	b, err := os.ReadFile(machineCachePath(name))
	if err != nil || json.Unmarshal(b, &c) != nil {
		return RemoteStatus{}, time.Time{}, false
	}
	return c.RemoteStatus, c.PolledAt, true
}

// Follow polls, at most every 3s, each Owned Machine and each Machine with
// non-stopped remote Agents. An answer sets each Agent's State, SubAgents, Detected and Title,
// fetches its results whenever its Branch, Checkpoint or session SHA differs
// from what was last fetched (a failed fetch is retried next poll), and
// respawns a dead local attach pane. 60s unanswered, counted from the first failed poll,
// makes them lost. A Cloud Machine that doesn't answer is looked up at its
// provider (cloudCheck): stopped makes its Agents stopped, gone forgets it.
// Each Checkpoint fetched from a Cloud Machine is acked to its helper.
func (f *Follower) Follow(c *tmux.Client, now time.Time) error {
	if f.polled == nil {
		f.polled, f.failSince, f.have = map[string]time.Time{}, map[string]time.Time{}, map[string][3]string{}
		f.asked, f.cloudSt, f.armedAt = map[string]time.Time{}, map[string]cloud.State{}, map[string]time.Time{}
		f.acked, f.waitedFor = map[string][2]string{}, map[string]time.Time{}
	}
	if f.Ask == nil {
		f.Ask = askSSH
	}
	if f.Ack == nil {
		f.Ack = ackSSH
	}
	if f.Arm == nil {
		f.Arm = armSSH
	}
	if f.Poll == nil {
		f.Poll = pollSSH
	}
	if f.Fetch == nil {
		f.Fetch = fetchSSH
	}
	if f.Rm == nil {
		f.Rm = rmSSH
	}
	if f.Keep == nil {
		f.Keep = keepSSH
	}
	recs, err := List()
	if err != nil {
		return err
	}
	byMachine, abandoned, names := map[string][]Record{}, map[string][]Record{}, map[string]bool{}
	stopped := map[string][]Record{} // stopped remote Agents: their work is still fetched and acked
	for _, r := range recs {
		if r.Remote() && r.State != Stopped && r.PaneID != "" {
			byMachine[r.Machine] = append(byMachine[r.Machine], r)
			names[r.Machine] = true
		} else if r.Remote() && r.State == Stopped && !r.Plain() {
			stopped[r.Machine] = append(stopped[r.Machine], r)
		}
		for _, name := range r.Abandoned {
			abandoned[name] = append(abandoned[name], r)
			names[name] = true
		}
	}
	// A Machine with nothing left to follow forgets its outage: a new
	// Agent there must not be lost at once.
	for name := range f.failSince {
		if !names[name] {
			delete(f.failSince, name)
		}
	}
	g, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	// Every Owned Machine is polled, so an empty one still shows its load
	// in the Fleet panel instead of looking unreachable.
	all := maps.Clone(names)
	for _, m := range g.Machines {
		all[m.Name] = true
	}
	var errs []error
	for name := range all {
		rs := byMachine[name]
		if now.Sub(f.polled[name]) < pollEvery {
			continue
		}
		f.polled[name] = now
		m, ok := config.FindMachine(g, name)
		if !ok {
			for _, r := range abandoned[name] { // removed: nothing left to clean there
				errs = append(errs, f.dropOld(config.Machine{Name: name}, r, RemoteStatus{}))
			}
			if rs != nil {
				errs = append(errs, fmt.Errorf("machine %q is not in the config", name))
			}
			continue
		}
		if m.Cloud != "" && len(rs) == 0 && down(f.cloudSt[name]) {
			// Known stopped: no ssh to it, only the provider, once a minute.
			handled, err := f.cloudCheck(m, now, false)
			errs = append(errs, err)
			if handled {
				continue
			}
		}
		st, err := f.Poll(m)
		if err != nil {
			if m.Cloud != "" {
				handled, cerr := f.cloudCheck(m, now, len(rs) > 0)
				errs = append(errs, cerr)
				if handled {
					delete(f.failSince, name)
					continue
				}
			}
			if _, ok := f.failSince[name]; !ok && names[name] {
				f.failSince[name] = now
			}
			if now.Sub(f.failSince[name]) >= lostAfter {
				for _, r := range rs {
					errs = append(errs, follow(r, func(cur *Record) func() error { return transition(cur, Lost) }))
				}
			}
			continue
		}
		delete(f.failSince, name)
		errs = append(errs, writeCache(name, machineCache{st, now}))
		if m.Cloud != "" {
			errs = append(errs, f.cloudUp(g, m, st, now))
		}
		var acked []string
		for _, r := range rs {
			errs = append(errs, f.apply(c, m, r, st, &acked))
		}
		if m.Cloud != "" {
			// A stopped Agent's last work is fetched too: until the laptop
			// has it, its Cloud Machine is not deleted.
			for _, r := range stopped[name] {
				if a := remoteAgent(st, r.ID()); a != nil {
					errs = append(errs, f.sync(m, r, a, &acked))
				}
			}
			f.waited(g, m, st, acked, now)
		}
		for _, r := range abandoned[name] {
			errs = append(errs, f.dropOld(m, r, st))
		}
	}
	return errors.Join(errs...)
}

// dropOld runs `helper rm` on m for r's old copy, if m still has it, errors
// ignored, and takes m off r's Abandoned. The copy's work is fetched to
// remote.AbandonedPrefix first; if that fails nothing is removed and it is
// tried again next poll.
func (f *Follower) dropOld(m config.Machine, r Record, st RemoteStatus) error {
	for _, a := range st.Agents {
		if a.ID == r.ID() {
			if err := f.Keep(m, r); err != nil {
				return err
			}
			f.Rm(m, r.ID())
		}
	}
	return Update(r.ID(), func(cur *Record) {
		cur.Abandoned = slices.DeleteFunc(cur.Abandoned, func(n string) bool { return n == m.Name })
	})
}

// follow updates r unless it was stopped (or restarted) since List read it.
func follow(r Record, fn func(*Record) func() error) error {
	return update(r.ID(), func(cur *Record) func() error {
		if cur.State == Stopped || cur.PaneID != r.PaneID {
			return nil
		}
		return fn(cur)
	})
}

// remoteAgent is the Agent id in st, nil when st does not list it.
func remoteAgent(st RemoteStatus, id string) *RemoteAgent {
	for i := range st.Agents {
		if st.Agents[i].ID == id {
			return &st.Agents[i]
		}
	}
	return nil
}

// sync fetches r's results whenever a's Branch, Checkpoint or session SHA
// differs from what was last fetched (a failed fetch is retried next poll),
// and on a Cloud Machine acks what the laptop now holds, adding r's name to
// acked when it sent one.
func (f *Follower) sync(m config.Machine, r Record, a *RemoteAgent, acked *[]string) error {
	have, seen := f.have[r.ID()]
	if !seen { // first sight: what the laptop already has
		local, _ := gitx.Refs(r.Root, "refs/heads/"+r.Branch, "refs/sirb/checkpoints/"+r.Name, "refs/sirb/sessions/"+r.Name)
		have = [3]string{local["refs/heads/"+r.Branch], local["refs/sirb/checkpoints/"+r.Name], local["refs/sirb/sessions/"+r.Name]}
		f.have[r.ID()] = have
	}
	var err error
	if want := [3]string{a.Head, a.Checkpoint, a.Session}; want != have {
		if err = f.Fetch(m, r); err == nil {
			f.have[r.ID()] = want
		}
	}
	if m.Cloud == "" || err != nil {
		return err
	}
	sent, err := f.ack(m, r)
	if sent {
		*acked = append(*acked, r.Name)
	}
	return err
}

func (f *Follower) apply(c *tmux.Client, m config.Machine, r Record, st RemoteStatus, acked *[]string) error {
	a := remoteAgent(st, r.ID())
	if a == nil {
		return nil // not on the Machine (yet): nothing to follow
	}
	// Everything in a is the Machine's word: cleaned before it is stored.
	err := follow(r, func(cur *Record) func() error {
		cur.SubAgents, cur.Detected = max(a.SubAgents, 0), cleanText(a.Detected, 32)
		if !cur.TitleSet {
			cur.Title = cleanTitle(a.Title)
		}
		if !remoteState(a.State) {
			return nil
		}
		return transition(cur, a.State)
	})
	err = errors.Join(err, f.sync(m, r, a, acked))
	if a.State == Stopped {
		return err
	}
	panes, perr := c.Panes()
	if perr != nil {
		return errors.Join(err, perr)
	}
	if p, ok := panes[r.PaneID]; ok && !p.Dead && p.Agent == r.ID() {
		return err
	}
	sirb, serr := sirbBinary()
	if serr != nil {
		return errors.Join(err, serr)
	}
	// The new pane is saved only if the record is still as read (the
	// follow guard); otherwise a Stop or Resume won and it is closed again.
	// Stop also closes one it finds saved after it read the record.
	_, serr = openWindow(c, r, sirb, nil, func(cur *Record) bool {
		return cur.State != Stopped && cur.PaneID == r.PaneID
	})
	if errors.Is(serr, errStale) {
		return err
	}
	if p, ok := panes[r.PaneID]; serr == nil && ok && p.Dead && p.Agent == r.ID() {
		serr = c.Kill(r.PaneID)
	}
	return errors.Join(err, serr)
}

// remoteState reports whether a Machine may report s: a known State, not
// lost (only the laptop decides that).
func remoteState(s State) bool {
	switch s {
	case Blocked, Working, Done, Idle, Stopped:
		return true
	}
	return false
}

// checkWorktree refuses a Worktree path from a Helper's start reply that is
// empty, relative or holds control characters.
func checkWorktree(m config.Machine, wt string) error {
	if wt == "" || !filepath.IsAbs(wt) || noControl(wt) != wt {
		return fmt.Errorf("machine %s: helper start: bad Worktree %q", m.Name, wt)
	}
	return nil
}

// conn dials the Machine a remote record runs on.
func conn(rec Record) (remote.Conn, error) {
	m, err := machineFor(rec.Machine)
	return remote.Dial(m), err
}

// FetchRemote fetches a remote Agent's Result Branch, Checkpoint and
// session to the laptop.
func FetchRemote(rec Record) error {
	c, err := conn(rec)
	if err != nil {
		return err
	}
	_, err = remote.FetchResults(c, rec.Root, rec.Workspace, rec.Name)
	return err
}

// KeptCopies are the side refs (remote.AbandonedPrefix + "branch") of rec's
// Abandoned copies that hold work its Branch lacks.
func KeptCopies(rec Record) []string {
	refs, _ := gitx.Refs(rec.Root, "refs/sirb/abandoned/"+rec.Name+"/")
	var kept []string
	for ref := range refs {
		if strings.HasSuffix(ref, "/branch") && exec.Command("git", "-C", rec.Root, "merge-base", "--is-ancestor", ref, "refs/heads/"+rec.Branch).Run() != nil {
			kept = append(kept, ref)
		}
	}
	slices.Sort(kept)
	return kept
}

// FetchedAt is when the Agent's results were last fetched.
func FetchedAt(rec Record) (time.Time, bool) {
	b, err := os.ReadFile(filepath.Join(config.AgentDir(rec.Workspace, rec.Name), "fetched"))
	if err != nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, string(b))
	return t, err == nil
}
