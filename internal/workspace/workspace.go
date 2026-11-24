// Package workspace detects the git repository sirb works in and registers it.
package workspace

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/sirbhq/sirb/internal/config"
)

// ErrNotGit is returned when the directory is not inside a git repository.
var ErrNotGit = errors.New("sirb needs a git repository here (run git init); plain folders come in a later version")

// Workspace is a registered git repository.
type Workspace struct{ Name, Root string }

func registryPath() string { return filepath.Join(config.Home(), "workspaces.json") }

func loadRegistry() (map[string]string, error) {
	reg := map[string]string{}
	data, err := os.ReadFile(registryPath())
	if errors.Is(err, os.ErrNotExist) {
		return reg, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &reg); err != nil {
		return nil, err
	}
	return reg, nil
}

func saveRegistry(reg map[string]string) error {
	data, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		return err
	}
	path := registryPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "workspaces-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Detect finds the git repository containing dir and registers it as a
// Workspace. Detecting the same Root again returns the same Name.
func Detect(dir string) (Workspace, error) {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return Workspace{}, ErrNotGit
	}
	root, err := filepath.EvalSymlinks(strings.TrimSpace(string(out)))
	if err != nil {
		return Workspace{}, err
	}
	reg, err := loadRegistry()
	if err != nil {
		return Workspace{}, err
	}
	for name, r := range reg {
		if r == root {
			return Workspace{Name: name, Root: root}, nil
		}
	}
	name := UniqueName(slug(filepath.Base(root), 0, "workspace"), func(n string) bool {
		_, ok := reg[n]
		return ok
	})
	reg[name] = root
	if err := saveRegistry(reg); err != nil {
		return Workspace{}, err
	}
	return Workspace{Name: name, Root: root}, nil
}
