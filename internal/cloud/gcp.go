package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/sirbhq/sirb/internal/config"
)

// gcpTimeout bounds each gcloud call; a var so tests can shorten it.
var gcpTimeout = 60 * time.Second

const gcpDefaultType = "e2-medium"

// ponytail: static table; the Cloud Billing Catalog API when users pick many types. Unknown types fall back to the default type's price.
var gcpPrices = map[string]float64{
	"e2-micro": 0.0084, "e2-small": 0.0168, "e2-medium": 0.0335, "e2-standard-2": 0.067, "e2-standard-4": 0.134,
}

type gcp struct{ project, zone, typ string }

func newGCP(c config.Cloud) *gcp {
	t := c.Type
	if t == "" {
		t = gcpDefaultType
	}
	return &gcp{project: c.Project, zone: c.Zone, typ: t}
}

func (g *gcp) Stops() bool { return true }

func gcpPrice(typ string) float64 {
	if p, ok := gcpPrices[typ]; ok {
		return p
	}
	return gcpPrices[gcpDefaultType]
}

func (g *gcp) Price(context.Context) (float64, error) { return gcpPrice(g.typ), nil }

// run calls the gcloud CLI and decodes its JSON output into out (nil to ignore it).
func (g *gcp) run(ctx context.Context, out any, args ...string) error {
	zone := "--zone"
	if args[2] == "list" {
		zone = "--zones" // instances list takes --zones
	}
	args = append(args, "--project", g.project, zone, g.zone, "--format", "json", "--quiet")
	b, err := g.output(ctx, args...)
	if err == nil && out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return err
}

// output runs the gcloud CLI with exactly args and returns its stdout.
func (g *gcp) output(ctx context.Context, args ...string) ([]byte, error) {
	bin := os.Getenv("SIRB_GCLOUD")
	if bin == "" {
		bin = "gcloud"
	}
	ctx, cancel := context.WithTimeout(ctx, gcpTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.WaitDelay = 2 * time.Second // a killed shell's children must not hold the pipes open
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	if err == nil {
		return so.Bytes(), nil
	}
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("the gcloud CLI was not found: install the Google Cloud CLI")
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("gcloud timed out after %s", gcpTimeout)
	}
	msg := se.String()
	for _, s := range []string{"You do not currently have an active account selected", "gcloud auth login", "Reauthentication required"} {
		if strings.Contains(msg, s) {
			return nil, errors.New("gcloud is not logged in: run gcloud auth login")
		}
	}
	line, _, _ := strings.Cut(strings.TrimSpace(msg), "\n")
	if line == "" {
		line = err.Error()
	}
	return nil, gcpError{line: line, msg: msg}
}

type gcpInstance struct {
	Name              string
	Status            string
	MachineType       string
	Labels            map[string]string
	NetworkInterfaces []struct {
		AccessConfigs []struct {
			NatIP string `json:"natIP"`
		}
	}
}

func (i gcpInstance) instance() Instance {
	st := map[string]State{"PROVISIONING": Starting, "STAGING": Starting, "RUNNING": Running, "STOPPING": Stopping, "SUSPENDING": Stopping, "TERMINATED": Stopped, "SUSPENDED": Stopped}[i.Status]
	if st == "" {
		st = Starting
	}
	typ := i.MachineType[strings.LastIndex(i.MachineType, "/")+1:]
	in := Instance{ID: i.Name, Name: i.Name, Label: i.Labels["sirb"], State: st, Arch: "x86", PriceUSD: gcpPrice(typ)}
	if len(i.NetworkInterfaces) > 0 && len(i.NetworkInterfaces[0].AccessConfigs) > 0 {
		in.IP = i.NetworkInterfaces[0].AccessConfigs[0].NatIP
	}
	return in
}

// gcpError is a failed gcloud call: its first stderr line, and all of it.
type gcpError struct{ line, msg string }

func (e gcpError) Error() string { return "gcloud: " + e.line }

// gcpGone reports whether err says the resource ("instances/<name>") does
// not exist. A wrong project or zone is not found too, but is an error, not
// gone.
func gcpGone(err error, resource string) bool {
	var e gcpError
	return errors.As(err, &e) && strings.Contains(e.msg, "/"+resource+"' was not found")
}

func (g *gcp) Get(ctx context.Context, id string) (Instance, error) {
	var i gcpInstance
	if err := g.run(ctx, &i, "compute", "instances", "describe", id); err != nil {
		if gcpGone(err, "instances/"+id) {
			return Instance{ID: id, State: Gone}, nil
		}
		return Instance{}, err
	}
	return i.instance(), nil
}

func (g *gcp) List(ctx context.Context) ([]Instance, error) {
	var l []gcpInstance
	if err := g.run(ctx, &l, "compute", "instances", "list", "--filter", "labels.sirb:*"); err != nil {
		return nil, err
	}
	var out []Instance
	for _, i := range l {
		out = append(out, i.instance())
	}
	return out, nil
}

func (g *gcp) Start(ctx context.Context, id string) error {
	return g.run(ctx, nil, "compute", "instances", "start", id)
}

func (g *gcp) Delete(ctx context.Context, id string) error {
	if err := g.run(ctx, nil, "compute", "instances", "delete", id); err != nil && !gcpGone(err, "instances/"+id) {
		return err
	}
	return nil
}

// tempFile writes s to a temp file and returns its path; the caller removes it.
func tempFile(pattern, s string) (string, error) {
	f, err := os.CreateTemp("", pattern)
	if err != nil {
		return "", err
	}
	_, werr := f.WriteString(s)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(f.Name())
	}
	return f.Name(), werr
}

func (g *gcp) Create(ctx context.Context, r CreateReq) (Instance, error) {
	ud, err := tempFile("sirb-user-data-*", r.UserData)
	if err != nil {
		return Instance{}, err
	}
	defer os.Remove(ud)
	keys, err := tempFile("sirb-ssh-keys-*", "sirb:"+strings.TrimSpace(r.PubKey)+"\n")
	if err != nil {
		return Instance{}, err
	}
	defer os.Remove(keys)
	var out []gcpInstance
	err = g.run(ctx, &out, "compute", "instances", "create", r.Name,
		"--machine-type", g.typ,
		"--image-family", "ubuntu-2404-lts-amd64", "--image-project", "ubuntu-os-cloud",
		"--boot-disk-size", "40GB", "--boot-disk-type", "pd-balanced",
		"--labels", "sirb="+r.Name,
		"--metadata-from-file", "user-data="+ud+",ssh-keys="+keys)
	if err != nil {
		return Instance{}, err
	}
	if len(out) == 0 {
		return Instance{}, errors.New("gcloud: instances create returned no instance")
	}
	in := out[0].instance()
	in.Name, in.Label = r.Name, r.Name
	return in, nil
}
