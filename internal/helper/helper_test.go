package helper

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/testenv"
	"github.com/sirbhq/sirb/internal/tmux"
)

var sirbBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "sirb-bin-")
	if err != nil {
		panic(err)
	}
	sirbBin = filepath.Join(dir, "sirb")
	if out, err := exec.Command("go", "build", "-o", sirbBin, "../../cmd/sirb").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build sirb: %v\n%s", err, out)
		os.Exit(1)
	}
	code := testenv.Main(m)
	os.RemoveAll(dir)
	os.Exit(code)
}

func sh(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command(args[0], args[1:]...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// setup is a helper-side home: SIRB_HOME, its own tmux socket, a fake claude
// on PATH and the bare repo ~/.sirb/repos/ws.git holding one commit, whose
// SHA it returns.
func setup(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("SIRB_HOME", filepath.Join(tmp, "home"))
	t.Setenv("HOME", filepath.Join(tmp, "user")) // hooks never see the real home
	sock := fmt.Sprintf("sirb-helper-%d", rand.Int63())
	t.Setenv("SIRB_TMUX_SOCKET", sock)
	t.Cleanup(func() { exec.Command("tmux", "-L", sock, "kill-server").Run() })
	t.Setenv("SIRB_BIN", sirbBin)
	t.Setenv("SIRB_HELPER", "1")
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t"} {
		t.Setenv(k, v)
	}

	bin := filepath.Join(tmp, "bin")
	os.MkdirAll(bin, 0o755)
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\necho fake claude working\nsleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	src := filepath.Join(tmp, "src")
	os.MkdirAll(src, 0o755)
	sh(t, src, "git", "init", "-q", "-b", "main")
	sh(t, src, "git", "commit", "-q", "--allow-empty", "-m", "init")
	bare := filepath.Join(config.Home(), "repos", "ws.git")
	sh(t, tmp, "git", "init", "-q", "--bare", bare)
	sh(t, src, "git", "push", "-q", bare, "HEAD:refs/heads/main")
	return sh(t, src, "git", "rev-parse", "HEAD")
}

func newHelper(t *testing.T) *Helper {
	t.Helper()
	h, err := New()
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func waitPane(t *testing.T, tm *tmux.Client, pane, want string) {
	t.Helper()
	var got string
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if got, _ = tm.Capture(pane, 50); strings.Contains(got, want) {
			return
		}
	}
	t.Fatalf("pane %s never showed %q:\n%s", pane, want, got)
}

func hasSession(tm *tmux.Client, name string) bool {
	_, err := tm.Run("has-session", "-t", "="+name)
	return err == nil
}

func TestHelperStartRunsAgent(t *testing.T) {
	base := setup(t)
	req := StartReq{Workspace: "ws", Name: "a", CLI: "claude", Task: "do it", Branch: "sirb/a", Base: base}
	h := newHelper(t)
	rec, err := h.Start(req)
	if err != nil {
		t.Fatal(err)
	}
	tm := h.Tmux
	if !hasSession(tm, "a_ws_a") {
		t.Fatal("no session a_ws_a")
	}
	waitPane(t, tm, rec.PaneID, "fake claude working")
	if rec.Worktree != config.WorktreeDir("ws", "a") || rec.Machine != "" {
		t.Fatalf("record = %+v", rec)
	}
	if b := sh(t, rec.Worktree, "git", "rev-parse", "--abbrev-ref", "HEAD"); b != "sirb/a" {
		t.Fatalf("branch = %s", b)
	}
	st, err := h.Status()
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Agents) != 1 || st.Agents[0].ID != "ws/a" || st.Agents[0].State != agent.Working || st.Agents[0].Head != base {
		t.Fatalf("status = %+v", st)
	}
	if _, err := h.Start(req); err == nil {
		t.Fatal("a taken name was started again")
	}
}

func TestHelperStopResumeRm(t *testing.T) {
	base := setup(t)
	h := newHelper(t)
	rec, err := h.Start(StartReq{Workspace: "ws", Name: "a", CLI: "claude", Task: "do it", Branch: "sirb/a", Base: base})
	if err != nil {
		t.Fatal(err)
	}
	tm := h.Tmux
	waitPane(t, tm, rec.PaneID, "fake claude working")
	if err := h.Stop(rec.ID()); err != nil {
		t.Fatal(err)
	}
	if r, _ := agent.Load(rec.ID()); r.State != agent.Stopped {
		t.Fatalf("after stop: %s", r.State)
	}
	if err := h.Resume(rec.ID(), nil); err != nil {
		t.Fatal(err)
	}
	r, _ := agent.Load(rec.ID())
	if r.State != agent.Working || r.Worktree != rec.Worktree || !hasSession(tm, "a_ws_a") {
		t.Fatalf("after resume: %+v", r)
	}
	waitPane(t, tm, r.PaneID, "fake claude working")
	if err := h.Rm(rec.ID()); err != nil {
		t.Fatal(err)
	}
	if hasSession(tm, "a_ws_a") {
		t.Fatal("session survived rm")
	}
	if _, err := os.Stat(rec.Worktree); !os.IsNotExist(err) {
		t.Fatalf("Worktree survived rm: %v", err)
	}
	if exec.Command("git", "-C", rec.Root, "rev-parse", "--verify", "-q", "refs/heads/sirb/a").Run() == nil {
		t.Fatal("branch survived rm")
	}
	if _, err := agent.Load(rec.ID()); err == nil {
		t.Fatal("record survived rm")
	}
}

// Workspace my with Agent app-fix and Workspace my-app with Agent fix must
// get different sessions, side by side.
func TestHelperSessionsNeverCollide(t *testing.T) {
	base := setup(t)
	h := newHelper(t)
	for _, ws := range []string{"my", "my-app"} {
		sh(t, "/", "git", "clone", "-q", "--bare", Repo("ws"), Repo(ws))
	}
	recs := map[string]agent.Record{}
	for ws, name := range map[string]string{"my": "app-fix", "my-app": "fix"} {
		r, err := h.Start(StartReq{Workspace: ws, Name: name, CLI: "claude", Task: "t", Base: base})
		if err != nil {
			t.Fatal(err)
		}
		recs[ws] = r
	}
	for ws, r := range recs {
		waitPane(t, h.Tmux, r.PaneID, "fake claude working")
		s := agent.HelperSession(r)
		out, err := h.Tmux.Run("list-panes", "-s", "-t", "="+s, "-F", "#{pane_id} #{@sirb_agent}")
		if err != nil || strings.TrimSpace(out) != r.PaneID+" "+r.ID() {
			t.Fatalf("%s: session %s holds %q (%v)", ws, s, out, err)
		}
	}
}

func TestHelperConfHasNoPrefix(t *testing.T) {
	tmp := t.TempDir()
	tm := &tmux.Client{Socket: fmt.Sprintf("sirb-conf-%d", rand.Int63()), ConfPath: filepath.Join(tmp, "tmux.conf"), ConfText: tmux.HelperConf(sirbBin)}
	if err := tm.Ensure(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tm.Run("kill-server") })
	if out, err := tm.Run("list-keys", "-T", "prefix"); strings.TrimSpace(out) != "" || (err != nil && !strings.Contains(err.Error(), "doesn't exist")) {
		t.Fatalf("prefix table: %q %v", out, err)
	}
	if out, err := tm.Run("list-keys", "-T", "root", "WheelUpPane"); err != nil || !strings.Contains(out, "copy-mode -e") {
		t.Fatalf("WheelUpPane: %q %v", out, err)
	}
	if out, err := tm.Run("list-keys", "-T", "copy-mode", "q"); err != nil || strings.TrimSpace(out) == "" {
		t.Fatalf("copy-mode q: %q %v", out, err)
	}
	for opt, want := range map[string]string{"status": "off", "prefix": "None"} {
		if out, _ := tm.Run("show", "-gv", opt); strings.TrimSpace(out) != want {
			t.Fatalf("%s = %q", opt, out)
		}
	}
}

func TestHelperNoNotifications(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("SIRB_HOME", filepath.Join(tmp, "home"))
	marker := filepath.Join(tmp, "notified")
	bin := filepath.Join(tmp, "bin")
	os.MkdirAll(bin, 0o755)
	for _, n := range []string{"osascript", "notify-send"} {
		os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o755)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := agent.Save(agent.Record{Workspace: "ws", Name: "a", CLI: "claude", State: agent.Working}); err != nil {
		t.Fatal(err)
	}

	t.Setenv("SIRB_HELPER", "1")
	if err := agent.Hook("ws/a", "blocked"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the helper sent a desktop notification")
	}
	// Control: off the helper the same transition notifies.
	t.Setenv("SIRB_HELPER", "")
	agent.Hook("ws/a", "working")
	if err := agent.Hook("ws/a", "blocked"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("control: no notification off the helper")
	}
}

func TestHelperStartRefusesEscapingExtra(t *testing.T) {
	base := setup(t)
	h := newHelper(t)
	for _, k := range []string{"../x", "/abs", "a/../../x"} {
		_, err := h.Start(StartReq{Workspace: "ws", Name: "a", CLI: "claude", Task: "t", Base: base,
			Extra: map[string]agent.ExtraFile{k: {Data: []byte("x"), Mode: 0o600}}})
		if err == nil {
			t.Fatalf("key %q accepted", k)
		}
	}
	if _, err := os.Stat(filepath.Join(config.Home(), "w", "x")); err == nil {
		t.Fatal("file escaped the Worktree")
	}
}
