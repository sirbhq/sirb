package tmux

import "strings"

// Conf generates sirb's tmux config text, including the dashboard's ctrl+b
// key bindings. sirbPath is the sirb binary the bindings run; "" means
// `sirb` on PATH.
func Conf(sirbPath string) string {
	if sirbPath == "" {
		sirbPath = "sirb"
	}
	sirb := shellQuote(sirbPath)
	cmd := func(args string) string { return tmuxQuote(sirb + " " + args) }
	return `set -g remain-on-exit on
set -g mouse on
set -g history-limit 50000
set -g prefix C-b
set -g escape-time 10
set -g set-titles on
set -g set-titles-string "sirb"
set -g status off
bind n display-popup -E -w 72 -h 14 ` + cmd("new --prompt") + `
bind o display-popup -E -w 95% -h 85% ` + cmd("overview") + `
bind d display-popup -E -w 95% -h 85% ` + cmd("diff --selected") + `
bind m display-popup -E -w 72 -h 10 ` + cmd("merge --selected --prompt") + `
bind v run-shell ` + cmd("dash split -h") + `
bind - run-shell ` + cmd("dash split -v") + `
bind c run-shell ` + cmd("shell --prompt --dir=#{q:pane_current_path}") + `
bind w select-pane -t dash:0.0
bind q detach-client
`
}

// shellQuote quotes s for sh as one word.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// tmuxQuote puts s in a double-quoted tmux config string.
func tmuxQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`)
	return `"` + r.Replace(s) + `"`
}
