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
		return "", fmt.Errorf("machine %s: git %s: %v: %s", c.Name, args[0], err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// PushBase pushes base (by hash) to refs/sirb/base/<agent> in the Machine's bare repo.
func PushBase(c Conn, root, ws, agent, base string) error {
	if _, err := c.Run(nil, "git", "init", "--bare", "-q", RepoPath(ws)); err != nil {
		return err
	}
	_, err := c.git(root, "push", "-q", c.Target+":"+RepoPath(ws), "+"+base+":refs/sirb/base/"+agent)
	return err
}

// FetchResults fetches the Result Branch, Checkpoint and saved-session refs.
// Only the Result Branch is required.
func FetchResults(c Conn, root, ws, agent string) (time.Time, error) {
	url := c.Target + ":" + RepoPath(ws)
	for i, r := range []string{"refs/heads/sirb/" + agent, "refs/sirb/checkpoints/" + agent, "refs/sirb/sessions/" + agent} {
		_, err := c.git(root, "fetch", "-q", url, "+"+r+":"+r)
		if err != nil && (i == 0 || !strings.Contains(err.Error(), "couldn't find remote ref")) {
			return time.Time{}, err
		}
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
