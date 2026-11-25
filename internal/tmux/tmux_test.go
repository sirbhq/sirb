package tmux

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestClient(t *testing.T) *Client {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	c := &Client{
		Socket:   fmt.Sprintf("sirb-test-%d", rand.Int63()),
		ConfPath: filepath.Join(t.TempDir(), "tmux.conf"),
	}
	t.Cleanup(func() { exec.Command("tmux", "-L", c.Socket, "kill-server").Run() })
	if err := c.Ensure(); err != nil {
		t.Fatal(err)
	}
	return c
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 50; i++ {
		if ok() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestMissingTmux(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := New(); err != ErrNoTmux {
		t.Fatalf("err = %v, want ErrNoTmux", err)
	}
}

func TestParseVersion(t *testing.T) {
	cases := map[string]bool{
		"tmux 3.8": true, "tmux 3.3a": true, "tmux next-3.4": true, "tmux 3.2": false,
		"tmux 2.9": false, "tmux 10.0": true, "garbage": true,
	}
	for in, want := range cases {
		if got := versionOK(in); got != want {
			t.Errorf("versionOK(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestEnsureSessions(t *testing.T) {
	c := newTestClient(t)
	c.WatchCmd = []string{"sh", "-c", "sleep 30"}
	if err := c.Ensure(); err != nil {
		t.Fatal(err)
	}
	out, err := c.Run("list-sessions", "-F", "#{session_name}")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "agents") || !strings.Contains(out, "_sirb") {
		t.Fatalf("sessions = %q", out)
	}
	if _, err := os.Stat(c.ConfPath); err != nil {
		t.Fatalf("conf not written: %v", err)
	}
}

func TestWindowLifecycle(t *testing.T) {
	c := newTestClient(t)
	pane, err := c.NewWindow("agents", "a1", t.TempDir(), []string{"sh", "-c", "echo hello $FOO; sleep 30"}, map[string]string{"FOO": "bar"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "output", func() bool {
		s, _ := c.Capture(pane, 50)
		return strings.Contains(s, "hello bar")
	})
	if !paneAlive(c, pane) {
		t.Fatal("pane should be alive")
	}
	if pid, err := c.PanePID(pane); err != nil || pid <= 0 {
		t.Fatalf("pid = %d, %v", pid, err)
	}
	if err := c.Kill(pane); err != nil {
		t.Fatal(err)
	}
	if paneAlive(c, pane) {
		t.Fatal("pane should be gone")
	}
}

func TestDeadPaneNotAlive(t *testing.T) {
	c := newTestClient(t)
	pane, err := c.NewWindow("agents", "d1", t.TempDir(), []string{"true"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "pane death", func() bool { return !paneAlive(c, pane) })
	if out, err := c.Run("display", "-p", "-t", pane, "#{pane_id}"); err != nil || strings.TrimSpace(out) != pane {
		t.Fatalf("pane should remain: %q %v", out, err)
	}
}

func TestSwap(t *testing.T) {
	c := newTestClient(t)
	if _, err := c.Run("new-session", "-d", "-s", "other", "sleep 30"); err != nil {
		t.Fatal(err)
	}
	a, _ := c.NewWindow("agents", "a", t.TempDir(), []string{"sleep", "30"}, nil)
	b, err := c.NewWindow("other", "b", t.TempDir(), []string{"sleep", "30"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	sess := func(p string) string {
		o, _ := c.Run("display", "-p", "-t", p, "#{session_name}")
		return strings.TrimSpace(o)
	}
	if sess(a) != "agents" || sess(b) != "other" {
		t.Fatal("bad setup")
	}
	if err := c.Swap(a, b); err != nil {
		t.Fatal(err)
	}
	if sess(a) != "other" || sess(b) != "agents" {
		t.Fatalf("after swap a=%s b=%s", sess(a), sess(b))
	}
}

func TestCaptureReturnsAtMostLastLines(t *testing.T) {
	c := newTestClient(t)
	pane, err := c.NewWindow("agents", "cap", t.TempDir(), []string{"sh", "-c", "seq 1 100; sleep 30"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "output", func() bool {
		s, _ := c.Capture(pane, 200)
		return strings.Contains(s, "100\n")
	})
	got, err := c.Capture(pane, 5)
	if err != nil {
		t.Fatal(err)
	}
	if want := "96\n97\n98\n99\n100\n"; got != want {
		t.Fatalf("Capture(5) = %q, want %q", got, want)
	}
}

func TestPanes(t *testing.T) {
	c := newTestClient(t)
	pane, err := c.NewWindow("agents", "ps", t.TempDir(), []string{"sleep", "30"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	dead, err := c.NewWindow("agents", "pd", t.TempDir(), []string{"true"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.TagPane(pane, "ws/a"); err != nil {
		t.Fatal(err)
	}
	// A title with spaces, as Agent CLIs set it by OSC.
	if _, err := c.Run("select-pane", "-t", pane, "-T", "✳ Fix the  login bug"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "pane death", func() bool {
		p, _ := c.Panes()
		return p[dead].Dead
	})
	p, err := c.Panes()
	if err != nil {
		t.Fatal(err)
	}
	if got := p[pane]; got.Dead || got.Agent != "ws/a" || got.Title != "✳ Fix the  login bug" {
		t.Fatalf("running pane = %+v", got)
	}
	if got := p[dead]; !got.Dead || got.Agent != "" {
		t.Fatalf("dead pane = %+v", got)
	}
	if err := c.Kill(pane); err != nil {
		t.Fatal(err)
	}
	if p, _ := c.Panes(); func() bool { _, ok := p[pane]; return ok }() {
		t.Fatal("killed pane still listed")
	}
}

func TestPanesServerAbsent(t *testing.T) {
	c := newTestClient(t)
	c.Run("kill-server")
	p, err := c.Panes()
	if err != nil || len(p) != 0 {
		t.Fatalf("panes = %v, err = %v", p, err)
	}
	other := &Client{Socket: c.Socket + "-never", ConfPath: c.ConfPath}
	if p, err := other.Panes(); err != nil || len(p) != 0 {
		t.Fatalf("never-started socket: %v %v", p, err)
	}
}

// paneAlive reports whether the pane exists and its command is running.
func paneAlive(c *Client, pane string) bool {
	p, err := c.Panes()
	info, ok := p[pane]
	return err == nil && ok && !info.Dead
}

func TestEnsureRewritesChangedConfAndSourcesIt(t *testing.T) {
	c := newTestClient(t) // server running with Conf("")
	c.ConfText = Conf("/opt/my sirb/sirb")
	if err := c.Ensure(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(c.ConfPath)
	if err != nil || string(b) != c.ConfText {
		t.Fatalf("conf not rewritten: %q %v", b, err)
	}
	out, err := c.Run("list-keys", "-T", "prefix", "n")
	if err != nil || !strings.Contains(out, "/opt/my sirb/sirb") {
		t.Fatalf("running server did not pick up the new conf: %q %v", out, err)
	}
}

func TestConfBindings(t *testing.T) {
	c := newTestClient(t)
	// As tmux prints them back: flags sorted, percentages quoted.
	want := map[string]string{
		"n": `display-popup -E -h 14 -w 72 "'sirb' new --prompt"`,
		"o": `display-popup -E -h "85%" -w "95%" "'sirb' overview"`,
		"d": `display-popup -E -h "85%" -w "95%" "'sirb' diff --selected"`,
		"m": `display-popup -E -h 10 -w 72 "'sirb' merge --selected --prompt"`,
		"v": `run-shell "'sirb' dash split -h"`,
		"-": `run-shell "'sirb' dash split -v"`,
		"c": `run-shell "'sirb' shell --prompt --dir=#{q:pane_current_path}"`,
		"w": `select-pane -t dash:0.0`,
		"q": `detach-client`,
	}
	for key, cmd := range want {
		out, err := c.Run("list-keys", "-T", "prefix", key)
		if err != nil || !strings.Contains(out, cmd) {
			t.Errorf("C-b %s = %q (%v), want %q", key, strings.TrimSpace(out), err, cmd)
		}
	}
}

func TestInside(t *testing.T) {
	c := &Client{Socket: "sirb"}
	if !c.Inside("/private/tmp/tmux-501/sirb,1234,0") || c.Inside("/tmp/tmux-501/default,1,0") || c.Inside("") {
		t.Fatal("Inside wrong")
	}
}

func TestTemporaryBinaryKeepsExistingConf(t *testing.T) {
	for path, want := range map[string]bool{
		filepath.Join(os.TempDir(), "x", "sirb"):        true,
		"/Users/me/Library/Caches/go-build/ab/exe/sirb": true,
		"/var/folders/xy/T/go-build123/b001/exe/sirb":   true,
		"/usr/local/bin/sirb":                           false,
		"/Users/me/repos/sirb/sirb":                     false,
	} {
		if got := temporary(path); got != want {
			t.Errorf("temporary(%s) = %v, want %v", path, got, want)
		}
	}

	// This test binary is temporary: New must not rewrite an existing conf.
	t.Setenv("SIRB_HOME", t.TempDir())
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	c.Socket = fmt.Sprintf("sirb-test-%d", rand.Int63())
	t.Cleanup(func() { c.Run("kill-server") })
	if err := os.WriteFile(c.ConfPath, []byte("set -g mouse on\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := c.Ensure(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(c.ConfPath); string(b) != "set -g mouse on\n" {
		t.Fatalf("conf rewritten by a temporary binary: %q", b)
	}
	os.Remove(c.ConfPath)
	if err := c.Ensure(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(c.ConfPath); string(b) != c.ConfText {
		t.Fatal("missing conf not written")
	}
}

func TestClientBinaryIsASirbLinkToTmux(t *testing.T) {
	t.Setenv("SIRB_HOME", t.TempDir())
	bin := ClientBinary()
	if filepath.Base(bin) != "sirb" {
		t.Fatalf("ClientBinary = %q, want a link named sirb", bin)
	}
	// macOS names a process after a symlink's target ("tmux"), so it must be a real file.
	if fi, err := os.Lstat(bin); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("%s is not a regular file: %v", bin, err)
	}
	out, err := exec.Command(bin, "-V").Output()
	if err != nil || !strings.HasPrefix(string(out), "tmux") {
		t.Fatalf("%s -V = %q, %v", bin, out, err)
	}
	if again := ClientBinary(); again != bin {
		t.Fatalf("second call = %q", again)
	}
}

func TestConfHidesStatusBar(t *testing.T) {
	c := newTestClient(t)
	if out, err := c.Run("show-options", "-gv", "status"); err != nil || strings.TrimSpace(out) != "off" {
		t.Fatalf("status = %q, %v", out, err)
	}
}

func TestConfShowsNoTmux(t *testing.T) {
	c := newTestClient(t)
	keys, err := c.Run("list-keys", "-T", "prefix")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(keys), "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || !strings.Contains("n o d m v - c w q", f[3]) {
			t.Errorf("a tmux default key is still bound: %s", line)
		}
	}
	root, _ := c.Run("list-keys", "-T", "root")
	for _, bad := range []string{"display-menu", "new-pane", "move-pane", "swap-window", "break-pane"} {
		if strings.Contains(root, bad) {
			t.Errorf("tmux's own %s is still on the mouse:\n%s", bad, root)
		}
	}
	if !strings.Contains(root, "WheelUpPane") || !strings.Contains(root, "MouseDown3Pane") {
		t.Errorf("scroll and right click must still reach the panes:\n%s", root)
	}
	for opt, want := range map[string]string{"message-style": "fg=default,bg=default", "mode-style": "reverse", "copy-mode-position-format": ""} {
		if out, err := c.Run("show-options", "-gv", opt); err != nil || strings.TrimSpace(out) != want {
			t.Errorf("%s = %q, %v; want %q", opt, out, err, want)
		}
	}
}
