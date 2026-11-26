package helper

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/config"
)

const secret = "sk-test-SECRET123"

// helperVerb runs `sirb helper <args>` with stdin, as ssh would.
func helperVerb(t *testing.T, stdin any, args ...string) []byte {
	t.Helper()
	in, _ := json.Marshal(stdin)
	c := exec.Command(sirbBin, append([]string{"helper"}, args...)...)
	c.Stdin = bytes.NewReader(in)
	var stderr bytes.Buffer
	c.Stderr = &stderr
	out, err := c.Output()
	if err != nil {
		t.Fatalf("helper %v: %v\n%s", args, err, stderr.String())
	}
	return out
}

func TestRemoteLoginNeverOnDiskOrArgs(t *testing.T) {
	base := setup(t)
	tmp := filepath.Dir(config.Home())
	rhome := t.TempDir()
	t.Setenv("HOME", rhome)
	claude, err := exec.LookPath("claude")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claude, []byte("#!/bin/sh\necho \"len=$(printf %s \"$ANTHROPIC_API_KEY\" | wc -c | tr -d ' ')\"\nsleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	login := map[string]string{"ANTHROPIC_API_KEY": secret}

	var rec agent.Record
	out := helperVerb(t, StartReq{Workspace: "ws", Name: "a", CLI: "claude", Task: "t", Base: base, Login: login}, "start")
	if err := json.Unmarshal(out, &rec); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	h := newHelper(t)
	noLeak := func(pane string) {
		t.Helper()
		waitPane(t, h.Tmux, pane, "len=17")
		for _, dir := range []string{tmp, rhome} {
			out, err := exec.Command("grep", "-rl", "SECRET123", dir).CombinedOutput()
			if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 { // 1: no match
				t.Fatalf("grep %s: %v\n%s", dir, err, out)
			}
		}
		envs := []string{"-g"}
		sessions, _ := h.Tmux.Run("list-sessions", "-F", "#{session_name}")
		for _, s := range strings.Fields(sessions) {
			envs = append(envs, "-t="+s)
		}
		for _, e := range envs {
			got, err := h.Tmux.Run("show-environment", e)
			if err != nil || strings.Contains(got, "SECRET123") {
				t.Fatalf("tmux show-environment %s: %v\n%s", e, err, got)
			}
		}
		ps, err := exec.Command("ps", "-A", "-ww", "-o", "args").Output()
		if err != nil {
			t.Fatalf("ps: %v", err)
		}
		for _, l := range strings.Split(string(ps), "\n") {
			if strings.Contains(l, "SECRET123") {
				t.Fatalf("secret in a process's args: %s", l)
			}
		}
	}
	noLeak(rec.PaneID)

	if err := h.Stop(rec.ID()); err != nil {
		t.Fatal(err)
	}
	helperVerb(t, ResumeReq{Login: login}, "resume", rec.ID())
	r, _ := agent.Load(rec.ID())
	noLeak(r.PaneID)
}

// When the Agent never takes its login, start fails and leaves nothing.
func TestLoginNotTakenRollsBack(t *testing.T) {
	base := setup(t)
	old := loginTimeout
	t.Cleanup(func() { loginTimeout = old })
	loginTimeout = time.Nanosecond
	h := newHelper(t)
	_, err := h.Start(StartReq{Workspace: "ws", Name: "a", CLI: "claude", Task: "t", Base: base,
		Login: map[string]string{"ANTHROPIC_API_KEY": secret}})
	if err == nil {
		t.Fatal("start succeeded without its login being taken")
	}
	if _, err := agent.Load("ws/a"); err == nil {
		t.Fatal("record survived")
	}
	if hasSession(h.Tmux, "a_ws_a") {
		t.Fatal("session survived")
	}
	if _, err := os.Stat(config.WorktreeDir("ws", "a")); !os.IsNotExist(err) {
		t.Fatalf("Worktree survived: %v", err)
	}
}
