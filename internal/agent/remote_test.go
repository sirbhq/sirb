package agent

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/remote"
	"github.com/sirbhq/sirb/internal/testenv"
)

// onMachine adds Owned Machine homebox behind the fake ssh, with helper (a
// sirb binary or script) installed, and a fake claude for both sides. It
// returns the remote home.
func onMachine(t *testing.T, helper string) string {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	home := testenv.FakeSSH(t)
	m := config.Machine{Name: "homebox", SSH: "me@homebox"}
	if err := config.AddMachine(m); err != nil {
		t.Fatal(err)
	}
	if err := remote.InstallHelper(remote.Dial(m), remote.Info{}, "test", helper); err != nil {
		t.Fatal(err)
	}
	writeFile(t, mustLook(t, "claude"), "#!/bin/sh\necho \"fake claude working TOKENLEN=${#CLAUDE_CODE_OAUTH_TOKEN}\"\nsleep 60\n", 0o755)
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t"} {
		t.Setenv(k, v)
	}
	return home
}

// remoteSessions lists the remote helper's tmux sessions.
func remoteSessions(home string) string {
	out, _ := exec.Command("tmux", "-L", "sirb-remote-"+filepath.Base(home), "list-sessions", "-F", "#{session_name}").Output()
	return string(out)
}

func TestNewOnMachine(t *testing.T) {
	e := newEnv(t)
	onMachine(t, sirbBin)
	t.Setenv("SIRB_TMUX_SOCKET", e.tm.Socket)

	c := exec.Command(sirbBin, "new", "claude", "fix it", "--on", "homebox", "--json")
	c.Dir = e.root
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("sirb new: %v\n%s", err, out)
	}
	recs, err := List()
	if err != nil || len(recs) != 1 {
		t.Fatalf("records %+v, %v", recs, err)
	}
	r := recs[0]
	if r.Machine != "homebox" || r.Root != e.root || r.Branch != "sirb/fix-it" || r.Base == "" || r.PaneID == "" {
		t.Fatalf("record = %+v", r)
	}
	if _, err := os.Stat(config.WorktreeDir(r.Workspace, r.Name)); !os.IsNotExist(err) {
		t.Fatalf("a local Worktree was made: %v", err)
	}
	e.waitCapture(t, r, "fake claude working")

	ls := exec.Command(sirbBin, "ls", "--json")
	out, err := ls.Output()
	if err != nil {
		t.Fatalf("sirb ls: %v\n%s", err, out)
	}
	var rows []Row
	if err := json.Unmarshal(out, &rows); err != nil || len(rows) != 1 || rows[0].Machine != "homebox" {
		t.Fatalf("ls --json = %s (%v)", out, err)
	}
}

// The Provider Login reaches the remote CLI over ssh stdin, never the local
// window's env.
func TestRemoteStartCarriesLogin(t *testing.T) {
	e := newEnv(t)
	onMachine(t, sirbBin)
	old := getLogin
	t.Cleanup(func() { getLogin = old })
	getLogin = func(string) (string, string, bool, error) {
		return "CLAUDE_CODE_OAUTH_TOKEN", "s3cr3t-token", true, nil
	}

	r, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "fix it", On: "homebox", Tmux: e.tm, SirbPath: sirbBin})
	if err != nil {
		t.Fatal(err)
	}
	e.waitCapture(t, r, "TOKENLEN=12")
	env, _ := e.tm.Run("show-environment", "-t", "agents")
	glob, _ := e.tm.Run("show-environment", "-g")
	ps, _ := exec.Command("ps", "-A", "-ww", "-o", "args").Output()
	for _, s := range []string{env, glob, string(ps)} {
		if strings.Contains(s, "s3cr3t-token") {
			t.Fatalf("login leaked locally:\n%s", s)
		}
	}
}

func TestNewOnUnknownMachine(t *testing.T) {
	e := newEnv(t)
	_, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "fix it", On: "nope", Tmux: e.tm, SirbPath: sirbBin})
	if err == nil || !strings.Contains(err.Error(), "sirb machine ls") {
		t.Fatalf("err = %v", err)
	}
	if recs, _ := List(); len(recs) != 0 {
		t.Fatalf("records %+v", recs)
	}
}

func TestNewOnMachineRollsBack(t *testing.T) {
	check := func(t *testing.T, e *env, home string, err error) {
		t.Helper()
		if err == nil {
			t.Fatal("start succeeded")
		}
		if recs, _ := List(); len(recs) != 0 {
			t.Fatalf("local record survived (%v): %+v", err, recs)
		}
		if s := remoteSessions(home); strings.Contains(s, "a_") {
			t.Fatalf("remote session survived (%v):\n%s", err, s)
		}
		if out := sh(t, e.root, "git", "branch", "--list", "sirb/*"); out != "" {
			t.Fatalf("local branch made: %s", out)
		}
	}
	t.Run("helper start fails", func(t *testing.T) {
		e := newEnv(t)
		fake := filepath.Join(t.TempDir(), "sirb")
		writeFile(t, fake, "#!/bin/sh\necho start failed >&2\nexit 1\n", 0o755)
		home := onMachine(t, fake)
		_, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "fix it", On: "homebox", Tmux: e.tm, SirbPath: sirbBin})
		check(t, e, home, err)
	})
	t.Run("local window fails", func(t *testing.T) {
		e := newEnv(t)
		home := onMachine(t, sirbBin)
		e.tm.Run("kill-server")
		_, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "fix it", On: "homebox", Tmux: e.tm, SirbPath: sirbBin})
		check(t, e, home, err)
	})
}

func TestExtraFilesReachRemoteWorktree(t *testing.T) {
	e := newEnv(t)
	onMachine(t, sirbBin)
	writeFile(t, filepath.Join(e.root, ".sirb.toml"), "[sync]\nextra_files = [\".env.local\", \"../outside\"]\n", 0o644)
	writeFile(t, filepath.Join(e.root, ".env.local"), "SECRET=1\n", 0o600)
	var notes []string
	r, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "fix it", On: "homebox", Tmux: e.tm, SirbPath: sirbBin,
		Note: func(s string) { notes = append(notes, s) }})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(r.Worktree, ".env.local")
	b, err := os.ReadFile(p)
	if err != nil || string(b) != "SECRET=1\n" {
		t.Fatalf("remote .env.local = %q, %v", b, err)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode())
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(r.Worktree), "outside")); err == nil {
		t.Fatal("../outside was copied")
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "../outside") {
		t.Fatalf("notes = %q", notes)
	}
}

func TestExtraFilesRefuseSymlinkOut(t *testing.T) {
	e := newEnv(t)
	out := t.TempDir()
	writeFile(t, filepath.Join(out, "key"), "private", 0o600)
	os.Symlink(filepath.Join(out, "key"), filepath.Join(e.root, "link"))
	os.Symlink(out, filepath.Join(e.root, "dir"))
	writeFile(t, filepath.Join(e.root, ".sirb.toml"), "[sync]\nextra_files = [\"link\", \"dir/key\"]\n", 0o644)
	files, warns := syncExtra(e.root)
	if len(files) != 0 || len(warns) != 2 {
		t.Fatalf("files %v warns %q", files, warns)
	}
}

func put(t *testing.T, p, s string, m os.FileMode) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	writeFile(t, p, s, m)
}

// localHome gives the laptop side a temp HOME, and no CLAUDE_CONFIG_DIR so
// the fake ssh's remote home has its own ~/.claude.json.
func localHome(t *testing.T) string {
	t.Helper()
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	profileSynced = sync.Map{}
	return h
}

func TestProfileSynced(t *testing.T) {
	e := newEnv(t)
	home := onMachine(t, sirbBin)
	lh := localHome(t)
	put(t, filepath.Join(lh, ".claude/CLAUDE.md"), "be nice\n", 0o644)
	put(t, filepath.Join(lh, ".claude/skills/x/SKILL.md"), "skill\n", 0o644)
	put(t, filepath.Join(lh, ".claude/plugins/cache/big"), "rebuilt by claude\n", 0o644)
	if _, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "fix it", On: "homebox", Tmux: e.tm, SirbPath: sirbBin}); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{".claude/CLAUDE.md": "be nice\n", ".claude/skills/x/SKILL.md": "skill\n"} {
		if b, err := os.ReadFile(filepath.Join(home, p)); err != nil || string(b) != want {
			t.Errorf("remote %s = %q, %v", p, b, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".claude/plugins/cache/big")); err == nil {
		t.Error("plugins/cache was sent")
	}

	// The next start (a new process) sends only what changed.
	before, _ := os.Stat(filepath.Join(home, ".claude/CLAUDE.md"))
	put(t, filepath.Join(lh, ".claude/skills/x/SKILL.md"), "skill v2\n", 0o644)
	profileSynced = sync.Map{}
	if _, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "fix it again", On: "homebox", Tmux: e.tm, SirbPath: sirbBin}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".claude/skills/x/SKILL.md")); string(b) != "skill v2\n" {
		t.Errorf("changed skill = %q", b)
	}
	if after, _ := os.Stat(filepath.Join(home, ".claude/CLAUDE.md")); !os.SameFile(before, after) {
		t.Error("unchanged CLAUDE.md was sent again")
	}
}

func TestMCPSecretsOptIn(t *testing.T) {
	servers := `{"theme":"dark","mcpServers":{"fs":{"command":"fs-mcp"},"gh":{"command":"gh-mcp","env":{"GITHUB_TOKEN":"tok"}},"web":{"url":"https://x","headers":{"Authorization":"b"}}}}`
	remoteMCP := func(home string) map[string]json.RawMessage {
		b, _ := os.ReadFile(filepath.Join(home, ".claude.json"))
		var top struct {
			M map[string]json.RawMessage `json:"mcpServers"`
		}
		json.Unmarshal(b, &top)
		return top.M
	}
	for _, tc := range []struct {
		optIn string
		want  []string
	}{{"", []string{"fs"}}, {"[sync]\nmcp = [\"gh\"]\n", []string{"fs", "gh"}}} {
		e := newEnv(t)
		home := onMachine(t, sirbBin)
		lh := localHome(t)
		put(t, filepath.Join(lh, ".claude.json"), servers, 0o600)
		put(t, filepath.Join(home, ".claude.json"), `{"keep":1}`, 0o600)
		if tc.optIn != "" {
			f, _ := os.OpenFile(config.GlobalPath(), os.O_APPEND|os.O_WRONLY, 0o644)
			f.WriteString("\n" + tc.optIn)
			f.Close()
		}
		if _, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "fix it", On: "homebox", Tmux: e.tm, SirbPath: sirbBin}); err != nil {
			t.Fatal(err)
		}
		got := remoteMCP(home)
		if len(got) != len(tc.want) {
			t.Fatalf("optIn %q: remote servers = %v, want %v", tc.optIn, got, tc.want)
		}
		for _, n := range tc.want {
			if _, ok := got[n]; !ok {
				t.Fatalf("optIn %q: missing %s in %v", tc.optIn, n, got)
			}
		}
		if b, _ := os.ReadFile(filepath.Join(home, ".claude.json")); !strings.Contains(string(b), `"keep"`) {
			t.Fatalf("other keys lost: %s", b)
		}
	}
}

func TestMCPToSendTreatsOddConfigsAsSecret(t *testing.T) {
	all := map[string]json.RawMessage{
		"ok": json.RawMessage(`{"command":"x"}`), "empty": json.RawMessage(`{"env":{}}`),
		"bad": json.RawMessage(`"not an object"`), "opted": json.RawMessage(`"junk"`),
	}
	got := mcpToSend(all, []string{"opted"})
	if len(got) != 2 || got["ok"] == nil || got["opted"] == nil {
		t.Fatalf("sent %v", got)
	}
}

// rm of a running remote Agent keeps its uncommitted work: the Helper stops
// (and commits) it before the fetch, and only then removes it.
func TestRemoveRunningRemoteKeepsWork(t *testing.T) {
	e := newEnv(t)
	onMachine(t, sirbBin)
	r, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "fix it", On: "homebox", Tmux: e.tm, SirbPath: sirbBin})
	if err != nil {
		t.Fatal(err)
	}
	e.waitCapture(t, r, "fake claude working")
	writeFile(t, filepath.Join(r.Worktree, "late.txt"), "last work\n", 0o644)
	if err := Remove(e.tm, r.ID(), false, false); err != nil {
		t.Fatal(err)
	}
	if got := sh(t, e.root, "git", "show", r.Branch+":late.txt"); got != "last work" {
		t.Fatalf("late.txt on the laptop = %q", got)
	}
	if out, _ := runHelper(t, "helper", "status"); strings.Contains(out, r.ID()) {
		t.Fatalf("remote copy survived: %s", out)
	}
}

// A Helper reply with an empty or relative Worktree is a bad reply: the
// start fails and the Helper's copy is removed.
func TestNewOnMachineRefusesBadWorktree(t *testing.T) {
	for _, wt := range []string{"", "rel/w"} {
		e := newEnv(t)
		fake := filepath.Join(t.TempDir(), "sirb")
		writeFile(t, fake, "#!/bin/sh\ncase \"$2\" in start) echo '{\"Worktree\":\""+wt+"\"}';; rm) touch \"$HOME/rm-ran\";; esac\n", 0o755)
		home := onMachine(t, fake)
		_, err := Start(StartOpts{Dir: e.root, CLI: "claude", Task: "fix it", On: "homebox", Tmux: e.tm, SirbPath: sirbBin})
		if err == nil || !strings.Contains(err.Error(), "bad Worktree") {
			t.Fatalf("Worktree %q: err = %v", wt, err)
		}
		if _, err := os.Stat(filepath.Join(home, "rm-ran")); err != nil {
			t.Fatalf("Worktree %q: helper rm not run", wt)
		}
		if recs, _ := List(); len(recs) != 0 {
			t.Fatalf("records %+v", recs)
		}
	}
}
