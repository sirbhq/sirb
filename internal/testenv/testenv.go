// Package testenv makes a test binary hermetic: tmux servers, sirb's data
// and config live in a fresh temp dir, never in the user's ~/.sirb or on the
// real `sirb` tmux socket. Every package whose tests run tmux or spawn sirb
// calls Main from its TestMain.
package testenv

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Main sets the environment, runs the tests and cleans up. It returns the
// exit code for os.Exit: non-zero when the tests failed or when something
// started tmux on the default `sirb` socket. Tests may still override any
// variable it sets (t.Setenv).
func Main(m *testing.M) int {
	// Short and under /tmp: a tmux socket path must fit in sun_path.
	dir, err := os.MkdirTemp("/tmp", "st")
	if err != nil {
		fmt.Fprintf(os.Stderr, "testenv: %v\n", err)
		return 1
	}
	defer os.RemoveAll(dir)
	tag := fmt.Sprintf("sirb-test-%d", os.Getpid())
	for k, v := range map[string]string{
		"TMUX_TMPDIR":           dir,
		"SIRB_HOME":             filepath.Join(dir, "home"),
		"SIRB_TMUX_SOCKET":      tag,
		"XDG_CONFIG_HOME":       filepath.Join(dir, "cfg"),
		"SIRB_KEYCHAIN_SERVICE": tag,
		"CLAUDE_CONFIG_DIR":     filepath.Join(dir, "claude"),
	} {
		os.Setenv(k, v)
	}
	os.Unsetenv("TMUX")

	code := m.Run()

	sockDir := filepath.Join(dir, fmt.Sprintf("tmux-%d", os.Getuid()))
	if _, err := os.Stat(filepath.Join(sockDir, "sirb")); err == nil {
		fmt.Fprintf(os.Stderr, "testenv: a test started tmux on the default `sirb` socket (%s); tests must use their own socket\n", sockDir)
		code = 1
	}
	// Stop every server a test left running, the default one included, so no
	// tmux outlives its (deleted) socket.
	socks, _ := filepath.Glob(filepath.Join(sockDir, "*"))
	for _, s := range socks {
		exec.Command("tmux", "-S", s, "kill-server").Run()
	}
	return code
}
