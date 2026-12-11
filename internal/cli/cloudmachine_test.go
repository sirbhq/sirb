package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/cloud"
	"github.com/sirbhq/sirb/internal/config"
)

// The right-click menu on a Cloud Machine: a shell, Start when stopped,
// Delete now; nothing meant for Owned Machines.
func TestCloudMenuEntries(t *testing.T) {
	m := config.Machine{Name: "hetzner-1", SSH: "sirb@1.2.3.4", Cloud: "hetzner", Instance: "42"}
	running := strings.Join(machineMenu("/s", "", m, false, 0, 0, false), "\n")
	for _, w := range []string{"Open a shell on hetzner-1", "machine ssh hetzner-1", "Delete now", "machine rm --prompt hetzner-1"} {
		if !strings.Contains(running, w) {
			t.Errorf("cloud menu lacks %q:\n%s", w, running)
		}
	}
	for _, w := range []string{"Start", "Agent limit", "Remove", "machine limit"} {
		if strings.Contains(running, w) {
			t.Errorf("cloud menu has %q:\n%s", w, running)
		}
	}
	stopped := strings.Join(machineMenu("/s", "", m, true, 0, 0, false), "\n")
	if !strings.Contains(stopped, "Start") || !strings.Contains(stopped, "machine start --prompt hetzner-1") {
		t.Errorf("stopped cloud menu lacks Start:\n%s", stopped)
	}
	owned := strings.Join(machineMenu("/s", "", config.Machine{Name: "box1", SSH: "me@h"}, false, 0, 0, false), "\n")
	for _, w := range []string{"Agent limit", "Remove…", "machine rm --prompt box1"} {
		if !strings.Contains(owned, w) {
			t.Errorf("owned menu lacks %q:\n%s", w, owned)
		}
	}
	if strings.Contains(owned, "Delete now") || strings.Contains(owned, "Start") {
		t.Errorf("owned menu has cloud entries:\n%s", owned)
	}
}

// sirb machine rm on a Cloud Machine refuses while an Agent runs there and
// without --yes off a terminal; it asks, and deletes the server and the
// config entry on yes.
func TestMachineRmCloudDeletes(t *testing.T) {
	cloudEnv(t)
	deleted := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			deleted++
			fmt.Fprint(w, `{"action":{"id":1,"status":"success"}}`)
			return
		}
		fmt.Fprint(w, `{"server":`+fmt.Sprintf(hServerJSON, "hetzner-1", "hetzner-1")+`,"servers":[`+fmt.Sprintf(hServerJSON, "hetzner-1", "hetzner-1")+`]}`)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("SIRB_HETZNER_API", srv.URL)
	config.AddCloud(config.Cloud{Name: "hetzner", Provider: "hetzner"})
	cloud.SetToken("hetzner", "tok123")
	config.AddMachine(config.Machine{Name: "hetzner-1", SSH: "sirb@1.2.3.4", Cloud: "hetzner", Instance: "42", PriceUSD: 0.01})

	tab := agent.Record{Workspace: agent.Tabs, Name: "shell-1", CLI: agent.Shell, Machine: "hetzner-1", State: agent.Idle, PaneID: "%9"}
	agent.Save(tab)
	if _, err := runCloud(t, "", "machine", "rm", "hetzner-1", "--yes"); err == nil || !strings.Contains(err.Error(), "still runs shell-1") || deleted != 0 {
		t.Fatalf("deleted with a live tab: %v", err)
	}
	tab.State = agent.Stopped
	agent.Save(tab)
	if _, err := runCloud(t, "", "machine", "rm", "hetzner-1"); err == nil || !strings.Contains(err.Error(), "--yes") || deleted != 0 {
		t.Fatalf("deleted without asking: %v", err)
	}
	if out, err := runCloud(t, "n\n", "machine", "rm", "hetzner-1", "--prompt"); err != nil || !strings.Contains(out, "Delete hetzner-1 and its server? [y/N]") || deleted != 0 {
		t.Fatalf("no: %v %s", err, out)
	}
	if out, err := runCloud(t, "y\n", "machine", "rm", "hetzner-1", "--prompt"); err != nil || deleted != 1 {
		t.Fatalf("yes: %v %s", err, out)
	}
	g, _ := config.LoadGlobal()
	if _, ok := config.FindMachine(g, "hetzner-1"); ok {
		t.Fatal("still in config")
	}
	if s, _, _ := cloud.Last("hetzner-1"); s != cloud.Gone {
		t.Fatalf("ledger %q", s)
	}
}

// Owned Machines' rm is unchanged: no server is touched, no --yes needed.
func TestMachineRmOwnedUnchanged(t *testing.T) {
	isolate(t)
	config.AddMachine(config.Machine{Name: "box1", SSH: "me@h"})
	if out, err := runErr(t, "machine", "rm", "box1"); err != nil || !strings.Contains(out, "removed machine box1") {
		t.Fatalf("%v %s", err, out)
	}
}

// The Fleet panel learns a Cloud Machine's price and when an Idle one stops
// from the caches the watcher writes; it asks no provider.
func TestMachineLoadsCloudRows(t *testing.T) {
	isolate(t)
	home := os.Getenv("SIRB_HOME")
	config.AddCloud(config.Cloud{Name: "aws", Provider: "aws"})
	config.AddCloud(config.Cloud{Name: "hetzner", Provider: "hetzner"})
	config.AddMachine(config.Machine{Name: "hetzner-1", SSH: "a@b", Cloud: "hetzner", Instance: "1", PriceUSD: 0.0083})
	config.AddMachine(config.Machine{Name: "aws-1", SSH: "a@c", Cloud: "aws", Instance: "i-1", PriceUSD: 0.04})
	config.AddMachine(config.Machine{Name: "hetzner-2", SSH: "a@d", Cloud: "hetzner", Instance: "2", PriceUSD: 0.01})
	now := time.Now()
	idle := func(d time.Duration) string {
		b, _ := now.Add(-d).MarshalText()
		return `,"idle_since":"` + string(b) + `"`
	}
	polled, _ := now.MarshalText()
	os.MkdirAll(filepath.Join(home, "machines"), 0o755)
	for name, extra := range map[string]string{"hetzner-1": "", "aws-1": idle(9*time.Minute + 30*time.Second), "hetzner-2": idle(time.Minute)} {
		os.WriteFile(filepath.Join(home, "machines", name+".json"), []byte(`{"Machine":{"MemPct":31}`+extra+`,"polled_at":"`+string(polled)+`"}`), 0o644)
	}
	got := map[string]string{}
	for _, l := range machineLoads() {
		got[l.Name] = l.PerHour + "|" + l.Idle
	}
	want := map[string]string{"hetzner-1": "$0.0083/h|", "aws-1": "$0.04/h|idle · stops in 6 min", "hetzner-2": "$0.01/h|idle · deletes in 14 min"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q", k, got[k], v)
		}
	}
}
