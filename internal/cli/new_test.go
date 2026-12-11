package cli

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/cloud"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/dash"
	"github.com/spf13/cobra"
	"github.com/zalando/go-keyring"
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

func TestNewPromptStartsWhenFull(t *testing.T) {
	fullLaptop(t)
	out, err := runIn(t, "claude\nfix it\n", "new", "--prompt")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "laptop is busy (memory ") || strings.Contains(out, "Start anyway") {
		t.Fatalf("want a warning, no question:\n%s", out)
	}
	if _, err := agent.Resolve("fix-it"); err != nil {
		t.Fatalf("agent not started: %v\n%s", err, out)
	}
}

func TestShellOnMachineRefused(t *testing.T) {
	isolate(t)
	_, err := runErr(t, "shell", "--on", "homebox")
	if err == nil || !strings.Contains(err.Error(), "shell tabs run on the laptop; use: sirb machine ssh homebox") {
		t.Fatalf("err = %v", err)
	}
}

// With a server, the popup asks where; the answer is --on.
func TestNewPromptAsksWhere(t *testing.T) {
	fullLaptop(t)
	if err := config.AddMachine(config.Machine{Name: "box1", SSH: "root@box1"}); err != nil {
		t.Fatal(err)
	}
	out, err := runIn(t, "claude\nfix it\nnope\n", "new", "--prompt")
	if err == nil || !strings.Contains(out, "where (laptop, box1) [auto]: ") || !strings.Contains(err.Error(), "sirb machine ls") {
		t.Fatalf("err = %v\n%s", err, out)
	}
}

// cloudLaptop is fullLaptop with a hetzner account (token in a mock keychain)
// whose fake API prices cx22 in nbg1 and refuses any create. It returns the
// API requests that would create something.
func cloudLaptop(t *testing.T, cloudTable string, terminal bool) *[]string {
	t.Helper()
	fullLaptop(t)
	if cloudTable != "" {
		f, _ := os.OpenFile(config.GlobalPath(), os.O_APPEND|os.O_WRONLY, 0o644)
		f.WriteString(cloudTable)
		f.Close()
	}
	t.Setenv("SIRB_KEYCHAIN_SERVICE", "sirb-cloud-test")
	keyring.MockInit()
	if err := cloud.SetToken("hetzner", "tok123"); err != nil {
		t.Fatal(err)
	}
	if err := config.AddCloud(config.Cloud{Name: "hetzner", Provider: "hetzner", Region: "nbg1", Type: "cx22"}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	spends := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/server_types" {
			fmt.Fprint(w, `{"server_types":[{"name":"cx22","cores":2,"memory":4,"cpu_type":"shared","architecture":"x86","prices":[{"location":"nbg1","price_hourly":{"gross":"0.00754"}}]}]}`)
			return
		}
		if r.Method == "GET" && r.URL.Path == "/servers" { // a List: reads, spends nothing
			fmt.Fprint(w, `{"servers":[]}`)
			return
		}
		mu.Lock()
		spends = append(spends, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.WriteHeader(500)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("SIRB_HETZNER_API", srv.URL)
	old := stdinTerminal
	stdinTerminal = func(*cobra.Command) bool { return terminal }
	t.Cleanup(func() { stdinTerminal = old })
	return &spends
}

const createPrompt = "Laptop and servers are busy. Create a Cloud Machine on hetzner (cx22, nbg1, about $0.0083/h)? [y/N] "

func TestNewAsksBeforeCreate(t *testing.T) {
	spends := cloudLaptop(t, "", true)
	out, err := runIn(t, "n\n", "new", "claude", "fix it")
	if err == nil || !strings.Contains(out, createPrompt) || len(*spends) != 0 {
		t.Fatalf("err %v, spends %v\n%s", err, *spends, out)
	}
	if _, err := agent.Resolve("fix-it"); err == nil {
		t.Fatal("agent started after a no")
	}
	g, _ := config.LoadGlobal()
	if len(g.Machines) != 0 {
		t.Fatalf("machines %+v", g.Machines)
	}
	// A yes goes on to create (the fake API refuses it).
	out, err = runIn(t, "y\n", "new", "claude", "fix it")
	if err == nil || !strings.Contains(err.Error(), "creating hetzner-1 failed") || len(*spends) == 0 {
		t.Fatalf("err %v, spends %v\n%s", err, *spends, out)
	}
}

func TestNoTerminalNoSpend(t *testing.T) {
	const msg = "no Machine has room; a Cloud Machine needs your yes (run sirb new in a terminal) or a [cloud] daily_limit_usd"
	for name, args := range map[string][]string{
		"no terminal": {"new", "claude", "fix it"},
		"json":        {"new", "--json", "claude", "fix it"},
	} {
		t.Run(name, func(t *testing.T) {
			spends := cloudLaptop(t, "", name == "json")
			out, err := runIn(t, "y\n", args...)
			if err == nil || !strings.Contains(err.Error(), msg) || strings.Contains(out, "Create a Cloud Machine") || len(*spends) != 0 {
				t.Fatalf("err %v, spends %v\n%s", err, *spends, out)
			}
		})
	}
}

// Within the daily limit sirb new creates without asking (here the fake API
// refuses the create).
func TestNewWithinLimitNoPrompt(t *testing.T) {
	spends := cloudLaptop(t, "\n[cloud]\ndaily_limit_usd = 2\n", true)
	out, err := runIn(t, "", "new", "claude", "fix it")
	if err == nil || !strings.Contains(err.Error(), "creating hetzner-1 failed") || strings.Contains(out, "Create a Cloud Machine") || len(*spends) == 0 {
		t.Fatalf("err %v, spends %v\n%s", err, *spends, out)
	}
}

func TestPerHour(t *testing.T) {
	if a, b := perHour(0.0083), perHour(0.0416); a != "$0.0083/h" || b != "$0.04/h" {
		t.Fatal(a, b)
	}
}
