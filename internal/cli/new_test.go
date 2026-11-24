package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/dash"
)

// fullLaptop makes every Full check true (memory threshold 0%), puts a fake
// claude on PATH, fakes the sirb the windows run, and returns a repo to work
// in (also the current directory).
func fullLaptop(t *testing.T) string {
	t.Helper()
	isolate(t)
	cfg := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "sirb")
	os.MkdirAll(cfg, 0o755)
	os.WriteFile(filepath.Join(cfg, "config.toml"), []byte("[full]\nmemory = 0\n"), 0o644)

	bin := t.TempDir()
	idle := filepath.Join(bin, "idle")
	os.WriteFile(idle, []byte("#!/bin/sh\nsleep 600\n"), 0o755)
	os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nsleep 600\n"), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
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

func runIn(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := Root()
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestNewPromptOffersForceWhenFull(t *testing.T) {
	fullLaptop(t)
	out, err := runIn(t, "claude\nfix it\ny\n\n", "new", "--prompt")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "laptop is Full (memory ") || !strings.Contains(out, "). Start anyway? [y/N] ") {
		t.Fatalf("no offer:\n%s", out)
	}
	if _, err := agent.Resolve("fix-it"); err != nil {
		t.Fatalf("agent not started: %v\n%s", err, out)
	}
}

func TestNewPromptFullDeclined(t *testing.T) {
	fullLaptop(t)
	out, err := runIn(t, "claude\nfix it\n\n\n", "new", "--prompt")
	if err == nil || err.Error() != "not started" {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if recs, _ := agent.List(); len(recs) != 0 {
		t.Fatalf("agents = %v", recs)
	}
}
