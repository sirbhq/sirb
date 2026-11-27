package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sirbhq/sirb/internal/adapter"
)

// hasDevcontainerConfig reports whether the Worktree has a dev container config.
func hasDevcontainerConfig(worktree string) bool {
	for _, p := range []string{".devcontainer/devcontainer.json", ".devcontainer.json"} {
		if _, err := os.Stat(filepath.Join(worktree, p)); err == nil {
			return true
		}
	}
	return false
}

// devcontainer reports whether the Agent should run in the Worktree's dev
// container: it has a config and devcontainer and docker are on PATH.
func devcontainer(worktree string) bool {
	if !hasDevcontainerConfig(worktree) {
		return false
	}
	for _, b := range []string{"devcontainer", "docker"} {
		if _, err := exec.LookPath(b); err != nil {
			return false
		}
	}
	return true
}

// dockerExecArgs is the `docker exec` argv that runs argv in container id.
// Env goes by name only (-e NAME): docker takes the values from its own
// environment, so no secret is ever an argument.
func dockerExecArgs(id, folder string, argv []string, envs ...map[string]string) []string {
	seen := map[string]bool{}
	var names []string
	for _, m := range envs {
		for k := range m {
			if !seen[k] {
				seen[k] = true
				names = append(names, k)
			}
		}
	}
	sort.Strings(names)
	args := []string{"docker", "exec", "-it", "-w", folder}
	for _, n := range names {
		args = append(args, "-e", n)
	}
	args = append(args, id)
	return append(args, argv...)
}

// parseUp reads the container id and workspace folder from the JSON line
// `devcontainer up` prints.
func parseUp(out string) (id, folder string, err error) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		var r struct {
			ContainerID           string `json:"containerId"`
			RemoteWorkspaceFolder string `json:"remoteWorkspaceFolder"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(lines[i])), &r) == nil && r.ContainerID != "" && r.RemoteWorkspaceFolder != "" {
			return r.ContainerID, r.RemoteWorkspaceFolder, nil
		}
	}
	return "", "", errors.New("devcontainer up printed no containerId")
}

// reposDir is what the container mounts so the Worktree's .git file
// resolves: the repo root locally, the bare repo's parent on a Machine.
func reposDir(rec Record) string {
	if OnHelper() {
		return filepath.Dir(rec.Root)
	}
	return rec.Root
}

// devcontainerUp starts the Worktree's dev container.
func devcontainerUp(rec Record) (id, folder string, err error) {
	d := reposDir(rec)
	c := exec.Command("devcontainer", "up", "--workspace-folder", rec.Worktree,
		"--mount", fmt.Sprintf("type=bind,source=%s,target=%s", d, d))
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, os.Stderr
	if err := c.Run(); err != nil {
		return "", "", fmt.Errorf("devcontainer up: %w", err)
	}
	return parseUp(out.String())
}

// installInContainer installs ad's CLI in container id when missing, without
// the Provider Login env.
func installInContainer(id string, ad adapter.Adapter) error {
	if exec.Command("docker", "exec", id, "sh", "-c", "command -v "+ad.Binary()).Run() == nil {
		return nil
	}
	cmd := ad.Install()
	if t := os.Getenv("SIRB_TEST_INSTALL"); t != "" {
		cmd = t
	}
	fmt.Printf("%s is not installed in the dev container; installing: %s\n", ad.Binary(), cmd)
	c := exec.Command("docker", "exec", id, "sh", "-c", cmd)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	return c.Run()
}
