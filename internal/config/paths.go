package config

import (
	"os"
	"path/filepath"
)

// Home is sirb's data directory: $SIRB_HOME or ~/.sirb.
func Home() string {
	if h := os.Getenv("SIRB_HOME"); h != "" {
		return h
	}
	u, err := os.UserHomeDir()
	if err != nil {
		u = "."
	}
	return filepath.Join(u, ".sirb")
}

// WorktreeDir is where an Agent's Worktree lives.
func WorktreeDir(ws, agent string) string { return filepath.Join(Home(), "w", ws, agent) }

// RecordPath is the Agent's record file.
func RecordPath(ws, agent string) string {
	return filepath.Join(Home(), "agents", ws, agent+".json")
}

// AgentDir holds per-Agent generated files.
func AgentDir(ws, agent string) string {
	return filepath.Join(Home(), "agents", ws, agent+".d")
}
