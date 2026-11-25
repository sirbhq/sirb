# Changelog

All notable changes to sirb are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [v0.1.0-wave1] - 2026-11-25

First internal release: the local fleet.

### Added

- Run many Agents (Claude Code, Codex, Gemini CLI, OpenCode) on your laptop, each in its own git Worktree and Result Branch (`sirb/<name>`).
- Agent States (blocked, working, done, idle, stopped) from Agent CLI hooks and terminal watching, with desktop notifications when an Agent needs you.
- Dashboard: Workspaces sidebar with per-Agent CPU, memory and tokens, overview, diff and merge popups, splits, right-click menu, and plain tabs (`sirb shell`) that notice Agent CLIs started by hand.
- Provider Logins kept in the system keychain; per-Workspace Permission Rules and setup command in `.sirb.toml`.
- Commands: `new`, `shell`, `title`, `ls`, `attach`, `diff`, `merge`, `stop`, `resume`, `rm`, `fleet`, `auth`, `overview`, `version`, with `--json` output.

[v0.1.0-wave1]: https://github.com/sirbhq/sirb/releases/tag/v0.1.0-wave1
