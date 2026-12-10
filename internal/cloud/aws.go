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

// awsTimeout bounds each aws call; a var so tests can shorten it.
var awsTimeout = 60 * time.Second

const (
	awsDefaultType = "t3.medium"
	awsAMIParam    = "/aws/service/canonical/ubuntu/server/24.04/stable/current/amd64/hvm/ebs-gp3/ami-id"
)

// ponytail: static table; the AWS Pricing API when users pick many types. Unknown types fall back to the default type's price.
var awsPrices = map[string]float64{
	"t3.micro": 0.0104, "t3.small": 0.0208, "t3.medium": 0.0416, "t3.large": 0.0832, "t3.xlarge": 0.1664,
}

type aws struct{ profile, region, typ string }

func newAWS(c config.Cloud) *aws {
	t := c.Type
	if t == "" {
		t = awsDefaultType
	}
	return &aws{profile: c.Profile, region: c.Region, typ: t}
}

func (a *aws) Stops() bool { return true }

func awsPrice(typ string) float64 {
	if p, ok := awsPrices[typ]; ok {
		return p
	}
	return awsPrices[awsDefaultType]
}

func (a *aws) Price(context.Context) (float64, error) { return awsPrice(a.typ), nil }

// run calls the aws CLI and decodes its JSON output into out (nil to ignore it).
func (a *aws) run(ctx context.Context, out any, args ...string) error {
	if a.profile != "" {
		args = append(args, "--profile", a.profile)
	}
	if a.region != "" {
		args = append(args, "--region", a.region)
	}
	args = append(args, "--output", "json")
	b, err := a.output(ctx, args...)
	if err == nil && out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return err
}

// output runs the aws CLI with exactly args and returns its stdout.
func (a *aws) output(ctx context.Context, args ...string) ([]byte, error) {
	bin := os.Getenv("SIRB_AWS")
	if bin == "" {
		bin = "aws"
	}
	ctx, cancel := context.WithTimeout(ctx, awsTimeout)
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
		return nil, errors.New("the aws CLI was not found: install the AWS CLI v2")
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("aws timed out after %s", awsTimeout)
	}
	msg := se.String()
	for _, s := range []string{"SSO session associated with this profile has expired", "Error loading SSO Token", "Token has expired and refresh failed", "aws sso login"} {
		if strings.Contains(msg, s) {
			return nil, fmt.Errorf("aws login expired for profile %s: run aws sso login --profile %s", a.profile, a.profile)
		}
	}
	line, _, _ := strings.Cut(strings.TrimSpace(msg), "\n")
	if line == "" {
		line = err.Error()
	}
	return nil, fmt.Errorf("aws: %s", line)
}

type awsInstance struct {
	InstanceID   string `json:"InstanceId"`
	InstanceType string
	PublicIP     string `json:"PublicIpAddress"`
	State        struct{ Name string }
	Tags         []struct{ Key, Value string }
}

func (i awsInstance) instance() Instance {
	st := map[string]State{"pending": Starting, "running": Running, "stopping": Stopping, "stopped": Stopped, "shutting-down": Gone, "terminated": Gone}[i.State.Name]
	if st == "" {
		st = Starting
	}
	in := Instance{ID: i.InstanceID, IP: i.PublicIP, State: st, Arch: "x86", PriceUSD: awsPrice(i.InstanceType)}
	for _, t := range i.Tags {
		switch t.Key {
		case "Name":
			in.Name = t.Value
		case "sirb":
			in.Label = t.Value
		}
	}
	return in
}

type awsReservations struct {
	Reservations []struct{ Instances []awsInstance }
}

func (r awsReservations) all() []awsInstance {
	var l []awsInstance
	for _, x := range r.Reservations {
		l = append(l, x.Instances...)
	}
	return l
}

func (a *aws) Get(ctx context.Context, id string) (Instance, error) {
	var r awsReservations
	if err := a.run(ctx, &r, "ec2", "describe-instances", "--instance-ids", id); err != nil {
		if strings.Contains(err.Error(), "InvalidInstanceID") {
			return Instance{ID: id, State: Gone}, nil
		}
		return Instance{}, err
	}
	l := r.all()
	if len(l) == 0 {
		return Instance{ID: id, State: Gone}, nil
	}
	return l[0].instance(), nil
}

func (a *aws) List(ctx context.Context) ([]Instance, error) {
	var r awsReservations
	if err := a.run(ctx, &r, "ec2", "describe-instances", "--filters", "Name=tag-key,Values=sirb"); err != nil {
		return nil, err
	}
	var l []Instance
	for _, i := range r.all() {
		if in := i.instance(); in.State != Gone {
			l = append(l, in)
		}
	}
	return l, nil
}

func (a *aws) Start(ctx context.Context, id string) error {
	return a.run(ctx, nil, "ec2", "start-instances", "--instance-ids", id)
}

func (a *aws) Delete(ctx context.Context, id string) error {
	err := a.run(ctx, nil, "ec2", "terminate-instances", "--instance-ids", id)
	if err != nil && strings.Contains(err.Error(), "InvalidInstanceID") {
		return nil
	}
	return err
}

// ensureKey imports the public key as "sirb" unless that key pair exists.
func (a *aws) ensureKey(ctx context.Context, pub string) error {
	var r struct{ KeyPairs []struct{ KeyName string } }
	if err := a.run(ctx, &r, "ec2", "describe-key-pairs", "--filters", "Name=key-name,Values=sirb"); err != nil {
		return err
	}
	if len(r.KeyPairs) > 0 {
		return nil
	}
	f, err := os.CreateTemp("", "sirb-key-*.pub")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, werr := f.WriteString(strings.TrimSpace(pub))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return werr
	}
	return a.run(ctx, nil, "ec2", "import-key-pair", "--key-name", "sirb", "--public-key-material", "fileb://"+f.Name())
}

// ensureGroup returns the id of the sirb-ssh group (port 22 open), creating it once.
func (a *aws) ensureGroup(ctx context.Context) (string, error) {
	var r struct {
		SecurityGroups []struct {
			GroupID string `json:"GroupId"`
		}
	}
	if err := a.run(ctx, &r, "ec2", "describe-security-groups", "--filters", "Name=group-name,Values=sirb-ssh"); err != nil {
		return "", err
	}
	if len(r.SecurityGroups) > 0 {
		return r.SecurityGroups[0].GroupID, nil
	}
	var c struct {
		GroupID string `json:"GroupId"`
	}
	if err := a.run(ctx, &c, "ec2", "create-security-group", "--group-name", "sirb-ssh", "--description", "sirb: ssh access"); err != nil {
		return "", err
	}
	err := a.run(ctx, nil, "ec2", "authorize-security-group-ingress", "--group-id", c.GroupID, "--protocol", "tcp", "--port", "22", "--cidr", "0.0.0.0/0")
	return c.GroupID, err
}

func (a *aws) Create(ctx context.Context, r CreateReq) (Instance, error) {
	var p struct{ Parameter struct{ Value string } }
	if err := a.run(ctx, &p, "ssm", "get-parameter", "--name", awsAMIParam); err != nil {
		return Instance{}, err
	}
	if err := a.ensureKey(ctx, r.PubKey); err != nil {
		return Instance{}, err
	}
	sg, err := a.ensureGroup(ctx)
	if err != nil {
		return Instance{}, err
	}
	var out struct{ Instances []awsInstance }
	err = a.run(ctx, &out, "ec2", "run-instances",
		"--image-id", p.Parameter.Value, "--instance-type", a.typ, "--key-name", "sirb", "--security-group-ids", sg,
		"--instance-initiated-shutdown-behavior", "stop",
		"--credit-specification", "CpuCredits=standard", // unlimited bills past the hourly price
		"--block-device-mappings", `[{"DeviceName":"/dev/sda1","Ebs":{"VolumeSize":40,"VolumeType":"gp3","DeleteOnTermination":true}}]`,
		"--user-data", r.UserData,
		"--tag-specifications", fmt.Sprintf(`ResourceType=instance,Tags=[{Key=sirb,Value=%s},{Key=Name,Value=%s}]`, r.Name, r.Name))
	if err != nil {
		return Instance{}, err
	}
	if len(out.Instances) == 0 {
		return Instance{}, errors.New("aws: run-instances returned no instance")
	}
	in := out.Instances[0].instance()
	in.Name, in.Label = r.Name, r.Name
	return in, nil
}
