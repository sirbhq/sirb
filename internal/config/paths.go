package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// ErrNoHome is returned when neither SIRB_HOME nor a home directory is known.
var ErrNoHome = errors.New("cannot determine home directory; set SIRB_HOME")

// noHome is what Home returns without a home directory: a path every file
// operation rejects (it starts with a NUL byte), so sirb never falls back to
// the current directory.
const noHome = "\x00sirb: no home directory"

// Home is sirb's data directory: $SIRB_HOME or ~/.sirb. Callers that can
// report errors check CheckHome first.
func Home() string {
	if h := os.Getenv("SIRB_HOME"); h != "" {
		return h
	}
	u, err := os.UserHomeDir()
	if err != nil {
		return noHome
	}
	return filepath.Join(u, ".sirb")
}

// CheckHome returns ErrNoHome when Home has nowhere to point.
func CheckHome() error {
	if strings.HasPrefix(Home(), noHome) {
		return ErrNoHome
	}
	return nil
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
