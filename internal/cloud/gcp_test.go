package cloud

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/sirbhq/sirb/internal/config"
)

const gcpInst = `{"name":"sirb-a","status":"%s","machineType":"https://x/zones/z/machineTypes/e2-medium","labels":{"sirb":"sirb-a"},"networkInterfaces":[{"accessConfigs":[{"natIP":"34.1.2.3"}]}]}`

func gcpCloud() config.Cloud {
	return config.Cloud{Provider: "gcp", Project: "proj", Zone: "us-central1-a"}
}

func TestGCPCreateArgs(t *testing.T) {
	log := fakeCLI(t, "SIRB_GCLOUD", fakeRule{Match: "instances create", Out: "[" + strings.Replace(gcpInst, "%s", "PROVISIONING", 1) + "]"})
	p, err := For(gcpCloud())
	if err != nil {
		t.Fatal(err)
	}
	in, err := p.Create(context.Background(), CreateReq{Name: "sirb-a", UserData: "#cloud-config", PubKey: "ssh-ed25519 AAA"})
	if err != nil {
		t.Fatal(err)
	}
	if in.ID != "sirb-a" || in.IP != "34.1.2.3" || in.State != Starting || in.PriceUSD != 0.0335 {
		t.Fatalf("instance = %+v", in)
	}
	l := readLog(t, log)
	for _, w := range []string{"compute instances create sirb-a", "--project proj", "--zone us-central1-a", "--format json", "--quiet", "--machine-type e2-medium",
		"--image-family ubuntu-2404-lts-amd64", "--image-project ubuntu-os-cloud", "--boot-disk-size 40GB", "--boot-disk-type pd-balanced", "--labels sirb=sirb-a", "user-data=", "ssh-keys="} {
		if !strings.Contains(l, w) {
			t.Errorf("argv missing %q:\n%s", w, l)
		}
	}
	for _, kv := range strings.Fields(strings.SplitAfter(l, "--metadata-from-file ")[1])[0:1] {
		for _, e := range strings.Split(kv, ",") {
			_, path, _ := strings.Cut(e, "=")
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Errorf("temp file %s not removed", path)
			}
		}
	}
}

func TestGCPStateMapping(t *testing.T) {
	for st, want := range map[string]State{"PROVISIONING": Starting, "STAGING": Starting, "RUNNING": Running, "STOPPING": Stopping, "SUSPENDING": Stopping, "TERMINATED": Stopped, "SUSPENDED": Stopped} {
		fakeCLI(t, "SIRB_GCLOUD", fakeRule{Match: "describe", Out: strings.Replace(gcpInst, "%s", st, 1)})
		p, _ := For(gcpCloud())
		in, err := p.Get(context.Background(), "sirb-a")
		if err != nil || in.State != want || in.IP != "34.1.2.3" {
			t.Errorf("%s: got %+v, %v; want %s", st, in, err, want)
		}
	}
	fakeCLI(t, "SIRB_GCLOUD", fakeRule{Match: "describe", Stderr: "ERROR: (gcloud.compute.instances.describe) Could not fetch resource:\n - The resource 'projects/proj/zones/us-central1-a/instances/sirb-a' was not found\n", Exit: 1})
	p, _ := For(gcpCloud())
	in, err := p.Get(context.Background(), "sirb-a")
	if err != nil || in.State != Gone {
		t.Errorf("not found: %+v, %v", in, err)
	}
	// A wrong project or zone is an error, not gone.
	fakeCLI(t, "SIRB_GCLOUD", fakeRule{Match: "describe", Stderr: "ERROR: (gcloud.compute.instances.describe) Could not fetch resource:\n - The resource 'projects/nope' was not found\n", Exit: 1})
	p, _ = For(gcpCloud())
	if in, err := p.Get(context.Background(), "sirb-a"); err == nil || in.State == Gone {
		t.Errorf("wrong project read as gone: %+v, %v", in, err)
	}
	fakeCLI(t, "SIRB_GCLOUD", fakeRule{Match: "delete", Stderr: "The resource 'projects/proj/zones/us-central1-a/instances/sirb-a' was not found", Exit: 1})
	p, _ = For(gcpCloud())
	if err := p.Delete(context.Background(), "sirb-a"); err != nil {
		t.Errorf("delete gone: %v", err)
	}
}

func TestGCPList(t *testing.T) {
	log := fakeCLI(t, "SIRB_GCLOUD", fakeRule{Match: "instances list", Out: "[" + strings.Replace(gcpInst, "%s", "RUNNING", 1) + "]"})
	p, _ := For(gcpCloud())
	l, err := p.List(context.Background())
	if err != nil || len(l) != 1 || l[0].Label != "sirb-a" || l[0].PriceUSD != 0.0335 {
		t.Fatalf("list = %+v, %v", l, err)
	}
	if l := readLog(t, log); !strings.Contains(l, "--filter labels.sirb:*") || !strings.Contains(l, "--zones us-central1-a") || strings.Contains(l, "--zone ") {
		t.Errorf("log: %s", readLog(t, log))
	}
}

func TestGCPNotLoggedIn(t *testing.T) {
	fakeCLI(t, "SIRB_GCLOUD", fakeRule{Match: "describe", Stderr: "ERROR: You do not currently have an active account selected.\n", Exit: 1})
	p, _ := For(gcpCloud())
	_, err := p.Get(context.Background(), "x")
	if err == nil || err.Error() != "gcloud is not logged in: run gcloud auth login" {
		t.Fatalf("err = %v", err)
	}
}

func TestGCPMissingBinary(t *testing.T) {
	t.Setenv("SIRB_GCLOUD", "/nonexistent/gcloud")
	p, _ := For(gcpCloud())
	_, err := p.Get(context.Background(), "x")
	if err == nil || !strings.Contains(err.Error(), "Google Cloud CLI") {
		t.Fatalf("err = %v", err)
	}
}
