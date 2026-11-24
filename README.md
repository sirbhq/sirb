# sirb

Run many AI coding agents (Claude Code, Codex, Gemini CLI, OpenCode) on your laptop at once. Each Agent works on its own task in its own git Worktree inside tmux, and sirb shows which ones need you.

Terms such as Workspace, Agent, Worktree and Result Branch are defined in [`CONTEXT.md`](CONTEXT.md). The design is in [`docs/superpowers/specs/2026-11-21-sirb-design.md`](docs/superpowers/specs/2026-11-21-sirb-design.md).

## Install

```
go install github.com/sirbhq/sirb/cmd/sirb@latest
```

Requirements:

- tmux 3.3 or newer
- git
- Go (the version in `go.mod` or newer), only to build from source

You also need at least one Agent CLI installed (`claude`, `codex`, `gemini` or `opencode`).

## Quick start

```
sirb auth add claude                 # save a Provider Login in your keychain (secret is read with echo off)
sirb new claude "fix the login bug"  # start an Agent in its own Worktree, in the current repo
sirb                                 # open the dashboard
```

Without the dashboard, everything is a plain command. For scripts, `--json` works on the commands that print a result (`ls`, `fleet`, `auth ls`, `new`, `shell`, `diff`, `merge`, `stop`, `resume`, `rm`, `version`); `attach`, `overview` and the dashboard are interactive:

| Command | What it does |
| --- | --- |
| `sirb new <cli> "<task>"` | Start an Agent (`--name`, `--force` to start even when the laptop is Full) |
| `sirb shell` | Open a shell tab: a shell in a new Worktree (branch `sirb/shell`, `sirb/shell-2`, …); start any Agent CLI in it by hand and sirb tracks it (`--name`, `--force`) |
| `sirb ls` | List Agents and their Agent State (a shell tab's CLI shows as `shell`, or `shell→claude` while an Agent CLI runs in it) |
| `sirb attach <agent>` | Open the Agent's tmux window |
| `sirb diff <agent>` | Show the Agent's changes, in `$PAGER`; sirb commits the Agent's Worktree first, so edits it has not committed yet are included |
| `sirb merge <agent>` | Merge the Agent's Result Branch (`sirb/<agent>`) into your current branch (`--squash`); sirb commits the Worktree first. Refuses while a git cherry-pick, revert, merge or rebase is in progress |
| `sirb stop <agent>` | Stop an Agent, keeping its Worktree and work |
| `sirb resume <agent>` | Restart a stopped Agent in its Worktree |
| `sirb rm <agent>` | Stop an Agent and delete its Worktree; the branch is kept (`--delete-branch` removes it too, but refuses while the branch has work not merged into your current branch; `--force` overrides) |
| `sirb fleet` | Show the laptop's load and whether it is Full |
| `sirb auth add\|ls\|rm <cli>` | Manage Provider Logins |
| `sirb overview` | Full-screen table of every Agent |
| `sirb version` | Print the version |

## Dashboard keys

The dashboard uses the `ctrl+b` prefix, as herdr does.

| Keys | Action |
| --- | --- |
| `ctrl+b n` | New Agent |
| `ctrl+b c` | New shell tab, in the selected Agent's Workspace (`c` in the sidebar too) |
| `ctrl+b v` | Split the pane to the right |
| `ctrl+b -` | Split the pane downward |
| `ctrl+b w` | Focus the Workspaces sidebar |
| `ctrl+b o` | Overview of all Agents |
| `ctrl+b d` | Diff of the selected Agent |
| `ctrl+b m` | Merge the selected Agent's Result Branch |
| `ctrl+b q` | Detach |

## Shell tabs

A shell tab is a plain login shell in its own Worktree, shown in the sidebar like an Agent (`shell · claude` while Claude Code runs in it). sirb watches its processes: when you start `claude`, `codex`, `gemini` or `opencode` there, the tab turns `working` and its Agent State comes from watching the terminal, since an Agent CLI started by hand gets no sirb hooks, Provider Login or Permission Rules. When the Agent CLI exits, sirb commits the Worktree and the tab goes back to `idle`. `stop`, `resume`, `diff`, `merge` and `rm` work on shell tabs as on any Agent.

## Configuration

Per Workspace, `.sirb.toml` in the repo root (unknown keys are an error):

```toml
setup = "mise install && pnpm install"

[sync]
extra_files = [".env.local"]          # opt-in, empty by default

[permissions]
allow = ["pnpm test", "pnpm lint", "git commit"]
```

Each `allow` rule is a command prefix: no `(`, `)`, `*` or `?`.

Global settings live in `~/.config/sirb/config.toml` (or `$XDG_CONFIG_HOME/sirb/config.toml`): the thresholds at which the laptop counts as Full and the Headroom to keep free.

Environment variables:

| Variable | Meaning |
| --- | --- |
| `SIRB_HOME` | Where sirb keeps its state (default `~/.sirb`) |
| `SIRB_TMUX_SOCKET` | Name of the tmux socket sirb uses (default `sirb`). A dev and test knob |
| `SIRB_KEYCHAIN_SERVICE` | Keychain service name for Provider Logins. A test knob |

## Wave 1 limits

- Laptop only: no remote Machines and no cloud (`sirb new --on` accepts only `laptop`).
- No Checkpoints, so no `lost` Agent State; Agents are `blocked`, `working`, `done`, `idle` or `stopped`.
- No Agent Profile sync.

## Before tagging v0.1.0-wave1 (dogfood checklist)

- [ ] Run one real working session with an Agent of each of the four CLIs (Claude Code, Codex, Gemini CLI, OpenCode).
- [ ] Confirm Gemini `--policy` rules beat its default ask.
- [ ] Confirm the OpenCode plugin events fire in the TUI.
- [ ] Confirm Gemini's system-defaults override does not hide an existing system defaults file.
- [ ] Re-capture the blocked and working fixtures in `internal/adapter/testdata` from live runs.
