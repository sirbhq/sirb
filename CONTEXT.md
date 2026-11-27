# sirb

A single CLI that lets one developer run and manage many AI coding agents at once, treating their laptop plus any added servers as one expandable pool of capacity.

## Language

### Work

**Workspace**:
One project (usually one repo) in sirb, grouping all Agents working on it; same meaning as in herdr.
_Avoid_: project (in UI), repo (when meaning the sirb concept)

**Agent**:
One running instance of an Agent CLI working on one task inside a Workspace.
_Avoid_: bot, worker, session (session is the terminal it lives in, not the agent)

**Agent CLI**:
A third-party coding agent program sirb can launch (Claude Code, Codex, Gemini CLI, OpenCode, …); sirb supports each through a small adapter.
_Avoid_: provider (when meaning the program), model

**Sub-agent**:
A helper agent that an Agent spawns to do part of its task; it counts toward its parent Agent's Usage.
_Avoid_: child agent, task

**Agent State**:
One of `blocked` (needs the user), `working`, `done` (finished, not yet seen), `idle` (seen, waiting), as in herdr, plus sirb' own `stopped` (its Machine is stopped; resumable) and `lost` (its Machine disappeared; restartable from the last Checkpoint).
_Avoid_: status (in UI), waiting

**Worktree**:
An Agent's own working copy of the Workspace's code on its Machine: a git worktree by default, a plain folder copy only for non-git projects.
_Avoid_: checkout, sandbox, copy, workspace (that is the project)

**Result Branch**:
The branch on the Local Machine (`sirb/<agent>`) where an Agent's work lands, wherever it ran.
_Avoid_: output, PR

**Setup**:
Getting a Machine ready for a Workspace: sirb installs its own basics (git, tmux, Machine Helper, Agent CLIs), then runs the Workspace's setup command, or its dev container if it has one; cached per Machine.
_Avoid_: provisioning (that is creating the Cloud Machine), bootstrap

**Permission Rules**:
A Workspace's list of actions its Agents may take without asking (e.g. "always allow `pnpm test`"), translated into each Agent CLI's own permission settings; anything not listed asks the user.
_Avoid_: allow list, auto-approve

**Checkpoint**:
A saved snapshot of an Agent's Worktree (and, where the Agent CLI can resume, its conversation), taken every 5 minutes and on each `done`/`blocked`, and fetched to the Local Machine.
_Avoid_: backup, save point

**Agent Profile**:
The user's personal setup for an Agent CLI (global instructions such as `~/.claude/CLAUDE.md`, skills, plugins, MCP servers), synced to every Machine by default; MCP servers containing secrets are opt-in.
_Avoid_: dotfiles, agent config

**Extra Files**:
A per-Workspace, opt-in list of git-ignored files (e.g. `.env`) copied into remote Worktrees; empty by default.
_Avoid_: secrets sync, includes

**Provider Login**:
A user's credential for one Agent CLI (headless token or API key), stored in the Local Machine's keychain and handed to Agents as environment variables at start.
_Avoid_: auth file, session token

### Capacity

**Machine**:
Any computer an Agent can run on.
_Avoid_: host, node, box, server (when meaning the general concept)

- **Local Machine**: the user's own laptop or desktop where sirb is run.
- **Owned Machine**: a server the user already has and reaches over SSH.
- **Cloud Machine**: a server sirb creates in the user's own cloud account (Hetzner, DigitalOcean, GCP, AWS, Azure), billed to them.
- **Managed Machine**: a server sirb provides from its own side for users who opt in (later; not at launch).

**Fleet**:
All Machines a user has added to sirb, seen together as one pool of capacity.
_Avoid_: cluster, pool, infra

**Machine Helper**:
The sirb program running on a Machine in helper mode: it measures Usage, watches Idle time, and runs Agents in terminal sessions there.
_Avoid_: daemon, agent (never call it an agent), node

**Usage**:
What an Agent consumes on its Machine: CPU, memory, disk, and its Sub-agents.
_Avoid_: stats, metrics

**Full**:
A Machine is Full when memory, disk, or sustained CPU crosses its Placement Policy threshold (default 80% each, CPU averaged over a minute); Placement skips Full Machines.
_Avoid_: busy, overloaded

**Headroom**:
Capacity on the Local Machine that sirb always leaves free for the user's own apps.
_Avoid_: buffer, reserve

**Agent Limit**:
An optional per-Machine cap on how many Agents may run there at once, on top of the Full rule.
_Avoid_: slots, concurrency

**Idle**:
A Cloud Machine with no `working` or `blocked` Agents; after the idle timeout (default 15m) it stops itself (or, on clouds that bill stopped servers, deletes itself once its latest Checkpoints are fetched), and a stopped one is deleted after 24h once all Result Branches are fetched. Owned Machines are never stopped or deleted by sirb.
_Avoid_: unused, inactive

### Decisions

**Placement**:
The decision of which Machine a new Agent runs on.
_Avoid_: scheduling, routing

**Placement Policy**:
The user's one-time configuration of how Placement decides: Local Machine first, then Owned Machines, then Cloud Machines, moving on when a Machine is Full.
_Avoid_: rules, strategy

### Screens

**Overview**:
The full-screen view of every Agent across all Workspaces with its Machine, Agent State, Usage, Sub-agents and Result Branch.
_Avoid_: dashboard (the whole UI is the dashboard), summary

## Relationships

- A **Workspace** has many **Agents**; its sidebar state rolls up from its Agents' **Agent States**
- A **Workspace** has one set of **Permission Rules**, applied to its Agents on every Machine; an action outside them turns the Agent `blocked`
- A **Fleet** contains one or more **Machines**; the **Local Machine** is always one of them
- An **Agent** runs on exactly one **Machine**; a **Machine** of any kind runs many Agents until it is **Full** or hits its **Agent Limit**
- Agents of one **Workspace** may run on different **Machines**
- **Placement** happens once, when an **Agent** starts; running Agents are not moved
- **Placement** follows the **Placement Policy** unless the user names a Machine for that Agent
- An **Agent** has zero or more **Sub-agents**; the Agent's **Usage** includes theirs
- Every **Agent** has exactly one **Worktree**; its work comes back as one **Result Branch**
- Code reaches remote **Worktrees** by git over SSH from the **Local Machine**; only **Extra Files** travel outside git
- An **Agent** runs one **Agent CLI** using that user's **Provider Login**; Provider Logins are never written to remote disk and never shared between users
- Every **Machine** runs one **Machine Helper**
- sirb creates, stops and deletes only **Cloud Machines**; **Owned Machines** belong to the user and sirb only runs Agents on them
- Every **Agent** has a series of **Checkpoints**; a `lost` Agent restarts from its latest one on the first other **Owned Machine** with room (on the laptop only when the user asks)
- Each **Agent CLI**'s **Agent Profile** travels to every Machine with the Agent, so it behaves the same everywhere
- A **Machine** goes through **Setup** once per **Workspace** before that Workspace's first Agent starts there; on **Owned Machines**, system-wide installs need the user's yes
- Existing **Cloud Machines** are reused before a new one is created; each watches its own **Idle** time, so it shuts down even if the Local Machine is offline
- sirb never creates a **Cloud Machine** without the user's credentials and consent; it never spends money on its own

## Example dialogue

> **Dev:** "My laptop is Full. Do I have to pick a server for the next **Agent** in the shop-api **Workspace**?"
> **Domain expert:** "No. **Placement** follows your **Placement Policy**: it tries your **Owned Machines**, then a **Cloud Machine**. The Agent gets its own **Worktree** there, and when it's `done` its work shows up as a **Result Branch** on your laptop."
> **Dev:** "And if that Cloud Machine sits there overnight?"
> **Domain expert:** "Its **Machine Helper** sees it's **Idle** and stops it after 15 minutes, even with your laptop closed."

## Flagged ambiguities

- "session" was used for both the agent and its terminal: resolved: the **Agent** is the work; the terminal session is an implementation detail.
- "my side" (cloud) was used to mean sirb-provided servers: resolved: that is a **Managed Machine**, distinct from a **Cloud Machine** in the user's own account.
- "workspace" was first used for an Agent's working copy, clashing with herdr's meaning (a project): resolved: **Workspace** is the project, **Worktree** is the Agent's copy.
