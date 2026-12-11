package cloud

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/config"
)

func newTestAWS(t *testing.T, rules ...fakeRule) (*aws, string) {
	t.Helper()
	log := fakeCLI(t, "SIRB_AWS", rules...)
	return newAWS(config.Cloud{Name: "a", Provider: "aws", Profile: "dev", Region: "eu-west-1"}), log
}

const awsInst = `{"Reservations":[{"Instances":[{"InstanceId":"i-1","InstanceType":"t3.medium","PublicIpAddress":"1.2.3.4","State":{"Name":"%s"},"Tags":[{"Key":"Name","Value":"aws-1"},{"Key":"sirb","Value":"aws-1"}]}]}]}`

func TestAWSCreateArgs(t *testing.T) {
	a, log := newTestAWS(t,
		fakeRule{Match: "ssm get-parameter", Out: `{"Parameter":{"Value":"ami-abc123"}}`},
		fakeRule{Match: "describe-key-pairs", Out: `{"KeyPairs":[]}`},
		fakeRule{Match: "describe-security-groups", Out: `{"SecurityGroups":[]}`},
		fakeRule{Match: "create-security-group", Out: `{"GroupId":"sg-9"}`},
		fakeRule{Match: "run-instances", Out: `{"Instances":[{"InstanceId":"i-1","InstanceType":"t3.medium","State":{"Name":"pending"}}]}`},
	)
	in, err := a.Create(context.Background(), CreateReq{Name: "aws-1", UserData: "#!/bin/sh", PubKey: "ssh-ed25519 AAAA"})
	if err != nil {
		t.Fatal(err)
	}
	if in.ID != "i-1" || in.State != Starting || in.PriceUSD != 0.0416 {
		t.Fatalf("%+v", in)
	}
	l := readLog(t, log)
	for _, w := range []string{
		"--instance-initiated-shutdown-behavior stop", "--credit-specification CpuCredits=standard", "Key=sirb,Value=aws-1", "Key=Name,Value=aws-1", "ami-abc123", "--instance-type t3.medium",
		"--profile dev", "--region eu-west-1", "--output json", "import-key-pair --key-name sirb",
		"create-security-group --group-name sirb-ssh", "authorize-security-group-ingress", "sg-9", "gp3",
	} {
		if !strings.Contains(l, w) {
			t.Errorf("log lacks %q:\n%s", w, l)
		}
	}
}

func TestAWSCreateReusesKeyAndGroup(t *testing.T) {
	a, log := newTestAWS(t,
		fakeRule{Match: "ssm get-parameter", Out: `{"Parameter":{"Value":"ami-1"}}`},
		fakeRule{Match: "describe-key-pairs", Out: `{"KeyPairs":[{"KeyName":"sirb"}]}`},
		fakeRule{Match: "describe-security-groups", Out: `{"SecurityGroups":[{"GroupId":"sg-1"}]}`},
		fakeRule{Match: "run-instances", Out: `{"Instances":[{"InstanceId":"i-1","State":{"Name":"pending"}}]}`},
	)
	if _, err := a.Create(context.Background(), CreateReq{Name: "n", PubKey: "ssh-ed25519 AAAA"}); err != nil {
		t.Fatal(err)
	}
	l := readLog(t, log)
	if strings.Contains(l, "import-key-pair") || strings.Contains(l, "create-security-group") {
		t.Fatalf("should reuse:\n%s", l)
	}
}

func TestAWSStateMapping(t *testing.T) {
	for raw, want := range map[string]State{"pending": Starting, "running": Running, "stopping": Stopping, "stopped": Stopped, "terminated": Gone, "shutting-down": Gone} {
		a, _ := newTestAWS(t, fakeRule{Match: "describe-instances", Out: strings.Replace(awsInst, "%s", raw, 1)})
		in, err := a.Get(context.Background(), "i-1")
		if err != nil || in.State != want {
			t.Errorf("%s: %v %+v", raw, err, in)
		}
	}
	a, _ := newTestAWS(t, fakeRule{Match: "describe-instances", Stderr: "An error occurred (InvalidInstanceID.NotFound) when calling the DescribeInstances operation", Exit: 254})
	in, err := a.Get(context.Background(), "i-1")
	if err != nil || in.State != Gone {
		t.Fatalf("%v %+v", err, in)
	}
	a, _ = newTestAWS(t, fakeRule{Match: "describe-instances", Out: `{"Reservations":[]}`})
	if in, err := a.Get(context.Background(), "i-1"); err != nil || in.State != Gone {
		t.Fatalf("%v %+v", err, in)
	}
}

func TestAWSGetFields(t *testing.T) {
	a, _ := newTestAWS(t, fakeRule{Match: "describe-instances", Out: strings.Replace(awsInst, "%s", "running", 1)})
	in, _ := a.Get(context.Background(), "i-1")
	if in.IP != "1.2.3.4" || in.Name != "aws-1" || in.Label != "aws-1" || in.PriceUSD != 0.0416 {
		t.Fatalf("%+v", in)
	}
}

func TestAWSListStartDelete(t *testing.T) {
	a, log := newTestAWS(t, fakeRule{Match: "describe-instances", Out: strings.Replace(awsInst, "%s", "running", 1)})
	l, err := a.List(context.Background())
	if err != nil || len(l) != 1 {
		t.Fatalf("%v %v", err, l)
	}
	if err := a.Start(context.Background(), "i-1"); err != nil {
		t.Fatal(err)
	}
	if err := a.Delete(context.Background(), "i-1"); err != nil {
		t.Fatal(err)
	}
	s := readLog(t, log)
	for _, w := range []string{"Name=tag-key,Values=sirb", "start-instances --instance-ids i-1", "terminate-instances --instance-ids i-1"} {
		if !strings.Contains(s, w) {
			t.Errorf("log lacks %q:\n%s", w, s)
		}
	}
	if !a.Stops() {
		t.Error("aws stops")
	}
}

func TestAWSPriceUnknownTypeUsesDefault(t *testing.T) {
	a := newAWS(config.Cloud{Type: "x9.weird"})
	if p, _ := a.Price(context.Background()); p != 0.0416 {
		t.Fatal(p)
	}
	if p, _ := newAWS(config.Cloud{Type: "t3.large"}).Price(context.Background()); p != 0.0832 {
		t.Fatal(p)
	}
}

func TestAWSNotLoggedIn(t *testing.T) {
	a, _ := newTestAWS(t, fakeRule{Match: "describe-instances", Stderr: "The SSO session associated with this profile has expired or is otherwise invalid.\nmore", Exit: 255})
	_, err := a.Get(context.Background(), "i-1")
	if err == nil || err.Error() != "aws login expired for profile dev: run aws sso login --profile dev" {
		t.Fatal(err)
	}
}

func TestAWSOtherErrorFirstLine(t *testing.T) {
	a, _ := newTestAWS(t, fakeRule{Match: "describe-instances", Stderr: "boom happened\nsecond line", Exit: 1})
	_, err := a.Get(context.Background(), "i-1")
	if err == nil || err.Error() != "aws: boom happened" {
		t.Fatal(err)
	}
}

func TestAWSMissingBinary(t *testing.T) {
	t.Setenv("SIRB_AWS", "/nonexistent/aws")
	_, err := newAWS(config.Cloud{}).Get(context.Background(), "i-1")
	if err == nil || !strings.Contains(err.Error(), "AWS CLI v2") {
		t.Fatal(err)
	}
}

func TestAWSTimeout(t *testing.T) {
	old := awsTimeout
	awsTimeout = time.Second
	t.Cleanup(func() { awsTimeout = old })
	a, _ := newTestAWS(t, fakeRule{Match: "describe-instances", Sleep: 120})
	start := time.Now()
	_, err := a.Get(context.Background(), "i-1")
	if err == nil || time.Since(start) > 10*time.Second {
		t.Fatalf("%v after %v", err, time.Since(start))
	}
}
