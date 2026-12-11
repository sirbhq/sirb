//go:build cloud

package cloud_test

// Real-cloud smoke tests: they create one Cloud Machine at a real provider,
// so they cost money (under $0.05 per run) and need your account.
//
// !!! STOP ANY LIVE `sirb watch` USING THESE ACCOUNTS BEFORE RUNNING.
// !!! Cleanup DELETES EVERY NEW sirb INSTANCE IN THE ACCOUNT (any that
// !!! appeared during the run), not only the one this test made.
//
// Run one:
//
//	SIRB_REAL_HETZNER=<account> go test -tags cloud ./internal/cloud -run RealHetzner -v
//	SIRB_REAL_AWS=<profile>     go test -tags cloud ./internal/cloud -run RealAWS -v
//	SIRB_REAL_GCP=<project>     go test -tags cloud ./internal/cloud -run RealGCP -v
//
// <account> is a Hetzner account saved with `sirb cloud add hetzner` (its
// token is read from your keychain). sirb's own state goes to a scratch
// SIRB_HOME and config, and its tmux socket is not yours.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/cloud"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/remote"
)

func TestRealHetzner(t *testing.T) {
	account := os.Getenv("SIRB_REAL_HETZNER")
	if account == "" {
		t.Skip("set SIRB_REAL_HETZNER=<account> to run against Hetzner")
	}
	realRun(t, config.Cloud{Name: account, Provider: "hetzner"})
}

func TestRealAWS(t *testing.T) {
	profile := os.Getenv("SIRB_REAL_AWS")
	if profile == "" {
		t.Skip("set SIRB_REAL_AWS=<profile> to run against AWS")
	}
	acct := config.Cloud{Name: "aws", Provider: "aws", Profile: profile}
	region, err := cloud.CheckAWS(context.Background(), acct)
	if err != nil || region == "" {
		t.Fatalf("aws profile %s: region %q, %v", profile, region, err)
	}
	acct.Region = region
	realRun(t, acct)
}

func TestRealGCP(t *testing.T) {
	project := os.Getenv("SIRB_REAL_GCP")
	if project == "" {
		t.Skip("set SIRB_REAL_GCP=<project> to run against Google Cloud")
	}
	acct := config.Cloud{Name: "gcp", Provider: "gcp", Project: project}
	info, err := cloud.CheckGCP(context.Background(), acct)
	if err != nil || info.Zone == "" {
		t.Fatalf("gcp project %s: zone %q, %v", project, info.Zone, err)
	}
	acct.Project, acct.Zone = info.Project, info.Zone
	realRun(t, acct)
}

// realRun is the smoke test for one cloud account.
func realRun(t *testing.T, acct config.Cloud) {
	home := t.TempDir()
	t.Setenv("SIRB_HOME", filepath.Join(home, "sirb"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "cfg"))
	t.Setenv("SIRB_TMUX_SOCKET", "sirb-real-test") // never the live socket
	// Idle after one minute, so the test waits minutes, not a quarter hour.
	cfg := filepath.Join(home, "cfg", "sirb", "config.toml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("[cloud]\nidle_minutes = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.AddCloud(acct); err != nil {
		t.Fatal(err)
	}
	buildHelpers(t)

	p, err := cloud.For(acct)
	if err != nil {
		t.Fatal(err)
	}
	// Instances that were there before are not ours to delete.
	before, err := p.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	had := map[string]bool{}
	for _, in := range before {
		had[in.ID] = true
	}
	// Whatever happens, whatever this test created is deleted, with a fresh
	// context (the test's may be over).
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		left, err := p.List(ctx)
		if err != nil {
			t.Errorf("cleanup: list: %v: look for instances labelled sirb in your console", err)
			return
		}
		for _, in := range left {
			if had[in.ID] {
				continue
			}
			if err := p.Delete(ctx, in.ID); err != nil {
				t.Errorf("cleanup: delete %s (%s): %v: delete it in your console", in.Name, in.ID, err)
			}
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	note := func(s string) { t.Log(s) }

	// 1. Create one Machine.
	m, err := agent.CreateCloud(ctx, acct, note)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("created %s (%s) at %s", m.Name, m.Instance, m.SSH)

	// 2. ssh works, the host key is the one sirb put on the server, the helper answers.
	if pub, ok := cloud.HostPub(m.Name); !ok || !strings.HasPrefix(pub, "ssh-ed25519 ") {
		t.Fatalf("host key not trusted: %q", pub)
	}
	// 3. Run a command on it like an Agent would, and 4. fetch the result.
	// ponytail: not an Agent. There is no shell adapter, so Start cannot run
	// `sh -c` as an Agent, and a real Agent CLI needs a Provider Login (and
	// spends model money). The Agent path (helper start, Checkpoint fetch)
	// stays covered by the fake-provider tests and the manual checklist.
	c := remote.Dial(m)
	out, err := c.Run(nil, "sh", "-c", "echo hi > f; sleep 2; cat f")
	if err != nil || strings.TrimSpace(out) != "hi" {
		t.Fatalf("command on %s: %q, %v", m.Name, out, err)
	}
	out, err = c.Run(nil, remote.HelperPath, "helper", "status")
	if err != nil {
		t.Fatalf("helper status: %v", err)
	}
	var st agent.RemoteStatus
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatalf("helper status %q: %v", out, err)
	}

	// 5. With no Agent running the Machine is Idle: AWS and GCP stop it,
	// Hetzner deletes it.
	want := cloud.Stopped
	if !p.Stops() {
		want = cloud.Gone
	}
	waitState(ctx, t, p, m.Instance, want, 10*time.Minute)

	// 6. Delete, and nothing of ours is left.
	if want == cloud.Stopped {
		// A stopped Machine starts again with the same host key.
		m, err = agent.StartCloud(ctx, m, note)
		if err != nil {
			t.Fatal(err)
		}
		if out, err := remote.Dial(m).Run(nil, "cat", "f"); err != nil || strings.TrimSpace(out) != "hi" {
			t.Fatalf("after start, f = %q, %v (the disk should have kept it)", out, err)
		}
	}
	if err := agent.DeleteCloud(ctx, m, note); err != nil {
		t.Fatal(err)
	}
	waitState(ctx, t, p, m.Instance, cloud.Gone, 5*time.Minute)
	left, err := p.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range left {
		if !had[in.ID] {
			t.Errorf("instance %s (%s) is still listed in state %s", in.Name, in.ID, in.State)
		}
	}
}

// waitState polls until instance id is in state want.
func waitState(ctx context.Context, t *testing.T, p cloud.Provider, id string, want cloud.State, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	var last cloud.State
	for time.Now().Before(deadline) {
		in, err := p.Get(ctx, id)
		if err == nil {
			last = in.State
			if last == want {
				return
			}
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(15 * time.Second):
		}
	}
	t.Fatalf("instance %s is %q after %s, want %q", id, last, within, want)
}

// buildHelpers puts Linux builds of this sirb where InstallHelper looks for
// a Machine of another OS, so a laptop that is not Linux can still install
// the Machine Helper.
//
// ponytail: on a Linux laptop of the same arch InstallHelper copies the test
// binary instead; run these tests from a Mac, or pass nothing and accept it.
func buildHelpers(t *testing.T) {
	t.Helper()
	bin := filepath.Join(config.Home(), "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		cmd := exec.Command("go", "build", "-o", filepath.Join(bin, fmt.Sprintf("sirb-linux-%s", arch)), "../../cmd/sirb")
		cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+arch, "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build the Linux %s helper: %v\n%s", arch, err, out)
		}
	}
}
