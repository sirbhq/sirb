// Package tmux drives sirb's own tmux server on a private socket.
package tmux

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/sirbhq/sirb/internal/config"
)

// ErrNoTmux is returned when tmux is missing or too old.
var ErrNoTmux = errors.New("sirb needs tmux 3.3 or newer: brew install tmux / apt install tmux")

// Client talks to one tmux server via `tmux -L Socket`.
type Client struct {
	Socket   string
	ConfPath string
	// ConfText is what Ensure keeps in ConfPath. Empty means Conf("").
	ConfText string
	// ConfIfMissing makes Ensure write ConfText only when ConfPath is
	// missing, never replacing an existing conf.
	ConfIfMissing bool
	// WatchCmd runs in window 0 of session `_sirb`. When empty, `_sirb` is not created.
	WatchCmd []string
}

// New returns a Client for the `sirb` socket, or ErrNoTmux. Its ConfText
// binds the dashboard keys to the running sirb. SIRB_TMUX_SOCKET overrides
// the socket name (for tests and trying sirb out beside a real setup).
func New() (*Client, error) {
	out, err := exec.Command("tmux", "-V").Output()
	if err != nil || !versionOK(string(out)) {
		return nil, ErrNoTmux
	}
	socket := os.Getenv("SIRB_TMUX_SOCKET")
	if socket == "" {
		socket = "sirb"
	}
	sirb := ""
	if p, err := os.Executable(); err == nil {
		if p, err = filepath.EvalSymlinks(p); err == nil {
			sirb = p
		}
	}
	return &Client{
		Socket: socket, ConfPath: filepath.Join(config.Home(), "tmux.conf"), ConfText: Conf(sirb),
		// The conf is shared by every sirb on this machine: a throwaway
		// binary (`go run`, a test build) must not rebind the user's keys to
		// itself.
		ConfIfMissing: sirb == "" || temporary(sirb),
	}, nil
}

// temporary reports whether a binary path is a throwaway build: under the
// temp dir or in a go-build directory.
func temporary(path string) bool {
	if strings.Contains(path, "go-build") {
		return true
	}
	tmp := filepath.Clean(os.TempDir())
	dirs := []string{tmp}
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		dirs = append(dirs, real) // macOS: /var/folders/... is /private/var/...
	}
	for _, dir := range dirs {
		if strings.HasPrefix(path, dir+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// Inside reports whether tmuxEnv (a process's $TMUX) names a client of this
// Client's server.
func (c *Client) Inside(tmuxEnv string) bool {
	sock, _, _ := strings.Cut(tmuxEnv, ",")
	return sock != "" && filepath.Base(sock) == c.Socket
}

var verRe = regexp.MustCompile(`(\d+)\.(\d+)`)

// versionOK reports whether a `tmux -V` string is 3.3 or newer. Unparseable is OK.
func versionOK(s string) bool { return atLeast(s, 3, 3) }

// atLeast reports whether a `tmux -V` string is maj.min or newer. Unparseable is OK.
func atLeast(s string, maj, min int) bool {
	m := verRe.FindStringSubmatch(s)
	if m == nil {
		return true
	}
	a, _ := strconv.Atoi(m[1])
	b, _ := strconv.Atoi(m[2])
	return a > maj || (a == maj && b >= min)
}

// AtLeast reports whether the installed tmux is maj.min or newer.
func AtLeast(maj, min int) bool {
	out, err := exec.Command("tmux", "-V").Output()
	return err == nil && atLeast(string(out), maj, min)
}

// Run executes a tmux command on the client's socket and returns its stdout.
func (c *Client) Run(args ...string) (string, error) {
	full := append([]string{"-L", c.Socket, "-f", c.ConfPath}, args...)
	cmd := exec.Command("tmux", full...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return string(out), fmt.Errorf("tmux %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

func (c *Client) hasSession(name string) bool {
	_, err := c.Run("has-session", "-t", "="+name)
	return err == nil
}

// Ensure starts the server if needed, with sessions `agents` (placeholder
// window `_`) and, if WatchCmd is set, `_sirb`. A conf file that differs
// from ConfText is rewritten and sourced into a running server, so new key
// bindings reach existing users.
func (c *Client) Ensure() error {
	text := c.ConfText
	if text == "" {
		text = Conf("")
	}
	old, err := os.ReadFile(c.ConfPath)
	if err != nil || (string(old) != text && !c.ConfIfMissing) {
		if err := os.MkdirAll(filepath.Dir(c.ConfPath), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(c.ConfPath, []byte(text), 0o644); err != nil {
			return err
		}
		if _, err := c.Run("list-sessions"); err == nil {
			if _, err := c.Run("source-file", c.ConfPath); err != nil {
				return err
			}
		}
	}
	if len(c.WatchCmd) > 0 && !c.hasSession("_sirb") {
		args := append([]string{"new-session", "-d", "-s", "_sirb", "--"}, c.WatchCmd...)
		if _, err := c.Run(args...); err != nil && !c.hasSession("_sirb") {
			return err
		}
	}
	// A second sirb starting at the same moment may win the race: fine.
	if !c.hasSession("agents") {
		if _, err := c.Run("new-session", "-d", "-s", "agents", "-n", "_", "--",
			"sh", "-c", "while :; do sleep 3600; done"); err != nil && !c.hasSession("agents") {
			return err
		}
	}
	return nil
}

// NewWindow starts cmd in a new detached window of session and returns its pane id.
// env holds non-secret values only (they are visible in the tmux command line).
func (c *Client) NewWindow(session, name, dir string, cmd []string, env map[string]string) (string, error) {
	return c.newPane([]string{"new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=" + session + ":", "-n", name, "-c", dir}, cmd, env)
}

// NewSession starts cmd as the only window of a new detached session and
// returns its pane id. env is as for NewWindow.
func (c *Client) NewSession(session, dir string, cmd []string, env map[string]string) (string, error) {
	return c.newPane([]string{"new-session", "-d", "-P", "-F", "#{pane_id}", "-s", session, "-c", dir}, cmd, env)
}

func (c *Client) newPane(args, cmd []string, env map[string]string) (string, error) {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "-e", k+"="+env[k])
	}
	args = append(args, "--")
	args = append(args, cmd...)
	out, err := c.Run(args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// PaneInfo is what Panes reports about one pane.
type PaneInfo struct {
	Dead  bool
	Agent string // the @sirb_agent option, "" when unset
	Title string // #{pane_title}: what the program in it set by OSC, else the hostname
}

// Panes lists every pane on the server by pane id. A server that is not
// running has no panes: that is an empty map, not an error. Other failures
// are errors.
func (c *Client) Panes() (map[string]PaneInfo, error) {
	// The title goes last: it may hold spaces, an Agent id never does.
	out, err := c.Run("list-panes", "-a", "-F", "#{pane_id} #{pane_dead} #{@sirb_agent} #{pane_title}")
	if err != nil {
		if serverAbsent(err) {
			return map[string]PaneInfo{}, nil
		}
		return nil, err
	}
	panes := map[string]PaneInfo{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.SplitN(line, " ", 4)
		if len(f) < 2 {
			continue
		}
		info := PaneInfo{Dead: f[1] != "0"}
		if len(f) >= 3 {
			info.Agent = strings.TrimSpace(f[2])
		}
		if len(f) == 4 {
			info.Title = f[3]
		}
		panes[f[0]] = info
	}
	return panes, nil
}

// serverAbsent reports whether err says there is no tmux server on the
// socket: not started, gone, shutting down, or its socket file missing.
func serverAbsent(err error) bool {
	m := err.Error()
	return strings.Contains(m, "no server running") ||
		strings.Contains(m, "server exited unexpectedly") ||
		strings.Contains(m, "error connecting to") ||
		strings.Contains(m, "No such file or directory")
}

// TagPane records which Agent owns a pane, in the pane option @sirb_agent.
// The option follows the pane through swap-pane. Pane ids restart on a new
// server, so the tag is what tells an Agent's pane from a reused id.
func (c *Client) TagPane(paneID, agentID string) error {
	_, err := c.Run("set-option", "-p", "-t", paneID, "@sirb_agent", agentID)
	return err
}

// PanePID returns the pid of the pane's process.
func (c *Client) PanePID(paneID string) (int, error) {
	out, err := c.Run("display", "-p", "-t", paneID, "#{pane_pid}")
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(out))
}

// PanePath returns the current directory of the pane's foreground process.
func (c *Client) PanePath(paneID string) (string, error) {
	out, err := c.Run("display", "-p", "-t", paneID, "#{pane_current_path}")
	return strings.TrimSpace(out), err
}

// Capture returns at most the last lines lines of the pane's history and
// screen, with trailing blank lines dropped first so an empty bottom of the
// screen doesn't use up the budget.
func (c *Client) Capture(paneID string, lines int) (string, error) {
	out, err := c.Run("capture-pane", "-p", "-t", paneID, "-S", "-"+strconv.Itoa(lines))
	if err != nil {
		return out, err
	}
	all := strings.Split(strings.TrimRight(out, "\n"), "\n")
	for len(all) > 0 && strings.TrimSpace(all[len(all)-1]) == "" {
		all = all[:len(all)-1]
	}
	if lines >= 0 && len(all) > lines {
		all = all[len(all)-lines:]
	}
	if len(all) == 0 {
		return "", nil
	}
	return strings.Join(all, "\n") + "\n", nil
}

// Kill removes the pane (and its window if it was the last pane).
func (c *Client) Kill(paneID string) error {
	_, err := c.Run("kill-pane", "-t", paneID)
	return err
}

// Swap exchanges two panes, which may live in different sessions.
func (c *Client) Swap(a, b string) error {
	_, err := c.Run("swap-pane", "-d", "-s", a, "-t", b)
	return err
}

// ClientBinary is the tmux binary to run for an interactive client (attach,
// switch-client). It is a hard link (or, across disks, a copy) of tmux named
// "sirb" in $SIRB_HOME/bin, so terminals that name a tab after the running
// program show "sirb", not "tmux". A symlink would not do: macOS names the
// process after the symlink's target. Any problem falls back to plain "tmux".
func ClientBinary() string {
	real, err := exec.LookPath("tmux")
	if err != nil {
		return "tmux"
	}
	if real, err = filepath.EvalSymlinks(real); err != nil {
		return "tmux"
	}
	link := filepath.Join(config.Home(), "bin", "sirb")
	ri, err := os.Stat(real)
	if err != nil {
		return "tmux"
	}
	// ponytail: a copy is matched by size only; a same-size tmux upgrade keeps the old copy.
	if li, err := os.Lstat(link); err == nil && li.Mode().IsRegular() && (os.SameFile(li, ri) || li.Size() == ri.Size()) {
		return link
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return "tmux"
	}
	tmp := link + ".tmp"
	_ = os.Remove(tmp)
	if os.Link(real, tmp) != nil && copyFile(real, tmp) != nil {
		_ = os.Remove(tmp)
		return "tmux"
	}
	if err := os.Rename(tmp, link); err != nil {
		_ = os.Remove(tmp)
		return "tmux"
	}
	return link
}

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o755)
}
