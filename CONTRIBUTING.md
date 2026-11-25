# Contributing to sirb

Thanks for helping. Bug reports, fixes and ideas are all welcome.

## Before you start

- For a bug, open an issue with the steps to reproduce it, `sirb version`, your OS, tmux and git versions, and which Agent CLI you ran.
- For a new feature or a bigger change, open an issue first so we can agree on the shape before you write code.
- Words such as Workspace, Agent, Worktree and Result Branch have exact meanings: see [`CONTEXT.md`](CONTEXT.md). The design is in [`docs/design.md`](docs/design.md) and the decisions behind it in [`docs/adr/`](docs/adr/).

## Build and test

You need Go (the version in `go.mod`), tmux 3.3+ and git 2.40+.

```
go build ./cmd/sirb
go vet ./...
go test ./...
```

Tests are hermetic: they run their own tmux server on a private socket and a temporary `SIRB_HOME`, and never touch your real sirb state. Keep it that way in new tests (see `internal/testenv`).

## Pull requests

- One change per pull request, with a test that fails without it.
- Run `gofmt`, `go vet ./...` and `go test ./...` before you push; CI runs the same on Linux and macOS.
- Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/): `feat:`, `fix:`, `docs:`, `test:`, `chore:`.
- Keep it small: prefer the standard library and existing dependencies over new ones.

By contributing you agree that your work is licensed under the [Apache License 2.0](LICENSE).
