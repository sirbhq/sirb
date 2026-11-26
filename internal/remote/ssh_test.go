package remote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	for _, w := range []string{"BatchMode=yes", "-tt", "ControlPath=" + filepath.Join(config.Home(), "ssh") + "/%C", " -- me@host 'x'"} {
		if !strings.Contains(args, w) {
			t.Errorf("%q missing from %q", w, args)
		}
	}
}
