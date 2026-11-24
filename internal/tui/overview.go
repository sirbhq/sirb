package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/sirbhq/sirb/internal/agent"
)

// OverviewActions is what the overview does to the world. Nil funcs do nothing.
type OverviewActions struct {
	Rows func() ([]agent.Row, error) // every Agent, measured; runs off the UI loop
	Show func(id string) error       // enter: Show the Agent, then the overview closes
}

// Overview is the full-screen table of every Agent across all Workspaces. It
// runs in a tmux popup and refreshes every 2s.
type Overview struct {
	act    OverviewActions
	rows   []agent.Row
	cursor int
	width  int
	err    string
}

type (
	overviewTick struct{}
	overviewMsg  struct {
		rows []agent.Row
		err  error
	}
	overviewDone struct{ err error }
)

// NewOverview returns an overview using a for everything it reads and does.
func NewOverview(a OverviewActions) Overview { return Overview{act: a, width: 120} }

func overviewTickCmd() tea.Cmd {
	return tea.Tick(2*time.Second, func(time.Time) tea.Msg { return overviewTick{} })
}

// refresh measures every Agent in a tea.Cmd, so a slow measurement never
// blocks the UI.
func (m Overview) refresh() tea.Cmd {
	rows := m.act.Rows
	if rows == nil {
		return nil
	}
	return func() tea.Msg {
		r, err := rows()
		return overviewMsg{rows: r, err: err}
	}
}

func (m Overview) Init() tea.Cmd { return tea.Batch(m.refresh(), overviewTickCmd()) }

func (m Overview) selected() string {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return ""
	}
	return m.rows[m.cursor].ID
}

// blockedFirst puts blocked Agents first, keeping agent.List's order within
// each group.
func blockedFirst(rows []agent.Row) []agent.Row {
	out := append([]agent.Row(nil), rows...)
	sort.SliceStable(out, func(i, j int) bool {
		return (out[i].State == string(agent.Blocked)) && (out[j].State != string(agent.Blocked))
	})
	return out
}

func (m Overview) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
	case overviewTick:
		return m, tea.Batch(m.refresh(), overviewTickCmd())
	case overviewMsg:
		if msg.err != nil {
			m.err = msg.err.Error()
			return m, nil
		}
		prev := m.selected()
		m.err = ""
		m.rows, m.cursor = blockedFirst(msg.rows), 0
		for i, r := range m.rows {
			if r.ID == prev {
				m.cursor = i
			}
		}
	case overviewDone:
		m.err = ""
		if msg.err != nil {
			m.err = msg.err.Error()
		}
	case tea.KeyMsg:
		switch msg.String() {
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
		case "down", "j":
			if m.cursor < len(m.rows)-1 {
				m.cursor++
			}
		case "enter":
			id, show := m.selected(), m.act.Show
			if id == "" || show == nil {
				return m, nil
			}
			return m, func() tea.Msg {
				if err := show(id); err != nil {
					return overviewDone{err}
				}
				return tea.Quit() // the popup closes with the program
			}
		case "q", "esc":
			return m, tea.Quit
		}
	}
	return m, nil
}

var overviewHeader = []string{"AGENT", "TITLE", "WORKSPACE", "MACHINE", "STATE", "CPU", "MEM", "TOKENS", "DISK", "SUB", "RESULT BRANCH (+a −r)"}

// cells is a row's columns. A measurement that failed shows as "?", and
// CPU and MEM of an Agent with no process as "-".
func cells(r agent.Row) []string {
	cpu, mem, disk := "?", "?", "?"
	if r.UsageOK {
		disk = fmt.Sprintf("%dM", r.Disk)
		cpu, mem = "-", "-"
		if r.Running {
			cpu, mem = fmt.Sprintf("%.0f%%", r.CPU), fmt.Sprintf("%dM", r.Mem)
		}
	}
	tok := "–"
	if r.Tokens != nil {
		tok = r.Tokens.Short()
	}
	sub := "–"
	if r.CountsSubs {
		sub = fmt.Sprint(r.Sub)
	}
	branch := r.Branch + " ?"
	if r.Branch == "" {
		branch = "–" // a plain tab has no Result Branch
	} else if r.DiffOK {
		branch = fmt.Sprintf("%s +%d −%d", r.Branch, r.Added, r.Removed)
	}
	title := r.Title
	if title == "" {
		title = "–"
	}
	return []string{r.Agent, title, r.Workspace, r.Machine, symbol(agent.State(r.State)) + " " + r.State, cpu, mem, tok, disk, sub, branch}
}

// pad left-aligns s in w columns.
func pad(s string, w int) string {
	return s + strings.Repeat(" ", max(0, w-lipgloss.Width(s)))
}

func (m Overview) View() string {
	table := make([][]string, len(m.rows))
	widths := make([]int, len(overviewHeader))
	for i, h := range overviewHeader {
		widths[i] = lipgloss.Width(h)
	}
	for i, r := range m.rows {
		table[i] = cells(r)
		for c, s := range table[i] {
			widths[c] = max(widths[c], lipgloss.Width(s))
		}
	}
	const gap = "  "
	// row joins cells under a two-column marker; the last column is cut to
	// the screen's width.
	row := func(mark string, cs []string, style func(col int, s string) string) string {
		var b strings.Builder
		b.WriteString(mark)
		for c, s := range cs {
			if c == len(cs)-1 {
				b.WriteString(style(c, ansi.Truncate(s, max(1, m.width-lipgloss.Width(b.String())), "…")))
			} else {
				b.WriteString(style(c, pad(s, widths[c])) + gap)
			}
		}
		return strings.TrimRight(b.String(), " ")
	}
	var out []string
	out = append(out, row("  ", overviewHeader, func(_ int, s string) string { return styleHeader.Render(s) }))
	if len(m.rows) == 0 {
		out = append(out, "  "+styleDim.Render("no agents"))
	}
	for i, r := range m.rows {
		mark := "  "
		style := func(c int, s string) string {
			if c == 4 { // STATE carries the Agent State's colour
				return stateStyle(agent.State(r.State)).Render(s)
			}
			return s
		}
		if i == m.cursor {
			mark = styleSelected.Render("› ")
		}
		out = append(out, row(mark, table[i], style))
	}
	out = append(out, "", "  "+styleDim.Render("↑↓ move · enter show · q close"))
	if m.err != "" {
		out = append(out, "  "+styleError.Render(ansi.Truncate(m.err, m.width-2, "…")))
	}
	return strings.Join(out, "\n")
}
