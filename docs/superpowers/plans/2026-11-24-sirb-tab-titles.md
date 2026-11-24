# sirb: tab and Agent titles

**Why (user, 2026-11-24):** "can we add name of the tabs?" herdr shows titles like `vacayou · Planning the…`, `weno · SOC2`.

## Behaviour
- Record gets `Title string` (json `title`) and `TitleSet bool` (json `title_set`, true when the user named it).
- **Automatic title:** each watcher pass reads tmux `#{pane_title}` for every pane (add it to the existing `Panes()` list-panes format — no extra tmux call). Agent CLIs (Claude Code, Codex, …) set the terminal title via OSC to a summary of the work. When `TitleSet` is false and the pane title is meaningful, store it as `Title`.
  - Not meaningful (ignore): empty; equal to the machine's hostname or short hostname (tmux's default pane title); equal to the shell's name (`zsh`, `bash`, `fish`, `sh`, `-zsh`); a path (starts with `/` or `~`).
  - Strip leading status glyphs/spinner characters agents prepend (e.g. `✳ `, `⠂ `, `✻ `, braille spinner chars U+2800–U+28FF, `* `) and trim spaces; cap at 60 runes.
  - Write only on change, via the race-safe `update`/`set` path.
  - When a tab's detected Agent exits (back to plain shell), clear an automatic Title (not a user-set one).
- **Manual title:** `sirb title <agent-or-tab> "text"` sets Title, TitleSet=true; `sirb title <x> --clear` (or empty text) clears it and returns to automatic. Sidebar key `t` opens a tmux `command-prompt -p "title:" "run-shell \"<sirb> title --selected '%%'\""`-style prompt for the highlighted row (quote safely; a title with quotes/`#`/`;` must arrive verbatim — prefer passing it via a temp env or `--` argument quoting that tmux cannot break; test with `it's #1; "ok"`). `--selected` uses dash.Selected like diff/merge.
- **Display:** sidebar row `name · title` when Title is set, else the current `name · <detected or shell>` / name; truncate to the sidebar width with `…`. `ls` and overview: add a TITLE column after AGENT (ls JSON key `title`). Applies to plain tabs, worktree shells and `sirb new` Agents alike (an Agent without a title keeps showing its Task-based name).
- tmux window name for the Agent's window: keep as is (IDs), no change.

## Tests (hermetic, internal/testenv; never touch the real `sirb` socket or ~/.sirb — a live dashboard is running)
- A pane printing `\033]2;✳ Fix the login bug\007` → after Observe, Title "Fix the login bug".
- Hostname/shell/path titles are ignored.
- `sirb title x "it's #1; \"ok\""` stores the text verbatim, TitleSet true; Observe no longer overwrites it; `--clear` returns to automatic.
- Agent exit in a plain tab clears an automatic title, keeps a manual one.
- Sidebar golden shows `shell · Fix the login bug`; ls column + JSON key; `t` binding/prompt command built with safe quoting (unit-test the argv/command string).
