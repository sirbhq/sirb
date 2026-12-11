package config

import (
	"os"
	"strings"
	"testing"
)

func TestCloudSettingsDefaults(t *testing.T) {
	writeCfg(t, "")
	g, err := LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if c := g.CloudCfg; c.IdleMinutes != 15 || c.BlockedHours != 2 || c.DeleteAfterHours != 24 || c.DailyLimitUSD != 0 {
		t.Fatalf("got %+v", c)
	}
}

func TestAddCloudKeepsComments(t *testing.T) {
	writeCfg(t, base)
	want := Cloud{Name: "hetzner", Provider: "hetzner", Region: "fsn1", Type: "cx22"}
	if err := AddCloud(want); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(GlobalPath())
	if !strings.Contains(string(b), "# my notes") {
		t.Fatalf("comment lost:\n%s", b)
	}
	g, err := LoadGlobal()
	if err != nil || len(g.Clouds) != 1 || g.Clouds[0] != want || g.Full.Memory != 70 {
		t.Fatalf("got %+v %v", g, err)
	}
	if c, ok := FindCloud(g, "hetzner"); !ok || c.Region != "fsn1" {
		t.Fatal("FindCloud")
	}
	for _, n := range []string{"laptop", "Bad Name", "hetzner"} {
		if err := AddCloud(Cloud{Name: n, Provider: "hetzner"}); err == nil {
			t.Errorf("%q: want error", n)
		}
	}
	if err := AddCloud(Cloud{Name: "x", Provider: "azure"}); err == nil {
		t.Error("unknown provider: want error")
	}
}

func TestCloudMachineRoundTrip(t *testing.T) {
	writeCfg(t, base)
	want := Machine{Name: "hetzner-1", SSH: "root@1.2.3.4", Cloud: "hetzner", Instance: "42", PriceUSD: 0.0083}
	if err := AddMachine(want); err != nil {
		t.Fatal(err)
	}
	g, err := LoadGlobal()
	if err != nil || len(g.Machines) != 1 || g.Machines[0] != want {
		t.Fatalf("got %+v %v", g.Machines, err)
	}
}

func TestSetMachineSSH(t *testing.T) {
	writeCfg(t, base)
	AddMachine(Machine{Name: "hetzner-1", SSH: "root@1.2.3.4", Cloud: "hetzner", Instance: "42"})
	AddMachine(Machine{Name: "other", SSH: "me@o", MaxAgents: 2})
	if err := SetMachineSSH("hetzner-1", "root@5.6.7.8"); err != nil {
		t.Fatal(err)
	}
	g, _ := LoadGlobal()
	if g.Machines[0].SSH != "root@5.6.7.8" || g.Machines[0].Instance != "42" || g.Machines[1] != (Machine{Name: "other", SSH: "me@o", MaxAgents: 2}) {
		t.Fatalf("got %+v", g.Machines)
	}
	if err := SetMachineSSH("nope", "x@y"); err == nil {
		t.Fatal("want error for unknown machine")
	}
}

func TestRemoveCloudRefusesWithMachines(t *testing.T) {
	writeCfg(t, base)
	AddCloud(Cloud{Name: "hetzner", Provider: "hetzner"})
	AddMachine(Machine{Name: "hetzner-1", SSH: "root@1.2.3.4", Cloud: "hetzner"})
	err := RemoveCloud("hetzner")
	if err == nil || !strings.Contains(err.Error(), "hetzner-1 still runs on it") {
		t.Fatalf("got %v", err)
	}
	RemoveMachine("hetzner-1")
	if err := RemoveCloud("hetzner"); err != nil {
		t.Fatal(err)
	}
	if g, _ := LoadGlobal(); len(g.Clouds) != 0 {
		t.Fatal("not removed")
	}
	if err := RemoveCloud("hetzner"); err == nil {
		t.Fatal("want error for unknown cloud")
	}
}
