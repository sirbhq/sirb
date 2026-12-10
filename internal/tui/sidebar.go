package tui

import (
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/usage"
)

// Actions is what the sidebar does to the world. Nil funcs do nothing.
type Actions struct {
	Load    func() ([]agent.Record, error)
	Machine func() (usage.MachineStatus, error)
	// Machines is each Owned Machine's last known load.
	Machines func() []MachineLoad
	// Today is today's Cloud Machine spend in USD, and whether to show it
	// (at least one cloud account exists).
	Today func() (float64, bool)
	// Usage measures r: CPU, memory and tokens of its running processes.
	Usage  func(r agent.Record) agent.Row
	Show   func(id string) error                 // enter
	Stop   func(id string) error                 // x
	Resume func(id string, warn io.Writer) error // r; notes to warn show in the status line
	New    func() error                          // n
	Shell  func() error                          // c: open a shell tab
	Title  func(id string) error                 // t: name the highlighted Agent or tab
	// Menu is a right click at pane cell x, y: on a row (id, now selected),
	// or on no row (id "").
	Menu func(id string, x, y int) error
	// MachineMenu is a right click on an Owned Machine in the Fleet panel.
	MachineMenu func(name string, x, y int) error
	AddMachine  func() error          // a: add a server
	Select      func(id string) error // on every move: remember the highlighted Agent
	Quit        func() error          // q: detach the dashboard (Agents keep running)
}

// MachineLoad is an Owned Machine for the Fleet panel. Reachable is false
// when its status cache is missing or stale.
type MachineLoad struct {
	Name      string
	Max       int // Agent Limit; 0 = none
	Reachable bool
	Status    usage.MachineStatus
	// State is a Cloud Machine's provider state ("stopped", "starting"); ""
	// when unknown or not a Cloud Machine.
	State string
	// PerHour is a Cloud Machine's price ("$0.01/h"); "" on an Owned Machine.
	PerHour string
	// Idle is an Idle Cloud Machine's "idle · stops in 6 min"; "" when busy.
	Idle string
}

// Sidebar is the dashboard's left pane: Workspaces with their Agents, and
// the Fleet. It refreshes every second.
type Sidebar struct {
	act     Actions
	recs    []agent.Record
	use     map[string]string // ID → "4% cpu · 266M · 1.2M tokens", for running Agents
	mach    usage.MachineStatus
	machOK  bool
	owned   []MachineLoad
	today   float64
	todayOK bool
	cursor  int
	width   int
	height  int // 0 until the first WindowSizeMsg: draw everything
	err     string
	note    string // the last action's note, e.g. where a lost Agent restarted
	// menuAt is when a right click opened a tmux menu: tmux 3.8 lets a pane's
	// output draw over an open menu, so new data waits until the next click
	// or key (the menu has closed by then), or menuHold.
	menuAt time.Time
}

// ponytail: tmux has no "menu open" format; a menu left open past this gets drawn over.
const menuHold = 30 * time.Second

type (
	tickMsg struct{}
	dataMsg struct {
		recs     []agent.Record
		use      map[string]string
		mach     usage.MachineStatus
		machErr  error
		machines []MachineLoad
		today    float64
		todayOK  bool
		err      error
	}
	doneMsg struct {
		err  error
		note string
	}
)

// NewSidebar returns a sidebar using a for everything it reads and does.
func NewSidebar(a Actions) Sidebar { return Sidebar{act: a, width: 34} }

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m Sidebar) refresh() tea.Cmd {
	load, machine, use, machines, today := m.act.Load, m.act.Machine, m.act.Usage, m.act.Machines, m.act.Today
	return func() tea.Msg {
		var d dataMsg
		if load != nil {
			d.recs, d.err = load()
		}
		if use != nil {
			d.use = map[string]string{}
			for _, r := range d.recs {
				if s := usageLine(use(r)); s != "" {
					d.use[r.ID()] = s
				}
			}
		}
		if machine != nil {
			d.mach, d.machErr = machine()
		}
		if machines != nil {
			d.machines = machines()
		}
		if today != nil {
			d.today, d.todayOK = today()
		}
		return d
	}
}

func (m Sidebar) Init() tea.Cmd { return tea.Batch(m.refresh(), tick()) }

func (m Sidebar) selected() string {
	if m.cursor < 0 || m.cursor >= len(m.recs) {
		return ""
	}
	return m.recs[m.cursor].ID()
}

// do runs an action on the highlighted Agent off the UI loop.
func (m Sidebar) do(fn func(string) error) tea.Cmd {
	id := m.selected()
	if fn == nil || id == "" {
		return nil
	}
	return func() tea.Msg { return doneMsg{err: fn(id)} }
}

func (m Sidebar) moved() tea.Cmd { return m.do(m.act.Select) }

func (m Sidebar) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		// Clear: lines drawn at the old size would otherwise stay on screen.
		m.width, m.height = msg.Width, msg.Height
		return m, tea.ClearScreen
	case tickMsg:
		return m, tea.Batch(m.refresh(), tick())
	case dataMsg:
		if !m.menuAt.IsZero() && time.Since(m.menuAt) < menuHold {
			return m, nil
		}
		if msg.err != nil {
			m.err = msg.err.Error()
			return m, nil
		}
		prev := m.selected()
		m.err = ""
		m.recs, m.use, m.mach, m.machOK, m.owned = groupByWorkspace(msg.recs), msg.use, msg.mach, msg.machErr == nil, msg.machines
		m.today, m.todayOK = msg.today, msg.todayOK
		m.cursor = 0
		for i, r := range m.recs {
			if r.ID() == prev {
				m.cursor = i
			}
		}
		if m.selected() != prev {
			return m, m.moved()
		}
	case doneMsg:
		m.err, m.note = "", strings.TrimSpace(msg.note)
		if msg.err != nil {
			m.err = msg.err.Error()
		}
	case tea.MouseMsg:
		return m.click(msg)
	case tea.KeyMsg:
		m.menuAt = time.Time{}
		switch msg.String() {
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
				m.err = ""
				return m, m.moved()
			}
		case "down", "j":
			if m.cursor < len(m.recs)-1 {
				m.cursor++
				m.err = ""
				return m, m.moved()
			}
		case "enter":
			return m, m.do(m.act.Show)
		case "x":
			return m, m.do(m.act.Stop)
		case "r":
			fn, id := m.act.Resume, m.selected()
			if fn == nil || id == "" {
				return m, nil
			}
			return m, func() tea.Msg {
				var b strings.Builder
				err := fn(id, &b)
				return doneMsg{err, b.String()}
			}
		case "t":
			return m, m.do(m.act.Title)
		case "q":
			if m.act.Quit != nil {
				return m, func() tea.Msg { return doneMsg{err: m.act.Quit()} }
			}
		case "n", "c", "a":
			fn := map[string]func() error{"n": m.act.New, "c": m.act.Shell, "a": m.act.AddMachine}[msg.String()]
			if fn != nil {
				return m, func() tea.Msg { return doneMsg{err: fn()} }
			}
		}
	}
	return m, nil
}

// click handles a mouse press: a left click on a row selects and shows it
// (enter), a right click selects it and opens the menu; a right click off
// the rows opens the menu for no row.
func (m Sidebar) click(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if msg.Action != tea.MouseActionPress || (msg.Button != tea.MouseButtonLeft && msg.Button != tea.MouseButtonRight) {
		return m, nil
	}
	k := m.rowAt(msg.Y)
	right := msg.Button == tea.MouseButtonRight
	m.menuAt = time.Time{}
	if right {
		m.menuAt = time.Now()
	}
	if k < 0 {
		if name, menu := m.machineAt(msg.Y), m.act.MachineMenu; right && name != "" && menu != nil {
			return m, func() tea.Msg { return doneMsg{err: menu(name, msg.X, msg.Y)} }
		}
		if menu := m.act.Menu; right && menu != nil {
			return m, func() tea.Msg { return doneMsg{err: menu("", msg.X, msg.Y)} }
		}
		return m, nil
	}
	moved := k != m.cursor
	m.cursor, m.err = k, ""
	id, sel, show, menu := m.selected(), m.act.Select, m.act.Show, m.act.Menu
	return m, func() tea.Msg {
		// Select first: the menu's commands work on the selection.
		if moved && sel != nil {
			if err := sel(id); err != nil {
				return doneMsg{err: err}
			}
		}
		switch {
		case right && menu != nil:
			return doneMsg{err: menu(id, msg.X, msg.Y)}
		case !right && show != nil:
			return doneMsg{err: show(id)}
		}
		return nil
	}
}

// machineAt is the Owned Machine whose Fleet block View draws on line y, or "".
func (m Sidebar) machineAt(y int) string {
	lines, cur, machines := m.render()
	return machines[y+m.top(len(lines), cur)]
}

// rowAt is the index in m.recs of the row View draws on line y, or -1.
func (m Sidebar) rowAt(y int) int {
	lines, cur, _ := m.render()
	y += m.top(len(lines), cur)
	line := 1 // WORKSPACES
	for i := 0; i < len(m.recs); {
		line++ // the Workspace line
		g := m.recs[i].Group()
		for ; i < len(m.recs) && m.recs[i].Group() == g; i++ {
			n := 1
			if m.use[m.recs[i].ID()] != "" {
				n = 2 // the usage line under the row
			}
			if y >= line && y < line+n {
				return i
			}
			line += n
		}
	}
	return -1
}

// groupByWorkspace keeps each Workspace's Agents together (a plain tab goes
// with its Place: Record.Group), Workspaces in order of first appearance,
// so agent.List's blocked-first order carries over to the Workspaces.
func groupByWorkspace(recs []agent.Record) []agent.Record {
	var order []string
	by := map[string][]agent.Record{}
	for _, r := range recs {
		g := r.Group()
		if _, ok := by[g]; !ok {
			order = append(order, g)
		}
		by[g] = append(by[g], r)
	}
	out := make([]agent.Record, 0, len(recs))
	for _, ws := range order {
		out = append(out, by[ws]...)
	}
	return out
}

// rollup is a Workspace's state: blocked if any are, else working, else done.
func rollup(recs []agent.Record) string {
	n := map[agent.State]int{}
	for _, r := range recs {
		n[r.State]++
	}
	for _, s := range []agent.State{agent.Blocked, agent.Working, agent.Done} {
		if n[s] > 0 {
			return stateStyle(s).Render(fmt.Sprintf("%s %d", symbol(s), n[s]))
		}
	}
	return ""
}

// line puts left and right on one row of the sidebar's width, with a
// one-column margin on each side.
func (m Sidebar) line(left, right string) string {
	inner := m.width - 2
	gap := inner - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		left = ansi.Truncate(left, inner-lipgloss.Width(right)-1, "…")
		gap = inner - lipgloss.Width(left) - lipgloss.Width(right)
		if gap < 0 {
			gap = 0
		}
	}
	return strings.TrimRight(" "+left+strings.Repeat(" ", gap)+right, " ")
}

// usageLine is a running Agent's "4% cpu · 266M · 1.2M tokens", or "".
func usageLine(r agent.Row) string {
	if !r.Running || !r.UsageOK {
		return ""
	}
	s := fmt.Sprintf("%.0f%% cpu · %s", r.CPU, memSize(r.Mem))
	if r.Tokens != nil {
		s += " · " + r.Tokens.Short() + " tokens"
	}
	return s
}

// memSize is mb as 266M or 1.2G.
func memSize(mb int) string {
	if mb < 1024 {
		return fmt.Sprintf("%dM", mb)
	}
	return fmt.Sprintf("%.1fG", float64(mb)/1024)
}

func bar(pct float64) string {
	n := int(math.Round(pct / 20))
	n = max(0, min(5, n))
	return strings.Repeat("▇", n) + strings.Repeat("▁", 5-n)
}

// View is render's lines, scrolled to keep the highlighted row on screen
// when they are taller than the pane.
func (m Sidebar) View() string {
	lines, cur, _ := m.render()
	top := m.top(len(lines), cur)
	if m.height > 0 && len(lines) > m.height {
		lines = lines[top : top+m.height]
	}
	return strings.Join(lines, "\n")
}

// top is the first of n lines on screen: 0 when they fit, else the
// highlighted row (line cur) a third of the way down.
func (m Sidebar) top(n, cur int) int {
	if m.height <= 0 || n <= m.height {
		return 0
	}
	return max(0, min(cur-m.height/3, n-m.height))
}

// render is every line of the sidebar, the line of the highlighted row, and
// the Owned Machine each Fleet line belongs to.
func (m Sidebar) render() ([]string, int, map[int]string) {
	cur, machines := 0, map[int]string{}
	var b []string
	b = append(b, m.line(styleHeader.Render("WORKSPACES"), ""))
	if len(m.recs) == 0 {
		b = append(b, m.line(styleDim.Render("no agents · n new agent"), ""))
	}
	for i := 0; i < len(m.recs); {
		ws := m.recs[i].Group()
		j := i
		for j < len(m.recs) && m.recs[j].Group() == ws {
			j++
		}
		b = append(b, m.line("▾ "+ws, rollup(m.recs[i:j])))
		for k := i; k < j; k++ {
			r := m.recs[k]
			mark, name := "  ", r.Name
			if r.Title != "" && r.CLI == agent.Shell {
				name = r.Title // a tab's shell-N name says nothing once it has a title
			} else if r.Title != "" {
				name += " · " + r.Title
			} else if r.CLI == agent.Shell {
				// A shell tab shows the Agent CLI it runs, if any.
				what := r.Detected
				if what == "" {
					what = agent.Shell
				}
				name += " · " + what
			}
			if k == m.cursor {
				mark, name = styleSelected.Render("› "), styleSelected.Render(name)
				cur = len(b)
			}
			at := ""
			if r.Remote() {
				at = styleDim.Render("@" + r.Machine)
			}
			b = append(b, m.line(mark+stateStyle(r.State).Render(symbol(r.State))+" "+name, at))
			if u := m.use[r.ID()]; u != "" {
				b = append(b, m.line("    "+styleDim.Render(u), ""))
			}
		}
		i = j
	}
	b = append(b, "", m.line(styleHeader.Render("FLEET"), ""))
	count := map[string]int{} // not stopped, per Machine
	for _, r := range m.recs {
		if r.State != agent.Stopped {
			count[r.Machine]++
		}
	}
	plural := func(n int) string {
		if n == 1 {
			return "agent"
		}
		return "agents"
	}
	if m.machOK {
		b = append(b, m.fleetBars("laptop", m.mach)...)
	} else {
		b = append(b, m.line("laptop mem/cpu/disk n/a", ""))
	}
	b = append(b, m.line(fmt.Sprintf("  %d %s", count["laptop"]+count[""], plural(count["laptop"]+count[""])), ""))
	for _, o := range m.owned {
		first := len(b)
		if !o.Reachable {
			machines[first] = o.Name
			what, price := "unreachable", o.PerHour
			if o.State != "" {
				what = o.State
			}
			if o.State == "stopped" || o.State == "stopping" {
				price = "" // a stopped Machine bills only its disk
			}
			b = append(b, m.line(o.Name+"  "+styleDim.Render(what), styleDim.Render(price)))
			continue
		}
		if o.Idle != "" {
			machines[first], machines[first+1] = o.Name, o.Name
			b = append(b, m.line(o.Name, styleDim.Render(o.PerHour)), m.line("  "+styleDim.Render(o.Idle), ""))
			continue
		}
		b = append(b, m.fleetBars(o.Name, o.Status)...)
		if o.PerHour != "" {
			b[first] = m.line(o.Name, styleDim.Render(o.PerHour))
		}
		n := fmt.Sprintf("%d", count[o.Name])
		if o.Max > 0 {
			n += fmt.Sprintf("/%d", o.Max)
		}
		w := plural(count[o.Name])
		if o.Max > 0 {
			w = "agents"
		}
		b = append(b, m.line(fmt.Sprintf("  %s %s", n, w), ""))
		for l := first; l < len(b); l++ {
			machines[l] = o.Name
		}
	}
	if m.todayOK {
		b = append(b, m.line(fmt.Sprintf("today $%.2f", m.today), ""))
	}
	b = append(b, "", m.line(styleDim.Render("n agent · c shell · a server"), ""))
	if m.note != "" {
		for _, l := range strings.Split(ansi.Wrap(m.note, m.width-2, " "), "\n") {
			b = append(b, m.line(styleDim.Render(l), ""))
		}
	}
	if m.err != "" {
		b = append(b, "", m.line(styleError.Render(ansi.Truncate(m.err, m.width-2, "…")), ""))
	}
	return b, cur, machines
}

// fleetBars is a Machine's name and its mem, cpu and disk bars.
func (m Sidebar) fleetBars(name string, st usage.MachineStatus) []string {
	b := []string{m.line(name, "")}
	for _, u := range []struct {
		k string
		v float64
	}{{"mem ", st.MemPct}, {"cpu ", st.CPUPct}, {"disk", st.DiskPct}} {
		// ponytail: fixed 80% line (the default Full threshold); read config.Global if users change it.
		s := styleDim
		if u.v >= 80 {
			s = stateStyle(agent.Blocked)
		}
		b = append(b, m.line(fmt.Sprintf("  %s %3.0f%% %s", u.k, u.v, s.Render(bar(u.v))), ""))
	}
	return b
}
