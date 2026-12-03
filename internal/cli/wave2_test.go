package cli

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/dash"
	"github.com/sirbhq/sirb/internal/remote"
	"github.com/sirbhq/sirb/internal/testenv"
	"github.com/sirbhq/sirb/internal/tmux"
)

// fakeAgentCLI is the Agent CLI the remote runs: it writes result.txt in its
// Worktree, reports done and waits. No tabs, no bashisms: any sh runs it.
const fakeAgentCLI = `#!/bin/sh
echo "from the agent" > result.txt
"$SIRB_BIN" hook done
sleep 600
`

// buildSirb builds the real sirb for goos/goarch ("" for this machine's).
func buildSirb(t *testing.T, goos, goarch string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "sirb")
	c := exec.Command("go", "build", "-o", out, "github.com/sirbhq/sirb/cmd/sirb")
	c.Env = os.Environ()
	if goos != "" {
		c.Env = append(c.Env, "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
	}
	if b, err := c.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, b)
	}
	return out
}

// e2eRepo gives the laptop a temp HOME (no Agent Profile of the user's
// travels), fakes the sirb the local windows run, and returns a git repo
// that is also the current directory.
func e2eRepo(t *testing.T) string {
	t.Helper()
	gitIdentity(t)
	t.Setenv("HOME", t.TempDir())
	idle := filepath.Join(t.TempDir(), "idle")
	if err := os.WriteFile(idle, []byte("#!/bin/sh\nsleep 600\n"), 0o755); err != nil {
		t.Fatal(err)
	}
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

// onRemote runs a sh script on homebox through $SIRB_SSH, in the remote home.
func onRemote(t *testing.T, script string) string {
	t.Helper()
	g, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	m, ok := config.FindMachine(g, "homebox")
	if !ok {
		t.Fatal("homebox is not configured")
	}
	out, err := remote.Dial(m).RunTimeout(60*time.Second, nil, "sh", "-c", script)
	if err != nil {
		t.Fatalf("on homebox: %v\n%s", err, out)
	}
	return strings.TrimSpace(out)
}

// wave2Flow is the whole Owned Machine flow against the Machine at target:
// machine add → new --on → the remote Agent writes a file and goes done →
// followed to done, its work fetched to the local Result Branch → merge →
// rm. Afterwards nothing of the Agent is left on the Machine (session,
// Worktree, record, refs) or on the laptop (record).
func wave2Flow(t *testing.T, tm *tmux.Client, root, target, helper string) {
	t.Helper()
	if out, err := runErr(t, "machine", "add", "homebox", "--ssh", target, "--helper", helper); err != nil {
		t.Fatalf("machine add: %v\n%s", err, out)
	}

	out, err := runErr(t, "new", "claude", "write the result", "--on", "homebox", "--json")
	if err != nil {
		t.Fatalf("new --on homebox: %v\n%s", err, out)
	}
	var started struct{ Agent agent.Record }
	if err := json.Unmarshal([]byte(out), &started); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	rec := started.Agent
	if rec.Machine != "homebox" || rec.Worktree == "" || rec.Branch != "sirb/"+rec.Name {
		t.Fatalf("record = %+v", rec)
	}
	session := agent.HelperSession(rec)
	if s := onRemote(t, `tmux -L "$SIRB_TMUX_SOCKET" list-sessions -F '#{session_name}' 2>/dev/null; true`); !strings.Contains(s, session) {
		t.Fatalf("no remote session %s:\n%s", session, s)
	}

	// The watcher's Follower, as `sirb watch` runs it, until the Machine
	// reports done.
	var f agent.Follower
	deadline := time.Now().Add(60 * time.Second)
	for {
		ferr := f.Follow(tm, time.Now())
		got, err := agent.Load(rec.ID())
		if err != nil {
			t.Fatal(err)
		}
		if got.State == agent.Done {
			break
		}
		if time.Now().After(deadline) {
			screen := onRemote(t, `tmux -L "$SIRB_TMUX_SOCKET" capture-pane -p -t '=`+session+`' 2>&1; true`)
			t.Fatalf("never done: state %s, follow: %v\nremote screen:\n%s", got.State, ferr, screen)
		}
		time.Sleep(500 * time.Millisecond)
	}

	// The done commit lands just after the record says done, so fetch until
	// it is here (merge and diff fetch again anyway).
	for i := 0; ; i++ {
		if err := agent.FetchRemote(rec); err != nil {
			t.Fatal(err)
		}
		c := exec.Command("git", "show", rec.Branch+":result.txt")
		c.Dir = root
		if b, err := c.Output(); err == nil {
			if string(b) != "from the agent\n" {
				t.Fatalf("result.txt = %q", b)
			}
			break
		}
		if i == 20 {
			t.Fatalf("%s has no result.txt after done", rec.Branch)
		}
		time.Sleep(500 * time.Millisecond)
	}

	if out, err := runErr(t, "merge", rec.Name); err != nil {
		t.Fatalf("merge: %v\n%s", err, out)
	}
	if got := git(t, root, "show", "HEAD:result.txt"); got != "from the agent" {
		t.Fatalf("merged result.txt = %q", got)
	}

	if out, err := runErr(t, "rm", rec.Name); err != nil {
		t.Fatalf("rm: %v\n%s", err, out)
	}
	if _, err := agent.Load(rec.ID()); err == nil {
		t.Fatal("local record survived rm")
	}
	if b := git(t, root, "branch", "--list", rec.Branch); b == "" {
		t.Fatal("local Result Branch deleted by rm")
	}
	if s := onRemote(t, `tmux -L "$SIRB_TMUX_SOCKET" list-sessions -F '#{session_name}' 2>/dev/null; true`); strings.Contains(s, "a_") {
		t.Fatalf("remote session survived rm:\n%s", s)
	}
	if s := onRemote(t, "test -e '"+rec.Worktree+"' && echo present; true"); s != "" {
		t.Fatalf("remote Worktree %s survived rm", rec.Worktree)
	}
	var st agent.RemoteStatus
	if s := onRemote(t, remote.HelperPath+" helper status"); json.Unmarshal([]byte(s), &st) != nil || len(st.Agents) != 0 {
		t.Fatalf("remote records survived rm: %s", s)
	}
	refs := onRemote(t, "git --git-dir "+remote.RepoPath(rec.Workspace)+" for-each-ref --format='%(refname)'")
	if strings.Contains(refs, rec.Name) {
		t.Fatalf("remote refs survived rm:\n%s", refs)
	}
}

func TestWave2EndToEnd(t *testing.T) {
	helper := buildSirb(t, "", "") // before e2eRepo: it changes HOME and the directory
	tm := isolate(t)
	root := e2eRepo(t)
	testenv.FakeSSH(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(fakeAgentCLI), 0o755); err != nil {
		t.Fatal(err)
	}
	// The fake remote shares this PATH.
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	wave2Flow(t, tm, root, "me@homebox", helper)
}

// smokeSSH is SIRB_SSH for TestRealServerSmoke: the real ssh, with every
// remote command run in a scratch home (dir, relative to the server's home)
// and its own tmux socket, temp dir and test-bin on PATH. So the test never
// touches the server's ~/.sirb, Agent CLI configs, tmux servers or /tmp.
const smokeSSH = `#!/bin/sh
q() { printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")"; }
opts=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o|-p|-l|-i|-F|-O|-E) opts="$opts $(q "$1") $(q "$2")"; shift 2;;
    --) shift;;
    -*) opts="$opts $(q "$1")"; shift;;
    *) break;;
  esac
done
target=$1
shift
if [ $# -eq 0 ]; then
  echo "smoke ssh: no remote command" >&2
  exit 255
fi
inner='cd "$1" || exit 1
HOME=$PWD TMPDIR=$PWD/.tmp PATH=$PWD/.sirb/test-bin:$PATH SIRB_TMUX_SOCKET=$2
export HOME TMPDIR PATH SIRB_TMUX_SOCKET
unset SIRB_HOME XDG_RUNTIME_DIR XDG_CONFIG_HOME TMUX
exec sh -c "$3"'
wrapped="sh -c $(q "$inner") sh $(q "$SMOKE_DIR") $(q "$SMOKE_SOCK") $(q "$*")"
eval "exec ssh $opts -- $(q "$target") $(q "$wrapped")"
`

// TestRealServerSmoke runs the wave 2 flow against a real server with the
// real ssh: SIRB_TEST_SSH=user@host, reachable without a password prompt,
// with git ≥ 2.40 and tmux ≥ 3.3. Everything it makes on the server lives in
// one scratch directory in the server's home and one tmux socket, both
// removed at the end.
func TestRealServerSmoke(t *testing.T) {
	target := os.Getenv("SIRB_TEST_SSH")
	if target == "" {
		t.Skip("set SIRB_TEST_SSH=user@host to run against a real server")
	}
	sshRun := func(args ...string) (string, error) {
		a := append([]string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "--", target}, args...)
		b, err := exec.Command("ssh", a...).CombinedOutput()
		return strings.TrimSpace(string(b)), err
	}
	uname, err := sshRun("uname -sm")
	if err != nil {
		t.Fatalf("ssh %s: %v\n%s", target, err, uname)
	}
	goos, goarch := "", ""
	if p := strings.Fields(uname); len(p) == 2 {
		goos = strings.ToLower(p[0])
		goarch = map[string]string{"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}[p[1]]
	}
	if (goos != "linux" && goos != "darwin") || goarch == "" {
		t.Fatalf("unsupported server %q", uname)
	}
	helper := buildSirb(t, goos, goarch) // before e2eRepo: it changes HOME and the directory
	tm := isolate(t)
	root := e2eRepo(t)
	// ssh's control socket path must stay under 104 bytes; macOS's TMPDIR is too deep.
	short, err := os.MkdirTemp("/tmp", "sb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(short) })
	t.Setenv("SIRB_HOME", short)

	var r [4]byte
	rand.Read(r[:])
	tag := hex.EncodeToString(r[:])
	dir, sock := ".sirb-smoke-"+tag, "sirb-smoke-"+tag
	if !regexp.MustCompile(`^\.sirb-smoke-[0-9a-f]{8}$`).MatchString(dir) {
		t.Fatalf("bad scratch name %q", dir)
	}
	// The scratch home gets a git identity: the server's own, if it has
	// one, else a placeholder, for the Helper's commits.
	setup := "mkdir -m 700 " + dir + " && mkdir -p " + dir + "/.tmp " + dir + "/.sirb/test-bin && " +
		"printf '[user]\\n  name = sirb smoke\\n  email = smoke@sirb.invalid\\n[include]\\n  path = %s/.gitconfig\\n' \"$HOME\" > " + dir + "/.gitconfig"
	if out, err := sshRun(setup); err != nil {
		t.Fatalf("make %s on the server: %v\n%s", dir, err, out)
	}
	t.Cleanup(func() {
		// Only what this test made: its tmux server, its scratch dir, and
		// the laptop's shared ssh connection.
		if out, err := sshRun("tmux -L " + sock + " kill-server 2>/dev/null; rm -rf -- " + dir); err != nil {
			t.Errorf("clean up %s on %s: %v\n%s (remove ~/%s and tmux socket %s by hand)", dir, target, err, out, dir, sock)
		}
		exec.Command("ssh", "-o", "ControlPath="+filepath.Join(config.Home(), "ssh", "%C"), "-O", "exit", "--", target).Run()
	})

	wrapper := filepath.Join(t.TempDir(), "ssh") // named ssh: git treats it as OpenSSH
	if err := os.WriteFile(wrapper, []byte(smokeSSH), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SIRB_SSH", wrapper)
	t.Setenv("SMOKE_DIR", dir)
	t.Setenv("SMOKE_SOCK", sock)

	// Upload the fake Agent CLI through the wrapper: it lands in the
	// scratch home's ~/.sirb/test-bin, first on the remote PATH.
	c := exec.Command(wrapper, "--", target, "cat > .sirb/test-bin/claude && chmod 755 .sirb/test-bin/claude")
	c.Stdin = strings.NewReader(fakeAgentCLI)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("upload the fake CLI: %v\n%s", err, out)
	}
	wave2Flow(t, tm, root, target, helper)
}
