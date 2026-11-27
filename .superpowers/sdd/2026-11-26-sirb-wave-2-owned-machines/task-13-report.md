# Task 13 report: Agent Profile sync

## What
- `Adapter.Profile()` on all four adapters; `internal/adapter/profile.go`: `PackProfile` (tar; regular files/dirs only, skips symlinks and anything resolving outside home, missing paths ignored), `UnpackProfile` (clean/IsLocal names under an allowed Profile prefix, regular/dir only, tmp+rename, modes kept, no deletes), `ReadClaudeMCP`, `MergeClaudeMCP` (atomic, keeps other keys, overwrites same names, trustClaude approach; ponytail note).
- `internal/agent/remote.go`: `syncProfile(c, cli, mcpOptIn)` sends the tar to `helper profile`, then Claude MCP JSON to `helper mcp claude` (servers with env/headers only if in `[sync] mcp`; secrets only on stdin). `syncProfileOnce` (sync.Map per Machine+CLI, warning on failure, retried next start) is called from `startRemote` and `restartRemote`.
- Hidden verbs `helper profile`, `helper mcp claude` in `internal/cli/helper.go`.

## Tests
- `TestProfileSynced`, `TestMCPSecretsOptIn` (remote_test.go; temp local HOME, CLAUDE_CONFIG_DIR cleared so remote has its own ~/.claude.json).
- `TestUnpackProfileRefuses` (../x, absolute, outside prefix, symlink entry, prefix-lookalike), `TestPackProfileSkipsSymlinksOut` (adapter_test.go).
- `go test ./...`: 329 passed.

## TDD
RED: tests were written first; the agent package failed to compile (`undefined: profileSynced`, no `UnpackProfile`) before implementation. I did not capture a behavioral red run beyond that. GREEN: after implementation two failures surfaced (nonexistent HOME in an older test made PackProfile error; my MCP test overwrote the machine config); fixed (missing home = empty tar; append to config). Final run all green.

## Files
internal/adapter/{adapter.go,profile.go,adapter_test.go}, internal/agent/{remote.go,restart.go,remote_test.go}, internal/cli/helper.go

## Self-review
- No secrets in args or logs; warnings contain only error text.
- Concerns: a remote-side symlinked parent dir (e.g. ~/.claude/skills -> dotfiles repo) is followed on extract (deliberate; user's own). Tar is unbounded in size. Profile uses $HOME while MCP uses claudeConfig() (honors CLAUDE_CONFIG_DIR). Unpack is streaming, so entries before a refused one are already written.
