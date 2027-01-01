package helper

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/config"
)

// newSecret is a fresh login value per run, so no other process on this
// machine (say, someone grepping for a fixed test value) can match it.
func newSecret(t *testing.T) string {
	t.Helper()
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "sk-test-" + hex.EncodeToString(b)
}

// helperVerb runs `sirb helper <args>` with stdin, as ssh would.
func helperVerb(t *testing.T, stdin any, args ...string) []byte {
	t.Helper()
	in, err := json.Marshal(stdin)
	if err != nil {
		t.Fatalf("marshal %v: %v", args, err)
	}
	c := exec.Command(sirbBin, append([]string{"helper"}, args...)...)
	c.Stdin = bytes.NewReader(in)
	var stderr bytes.Buffer
	c.Stderr = &stderr
	out, err := c.Output()
	if err != nil {
		t.Fatalf("helper %v: %v\nstdout: %s\nstderr: %s", args, err, out, stderr.String())
	}
	return out
}

func TestRemoteLoginNeverOnDiskOrArgs(t *testing.T) {
	base := setup(t)
	secret := newSecret(t)
	tmp := filepath.Dir(config.Home())
	rhome := t.TempDir()
	t.Setenv("HOME", rhome)
	claude, err := exec.LookPath("claude")
	if err != nil {
		t.Fatalf("fake claude: %v", err)
	}
	if err := os.WriteFile(claude, []byte("#!/bin/sh\necho \"len=$(printf %s \"$ANTHROPIC_API_KEY\" | wc -c | tr -d ' ')\"\nsleep 60\n"), 0o755); err != nil {
		t.Fatalf("write fake claude: %v", err)
	}
	wantLen := fmt.Sprintf("len=%d", len(secret))
	login := map[string]string{"ANTHROPIC_API_KEY": secret}

	var rec agent.Record
	out := helperVerb(t, StartReq{Workspace: "ws", Name: "a", CLI: "claude", Task: "t", Base: base, Login: login}, "start")
	if err := json.Unmarshal(out, &rec); err != nil {
		t.Fatalf("decode start output: %v: %s", err, out)
	}
	h := newHelper(t)
	noLeak := func(pane string) {
		t.Helper()
		waitPane(t, h.Tmux, pane, wantLen)
		for _, dir := range []string{tmp, rhome} {
			out, err := exec.Command("grep", "-rl", secret, dir).CombinedOutput()
			if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 { // 1: no match
				t.Fatalf("grep %s: %v\n%s", dir, err, out)
			}
		}
		envs := []string{"-g"}
		sessions, err := h.Tmux.Run("list-sessions", "-F", "#{session_name}")
		if err != nil {
			t.Fatalf("tmux list-sessions: %v\n%s", err, sessions)
		}
		for _, s := range strings.Fields(sessions) {
			envs = append(envs, "-t="+s)
		}
		for _, e := range envs {
			got, err := h.Tmux.Run("show-environment", e)
			if err != nil || strings.Contains(got, secret) {
				t.Fatalf("tmux show-environment %s: %v\n%s", e, err, got)
			}
		}
		ps, err := exec.Command("ps", "-A", "-ww", "-o", "args").CombinedOutput()
		if err != nil {
			t.Fatalf("ps: %v\n%s", err, ps)
		}
		for _, l := range strings.Split(string(ps), "\n") {
			if strings.Contains(l, secret) {
				t.Fatalf("secret in a process's args: %s", l)
			}
		}
	}
	noLeak(rec.PaneID)

	if err := h.Stop(rec.ID()); err != nil {
		t.Fatalf("stop %s: %v", rec.ID(), err)
	}
	helperVerb(t, ResumeReq{Login: login}, "resume", rec.ID())
	r, err := agent.Load(rec.ID())
	if err != nil {
		t.Fatalf("load after resume: %v", err)
	}
	noLeak(r.PaneID)
}

// When the Agent never takes its login, start fails and leaves nothing.
func TestLoginNotTakenRollsBack(t *testing.T) {
	base := setup(t)
	old := loginTimeout
	t.Cleanup(func() { loginTimeout = old })
	loginTimeout = time.Nanosecond
	h := newHelper(t)
	_, startErr := h.Start(StartReq{Workspace: "ws", Name: "a", CLI: "claude", Task: "t", Base: base,
		Login: map[string]string{"ANTHROPIC_API_KEY": newSecret(t)}})
	if startErr == nil {
		t.Fatal("start succeeded without its login being taken")
	}
	if r, err := agent.Load("ws/a"); err == nil {
		t.Fatalf("record survived (start said %v): %+v", startErr, r)
	}
	if hasSession(h.Tmux, "a_ws_a") {
		out, _ := h.Tmux.Run("list-sessions")
		t.Fatalf("session survived:\n%s", out)
	}
	if _, err := os.Stat(config.WorktreeDir("ws", "a")); !os.IsNotExist(err) {
		t.Fatalf("Worktree survived: %v", err)
	}
}

// A watch tick can mark a starting Agent Stopped while its pane still runs.
// Rm, which rolls back a failed start, must end that pane too.
func TestRmEndsLivePaneOfStoppedAgent(t *testing.T) {
	base := setup(t)
	h := newHelper(t)
	if _, err := h.Start(StartReq{Workspace: "ws", Name: "a", CLI: "claude", Task: "t", Base: base}); err != nil {
		t.Fatal(err)
	}
	if err := agent.Update("ws/a", func(r *agent.Record) { r.State = agent.Stopped }); err != nil {
		t.Fatal(err)
	}
	if err := h.Rm("ws/a"); err != nil {
		t.Fatal(err)
	}
	if hasSession(h.Tmux, "a_ws_a") {
		out, _ := h.Tmux.Run("list-sessions")
		t.Fatalf("session survived:\n%s", out)
	}
}

// A watch pass must never find the pane gone while the record still says the
// Agent runs: it would be marked vanished, and restore would resume it.
func TestStopMarksStoppedBeforeKillingPane(t *testing.T) {
	base := setup(t)
	h := newHelper(t)
	if _, err := h.Start(StartReq{Workspace: "ws", Name: "a", CLI: "claude", Task: "t", Base: base}); err != nil {
		t.Fatal(err)
	}
	real, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	// A tmux that keeps a copy of the record as it is when kill-pane runs.
	dir := t.TempDir()
	seen := filepath.Join(dir, "record")
	shim := fmt.Sprintf("#!/bin/sh\ncase \" $* \" in *\" kill-pane \"*) cp '%s' '%s';; esac\nexec '%s' \"$@\"\n",
		config.RecordPath("ws", "a"), seen, real)
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := h.Stop("ws/a"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(seen)
	if err != nil {
		t.Fatalf("no kill-pane: %v", err)
	}
	var r agent.Record
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	if r.State != agent.Stopped {
		t.Fatalf("State at kill-pane = %v, want stopped", r.State)
	}
}
