package remote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.Main(m)) }

func conn() Conn { return Dial(config.Machine{Name: "homebox", SSH: "me@host"}) }

func TestRunKeepsArgsIntact(t *testing.T) {
	testenv.FakeSSH(t)
	want := []string{"it's", `a "b" $HOME; rm -rf /`, "é✳"}
	out, err := conn().Run(nil, "printf", "%s\n", want[0], want[1], want[2])
	if err != nil {
		t.Fatal(err)
	}
	if out != strings.Join(want, "\n")+"\n" {
		t.Fatalf("got %q", out)
	}
}

func TestRunUsesRemoteHome(t *testing.T) {
	home := testenv.FakeSSH(t)
	out, err := conn().Run(nil, "sh", "-c", "echo $HOME")
	if err != nil || strings.TrimSpace(out) != home {
		t.Fatalf("got %q, %v; want %q", out, err, home)
	}
}

func TestRunErrorNamesMachine(t *testing.T) {
	testenv.FakeSSH(t)
	_, err := conn().Run(nil, "sh", "-c", "echo boom >&2; exit 3")
	if err == nil || !strings.Contains(err.Error(), "homebox") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
}

func TestArgsOptions(t *testing.T) {
	args := strings.Join(conn().Args(true, "x"), " ")
	for _, w := range []string{"BatchMode=yes", "StrictHostKeyChecking=yes", "ServerAliveInterval=5", "ServerAliveCountMax=2", "-tt", "ControlPath=" + filepath.Join(config.Home(), "ssh") + "/%C", " -- me@host 'x'"} {
		if !strings.Contains(args, w) {
			t.Errorf("%q missing from %q", w, args)
		}
	}
}

func TestRunTimeout(t *testing.T) {
	testenv.FakeSSH(t)
	start := time.Now()
	if _, err := conn().RunTimeout(200*time.Millisecond, nil, "sleep", "30"); err == nil {
		t.Fatal("a hung command returned no error")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestPlain(t *testing.T) {
	if got := Plain("bad \x1b]52;c;eA==\x07host\x1b[2J\u009b\x9b\n\tok"); got != "bad ]52;c;eA==host[2J\uFFFD\n\tok" {
		t.Fatalf("Plain = %q", got)
	}
}

func TestTargetWithPort(t *testing.T) {
	for in, want := range map[string]string{
		"me@1.2.3.4:2222": "ssh://me@1.2.3.4:2222/~/r.git",
		"me@[::1]:22":     "ssh://me@[::1]:22/~/r.git",
		"me@1.2.3.4":      "me@1.2.3.4:r.git",
		"box":             "box:r.git",
		"ssh://me@h:22":   "ssh://me@h:22/~/r.git",
	} {
		if got := Dial(config.Machine{SSH: in}).url("r.git"); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

func TestCloudConnArgs(t *testing.T) {
	t.Setenv("SIRB_HOME", t.TempDir())
	owned := Dial(config.Machine{Name: "a", SSH: "me@host"}).Args(false, "ls")
	if strings.Contains(strings.Join(owned, " "), "IdentitiesOnly") {
		t.Fatalf("owned args changed: %v", owned)
	}
	c := Dial(config.Machine{Name: "c", SSH: "ubuntu@1.2.3.4", Cloud: "hz"})
	j := strings.Join(c.Args(false, "ls"), " ")
	kh := filepath.Join(config.Home(), "ssh", "known_hosts")
	for _, w := range []string{"IdentitiesOnly=yes", "UserKnownHostsFile=" + kh, "-i " + filepath.Join(config.Home(), "ssh", "cloud_ed25519")} {
		if !strings.Contains(j, w) {
			t.Fatalf("missing %q in %s", w, j)
		}
	}
	if g := c.GitSSH(); !strings.Contains(g, "IdentitiesOnly=yes") {
		t.Fatal(g)
	}
}
