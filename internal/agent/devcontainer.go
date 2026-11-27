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
	"github.com/sirbhq/sirb/internal/config"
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
// It runs through a login shell (so ~/.local/bin is on PATH) as user, when set.
func dockerExecArgs(id, folder, user string, argv []string, envs ...map[string]string) []string {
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
	args := []string{"docker", "exec", "-it"}
	if user != "" {
		args = append(args, "-u", user)
	}
	args = append(args, "-w", folder)
	for _, n := range names {
		args = append(args, "-e", n)
	}
	args = append(args, id, "sh", "-lc", `exec "$0" "$@"`)
	return append(args, argv...)
}

// upResult is the JSON line `devcontainer up` prints.
type upResult struct {
	Outcome               string `json:"outcome"`
	Message               string `json:"message"`
	Description           string `json:"description"`
	ContainerID           string `json:"containerId"`
	RemoteUser            string `json:"remoteUser"`
	RemoteWorkspaceFolder string `json:"remoteWorkspaceFolder"`
}

// parseUp reads the result line of `devcontainer up`; an error outcome
// becomes an error carrying its message.
func parseUp(out string) (upResult, error) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		var r upResult
		if json.Unmarshal([]byte(strings.TrimSpace(lines[i])), &r) != nil || (r.Outcome == "" && r.ContainerID == "") {
			continue
		}
		if r.Outcome == "error" || r.ContainerID == "" || r.RemoteWorkspaceFolder == "" {
			return r, fmt.Errorf("devcontainer up failed: %s", strings.TrimSpace(r.Message+" "+r.Description))
		}
		return r, nil
	}
	return upResult{}, errors.New("devcontainer up printed no containerId")
}

// reposDir is what the container mounts so the Worktree's .git file
// resolves: the repo root locally, the bare repo's parent on a Machine.
func reposDir(rec Record) string {
	if OnHelper() {
		return filepath.Dir(rec.Root)
	}
	return rec.Root
}

// devcontainerUp starts the Worktree's dev container. The Agent's .d dir is
// mounted at the same path so the files Prepare wrote resolve inside.
func devcontainerUp(rec Record) (upResult, error) {
	d, ad := reposDir(rec), config.AgentDir(rec.Workspace, rec.Name)
	c := exec.Command("devcontainer", "up", "--workspace-folder", rec.Worktree,
		"--mount", fmt.Sprintf("type=bind,source=%s,target=%s", d, d),
		"--mount", fmt.Sprintf("type=bind,source=%s,target=%s", ad, ad))
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, os.Stderr
	runErr := c.Run()
	r, err := parseUp(out.String())
	if err != nil && runErr != nil && strings.Contains(err.Error(), "printed no") {
		err = fmt.Errorf("devcontainer up: %w", runErr)
	}
	return r, err
}

// userArgs is docker exec's -u for user, when set.
func userArgs(user string) []string {
	if user == "" {
		return nil
	}
	return []string{"-u", user}
}

// inContainer runs sh -lc script in the container as user, without the Login env.
func inContainer(up upResult, script string, folder bool) *exec.Cmd {
	args := append([]string{"exec"}, userArgs(up.RemoteUser)...)
	if folder {
		args = append(args, "-w", up.RemoteWorkspaceFolder)
	}
	return exec.Command("docker", append(args, up.ContainerID, "sh", "-lc", script)...)
}

// installInContainer installs ad's CLI in the container when missing.
func installInContainer(up upResult, ad adapter.Adapter) error {
	if inContainer(up, "command -v "+ad.Binary(), false).Run() == nil {
		return nil
	}
	cmd := ad.Install()
	if t := os.Getenv("SIRB_TEST_INSTALL"); t != "" {
		cmd = t
	}
	fmt.Printf("%s is not installed in the dev container; installing: %s\n", ad.Binary(), cmd)
	c := inContainer(up, cmd, false)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		return fmt.Errorf("could not install %s in the dev container (is curl or npm there?): %w", ad.Binary(), err)
	}
	return nil
}
