package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func init() {
	c := &cobra.Command{
		Use:   "title <agent> [text]",
		Short: "Name an Agent or tab; empty text or --clear goes back to the title its Agent CLI sets",
		Args:  cobra.MaximumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if p, _ := cmd.Flags().GetBool("prompt"); p {
				return holdOpen(cmd, false, func() error {
					if err := runTitle(cmd, args); !errors.Is(err, errCancelled) {
						return err
					}
					return nil // esc closes the popup, changing nothing
				})
			}
			return runTitle(cmd, args)
		},
	}
	c.Flags().Bool("clear", false, "drop the title")
	c.Flags().Bool("selected", false, "name the Agent or tab selected in the dashboard")
	c.Flags().Bool("prompt", false, "ask for the title (the dashboard's t)")
	root.AddCommand(c)
}

func runTitle(cmd *cobra.Command, args []string) error {
	sel, _ := cmd.Flags().GetBool("selected")
	clear, _ := cmd.Flags().GetBool("clear")
	prompt, _ := cmd.Flags().GetBool("prompt")
	// The Agent is args[0], or --selected; the text follows it.
	who, rest := args, []string(nil)
	if sel {
		who, rest = nil, args
	} else if len(args) > 1 {
		who, rest = args[:1], args[1:]
	}
	rec, err := agentArg(cmd, who)
	if err != nil {
		return err
	}
	if len(rest) > 1 {
		return errors.New("give the title as one argument (quote it)")
	}
	if (clear || prompt) && len(rest) > 0 {
		return errors.New("give a title, --clear or --prompt, not more than one")
	}
	if !clear && !prompt && len(rest) == 0 {
		return errors.New("give a title, or --clear to drop it")
	}
	text := ""
	if len(rest) == 1 {
		text = rest[0]
	}
	if prompt {
		if text, err = promptTitle(cmd, rec); err != nil {
			return err
		}
	}
	if err := agent.SetTitle(rec.ID(), text); err != nil {
		return err
	}
	human := rec.Name + " titled " + text
	if strings.TrimSpace(text) == "" {
		text, human = "", rec.Name+" title cleared"
	}
	return Print(cmd, human, map[string]string{"agent": rec.ID(), "title": text})
}

// titlePopup is the tmux command the sidebar's t runs: a popup where
// `sirb title --selected --prompt` reads the title, so no tmux or shell
// quoting ever touches the text.
func titlePopup(sirb string) []string {
	return []string{"display-popup", "-E", "-w", "72", "-h", "6", shellQuote(sirb) + " title --selected --prompt"}
}

// sidebarMenu is the tmux display-menu command for a right click at cell
// x, y of the sidebar pane: New tab, and for a row (rec, else nil) Rename and
// Close. Each item runs sirb for that row's ID, which is a plain name, so
// only sirb's path needs quoting. mouse (tmux 3.5+) lets the menu take
// mouse events: without it tmux closes a menu opened outside a mouse binding
// on any mouse event but a left click, including the right button's release.
func sidebarMenu(sirb, pane string, rec *agent.Record, x, y int, mouse bool) []string {
	run := func(args string) string { return "run-shell " + menuQuote(shellQuote(sirb)+" "+args, 2) }
	// -O: stay open when the button is released off an item.
	args := []string{"display-menu", "-O"}
	if mouse {
		args = append(args, "-M")
	}
	if pane != "" {
		// -y is the menu's bottom line: put its top just under the click.
		args = append(args, "-t", pane,
			"-x", fmt.Sprintf("#{e|+|:#{pane_left},%d}", x),
			"-y", fmt.Sprintf("#{e|+|:#{e|+|:#{pane_top},%d},#{popup_height}}", y+1))
	}
	args = append(args, "New tab", "n", run("shell --prompt"))
	if rec != nil {
		args = append(args,
			"Rename", "r", "display-popup -E -w 72 -h 6 "+menuQuote(shellQuote(sirb)+" title --prompt "+rec.ID(), 1),
			"Close", "c", run("rm "+rec.ID()+" >/dev/null"))
	}
	return args
}

// menuQuote puts s in a double-quoted tmux string for a menu item's command.
// tmux expands a menu item's command as a format, then run-shell expands it
// again (expansions 2) while display-popup does not (1): each # is doubled
// once per expansion.
func menuQuote(s string, expansions int) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, `#`, strings.Repeat("##", expansions))
	return `"` + r.Replace(s) + `"`
}

// errCancelled is a prompt the user left with ctrl+c or esc.
var errCancelled = errors.New("cancelled")

// editLine is a one-line editor on a raw terminal, starting from initial:
// typing appends, backspace deletes a character, ctrl+u clears, enter
// accepts; ctrl+c, a lone esc or the end of input cancel. Other escape
// sequences (arrows) are ignored. A terminal delivers a key's bytes in one
// read, so an esc ending a read is a lone esc.
func editLine(prompt, initial string, in io.Reader, out io.Writer) (string, error) {
	line := []rune(initial)
	draw := func() { fmt.Fprint(out, "\r\x1b[K"+prompt+string(line)) }
	draw()
	buf := make([]byte, 256)
	for {
		n, err := in.Read(buf)
		chunk := []rune(string(buf[:n]))
		for i := 0; i < len(chunk); i++ {
			switch r := chunk[i]; {
			case r == '\r' || r == '\n':
				fmt.Fprint(out, "\r\n")
				return string(line), nil
			case r == 0x03:
				return "", errCancelled
			case r == 0x1b:
				if i+1 >= len(chunk) || (chunk[i+1] != '[' && chunk[i+1] != 'O') {
					return "", errCancelled
				}
				for i += 2; i < len(chunk) && (chunk[i] < 0x40 || chunk[i] > 0x7e); i++ {
				}
			case r == 0x7f || r == 0x08:
				if len(line) > 0 {
					line = line[:len(line)-1]
				}
			case r == 0x15:
				line = line[:0]
			case r >= 0x20:
				line = append(line, r)
			}
		}
		draw()
		if err != nil {
			return "", errCancelled
		}
	}
}

// promptTitle asks for rec's new title: on a terminal in editLine, starting
// from the current one; otherwise (scripts, tests) as a plain line.
func promptTitle(cmd *cobra.Command, rec agent.Record) (string, error) {
	prompt := "title for " + rec.Name + " (empty clears): "
	if f, ok := cmd.InOrStdin().(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		old, err := term.MakeRaw(int(f.Fd()))
		if err != nil {
			return "", err
		}
		defer term.Restore(int(f.Fd()), old)
		return editLine(prompt, rec.Title, f, cmd.OutOrStdout())
	}
	if rec.TitleSet {
		fmt.Fprintf(cmd.OutOrStdout(), "now: %s\n", rec.Title)
	}
	return readLine(cmd, bufio.NewReader(cmd.InOrStdin()), prompt)
}
