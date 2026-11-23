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
	// ConfText is written to ConfPath by Ensure when the file is missing.
	// Empty means Conf("").
	ConfText string
	// WatchCmd runs in window 0 of session `_sirb`. When empty, `_sirb` is not created.
	WatchCmd []string
}

// New returns a Client for the `sirb` socket, or ErrNoTmux.
func New() (*Client, error) {
	out, err := exec.Command("tmux", "-V").Output()
	if err != nil || !versionOK(string(out)) {
		return nil, ErrNoTmux
	}
	return &Client{Socket: "sirb", ConfPath: filepath.Join(config.Home(), "tmux.conf")}, nil
}

var verRe = regexp.MustCompile(`(\d+)\.(\d+)`)

// versionOK reports whether a `tmux -V` string is 3.3 or newer. Unparseable is OK.
func versionOK(s string) bool {
	m := verRe.FindStringSubmatch(s)
	if m == nil {
		return true
	}
	maj, _ := strconv.Atoi(m[1])
	min, _ := strconv.Atoi(m[2])
	return maj > 3 || (maj == 3 && min >= 3)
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
// window `_`) and, if WatchCmd is set, `_sirb`.
func (c *Client) Ensure() error {
	if _, err := os.Stat(c.ConfPath); os.IsNotExist(err) {
		text := c.ConfText
		if text == "" {
			text = Conf("")
		}
		if err := os.MkdirAll(filepath.Dir(c.ConfPath), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(c.ConfPath, []byte(text), 0o644); err != nil {
			return err
		}
	}
	if len(c.WatchCmd) > 0 && !c.hasSession("_sirb") {
		args := append([]string{"new-session", "-d", "-s", "_sirb", "--"}, c.WatchCmd...)
		if _, err := c.Run(args...); err != nil {
			return err
		}
	}
	if !c.hasSession("agents") {
		if _, err := c.Run("new-session", "-d", "-s", "agents", "-n", "_", "--",
			"sh", "-c", "while :; do sleep 3600; done"); err != nil {
			return err
		}
	}
	return nil
}

// NewWindow starts cmd in a new detached window of session and returns its pane id.
// env holds non-secret values only (they are visible in the tmux command line).
func (c *Client) NewWindow(session, name, dir string, cmd []string, env map[string]string) (string, error) {
	args := []string{"new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=" + session + ":", "-n", name, "-c", dir}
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

// PaneAlive is false when the pane is gone or its command has exited.
func (c *Client) PaneAlive(paneID string) bool {
	out, err := c.Run("display", "-p", "-t", paneID, "#{pane_dead}")
	return err == nil && strings.TrimSpace(out) == "0"
}

// PaneInfo is what Panes reports about one pane.
type PaneInfo struct {
	Dead  bool
	Agent string // the @sirb_agent option, "" when unset
}

// Panes lists every pane on the server by pane id. A server that is not
// running has no panes: that is an empty map, not an error. Other failures
// are errors.
func (c *Client) Panes() (map[string]PaneInfo, error) {
	out, err := c.Run("list-panes", "-a", "-F", "#{pane_id} #{pane_dead} #{@sirb_agent}")
	if err != nil {
		if serverAbsent(err) {
			return map[string]PaneInfo{}, nil
		}
		return nil, err
	}
	panes := map[string]PaneInfo{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.SplitN(line, " ", 3)
		if len(f) < 2 {
			continue
		}
		info := PaneInfo{Dead: f[1] != "0"}
		if len(f) == 3 {
			info.Agent = strings.TrimSpace(f[2])
		}
		panes[f[0]] = info
	}
	return panes, nil
}

// serverAbsent reports whether err says there is no tmux server on the
// socket: not started, gone, or its socket file missing.
func serverAbsent(err error) bool {
	m := err.Error()
	return strings.Contains(m, "no server running") ||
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
