# sirb wave 2: Owned Machines. Implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** sirb runs Agents on the user's own servers over SSH as well as on the laptop. Placement picks the Machine; Checkpoints keep work safe; `lost` Agents restart elsewhere. Agent Profiles, Extra Files and dev containers follow the Agent.

**Architecture:** An Owned Machine runs the same `sirb` binary as its **Machine Helper**, in `~/.sirb/bin/sirb`. The helper has its own private tmux server, records and `sirb watch`, so a remote Agent keeps running, commits and checkpoints while the laptop sleeps. The laptop drives it with `ssh <target> ~/.sirb/bin/sirb helper <verb>`. All such calls share one multiplexed connection per Machine (ControlMaster) and take JSON on stdin and stdout. A remote Agent's local tmux window runs `sirb exec-remote <id>`, which is `ssh -t` into the helper's tmux session for that Agent, so it shows in the dashboard like any pane. The local `sirb watch` polls each Machine that has Agents with `helper status`. From that it updates local records (State, title, Usage cache), fetches Result Branches and Checkpoints, and marks Agents `lost` when the Machine stops answering. Code travels with git over SSH into one bare repo per Workspace per Machine (ADR-0002). Provider Logins travel on ssh stdin and reach the Agent through a one-shot unix socket, never touching remote disk or any process's arguments.

**Tech Stack:** Go 1.26, existing deps only. The system `ssh`, `rsync` and `git` on both ends. tmux ≥ 3.3 and git ≥ 2.40 on the Machine. `devcontainer` CLI + Docker for dev containers.

**Spec:** `docs/design.md` (§7.2, 7.3, 7.4, 7.5, 7.6, 7.7a, 7.7b, 7.9, 8, 10, 13) and glossary `CONTEXT.md`. Use glossary terms exactly in identifiers, UI text and messages.

## Global Constraints

- Machines: Linux or macOS, amd64 or arm64 (spec §5).
- Placement Policy (spec §7.3): Local Machine first, unless it is **Full** or Headroom would be violated. Then **Owned Machines** in the order listed, skipping Full ones and ones at their **Agent Limit**. Wave 2 has no cloud, so when nothing has room the Agent goes on the laptop with a warning (wave 1 behavior). `--on <machine>` overrides. Placement happens only at start; running Agents are never moved.
- Full = memory ≥ 80% or disk ≥ 80% or CPU ≥ 80%, each configurable (`config.Global.Full`). Headroom: the laptop is skipped when available memory < `Headroom.MemoryGB` (default 4) + 3 GB (one Agent's estimate).
- **Owned Machines are never stopped, deleted or reconfigured** by sirb. System-wide installs (git, tmux, Docker) need the user's yes at a prompt (spec §7.6, §7.7, §10).
- Provider Logins: keychain locally, env vars remotely. Never on remote disk, never in any process's arguments (local or remote), never shared (spec §7.5, §10).
- Extra Files travel only when listed in `.sirb.toml` `[sync] extra_files` (spec §7.9, §10).
- **Checkpoint**: every 5 minutes and on every `done`/`blocked`, a commit of the Worktree to the hidden ref `refs/sirb/checkpoints/<agent>`. It never moves the Result Branch. It is fetched to the Local Machine whenever the Machine is reachable (spec §7.7a).
- A Machine that has not answered for **60 s** turns its non-stopped Agents `lost`. When it answers again they take their real State back. `r` on a `lost` Agent restarts it from its latest Checkpoint on a Machine chosen by Placement, **with its CLI conversation**: the Agent picks up where it was, not from a fresh session.
- Agent Profiles sync by default; MCP servers whose config has `env` or `headers` sync only when named in global config `[sync] mcp = [...]` (spec §7.7b).
- Machine names: lowercase letters, digits, hyphens; `laptop` is reserved. Global config holds them (spec §7.9):

  ```toml
  [[machines]]
  name = "homebox"
  ssh = "me@192.168.1.20"
  max_agents = 3   # 0 = no Agent Limit
  ```
- Every new command has `--json` output (spec §8). New helper-only verbs are hidden.
- Everything stays testable without a real server: `SIRB_SSH` names the ssh binary (default `ssh`). Tests point it at a fake that runs the remote command locally with `HOME` set to a temp "remote home" (Task 2).

## Review Focus

1. **The laptop sleeps or loses Wi-Fi.** Remote Agents must keep running. On wake they must not flash `lost` because of the first failed poll. After a real outage they must come back to their real State without the user doing anything. Test: Task 8 `TestUnreachableThenBack`.
2. **A secret leaking on the server.** After a remote Agent starts, the Provider Login's value must be absent from every file under the remote home, from `tmux show-environment`, and from the `ps` arguments of every process sirb started. Test: Task 5 `TestRemoteLoginNeverOnDiskOrArgs`.
3. **A server sirb can't use.** No git, old tmux, a password prompt, an unknown host key, or an OS/arch with no sirb build should each give a one-line error at `sirb machine add` that says what to do, never a hang. Test: Task 3 `TestAddReportsWhatIsMissing`.
4. **Quoting across ssh.** Task text, names and paths with spaces, quotes, `$` and `;` must arrive on the server unchanged and never run as shell. Test: Task 2 `TestRunKeepsArgsIntact`.
5. **Diff, merge or rm of a remote Agent while its Machine is down.** `d` and `m` work from the last fetched Result Branch and say how old it is. `sirb rm` refuses unless `--force`, because the remote Worktree can't be checked. Test: Task 8 `TestDiffWhileUnreachable`.

Out of scope (wave 3 or later): Cloud Machines and spend; the launchd/systemd background server. `sirb watch` keeps owning SSH polling in wave 2. It already lives exactly as long as the local windows of remote Agents do.

---

### Task 1: Machines in global config, `sirb machine add/ls/rm`

**Files:**
- Modify: `internal/config/config.go`
- Create: `internal/config/machines.go`, `internal/cli/machine.go`
- Test: `internal/config/machines_test.go`, `internal/cli/machine_test.go`

**Interfaces:**
- Produces:
  - `config.Laptop = "laptop"`
  - `type Machine struct { Name string \`toml:"name"\`; SSH string \`toml:"ssh"\`; MaxAgents int \`toml:"max_agents"\` }`
  - `Global.Machines []Machine \`toml:"machines"\``
  - `Global.Sync struct{ MCP []string \`toml:"mcp"\` } \`toml:"sync"\``
  - `config.FindMachine(g Global, name string) (Machine, bool)`
  - `config.AddMachine(m Machine) error`
  - `config.RemoveMachine(name string) error`
  - CLI: `sirb machine add <name> --ssh <target> [--max-agents N]`, `sirb machine ls`, `sirb machine rm <name>`. Task 3 adds checks and install to `add`.

- [ ] **Step 1: Write the failing tests.**
  - `TestAddMachineKeepsComments` writes a config with a comment and `[full] memory = 70`. It calls `AddMachine({homebox, me@h, 3})` and asserts three things: the file still has the comment, `LoadGlobal` returns the machine, and `Full.Memory == 70`.
  - `TestRemoveMachine` adds two machines, removes the first, and asserts only the second is left and the comment survives.
  - `TestMachineNameRules` asserts errors for `laptop`, `Home Box` and a duplicate.
  - `TestMachineLsJSON` asserts that `sirb machine ls --json` decodes to `[{"name":"homebox","ssh":"me@h","max_agents":3}]`.
- [ ] **Step 2:** Run `go test ./internal/config ./internal/cli -run 'Machine'`. Expected: FAIL.
- [ ] **Step 3:** Implement. `AddMachine` appends a `[[machines]]` block as text, and `RemoveMachine` deletes the block whose `name` line matches (up to the next `[` header or EOF). This keeps the user's comments, which the TOML encoder would drop. Both re-parse the result with `LoadGlobal` and refuse to write a file that no longer parses. Machine names follow `nameRe` from `internal/agent`; copy the regexp, don't import it.
- [ ] **Step 4:** Run the tests. Expected: PASS.
- [ ] **Step 5:** Commit `feat: Machines in global config; sirb machine add/ls/rm`.

### Task 2: SSH transport and a fake ssh for tests

**Files:**
- Create: `internal/remote/ssh.go`, `internal/testenv/fakessh.go`
- Test: `internal/remote/ssh_test.go`

**Interfaces:**
- Produces:
  - `type remote.Conn struct { Name, Target string }`
  - `remote.Dial(m config.Machine) Conn`
  - `(c Conn) Args(tty bool, argv ...string) []string`: the full ssh argv. `-o ControlMaster=auto -o ControlPath=$SIRB_HOME/ssh/%C -o ControlPersist=10m -o BatchMode=yes -o ConnectTimeout=10 -o StrictHostKeyChecking=accept-new`, plus `-tt` when `tty`. Then `Target`, then `argv` shell-quoted into one remote command string.
  - `(c Conn) Run(stdin io.Reader, argv ...string) (string, error)`: stdout. The error carries the trimmed stderr and names the Machine.
  - `(c Conn) GitSSH() string`: the `GIT_SSH_COMMAND` value with the same `-o` options.
  - `(c Conn) Rsync(args ...string) error`: `rsync -e <GitSSH()> args...`.
  - `remote.SSHBinary()`: `$SIRB_SSH`, else `ssh`.
  - `testenv.FakeSSH(t) (remoteHome string)` writes an executable `ssh` into a temp dir and sets `SIRB_SSH` to it. The fake skips `-o X`/`-t`/`-tt` options and the target, then runs the remaining words with `sh -c`. It runs them in `remoteHome` with `HOME=remoteHome`, `SIRB_HOME` unset, `TMUX` unset, and `SIRB_TMUX_SOCKET=sirb-remote-<base(remoteHome)>`. It ends with a `t.Cleanup` that kills that tmux server.
- Consumes: `config.FindMachine` (Task 1).

- [ ] **Step 1: Write the failing tests.**
  - `TestRunKeepsArgsIntact`: with `FakeSSH`, `Run(nil, "printf", "%s\n", "it's", "a \"b\" $HOME; rm -rf /", "é✳")` returns exactly those three words, one per line.
  - `TestRunUsesRemoteHome`: `Run(nil, "sh", "-c", "echo $HOME")` returns `remoteHome`.
  - `TestRunErrorNamesMachine`: `Run(nil, "sh", "-c", "echo boom >&2; exit 3")` returns an error containing `homebox` and `boom`.
  - `TestArgsOptions`: `Args(true, "x")` contains `BatchMode=yes`, `-tt` and `ControlPath=` under `SIRB_HOME`.
- [ ] **Step 2:** Run `go test ./internal/remote`. Expected: FAIL.
- [ ] **Step 3:** Implement. `Run` creates `$SIRB_HOME/ssh` with mode 0700 before the first call, since ssh refuses a ControlPath in a world-writable dir.
- [ ] **Step 4:** Run. Expected: PASS.
- [ ] **Step 5:** Commit `feat: ssh transport with connection sharing; fake ssh for tests`.

### Task 3: `machine add` checks the server and installs the Machine Helper

**Files:**
- Create: `internal/remote/install.go`
- Modify: `internal/cli/machine.go`
- Test: `internal/remote/install_test.go`, `internal/cli/machine_test.go`

**Interfaces:**
- Produces:
  - `type remote.Info struct { OS, Arch, Git, Tmux, Helper string }`
  - `remote.Probe(c Conn) (Info, error)`: one ssh call (`uname -sm; git --version; tmux -V; ~/.sirb/bin/sirb version`). Missing tools come back as `""`.
  - `remote.Missing(i Info) []string`: the problems, each a line that says what to do. Covers no git, git < 2.40, no tmux, tmux < 3.3, and an OS other than Linux/Darwin.
  - `remote.InstallHelper(c Conn, i Info, version string) error`
  - `remote.HelperPath = ".sirb/bin/sirb"` (relative to the remote home)
  - `sirb machine add` gains `--helper <path>`, and `sirb machine ssh <name> [command...]` opens a tab running `ssh -t` (the fallback for logging in to a CLI on that Machine, spec §7.5).
- Consumes: `Conn` (Task 2), `config.AddMachine` (Task 1).

- [ ] **Step 1: Write the failing tests.**
  - `TestAddReportsWhatIsMissing` makes a fake remote with `PATH` lacking git, then one with a `tmux` script that prints `tmux 3.2`. It asserts that `sirb machine add` fails with one line naming the tool and version, and that nothing is written to config.
  - `TestAddUnreachable` sets `SIRB_SSH` to a script that prints `Permission denied (publickey)` and exits 255. It asserts an error containing `ssh me@h` and `without a password prompt`.
  - `TestAddInstallsHelper` uses `FakeSSH` and asserts three things: `remoteHome/.sirb/bin/sirb version --json` reports the local `cli.Version`, the machine is in config, and `--json` output has `{"name","ssh","os","arch"}`.
  - `TestInstallSourceForOtherArch`: a Probe saying `linux/riscv64` with no `--helper` gives an error containing `--helper`.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement `InstallHelper`. The binary comes from the first of:
  - `--helper`;
  - the running binary when OS/arch match;
  - `$SIRB_HOME/bin/sirb-<os>-<arch>`;
  - the release asset `https://github.com/sirbhq/sirb/releases/download/<version>/sirb_<version-without-v>_<os>_<arch>.tar.gz` (goreleaser's name; fails while the repo is private, so the error names `--helper`).

  It is uploaded with `Run(file, "sh", "-c", "mkdir -p ~/.sirb/bin && cat > ~/.sirb/bin/sirb.new && chmod 755 ~/.sirb/bin/sirb.new && mv ~/.sirb/bin/sirb.new ~/.sirb/bin/sirb")` and skipped when `Info.Helper` already equals `version`.

  When git or tmux is missing and the server has `apt-get`, `dnf` or `brew`, `add` asks `install git tmux with "<cmd>"? [y/N]`. On yes it runs the command over `ssh -tt`, so sudo can prompt (spec §7.6: system-wide installs need a yes). Any other answer exits with the `Missing` lines.
- [ ] **Step 4:** Run. Expected: PASS.
- [ ] **Step 5:** Commit `feat: machine add checks the server and installs the Machine Helper`.

### Task 4: Helper side: `sirb helper start/status/stop/resume/rm/attach`

**Files:**
- Create: `internal/helper/helper.go`, `internal/cli/helper.go`, `internal/cli/exec_remote.go`
- Modify: `internal/tmux/conf.go` (`HelperConf`), `internal/agent/start.go`, `internal/agent/observe.go`, `internal/notify` (off under `SIRB_HELPER=1`)
- Test: `internal/helper/helper_test.go`

**Interfaces:**
- Produces:
  - `type helper.StartReq struct { Workspace, Name, CLI, Task, Branch, Base string; Login map[string]string; Resume bool }`, read as JSON on stdin.
  - `type helper.AgentStatus struct { ID string; State agent.State; Detected, Title string; SubAgents int; CPU float64; MemMB int; Tokens *usage.Tokens }`
  - `type helper.Status struct { Machine usage.MachineStatus; Agents []AgentStatus; Version string }`
  - CLI (hidden): `sirb helper start` (stdin StartReq), `sirb helper status` (stdout Status), `sirb helper stop|resume|rm <id>`, `sirb helper attach <id>`. Each runs with `SIRB_HELPER=1`.
  - `tmux.HelperConf(sirb string) string`: `remain-on-exit on`, `mouse on`, `status off`, `prefix None`, every key unbound. Nested inside the dashboard, the inner tmux is invisible: no prefix, no bar.
  - Remote Worktree: `~/.sirb/w/<ws>/<agent>`, made by `git worktree add -b <Branch> <path> <Base>` in the bare repo `~/.sirb/repos/<ws>.git` (Task 6 creates and fills it). Each Agent has its own tmux **session** `a-<ws>-<agent>`, so two laptops' attach clients never switch each other's window.
  - `sirb exec-remote <id>` (local, hidden) runs `ssh -tt <target> ~/.sirb/bin/sirb helper attach <id>` with `syscall.Exec`.
  - `Record.Remote() bool`: `Machine != "" && Machine != config.Laptop`. Remote records on the helper leave `Machine` empty.
- Consumes: `agent.Exec`/`ExecShell`, `Watcher` and `tmux.Client` unchanged, and the handoff from Task 5 for `Login` (until Task 5, `start` rejects a non-empty `Login`).

- [ ] **Step 1: Write the failing tests** (they call the helper's Go API directly against a temp `SIRB_HOME`, with no ssh):
  - `TestHelperStartRunsAgent` uses a fake `claude` script on PATH that prints `fake claude working` and sleeps. Given a bare repo holding Base, it asserts that the session `a-ws-a` exists, its pane shows the text, the remote record's Worktree is on branch `sirb/a`, and `Status().Agents[0].State == working`.
  - `TestHelperStopResumeRm` asserts stop gives `stopped`, resume gives `working` in the same Worktree, and rm removes the session, the Worktree, the branch in the bare repo and the record.
  - `TestHelperConfHasNoPrefix` asserts that `list-keys -T prefix` on a server started with `HelperConf` is empty, and that `status` is off.
  - `TestHelperNoNotifications`: with `SIRB_HELPER=1`, a `blocked` transition does not call `notify.Send`.
- [ ] **Step 2:** Run `go test ./internal/helper`. Expected: FAIL.
- [ ] **Step 3:** Implement on top of `agent.Start`'s pieces, not beside them. Split `start` into Worktree creation and `openWindow`, so the helper reuses `openWindow` with session `a_<ws>_<agent>`. `Exec` loads `.sirb.toml` from the Worktree when the record has no Root on disk (remote records set `Root` to the bare repo). The helper's tmux client uses `HelperConf` and `WatchCmd = [sirb, "watch"]`. Its watcher commits and checkpoints exactly as on the laptop.
- [ ] **Step 4:** Run. Expected: PASS.
- [ ] **Step 5:** Commit `feat: Machine Helper runs Agents in its own tmux`.

### Task 5: Provider Login handoff, memory only

**Files:**
- Create: `internal/handoff/handoff.go`
- Modify: `internal/helper/helper.go`, `internal/agent/start.go` (`loginEnv`)
- Test: `internal/handoff/handoff_test.go`, `internal/helper/login_test.go`

**Interfaces:**
- Produces:
  - `handoff.Serve(env map[string]string, timeout time.Duration) (sock string, done <-chan error, err error)`: a unix socket in a fresh 0700 dir under `$XDG_RUNTIME_DIR` (else `os.TempDir()`). It answers one connection from the same uid with `env` as JSON, then removes the socket and dir. It gives up after `timeout`.
  - `handoff.Receive(sock string) (map[string]string, error)`
  - Exec: when `SIRB_LOGIN_SOCK` is set, `loginEnv` returns `Receive(sock)` instead of reading the keychain.
- Consumes: `helper start`/`resume` read `Login` from stdin, call `Serve(Login, 30*time.Second)`, put `SIRB_LOGIN_SOCK` in the window env and wait for `done` before exiting.

- [ ] **Step 1: Write the failing tests.**
  - `TestHandoffOnce`: the first `Receive` gets the env and a second one fails. After that the socket path and its dir are gone.
  - `TestHandoffTimeout`: when nobody connects, `done` reports an error within the timeout and the dir is gone.
  - `TestRemoteLoginNeverOnDiskOrArgs`: helper start with `Login{"ANTHROPIC_API_KEY": "sk-test-SECRET123"}`, the fake claude printing `$ANTHROPIC_API_KEY | wc -c`. It asserts:
    1. the pane shows the right length;
    2. `grep -r SECRET123 <SIRB_HOME and remote home>` finds nothing;
    3. `tmux show-environment -g` and every session's environment lack it;
    4. `ps -axo args` lacks it.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run. Expected: PASS.
- [ ] **Step 5:** Commit `feat: Provider Logins reach remote Agents through a one-shot socket`.

### Task 6: Code transport: push the base, fetch the results

**Files:**
- Create: `internal/remote/git.go`
- Test: `internal/remote/git_test.go`

**Interfaces:**
- Produces:
  - `remote.RepoPath(ws string) string`: `.sirb/repos/<ws>.git`, relative to the remote home.
  - `remote.PushBase(c Conn, root, ws, agent, base string) error`: `git init --bare` on the Machine if missing, then `git push <c.Target>:<RepoPath> <base>:refs/sirb/base/<agent>` with `GIT_SSH_COMMAND=c.GitSSH()`. The base may be a temporary commit of uncommitted changes that no local branch holds, which is why it is pushed by hash.
  - `remote.FetchResults(c Conn, root, ws, agent string) (fetchedAt time.Time, err error)`: fetches `+refs/heads/sirb/<agent>:refs/heads/sirb/<agent>` and `+refs/sirb/checkpoints/<agent>:refs/sirb/checkpoints/<agent>` into the local repo. A missing checkpoint ref is not an error. The time is stored in `$SIRB_HOME/agents/<ws>/<agent>.d/fetched`.
- Consumes: `Conn` (Task 2).

- [ ] **Step 1: Write the failing tests** (FakeSSH):
  - `TestPushBaseWithUncommittedChanges`: a repo with a dirty file, `gitx.Base`, then `PushBase`. The remote bare repo has `refs/sirb/base/a` == base, and its tree contains the dirty file.
  - `TestFetchResults`: a commit made on `sirb/a` in the remote bare repo's worktree, then `FetchResults`. Local `sirb/a` equals that commit. A second fetch after a remote amend (force) also succeeds.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement with `gitx.run`'s style (exported helper if needed, with an env slice).
- [ ] **Step 4:** Run. Expected: PASS.
- [ ] **Step 5:** Commit `feat: git over SSH to a bare repo per Workspace per Machine`.

### Task 7: `sirb new --on <machine>` starts a remote Agent

**Files:**
- Modify: `internal/agent/start.go`, `internal/cli/new.go`, `internal/cli/shell.go`
- Create: `internal/agent/remote.go`
- Test: `internal/agent/remote_test.go`

**Interfaces:**
- Produces:
  - `StartOpts.On string`: "" means Placement (Task 10); until then "" means laptop.
  - `agent.startRemote(o StartOpts, m config.Machine, ws workspace.Workspace, rec Record) (Record, error)`. In order: `PushBase` → Extra Files (Task 12 hook point: `syncExtra(c, ws.Root, rec)`) → Agent Profile (Task 13 hook point: `syncProfile(c, cli)`) → `helper start` with the StartReq, whose `Login` comes from the keychain via `loginEnv` → `openWindow` locally with verb `exec-remote`. The local record has `Machine = m.Name`, `Root` = the local repo, `Worktree` = the remote path, `Branch`/`Base` as on the laptop. A failure after `helper start` runs `helper rm`.
  - `transition` skips `gitx.CommitAll` for `Remote()` records (the helper commits there).
  - `sirb shell --on <machine>` is refused with `shell tabs run on the laptop; use: sirb machine ssh <machine>`.
- Consumes: Tasks 2, 4, 5, 6.

- [ ] **Step 1: Write the failing tests** (FakeSSH, helper installed by building the binary as in `TestHookBinaryIsSilentAndExitsZero`, fake claude):
  - `TestNewOnMachine`: `sirb new claude "fix it" --on homebox` gives a local record with `Machine == "homebox"`. The local pane shows the remote `fake claude working` through the attach. `sirb ls --json` shows machine `homebox`.
  - `TestNewOnUnknownMachine`: an error naming `sirb machine ls`.
  - `TestNewOnMachineRollsBack`: a fake helper that fails `start`. No local record, no remote session.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement. The `exec-remote` window's env holds no secrets: the login went over the `helper start` ssh stdin.
- [ ] **Step 4:** Run. Expected: PASS.
- [ ] **Step 5:** Commit `feat: start Agents on Owned Machines with --on`.

### Task 8: Local watcher follows remote Agents; stop, resume, rm, diff, merge route to the Machine

**Files:**
- Create: `internal/agent/follow.go`
- Modify: `internal/agent/observe.go`, `internal/agent/manage.go`, `internal/cli/diff.go`, `internal/cli/merge.go`, `internal/cli/watch.go`
- Test: `internal/agent/follow_test.go`

**Interfaces:**
- Produces:
  - `type Follower struct{ ... }` with `(f *Follower) Follow(c *tmux.Client, now time.Time) error`, called by `sirb watch` every pass. It polls each Machine that has non-stopped remote records at most every 3 s with `helper status`. On each poll it:
    1. caches the Status in `$SIRB_HOME/machines/<name>.json` with `polled_at`;
    2. applies each Agent's State through `transition` (so `blocked` notifies), plus SubAgents, Detected, and Title unless `TitleSet`;
    3. runs `FetchResults` on every change to `done`/`blocked` and every 5 min;
    4. respawns a dead local `exec-remote` pane when the Machine answers.
  - Unanswered for 60 s → non-stopped records become `lost`. An answer → each takes the State reported.
  - `agent.MachineStatus(name string) (helper.Status, time.Time, bool)` reads the cache; Task 10 and the sidebar use it.
  - `Stop`, `Resume`, `Remove` on a `Remote()` record call `helper stop|resume|rm` (Resume re-sends the login). `Remove` fetches first, and refuses `--force`-less when unreachable. `sirb diff` and `sirb merge` call `FetchResults` first; when that fails they use the local branch and print `homebox is unreachable; showing the work fetched <N> min ago`.
- Consumes: Tasks 4, 6, 7.

- [ ] **Step 1: Write the failing tests** (the Follower driven with a fake clock and a stub poll function, so no ssh):
  - `TestFollowAppliesState`: stub statuses `working` → `blocked`. The local record becomes `blocked`, `send` is called once, and `FetchResults` is called once.
  - `TestUnreachableThenBack`: a poll error at t=0 and t=30s leaves the State unchanged. At t=61s it is `lost`. A successful poll reporting `done` at t=90s gives `done`.
  - `TestDeadAttachPaneRespawned`: killing the local pane of a remote Agent gives a new pane running `exec-remote`, and the State is not `stopped`.
  - `TestDiffWhileUnreachable` (cli, FakeSSH with the remote home removed): `sirb diff a` prints the local branch's diff and the `unreachable` line. `sirb rm a` fails without `--force`.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement. `Watcher.Observe` skips `Remote()` records; the Follower owns them.
- [ ] **Step 4:** Run. Expected: PASS.
- [ ] **Step 5:** Commit `feat: follow remote Agents; lost after 60s unanswered`.

### Task 9: Checkpoints to `refs/sirb/checkpoints/<agent>`

**Files:**
- Modify: `internal/gitx/gitx.go`, `internal/agent/observe.go`, `internal/adapter/*.go` (`SaveSession`)
- Test: `internal/gitx/gitx_test.go`, `internal/agent/observe_test.go`

**Interfaces:**
- Produces:
  - `gitx.CheckpointRef(worktree, agent string) (sha string, changed bool, err error)`. It writes the Worktree's full state, untracked non-ignored files included, as a commit whose parent is `HEAD`. It uses a temporary index (`GIT_INDEX_FILE`), `add -A`, `write-tree` and `commit-tree`, then `update-ref refs/sirb/checkpoints/<agent>`. When the tree equals the ref's current tree it writes nothing (`changed == false`). It leaves the branch, the real index and the files untouched. It takes `lockWorktree`.
  - The Watcher (laptop and helper alike) checkpoints each non-plain, non-stopped Agent every 5 min and inside `transition` on `done`/`blocked`.
  - Each Adapter gets `SaveSession(home, worktree string) (map[string][]byte, error)`: the CLI's conversation files for that Worktree, keyed by path relative to `home`. `adapter.ErrNoSession` when the CLI keeps none sirb can move.
  - At each checkpoint the Watcher also writes `SaveSession`'s files as a commit on `refs/sirb/sessions/<agent>` (`gitx.SessionRef(worktree, agent string, files map[string][]byte) (changed bool, err error)`, same temp-index trick, tree = the files, parent = the previous session commit). Task 8's fetch brings `refs/sirb/sessions/*` along with checkpoints. `sirb rm` deletes both refs. Neither is ever pushed to the user's remotes (only `refs/heads/sirb/*` is).
- Consumes: `lockWorktree`.

- [ ] **Step 0: Confirm where each CLI keeps its conversation** on the installed version, as wave 1 did for hooks, and note it in each adapter's header comment (Claude: `~/.claude/projects/<cwd with / and . as ->/*.jsonl`; Codex: `~/.codex/sessions/**/rollout-*.jsonl` whose `session_meta` cwd is the Worktree; Gemini: `~/.gemini/tmp/<project hash>/chats/`; OpenCode: `opencode export` / `opencode import`). Any CLI that can't be found this way returns `ErrNoSession`.
- [ ] **Step 1: Write the failing tests.**
  - `TestSaveSession` (adapter, per CLI with a confirmed layout): files planted in a temp home for Worktree A are returned, files for Worktree B are not.
  - `TestCheckpointRefLeavesWorktreeAlone`: with a staged file, an unstaged edit and an untracked file, `CheckpointRef` produces a ref tree holding all three. `git status --porcelain` and `HEAD` are unchanged. A second call has `changed == false`.
  - `TestWatcherCheckpointsEveryFiveMinutes`: with a fake clock, no ref at t=0+, one at t=5m, and no new commit at t=10m when nothing changed.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run. Expected: PASS.
- [ ] **Step 5:** Commit `feat: Checkpoints every 5 minutes and on done/blocked`.

### Task 10: Placement

**Files:**
- Create: `internal/place/place.go`
- Modify: `internal/agent/start.go` (drop the wave-1 "starting anyway" branch for a Placement result), `internal/cli/new.go`
- Test: `internal/place/place_test.go`

**Interfaces:**
- Produces:
  - `type place.Candidate struct { Name string; Status usage.MachineStatus; Agents, MaxAgents int; Reachable bool }`
  - `place.Choose(g config.Global, laptop place.Candidate, owned []place.Candidate) (name string, note string)`. A pure function. The note is a one-line reason whenever the laptop is skipped or used as a fallback, e.g. `laptop is busy (mem 84%); placed on homebox`, or `no Machine has room (homebox: 3/3 agents); starting on the laptop`.
  - `start` with `On == ""` builds the candidates. The laptop comes from `usage.Machine`. Owned Machines come from the status cache when it is < 10 s old, else one `helper status` with a 5 s timeout (unreachable → skipped). It prints the note through `o.Note`.
- Consumes: Task 8's `MachineStatus`.

- [ ] **Step 1: Write the failing tests** (table on `Choose`):
  - an idle laptop → `laptop`;
  - laptop mem 84% → the first Owned Machine with room;
  - laptop with 6 GB available and the default Headroom of 4 → an Owned Machine (6 < 4+3);
  - the first owned at 3/3 with `max_agents 3` → the second;
  - an owned one Full → skipped;
  - an unreachable one → skipped;
  - nothing with room → `laptop` plus the fallback note;
  - `max_agents 0` → no limit.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run. Expected: PASS.
- [ ] **Step 5:** Commit `feat: Placement across the laptop and Owned Machines`.

### Task 11: Restart a `lost` Agent from its Checkpoint, conversation included

**Files:**
- Modify: `internal/agent/manage.go`, `internal/cli/resume.go`, `internal/tui/sidebar.go` (`r` on `lost`), `internal/adapter/*.go`, `internal/helper/helper.go` (`start` takes session files)
- Test: `internal/agent/manage_test.go`, `internal/adapter/adapter_test.go`

**Interfaces:**
- Produces:
  - Each Adapter gets `RestoreSession(home, oldWorktree, newWorktree string, files map[string][]byte) error`. It writes the files where the CLI looks for `newWorktree`'s conversation (re-deriving any path or hash built from the Worktree) and replaces `oldWorktree` with `newWorktree` inside them (`bytes.ReplaceAll`), so the CLI's own resume finds it.
  - `agent.Restart(c *tmux.Client, id string) error` for a `lost` record. It uses the local `refs/sirb/checkpoints/<agent>` (else the local Result Branch) as the start commit, and keeps `Base` for diff and merge. Placement picks the Machine, excluding the lost one. It reads `refs/sirb/sessions/<agent>`; when present, the helper's `start` gets the files and runs `RestoreSession` before launching, and the Agent starts with `Command(task, resume=true, …)`. With no session (or `ErrNoSession`) it falls back to a fresh session with the Task suffixed `\n\n(Restarted from a Checkpoint: earlier work is already in this Worktree.)` and prints `no saved conversation for <id>; restarted with its task only`. Name, Branch and Base stay unchanged; the Worktree is at the start commit. The old Machine's session is left alone; when that Machine answers again, the Follower sees the record names another Machine and runs `helper rm` there.
  - The conversation is as fresh as the last checkpoint (≤ 5 min, or the last done/blocked): whatever the Agent said after that is lost along with the Machine.
  - `sirb resume <id>` on a `lost` Agent calls `Restart`, and `r` in the sidebar does the same.
- Consumes: Tasks 7, 9, 10.

- [ ] **Step 1: Write the failing tests.**
  - `TestRestoreSession` (adapter, per CLI): `SaveSession` from Worktree A in home 1, `RestoreSession` into Worktree B in home 2, then `SaveSession(home2, B)` returns the same files with A's path replaced by B's.
  - `TestRestartLostKeepsConversation`: a remote Claude Agent (fake `claude` on the Machine's PATH that records argv) with a fetched checkpoint ref and a session ref, a record set to `lost` and a second fake Machine. After `Restart`: the record's Machine is the second one; its Worktree `HEAD` tree equals the checkpoint tree; the session file is under the second Machine's `~/.claude/projects/<encoded new Worktree>/` and holds the new path, not the old; argv contains `--continue`; State is `working`.
  - `TestRestartLostWithoutSession`: same without a session ref → argv carries the Task with the suffix and the note is printed.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run. Expected: PASS.
- [ ] **Step 5:** Commit `feat: restart lost Agents from their latest Checkpoint with their conversation`.

### Task 12: Extra Files over rsync

**Files:**
- Modify: `internal/agent/start.go` (`copyExtra` validation split from copying), `internal/agent/remote.go` (`syncExtra`)
- Test: `internal/agent/remote_test.go`

**Interfaces:**
- Produces:
  - `agent.extraFileOK(root, rel string) (abs string, err error)`: the existing rules. The path stays inside the repo, is git-ignored, and is a regular file.
  - `syncExtra(c remote.Conn, root string, rec Record) []string` (warnings) runs `rsync -a --relative` for each file into the remote Worktree. A missing file is a warning, as on the laptop.

- [ ] **Step 1: Write the failing test.** `TestExtraFilesReachRemoteWorktree`: `.sirb.toml` lists `.env.local` (ignored) and `../outside`. After `sirb new --on homebox`, the remote Worktree has `.env.local` with the same bytes. `../outside` gives a warning and is not copied.
- [ ] **Step 2–4:** Run (FAIL), implement, run (PASS).
- [ ] **Step 5:** Commit `feat: Extra Files reach remote Worktrees`.

### Task 13: Agent Profile sync

**Files:**
- Modify: `internal/adapter/adapter.go` and each adapter file, `internal/agent/remote.go` (`syncProfile`), `internal/cli/helper.go` (`helper mcp`)
- Test: `internal/adapter/adapter_test.go`, `internal/agent/remote_test.go`

**Interfaces:**
- Produces:
  - `Adapter.Profile() []string`: home-relative paths synced when present:
    - claude: `.claude/CLAUDE.md`, `.claude/skills`, `.claude/agents`, `.claude/commands`, `.claude/plugins`
    - codex: `.codex/AGENTS.md`, `.codex/prompts`
    - gemini: `.gemini/GEMINI.md`
    - opencode: `.config/opencode/AGENTS.md`, `.config/opencode/agent`, `.config/opencode/command`
  - `syncProfile(c remote.Conn, cli string, mcpOptIn []string) error`: `rsync -a --relative --delete-after` of those paths from `$HOME` to the remote home, once per Machine per CLI per local sirb process run. Claude MCP: the user-scope `mcpServers` from `~/.claude.json` are sent on stdin to `sirb helper mcp claude`. Servers with no `env` and no `headers` are sent, plus any named in `Global.Sync.MCP`. The helper merges them into the remote `~/.claude.json` (atomic write, keeping other keys, as `trustClaude` does).
  - `// ponytail: MCP sync for Claude only; codex/gemini/opencode MCP when someone asks.`

- [ ] **Step 1: Write the failing tests.**
  - `TestProfileSynced`: a fake local `HOME` with `.claude/CLAUDE.md` and `.claude/skills/x/SKILL.md`. After a remote start, both exist in the remote home with the same bytes.
  - `TestMCPSecretsOptIn`: local servers `fs` (no env) and `gh` (`env: {GITHUB_TOKEN: …}`). The remote has `fs` but not `gh`. With `[sync] mcp = ["gh"]` it has both.
- [ ] **Step 2–4:** Run (FAIL), implement, run (PASS).
- [ ] **Step 5:** Commit `feat: Agent Profiles follow Agents to Owned Machines`.

### Task 14: Install missing Agent CLIs on the Machine

**Files:**
- Modify: `internal/adapter/*.go` (`Install() string`), `internal/agent/start.go` (`Exec`)
- Test: `internal/adapter/adapter_test.go`, `internal/agent/start_test.go`

**Interfaces:**
- Produces:
  - `Adapter.Install() string`. These are user-space installs, so no system-wide change:
    - claude: `curl -fsSL https://claude.ai/install.sh | bash`
    - codex: `npm install -g @openai/codex`
    - gemini: `npm install -g @google/gemini-cli`
    - opencode: `curl -fsSL https://opencode.ai/install | bash`
  - In `Exec` under `SIRB_HELPER=1`, a missing binary runs `Install()` in the pane, visibly, then looks the binary up again (also in `~/.local/bin` and `~/.opencode/bin`). On failure it prints `could not install <cli>; install it on <host> and run: sirb resume <id>` and exits 1, so the Agent shows `stopped`. On the laptop a missing CLI stays an error at `sirb new` (wave 1).

- [ ] **Step 1: Write the failing test.** `TestHelperInstallsMissingCLI`: under `SIRB_HELPER=1`, with an adapter whose `Install()` is overridden in the test to write the fake `claude` into `~/.local/bin`, the pane shows the install output and then `fake claude working`.
- [ ] **Step 2–4:** Run (FAIL), implement, run (PASS).
- [ ] **Step 5:** Commit `feat: the Machine Helper installs missing Agent CLIs`.

### Task 15: Dev containers

**Files:**
- Create: `internal/agent/devcontainer.go`
- Modify: `internal/agent/start.go` (`Exec`)
- Test: `internal/agent/devcontainer_test.go`

**Interfaces:**
- Produces:
  - `agent.devcontainer(worktree string) bool`: `.devcontainer/devcontainer.json` or `.devcontainer.json` exists, and `devcontainer` and `docker` are on PATH.
  - In `Exec`, when it is true, Setup is replaced by:
    1. `devcontainer up --workspace-folder <worktree> --mount type=bind,source=<repos dir>,target=<repos dir>`. The repos dir is the bare repo's parent remotely and the repo root locally, so the Worktree's `.git` file resolves inside the container.
    2. The Agent CLI is installed in the container with `Install()` when missing.
    3. `syscall.Exec` of `docker exec -it -w <worktree in container> -e <each login and Prepare env name> <containerId> <argv>`. Env values are inherited from the exec-agent process by **name only**, so no secret appears in arguments.
  - Without the CLI or Docker it notes `dev container found but devcontainer/docker is missing; running on the Machine` and goes on.
  - Hooks can't reach sirb inside the container, so the record is followed by screen watching: `HasHooks` is treated as false for that run, saved in the record as `Container bool \`json:"container,omitempty"\``.
- Consumes: Task 14 `Install()`.

- [ ] **Step 1: Write the failing tests.**
  - `TestDevcontainerArgsHaveNoSecrets`: the built `docker exec` argv for login `ANTHROPIC_API_KEY=sk-x` contains `-e ANTHROPIC_API_KEY` and not `sk-x`.
  - `TestDevcontainerMissingToolsFallsBack`: a `.devcontainer.json` with `devcontainer` missing from PATH leads to the note and a normal exec.
  - `TestDevcontainerEndToEnd`, skipped unless `docker info` succeeds: a minimal `devcontainer.json` (`"image": "alpine"`) and a fake CLI. The pane output shows `/etc/alpine-release` exists.
- [ ] **Step 2–4:** Run (FAIL), implement, run (PASS).
- [ ] **Step 5:** Commit `feat: run Agents inside the Workspace's dev container`.

### Task 16: Dashboard and `sirb fleet` show every Machine

**Files:**
- Modify: `internal/tui/sidebar.go`, `internal/cli/fleet.go`, `internal/cli/dash.go` (Usage for remote rows from the status cache)
- Test: `internal/tui/sidebar_test.go` (golden), `internal/cli/fleet_test.go`

**Interfaces:**
- Produces:
  - Sidebar rows of remote Agents end with ` @<machine>` (dimmed, before truncation of the title), as in spec §8. A `lost` Agent shows mark `?` in the blocked color.
  - The Fleet panel shows one block per Machine: `laptop` with its bars, and each Owned Machine with bars from the cache, `n/limit agents`, or `unreachable` when the cache is older than 60 s.
  - `sirb fleet --json` rows gain `max_agents` and `reachable`, one per Machine.
- Consumes: Task 8 cache.

- [ ] **Step 1: Write the failing tests.** Update the golden with a `homebox` Agent and a `homebox` Fleet block. `TestFleetJSONMachines` asserts two rows with `reachable` true/false from fresh and stale caches.
- [ ] **Step 2–4:** Run (FAIL), implement, `go test ./internal/tui -update` after checking the diff by eye, run (PASS).
- [ ] **Step 5:** Commit `feat: Machines in the sidebar, Fleet panel and sirb fleet`.

### Task 17: End-to-end, real-server smoke test, docs

**Files:**
- Create: `internal/cli/wave2_test.go`, `docs/adr/0004-system-ssh-and-login-handoff.md`
- Modify: `README.md`, `CHANGELOG.md`, `docs/design.md` §13 (wave 2 plan link), `.github/workflows/ci.yml` (rsync on Ubuntu)

- [ ] **Step 1: Write `TestWave2EndToEnd`** (FakeSSH): `machine add` → `new --on homebox` → the fake CLI writes a file and goes done → the local `sirb/<agent>` has the file → `merge` → `rm`, with no remote session, Worktree or record left.
- [ ] **Step 2: Write `TestRealServerSmoke`**, skipped unless `SIRB_TEST_SSH=user@host`. It runs the same flow against a real server with the real `ssh` and a shell-tab-free fake CLI uploaded to `~/.sirb/test-bin`, then cleans up everything it created on the server.
- [ ] **Step 3:** Run `go test ./... -count=1`. Expected: PASS. Then run the smoke test against the user's server when one is available.
- [ ] **Step 4:** Docs.
  - ADR-0004: system `ssh` (respects `~/.ssh/config`, agents and keys; no Go SSH library), ControlMaster sharing, and the one-shot socket for Provider Logins.
  - README: an "Owned Machines" section with `machine add`, `--on`, Placement, `lost`.
  - CHANGELOG: v0.2.0.
- [ ] **Step 5:** Commit `test: wave 2 end to end; docs: Owned Machines`.
