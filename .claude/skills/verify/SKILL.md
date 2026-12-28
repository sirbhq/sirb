---
name: verify
description: Verify sirb changes before calling them done. Covers the format check, vet, the test suite, and running the built binary without touching the user's real agents, machines or keychain. Use after any change to Go code.
---

# Verify sirb

1. Run what CI runs:

   ```bash
   gofmt -l .                    # must print nothing
   go vet ./...
   go test -timeout 30m ./...    # about 3 minutes; needs tmux and git
   ```

   While working, test one package: `go test ./internal/cli`. Leave `SIRB_REAL_*` and `SIRB_TEST_SSH` unset: they turn on tests that use real cloud accounts and servers.
2. Build it and use the command you changed, **fully isolated**. All four variables are needed. With only `SIRB_HOME`, sirb still reads the user's real config and contacts their machines.

   ```bash
   go build -o <scratch-dir>/sirb ./cmd/sirb
   H=$(mktemp -d /tmp/sv.XXXX)
   export SIRB_HOME=$H/home XDG_CONFIG_HOME=$H/cfg SIRB_TMUX_SOCKET=sirb-verify SIRB_KEYCHAIN_SERVICE=sirb-verify
   unset TMUX
   <scratch-dir>/sirb fleet      # must list only "laptop"
   ```

   Keep the path short, as above: long paths break tmux sockets.
3. For dashboard changes, run it inside that isolated setup and read the screen with `tmux -L sirb-verify capture-pane -p`. Check a narrow window too.
4. Clean up: `tmux -L sirb-verify kill-server; rm -rf "$H"`. Never run `kill-server` without `-L sirb-verify`: it can end the user's running agents.

Do not add machines, create Cloud Machines or start real Agents to verify a change unless asked. They cost money.

## Report

Say which commands ran, their results, what you did with the binary, and anything you could not check, such as Linux or real SSH and cloud machines.
