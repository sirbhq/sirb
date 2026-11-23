package tmux

// Conf generates sirb's tmux config text. sirbPath is the sirb binary, used by
// key bindings added later.
func Conf(sirbPath string) string {
	return `set -g remain-on-exit on
set -g mouse on
set -g history-limit 50000
set -g prefix C-b
set -g escape-time 10
`
}
