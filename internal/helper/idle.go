package helper

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/cloud"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/gitx"
	"github.com/sirbhq/sirb/internal/handoff"
)

// CloudInfo is ~/.sirb/cloud.json, written by the laptop when it creates a
// Cloud Machine. It is not secret; it marks this Machine as a Cloud Machine.
type CloudInfo struct {
	Machine      string `json:"machine"`
	Provider     string `json:"provider"` // hetzner | aws | gcp
	Instance     string `json:"instance"`
	IdleMinutes  int    `json:"idle_minutes"`
	BlockedHours int    `json:"blocked_hours"`
}

func cloudInfoPath() string { return filepath.Join(config.Home(), "cloud.json") }

// LoadCloudInfo reads ~/.sirb/cloud.json; ok is false when there is none
// (an Owned Machine).
func LoadCloudInfo() (info CloudInfo, ok bool, err error) {
	b, err := os.ReadFile(cloudInfoPath())
	if errors.Is(err, os.ErrNotExist) {
		return info, false, nil
	}
	if err != nil {
		return info, false, err
	}
	if err := json.Unmarshal(b, &info); err != nil {
		return info, false, fmt.Errorf("%s: %w", cloudInfoPath(), err)
	}
	return info, true, nil
}

// Idle stops (AWS, GCP) or deletes (Hetzner) this Cloud Machine once it has
// been Idle for IdleMinutes: no working Agent, and no blocked one newer than
// BlockedHours. Before either it saves every Agent's Checkpoint; a Hetzner
// server, which keeps nothing once deleted, also waits until the laptop has
// fetched (acked) every Checkpoint and saved conversation and the watch is
// armed with the token. The final decision is made under ~/.sirb/idle.lock,
// which `helper start` also holds while it creates an Agent, on a fresh list
// of Agents: a new one aborts it.
//
// The func fields are the outside world; tests replace them.
type Idle struct {
	Now   func() time.Time
	Since time.Time // the last time the Machine was seen busy (or the watch started)
	Cloud CloudInfo
	// Stop shuts the Machine down (Stops() providers).
	Stop func() error
	// Delete deletes this server at Hetzner with token.
	Delete func(token string) error
	// Checkpoint saves an Agent's Checkpoint ref (and conversation).
	Checkpoint func(agent.Record) error
	// Refs are the Agent's refs/sirb/checkpoints/<agent> and
	// refs/sirb/sessions/<agent>, "" when missing.
	Refs func(agent.Record) (checkpoint, session string)
	// Acked is what the laptop last said it fetched: the Checkpoint SHA and
	// the session SHA ("-" for none); "" when it never did.
	Acked func(id string) (checkpoint, session string)
	// Lock takes ~/.sirb/idle.lock; List re-reads every Agent under it.
	Lock func() (unlock func(), err error)
	List func() ([]agent.Record, error)
	Log  func(string)

	mu        sync.Mutex
	token     string
	idleSince *time.Time
	cpAt      time.Time            // last time every Checkpoint was saved
	done      bool                 // Stop or Delete succeeded
	tryAt     time.Time            // last Stop or Delete attempt
	lastErr   string               // logged once until it changes
	waitLog   map[string]time.Time // hourly "waiting" lines, by key
}

// checkpointEvery is how often an Idle Machine that is still up (waiting for
// the laptop) saves its Checkpoints again; retryEvery how often a failed Stop
// or Delete is tried again (Hetzner allows 3600 calls an hour).
const (
	checkpointEvery = time.Minute
	retryEvery      = time.Minute
)

// lockIdle takes ~/.sirb/idle.lock: the Idle decision and `helper start`
// never overlap, so a Machine never goes away under a new Agent.
func lockIdle() (unlock func(), err error) {
	if err := os.MkdirAll(config.Home(), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(config.Home(), "idle.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

// NewIdle is the Idle the Machine Helper's watch runs for info.
func NewIdle(info CloudInfo) *Idle {
	return &Idle{
		Now:   time.Now,
		Since: time.Now(),
		Cloud: info,
		Stop: func() error {
			out, err := exec.Command("sudo", "-n", "shutdown", "-h", "now").CombinedOutput()
			if err != nil {
				return fmt.Errorf("sudo -n shutdown -h now: %v: %s", err, strings.TrimSpace(string(out)))
			}
			return nil
		},
		Delete:     hetznerDelete(info),
		Checkpoint: agent.SaveCheckpoint,
		Refs:       agentRefs,
		Acked:      acked,
		Lock:       lockIdle,
		List:       agent.List,
		Log:        func(string) {},
	}
}

// hetznerDelete deletes info's server with an in-memory token: there is no
// keychain on the Machine.
func hetznerDelete(info CloudInfo) func(string) error {
	return func(token string) error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		return cloud.Hetzner(config.Cloud{Name: info.Machine, Provider: "hetzner"}, token).Delete(ctx, info.Instance)
	}
}

func agentRefs(r agent.Record) (checkpoint, session string) {
	cp, ss := "refs/sirb/checkpoints/"+r.Name, "refs/sirb/sessions/"+r.Name
	refs, err := gitx.Refs(r.Root, cp, ss)
	if err != nil {
		return "", ""
	}
	return refs[cp], refs[ss]
}

// Arm hands the watch the Hetzner token. It lives in this process only.
func (i *Idle) Arm(token string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.token = token
}

// Armed reports whether the watch holds a token.
func (i *Idle) Armed() bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.token != ""
}

// IdleSince is when the Machine became Idle, nil while it is busy.
func (i *Idle) IdleSince() *time.Time {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.idleSince
}

func (i *Idle) durations() (idle, blocked time.Duration) {
	idle, blocked = 15*time.Minute, 2*time.Hour
	if i.Cloud.IdleMinutes > 0 {
		idle = time.Duration(i.Cloud.IdleMinutes) * time.Minute
	}
	if i.Cloud.BlockedHours > 0 {
		blocked = time.Duration(i.Cloud.BlockedHours) * time.Hour
	}
	return idle, blocked
}

// idleStart is when agents made the Machine Idle, given it was last seen
// busy at from; busy when one still keeps it up at now.
func (i *Idle) idleStart(agents []agent.Record, from, now time.Time) (since time.Time, busy bool) {
	_, blockedFor := i.durations()
	since = from
	for _, a := range agents {
		switch a.State {
		case agent.Working:
			busy = true
		case agent.Blocked:
			until := a.UpdatedAt.Add(blockedFor)
			if until.After(now) {
				busy = true
			} else if until.After(since) {
				since = until
			}
		default:
			if a.UpdatedAt.After(since) {
				since = a.UpdatedAt
			}
		}
	}
	return since, busy
}

// Tick looks at agents (every Agent on this Machine) and stops or deletes
// the Machine once it has been Idle long enough and nothing can be lost.
func (i *Idle) Tick(agents []agent.Record) {
	now := i.Now()
	idleFor, _ := i.durations()
	since, busy := i.idleStart(agents, i.Since, now)
	i.mu.Lock()
	if busy {
		i.Since, i.idleSince, i.done, i.cpAt, i.tryAt = now, nil, false, time.Time{}, time.Time{}
		i.mu.Unlock()
		return
	}
	i.idleSince = &since
	token, done := i.token, i.done
	i.mu.Unlock()
	if done || now.Sub(since) < idleFor {
		return
	}
	if i.cpAt.IsZero() || now.Sub(i.cpAt) >= checkpointEvery {
		for _, a := range agents {
			if err := i.Checkpoint(a); err != nil {
				i.fail(fmt.Errorf("idle, but not stopping: %w", err))
				return
			}
		}
		i.cpAt = now
	}
	if i.Cloud.Provider == "hetzner" && !i.ready(agents, token, now) {
		return
	}
	if !i.tryAt.IsZero() && now.Sub(i.tryAt) < retryEvery {
		return
	}
	// The decision, on a fresh list under the lock `helper start` takes.
	unlock, err := i.Lock()
	if err != nil {
		i.fail(fmt.Errorf("idle, but not stopping: %w", err))
		return
	}
	defer unlock()
	fresh, err := i.List()
	if err != nil {
		i.fail(fmt.Errorf("idle, but not stopping: %w", err))
		return
	}
	// A resumed tab or an Agent that just finished is not busy, but its
	// fresh UpdatedAt restarts the Idle clock.
	if fs, busy := i.idleStart(fresh, since, now); busy || now.Sub(fs) < idleFor || !sameAgents(agents, fresh) {
		if !busy {
			i.mu.Lock()
			i.idleSince = &fs
			i.mu.Unlock()
		}
		i.Log("idle, but an Agent started meanwhile: staying up")
		return
	}
	i.tryAt = now
	switch i.Cloud.Provider {
	case "hetzner":
		if !i.ready(fresh, token, now) {
			return
		}
		if err := i.Delete(token); err != nil {
			i.fail(fmt.Errorf("idle, but deleting the server failed: %w", err))
			return
		}
		i.Log(fmt.Sprintf("idle for %s: deleted the server", now.Sub(since).Round(time.Minute)))
	case "aws", "gcp":
		if err := i.Stop(); err != nil {
			i.fail(fmt.Errorf("idle, but stopping failed: %w", err))
			return
		}
		i.Log(fmt.Sprintf("idle for %s: stopping", now.Sub(since).Round(time.Minute)))
	default:
		i.fail(fmt.Errorf("idle, but provider %q is unknown: staying up", i.Cloud.Provider))
		return
	}
	i.mu.Lock()
	i.done, i.lastErr = true, ""
	i.mu.Unlock()
}

// sameAgents reports whether a and b hold the same Agent IDs.
func sameAgents(a, b []agent.Record) bool {
	if len(a) != len(b) {
		return false
	}
	ids := map[string]bool{}
	for _, r := range a {
		ids[r.ID()] = true
	}
	for _, r := range b {
		if !ids[r.ID()] {
			return false
		}
	}
	return true
}

// ready reports whether a Hetzner server can be deleted: the watch is armed
// and the laptop has fetched every Agent's current Checkpoint and saved
// conversation. An Agent with no Checkpoint ref counts as not fetched,
// unless it has no Worktree (a plain tab: nothing to lose).
func (i *Idle) ready(agents []agent.Record, token string, now time.Time) bool {
	ok := true
	if token == "" {
		i.hourly("arm", now, "idle, but waiting for the laptop to arm the Machine Helper")
		ok = false
	}
	for _, a := range agents {
		if a.Worktree == "" {
			continue
		}
		cp, ss := i.Refs(a)
		if ss == "" {
			ss = "-"
		}
		if acp, ass := i.Acked(a.ID()); cp == "" || acp != cp || ass != ss {
			i.hourly("fetch "+a.ID(), now, "waiting for the laptop to fetch "+a.ID())
			ok = false
		}
	}
	return ok
}

func (i *Idle) hourly(key string, now time.Time, msg string) {
	if i.waitLog == nil {
		i.waitLog = map[string]time.Time{}
	}
	if last, ok := i.waitLog[key]; ok && now.Sub(last) < time.Hour {
		return
	}
	i.waitLog[key] = now
	i.Log(msg)
}

// fail logs err once; the next Tick tries again.
func (i *Idle) fail(err error) {
	if msg := err.Error(); msg != i.lastErr {
		i.lastErr = msg
		i.Log(msg)
	}
}

// --- acks ---

var shaRe = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

func ackPath(id string) string { return filepath.Join(config.Home(), "acked", filepath.FromSlash(id)) }

// Ack records that the laptop fetched the Agent's Checkpoint and its saved
// conversation (session "-" when the Agent has none), as
// "<checkpoint> <session>" in ~/.sirb/acked/<workspace>/<agent>.
func Ack(id, checkpoint, session string) error {
	if err := agent.ValidID(id); err != nil {
		return err
	}
	if !shaRe.MatchString(checkpoint) {
		return fmt.Errorf("%q is not a commit SHA", checkpoint)
	}
	if session != "-" && !shaRe.MatchString(session) {
		return fmt.Errorf("%q is not a commit SHA or -", session)
	}
	return writeAtomic(ackPath(id), []byte(checkpoint+" "+session+"\n"))
}

func acked(id string) (checkpoint, session string) {
	b, err := os.ReadFile(ackPath(id))
	if err != nil {
		return "", ""
	}
	f := strings.Fields(string(b))
	if len(f) != 2 {
		return "", ""
	}
	return f[0], f[1]
}

func writeAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path) // CreateTemp makes it 0600
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// --- arm ---

func armSock() string { return filepath.Join(config.Home(), "arm.sock") }

// maxToken bounds what one arm connection may send.
const maxToken = 4096

// ListenArm serves ~/.sirb/arm.sock (0600) until close is called: each
// connection from this uid sends one token, which Arm takes into memory, and
// gets "ok". The token never reaches a file, argv, env or tmux.
func (i *Idle) ListenArm() (close func(), err error) {
	path := armSock()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	os.Remove(path) // a dead watch's
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	go func() {
		for {
			c, err := l.AcceptUnix()
			if err != nil {
				return
			}
			i.serveArm(c)
		}
	}()
	return func() { l.Close() }, nil
}

func (i *Idle) serveArm(c *net.UnixConn) {
	defer c.Close()
	if !handoff.SameUID(c) {
		return
	}
	c.SetDeadline(time.Now().Add(10 * time.Second))
	b, err := io.ReadAll(io.LimitReader(c, maxToken+1))
	tok := strings.TrimSpace(string(b))
	switch {
	case err != nil:
		return
	case len(b) > maxToken || tok == "" || strings.ContainsAny(tok, " \t\r\n"):
		io.WriteString(c, "bad token\n")
		return
	}
	i.Arm(tok)
	io.WriteString(c, "ok\n")
}

// armWait is how long `sirb helper arm` waits for the watch to listen: right
// after setup it may not have read cloud.json yet.
var armWait = 30 * time.Second

// SendArm hands token to the running watch over ~/.sirb/arm.sock.
func SendArm(token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return errors.New("no token on stdin")
	}
	var c net.Conn
	var err error
	for deadline := time.Now().Add(armWait); ; time.Sleep(200 * time.Millisecond) {
		if c, err = net.DialTimeout("unix", armSock(), 5*time.Second); err == nil {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the Machine Helper's watch is not listening on %s: %w", armSock(), err)
		}
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(c, token+"\n"); err != nil {
		return err
	}
	c.(*net.UnixConn).CloseWrite()
	reply, err := bufio.NewReader(c).ReadString('\n')
	if strings.TrimSpace(reply) != "ok" {
		return fmt.Errorf("the watch refused the token (%q, %v)", strings.TrimSpace(reply), err)
	}
	return nil
}

// --- what `helper status` reports ---

// idleState is ~/.sirb/idle.json: what the watch's Idle knows, for `helper
// status`. Pid is the watch's, so a stale file (a dead or rebooted watch)
// reads as unarmed.
type idleState struct {
	Pid       int        `json:"pid"`
	Armed     bool       `json:"armed"`
	IdleSince *time.Time `json:"idle_since,omitempty"`
}

func idleStatePath() string { return filepath.Join(config.Home(), "idle.json") }

// readIdleState is the live watch's state; zero when there is none.
func readIdleState() idleState {
	var s idleState
	b, err := os.ReadFile(idleStatePath())
	if err != nil || json.Unmarshal(b, &s) != nil || s.Pid <= 0 {
		return idleState{}
	}
	if err := syscall.Kill(s.Pid, 0); err != nil && !errors.Is(err, syscall.EPERM) {
		return idleState{}
	}
	return s
}

// IdlePass returns one pass of the Machine Helper watch's Idle handling, run
// every second. It does nothing until ~/.sirb/cloud.json exists; then it
// arms the arm socket (Hetzner), ticks Idle over every Agent and publishes
// what `helper status` reports.
func IdlePass(log func(string)) func() error {
	var idle *Idle
	var last []byte
	return func() error {
		if idle == nil {
			info, ok, err := LoadCloudInfo()
			if err != nil || !ok {
				return err
			}
			i := NewIdle(info)
			i.Log = log
			if info.Provider == "hetzner" {
				if _, err := i.ListenArm(); err != nil {
					return fmt.Errorf("arm socket: %w", err)
				}
			}
			idle = i
		}
		recs, err := agent.List()
		if err != nil {
			return err
		}
		idle.Tick(recs)
		b, _ := json.Marshal(idleState{Pid: os.Getpid(), Armed: idle.Armed(), IdleSince: idle.IdleSince()})
		if string(b) == string(last) {
			return nil
		}
		if err := writeAtomic(idleStatePath(), b); err != nil {
			return err
		}
		last = b
		return nil
	}
}
