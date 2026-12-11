package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/spf13/cobra"
)

func init() {
	c := &cobra.Command{
		Use:   "title <agent> [text]",
		Short: "Name an Agent or tab; empty text or --clear goes back to the title its Agent CLI sets",
		Args:  cobra.MaximumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if p, _ := cmd.Flags().GetBool("prompt"); p {
				return holdOpen(cmd, false, func() error { return runTitle(cmd, args) })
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
	args := menuAt(pane, x, y, mouse)
	args = append(args, "New tab", "n", run("shell --prompt"))
	if rec != nil {
		args = append(args,
			"Rename", "r", "display-popup -E -w 72 -h 6 "+menuQuote(shellQuote(sirb)+" title --prompt "+rec.ID(), 1))
		if rec.Remote() {
			args = append(args, "Move to laptop", "l", popup(sirb, "move "+rec.ID()+" --to laptop --popup", "72", "12"))
		} else if !rec.Plain() {
			if g, err := config.LoadGlobal(); err == nil {
				for _, m := range g.Machines { // names are [a-z0-9-]: safe in a menu
					args = append(args, "Move to "+m.Name, "", popup(sirb, "move "+rec.ID()+" --to "+m.Name+" --popup", "72", "12"))
				}
			}
		}
		args = append(args, "Close", "c", run("rm "+rec.ID()+" >/dev/null"))
	}
	return append(args, "", "Add server", "a", popup(sirb, "machine add --prompt", addW, addH))
}

// menuAt is display-menu's start, placed just under a click at pane cell x, y.
func menuAt(pane string, x, y int, mouse bool) []string {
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
	return args
}

// popup is a menu item's command running `sirb <args>` in a popup h lines tall.
func popup(sirb, args, w, h string) string {
	return fmt.Sprintf("display-popup -E -w %s -h %s ", w, h) + menuQuote(shellQuote(sirb)+" "+args, 1)
}

// machineMenu is the right-click menu on a Machine in the Fleet panel. m's
// name is validated (lowercase, digits, hyphens): safe in a menu. A Cloud
// Machine gets Start (when stopped) and Delete now instead of an Owned
// Machine's Agent limit and Remove.
func machineMenu(sirb, pane string, m config.Machine, stopped bool, x, y int, mouse bool) []string {
	name := m.Name
	args := append(menuAt(pane, x, y, mouse),
		"Open a shell on "+name, "s", "run-shell "+menuQuote(shellQuote(sirb)+" machine ssh "+name+" >/dev/null", 2))
	if m.Cloud != "" {
		if stopped {
			args = append(args, "Start", "t", popup(sirb, "machine start --prompt "+name, "72", "12"))
		}
		// A popup is a terminal: machine rm asks there before it deletes.
		args = append(args, "Delete now…", "d", popup(sirb, "machine rm --prompt "+name, "72", "12"))
	} else {
		args = append(args,
			"Agent limit…", "l", popup(sirb, "machine limit --prompt "+name, "72", "6"),
			"Remove…", "x", popup(sirb, "machine rm --prompt "+name, "72", "6"))
	}
	return append(args, "", "Add server", "a", popup(sirb, "machine add --prompt", addW, addH))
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
	if f := ttyIn(cmd); f != nil {
		return rawEdit(f, cmd.OutOrStdout(), prompt, rec.Title)
	}
	if rec.TitleSet {
		fmt.Fprintf(cmd.OutOrStdout(), "now: %s\n", rec.Title)
	}
	return readLine(cmd, bufio.NewReader(cmd.InOrStdin()), prompt)
}

// The Add server popup is wide and tall: it shows installer output, and
// claude setup-token's token must fit on one line to be read back.
const addW, addH = "90%", "80%"
