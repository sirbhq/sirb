package remote

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/sirbhq/sirb/internal/config"
)

// RepoPath is the bare repo for a Workspace, relative to the remote home.
func RepoPath(ws string) string { return ".sirb/repos/" + ws + ".git" }

func (c Conn) git(root string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_SSH_COMMAND="+c.GitSSH(), "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("machine %s: git %s: %v: %s", c.Name, args[0], err, Plain(strings.TrimSpace(string(out))))
	}
	return string(out), nil
}

// PushBase pushes base (by hash) to refs/sirb/base/<agent> in the Machine's bare repo.
func PushBase(c Conn, root, ws, agent, base string) error {
	if _, err := c.Run(nil, "git", "init", "--bare", "-q", RepoPath(ws)); err != nil {
		return err
	}
	_, err := c.git(root, "push", "-q", c.url(RepoPath(ws)), "+"+base+":refs/sirb/base/"+agent)
	return err
}

// FetchResults fetches the Result Branch, Checkpoint and saved-session refs.
// Only the Result Branch is required.
func FetchResults(c Conn, root, ws, agent string) (time.Time, error) {
	refs := results(agent)
	if err := c.fetch(root, ws, refs, refs); err != nil {
		return time.Time{}, err
	}
	now := time.Now()
	dir := config.AgentDir(ws, agent)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return time.Time{}, err
	}
	if err := os.WriteFile(filepath.Join(dir, "fetched"), []byte(now.Format(time.RFC3339)), 0o644); err != nil {
		return time.Time{}, err
	}
	return now, nil
}

// results are an Agent's Result Branch, Checkpoint and session refs.
func results(agent string) []string {
	return []string{"refs/heads/sirb/" + agent, "refs/sirb/checkpoints/" + agent, "refs/sirb/sessions/" + agent}
}

// fetch fetches each of src into dst. Only the first is required.
func (c Conn) fetch(root, ws string, src, dst []string) error {
	url := c.url(RepoPath(ws))
	for i, r := range src {
		_, err := c.git(root, "fetch", "-q", url, "+"+r+":"+dst[i])
		if err != nil && strings.Contains(err.Error(), "cannot lock ref") {
			// The follower fetched the same ref at the same moment: the
			// fetch is forced, so a second try wins.
			_, err = c.git(root, "fetch", "-q", url, "+"+r+":"+dst[i])
		}
		if err != nil && (i == 0 || !strings.Contains(err.Error(), "couldn't find remote ref")) {
			return err
		}
	}
	return nil
}

// AbandonedPrefix is where the laptop keeps an Abandoned copy's refs.
func AbandonedPrefix(agent, machine string) string {
	return "refs/sirb/abandoned/" + agent + "/" + machine + "/"
}

// FetchAbandoned fetches an Abandoned copy's Result Branch, Checkpoint and
// session into AbandonedPrefix + branch, checkpoint and session, never over
// the live refs.
func FetchAbandoned(c Conn, root, ws, agent string) error {
	p := AbandonedPrefix(agent, c.Name)
	return c.fetch(root, ws, results(agent), []string{p + "branch", p + "checkpoint", p + "session"})
}
