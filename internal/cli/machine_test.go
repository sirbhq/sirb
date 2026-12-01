package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/sirbhq/sirb/internal/adapter"
	"github.com/sirbhq/sirb/internal/testenv"
)

func TestMachineLsJSON(t *testing.T) {
	isolate(t)
	testenv.FakeSSH(t)
	helper := filepath.Join(t.TempDir(), "sirb")
	os.WriteFile(helper, []byte("#!/bin/sh\necho sirb dev\n"), 0o755)
	if _, err := runErr(t, "machine", "add", "homebox", "--ssh", "me@h", "--max-agents", "3", "--helper", helper); err != nil {
		t.Fatal(err)
	}
	out, err := runErr(t, "machine", "ls", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err, out)
	}
	if len(got) != 1 || got[0]["name"] != "homebox" || got[0]["ssh"] != "me@h" || got[0]["max_agents"] != float64(3) {
		t.Fatalf("got %s", out)
	}
	if _, err := runErr(t, "machine", "rm", "homebox"); err != nil {
		t.Fatal(err)
	}
	out, _ = runErr(t, "machine", "ls", "--json")
	if out != "[]\n" {
		t.Fatalf("after rm: %q", out)
	}
}

// fakeTools makes a PATH for the fake remote with sh, uname and friends plus
// fake git/tmux printing the given versions ("" leaves the tool out).
func fakeTools(t *testing.T, git, tmux string) {
	t.Helper()
	bin := t.TempDir()
	for _, n := range []string{"sh", "env", "uname", "cat", "mkdir", "chmod", "mv"} {
		p, err := exec.LookPath(n)
		if err != nil {
			t.Fatal(err)
		}
		os.Symlink(p, filepath.Join(bin, n))
	}
	if git != "" {
		os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho git version "+git+"\n"), 0o755)
	}
	if tmux != "" {
		os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\necho tmux "+tmux+"\n"), 0o755)
	}
	t.Setenv("PATH", bin)
}

func machineCount(t *testing.T) int {
	out, _ := runErr(t, "machine", "ls", "--json")
	return strings.Count(out, `"name"`)
}

func TestAddReportsWhatIsMissing(t *testing.T) {
	isolate(t)
	testenv.FakeSSH(t)
	for _, c := range []struct{ git, tmux, want string }{
		{"", "3.4", "git is not installed"},
		{"2.43.0", "3.2", "tmux 3.2 is too old"},
	} {
		fakeTools(t, c.git, c.tmux)
		out, err := runErr(t, "machine", "add", "box", "--ssh", "me@h")
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "\n") {
			t.Fatalf("%v %s", err, out)
		}
	}
	// An unknown host key: one line saying how to accept it.
	s := filepath.Join(t.TempDir(), "ssh")
	os.WriteFile(s, []byte("#!/bin/sh\necho 'No ED25519 host key is known for h and you have requested strict checking.' >&2\necho 'Host key verification failed.' >&2\nexit 255\n"), 0o755)
	t.Setenv("SIRB_SSH", s)
	want := `me@h's host key is not known; run "ssh me@h" once to check and accept it, then try again`
	if _, err := runErr(t, "machine", "add", "box", "--ssh", "me@h"); err == nil || err.Error() != want {
		t.Fatalf("unknown host key: %v", err)
	}
	if n := machineCount(t); n != 0 {
		t.Fatal("config written")
	}
}

func TestAddUnreachable(t *testing.T) {
	isolate(t)
	s := filepath.Join(t.TempDir(), "ssh")
	os.WriteFile(s, []byte("#!/bin/sh\necho 'Permission denied (publickey)' >&2\nexit 255\n"), 0o755)
	t.Setenv("SIRB_SSH", s)
	_, err := runErr(t, "machine", "add", "box", "--ssh", "me@h")
	if err == nil || !strings.Contains(err.Error(), "ssh me@h") || !strings.Contains(err.Error(), "without a password prompt") {
		t.Fatal(err)
	}
}

func TestAddInstallsHelper(t *testing.T) {
	isolate(t)
	home := testenv.FakeSSH(t)
	helper := filepath.Join(t.TempDir(), "sirb")
	if out, err := exec.Command("go", "build", "-o", helper, "github.com/sirbhq/sirb/cmd/sirb").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, err := runErr(t, "machine", "add", "box", "--ssh", "me@h", "--helper", helper, "--json")
	if err != nil {
		t.Fatal(err, out)
	}
	var got map[string]string
	if err := json.Unmarshal([]byte(out), &got); err != nil || got["name"] != "box" || got["ssh"] != "me@h" || got["os"] == "" || got["arch"] == "" {
		t.Fatalf("%v %s", err, out)
	}
	v, err := exec.Command(filepath.Join(home, ".sirb/bin/sirb"), "version", "--json").Output()
	if err != nil || !strings.Contains(string(v), `"`+Version+`"`) {
		t.Fatalf("%v %s", err, v)
	}
	if machineCount(t) != 1 {
		t.Fatal("not in config")
	}
}

func TestAddDuplicateRunsNothing(t *testing.T) {
	isolate(t)
	testenv.FakeSSH(t)
	helper := filepath.Join(t.TempDir(), "sirb")
	os.WriteFile(helper, []byte("#!/bin/sh\necho sirb dev\n"), 0o755)
	if _, err := runErr(t, "machine", "add", "box", "--ssh", "me@h", "--helper", helper); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "ran")
	s := filepath.Join(t.TempDir(), "ssh")
	os.WriteFile(s, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o755)
	t.Setenv("SIRB_SSH", s)
	_, err := runErr(t, "machine", "add", "box", "--ssh", "me@other", "--helper", helper)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("ssh ran")
	}
}

// machine add installs on the server each Agent CLI the laptop has and the
// server lacks.
func TestAddInstallsLaptopCLIs(t *testing.T) {
	isolate(t)
	remoteHome := testenv.FakeSSH(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	os.MkdirAll(filepath.Join(home, ".local/bin"), 0o755)
	os.WriteFile(filepath.Join(home, ".local/bin/codex"), []byte("#!/bin/sh\n"), 0o755)
	fakeTools(t, "2.43.0", "3.4")
	t.Setenv("PATH", os.Getenv("PATH")+":/usr/bin:/bin")
	cliInstall = func(ad adapter.Adapter) string { return "echo " + ad.Binary() + " >> installed" }
	helper := filepath.Join(t.TempDir(), "sirb")
	os.WriteFile(helper, []byte("#!/bin/sh\necho sirb dev\n"), 0o755)
	out, err := runErr(t, "machine", "add", "box", "--ssh", "me@h", "--helper", helper)
	if err != nil {
		t.Fatal(err, out)
	}
	if b, _ := os.ReadFile(filepath.Join(remoteHome, "installed")); string(b) != "codex\n" {
		t.Fatalf("installed %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(remoteHome, ".profile")); !strings.Contains(string(b), ".local/bin") {
		t.Fatalf(".profile %q", b)
	}
}

func TestOAuthTokenFromSetupTokenOutput(t *testing.T) {
	out := "\x1b[32m✓ Long-lived token created\x1b[0m\r\n\r\n\x1b[1msk-ant-oat01-AbC_d-123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890\x1b[0m\r\n\r\nStore this token securely."
	if got := oauthToken.FindString(ansi.Strip(out)); got != "sk-ant-oat01-AbC_d-123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890" {
		t.Fatalf("%q", got)
	}
	if got := oauthToken.FindString("sk-ant-oat01-AbC_d-12345678901234567890\r\n1234"); got != "" {
		t.Fatalf("wrapped token read: %q", got)
	}
}
