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
	args := dockerExecArgs("cid1", "/workspaces/w", "node", []string{"claude", "--settings", "s.json", "do it"}, login, map[string]string{"SIRB_BIN": "/b"})
	s := strings.Join(args, " ")
	if strings.Contains(s, "sk-x") {
		t.Fatalf("secret in argv: %q", args)
	}
	want := `docker exec -it -u node -w /workspaces/w -e ANTHROPIC_API_KEY -e SIRB_BIN cid1 sh -lc exec "$0" "$@" claude --settings s.json do it`
	if s != want {
		t.Fatalf("argv = %q", s)
	}
	if got := strings.Join(dockerExecArgs("c", "/w", "", []string{"x"}), " "); strings.Contains(got, "-u") {
		t.Fatalf("-u without a user: %q", got)
	}
}

func TestParseDevcontainerUp(t *testing.T) {
	out := "[1 ms] starting\n{\"outcome\":\"success\",\"containerId\":\"abc\",\"remoteUser\":\"node\",\"remoteWorkspaceFolder\":\"/workspaces/x\"}\n"
	r, err := parseUp(out)
	if err != nil || r.ContainerID != "abc" || r.RemoteWorkspaceFolder != "/workspaces/x" || r.RemoteUser != "node" {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := parseUp("nope"); err == nil {
		t.Fatal("want error")
	}
	_, err = parseUp(`{"outcome":"error","message":"boom","description":"bad image"}`)
	if err == nil || !strings.Contains(err.Error(), "boom") || !strings.Contains(err.Error(), "bad image") {
		t.Fatalf("err = %v", err)
	}
}

// devcontainer on PATH but no docker: the note, a normal run, Container false.
func TestDevcontainerPresentDockerMissingFallsBack(t *testing.T) {
	t.Setenv("SIRB_HELPER", "1") // dev containers are for Owned Machines only
	e := newEnv(t)
	writeFile(t, filepath.Join(e.root, ".devcontainer.json"), `{"image":"alpine"}`, 0o644)
	sh(t, e.root, "git", "add", ".")
	sh(t, e.root, "git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "dc")
	bin := filepath.Join(t.TempDir(), "dcbin")
	os.MkdirAll(bin, 0o755)
	writeFile(t, filepath.Join(bin, "devcontainer"), "#!/bin/sh\nexit 1\n", 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := exec.LookPath("docker"); err == nil {
		// Hide docker: a PATH of just the needed tools.
		nb := filepath.Join(t.TempDir(), "nobin")
		os.MkdirAll(nb, 0o755)
		for _, n := range []string{"tmux", "git", "sh", "env", "sleep", "cat"} {
			if p, err := exec.LookPath(n); err == nil {
				os.Symlink(p, filepath.Join(nb, n))
			}
		}
		os.Symlink(filepath.Join(filepath.Dir(mustLook(t, "claude")), "claude"), filepath.Join(nb, "claude"))
		os.Symlink(filepath.Join(bin, "devcontainer"), filepath.Join(nb, "devcontainer"))
		t.Setenv("PATH", nb)
	}
	r := e.start(t, "x")
	out := e.waitCapture(t, r, "TOKENLEN")
	if !strings.Contains(out, "devcontainer/docker is missing") {
		t.Fatalf("no note:\n%s", out)
	}
	if got, _ := Load(r.ID()); got.Container {
		t.Fatal("Container set")
	}
}

func TestDevcontainerMissingToolsFallsBack(t *testing.T) {
	t.Setenv("SIRB_HELPER", "1") // dev containers are for Owned Machines only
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
	t.Setenv("SIRB_HELPER", "1") // dev containers are for Owned Machines only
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

// On the laptop a .devcontainer is ignored: the Agent runs as without one,
// and the devcontainer CLI is never asked.
func TestDevcontainerIgnoredOnLaptop(t *testing.T) {
	e := newEnv(t)
	writeFile(t, filepath.Join(e.root, ".devcontainer.json"), `{"image":"alpine"}`, 0o644)
	sh(t, e.root, "git", "add", ".")
	sh(t, e.root, "git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "dc")
	bin := filepath.Join(t.TempDir(), "dcbin")
	os.MkdirAll(bin, 0o755)
	asked := filepath.Join(bin, "asked")
	writeFile(t, filepath.Join(bin, "devcontainer"), "#!/bin/sh\ntouch '"+asked+"'\nexit 1\n", 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	r := e.start(t, "x")
	out := e.waitCapture(t, r, "TOKENLEN")
	if strings.Contains(out, "dev container") {
		t.Fatalf("dev container note on the laptop:\n%s", out)
	}
	if _, err := os.Stat(asked); err == nil {
		t.Fatal("devcontainer was run on the laptop")
	}
	if got, _ := Load(r.ID()); got.Container {
		t.Fatal("Container set")
	}
}
