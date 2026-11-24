# sirb: plain tabs like herdr

**Why (user, 2026-11-24):** "why c needs a git repo, it should work like herdr, opens a general one anywhere; if it is within a folder it auto-detects." This replaces the earlier decision that every shell tab gets its own Worktree.

## Behaviour
- `c` (sidebar), `ctrl+b c` and `sirb shell` open a **plain tab**: `$SHELL -l` in a directory, no git required, no Worktree, no branch, no checkpoint commits.
  - Start directory: `sirb shell` → the current directory; `--prompt` (keys) → the selected tab's/Agent's current directory if any, else the dashboard pane's `#{pane_current_path}`, else `$HOME`.
- **Placement in the sidebar follows the shell's current directory**, read each watcher pass from tmux `#{pane_current_path}`:
  - inside a git repo → the repo's Workspace name (reuse workspace detection; registering the repo in workspaces.json is fine);
  - otherwise → the directory's base name (`~` for $HOME).
  - Stored in a new record field `Place` (json `place`) plus `Dir` (json `dir`); sidebar, ls and overview group/show by `Place` when set, else `Workspace`.
- Agent CLI detection stays exactly as built (Detected, states from the screen, two-pass exit debounce). On agent exit: back to idle, **no commit** (no Worktree).
- Identity: the record's ID must not change when the user `cd`s. Plain tabs use the fixed Workspace `tabs` (ID `tabs/shell`, `tabs/shell-2`, …); names via UniqueName against existing `tabs/*` records.
- Commands on a plain tab:
  - `stop` kills the pane, state stopped (no commit); `resume` reopens a shell in the last known `Dir` (fallback $HOME); `rm` stops and deletes the record (nothing on disk to remove); `attach` works.
  - `diff`, `merge` (and dashboard `d`/`m` on a plain tab) → error `"<name> is a plain tab: no Result Branch (use sirb new for an Agent with its own Worktree)"`.
  - Full check: plain tabs skip it (they don't create a Worktree).
- Keep the Worktree shell as `sirb shell --worktree` (the existing StartShell path) so nothing already built is lost; keys open plain tabs.
- Existing records with CLI `shell` and a Worktree keep working unchanged.

## Tests (hermetic via internal/testenv; never touch the real `sirb` socket or ~/.sirb — a live dashboard is running)
- `sirb shell` from a non-git temp dir opens a tab: record Workspace `tabs`, no Worktree, pane alive, `pwd` in the pane = that dir.
- Watcher updates Place/Dir: `cd` into a git repo in the pane → Place = repo Workspace name; `cd` into a plain folder → Place = folder name.
- Agent detection in a plain tab: fake claude → `Detected` claude, working/blocked; exit → idle, no git commit anywhere.
- `diff`/`merge` on a plain tab → the error above; `rm` removes the record; `resume` reopens in Dir.
- Sidebar golden: a plain tab grouped under its Place (`weno` style), row `shell · claude`.
- `--prompt` from a dashboard whose cwd is not a git repo works (the bug the user hit).
