package config

import (
	"os"
	"strings"
	"testing"
)

func writeCfg(t *testing.T, s string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	os.MkdirAll(strings.TrimSuffix(GlobalPath(), "/config.toml"), 0o755)
	if err := os.WriteFile(GlobalPath(), []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

const base = "# my notes\n[full]\nmemory = 70\n"

func TestAddMachineKeepsComments(t *testing.T) {
	writeCfg(t, base)
	if err := AddMachine(Machine{"homebox", "me@h", 3}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(GlobalPath())
	if !strings.Contains(string(b), "# my notes") {
		t.Fatalf("comment lost:\n%s", b)
	}
	g, err := LoadGlobal()
	if err != nil || len(g.Machines) != 1 || g.Machines[0] != (Machine{"homebox", "me@h", 3}) {
		t.Fatalf("got %+v %v", g.Machines, err)
	}
	if g.Full.Memory != 70 {
		t.Fatalf("memory = %v", g.Full.Memory)
	}
	if m, ok := FindMachine(g, "homebox"); !ok || m.SSH != "me@h" {
		t.Fatal("FindMachine")
	}
}

func TestRemoveMachine(t *testing.T) {
	writeCfg(t, base)
	AddMachine(Machine{"a", "me@a", 0})
	AddMachine(Machine{"b", "me@b", 2})
	if err := RemoveMachine("a"); err != nil {
		t.Fatal(err)
	}
	g, err := LoadGlobal()
	if err != nil || len(g.Machines) != 1 || g.Machines[0].Name != "b" || g.Full.Memory != 70 {
		t.Fatalf("got %+v %v", g, err)
	}
	b, _ := os.ReadFile(GlobalPath())
	if !strings.Contains(string(b), "# my notes") {
		t.Fatal("comment lost")
	}
	if err := RemoveMachine("nope"); err == nil {
		t.Fatal("want error for unknown machine")
	}
}

func TestMachineNameRules(t *testing.T) {
	writeCfg(t, base)
	for _, n := range []string{"laptop", "Home Box", ""} {
		if err := AddMachine(Machine{n, "me@h", 0}); err == nil {
			t.Errorf("%q: want error", n)
		}
	}
	AddMachine(Machine{"a", "me@h", 0})
	if err := AddMachine(Machine{"a", "me@h", 0}); err == nil {
		t.Error("duplicate: want error")
	}
}
