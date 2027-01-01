# Changelog

All notable changes to sirb are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

Cloud Machines: when the laptop and your servers are busy, Agents run on a server sirb creates in your own cloud account.

### Added

- `sirb cloud add hetzner|aws|gcp` connects a cloud account, `sirb cloud ls` lists what is running in each one, and `sirb cloud rm` disconnects it. Hetzner uses an API token (use a separate project named sirb and a Read & Write token) saved in your keychain. AWS and GCP use your own `aws` or `gcloud` login and profile; sirb stores no AWS or GCP credentials.
- Placement can create a Cloud Machine when the laptop and every Owned Machine are Full or at their limit. It asks first (`Laptop and servers are busy. Create a Cloud Machine on hetzner (cx22, nbg1, about $0.0083/h)? [y/N]`); nothing is created unless you answer `y` or `yes`, and without a terminal nothing is created unless it fits within `[cloud] daily_limit_usd`. That limit in the global config lets sirb create one without asking, up to that much per day; the default, 0, always asks.
- A Cloud Machine is reused: the next Agent goes to it while it has room, and a stopped one is started first. `sirb new --on <account>` asks for one.
- A Cloud Machine shuts itself down when it has had no working or blocked Agent for 15 minutes (`idle_minutes`), even with the laptop closed. AWS and GCP Machines stop and keep their disk; Hetzner bills stopped servers, so a Hetzner Machine deletes itself, but only after the laptop holds its latest Checkpoints. A blocked Agent keeps it up for 2 hours (`blocked_hours`).
- A stopped AWS or GCP Machine is deleted after 24 hours (`delete_after_hours`), once its work is fetched. Agents on a stopped Machine show as stopped, not lost, and `sirb resume` or `sirb machine start` starts it again.
- `sirb machine rm` on a Cloud Machine fetches its work, then deletes the server. It asks first and refuses while an Agent there is running.
- Spend: `sirb fleet` shows today's Cloud Machine total (`today_usd` in `--json`). The dashboard's Fleet panel shows it too, with the price per hour of each running, Idle or unreachable Cloud Machine, `idle · stops in N min` while it is Idle, and `stopped` (no price) while stopped. Prices leave out the public IPv4 address and a stopped Machine's disk (a few cents a day). `sirb cloud ls` lists every instance with its state and price per hour and flags one sirb does not track, so a forgotten one cannot keep billing unseen.
- Real-cloud smoke tests (`go test -tags cloud ./internal/cloud -run Real`, with `SIRB_REAL_HETZNER`, `SIRB_REAL_AWS` or `SIRB_REAL_GCP`), for developers; each run costs under $0.05.

### Safe by design

- sirb creates, stops and deletes only Cloud Machines it created itself, labelled `sirb`. Your Owned Machines and the rest of your cloud account are never touched, and it checks again before every delete.
- Your work is fetched to the laptop before a Cloud Machine is deleted; if the fetch fails, nothing is deleted.
- The Hetzner token is handed to the Machine Helper over ssh stdin whenever it needs it (after a restart, for example) and never written to the server's disk. AWS and GCP Machines never get a token.
### Fixed

- Stopping or removing a local Agent can no longer race `sirb watch` into resuming it.

## [v0.2.1] - 2026-12-04

The same code as v0.2.0, released again after a cleanup of the git history. v0.2.0 is retracted; use v0.2.1.

## [v0.2.0] - 2026-12-03

Owned Machines: run Agents on your own servers over SSH.

### Added

- After tmux or the Mac restarts, sirb reopens every Agent and tab that was running; a Claude Code tab comes back to its own conversation (`claude --resume <id>`).
- The dashboard's new-Agent popup (`n`) asks where to run it when you have servers; sirb copies the repo there.
- `sirb move` (and right-click → Move to <server>) also moves an Agent from the laptop to a server, with its uncommitted work and conversation.
- Adding a server offers to log in to Claude Code once for all your servers (`claude setup-token`, saved in the keychain).
- Copying text in sirb's tmux (mouse drag, double or triple click) now reaches the system clipboard (pbcopy, wl-copy or xclip).
- `machine add` installs on the server the Agent CLIs you have on the laptop, and the Fleet panel shows an empty server's memory, disk and CPU instead of "unreachable".
- Add a server by its address alone: `user@ip` or `user@host:port`, no `~/.ssh/config` entry needed.
- Manage servers from the dashboard: `a` adds one; right-click one in the Fleet panel to open a shell, set its Agent limit or remove it (`sirb machine limit`; `machine rm` refuses while Agents run there).
- `sirb move <agent> --to laptop` (or right-click → Move to laptop) moves an Agent off a server with its work and conversation.
- Notifications when an Agent finishes ("api-tests finished: Fix the login bug") and when its Machine stops answering ("api-tests is lost"); "needs you" now says what the Agent is working on.

- `sirb machine add|ls|rm|ssh`: add your own Linux or macOS servers. sirb uses your `ssh` and its config, checks each server for git 2.40+ and tmux 3.3+ and says what is missing (an unknown host key too: accept it once with `ssh <target>`), offers to install git or tmux only when you say yes, and copies itself there as the Machine Helper.
- `sirb new --on <machine>` starts an Agent on a server. Your code goes there with git over ssh, and the Agent's work comes back to `sirb/<agent>`, so `diff` and `merge` work as usual.
- Placement: without `--on`, an Agent goes to the laptop unless it is Full or short of Headroom, then to the first server with room (`--max-agents` sets an Agent Limit). Servers are only asked when the laptop is skipped.
- Provider Logins reach a server's Agent without ever being written to its disk or put in a command line.
- Checkpoints: every 5 minutes and on done or blocked, the Agent's work is saved to a hidden ref and fetched to the laptop.
- The `lost` Agent State: a server that has not answered for 60 seconds turns its Agents lost; they come back by themselves when it answers. `r` or `sirb resume` restarts a lost Agent from its last Checkpoint on the first other server with room, never on the laptop unless you run `sirb resume <agent> --on laptop`. Claude Code and Gemini CLI keep their conversation; Codex and OpenCode start again from their task.
- Your Agent Profile (e.g. `~/.claude/CLAUDE.md`, skills and commands) and Extra Files follow Agents to servers. Claude Code's MCP servers go too, except those with secrets in their config unless you list them under `[sync] mcp`.
- A server's Agent installs its Agent CLI there if it is missing (needs curl or npm).
- Agents on a server run inside the repo's dev container when it has one and the server has the devcontainer CLI and Docker. On the laptop `.devcontainer` is ignored.
- The sidebar groups Agents by Machine, and the Fleet panel and `sirb fleet` show every Machine's load.

### Changed

- Opening a shell on a server no longer leaves a long `ssh -o …` line in your shell history.

- The right-click menu stays readable while the sidebar refreshes (tmux 3.8 drew pane output over it).
- A profile file the user can't read (e.g. left by `sudo claude`) is skipped instead of stopping the whole Agent Profile sync.
- Moving an Agent off a server no longer fails when the watcher fetches its refs at the same moment.
- When a server can't be reached, `diff` and `merge` use the work fetched last and say how old it is, and `rm` needs `--force`.
- `sirb shell --on <machine>` is refused: shell tabs stay on the laptop; use `sirb machine ssh <machine>`.

## [v0.1.2] - 2026-11-26

### Added

- Double-click a link in a tab to open it in the browser.
- A titled tab shows only its title in the sidebar.
- The right-click menu and popups match the sidebar: rounded border, the terminal's background, the highlighted item in the accent blue.

### Fixed

- The right-click menu stays open after the button is released (tmux 3.5 or newer).
- Esc and ctrl+c close sirb's popups (new Agent, merge, rename).
- The sidebar no longer leaves a second copy of itself after a resize, and scrolls when it is taller than its pane.

## [v0.1.1] - 2026-11-25

### Changed

- A Full laptop (80% memory, disk or CPU by default) no longer refuses new Agents: it warns and starts them, until sirb can place Agents on other Machines.

### Fixed

- Agents no longer stop at "do you trust this folder?": sirb trusts each Agent's own Worktree for Claude Code, Codex and Gemini CLI.
- A trust or sign-in question on an Agent's screen shows as blocked, not working or done.
- Gemini CLI 0.71 ignores sirb's hooks file, so sirb now follows Gemini's state from its screen.
- Detecting the Agent CLI in a tab takes about 0.1 s instead of several seconds on a busy Mac.
- A long hostname no longer shows up as a tab title.

## [v0.1.0] - 2026-11-25

First internal release: the local fleet.

### Added

- Run many Agents (Claude Code, Codex, Gemini CLI, OpenCode) on your laptop, each in its own git Worktree and Result Branch (`sirb/<name>`).
- Agent States (blocked, working, done, idle, stopped) from Agent CLI hooks and terminal watching, with desktop notifications when an Agent needs you.
- Dashboard: Workspaces sidebar with per-Agent CPU, memory and tokens, overview, diff and merge popups, splits, right-click menu, and plain tabs (`sirb shell`) that notice Agent CLIs started by hand.
- Provider Logins kept in the system keychain; per-Workspace Permission Rules and setup command in `.sirb.toml`.
- Commands: `new`, `shell`, `title`, `ls`, `attach`, `diff`, `merge`, `stop`, `resume`, `rm`, `fleet`, `auth`, `overview`, `version`, with `--json` output.

[v0.2.1]: https://github.com/sirbhq/sirb/releases/tag/v0.2.1
[v0.2.0]: https://github.com/sirbhq/sirb/releases/tag/v0.2.0
[v0.1.2]: https://github.com/sirbhq/sirb/releases/tag/v0.1.2
[v0.1.1]: https://github.com/sirbhq/sirb/releases/tag/v0.1.1
[v0.1.0]: https://github.com/sirbhq/sirb/releases/tag/v0.1.0
