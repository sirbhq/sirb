package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/dash"
)

// shellRepo fakes the sirb the windows run (so a shell tab's pane just
// waits), and returns a git repo that is also the current directory.
func shellRepo(t *testing.T) string {
	t.Helper()
	isolate(t)
	// Never Full, whatever this machine's load.
	cfg := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "sirb")
	os.MkdirAll(cfg, 0o755)
	os.WriteFile(filepath.Join(cfg, "config.toml"), []byte("[full]\nmemory = 1000\ndisk = 1000\ncpu = 100000\n[headroom]\nmemory_gb = 0\n"), 0o644)
	idle := filepath.Join(t.TempDir(), "idle")
	if err := os.WriteFile(idle, []byte("#!/bin/sh\nsleep 600\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldSirb, oldDash := sirbBinary, dash.SirbBinary
	sirbBinary = func() (string, error) { return idle, nil }
	dash.SirbBinary = func() (string, error) { return idle, nil }
	t.Cleanup(func() { sirbBinary, dash.SirbBinary = oldSirb, oldDash })
	root, _ := filepath.EvalSymlinks(t.TempDir())
	git(t, root, "init", "-q", "-b", "main")
	git(t, root, "commit", "-q", "--allow-empty", "-m", "init")
	wd, _ := os.Getwd()
	os.Chdir(root)
	t.Cleanup(func() { os.Chdir(wd) })
	return root
}

// plainDir is shellRepo, then a fresh directory that is not a git repo as
// the current directory, which it returns.
func plainDir(t *testing.T, name string) string {
	t.Helper()
	shellRepo(t)
	dir := filepath.Join(t.TempDir(), name)
	os.MkdirAll(dir, 0o755)
	dir, _ = filepath.EvalSymlinks(dir)
	os.Chdir(dir)
	return dir
}

func TestShellOpensPlainTab(t *testing.T) {
	dir := plainDir(t, "blog")
	out, err := runErr(t, "shell", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var got struct{ Agent agent.Record }
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	a := got.Agent
	if a.ID() != "tabs/shell" || !a.Plain() || a.Dir != dir || a.Place != "blog" || a.Branch != "" || a.State != agent.Idle {
		t.Fatalf("agent = %+v", a)
	}
	if human := run(t, "shell"); !strings.Contains(human, "shell-2 opened in "+dir) {
		t.Fatalf("human = %q", human)
	}
}

func TestShellWorktreeJSON(t *testing.T) {
	shellRepo(t)
	out, err := runErr(t, "shell", "--worktree", "--json", "--name", "tab")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var got struct{ Agent agent.Record }
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got.Agent.Name != "tab" || got.Agent.CLI != agent.Shell || got.Agent.State != agent.Idle || got.Agent.Branch != "sirb/tab" {
		t.Fatalf("agent = %+v", got.Agent)
	}
}

// The bug the user hit: ctrl+b c from a dashboard started outside a git repo.
func TestShellPromptShowsTab(t *testing.T) {
	dir := plainDir(t, "notes")
	out, err := runErr(t, "shell", "--prompt")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.TrimSpace(out) != "" {
		t.Fatalf("run-shell shows any output in a pager; got:\n%s", out)
	}
	rec, err := agent.Resolve("shell")
	if err != nil {
		t.Fatal(err)
	}
	if !rec.Plain() || rec.Dir != dir {
		t.Fatalf("rec = %+v", rec)
	}
	slotOf(t, rec.PaneID) // shown in the dashboard
}

// ctrl+b c passes the dashboard pane's directory.
func TestShellPromptDir(t *testing.T) {
	plainDir(t, "here")
	there, _ := filepath.EvalSymlinks(t.TempDir())
	if out, err := runErr(t, "shell", "--prompt", "--dir", there); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if rec, err := agent.Resolve("shell"); err != nil || rec.Dir != there {
		t.Fatalf("rec = %+v, err %v", rec, err)
	}
}

// The new tab opens in the Workspace of the Agent selected in the sidebar,
// or in the selected tab's directory, whatever directory the command runs in.
func TestShellPromptUsesSelected(t *testing.T) {
	root := shellRepo(t)
	if _, err := runErr(t, "shell", "--worktree", "--name", "first"); err != nil {
		t.Fatal(err)
	}
	first, _ := agent.Resolve("first")
	if err := dash.SetSelected(first.ID()); err != nil {
		t.Fatal(err)
	}
	os.Chdir(t.TempDir()) // not a repo
	if out, err := runErr(t, "shell", "--prompt", "--name", "second"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	second, err := agent.Resolve("second")
	if err != nil || second.Dir != root || second.Place != first.Workspace || !second.Plain() {
		t.Fatalf("rec = %+v, err %v", second, err)
	}
	blog, _ := filepath.EvalSymlinks(t.TempDir())
	agent.Update(second.ID(), func(r *agent.Record) { r.Dir = blog })
	dash.SetSelected(second.ID())
	if out, err := runErr(t, "shell", "--prompt", "--name", "third"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if third, err := agent.Resolve("third"); err != nil || third.Dir != blog {
		t.Fatalf("rec = %+v, err %v", third, err)
	}
}

func TestShellRefusesWhenFull(t *testing.T) {
	fullLaptop(t)
	if _, err := runErr(t, "shell", "--worktree"); err == nil || !strings.Contains(err.Error(), "laptop is Full") {
		t.Fatalf("err = %v", err)
	}
	if out, err := runErr(t, "shell", "--worktree", "--force"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// A plain tab costs little: never refused.
	if out, err := runErr(t, "shell", "--name", "plain"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestPlainTabCommands(t *testing.T) {
	plainDir(t, "blog")
	if out, err := runErr(t, "shell", "--name", "t"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := "t is a plain tab: no Result Branch (use sirb new for an Agent with its own Worktree)"
	for _, args := range [][]string{{"diff", "t"}, {"merge", "t"}, {"merge", "--squash", "t"}} {
		if _, err := runErr(t, args...); err == nil || err.Error() != want {
			t.Errorf("%v: err = %v", args, err)
		}
	}
	ls := run(t, "ls")
	if !strings.Contains(ls, "blog") || strings.Contains(ls, "tabs") || strings.Contains(ls, "+0") {
		t.Fatalf("ls shows the Place and no branch:\n%s", ls)
	}
	run(t, "stop", "t")
	if out := run(t, "resume", "t"); !strings.Contains(out, "t resumed") {
		t.Fatalf("resume = %q", out)
	}
	if rec, _ := agent.Resolve("t"); rec.State != agent.Idle {
		t.Fatalf("after resume: %+v", rec)
	}
	if out := run(t, "rm", "t"); strings.TrimSpace(out) != "t removed" {
		t.Fatalf("rm = %q", out)
	}
	if _, err := agent.Resolve("t"); err == nil {
		t.Fatal("record still there")
	}
}

func TestLsShowsShellTabCLI(t *testing.T) {
	isolate(t)
	rec, _ := repoWithAgent(t, "tab", agent.Working, map[string]string{"a.txt": "a\n"})
	rec.CLI, rec.Detected = agent.Shell, "claude"
	if err := agent.Save(rec); err != nil {
		t.Fatal(err)
	}
	if out := run(t, "ls"); !strings.Contains(out, "shell→claude") {
		t.Fatalf("ls =\n%s", out)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(run(t, "ls", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	if rows[0]["cli"] != "shell" || rows[0]["detected"] != "claude" {
		t.Fatalf("rows = %v", rows)
	}
}

func TestLastCLISkipsShellTabs(t *testing.T) {
	isolate(t)
	t0 := time.Now()
	for i, r := range []agent.Record{
		{Workspace: "ws", Name: "a", CLI: "codex", CreatedAt: t0},
		{Workspace: "ws", Name: "b", CLI: agent.Shell, Detected: "claude", CreatedAt: t0.Add(time.Minute)},
	} {
		if err := agent.Save(r); err != nil {
			t.Fatal(i, err)
		}
	}
	if got := lastCLI(); got != "codex" {
		t.Fatalf("lastCLI = %s", got)
	}
}
