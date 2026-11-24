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

func TestShellJSON(t *testing.T) {
	shellRepo(t)
	out, err := runErr(t, "shell", "--json", "--name", "tab")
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

func TestShellPromptShowsTab(t *testing.T) {
	shellRepo(t)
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
	slotOf(t, rec.PaneID) // shown in the dashboard
}

// The new tab goes into the Workspace of the Agent selected in the sidebar,
// whatever directory the command runs in.
func TestShellPromptUsesSelectedWorkspace(t *testing.T) {
	root := shellRepo(t)
	if _, err := runErr(t, "shell", "--name", "first"); err != nil {
		t.Fatal(err)
	}
	first, _ := agent.Resolve("first")
	if err := dash.SetSelected(first.ID()); err != nil {
		t.Fatal(err)
	}
	os.Chdir(t.TempDir()) // not a repo
	if out, err := runErr(t, "shell", "--prompt"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	rec, err := agent.Resolve("shell")
	if err != nil || rec.Root != root {
		t.Fatalf("rec = %+v, err %v", rec, err)
	}
}

func TestShellRefusesWhenFull(t *testing.T) {
	fullLaptop(t)
	if _, err := runErr(t, "shell"); err == nil || !strings.Contains(err.Error(), "laptop is Full") {
		t.Fatalf("err = %v", err)
	}
	if out, err := runErr(t, "shell", "--force"); err != nil {
		t.Fatalf("%v\n%s", err, out)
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
