package cli

import (
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"
)

func init() {
	root.AddCommand(&cobra.Command{
		Use:    "open-link <x> <line> [hyperlink]",
		Short:  "Open the link double-clicked at column x of a pane's line (tmux's DoubleClick1Pane)",
		Hidden: true,
		Args:   cobra.RangeArgs(2, 3), // tmux drops an empty #{q:mouse_hyperlink}
		RunE: func(cmd *cobra.Command, args []string) error {
			x, _ := strconv.Atoi(args[0])
			hyper := ""
			if len(args) == 3 {
				hyper = args[2]
			}
			u := linkAt(hyper, args[1], x)
			if u == "" {
				return nil
			}
			open := "xdg-open"
			if runtime.GOOS == "darwin" {
				open = "open"
			}
			return exec.Command(open, u).Run()
		},
	})
}

var urlRe = regexp.MustCompile(`https?://[^\s<>"'` + "`" + `]+`)

// linkAt is the http(s) link to open for a double-click at column x: the
// terminal hyperlink under the mouse, else the URL in line covering x, with
// trailing punctuation dropped. Other schemes are never opened.
func linkAt(hyperlink, line string, x int) string {
	if urlRe.MatchString(hyperlink) && urlRe.FindString(hyperlink) == hyperlink {
		return hyperlink
	}
	for _, loc := range urlRe.FindAllStringIndex(line, -1) {
		u := strings.TrimRight(line[loc[0]:loc[1]], ".,;:!?)]}")
		start := ansi.StringWidth(line[:loc[0]])
		if x >= start && x < start+ansi.StringWidth(u) {
			return u
		}
	}
	return ""
}
