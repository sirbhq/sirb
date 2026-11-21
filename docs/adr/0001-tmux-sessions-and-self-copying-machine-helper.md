# Agent sessions run in tmux, driven by a self-copying Machine Helper

Every Machine runs Agents inside tmux, controlled by the pods binary itself running in helper mode (the Machine Helper), which pods copies to the Machine over SSH. We chose this over building on herdr (a funded competitor heading the same way, and an install requirement on every Machine) and over writing our own terminal runtime first (weeks before Placement could be tested). tmux is on nearly every Linux/macOS box, is permissively licensed and stable. The session layer sits behind one internal interface so tmux can later be replaced by our own runtime without users noticing.

## Consequences

- pods is written in Go so one command cross-compiles the helper for linux/darwin × amd64/arm64.
- Rich features (Sub-agent counts, `blocked` detection) come from Agent CLI adapters, not from tmux.
