package testenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// FakeSSH points SIRB_SSH at a script that runs the remote command locally in
// a temp "remote home". It returns that home.
func FakeSSH(t *testing.T) string {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "sr")
	if err != nil {
		t.Fatal(err)
	}
	sock := "sirb-remote-" + filepath.Base(home)
	script := `#!/bin/sh
while [ $# -gt 0 ]; do
  case "$1" in -o|-i) shift 2;; -t|-tt|--) shift;; *) break;; esac
done
shift
cd '` + home + `' || exit 1
exec env -u SIRB_HOME -u TMUX HOME='` + home + `' SIRB_TMUX_SOCKET='` + sock + `' sh -c "$*"
`
	bin := filepath.Join(home, "bin")
	os.MkdirAll(bin, 0o755)
	p := filepath.Join(bin, "ssh")
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SIRB_SSH", p)
	t.Cleanup(func() {
		exec.Command("tmux", "-L", sock, "kill-server").Run()
		os.RemoveAll(home)
	})
	return home
}
