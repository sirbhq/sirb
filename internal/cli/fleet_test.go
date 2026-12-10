package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/adapter"
	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/tmux"
)

// isolate points SIRB_HOME at a temp dir and the CLI at a private tmux socket.
func isolate(t *testing.T) *tmux.Client {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("SIRB_HOME", filepath.Join(tmp, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	tm := &tmux.Client{Socket: "sirb-clitest-" + filepath.Base(tmp), ConfPath: filepath.Join(tmp, "tmux.conf")}
	old, oldInstall := newTmux, cliInstall
	newTmux = func() (*tmux.Client, error) { return tm, tm.Ensure() }
	cliInstall = func(adapter.Adapter) string { return "true" } // never a real installer
	t.Cleanup(func() { newTmux, cliInstall = old, oldInstall; tm.Run("kill-server") })
	return tm
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func runErr(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := Root()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

// repoWithAgent makes a repo, a Worktree branch with one commit, and a record.
func repoWithAgent(t *testing.T, name string, state agent.State, files map[string]string) (agent.Record, string) {
	t.Helper()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	git(t, root, "init", "-q", "-b", "main")
	git(t, root, "commit", "-q", "--allow-empty", "-m", "init")
	base := git(t, root, "rev-parse", "HEAD")
	wt := filepath.Join(os.Getenv("SIRB_HOME"), "w", "ws", name)
	git(t, root, "worktree", "add", "-q", "-b", "sirb/"+name, wt, base)
	for f, c := range files {
		os.WriteFile(filepath.Join(wt, f), []byte(c), 0o644)
	}
	git(t, wt, "add", "-A")
	git(t, wt, "commit", "-q", "-m", "work")
	rec := agent.Record{Workspace: "ws", Name: name, CLI: "claude", Machine: "laptop", Root: root,
		Worktree: wt, Branch: "sirb/" + name, Base: base, State: state}
	if err := agent.Save(rec); err != nil {
		t.Fatal(err)
	}
	return rec, root
}

func TestLsJSONAndHuman(t *testing.T) {
	isolate(t)
	repoWithAgent(t, "x", agent.Idle, map[string]string{"a.txt": "1\n2\n"})

	var rows []map[string]any
	if err := json.Unmarshal([]byte(run(t, "ls", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0]["id"] != "ws/x" || rows[0]["agent"] != "x" || rows[0]["branch"] != "sirb/x" ||
		rows[0]["added"] != float64(2) || rows[0]["state"] != "idle" {
		t.Fatalf("rows = %v", rows)
	}
	human := run(t, "ls")
	if !strings.HasPrefix(human, "AGENT") || !strings.Contains(human, "sirb/x +2 −0") {
		t.Fatalf("human =\n%s", human)
	}
}

func TestMergeConflictMessage(t *testing.T) {
	isolate(t)
	rec, root := repoWithAgent(t, "x", agent.Idle, map[string]string{"a.txt": "agent\n"})
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("user\n"), 0o644)
	git(t, root, "add", "a.txt")
	git(t, root, "commit", "-q", "-m", "user")

	_, err := runErr(t, "merge", rec.Name)
	if err == nil || err.Error() != "conflict in a.txt; nothing was changed" {
		t.Fatalf("err = %v", err)
	}
}

func TestMergeNotesWorkingAgentAndSquash(t *testing.T) {
	isolate(t)
	rec, root := repoWithAgent(t, "x", agent.Working, map[string]string{"a.txt": "agent\n"})
	out, err := runErr(t, "merge", "--squash", rec.Name)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "note: x is still working; merging what it has done so far") {
		t.Fatalf("out = %q", out)
	}
	if msg := git(t, root, "log", "-1", "--format=%s"); msg != "sirb: sirb/x" {
		t.Fatalf("squash commit = %q", msg)
	}
	// --squash must not stick to the next call.
	rec2, root2 := repoWithAgent(t, "y", agent.Idle, map[string]string{"b.txt": "1\n"})
	if _, err := runErr(t, "merge", rec2.Name); err == nil {
		// bare name y is unique; plain merge keeps the commit message "work"
		if msg := git(t, root2, "log", "-1", "--format=%s"); msg != "work" {
			t.Fatalf("squash flag leaked: %q", msg)
		}
	} else {
		t.Fatal(err)
	}
}

func TestAttachArgs(t *testing.T) {
	tm := &tmux.Client{Socket: "sirb", ConfPath: "/h/tmux.conf"}
	want := []string{"-L", "sirb", "-f", "/h/tmux.conf", "select-window", "-t", "%7", ";", "select-pane", "-t", "%7", ";"}
	if got := attachArgs(tm, "%7", false); !reflect.DeepEqual(got, append(want, "attach-session", "-t", "=agents")) {
		t.Fatalf("outside = %v", got)
	}
	if got := attachArgs(tm, "%7", true); !reflect.DeepEqual(got, append(want, "switch-client", "-t", "=agents")) {
		t.Fatalf("inside = %v", got)
	}
}

func TestFleetJSON(t *testing.T) {
	isolate(t)
	repoWithAgent(t, "x", agent.Idle, map[string]string{"a.txt": "1\n"})
	var rows []map[string]any
	if err := json.Unmarshal([]byte(run(t, "fleet", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0]["machine"] != "laptop" || rows[0]["agents"] != float64(1) {
		t.Fatalf("rows = %v", rows)
	}
}

func TestDashSplitFlags(t *testing.T) {
	isolate(t)
	for _, args := range [][]string{{"dash", "split"}, {"dash", "split", "-h", "-v"}} {
		if _, err := runErr(t, args...); err == nil || !strings.Contains(err.Error(), "exactly one of -h and -v") {
			t.Fatalf("%v: err = %v", args, err)
		}
	}
}

func TestFleetJSONMachines(t *testing.T) {
	isolate(t)
	home := os.Getenv("SIRB_HOME")
	cfg := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "sirb")
	os.MkdirAll(cfg, 0o755)
	os.MkdirAll(filepath.Join(home, "machines"), 0o755)
	os.WriteFile(filepath.Join(cfg, "config.toml"), []byte("[[machines]]\nname = \"fresh\"\nssh = \"a@b\"\nmax_agents = 3\n\n[[machines]]\nname = \"stale\"\nssh = \"a@c\"\n"), 0o644)
	at := func(d time.Duration) string { return time.Now().Add(-d).UTC().Format(time.RFC3339Nano) }
	os.WriteFile(filepath.Join(home, "machines", "fresh.json"), []byte(`{"Machine":{"MemPct":90},"polled_at":"`+at(5*time.Second)+`"}`), 0o644)
	os.WriteFile(filepath.Join(home, "machines", "stale.json"), []byte(`{"Machine":{"MemPct":10},"polled_at":"`+at(5*time.Minute)+`"}`), 0o644)
	var rows []map[string]any
	if err := json.Unmarshal([]byte(run(t, "fleet", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0]["machine"] != "laptop" || rows[0]["reachable"] != true {
		t.Fatalf("rows = %v", rows)
	}
	if rows[1]["machine"] != "fresh" || rows[1]["reachable"] != true || rows[1]["max_agents"] != float64(3) || rows[1]["mem_pct"] != float64(90) || rows[1]["full"] != true {
		t.Fatalf("fresh = %v", rows[1])
	}
	if rows[2]["machine"] != "stale" || rows[2]["reachable"] != false {
		t.Fatalf("stale = %v", rows[2])
	}
}

func TestFleetJSONToday(t *testing.T) {
	isolate(t)
	cfg := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "sirb")
	os.MkdirAll(cfg, 0o755)
	read := func() map[string]any {
		var rows []map[string]any
		if err := json.Unmarshal([]byte(run(t, "fleet", "--json")), &rows); err != nil {
			t.Fatal(err)
		}
		return rows[0]
	}
	if _, ok := read()["today_usd"]; ok {
		t.Fatal("today_usd without a cloud account")
	}
	os.WriteFile(filepath.Join(cfg, "config.toml"), []byte("[[clouds]]\nname = \"hetzner\"\ntype = \"hetzner\"\n"), 0o644)
	if v, ok := read()["today_usd"]; !ok || v != float64(0) {
		t.Fatalf("today_usd = %v, %v; want 0", v, ok)
	}
}

// The Fleet panel shows a Cloud Machine's provider state as the watcher
// learned it (stopped), never "unreachable", and asks no provider itself.
func TestMachineLoadsCloudState(t *testing.T) {
	isolate(t)
	home := os.Getenv("SIRB_HOME")
	cfg := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "sirb")
	os.MkdirAll(cfg, 0o755)
	os.MkdirAll(filepath.Join(home, "machines"), 0o755)
	os.WriteFile(filepath.Join(cfg, "config.toml"), []byte("[[clouds]]\nname = \"aws\"\nprovider = \"aws\"\n\n[[machines]]\nname = \"aws-1\"\nssh = \"a@b\"\ncloud = \"aws\"\ninstance = \"i-1\"\n\n[[machines]]\nname = \"owned\"\nssh = \"a@c\"\n"), 0o644)
	os.WriteFile(filepath.Join(home, "machines", "aws-1.cloud.json"), []byte(`{"state":"stopped"}`), 0o644)
	os.WriteFile(filepath.Join(home, "machines", "owned.cloud.json"), []byte(`{"state":"stopped"}`), 0o644)
	ls := machineLoads()
	if len(ls) != 2 || ls[0].State != "stopped" || ls[0].Reachable || ls[1].State != "" {
		t.Fatalf("loads %+v", ls)
	}
}
