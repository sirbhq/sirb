<p align="center">
  <a href="https://sirbhq.com">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
      <img src="docs/assets/logo-light.svg" alt="sirb" width="160">
    </picture>
  </a>
</p>

<p align="center"><a href="https://sirbhq.com"><b>sirbhq.com</b></a></p>

[![ci](https://github.com/sirbhq/sirb/actions/workflows/ci.yml/badge.svg)](https://github.com/sirbhq/sirb/actions/workflows/ci.yml)
[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
[![Go Reference](https://pkg.go.dev/badge/github.com/sirbhq/sirb.svg)](https://pkg.go.dev/github.com/sirbhq/sirb)

Run many AI coding agents (Claude Code, Codex, Gemini CLI, OpenCode) at once, on your laptop, on your own servers over SSH, and on Cloud Machines in your own Hetzner, AWS or GCP account. Each Agent works on its own task in its own git Worktree inside tmux, and sirb shows which ones need you.

Terms such as Workspace, Agent, Worktree and Result Branch are defined in [`CONTEXT.md`](CONTEXT.md). The design is in [`docs/design.md`](docs/design.md), the decisions behind it in [`docs/adr/`](docs/adr/).

## Install

```
go install github.com/sirbhq/sirb/cmd/sirb@latest
```

Requirements:

- tmux 3.3 or newer
- git 2.40 or newer
- Go (the version in `go.mod` or newer), only to build from source

You also need at least one Agent CLI installed (`claude`, `codex`, `gemini` or `opencode`).

## Quick start

```
sirb auth add claude                 # save a Provider Login in your keychain (secret is read with echo off)
sirb new claude "fix the login bug"  # start an Agent in its own Worktree, in the current repo
sirb                                 # open the dashboard
```

Without the dashboard, everything is a plain command. For scripts, `--json` works on the commands that print a result (`ls`, `fleet`, `machine add|ls|rm|ssh`, `auth ls`, `new`, `shell`, `title`, `diff`, `merge`, `stop`, `resume`, `rm`, `version`); `attach`, `overview` and the dashboard are interactive:

| Command | What it does |
| --- | --- |
| `sirb new <cli> "<task>"` | Start an Agent (`--name`). Placement picks the Machine; `--on <machine>` picks it yourself. See [Owned Machines](#owned-machines) |
| `sirb shell` | Open a plain tab: a shell in the current directory (`--dir`), no git needed; start any Agent CLI in it by hand and sirb tracks it (`--name`). `--worktree` opens a shell tab in a new Worktree of this repo instead (branch `sirb/shell`, …; `--force`). See [Tabs](#tabs) |
| `sirb title <agent> "<text>"` | Name an Agent or tab; the name shows in the sidebar, `ls` and the overview, and sirb no longer takes the title from its Agent CLI. `--clear` (or empty text) goes back to that automatic title; `--selected` names the one selected in the dashboard |
| `sirb ls` | List Agents and tabs and their Agent State (a tab's CLI shows as `shell`, or `shell→claude` while an Agent CLI runs in it; a plain tab's WORKSPACE is its Place and its BRANCH `-`) |
| `sirb attach <agent>` | Open the Agent's tmux window |
| `sirb diff <agent>` | Show the Agent's changes, in `$PAGER`; sirb commits the Agent's Worktree first, so edits it has not committed yet are included |
| `sirb merge <agent>` | Merge the Agent's Result Branch (`sirb/<agent>`) into your current branch (`--squash`); sirb commits the Worktree first. Refuses while a git cherry-pick, revert, merge or rebase is in progress |
| `sirb stop <agent>` | Stop an Agent, keeping its Worktree and work |
| `sirb resume <agent>` | Restart a stopped Agent in its Worktree, or a `lost` one from its Checkpoint (`--on <machine>` or `--on laptop` picks where) |
| `sirb rm <agent>` | Stop an Agent and delete its Worktree; the branch is kept (`--delete-branch` removes it too, but refuses while the branch has work not merged into your current branch; `--force` overrides. For an Agent whose Machine can't be reached, `rm` needs `--force`) |
| `sirb fleet` | Show each Machine's load and whether it is Full |
| `sirb machine add\|ls\|rm\|limit\|ssh` | Manage Owned Machines; `ssh` opens a tab logged in to one |
| `sirb move <agent> --to <machine\|laptop>` | Move an Agent between the laptop and your servers, with its work (uncommitted edits included) and conversation. On the laptop, its Worktree is removed after the move; its branch stays |
| `sirb auth add\|ls\|rm <cli>` | Manage Provider Logins |
| `sirb overview` | Full-screen table of every Agent |
| `sirb version` | Print the version |

If tmux or your Mac restarts, sirb reopens every Agent and tab that was running when it starts again: Agents continue their conversation, and a tab where Claude Code ran gets `claude --resume` for its own conversation. Anything you stopped stays stopped.

## Dashboard keys

The dashboard uses the `ctrl+b` prefix, as herdr does.

| Keys | Action |
| --- | --- |
| `ctrl+b n` | New Agent |
| `ctrl+b c` | New plain tab, where the selected tab or Agent is, else in the dashboard pane's directory (`c` in the sidebar too) |
| `ctrl+b v` | Split the pane to the right |
| `ctrl+b -` | Split the pane downward |
| `ctrl+b w` | Focus the Workspaces sidebar |
| `ctrl+b o` | Overview of all Agents |
| `ctrl+b d` | Diff of the selected Agent (not a plain tab: it has no Result Branch) |
| `ctrl+b m` | Merge the selected Agent's Result Branch (not a plain tab) |
| `ctrl+b q` | Detach |
| `t` (in the sidebar) | Rename the selected tab or Agent, starting from its current title (empty clears it) |
| right click (in the sidebar) | Menu for that row: New tab, Rename, Close (Close removes a plain tab; for an Agent it stops it and deletes its Worktree, keeping its branch, as `sirb rm`). On empty space: New tab. A left click shows the row |

## Tabs

sirb has two kinds of things in the sidebar:

- **Agents** (`sirb new`, `ctrl+b n`) each get their own Worktree and Result Branch (`sirb/<name>`). sirb starts the Agent CLI with its hooks, Provider Login and Permission Rules, commits its work, and `diff`/`merge` bring the work back. Use an Agent for a task whose changes you want kept apart from your checkout.
- **Plain tabs** (`c`, `ctrl+b c`, `sirb shell`) are your login shell in a directory, as in herdr: no git needed, no Worktree, no branch, nothing committed. Open one anywhere.

A plain tab is grouped by where its shell is now, read every second: inside a git repo it shows under that repo's Workspace; anywhere else under the folder's name (`~` for your home). `cd` and it moves; its ID (`tabs/shell`, `tabs/shell-2`, …) stays the same.

When you start `claude`, `codex`, `gemini` or `opencode` in a tab, sirb notices: the row reads `shell · claude`, the tab turns `working`, and its Agent State comes from watching the terminal (blocked on a permission prompt, done when the screen stops changing), since an Agent CLI started by hand gets no sirb hooks, Provider Login or Permission Rules. When it exits, the tab goes back to `idle`.

Rows carry a title, as in herdr: when an Agent CLI sets the terminal title to what it is working on (Claude Code does), the row reads `shell · Fix the login bug` (`fix-login · …` for an Agent), and `ls` and the overview show it in a TITLE column. A tab's automatic title goes away when its Agent CLI exits. Rename a row with `t` or right click → Rename in the sidebar, or `sirb title`; a name you give is kept until you clear it.

On a plain tab, `stop` closes the shell, `resume` opens a new one in its last directory (`$HOME` if that is gone), `rm` forgets it (there is nothing on disk to delete) and `attach` works as usual. `diff` and `merge` refuse: a plain tab has no Result Branch.

`sirb shell --worktree` still opens the older kind of shell tab: a shell in its own new Worktree (branch `sirb/shell`, …), where an Agent CLI's exit commits the Worktree and `diff`/`merge` work as for an Agent.

## Owned Machines

Your own servers can run Agents too. sirb reaches them with your `ssh`, so your `~/.ssh/config`, keys and ssh-agent work as usual. A server needs Linux or macOS, ssh without a password prompt and with its host key already accepted (run `ssh <target>` once and check the fingerprint), `sh`, git 2.40 or newer and tmux 3.3 or newer. curl or npm is needed only if sirb has to install an Agent CLI there.

```
sirb machine add homebox --ssh me@192.168.1.20 --max-agents 3
sirb new claude "add api tests" --on homebox
```

`machine add` checks the server, offers to install git or tmux if they are missing (with apt-get, dnf or brew, and only if you say yes), copies sirb there as the Machine Helper, and installs each Agent CLI you have on the laptop that the server lacks. If you use Claude Code and have no Claude Provider Login saved, it then offers to log you in: it runs `claude setup-token` on the laptop (your browser opens) and saves the token in your keychain, so every Claude Code Agent on your servers uses it. The token never goes to a server's disk. For the other CLIs, save a login with `sirb auth add <cli>`. sirb never stops, deletes or reconfigures your servers.

The address is `user@ip`, `user@host:port` for a non-standard port, or a name from `~/.ssh/config`. In the dashboard, `a` adds a server; right-click one in the Fleet panel to open a shell on it, set its Agent limit or remove it, and right-click an Agent to move it: from a server to the laptop, or from the laptop to any of your servers. `machine rm` only forgets the server, and refuses while Agents still run there.

- **Placement.** Without `--on`, an Agent starts on the laptop unless the laptop is Full or short of Headroom. Then it goes to the first Owned Machine, in the order you added them, that is not Full and not at its Agent Limit (`--max-agents`, 0 = none). Servers are only asked when the laptop is skipped. If nothing has room, the Agent starts on the laptop with a warning. Running Agents are never moved.
- **Code and results.** sirb pushes your code to the server with git over ssh and fetches the Agent's work back to `sirb/<agent>`, so `diff` and `merge` work as for a local Agent. Extra Files and your Agent Profile (e.g. `~/.claude/CLAUDE.md`) go along. MCP servers with secrets in their config go only when listed in the global config under `[sync] mcp = [...]`.
- **Provider Logins** stay in your keychain. sirb hands one to the Agent when it starts; it is never written to the server's disk or put in a command line.
- **Checkpoints.** Every 5 minutes, and whenever an Agent is done or blocked, the server saves its work to a hidden ref, and sirb fetches it.
- **lost.** A server that has not answered for 60 seconds turns its Agents `lost`. They keep running there, and they get their real state back when it answers again. To move a lost Agent, press `r` in the dashboard or run `sirb resume <agent>`: it restarts from its last Checkpoint on the first other server with room. It never restarts on the laptop by itself, because its files and conversation were written on the server; run `sirb resume <agent> --on laptop` to ask for that. Claude Code and Gemini CLI keep their conversation. Codex and OpenCode start again from their task.
- **While a server is down,** `diff` and `merge` use the work fetched last and say how old it is. `rm` needs `--force`, because sirb can't check the server's Worktree.
- **Dev containers.** On a server only: if the repo has a `.devcontainer` and the server has the devcontainer CLI and Docker, the Agent runs inside the container, as its `remoteUser`. If Claude Code asks there whether to trust the folder, the Agent shows as blocked. On the laptop `.devcontainer` is ignored.
- **Shell tabs** stay on the laptop. Use `sirb machine ssh homebox` for a tab logged in to the server.

## Cloud Machines

When the laptop and your servers are busy, sirb can run an Agent on a server it creates in your own Hetzner, AWS or Google Cloud account. You pay the provider directly. sirb never creates a Cloud Machine without your yes, unless you set a daily limit.

```
sirb cloud add hetzner          # asks for an API token
sirb cloud add aws --profile work
sirb cloud add gcp --project my-project
sirb cloud ls
```

- **Hetzner.** Create a separate project named `sirb` in the Hetzner console and a Read & Write API token in it; sirb deletes only servers in that project that it created. The token goes in your keychain.
- **AWS and GCP.** sirb runs your own `aws` or `gcloud`, with the profile or project you name, so your login, SSO and MFA keep working. sirb stores no AWS or GCP credentials. Install the CLI and log in first.
- **Consent.** `sirb new` on a busy laptop asks `Laptop and servers are busy. Create a Cloud Machine on hetzner (cx22, nbg1, about $0.0083/h)? [y/N]` and creates nothing unless you answer `y` or `yes`. Without a terminal it creates nothing unless the Machine fits within `[cloud] daily_limit_usd`. To let sirb create one without asking, set that limit in the global config: `[cloud] daily_limit_usd = 2.00`. A new Machine is created only if today's spend plus an hour of it stays within the limit. The default, 0, always asks.
- **Placement.** The order is the laptop, your Owned Machines, then an existing Cloud Machine with room (a stopped one is started), then a new one. `sirb new --on <account>` asks for a Cloud Machine on that account.
- **Idle.** A Cloud Machine with no working or blocked Agent for `idle_minutes` (default 15) shuts itself down, even with the laptop closed. AWS and GCP Machines stop and keep their disk; a stopped Machine is started again by `sirb resume` or `sirb machine start <name>`. Hetzner bills stopped servers, so a Hetzner Machine deletes itself once the laptop has fetched its latest Checkpoints. A stopped AWS or GCP Machine is deleted after `delete_after_hours` (default 24), once its work is fetched. A blocked Agent keeps its Machine up for `blocked_hours` (default 2).
- **Spend.** `sirb fleet` ends with today's total (`today $0.12`; `today_usd` in `--json`). The dashboard's Fleet panel shows the same total, the price per hour of each running, Idle or unreachable Cloud Machine, `idle · stops in N min` (Hetzner: `deletes in`) while it is Idle, and `stopped` (no price) while it is stopped. Prices leave out the public IPv4 address and, while a Machine is stopped, its disk: a few cents a day. `sirb cloud ls` lists every sirb instance in each account with its state and price per hour, and flags any that sirb does not track so you can delete it.
- **Deleting.** `sirb machine rm <name>` deletes a Cloud Machine after fetching its Agents' work, and asks first (`--yes` skips). Nothing outside the instances sirb created is ever touched.

```toml
[cloud]
daily_limit_usd = 2.00   # 0 = always ask
idle_minutes = 15
delete_after_hours = 24
```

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

Global settings live in `~/.config/sirb/config.toml` (or `$XDG_CONFIG_HOME/sirb/config.toml`): your Owned Machines, your cloud accounts, the `[cloud]` limits, the thresholds at which a Machine counts as Full (default 80% of memory, disk or CPU) and the Headroom to keep free on the laptop.

Environment variables:

| Variable | Meaning |
| --- | --- |
| `SIRB_HOME` | Where sirb keeps its state (default `~/.sirb`) |
| `SIRB_TMUX_SOCKET` | Name of the tmux socket sirb uses (default `sirb`). A dev and test knob |
| `SIRB_KEYCHAIN_SERVICE` | Keychain service name for Provider Logins. A test knob |
| `SIRB_SSH` | The ssh binary sirb runs (default `ssh`). A test knob |

## Status

sirb is early. It runs Agents on your laptop, on your own servers over SSH, and on Cloud Machines in your Hetzner, AWS or Google Cloud account. DigitalOcean and Azure come later.

See [`CHANGELOG.md`](CHANGELOG.md) for what changed in each release.

## Contributing

Issues and pull requests are welcome: read [`CONTRIBUTING.md`](CONTRIBUTING.md) first. This project follows a [Code of Conduct](CODE_OF_CONDUCT.md). Report security issues privately as described in [`SECURITY.md`](SECURITY.md).

## License

[Apache License 2.0](LICENSE).
