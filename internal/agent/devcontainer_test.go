package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDevcontainerArgsHaveNoSecrets(t *testing.T) {
	login := map[string]string{"ANTHROPIC_API_KEY": "sk-x"}
	args := dockerExecArgs("cid1", "/workspaces/w", []string{"claude", "--settings", "s.json", "do it"}, login, map[string]string{"SIRB_BIN": "/b"})
	s := strings.Join(args, " ")
	if strings.Contains(s, "sk-x") {
		t.Fatalf("secret in argv: %q", args)
	}
	want := "docker exec -it -w /workspaces/w -e ANTHROPIC_API_KEY -e SIRB_BIN cid1 claude --settings s.json do it"
	if s != want {
		t.Fatalf("argv = %q", s)
	}
}

func TestParseDevcontainerUp(t *testing.T) {
	out := "[1 ms] starting\n{\"outcome\":\"success\",\"containerId\":\"abc\",\"remoteWorkspaceFolder\":\"/workspaces/x\"}\n"
	id, dir, err := parseUp(out)
	if err != nil || id != "abc" || dir != "/workspaces/x" {
		t.Fatalf("%q %q %v", id, dir, err)
	}
	if _, _, err := parseUp("nope"); err == nil {
		t.Fatal("want error")
	}
}

func TestDevcontainerMissingToolsFallsBack(t *testing.T) {
	e := newEnv(t)
	writeFile(t, filepath.Join(e.root, ".devcontainer.json"), `{"image":"alpine"}`, 0o644)
	sh(t, e.root, "git", "add", ".")
	sh(t, e.root, "git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "dc")
	// devcontainer is not on this PATH.
	if _, err := exec.LookPath("devcontainer"); err == nil {
		t.Setenv("PATH", filepath.Dir(mustLook(t, "claude"))+string(os.PathListSeparator)+filepath.Dir(mustLook(t, "tmux"))+string(os.PathListSeparator)+filepath.Dir(mustLook(t, "git"))+":/bin:/usr/bin")
		if _, err := exec.LookPath("devcontainer"); err == nil {
			t.Skip("devcontainer is in a system dir")
		}
	}
	r := e.start(t, "x")
	out := e.waitCapture(t, r, "TOKENLEN")
	if !strings.Contains(out, "dev container found but devcontainer/docker is missing; running on the Machine") {
		t.Fatalf("no note:\n%s", out)
	}
	if got, _ := Load(r.ID()); got.Container {
		t.Fatal("Container set on fallback")
	}
}

func TestDevcontainerEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("devcontainer"); err != nil {
		t.Skip("devcontainer CLI not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if exec.CommandContext(ctx, "docker", "info").Run() != nil {
		t.Skip("docker is not running")
	}
	e := newEnv(t)
	os.MkdirAll(filepath.Join(e.root, ".devcontainer"), 0o755)
	writeFile(t, filepath.Join(e.root, ".devcontainer", "devcontainer.json"), `{"image":"alpine"}`, 0o644)
	sh(t, e.root, "git", "add", ".")
	sh(t, e.root, "git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "dc")
	// The fake CLI is installed inside the container.
	t.Setenv("SIRB_TEST_INSTALL", "printf '#!/bin/sh\\nls /etc/alpine-release\\nsleep 60\\n' > /usr/local/bin/claude; chmod +x /usr/local/bin/claude")
	r := e.start(t, "x")
	e.waitCapture(t, r, "/etc/alpine-release")
	if got, _ := Load(r.ID()); !got.Container {
		t.Fatal("Container not saved")
	}
}
