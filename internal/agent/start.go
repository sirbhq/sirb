package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/sirbhq/sirb/internal/adapter"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/gitx"
	"github.com/sirbhq/sirb/internal/handoff"
	"github.com/sirbhq/sirb/internal/logins"
	"github.com/sirbhq/sirb/internal/place"
	"github.com/sirbhq/sirb/internal/tmux"
	"github.com/sirbhq/sirb/internal/workspace"
)

// StartOpts describes one new Agent.
type StartOpts struct {
	Dir   string // any directory inside the Workspace
	CLI   string // "claude", "codex", "gemini", "opencode"
	Task  string
	Name  string // optional; defaults to a slug of Task
	Force bool   // skip the Full check (no warning)
	// On is the Machine to run on; "" lets Placement choose.
	On   string
	Tmux *tmux.Client
	// SirbPath is the sirb binary exec-agent and hooks run. Defaults to the
	// running executable.
	SirbPath string
	// Note receives warnings and notes meant for the user. May be nil.
	Note func(string)
	// Consent asks the user whether to create a Cloud Machine in acct at
	// priceUSD an hour. Nil means no one can be asked (no terminal, --json):
	// a Cloud Machine is then created only within the daily limit.
	Consent func(acct config.Cloud, priceUSD float64) bool
	// Ctx cancels starting or creating a Cloud Machine (Ctrl-C); a
	// half-made one is deleted. Nil: never cancelled.
	Ctx context.Context
}

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// OnHelper reports whether this sirb is a Machine Helper (SIRB_HELPER=1):
// each Agent gets its own tmux session, .sirb.toml comes from the Worktree
// (Root is a bare repo) and no keychain or desktop notification is used.
func OnHelper() bool { return os.Getenv("SIRB_HELPER") == "1" }

// Binary is the sirb that Agent windows run: $SIRB_BIN when set (inside an
// Agent's pane, and in tests), else the running executable.
func Binary() (string, error) {
	if b := os.Getenv("SIRB_BIN"); b != "" {
		return b, nil
	}
	return SirbBinary()
}

// ValidID returns an error unless id is "<workspace>/<name>" of valid names.
func ValidID(id string) error {
	_, _, err := splitID(id)
	return err
}

// SirbBinary returns the absolute path of the running sirb, symlinks resolved.
func SirbBinary() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

// Start creates the Agent's Worktree and record and opens its tmux window.
func Start(o StartOpts) (Record, error) {
	if o.CLI == Shell {
		return Record{}, errors.New("use StartShell for a shell tab")
	}
	return start(o)
}

// StartShell opens a shell tab: a plain login shell in a new Worktree of the
// Workspace (Result Branch sirb/<name>, name shell, shell-2, ... unless
// o.Name), state idle. o.CLI and o.Task are ignored. The watcher detects an
// Agent CLI the user starts in it.
func StartShell(o StartOpts) (Record, error) {
	o.CLI, o.Task = Shell, ""
	return start(o)
}

// StartTab opens a plain tab: a login shell in o.Dir ($HOME when empty), no
// git needed, no Worktree, branch or commits. It lives in Workspace Tabs
// (named shell, shell-2, ... unless o.Name) and starts idle, grouped under
// its Place. It is never refused for a Full laptop. o.CLI and o.Task are
// ignored. The watcher keeps Place and Dir following the shell's cd and
// detects an Agent CLI the user starts in it.
func StartTab(o StartOpts) (rec Record, err error) {
	dir := o.Dir
	if dir == "" {
		if dir, err = os.UserHomeDir(); err != nil {
			return Record{}, err
		}
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return Record{}, fmt.Errorf("%s is not a directory", dir)
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	if o.Name != "" && !nameRe.MatchString(o.Name) {
		return Record{}, fmt.Errorf("bad name %q: use lowercase letters, digits and hyphens", o.Name)
	}
	sirb := o.SirbPath
	if sirb == "" {
		if sirb, err = SirbBinary(); err != nil {
			return Record{}, err
		}
	}
	now := time.Now()
	rec = Record{
		Workspace: Tabs, CLI: Shell, Machine: "laptop", State: Idle,
		Dir: dir, Place: placeOf(dir), CreatedAt: now, UpdatedAt: now,
	}
	taken := func(n string) bool {
		_, err := os.Stat(config.RecordPath(Tabs, n))
		return err == nil
	}
	// Pick the name and claim it in one go, so two tabs opened at once
	// can't both be "shell".
	if err := WithLock(func() error {
		rec.Name = o.Name
		if rec.Name == "" {
			rec.Name = workspace.UniqueName(Shell, taken)
		} else if taken(rec.Name) {
			return fmt.Errorf("name %q is already taken by a tab", rec.Name)
		}
		return Save(rec)
	}); err != nil {
		return Record{}, err
	}
	pane, err := openWindow(o.Tmux, rec, sirb, nil, nil)
	if err != nil {
		return Record{}, errors.Join(err, Delete(rec.ID()))
	}
	rec.PaneID = pane
	return rec, nil
}

// placeOf is where a plain tab whose shell is in dir is grouped: the
// Workspace of the git repo dir is in (an Agent's Worktree counts as its
// Workspace), else dir's base name, "~" for $HOME.
func placeOf(dir string) string {
	real := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return p
	}
	dir = real(dir)
	if rel, err := filepath.Rel(real(filepath.Join(config.Home(), "w")), dir); err == nil &&
		rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return strings.Split(rel, string(filepath.Separator))[0]
	}
	if ws, err := workspace.Detect(dir); err == nil {
		return ws.Name
	}
	if home, err := os.UserHomeDir(); err == nil && real(home) == dir {
		return "~"
	}
	return filepath.Base(dir)
}

// workDir is where r's window opens: its Worktree, or a plain tab's Dir
// ($HOME when that is gone).
func (r Record) workDir() string {
	if r.Remote() {
		return r.Root // its Worktree is on the Machine
	}
	if !r.Plain() {
		return r.Worktree
	}
	if fi, err := os.Stat(r.Dir); err == nil && fi.IsDir() {
		return r.Dir
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return "/"
}

// start is Start and StartShell: a shell tab skips the adapter checks, is
// named after "shell" and starts idle.
func start(o StartOpts) (rec Record, err error) {
	note := o.Note
	if note == nil {
		note = func(string) {}
	}
	ws, err := workspace.Detect(o.Dir)
	if err != nil {
		return Record{}, err
	}
	cfg, err := config.LoadWorkspace(ws.Root)
	if err != nil {
		return Record{}, err
	}
	shell := o.CLI == Shell
	ctx := o.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if o.On == "" && !o.Force {
		o.On = config.Laptop
		g, err := config.LoadGlobal()
		if err != nil {
			return Record{}, err
		}
		if shell {
			// A shell tab always runs on the laptop; a busy laptop only warns.
			if l, err := laptopCandidate(); err == nil {
				g.Clouds = nil // never a Cloud Machine for a shell tab
				if _, why, _ := place.Choose(g, l, nil, nil); why != "" {
					note(why)
				}
			}
		} else if p, err := placeNew(g); err == nil {
			if p.Note != "" {
				note(p.Note)
			}
			if o.On, err = settle(ctx, o, g, p, note); err != nil {
				return Record{}, err
			}
		}
	} else if o.On != "" && o.On != config.Laptop && !shell {
		// --on <cloud account>: a Cloud Machine of that account.
		g, err := config.LoadGlobal()
		if err != nil {
			return Record{}, err
		}
		if _, isMachine := config.FindMachine(g, o.On); !isMachine {
			if _, isCloud := config.FindCloud(g, o.On); isCloud {
				if o.On, err = onAccount(ctx, o, g, o.On, note); err != nil {
					return Record{}, err
				}
			}
		}
	}
	var m config.Machine
	onMachine := o.On != "" && o.On != config.Laptop
	if onMachine {
		if m, err = machineFor(o.On); err != nil {
			return Record{}, err
		}
	}
	var ad adapter.Adapter
	if !shell {
		if ad, err = adapter.Get(o.CLI); err != nil {
			return Record{}, err
		}
		if _, err := exec.LookPath(ad.Binary()); err != nil && !onMachine && !OnHelper() {
			return Record{}, fmt.Errorf("%s is not installed or not on PATH", ad.Binary())
		}
	}
	sirb := o.SirbPath
	if sirb == "" {
		if sirb, err = SirbBinary(); err != nil {
			return Record{}, err
		}
	}

	taken := func(n string) bool {
		if _, err := os.Stat(config.RecordPath(ws.Name, n)); err == nil {
			return true
		}
		if err := exec.Command("git", "-C", ws.Root, "rev-parse", "--verify", "-q", "refs/heads/sirb/"+n).Run(); err == nil {
			return true
		}
		_, err := os.Stat(config.WorktreeDir(ws.Name, n))
		return err == nil
	}
	name := o.Name
	if name == "" {
		base := workspace.Slug(o.Task, 3)
		if shell {
			base = Shell
		}
		name = workspace.UniqueName(base, taken)
	} else {
		if !nameRe.MatchString(name) {
			return Record{}, fmt.Errorf("bad name %q: use lowercase letters, digits and hyphens", name)
		}
		if taken(name) {
			return Record{}, fmt.Errorf("name %q is already taken in this Workspace", name)
		}
	}

	base, err := gitx.Base(ws.Root)
	if err != nil {
		return Record{}, err
	}
	rec = Record{
		Workspace: ws.Name, Name: name, CLI: o.CLI, Task: o.Task, Machine: "laptop",
		Root: ws.Root, Worktree: config.WorktreeDir(ws.Name, name), Branch: "sirb/" + name,
		Base: base, State: Working, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if shell {
		rec.State = Idle
	}
	if onMachine {
		o.SirbPath = sirb
		return startRemote(o, m, ws, rec)
	}
	if err := gitx.AddWorktree(ws.Root, rec.Worktree, rec.Branch, base); err != nil {
		return Record{}, err
	}
	for _, f := range cfg.Sync.ExtraFiles {
		if err := copyExtra(ws.Root, rec.Worktree, f); err != nil {
			note("warning: not copying " + f + ": " + err.Error())
		}
	}
	if !shell && len(cfg.Permissions.Allow) > 0 && !ad.CanPreApprove() {
		note("note: " + ad.Name() + " can't pre-approve commands; it will ask for each one")
	}
	return Launch(o.Tmux, rec, sirb, nil)
}

// Launch saves r, whose Worktree gitx.AddWorktree has just made, and opens
// its tmux window with extraEnv added to its env (non-secret only: these
// become tmux -e args). Any failure undoes the
// Worktree, its branch and the record.
func Launch(c *tmux.Client, r Record, sirb string, extraEnv map[string]string) (rec Record, err error) {
	rec = r
	defer func() {
		if err != nil {
			err = errors.Join(err, rollback(rec))
			rec = Record{}
		}
	}()
	if err = Save(rec); err != nil {
		return rec, err
	}
	if rec.PaneID, err = openWindow(c, rec, sirb, extraEnv, nil); err != nil {
		return rec, err
	}
	return rec, nil
}

// openWindow opens rec's tmux window exactly as Start and Resume both need
// it: env for the Agent and its hooks, `sirb exec-agent` (`sirb exec-shell`
// for a shell tab) as the command, the pane tagged with the Agent. extraEnv adds to the env (Resume adds
// SIRB_RESUME=1). The new PaneID is saved together with apply's change to the
// record; an apply that returns false saves nothing, and the window is closed
// again (errStale). A failure after the window exists closes it again.
func openWindow(c *tmux.Client, rec Record, sirb string, extraEnv map[string]string, apply func(*Record) bool) (string, error) {
	tenv := map[string]string{"SIRB_AGENT": rec.ID(), "SIRB_BIN": sirb}
	for _, k := range []string{"SIRB_HOME", "SIRB_KEYCHAIN_SERVICE", "SIRB_TMUX_SOCKET", "SIRB_HELPER", "SIRB_SSH", "XDG_CONFIG_HOME", "PATH"} {
		if v := os.Getenv(k); v != "" {
			tenv[k] = v
		}
	}
	for k, v := range extraEnv {
		tenv[k] = v
	}
	verb := "exec-agent"
	if rec.CLI == Shell {
		verb = "exec-shell"
	} else if rec.Remote() {
		verb = "exec-remote"
	}
	cmd := []string{sirb, verb, rec.ID()}
	var pane string
	var err error
	if OnHelper() {
		// Its own session, so two attached laptops never switch each
		// other's window. A stopped Agent's session may linger with a dead
		// pane (remain-on-exit): replace it, but only if it is this Agent's.
		s := HelperSession(rec)
		if out, err := c.Run("list-panes", "-s", "-t", "="+s, "-F", "#{@sirb_agent}"); err == nil && strings.TrimSpace(out) == rec.ID() {
			c.Run("kill-session", "-t", "="+s)
		}
		pane, err = c.NewSession(s, rec.workDir(), cmd, tenv)
	} else {
		pane, err = c.NewWindow("agents", rec.ID(), rec.workDir(), cmd, tenv)
	}
	if err != nil {
		return "", err
	}
	if err := c.TagPane(pane, rec.ID()); err != nil {
		return "", errors.Join(err, c.Kill(pane))
	}
	stale := false
	if err := Update(rec.ID(), func(r *Record) {
		if stale = apply != nil && !apply(r); !stale {
			r.PaneID = pane
		}
	}); err != nil {
		return "", errors.Join(err, c.Kill(pane))
	}
	if stale {
		return "", errors.Join(errStale, c.Kill(pane))
	}
	return pane, nil
}

// errStale is openWindow's error when its apply found the record changed.
var errStale = errors.New("the record changed meanwhile")

// HelperSession is the tmux session of an Agent on a Machine Helper. "_"
// never appears in a name, so no two Agents share one.
func HelperSession(rec Record) string { return "a_" + rec.Workspace + "_" + rec.Name }

// configDir is where rec's .sirb.toml is read: its Root, or on a Machine
// Helper (whose Root is a bare repo) its Worktree.
func (r Record) configDir() string {
	if OnHelper() {
		return r.Worktree
	}
	return r.Root
}

// rollback undoes a Start that failed after AddWorktree. The branch was
// created moments ago for a name just confirmed free, so -D is safe.
func rollback(rec Record) error {
	var errs []error
	if err := os.Remove(config.RecordPath(rec.Workspace, rec.Name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
	}
	if err := os.RemoveAll(config.AgentDir(rec.Workspace, rec.Name)); err != nil {
		errs = append(errs, err)
	}
	if rec.Remote() { // its Worktree and branch are on the Machine
		return errors.Join(errs...)
	}
	if err := gitx.RemoveWorktree(rec.Root, rec.Worktree); err != nil {
		errs = append(errs, err)
	}
	if out, err := exec.Command("git", "-C", rec.Root, "branch", "-D", rec.Branch).CombinedOutput(); err != nil {
		errs = append(errs, fmt.Errorf("git branch -D %s: %w: %s", rec.Branch, err, strings.TrimSpace(string(out))))
	}
	return errors.Join(errs...)
}

// mergeEnv returns base with the keys of extra replaced (not duplicated),
// extra appended in sorted order.
func mergeEnv(base []string, extra map[string]string) []string {
	out := make([]string, 0, len(base)+len(extra))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if _, dup := extra[k]; !dup {
			out = append(out, kv)
		}
	}
	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+extra[k])
	}
	return out
}

// setupFailure describes a failed setup command and the exit code to use.
func setupFailure(err error) (msg string, code int) {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return "setup failed (exit 1)", 1
	}
	if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return fmt.Sprintf("setup failed (signal %s)", ws.Signal()), 128 + int(ws.Signal())
	}
	return fmt.Sprintf("setup failed (exit %d)", ee.ExitCode()), ee.ExitCode()
}

// mustRel is filepath.Rel, or ".." when there is none.
func mustRel(base, p string) string {
	r, err := filepath.Rel(base, p)
	if err != nil {
		return ".."
	}
	return r
}

// extraFileOK checks one extra_files path: inside root and a regular file.
// It returns the file's absolute path.
func extraFileOK(root, rel string) (abs string, err error) {
	clean := filepath.Clean(rel)
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("path must be inside the Workspace")
	}
	abs = filepath.Join(root, clean)
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		rroot, err := filepath.EvalSymlinks(root)
		if err != nil {
			return "", err
		}
		if !filepath.IsLocal(mustRel(rroot, real)) {
			return "", errors.New("path must be inside the Workspace")
		}
	}
	info, err := os.Stat(abs)
	if errors.Is(err, os.ErrNotExist) {
		return "", errors.New("file does not exist")
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("not a regular file")
	}
	return abs, nil
}

// copyExtra copies one extra_files path from root into the Worktree.
func copyExtra(root, worktree, rel string) error {
	abs, err := extraFileOK(root, rel)
	if err != nil {
		return err
	}
	src, err := os.Open(abs)
	if err != nil {
		return err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	dst := filepath.Join(worktree, filepath.Clean(rel))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, src); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// getLogin reads the saved Provider Login. Tests replace it.
var getLogin = logins.Get

// loginEnv returns the env vars holding the CLI's Provider Login, or nothing.
// With SIRB_LOGIN_SOCK set (a remote Agent) it is taken from the Machine
// Helper's one-shot socket; failing that is fatal, so the CLI never runs
// without it. Otherwise, off a Machine Helper, it is the keychain's: with no
// saved login the CLI runs with the user's own environment, and an
// unavailable keychain is warned about on stderr, not fatal.
func loginEnv(cli string, stderr io.Writer) (map[string]string, error) {
	if sock := os.Getenv("SIRB_LOGIN_SOCK"); sock != "" {
		env, err := handoff.Receive(sock)
		if err != nil {
			return nil, fmt.Errorf("taking the Provider Login: %w", err)
		}
		return env, nil
	}
	if OnHelper() {
		return nil, nil
	}
	name, secret, ok, err := getLogin(cli)
	if err != nil {
		fmt.Fprintf(stderr, "warning: keychain unavailable (%v); starting %s without a saved login\n", err, cli)
		return nil, nil
	}
	if ok && name != "" {
		return map[string]string{name: secret}, nil
	}
	return nil, nil
}

// Exec prepares and replaces this process with the Agent's CLI. It runs
// inside the Agent's tmux pane. SIRB_RESUME=1 resumes the CLI's last session.
// On a failed setup it prints the fix and exits with the setup's exit code.
func Exec(id string) error {
	rec, err := Load(id)
	if err != nil {
		return err
	}
	ad, err := adapter.Get(rec.CLI)
	if err != nil {
		return err
	}
	cfg, err := config.LoadWorkspace(rec.configDir())
	if err != nil {
		return err
	}
	sirb, err := Binary()
	if err != nil {
		return err
	}
	penv, pargs, err := ad.Prepare(config.AgentDir(rec.Workspace, rec.Name), rec.Root, rec.Worktree, cfg.Permissions.Allow, sirb)
	if err != nil {
		return err
	}
	extra := map[string]string{}
	for k, v := range penv {
		extra[k] = v
	}
	login, err := loginEnv(rec.CLI, os.Stderr)
	if err != nil {
		return err
	}
	for k, v := range login {
		extra[k] = v
	}
	env := mergeEnv(os.Environ(), extra)
	argv := ad.Command(rec.Task, os.Getenv("SIRB_RESUME") == "1", pargs)
	inDC := false
	// Only on an Owned Machine: on the laptop .devcontainer is ignored, and
	// the Agent runs with the user's own CLI logins and Profile.
	if OnHelper() && hasDevcontainerConfig(rec.Worktree) {
		if inDC = devcontainer(rec.Worktree); !inDC {
			fmt.Println("dev container found but devcontainer/docker is missing; running on the Machine")
		}
	}
	if rec.Container != inDC {
		if err := Update(rec.ID(), func(r *Record) { r.Container = inDC }); err != nil {
			return err
		}
	}
	if inDC {
		return execInContainer(cfg, rec, ad, argv, env, login, penv)
	}
	runSetup(cfg, rec)

	bin, err := findBinary(argv[0])
	if err != nil && OnHelper() {
		// After the login handoff, so a slow install can't use up its
		// timeout; run with the plain env, never the Provider Login.
		bin, err = installCLI(ad, rec)
	}
	if err != nil {
		return fmt.Errorf("%s is not installed or not on PATH", argv[0])
	}
	if err := os.Chdir(rec.Worktree); err != nil {
		return err
	}
	return syscall.Exec(bin, argv, env)
}

// runSetup runs the Workspace's setup command in the Worktree, if it has
// one. On failure it prints the fix and exits with the setup's exit code.
func runSetup(cfg config.Workspace, rec Record) {
	if cfg.Setup == "" {
		return
	}
	c := exec.Command("sh", "-c", cfg.Setup)
	c.Dir = rec.Worktree
	c.Stdout, c.Stderr, c.Stdin = os.Stdout, os.Stderr, os.Stdin
	if err := c.Run(); err != nil {
		msg, code := setupFailure(err)
		fmt.Printf("%s; fix .sirb.toml and run: sirb resume %s\n", msg, rec.ID())
		os.Exit(code)
	}
}

// ExecShell runs the Workspace's setup, then replaces this process with the
// user's login shell ($SHELL, else /bin/sh) in the shell tab's Worktree. A
// plain tab has no setup; its shell starts in Dir ($HOME when that is gone).
// It runs inside the tab's tmux pane.
func ExecShell(id string) error {
	rec, err := Load(id)
	if err != nil {
		return err
	}
	if !rec.Plain() {
		cfg, err := config.LoadWorkspace(rec.configDir())
		if err != nil {
			return err
		}
		runSetup(cfg, rec)
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	bin, err := exec.LookPath(shell)
	if err != nil {
		return fmt.Errorf("shell %s: %w", shell, err)
	}
	if err := os.Chdir(rec.workDir()); err != nil {
		return err
	}
	return syscall.Exec(bin, []string{bin, "-l"}, os.Environ())
}

// findBinary looks name up in PATH, then where the CLIs' user-space
// installers put it.
func findBinary(name string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	if home, err := os.UserHomeDir(); err == nil {
		for _, d := range []string{".local/bin", ".opencode/bin"} {
			p := filepath.Join(home, d, name)
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
				return p, nil
			}
		}
	}
	return "", exec.ErrNotFound
}

// installCLI installs ad's CLI in the pane, visibly. SIRB_TEST_INSTALL
// replaces the command in tests. On failure it prints the fix and exits 1.
func installCLI(ad adapter.Adapter, rec Record) (string, error) {
	cmd := ad.Install()
	if t := os.Getenv("SIRB_TEST_INSTALL"); t != "" {
		cmd = t
	}
	fmt.Printf("%s is not installed; installing: %s\n", ad.Binary(), cmd)
	c := exec.Command("sh", "-c", cmd)
	c.Stdout, c.Stderr, c.Stdin = os.Stdout, os.Stderr, os.Stdin
	err := c.Run()
	if err == nil {
		var bin string
		if bin, err = findBinary(ad.Binary()); err == nil {
			return bin, nil
		}
	}
	host, _ := os.Hostname()
	fmt.Printf("could not install %s; install it on %s and run: sirb resume %s\n", ad.Binary(), host, rec.ID())
	os.Exit(1)
	return "", err
}

// execInContainer starts the dev container, runs setup and replaces this
// process with `docker exec` of the CLI in it. Env values reach docker through
// its own environment, never its arguments. Hooks can't reach sirb in the
// container, so the record is marked Container (by Exec) and the screen is
// watched instead.
func execInContainer(cfg config.Workspace, rec Record, ad adapter.Adapter, argv, env []string, login, penv map[string]string) error {
	up, err := devcontainerUp(rec)
	if err == nil {
		err = installInContainer(up, ad)
	}
	if err != nil {
		fmt.Printf("%v; fix the dev container and run: sirb resume %s\n", err, rec.ID())
		os.Exit(1)
	}
	if cfg.Setup != "" {
		c := inContainer(up, cfg.Setup, true)
		c.Stdout, c.Stderr, c.Stdin = os.Stdout, os.Stderr, os.Stdin
		if err := c.Run(); err != nil {
			msg, code := setupFailure(err)
			fmt.Printf("%s; fix .sirb.toml and run: sirb resume %s\n", msg, rec.ID())
			os.Exit(code)
		}
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		return err
	}
	return syscall.Exec(docker, dockerExecArgs(up.ContainerID, up.RemoteWorkspaceFolder, up.RemoteUser, argv, login, penv), env)
}

// FindBinary is findBinary for other packages.
func FindBinary(name string) (string, error) { return findBinary(name) }
