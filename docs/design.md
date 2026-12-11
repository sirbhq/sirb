# sirb: design

Status: approved 2026-11-23 · wave 1 released as v0.1.0 · Glossary: [`CONTEXT.md`](../CONTEXT.md) · Decisions: [`adr/`](adr/)

Terms in **bold** are defined in `CONTEXT.md`; this document uses them exactly.

## 1. Intent

Developers now run many AI coding agents in parallel (Claude Code, Codex, Gemini CLI, OpenCode). Two problems follow:

1. **Too many Agents to manage.** Keeping track of what each one is doing, which needs input, and what it produced is hard.
2. **The laptop runs out.** Each Agent needs ~2–4 GB of memory plus disk for its own copy of the code; a laptop tops out at a handful.

sirb is one CLI that solves both: a herdr-style terminal dashboard for many Agents, **plus** the ability to treat the laptop and any added servers as one expandable **Fleet**. You configure it once; sirb decides where each new Agent runs, gets the code there, runs it, and brings the work back as a branch on your laptop.

The author is the first user (daily, on their own Mac, SSH servers and cloud accounts). The product is public: anyone can download it, connect their own machines and cloud accounts, and use it.

## 2. Goals

- One CLI and one dashboard for every Agent on every Machine.
- **Placement** is automatic by default (configure once), with a per-Agent manual override.
- Works with any Agent CLI through small adapters; launch set: Claude Code, Codex, Gemini CLI, OpenCode.
- Machines: **Local Machine**, **Owned Machines** (SSH), **Cloud Machines** on Hetzner, DigitalOcean, GCP, AWS and Azure.
- Per-Agent **Usage**: CPU, memory, disk, **Sub-agent** count.
- Never spends money on its own.

## 3. Non-goals (at launch)

- **Managed Machines** (servers provided by sirb itself): later, paid.
- GPU clouds / local models: coding Agents don't need GPUs (the model runs at the provider).
- Moving a running Agent between Machines.
- Windows as the Local Machine (Mac and Linux only at launch).
- Calling model APIs directly; sirb launches Agent CLIs, which own their models.
- Team / multi-user features.

## 4. Anti-goals (failure even if it "works")

- A forgotten Cloud Machine billing the user overnight.
- Provider Logins or `.env` secrets left lying on servers, or shared between users.
- The user's laptop becoming sluggish because sirb packed it full.
- Agent work getting lost (a Cloud Machine deleted before its Result Branch was fetched).
- Hidden referral links or any spend the user didn't approve.

## 5. Constraints

- Open source, Apache-2.0 (ADR-0003).
- Written in Go; a single binary that also runs as the **Machine Helper** on remote Machines (ADR-0001).
- Remote Machines: Linux or macOS, amd64 or arm64.
- Each user brings their own Provider Logins and cloud accounts; sirb stays within the Agent CLI providers' terms by never pooling credentials.
- Everything listed in §2 ships in the public launch. Internal testing happens in waves (§13).

## 6. Approaches considered

| Decision | Options | Chosen | Why |
|---|---|---|---|
| Session layer | herdr · tmux · own runtime | **tmux** behind an internal interface (ADR-0001) | Days not weeks; no dependency on a funded competitor; swappable later |
| Code transport | via GitHub · git over SSH · file sync | **git over SSH** + opt-in Extra Files sent with the Agent's start (ADR-0002, ADR-0004) | No forge creds on servers, works for any repo, clean reviewable result |
| Remote logins | log in per Machine · tokens from keychain · copy auth files | **tokens from keychain** as env vars; per-Machine login as fallback | Configure once; nothing written to remote disk; Mac Claude login is in Keychain so copying files fails |
| Machine Setup | setup script · dev containers · images | **setup command**, dev container automatically if present | Works for every project; images later as a speed-up |
| Permissions | always ask · per Machine kind · per Workspace rules | **per-Workspace Permission Rules** | Users decide per project; unlisted actions ask |
| Language | Go · Rust · TypeScript | **Go** | Cross-compiles the helper trivially; official SDKs for all 5 clouds; solid SSH lib; Bubble Tea for TUI |
| Business | fully open · open CLI + paid service · closed | **open CLI + paid service later** (ADR-0003) | Trust for a credential-holding tool; money from what forks can't copy |

## 7. How it works

### 7.1 Components

- **`sirb` CLI + dashboard** (Local Machine): commands and TUI. Both are thin clients of the local background server below.
- **Local background server** (`sirb server`, Local Machine; *Claude's call*): like herdr's server. Started automatically by the first `sirb` command, optional auto-start at login (launchd/systemd). Owns Placement, Provider Login access, git transport, cloud calls, Result Branch fetching, desktop notifications, spend tracking and delete timers, so all of these keep working when the dashboard is closed (`q` detaches). CLI commands and `--json` output talk to it over a local socket.
- **Machine Helper** (`sirb helper`, on every Machine including local): runs Agents in tmux sessions, reports Usage and Agent State, runs Setup, watches Idle time on Cloud Machines and stops the Machine itself.
- **Agent CLI adapters**: per CLI, how to launch it, pass its Provider Login, translate Permission Rules into its settings, detect `blocked`/`done` (via the CLI's hooks where available, otherwise terminal watching), and count Sub-agents (from the CLI's own hooks/session logs; Claude Code sub-agents are in-process and invisible to the OS).
- **Cloud adapters**: one interface (create, start, stop, delete, list, price) implemented for Hetzner, DigitalOcean, GCP, AWS, Azure.

### 7.2 Starting an Agent

```
sirb new claude "fix the login bug"          # in a repo; Workspace = this repo
sirb new codex "add api tests" --on homebox  # manual override
```

1. **Placement** picks a Machine (§7.3).
2. **Setup** ensures that Machine is ready for this Workspace (§7.6).
3. A **Worktree** is created on that Machine: locally a git worktree; remotely, sirb keeps one repo copy per Workspace per Machine (pushed via git over SSH, uncommitted changes as a temporary commit) and adds a worktree from it. **Extra Files**, if listed, travel with the start request to the Machine Helper.
4. The Machine Helper starts the Agent CLI in a tmux session in the Worktree, with the Provider Login as environment variables and Permission Rules applied.
5. The Agent appears in the dashboard immediately.

### 7.3 Placement

Order (the **Placement Policy**, configured once):

1. **Local Machine**, unless **Full** or Headroom would be violated.
2. **Owned Machines**, in the order listed, skipping Full ones or ones at their **Agent Limit**.
3. Existing **Cloud Machines** (running or stopped) with room.
4. A **new Cloud Machine**, only with the user's consent (prompt) or within a pre-set daily spend limit.

Users with no Owned Machines go straight from 1 to 3. **Full** = memory ≥ 80% or disk ≥ 80% or CPU ≥ 80% averaged over 1 minute (each configurable). Placement happens only at start; running Agents are never moved.

### 7.4 Results

When an Agent's work is ready, sirb fetches it to the Local Machine as **Result Branch** `sirb/<agent-name>`. The dashboard shows the diff size; `d` shows the diff, `m` merges. If the laptop is offline, the Agent keeps running; fetching happens when the laptop is back.

Mechanics (*Claude's calls*):
- **sirb commits**, not the Agent CLI: the Machine Helper commits the Worktree each time the Agent turns `done` or `blocked` (and at checkpoints, see Q15 outcome), so the Result Branch is always the latest state even if the Agent goes `done` → user input → `working` again.
- The Result Branch's **base** is the commit the Worktree started from (including the temporary commit of the user's uncommitted changes, if any). `d` diffs against that base and `m` applies **only the Agent's commits after the base** (cherry-pick/squash, user's choice), so the user's own uncommitted changes are never merged back onto themselves.
- "All Result Branches fetched" (delete safety) means: the Local Machine has the Worktree's latest commit, taken after the Agent's session ended.

### 7.5 Provider Logins

```
sirb auth add claude    # guides through `claude setup-token`
sirb auth add codex     # API key or token
sirb auth ls
```

Stored in the Local Machine's keychain. Passed to the Agent as environment variables at start; never written to remote disk; never shared between users. CLIs without a headless login fall back to the user logging in on that Machine once, through a sirb-opened terminal.

### 7.6 Machine Setup

- sirb always installs its own basics: git, tmux, the Machine Helper, the needed Agent CLIs.
- Then per Workspace: the `setup` command from `.sirb.toml`, or the project's `.devcontainer` if present (Agent runs inside that container).
- On first use sirb suggests a setup command by detecting `package.json`, `mise.toml`, `.tool-versions`, etc.
- Cached per Machine per Workspace: only the first Agent pays.
- On **Owned Machines**, system-wide installs (e.g. Docker) need the user's yes.

### 7.7 Cloud Machine lifecycle

- **Created** only on demand by Placement with consent or within the daily limit.
- **Reused** before another is created.
- **Stopped** after 15 min **Idle**, by the Machine Helper on the Machine itself (works with the laptop closed).
  - *Claude's call:* `working` and `blocked` Agents count as active; `done` and `idle` Agents do not. A `blocked` Agent keeps its Machine up for at most 2 h (configurable), then its Worktree is committed and the Machine may stop.
  - When a Machine stops, its Agents' terminal sessions end but their Worktrees stay; those Agents show as stopped and can be **resumed** in the same Worktree, which starts the Machine again. Starting a new Agent never wakes a stopped Machine unless Placement picks it.
  - **Per provider (decided):**
    - **AWS, GCP:** the Machine Helper shuts down the OS; the instance is created so that OS shutdown means *stop* (no compute billing). Deleted after 24 h stopped.
    - **Hetzner, DigitalOcean, Azure** (stopped servers still bill, or OS shutdown doesn't deallocate): no stopped state. When Idle, the Machine **deletes itself**, but only once its latest Checkpoints are on the Local Machine. If they aren't (laptop offline), it stays up and sirb warns the user rather than losing work.
    - For self-deletion each such Machine gets a credential that can **only delete itself**: a DigitalOcean scoped token, an Azure managed identity limited to that VM, a dedicated sirb-only Hetzner project token. No other cloud credential ever goes on a Machine.
- **Owned Machines are never stopped, deleted or reconfigured** by sirb. sirb only runs Agents on them (and, with a yes, installs Setup requirements).
- **Deleted** after 24 h stopped, but only once all its Result Branches are on the Local Machine.
- Running cost is always visible (dashboard status line, `sirb fleet`).

Machines are added once:

```
sirb machine add homebox --ssh me@192.168.1.20 --max-agents 3
sirb cloud add hetzner          # stores API token; shows signup (referral) link if no account
```

### 7.7a Checkpoints and lost Machines

- The Machine Helper saves a **Checkpoint** every 5 minutes and on every `done`/`blocked`: a commit of the Worktree to a hidden ref (`refs/sirb/checkpoints/<agent>`), fetched to the Local Machine whenever it's reachable. The user's branch list stays clean.
- Where the Agent CLI can resume a conversation (e.g. Claude Code, Codex), the Checkpoint also saves its session history, so a restart continues the conversation; otherwise the new Agent starts fresh from the saved code. *(Claude's call: resume where supported, per adapter.)* Built in wave 2: Claude Code and Gemini CLI keep their conversation; Codex and OpenCode keep theirs in SQLite, so they restart from their Task. Conversations are saved on the Machine to `refs/sirb/sessions/<agent>` and fetched with the Checkpoint.
- If a Machine stops answering (outage, power loss, provider suspension), its Agents become **`lost`**. `r` restarts a lost Agent from its latest Checkpoint on a Machine chosen by Placement.
- Agents on a stopped Cloud Machine are **`stopped`** and resume in their Worktree when the Machine starts again.

### 7.7b Agent Profiles

Each Agent CLI's **Agent Profile** (e.g. `~/.claude/CLAUDE.md`, skills, plugins, MCP server definitions) is synced to every Machine an Agent of that CLI runs on, **by default**, so the Agent behaves the same everywhere. MCP servers whose config contains secrets are **opt-in**, like Extra Files. Synced at Agent start; cached per Machine.

### 7.8 Permissions

Each Workspace may list **Permission Rules** in `.sirb.toml`; sirb translates them into each Agent CLI's own permission settings, identically on every Machine. Anything not listed asks the user (Agent goes `blocked`). No rules = everything asks.

### 7.9 Configuration

Global (`~/.config/sirb/config.toml`): Machines, cloud accounts, Placement Policy thresholds, Headroom, spend limit, idle/delete timeouts.
Per Workspace (`.sirb.toml`, committed in the repo):

```toml
setup = "mise install && pnpm install"

[sync]
extra_files = [".env.local"]          # opt-in, empty by default

[permissions]
allow = ["pnpm test", "pnpm lint", "git commit"]
```

## 8. Dashboard

herdr-style, same `ctrl+b` prefix keys as herdr so herdr users feel at home.

```
┌ WORKSPACES ─────────────┐┌ shop-api › fix-login · claude @ laptop ─────── blocked ┐
│ ▾ shop-api        ! 2   ││                                                        │
│   ! fix-login  laptop   ││  (live terminal of the Agent)                          │
│   ! api-tests  hetzner-1││  > Claude wants to run `rm -rf dist`. Allow? [y/n]     │
│   ▶ refactor   homebox  ││                                                        │
│ ▾ website         ✓ 1   │├ shop-api › refactor · claude @ homebox ─────── working ┤
│   ✓ docs       hetzner-1││  (second split pane)                                   │
│ ▸ mobile-app      ▶ 3   ││                                                        │
├ FLEET ──────────────────┤│                                                        │
│ laptop    mem 78% ▇▇▇▇▁ ││                                                        │
│ homebox   3/3 agents    ││                                                        │
│ hetzner-1 mem 31% ▇▇▁▁▁ ││                                                        │
│ gcp-1     stopped       ││                                                        │
│ today $0.42             ││                                                        │
└─────────────────────────┘└────────────────────────────────────────────────────────┘
 ctrl+b: n new agent · v/- split · w workspaces · o overview · d diff · m merge · q detach
```

- **Sidebar:** Workspaces with their Agents and the Machine each runs on; Workspace state rolls up from its Agents. `blocked` sorts to the top and triggers a desktop notification.
- **Fleet panel:** per-Machine fullness, Agent count / limit, Cloud Machine state, today's spend.
- **Panes:** live Agent terminals, split right/down, wherever the Agent runs.
- **Overview** (`ctrl+b o`): table of all Agents across all Workspaces with Machine, Agent State, Usage (CPU, memory, disk, Sub-agents) and Result Branch.
- **Agent States:** `blocked`, `working`, `done`, `idle` (as herdr), plus `stopped` and `lost` (§7.7a).
- Every action is also a plain command (`sirb ls`, `sirb attach <agent>`, `sirb new …`, `sirb fleet`) with `--json` output, so scripts and other agents can drive sirb.

## 9. Business

- Apache-2.0 CLI (ADR-0003).
- Referral links shown openly in `sirb cloud add <provider>` for providers with referral programs (terms to be verified before launch).
- Later paid service: Managed Machines, team features, remote-access relay.

## 10. Security summary

- Provider Logins: keychain locally, env vars remotely, never on remote disk.
- Extra Files (e.g. `.env`) only travel when listed; documented as readable by Agents on that Machine.
- Owned Machines: no system-wide changes without a yes.
- Cloud Machines live in the user's own account and are created only with consent / within a limit.

## 11. Decided by the author

tmux base with own dashboard; herdr-like UI with Workspaces sidebar + overview; per-Agent Usage incl. Sub-agents and disk; automatic Placement Policy local → SSH → cloud at 80% with manual override; worktrees by default; git over SSH + opt-in Extra Files; Provider Logins from keychain; cloud lifecycle (on demand, reuse, 15 min stop, 24 h delete); multiple Agents per Machine with optional Agent Limit; everything in public launch, internal testing in waves; providers Hetzner, DigitalOcean, GCP, AWS, Azure; Go; setup command + dev containers; open-source CLI + paid service later; per-Workspace Permission Rules; on Hetzner/DigitalOcean/Azure Cloud Machines delete themselves instead of stopping, using a self-delete-only credential; Owned Machines are never stopped/deleted by sirb; Agent Profiles sync by default (secret MCP opt-in); Checkpoints for state saving with `lost` restart.

## 12. Calls made by Claude (open to correction)

- `blocked` detection via CLI hooks where available, terminal watching otherwise.
- No Permission Rules ⇒ everything asks.
- Local Machine OS at launch: macOS and Linux; Windows later.
- Config locations and file names (`~/.config/sirb/config.toml`, `.sirb.toml`).
- Result Branch naming `sirb/<agent-name>`.
- Desktop notifications for `blocked`.
- `--json` on all commands.

## 13. Left to the builder

- Internal package layout, Go libraries (Bubble Tea suggested), tmux control method.
- Wire protocol between CLI and Machine Helper (over SSH).
- Exact Agent CLI adapter mechanics per CLI.
- Default instance sizes / regions per cloud.
- Internal testing waves (agreed 2026-11-23): **1** Local Machine only: CLI, dashboard, Workspaces, Agents, Worktrees and Result Branches, Agent States, Provider Logins, all four Agent CLIs (plan: `docs/plans/2026-11-23-sirb-wave-1-local-fleet.md`) · **2** Owned Machines over SSH, Machine Helper, Placement, Checkpoints and `lost`, Agent Profile sync, Extra Files, dev containers (plan: `docs/plans/2026-11-26-sirb-wave-2-owned-machines.md`) · **3** Cloud Machines and lifecycle, spend, on Hetzner, AWS and GCP (plan: `docs/plans/2026-12-06-sirb-wave-3-cloud-machines.md`; DigitalOcean and Azure move to wave 5) · **4** (added 2026-11-26, to be designed) a GUI and a mobile connection to check what the fleet is doing, reachable from other networks too, not only the laptop's Wi-Fi · **5** (added 2026-12-11) DigitalOcean and Azure Cloud Machines, and the laptop's background server (launchd/systemd, §7.1) replacing the `sirb watch` window · **6** (added 2026-12-11) launch readiness: install paths, docs, demo, contributor experience and the launch itself. Public launch only after all waves.
- Wave 1 runs the background work as a hidden `sirb watch` window inside sirb's own tmux server instead of a launchd/systemd server; the full local background server (§7.1) arrives in wave 2, when SSH connections and timers need an owner.
