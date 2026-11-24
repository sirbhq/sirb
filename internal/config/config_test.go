package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const specExample = `setup = "mise install && pnpm install"

[sync]
extra_files = [".env.local"]          # opt-in, empty by default

[permissions]
allow = ["pnpm test", "pnpm lint", "git commit"]
`

func TestLoadWorkspaceSpecExample(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".sirb.toml"), []byte(specExample), 0o644); err != nil {
		t.Fatal(err)
	}
	ws, err := LoadWorkspace(root)
	if err != nil {
		t.Fatal(err)
	}
	if ws.Setup != "mise install && pnpm install" {
		t.Errorf("Setup = %q", ws.Setup)
	}
	if len(ws.Sync.ExtraFiles) != 1 || ws.Sync.ExtraFiles[0] != ".env.local" {
		t.Errorf("ExtraFiles = %v", ws.Sync.ExtraFiles)
	}
	want := []string{"pnpm test", "pnpm lint", "git commit"}
	if strings.Join(ws.Permissions.Allow, "|") != strings.Join(want, "|") {
		t.Errorf("Allow = %v", ws.Permissions.Allow)
	}
}

func TestLoadWorkspaceMissingAndUnknownKey(t *testing.T) {
	root := t.TempDir()
	ws, err := LoadWorkspace(root)
	if err != nil || ws.Setup != "" {
		t.Fatalf("missing file: %v %v", ws, err)
	}
	os.WriteFile(filepath.Join(root, ".sirb.toml"), []byte("setpu = \"x\"\n"), 0o644)
	if _, err := LoadWorkspace(root); err == nil || !strings.Contains(err.Error(), "setpu") {
		t.Fatalf("want error naming setpu, got %v", err)
	}
}

func TestGlobalDefaults(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	g, err := LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if g.Full != (Thresholds{80, 80, 80}) {
		t.Errorf("Full = %+v", g.Full)
	}
	if g.Headroom.MemoryGB != 4 {
		t.Errorf("Headroom = %+v", g.Headroom)
	}
}

func TestGlobalOverrideAndUnknownKey(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if GlobalPath() != filepath.Join(xdg, "sirb", "config.toml") {
		t.Fatalf("GlobalPath = %s", GlobalPath())
	}
	os.MkdirAll(filepath.Join(xdg, "sirb"), 0o755)
	os.WriteFile(GlobalPath(), []byte("[full]\nmemory = 90\n[headroom]\nmemory_gb = 8\n"), 0o644)
	g, err := LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if g.Full != (Thresholds{90, 80, 80}) || g.Headroom.MemoryGB != 8 {
		t.Errorf("got %+v", g)
	}
	os.WriteFile(GlobalPath(), []byte("[full]\nmemry = 90\n"), 0o644)
	if _, err := LoadGlobal(); err == nil || !strings.Contains(err.Error(), "memry") {
		t.Fatalf("want error naming memry, got %v", err)
	}
}

func TestHomeEnv(t *testing.T) {
	t.Setenv("SIRB_HOME", "/tmp/x-sirb")
	if Home() != "/tmp/x-sirb" {
		t.Errorf("Home = %s", Home())
	}
	if got := WorktreeDir("ws", "a"); got != "/tmp/x-sirb/w/ws/a" {
		t.Errorf("WorktreeDir = %s", got)
	}
	if got := RecordPath("ws", "a"); got != "/tmp/x-sirb/agents/ws/a.json" {
		t.Errorf("RecordPath = %s", got)
	}
	if got := AgentDir("ws", "a"); got != "/tmp/x-sirb/agents/ws/a.d" {
		t.Errorf("AgentDir = %s", got)
	}
}

// Without SIRB_HOME and a home directory, sirb must not fall back to the
// current directory.
func TestHomeUnknown(t *testing.T) {
	t.Setenv("SIRB_HOME", "")
	t.Setenv("HOME", "")
	wd, _ := os.Getwd()
	t.Cleanup(func() { os.Chdir(wd) })
	os.Chdir(t.TempDir())
	if err := CheckHome(); err == nil || err.Error() != "cannot determine home directory; set SIRB_HOME" {
		t.Fatalf("CheckHome = %v", err)
	}
	if err := os.MkdirAll(Home(), 0o700); err == nil {
		t.Fatalf("created %q", Home())
	}
	if _, err := os.Stat(".sirb"); err == nil {
		t.Fatal(".sirb created in the current directory")
	}
	t.Setenv("SIRB_HOME", "/x")
	if err := CheckHome(); err != nil || Home() != "/x" {
		t.Fatalf("with SIRB_HOME: %q, %v", Home(), err)
	}
}
