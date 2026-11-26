# Changelog

All notable changes to sirb are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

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

[v0.1.2]: https://github.com/sirbhq/sirb/releases/tag/v0.1.2
[v0.1.1]: https://github.com/sirbhq/sirb/releases/tag/v0.1.1
[v0.1.0]: https://github.com/sirbhq/sirb/releases/tag/v0.1.0
