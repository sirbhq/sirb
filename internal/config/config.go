package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

type Thresholds struct {
	Memory float64 `toml:"memory"`
	Disk   float64 `toml:"disk"`
	CPU    float64 `toml:"cpu"`
}

type HeadroomCfg struct {
	MemoryGB float64 `toml:"memory_gb"`
}

type Global struct {
	Full     Thresholds    `toml:"full"`
	Headroom HeadroomCfg   `toml:"headroom"`
	Machines []Machine     `toml:"machines"`
	Clouds   []Cloud       `toml:"clouds"`
	CloudCfg CloudSettings `toml:"cloud"`
	Sync     struct {
		MCP []string `toml:"mcp"`
	} `toml:"sync"`
}

type Workspace struct {
	Setup string `toml:"setup"`
	Sync  struct {
		ExtraFiles []string `toml:"extra_files"`
	} `toml:"sync"`
	Permissions struct {
		Allow []string `toml:"allow"`
	} `toml:"permissions"`
}

// GlobalPath is $XDG_CONFIG_HOME/sirb/config.toml, default ~/.config/sirb/config.toml.
func GlobalPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		u, err := os.UserHomeDir()
		if err != nil {
			u = "."
		}
		dir = filepath.Join(u, ".config")
	}
	return filepath.Join(dir, "sirb", "config.toml")
}

// decode reads path into v; a missing file is not an error. Unknown keys are.
func decode(path string, v any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	md, err := toml.Decode(string(data), v)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if u := md.Undecoded(); len(u) > 0 {
		keys := make([]string, len(u))
		for i, k := range u {
			keys[i] = k.String()
		}
		return fmt.Errorf("%s: unknown key(s): %s", path, strings.Join(keys, ", "))
	}
	return nil
}

// LoadGlobal returns the global config, or defaults if the file is missing.
func LoadGlobal() (Global, error) {
	g := Global{Full: Thresholds{80, 80, 80}, Headroom: HeadroomCfg{MemoryGB: 4},
		CloudCfg: CloudSettings{IdleMinutes: 15, BlockedHours: 2, DeleteAfterHours: 24}}
	err := decode(GlobalPath(), &g)
	return g, err
}

// LoadWorkspace reads root/.sirb.toml; a missing file gives a zero value.
func LoadWorkspace(root string) (Workspace, error) {
	var w Workspace
	err := decode(filepath.Join(root, ".sirb.toml"), &w)
	return w, err
}
