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
	old := newTmux
	newTmux = func() (*tmux.Client, error) { return tm, tm.Ensure() }
	t.Cleanup(func() { newTmux = old; tm.Run("kill-server") })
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
	if !strings.Contains(out, "note: x is still working; merging what it has committed so far") {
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
