package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sirbhq/sirb/internal/cloud"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/zalando/go-keyring"
)

// cloudEnv isolates config and swaps in an in-memory keychain.
func cloudEnv(t *testing.T) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("SIRB_HOME", filepath.Join(tmp, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("SIRB_KEYCHAIN_SERVICE", "sirb-cloud-test")
	keyring.MockInit()
}

// fakeCLI points env at a shell script that answers the first rule ("match=out" or
// "match!=stderr" to fail) whose text is in its argv, and succeeds silently otherwise.
func fakeCLI(t *testing.T, env string, rules ...[3]string) {
	t.Helper()
	dir := t.TempDir()
	var sb strings.Builder
	sb.WriteString("#!/bin/sh\nargs=\"$*\"\n")
	for i, r := range rules { // r = {match, stdout, stderr}
		out, errf := filepath.Join(dir, fmt.Sprint("o", i)), filepath.Join(dir, fmt.Sprint("e", i))
		os.WriteFile(out, []byte(r[1]), 0o600)
		os.WriteFile(errf, []byte(r[2]), 0o600)
		code := 0
		if r[2] != "" {
			code = 1
		}
		fmt.Fprintf(&sb, "case \"$args\" in *%q*) cat %q; cat %q >&2; exit %d;; esac\n", r[0], out, errf, code)
	}
	bin := filepath.Join(dir, "fake")
	if err := os.WriteFile(bin, []byte(sb.String()), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(env, bin)
}

func runCloud(t *testing.T, stdin string, args ...string) (string, error) {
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

func hetznerAPI(t *testing.T, servers string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok123" {
			w.WriteHeader(401)
			return
		}
		fmt.Fprint(w, `{"servers":[`+servers+`]}`)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("SIRB_HETZNER_API", srv.URL)
}

const hServerJSON = `{"id":42,"name":"%s","status":"running","public_net":{"ipv4":{"ip":"1.2.3.4"}},"server_type":{"name":"cx22","architecture":"x86","prices":[{"location":"nbg1","price_hourly":{"gross":"0.0100"}}]},"datacenter":{"location":{"name":"nbg1"}},"labels":{"sirb":"%s"}}`

func TestCloudAddHetznerStoresToken(t *testing.T) {
	cloudEnv(t)
	hetznerAPI(t, "")
	out, err := runCloud(t, "tok123\n", "cloud", "add", "hetzner", "--location", "fsn1")
	if err != nil {
		t.Fatal(err, out)
	}
	if !strings.Contains(out, "https://console.hetzner.cloud/") || !strings.Contains(out, "named sirb") {
		t.Fatalf("no signup guidance: %s", out)
	}
	if tok, err := cloud.Token("hetzner"); err != nil || tok != "tok123" {
		t.Fatalf("keychain token %q, %v", tok, err)
	}
	g, _ := config.LoadGlobal()
	c, ok := config.FindCloud(g, "hetzner")
	if !ok || c.Provider != "hetzner" || c.Region != "fsn1" {
		t.Fatalf("cloud %+v", c)
	}
	b, _ := os.ReadFile(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "sirb", "config.toml"))
	if strings.Contains(string(b), "tok123") {
		t.Fatalf("token leaked into config:\n%s", b)
	}
}

func TestCloudAddHetznerBadToken(t *testing.T) {
	cloudEnv(t)
	hetznerAPI(t, "")
	if _, err := runCloud(t, "wrong\n", "cloud", "add", "hetzner"); err == nil {
		t.Fatal("bad token accepted")
	}
	if _, err := cloud.Token("hetzner"); err == nil {
		t.Fatal("bad token stored")
	}
	if g, _ := config.LoadGlobal(); len(g.Clouds) != 0 {
		t.Fatalf("cloud added: %+v", g.Clouds)
	}
}

func TestCloudAddReportsLogin(t *testing.T) {
	cloudEnv(t)
	fakeCLI(t, "SIRB_AWS", [3]string{"sts", "", "The SSO session associated with this profile has expired"})
	out, err := runCloud(t, "", "cloud", "add", "aws", "--profile", "dev")
	if err == nil || !strings.Contains(err.Error(), "aws sso login --profile dev") {
		t.Fatalf("err %v, out %s", err, out)
	}
	if g, _ := config.LoadGlobal(); len(g.Clouds) != 0 {
		t.Fatal("cloud added despite login failure")
	}
}

func TestCloudAddAWSDefaultsRegion(t *testing.T) {
	cloudEnv(t)
	fakeCLI(t, "SIRB_AWS", [3]string{"configure get region", "eu-west-1\n", ""}, [3]string{"sts", `{"Account":"1"}`, ""})
	if out, err := runCloud(t, "", "cloud", "add", "aws", "--profile", "dev"); err != nil {
		t.Fatal(err, out)
	}
	g, _ := config.LoadGlobal()
	c, _ := config.FindCloud(g, "aws")
	if c.Region != "eu-west-1" || c.Profile != "dev" {
		t.Fatalf("%+v", c)
	}
}

func TestCloudAddGCPWarnsFirewall(t *testing.T) {
	cloudEnv(t)
	fakeCLI(t, "SIRB_GCLOUD",
		[3]string{"firewall-rules", "", "ERROR: The resource 'projects/proj/global/firewalls/default-allow-ssh' was not found"},
		[3]string{"auth list", "me@x.com\n", ""},
		[3]string{"config get project", "proj\n", ""},
		[3]string{"config get compute/zone", "us-central1-a\n", ""})
	out, err := runCloud(t, "", "cloud", "add", "gcp")
	if err != nil {
		t.Fatal(err, out)
	}
	if !strings.Contains(out, "default-allow-ssh") {
		t.Fatalf("no firewall warning: %s", out)
	}
	g, _ := config.LoadGlobal()
	c, _ := config.FindCloud(g, "gcp")
	if c.Project != "proj" || c.Zone != "us-central1-a" {
		t.Fatalf("%+v", c)
	}
}

func TestCloudLsShowsOrphans(t *testing.T) {
	cloudEnv(t)
	hetznerAPI(t, fmt.Sprintf(hServerJSON, "box", "box")+","+strings.Replace(fmt.Sprintf(hServerJSON, "stray", "stray"), `"id":42`, `"id":43`, 1))
	if out, err := runCloud(t, "tok123\n", "cloud", "add", "hetzner"); err != nil {
		t.Fatal(err, out)
	}
	// a second account whose provider fails must not hide the first
	fakeCLI(t, "SIRB_AWS", [3]string{"sts", "", ""}, [3]string{"describe-instances", "", "boom"})
	if err := config.AddCloud(config.Cloud{Name: "aws", Provider: "aws", Profile: "dev", Region: "us-east-1"}); err != nil {
		t.Fatal(err)
	}
	if err := config.AddMachine(config.Machine{Name: "box", SSH: "sirb@1.2.3.4", Cloud: "hetzner", Instance: "42"}); err != nil {
		t.Fatal(err)
	}
	out, err := runCloud(t, "", "cloud", "ls")
	if err != nil {
		t.Fatal(err, out)
	}
	for _, want := range []string{"box", "running", "not in sirb's config: hetzner 43", "sirb cloud rm-instance hetzner 43", "aws", "boom"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "not in sirb's config: hetzner 42") {
		t.Errorf("configured machine flagged as orphan:\n%s", out)
	}
	js, _ := runCloud(t, "", "cloud", "ls", "--json")
	var got []struct {
		Name      string
		Error     string
		Instances []struct {
			ID      string
			Machine string
			Orphan  bool
		}
	}
	if err := json.Unmarshal([]byte(js), &got); err != nil || len(got) != 2 {
		t.Fatal(err, js)
	}
	if len(got[0].Instances) != 2 || got[0].Instances[0].Machine != "box" || !got[0].Instances[1].Orphan || got[1].Error == "" {
		t.Fatalf("json: %s", js)
	}
}

func TestCloudRmRefusesWithMachines(t *testing.T) {
	cloudEnv(t)
	hetznerAPI(t, "")
	if out, err := runCloud(t, "tok123\n", "cloud", "add", "hetzner"); err != nil {
		t.Fatal(err, out)
	}
	config.AddMachine(config.Machine{Name: "box", SSH: "sirb@1.2.3.4", Cloud: "hetzner", Instance: "42"})
	_, err := runCloud(t, "", "cloud", "rm", "hetzner")
	if err == nil || !strings.Contains(err.Error(), "box still runs on it") {
		t.Fatalf("err %v", err)
	}
	if _, err := cloud.Token("hetzner"); err != nil {
		t.Fatal("token removed despite refusal")
	}
	config.RemoveMachine("box")
	if out, err := runCloud(t, "", "cloud", "rm", "hetzner"); err != nil {
		t.Fatal(err, out)
	}
	if _, err := cloud.Token("hetzner"); err == nil {
		t.Fatal("token kept after rm")
	}
}

func TestCloudRmInstanceGuards(t *testing.T) {
	cloudEnv(t)
	deleted := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			deleted = true
			fmt.Fprint(w, `{"action":{"id":1,"status":"success"}}`)
			return
		}
		fmt.Fprint(w, `{"servers":[`+fmt.Sprintf(hServerJSON, "box", "box")+`,`+strings.Replace(fmt.Sprintf(hServerJSON, "stray", "stray"), `"id":42`, `"id":43`, 1)+`]}`)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("SIRB_HETZNER_API", srv.URL)
	config.AddCloud(config.Cloud{Name: "hetzner", Provider: "hetzner"})
	cloud.SetToken("hetzner", "tok123")
	config.AddMachine(config.Machine{Name: "box", SSH: "sirb@1.2.3.4", Cloud: "hetzner", Instance: "42"})

	if _, err := runCloud(t, "", "cloud", "rm-instance", "hetzner", "43"); err == nil || deleted {
		t.Fatalf("deleted without confirmation: %v", err)
	}
	if _, err := runCloud(t, "", "cloud", "rm-instance", "hetzner", "42", "--yes"); err == nil || !strings.Contains(err.Error(), "machine rm") || deleted {
		t.Fatalf("configured instance not protected: %v", err)
	}
	if _, err := runCloud(t, "", "cloud", "rm-instance", "hetzner", "99", "--yes"); err == nil || deleted {
		t.Fatalf("unlabelled instance deletable: %v", err)
	}
	if out, err := runCloud(t, "", "cloud", "rm-instance", "hetzner", "43", "--yes"); err != nil || !deleted {
		t.Fatalf("orphan not deleted: %v %s", err, out)
	}
}
