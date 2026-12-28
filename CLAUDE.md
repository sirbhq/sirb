# sirb

A Go CLI that runs many AI coding agents at once, on the laptop, on the user's servers over SSH, and on Cloud Machines. This repo is public.

- **Words have exact meanings.** Use the terms in `CONTEXT.md` in code, commands and docs, and avoid the ones it lists under _Avoid_.
- Design: `docs/design.md`. Decisions: `docs/adr/`. If a change goes against a decision, say so before you write it.
- How to build, test and open a PR: `CONTRIBUTING.md`. Security: `SECURITY.md`.

## Rules

- Prefer the standard library and the dependencies already in `go.mod`.
- One change per PR, with a test that fails without it.
- Tests never touch the real `~/.sirb`, keychain, tmux server or cloud accounts. Use `internal/testenv`.
- Never print or log a Provider Login or any other secret.
- Update `README.md` and `CHANGELOG.md` when a command changes for the user.

Before you say a change is done, use the `verify` skill.
