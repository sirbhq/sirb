# sirb: new shell tabs with agent detection

**Why:** in herdr the user presses `+`, gets a terminal, starts `claude` (or any agent) by hand, and herdr picks it up. sirb only knows Agents started with `sirb new <cli> "task"`; the user cannot open a new session from the dashboard.

**Goal:** `ctrl+b c` (and sidebar `c`, and `sirb shell`) opens a plain shell in a fresh Worktree of the current Workspace, shown in the sidebar like an Agent. sirb detects which Agent CLI the user starts in it and tracks its Agent State.

## Decisions (made with the user, 2026-11-24)
- A shell tab always gets its own Worktree and Result Branch `sirb/<name>`, same as `sirb new` (keeps agents from overwriting each other).
- Name: `shell`, `shell-2`, … via the existing UniqueName rules (`--name` overrides).
- Hand-started agents get no sirb hooks / Provider Login / Permission Rules; their states come from terminal watching (adapter.Blocked + screen-change rules already in Observe).

## Design
- Record: `CLI` is `"shell"` for these. Add `Detected string` (json `detected`): the Agent CLI currently running in the pane, `""` when none.
- `agent.StartShell(o StartOpts) (Record, error)`: same path as Start (Workspace detect, `.sirb.toml` extra_files and setup, name, Base, AddWorktree, record, `openWindow`, pane tag, rollback) but no adapter checks, no Full check is skipped (Full applies, `--force` overrides), state `idle`, Task "". Window command: `sirb exec-shell <id>`, which runs setup (if any, same failure message), then `syscall.Exec`s `$SHELL -l` (fallback `/bin/sh`) in the Worktree. Reuse Start's code; don't duplicate it.
- Detection (in `Watcher.Observe`, shell records only): list the pane's process tree (pane pid + descendants, via the same process-tree helper usage uses / gopsutil). The CLI is detected if any process's executable base name or argv[0]/argv[1] base name is one of `claude`, `codex`, `gemini`, `opencode` (gemini and codex may run as `node …/gemini` / `node …/codex`). Pick the first match by that order.
  - Detected changes "" → cli: set `Detected`, state `working`, then apply that adapter's screen-watching rules (Blocked → blocked, changing → working, static ≥15s → done) exactly as for no-hook adapters, regardless of the adapter's HasHooks.
  - Detected cli → "": the agent exited; checkpoint-commit (same path as done), state `idle`, `Detected` "".
  - All writes via the existing race-safe `update`/`set` guards.
- Stop/Resume/rm/diff/merge/attach work unchanged for shell records. Resume of a shell record reopens `exec-shell` (no SIRB_RESUME semantics needed).
- Sidebar row: `name · <detected or "shell">` with the Machine; state symbol as today (idle `·` when no agent). Overview CLI/SUB columns: use Detected if set, else `shell`; SUB `–`.
- CLI: `sirb shell [--name N] [--force]` (+ `--json`), and `sirb shell --prompt` used by the popup: no questions, starts in the selected Agent's Workspace root (same rule as `new --prompt`), then dash.Show.
- Keys: tmux conf `bind c run-shell "<sirb> shell --prompt"` (run-shell, no popup needed; errors shown via display-message); sidebar key `c` does the same through Actions. README keys table: add `c` (new shell tab).
- `ls` CLI column shows `shell` or `shell→claude` style: `<cli>` = Detected if set else `shell`.

## Tests (TDD, hermetic via internal/testenv)
- StartShell end to end: record CLI shell, state idle, Worktree on sirb/shell, pane alive, pane runs a shell in the Worktree (send `pwd`, capture shows the Worktree path).
- Detection: in a shell tab, run a fake `claude` script (on PATH) that prints a working line then sleeps → after Observe: Detected "claude", state working; fake prints the claude blocked fixture → blocked; kill the fake → Detected "", state idle, checkpoint commit made if the Worktree was dirty.
- gemini detection via `node`-style argv: a fake executable named `node` invoked as `node /x/gemini` is detected as gemini.
- Sidebar golden includes a shell row (`shell · claude`).
- `sirb shell --prompt` CLI test: creates the tab and shows it in the dash slot.
- Conf test: `c` binding present.
