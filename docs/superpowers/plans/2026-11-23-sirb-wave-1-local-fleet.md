# sirb wave 1: local fleet. Implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A `sirb` binary that runs many Claude Code, Codex, Gemini CLI and OpenCode Agents on the Local Machine, each in its own Worktree on Result Branch `sirb/<agent>`, with Agent States, Provider Logins from the keychain, Permission Rules, and a herdr-style dashboard.

**Architecture:** Everything runs on one private tmux server (`tmux -L sirb`). Each Agent is a tmux window started as `sirb exec-agent <id>`; that process reads the Provider Login from the keychain, runs Setup and then `exec`s the Agent CLI, so secrets never appear in process arguments or files. A hidden tmux window runs `sirb watch`. It is wave 1's stand-in for the local background server (spec §7.1): it lives exactly as long as the Agents do, needs no launchd/systemd, and observes Agent States, commits Worktrees and sends notifications. The dashboard is a tmux session: the left pane is a Bubble Tea sidebar, and Agent panes are swapped into the right side, so live terminals need no terminal emulator.

**Tech Stack:** Go 1.23; `github.com/spf13/cobra`, `github.com/BurntSushi/toml`, `github.com/zalando/go-keyring`, `github.com/shirou/gopsutil/v4`, `github.com/charmbracelet/bubbletea` v1 + `github.com/charmbracelet/lipgloss`; tmux ≥ 3.3 (for `display-popup`); git ≥ 2.40.

**Spec:** `docs/superpowers/specs/2026-11-21-sirb-design.md` and glossary `CONTEXT.md`. Use glossary terms exactly in code identifiers, UI text and messages.

## Global Constraints

- Module path `github.com/sirbhq/sirb`. License Apache-2.0 (ADR-0003). Local Machine: macOS and Linux only.
- Result Branch is named `sirb/<agent-name>`; its base is the commit the Worktree started from, including the user's uncommitted changes as a temporary commit (spec §7.4).
- sirb commits the Worktree whenever an Agent turns `done` or `blocked` (spec §7.4).
- `m` (merge) applies **only the Agent's commits after the base**, by cherry-pick or squash (the user picks). The user's own uncommitted changes are never merged back onto themselves.
- Provider Logins are kept in the keychain and handed to the Agent as environment variables at start. They are never written to disk by sirb and never put in process arguments (spec §7.5, §10).
- No Permission Rules ⇒ everything asks (spec §7.8). Anything not listed asks.
- Full = memory ≥ 80% or disk ≥ 80% or CPU ≥ 80% averaged over 1 minute; each threshold is configurable (spec §7.3). In wave 1 `sirb new` refuses to start on a Full Local Machine unless `--force` is given (anti-goal: a sluggish laptop).
- Agent States: `blocked`, `working`, `done`, `idle`, `stopped`, `lost`. `done` becomes `idle` once the user has looked at it. `lost` is unused until wave 2.
- Every command has `--json` output (spec §8).
- Config locations: global `$XDG_CONFIG_HOME/sirb/config.toml` (default `~/.config/sirb/config.toml`); per Workspace `.sirb.toml` at the repo root. sirb's own data lives in `$SIRB_HOME` (default `~/.sirb`): Worktrees `w/<workspace>/<agent>`, records `agents/<workspace>/<agent>.json`, per-Agent generated files `agents/<workspace>/<agent>.d/`.
- Dashboard keys use the `ctrl+b` prefix: `n` new agent · `v`/`-` split · `w` workspaces · `o` overview · `d` diff · `m` merge · `q` detach (spec §8).

## Review Focus

1. **Uncommitted and untracked work at `sirb new`.** The user expects the Agent to see their in-progress edits, including new untracked files that aren't ignored, and expects their own working tree and index to be left untouched. Test: Task 3 `TestBaseIncludesUntrackedAndLeavesIndexAlone`.
2. **Merge conflicts.** If cherry-picking the Agent's commits conflicts with the user's current branch, the user expects the repo back exactly as it was and a message naming the conflicting files, not a half-applied cherry-pick. Test: Task 3 `TestMergeConflictAbortsCleanly`.
3. **Laptop restart or tmux server killed.** Agents must show as `stopped`, not vanish or show `working`. `sirb resume` must continue them in the same Worktree. Tests: Task 8 `TestMissingPaneMeansStopped` and Task 9 `TestResumeRelaunchesInSameWorktree`.
4. **Secrets leaking.** A Provider Login must not appear in the Agent record JSON, the generated settings files, or `ps` arguments. Test: Task 7 `TestSecretsNotInRecordOrArgs`.
5. **Unusual input.** Task text with quotes, emoji or non-Latin script; a repo with no commits; a folder that isn't a git repo; tmux not installed. The user expects a safe Agent name, or a one-line error that says what to do. Tests: Task 2 `TestSlug`, Task 3 `TestBaseNoCommits`, Task 2 `TestDetectNotGit`, Task 4 `TestMissingTmux`.

Out of scope for wave 1 (later plans): Owned and Cloud Machines, the Machine Helper over SSH, Placement across Machines, Checkpoint refs and `lost`, Agent Profile sync, Extra Files over rsync, dev containers, spend, non-git folders (wave 1 prints an error for them).

---

### Task 0: Toolchain and module skeleton

**Files:**
- Create: `go.mod`, `cmd/sirb/main.go`, `internal/cli/root.go`, `internal/cli/output.go`, `LICENSE` (Apache-2.0 text), `.gitignore` (`/sirb`, `/dist`)
- Test: `internal/cli/root_test.go`

**Interfaces:**
- Produces: `cli.Root() *cobra.Command`; a persistent flag `--json` on the root; `cli.Print(cmd *cobra.Command, human string, v any) error`, which writes `v` as indented JSON when `--json` is set and `human` otherwise. Every later command registers itself through `func init() { root.AddCommand(...) }` in its own file under `internal/cli/`.

- [ ] **Step 1:** `brew install tmux` (macOS) and confirm `tmux -V` prints ≥ 3.3. `go mod init github.com/sirbhq/sirb`.
- [ ] **Step 2: Write the failing test.** `TestVersionJSON` runs `Root()` with args `version --json` and asserts that the output decodes to `{"version": "dev"}`.
- [ ] **Step 3:** Run `go test ./internal/cli/ -run TestVersionJSON`. Expected: FAIL (package missing).
- [ ] **Step 4:** Implement `Root`, `Print` and the `version` command. `var Version = "dev"` is set via `-ldflags` at release time.
- [ ] **Step 5:** Run `go test ./...`. Expected: PASS. Run `go build ./cmd/sirb && ./sirb version`. Expected: prints `sirb dev`.
- [ ] **Step 6:** Commit `chore: go module, cobra root, --json output`.

### Task 1: Config and paths

**Files:**
- Create: `internal/config/config.go`, `internal/config/paths.go`
- Test: `internal/config/config_test.go`

**Interfaces:**
- Produces:
  - `config.Home() string`: `$SIRB_HOME` or `~/.sirb`.
  - `config.WorktreeDir(ws, agent string) string`
  - `config.RecordPath(ws, agent string) string`
  - `config.AgentDir(ws, agent string) string`
  - `type Global struct { Full Thresholds; Headroom HeadroomCfg }`, with `Thresholds{Memory, Disk, CPU float64}` (all default 80) and `HeadroomCfg{MemoryGB float64}` (default 4)
  - `config.LoadGlobal() (Global, error)`: a missing file returns the defaults.
  - `type Workspace struct { Setup string \`toml:"setup"\`; Sync struct{ ExtraFiles []string \`toml:"extra_files"\` } \`toml:"sync"\`; Permissions struct{ Allow []string \`toml:"allow"\` } \`toml:"permissions"\` }`
  - `config.LoadWorkspace(root string) (Workspace, error)`: a missing `.sirb.toml` returns a zero value.

- [ ] **Step 1: Write the failing tests.**
  - `TestLoadWorkspaceSpecExample` writes the spec §7.9 TOML verbatim and asserts `Setup == "mise install && pnpm install"`, `ExtraFiles == [".env.local"]` and `Allow == ["pnpm test","pnpm lint","git commit"]`.
  - `TestGlobalDefaults` asserts `Full == {80,80,80}` when there is no file.
  - `TestHomeEnv` asserts that `SIRB_HOME` overrides the default.
- [ ] **Step 2:** Run `go test ./internal/config/`. Expected: FAIL.
- [ ] **Step 3:** Implement with `BurntSushi/toml`. Unknown keys in `.sirb.toml` are an error that names the key, so typos don't silently do nothing.
- [ ] **Step 4:** Run `go test ./internal/config/`. Expected: PASS.
- [ ] **Step 5:** Commit `feat: global and workspace config`.

### Task 2: Workspaces and Agent names

**Files:**
- Create: `internal/workspace/workspace.go`, `internal/workspace/name.go`
- Test: `internal/workspace/workspace_test.go`

**Interfaces:**
- Produces:
  - `type Workspace struct { Name, Root string }`
  - `workspace.Detect(dir string) (Workspace, error)`: Root is `git rev-parse --show-toplevel`; Name is the basename of Root, lowercased and slugged. If another registered Workspace with a different Root already uses that Name, append `-2`, `-3`, and so on (the registry is `$SIRB_HOME/workspaces.json`, a map of Name to Root).
  - `workspace.ErrNotGit`, with the message `sirb needs a git repository here (run git init); plain folders come in a later version`.
  - `workspace.Slug(task string, maxWords int) string`
  - `workspace.UniqueName(base string, taken func(string) bool) string`

- [ ] **Step 1: Write the failing tests.**
  - `TestSlug` table:
    - `"fix the login bug"` → `"fix-the-login"` (maxWords 3)
    - `"Add \"quotes\" & stuff!"` → `"add-quotes-stuff"`
    - `"🚀 deploy"` → `"deploy"`
    - `"إصلاح الدخول"` → `"agent"` (non-ASCII-only input falls back to `agent`)
    - `""` → `"agent"`
    - The output only ever matches `^[a-z0-9][a-z0-9-]{0,39}$`.
  - `TestUniqueName`: `fix` taken → `fix-2`; `fix` and `fix-2` taken → `fix-3`.
  - `TestDetectNotGit`: a temp dir that isn't a repo returns `ErrNotGit`.
  - `TestDetectSubdir`: detecting from a subdirectory returns the repo root.
  - `TestDetectNameCollision`: two repos both named `api` get `api` and `api-2`.
- [ ] **Step 2:** Run `go test ./internal/workspace/`. Expected: FAIL.
- [ ] **Step 3:** Implement. The slug keeps `[a-z0-9]` runs only, joins them with `-` and truncates to 40 characters without a trailing `-`.
- [ ] **Step 4:** Run `go test ./internal/workspace/`. Expected: PASS.
- [ ] **Step 5:** Commit `feat: workspace detection and agent names`.

### Task 3: Git: base, Worktree, commit, diff, merge

**Files:**
- Create: `internal/gitx/gitx.go`
- Test: `internal/gitx/gitx_test.go` (uses real `git` in `t.TempDir()`)

**Interfaces:**
- Produces:
  - `gitx.Base(root string) (sha string, err error)`
  - `gitx.AddWorktree(root, path, branch, base string) error`
  - `gitx.CommitAll(worktree, message string) (committed bool, err error)`
  - `gitx.Diff(root, base, branch string) (string, error)`
  - `gitx.DiffStat(root, base, branch string) (added, removed int, err error)`
  - `gitx.Merge(root, base, branch string, squash bool) error`
  - `gitx.RemoveWorktree(root, path string) error`
  - `gitx.ErrNoCommits` and `type ConflictError struct{ Files []string }`

- [ ] **Step 1: Write the failing tests.**
  - `TestBaseCleanIsHEAD`: on a clean repo, Base equals `HEAD`.
  - `TestBaseIncludesUntrackedAndLeavesIndexAlone`: the repo has a modified tracked file, a staged file, a new untracked `notes.md` and an ignored `.env`. Base's tree contains the modification, the staged file and `notes.md`, and does not contain `.env`. Afterwards `git status --porcelain` and `git diff --cached` are byte-identical to before.
  - `TestBaseNoCommits`: `git init` with no commits returns `ErrNoCommits`, whose message says `make a first commit, then run sirb again`.
  - `TestWorktreeOnBranch`: after AddWorktree, the path exists and is on `sirb/x`, and the file contents match base.
  - `TestCommitAllNoop`: a clean worktree returns `false, nil`; a dirty one returns `true` and a `git log -1` subject equal to the message.
  - `TestMergeOnlyAgentCommits`: the user has uncommitted change U (so base = temp commit containing U), and the agent commits A1 and A2. `Merge(..., squash=false)` onto the user's branch produces exactly 2 new commits whose combined diff is A1+A2, and U is not committed. With `squash=true` it produces 1 commit with the same diff.
  - `TestMergeConflictAbortsCleanly`: the user's branch and the agent both edit the same line. The result is a `*ConflictError` with `Files == ["a.txt"]`, and afterwards `git status --porcelain` matches its state before the merge and no cherry-pick is in progress.
  - `TestDiffStat`: +3 −1 is reported as `(3, 1)`.
- [ ] **Step 2:** Run `go test ./internal/gitx/`. Expected: FAIL.
- [ ] **Step 3: Implement.**
  - **Base:** if the tree is clean, return HEAD. Otherwise, with `GIT_INDEX_FILE` pointing at a temp copy of `.git/index`, run `git add -A`, then `git write-tree`, then `git commit-tree <tree> -p HEAD -m "sirb: uncommitted changes"`. The user's index is never touched.
  - **Merge:** run `git cherry-pick <base>..<branch>` (with `-n` plus one commit `sirb: <branch>` when squashing). On failure, collect `git diff --name-only --diff-filter=U`, run `git cherry-pick --abort` (or `git reset --merge` for `-n`), and return a ConflictError.
  - All git calls go through one `run(dir string, env []string, args ...string) (string, error)` helper. Errors include git's stderr.
- [ ] **Step 4:** Run `go test ./internal/gitx/`. Expected: PASS.
- [ ] **Step 5:** Commit `feat: worktree base, result branch commit, diff and merge`.

### Task 4: tmux client

**Files:**
- Create: `internal/tmux/tmux.go`, `internal/tmux/conf.go`
- Test: `internal/tmux/tmux_test.go` (real tmux; each test uses socket `sirb-test-<random>` and kills its server in `t.Cleanup`)

**Interfaces:**
- Produces:
  - `type Client struct{ Socket, ConfPath string }`
  - `tmux.New() (*Client, error)`: socket `sirb`. Returns `ErrNoTmux` (`sirb needs tmux 3.3 or newer: brew install tmux / apt install tmux`) when the binary is missing or older than 3.3.
  - `(*Client) Ensure() error`: starts the server with ConfPath if it isn't running. It creates session `_sirb`, whose window 0 runs `sirb watch`, and session `agents`, which is empty apart from a placeholder window.
  - `(*Client) NewWindow(session, name, dir string, cmd []string, env map[string]string) (paneID string, err error)`: env holds non-secret values only.
  - `(*Client) PaneAlive(paneID string) bool`: false when the pane is gone or dead (`#{pane_dead}`).
  - `(*Client) PanePID(paneID string) (int, error)`
  - `(*Client) Capture(paneID string, lines int) (string, error)`
  - `(*Client) Kill(paneID string) error`
  - `(*Client) Swap(a, b string) error`
  - `(*Client) Run(args ...string) (string, error)`: an escape hatch for the dashboard.
  - `tmux.Conf(sirbPath string) string` (consumed by Task 10): generates the config text, which is written to `$SIRB_HOME/tmux.conf`.
- Settings `Conf` always sets: `remain-on-exit on`, `mouse on`, `history-limit 50000`, `prefix C-b`, `escape-time 10`.

- [ ] **Step 1: Write the failing tests.**
  - `TestMissingTmux`: with `PATH` set to an empty dir, `New()` returns `ErrNoTmux`.
  - `TestWindowLifecycle`: NewWindow running `sh -c 'echo hello; sleep 30'` gives `Capture` containing `hello` and `PaneAlive == true`. After `Kill`, `PaneAlive == false`.
  - `TestDeadPaneNotAlive`: the command `true` exits and the pane stays (remain-on-exit), but `PaneAlive == false`.
  - `TestSwap`: two panes in different sessions swap windows (check with `display -p -t <pane> '#{session_name}'`).
- [ ] **Step 2:** Run `go test ./internal/tmux/`. Expected: FAIL.
- [ ] **Step 3:** Implement by calling `tmux -L <socket> -f <conf>` with `exec.Command`. Never interpolate user text into a shell string: pass argv to `new-window` after `--`.
- [ ] **Step 4:** Run `go test ./internal/tmux/`. Expected: PASS.
- [ ] **Step 5:** Commit `feat: tmux client on a private socket`.

### Task 5: Provider Logins

**Files:**
- Create: `internal/logins/logins.go`, `internal/cli/auth.go`
- Test: `internal/logins/logins_test.go` (uses `keyring.MockInit()`)

**Interfaces:**
- Produces:
  - `logins.Set(cli, envVar, secret string) error`, `logins.Get(cli string) (envVar, secret string, ok bool, err error)`, `logins.List() ([]string, error)`, `logins.Remove(cli string) error`.
  - Keychain service `sirb`, account `<cli>`. The stored value is JSON `{"env":"...","secret":"..."}`. An index of CLI names lives under account `_index`, because go-keyring cannot list.
  - `logins.DefaultEnv = map[string]string{"claude": "CLAUDE_CODE_OAUTH_TOKEN", "codex": "OPENAI_API_KEY", "gemini": "GEMINI_API_KEY", "opencode": ""}`: opencode requires `--env NAME` because it depends on which model provider the user picked.
- CLI commands:
  - `sirb auth add <cli> [--env NAME]` reads the secret with echo off (`golang.org/x/term`). For claude it first prints `Run: claude setup-token   then paste the token here`.
  - `sirb auth ls [--json]` shows CLI name and env var name, never the secret.
  - `sirb auth rm <cli>`.

- [ ] **Step 1: Write the failing tests.**
  - `TestSetGetList` round-trips claude and codex; `List() == ["claude","codex"]`.
  - `TestOpencodeNeedsEnv`: `sirb auth add opencode` without `--env` errors with `opencode needs --env, e.g. --env ANTHROPIC_API_KEY`.
  - `TestLsNeverPrintsSecret`: the output of `auth ls --json` does not contain the secret.
- [ ] **Step 2:** Run `go test ./internal/logins/ ./internal/cli/ -run Auth`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the same command. Expected: PASS. Then by hand on macOS: `./sirb auth add codex`, followed by `security find-generic-password -s sirb -a codex` finds the item.
- [ ] **Step 5:** Commit `feat: provider logins in the keychain`.

### Task 6: Agent records and Agent CLI adapters

**Files:**
- Create:
  - `internal/agent/record.go`
  - `internal/adapter/adapter.go`, `internal/adapter/claude.go`, `internal/adapter/codex.go`, `internal/adapter/gemini.go`, `internal/adapter/opencode.go`
  - `internal/adapter/testdata/<cli>-blocked.txt`, `internal/adapter/testdata/<cli>-working.txt`
- Test: `internal/agent/record_test.go`, `internal/adapter/adapter_test.go`

**Interfaces:**
- Produces, in `agent`:
  - `type State string` with constants `Blocked`, `Working`, `Done`, `Idle`, `Stopped`, `Lost`.
  - `type Record struct { Workspace, Name, CLI, Task, Machine, Root, Worktree, Branch, Base, PaneID string; State State; Seen bool; SubAgents int; CreatedAt, UpdatedAt time.Time }` (JSON field names in snake_case). `ID()` returns `Workspace + "/" + Name`.
  - `agent.Save(r Record) error`: writes a temp file and renames it.
  - `agent.Load(id string) (Record, error)`, `agent.List() ([]Record, error)` (sorted: blocked first, then by Workspace, then by CreatedAt), `agent.Delete(id string) error`.
  - `agent.Update(id string, fn func(*Record)) error`: read-modify-write under an exclusive `flock` on `$SIRB_HOME/lock`.
- Produces, in `adapter`:
  ```go
  type Adapter interface {
      Name() string                                                         // "claude", "codex", "gemini", "opencode"
      Binary() string                                                       // executable looked up on PATH
      Prepare(dir string, allow []string, hook string) (env map[string]string, args []string, err error) // writes files into dir (the agent's .d dir); returns extra env + args
      Command(task string, resume bool) []string                            // argv without Prepare's args
      Blocked(screen string) bool                                           // fallback terminal watching
      HasHooks() bool                                                       // true if Prepare wires `hook` for blocked/done/working
  }
  func Get(name string) (Adapter, error) // unknown → error listing the four names
  ```
  `hook` is the absolute path to the running `sirb` binary. Hook commands are `<hook> hook <event>`, with event ∈ `working|blocked|done|subagent-start|subagent-stop`. The Agent's ID reaches the hook through the env var `SIRB_AGENT`, which Task 7 sets.
- **Claude Code** (fully specified; verify the field names against the current Claude Code settings and hooks docs before coding):
  - Prepare writes `dir/claude-settings.json` and returns args `--settings <path>`.
  - Each rule R in allow becomes `Bash(R:*)`, giving `{"permissions":{"allow":[...]}`.
  - Hooks:
    - `UserPromptSubmit`, `PostToolUse` (matcher `*`) → `working`
    - `Notification` (matcher `permission_prompt`) → `blocked`
    - `Stop` → `done`
    - `PreToolUse` (matcher `Task`) → `subagent-start`
    - `SubagentStop` → `subagent-stop`
  - Command: `claude <task>`; resume: `claude --continue`. HasHooks: true.
- **Codex, Gemini CLI, OpenCode:** before coding, the implementer checks each CLI's current docs or `--help` for:
  1. a per-command allow list;
  2. a notify or hook mechanism;
  3. a resume flag.

  Use what exists, recorded in a comment at the top of each adapter file with the doc URL and the date checked. Known starting points to confirm:
  - Codex: `-c notify=[...]` for `done`; `codex resume --last`.
  - Gemini: `--allowed-tools "run_shell_command(R)"`; `--resume latest`.
  - OpenCode: env `OPENCODE_CONFIG_CONTENT` with `{"permission":{"bash":{"R*":"allow","*":"ask"}}}`; `--continue`.

  If a CLI has no per-command allow list, every action asks (spec §7.8), and `sirb new` prints `note: <cli> can't pre-approve commands; it will ask for each one`.
- **Fixtures:** run each real CLI once in a scratch repo and save the bottom 30 lines of a permission prompt (`<cli>-blocked.txt`) and of normal work (`<cli>-working.txt`) using `tmux capture-pane -p`.

- [ ] **Step 1: Write the failing tests.**
  - `TestRecordRoundTripAndOrder`: three records come back with blocked first.
  - `TestUpdateConcurrent`: 20 goroutines each increment SubAgents; the result is 20.
  - `TestClaudeSettings`: allow `["pnpm test","git commit"]` gives a file whose `permissions.allow == ["Bash(pnpm test:*)","Bash(git commit:*)"]` and whose `hooks.Stop[0].hooks[0].command == "/x/sirb hook done"`.
  - `TestClaudeNoRules`: an empty allow gives no `permissions` key (everything asks).
  - `TestBlockedFixtures`: for each CLI, `Blocked(blocked.txt) == true` and `Blocked(working.txt) == false`.
  - `TestGetUnknown`: `Get("aider")` errors with `unknown agent CLI "aider" (supported: claude, codex, gemini, opencode)`.
- [ ] **Step 2:** Run `go test ./internal/agent/ ./internal/adapter/`. Expected: FAIL.
- [ ] **Step 3:** Implement. `Blocked` matches the adapter's regex list against the last 15 non-empty lines only, so old scrollback doesn't count.
- [ ] **Step 4:** Run the same command. Expected: PASS.
- [ ] **Step 5:** Commit `feat: agent records and adapters for claude, codex, gemini, opencode`.

### Task 7: `sirb new` and `sirb exec-agent`

**Files:**
- Create: `internal/agent/start.go`, `internal/cli/new.go`, `internal/cli/exec_agent.go`
- Test: `internal/agent/start_test.go`. It is end-to-end: real git, real tmux on a test socket, and a fake `claude` script placed first on `PATH` that prints its args and env var names, runs `"$SIRB_BIN" hook done`, then sleeps.

**Interfaces:**
- Consumes: `workspace.Detect`, `workspace.Slug`, `workspace.UniqueName`, `config.LoadWorkspace`, `gitx.Base`, `gitx.AddWorktree`, `adapter.Get`, `tmux.Client`, `agent.Save`.
- Produces:
  - `agent.Start(opts StartOpts) (Record, error)` with `StartOpts{ Dir, CLI, Task, Name string; Force bool; Tmux *tmux.Client }`.
  - `agent.Exec(id string) error`: replaces the process (`syscall.Exec`).
- **Start, in order:**
  1. Detect the Workspace.
  2. Load `.sirb.toml`.
  3. Check that the adapter's Binary is on PATH (error: `claude is not installed or not on PATH`).
  4. Run the Full check (Task 9's `usage.LocalFull`; until Task 9 lands, a stub returns not Full).
  5. Pick the name: `--name`, or else `Slug(task,3)`, made unique against existing records in this Workspace and existing branches.
  6. Compute Base, then AddWorktree at `config.WorktreeDir` on branch `sirb/<name>`.
  7. Copy each `extra_files` path from Root into the Worktree. A missing file is a warning, not an error.
  8. Save the record (State `working`, Machine `laptop`).
  9. Open a tmux window in session `agents`, named by ID, with dir = Worktree, cmd `[<sirb> exec-agent <id>]` and env `{SIRB_AGENT: id, SIRB_BIN: <sirb>}`.
  10. Save the PaneID.
- **Exec:**
  1. Load the record and call adapter.Prepare(AgentDir, allow, sirbPath).
  2. Read the login from the keychain (if any) into env.
  3. If `setup` is set, run it with `sh -c` in the Worktree, streaming to the terminal. On failure print `setup failed (exit N); fix .sirb.toml and run: sirb resume <id>` and exit non-zero.
  4. `syscall.Exec` the CLI with Command(task, resume=$SIRB_RESUME=="1") + Prepare's args.
- CLI: `sirb new <cli> "<task>" [--name N] [--on laptop] [--force] [--json]`. In wave 1, `--on` accepts only `laptop`; any other value errors with `only the laptop is available in this version`. Human output: `fix-the-login started on laptop · branch sirb/fix-the-login · attach: sirb attach fix-the-login`.

- [ ] **Step 1: Write the failing tests.**
  - `TestStartEndToEnd`:
    - After Start, the record exists, the Worktree is on `sirb/fix-the-login` and `PaneAlive` is true.
    - Within 5s, Capture shows the fake CLI's argv containing `--settings` and the task.
    - The env-name dump contains `CLAUDE_CODE_OAUTH_TOKEN` when a mock login is set.
  - `TestSecretsNotInRecordOrArgs`:
    - Set the mock login `s3cr3t-token`.
    - After Start, the record JSON, every file in AgentDir, and `ps -o args= -p <pane pid and children>` do not contain `s3cr3t-token`.
    - The fake CLI's own env does contain it (the fake prints `${#CLAUDE_CODE_OAUTH_TOKEN}`; assert the length is 12).
  - `TestStartTwiceUniqueNames`: the same task twice gives `fix-the-login` and `fix-the-login-2`.
  - `TestExtraFilesCopied`: `.env.local` listed and present in Root ends up in the Worktree.
  - `TestSetupFailureMessage`: `setup = "exit 3"` makes the pane show `setup failed (exit 3)`.
- [ ] **Step 2:** Run `go test ./internal/agent/ -run 'Start|Secrets|Extra|Setup'`. Expected: FAIL.
- [ ] **Step 3:** Implement `Start`, `Exec` and the two commands. `exec-agent` is a hidden command.
- [ ] **Step 4:** Run the same command. Expected: PASS.
- [ ] **Step 5:** Commit `feat: sirb new starts an agent in its own worktree`.

### Task 8: Agent States: hooks, watching, commits, notifications

**Files:**
- Create: `internal/agent/observe.go`, `internal/notify/notify.go`, `internal/cli/hook.go`, `internal/cli/watch.go`
- Test: `internal/agent/observe_test.go`

**Interfaces:**
- Consumes: `agent.Update`, `gitx.CommitAll`, `adapter.Get(...).Blocked/HasHooks`, `tmux.Client.PaneAlive/Capture`.
- Produces:
  - `agent.Hook(id, event string) error`
  - `agent.Observe(c *tmux.Client, now time.Time) error`: one pass over all records.
  - `notify.Send(title, body string) error`: `osascript -e 'display notification ...'` on macOS, `notify-send` on Linux. Failure is ignored and logged.
- **Transition rules** (both paths call one function, `transition(r *Record, to State)`):
  - Entering `done` or `blocked`: `CommitAll(Worktree, "sirb: <name> <state>")`.
  - Entering `blocked`: notify `<name> needs you` / the Workspace name.
  - Entering `done`: `Seen = false`.
  - Same-state transitions do nothing.
  - `subagent-start` / `subagent-stop` change `SubAgents` by ±1, never below 0.
- **Observe, per record not in `stopped`:**
  - If `!PaneAlive(PaneID)`: `stopped`.
  - Else, if the adapter has no hooks:
    - `Blocked(capture)` gives `blocked`.
    - Otherwise, if the screen changed since the last pass, `working`.
    - Otherwise, if it has been unchanged for ≥ 15s and the state is `working`, `done`.
  - The last-screen hashes are kept in memory in the `sirb watch` process.
  - If the adapter has hooks, Observe only checks for a dead pane.
- `sirb watch` loops Observe every 1s forever and is hidden. `sirb hook <event>` reads `SIRB_AGENT`, is hidden, and always exits 0 so it never breaks the Agent CLI. Errors are appended to `$SIRB_HOME/hook.log`.

- [ ] **Step 1: Write the failing tests.**
  - `TestHookDoneCommits`: a dirty Worktree plus Hook done gives State `done`, `Seen == false` and a new commit `sirb: x done` on `sirb/x`.
  - `TestHookBlockedNotifies`: notify is replaced by a test seam `var send = notify.Send` and is called once. A second `blocked` causes no second call.
  - `TestSubagentCountFloor`: stop, start, stop, stop gives 0.
  - `TestMissingPaneMeansStopped`: start the agent, kill the tmux server, Observe → `stopped`.
  - `TestWatchingNoHooks`: a codex record whose pane prints the blocked fixture → `blocked`. A pane printing steadily → `working`. A static screen for more than 15s (inject `now`) → `done`.
- [ ] **Step 2:** Run `go test ./internal/agent/ -run 'Hook|Subagent|Missing|Watching'`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the same command. Expected: PASS.
- [ ] **Step 5:** Commit `feat: agent states from hooks and terminal watching`.

### Task 9: Usage, Full check and the Agent commands

**Files:**
- Create:
  - `internal/usage/usage.go`
  - `internal/agent/manage.go`
  - `internal/cli/ls.go`, `internal/cli/attach.go`, `internal/cli/diff.go`, `internal/cli/merge.go`, `internal/cli/stop.go`, `internal/cli/resume.go`, `internal/cli/rm.go`, `internal/cli/fleet.go`
- Test: `internal/usage/usage_test.go`, `internal/agent/manage_test.go`

**Interfaces:**
- Produces:
  - `usage.Machine() (MachineStatus, error)`: `MachineStatus{Name:"laptop", MemPct, DiskPct, CPUPct float64; MemTotalGB float64}`. Uses gopsutil: memory `UsedPercent`; disk of the `$SIRB_HOME` filesystem; CPU = `load.Avg().Load1 / cores * 100` (the 1-minute average).
  - `usage.LocalFull(g config.Global) (full bool, reason string)`. The reason looks like `memory 83% ≥ 80%`. Also Full when free memory < `Headroom.MemoryGB`.
  - `usage.Agent(pid int, worktree string) (AgentUsage, error)`: `AgentUsage{CPUPct float64; MemMB int; DiskMB int}`, summed over the pane process and all descendants. Disk is the Worktree size, cached for 30s per path.
  - In `agent`:
    - `Stop(c, id) error`: kill the pane, commit the Worktree, state `stopped`.
    - `Resume(c, id) error`: new window in the same Worktree with env `SIRB_RESUME=1`, new PaneID, state `working`.
    - `Remove(c, id, deleteBranch bool) error`: Stop, then `gitx.RemoveWorktree`, delete the record; the branch is kept unless asked.
    - `MarkSeen(id) error`: if `done`, set `Seen` and state `idle`.
- Commands, all with `--json`:
  - `sirb ls` columns: AGENT, WORKSPACE, CLI, MACHINE, STATE, CPU, MEM, DISK, SUB, BRANCH (+a −r).
  - `sirb attach <agent>` runs `tmux attach` / `switch-client` to the agent's window and calls MarkSeen. `<agent>` may be the bare name if it's unique; ambiguous names error and list the IDs.
  - `sirb diff <agent>` sends `gitx.Diff` to `$PAGER` (default `less -R`).
  - `sirb merge <agent> [--squash]` merges onto the user's current branch in Root. A ConflictError prints `conflict in a.txt, b.txt; nothing was changed`.
  - `sirb stop`, `sirb resume`, `sirb rm [--delete-branch]`.
  - `sirb fleet`: one row for laptop with memory, disk, CPU, Agent count and Full yes/no.
  - Wire `usage.LocalFull` into `agent.Start` (replacing the stub). The error is `laptop is Full (memory 83% ≥ 80%); stop an agent or use --force`.

- [ ] **Step 1: Write the failing tests.**
  - `TestLocalFull`: inject a MachineStatus seam: memory 85 → Full with reason `memory 85% ≥ 80%`; all 50 → not Full; free memory 3 GB with Headroom 4 → Full.
  - `TestAgentUsageSumsChildren`: `sh -c 'sleep 30 & sleep 30'` has MemMB > 0 and 2+ processes counted.
  - `TestResumeRelaunchesInSameWorktree`: Start, Stop (→ stopped, commit made), Resume. The new PaneID is alive, the fake CLI shows `--continue`, and the Worktree path is unchanged.
  - `TestRemoveKeepsBranch`: after Remove, the Worktree dir is gone and `sirb/x` still exists.
  - `TestAmbiguousName`: two Workspaces each with `fix` → error listing both IDs.
- [ ] **Step 2:** Run `go test ./internal/usage/ ./internal/agent/ -run 'Full|Usage|Resume|Remove|Ambiguous'`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run `go test ./...`. Expected: PASS.
- [ ] **Step 5:** Commit `feat: usage, full check, ls/attach/diff/merge/stop/resume/rm/fleet`.

### Task 10: Dashboard: layout, keys and sidebar

**Files:**
- Create: `internal/dash/dash.go`, `internal/tui/sidebar.go`, `internal/tui/style.go`, `internal/cli/dash.go`
- Modify: `internal/tmux/conf.go` (key bindings), `internal/cli/stop.go`, `internal/cli/rm.go` (call `dash.Release` first)
- Test: `internal/dash/dash_test.go`, `internal/tui/sidebar_test.go`

**Interfaces:**
- Consumes: `agent.List`, `agent.MarkSeen`, `usage.Machine`, `tmux.Client`.
- Produces:
  - `dash.Open(c *tmux.Client) error`: ensures session `dash` exists, then attaches (or `switch-client` when already inside tmux). On first creation, window 0 gets pane 0 running `sirb sidebar` (left, 34 columns) and pane 1 running `sirb blank` (prints `select an agent ↑↓ enter · ctrl+b n new agent`).
  - `dash.Show(c, agentID string) error`: puts the Agent's pane into the target slot. Slots are the placeholder pane IDs, recorded in `$SIRB_HOME/dash.json` as `{"slots": {"<placeholderPaneID>": "<agentPaneID or empty>"}}`. The target slot is the one holding tmux's last-active pane in window `dash:0`, or the first slot. To show: if the slot holds agent pane P, `Swap(P, placeholder)` to send it home first. If the new agent's pane is already shown in another slot, focus that slot instead. Then `Swap(newPane, placeholder)`. Then MarkSeen.
  - `dash.Split(c, vertical bool) error`: splits the target slot's visible pane, starts `sirb blank` in the new pane, and records it as a new empty slot.
  - `dash.Release(c, paneID) error` (no-op if it isn't shown) sends a shown pane home. The `stop` and `rm` commands and the sidebar's `x` call it before `agent.Stop`/`agent.Remove`. Keep this call in `internal/cli` and the sidebar, not in `agent`, because `dash` already imports `agent`.
- **Key bindings in `tmux.Conf`** (all under prefix `C-b`):
  - `n` → `display-popup -E -w 72 -h 14 "<sirb> new --prompt"`. `--prompt` asks for the CLI (default: the last used) and the task on stdin, then starts the Agent and Shows it.
  - `o` → `display-popup -E -w 95% -h 85% "<sirb> overview"`
  - `d` → `display-popup -E -w 95% -h 85% "<sirb> diff --selected"`
  - `m` → `display-popup -E -w 72 -h 10 "<sirb> merge --selected --prompt"`. It asks `cherry-pick or squash? [c/s]`.
  - `v` → `run-shell "<sirb> dash split -h"`; `-` → `run-shell "<sirb> dash split -v"`
  - `w` → `select-pane -t dash:0.0`
  - `q` → `detach-client`
  - "Selected" means the Agent whose pane is in the active slot, or the sidebar's highlighted Agent when the sidebar is focused. The sidebar writes the highlighted ID to `$SIRB_HOME/selected` on each move.
- **Sidebar (Bubble Tea):**
  - Refreshes every 1s from `agent.List` and `usage.Machine`.
  - Sections `WORKSPACES` and `FLEET`. Workspace rows show the rolled-up state: `! n` if any are blocked, otherwise `▶ n` working, otherwise `✓ n` done.
  - Agent rows show the state symbol (`! ▶ ✓ · ■` for blocked, working, done, idle, stopped) plus the name plus the Machine.
  - FLEET shows `laptop mem 78% ▇▇▇▇▁` and `n agents`.
  - Keys: `↑/↓/j/k` move, `enter` Show, `x` stop, `r` resume, `n` same as `ctrl+b n`.
  - Colours: blocked `#ff6b78`, working `#f5c95c`, done `#5fd3a4`, accent `#4d8dff` (the website palette).

- [ ] **Step 1: Write the failing tests.**
  - `TestSidebarRender`: three records (blocked, working, done) across two Workspaces render, in this order, `▾ shop-api  ! 1`, then the blocked row first. The test calls the model's `View()` with fixed width 34 and compares to a golden file `testdata/sidebar.golden`.
  - `TestShowSwapsAndReturns`: Open on a test socket, start two Agents, then Show A: A's pane is in `dash`. Show B: B is in `dash` and A is back in `agents`. Show A again: B is home.
  - `TestSplitThenShowTwo`: split, then Show A into slot 1 and B into slot 2; both panes are in `dash`.
  - `TestReleaseBeforeStop`: stopping a shown Agent leaves the slot with its placeholder.
- [ ] **Step 2:** Run `go test ./internal/dash/ ./internal/tui/`. Expected: FAIL.
- [ ] **Step 3:** Implement. Plain `sirb` with no arguments is the same as `sirb dash`.
- [ ] **Step 4:** Run `go test ./...`. Expected: PASS.
- [ ] **Step 5: Manual check.** `go build ./cmd/sirb`, then `./sirb new claude "say hi and stop"` in a scratch repo, then `./sirb`. Confirm:
  - The sidebar lists the Agent.
  - `enter` shows the live Claude terminal.
  - `ctrl+b v` splits.
  - `ctrl+b q` detaches.
  - Running `./sirb` again comes back to the same layout.
- [ ] **Step 6:** Commit `feat: dashboard with sidebar, swap-in agent panes and ctrl+b keys`.

### Task 11: Overview

**Files:**
- Create: `internal/tui/overview.go`, `internal/cli/overview.go`
- Test: `internal/tui/overview_test.go`

**Interfaces:**
- Consumes: `agent.List`, `usage.Agent`, `gitx.DiffStat`.
- Produces: `sirb overview`. It is a full-screen Bubble Tea table of every Agent across all Workspaces with columns AGENT, WORKSPACE, MACHINE, STATE, CPU, MEM, DISK, SUB, RESULT BRANCH (+a −r). It refreshes every 2s, sorts blocked first, `enter` closes the popup and Shows that Agent, and `q`/`esc` closes it. SUB shows `–` for adapters without sub-agent hooks.

- [ ] **Step 1: Write the failing test.** `TestOverviewGolden`: fixed records and usage at width 120 match `testdata/overview.golden`. The SUB column is `3` for claude with SubAgents 3 and `–` for codex.
- [ ] **Step 2:** Run `go test ./internal/tui/ -run Overview`. Expected: FAIL.
- [ ] **Step 3:** Implement. Usage and DiffStat are computed in a `tea.Cmd` so the UI never blocks.
- [ ] **Step 4:** Run `go test ./...`. Expected: PASS.
- [ ] **Step 5:** Commit `feat: overview of all agents`.

### Task 12: Release build, README and spec status

**Files:**
- Create: `README.md`, `.goreleaser.yaml` (darwin/linux × amd64/arm64, `-ldflags -X github.com/sirbhq/sirb/internal/cli.Version={{.Version}}`), `.github/workflows/ci.yml` (`go vet`, `go test ./...` on ubuntu-latest and macos-latest with `tmux` installed)
- Modify: `docs/superpowers/specs/2026-11-21-sirb-design.md` (`Status:` line)

- [ ] **Step 1:** Write the README:
  - Install from source (`go install github.com/sirbhq/sirb/cmd/sirb@latest`).
  - Requirements: tmux ≥ 3.3 and git.
  - Quick start: `sirb auth add claude`, then `sirb new claude "…"`, then `sirb`.
  - The keys table from spec §8.
  - A `.sirb.toml` example (spec §7.9).
  - A "wave 1 limits" list (laptop only; no Checkpoints or `lost` yet).
- [ ] **Step 2:** Run `go vet ./... && go test ./...`. Expected: PASS. Run `goreleaser build --snapshot --clean`. Expected: 4 binaries.
- [ ] **Step 3: Dogfood** for one working session on a real repo with at least one Agent of each of the four CLIs. Fix anything that breaks the transition rules or the Review Focus items before tagging.
- [ ] **Step 4:** Commit `docs: readme, release build, CI`, then tag `v0.1.0-wave1`.
