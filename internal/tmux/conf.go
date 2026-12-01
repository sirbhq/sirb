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
set -g message-style "fg=default,bg=default"
set -g message-command-style "fg=default,bg=default"
set -g mode-style reverse
set -g copy-mode-position-format ""
set -s copy-command "pbcopy 2>/dev/null || wl-copy 2>/dev/null || xclip -selection clipboard"
set -g pane-border-style "fg=colour238"
set -g pane-active-border-style "fg=colour238"
set -g pane-border-indicators off
set -gq menu-style "fg=default,bg=default"
set -gq menu-selected-style "fg=#15171d,bg=#4d8dff,bold"
set -gq menu-border-style "fg=colour238"
set -gq menu-border-lines rounded
set -gq popup-style "fg=default,bg=default"
set -gq popup-border-style "fg=colour238"
set -gq popup-border-lines rounded
set -g remain-on-exit-format "exited#{?#{&&:#{pane_dead_status},#{!=:#{pane_dead_status},0}}, (status #{pane_dead_status}),}"
set -g bell-action none
unbind -a -T prefix
unbind -a -T root
bind -n MouseDown1Pane select-pane -t = \; send-keys -M
bind -n MouseDown3Pane select-pane -t = \; send-keys -M
bind -n MouseDrag1Border resize-pane -M
bind -n MouseDrag1Pane if -F "#{||:#{pane_in_mode},#{mouse_any_flag}}" { send-keys -M } { copy-mode -M }
bind -n WheelUpPane if -F "#{||:#{alternate_on},#{pane_in_mode},#{mouse_any_flag}}" { send-keys -M } { copy-mode -e }
bind -n DoubleClick1Pane select-pane -t = \; if -F "#{||:#{mouse_hyperlink},#{m/r:https?://,#{mouse_line}}}" { run-shell -b ` + cmd("open-link #{q:mouse_x} #{q:mouse_line} #{q:mouse_hyperlink}") + ` } { if -F "#{||:#{pane_in_mode},#{mouse_any_flag}}" { send-keys -M } { copy-mode -H ; send-keys -X select-word ; run-shell -d 0.3 ; send-keys -X copy-pipe-and-cancel } }
bind -n TripleClick1Pane select-pane -t = \; if -F "#{||:#{pane_in_mode},#{mouse_any_flag}}" { send-keys -M } { copy-mode -H ; send-keys -X select-line ; run-shell -d 0.3 ; send-keys -X copy-pipe-and-cancel }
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

// HelperConf is the Machine Helper's tmux config. Nested inside the
// dashboard, the inner tmux is invisible: no prefix, no status bar, no
// keyboard bindings. The mouse works as in stock tmux (wheel scrolls in
// copy-mode, drag selects), and the copy-mode tables are tmux's defaults.
// sirb is unused for now; the helper binds nothing to it.
func HelperConf(sirb string) string {
	return `set -g remain-on-exit on
set -g mouse on
set -g history-limit 50000
set -g escape-time 10
set -g status off
set -g prefix None
set -g prefix2 None
unbind -a -T prefix
unbind -a -T root
bind -n MouseDown1Pane select-pane -t = \; send-keys -M
bind -n MouseDrag1Pane if -F "#{||:#{pane_in_mode},#{mouse_any_flag}}" { send-keys -M } { copy-mode -M }
bind -n WheelUpPane if -F "#{||:#{pane_in_mode},#{mouse_any_flag}}" { send-keys -M } { copy-mode -e }
bind -n WheelDownPane if -F "#{||:#{pane_in_mode},#{mouse_any_flag}}" { send-keys -M }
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
