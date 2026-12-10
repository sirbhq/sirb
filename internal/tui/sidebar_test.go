package tui

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/usage"
)

var update = flag.Bool("update", false, "rewrite golden files")

func TestMain(m *testing.M) {
	lipgloss.SetColorProfile(termenv.Ascii) // goldens are plain text
	os.Exit(m.Run())
}

// fleet is three Agents and a shell tab running claude across two
// Workspaces, and two plain tabs: one in a shop-api directory, one in blog.
// In agent.List order.
func fleet() []agent.Record {
	t0 := time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)
	return []agent.Record{
		{Workspace: "shop-api", Name: "fix-login", Machine: "laptop", State: agent.Blocked, CreatedAt: t0.Add(2 * time.Minute)},
		{Workspace: "shop-api", Name: "refactor", Machine: "laptop", State: agent.Working, CreatedAt: t0},
		{Workspace: agent.Tabs, Place: "shop-api", Name: "shell", CLI: agent.Shell, Machine: "laptop", State: agent.Idle, CreatedAt: t0.Add(4 * time.Minute)},
		{Workspace: agent.Tabs, Place: "blog", Name: "shell-2", CLI: agent.Shell, Detected: "claude", Machine: "laptop", State: agent.Working, CreatedAt: t0.Add(5 * time.Minute)},
		{Workspace: "website", Name: "docs", Title: "Auth", TitleSet: true, Machine: "laptop", State: agent.Done, CreatedAt: t0.Add(time.Minute)},
		{Workspace: "website", Name: "shell", CLI: agent.Shell, Detected: "claude", Title: "Fix the login bug", Machine: "laptop", State: agent.Working, CreatedAt: t0.Add(3 * time.Minute)},
		{Workspace: "website", Name: "api-tests-with-a-very-long-name", Machine: "homebox", State: agent.Lost, CreatedAt: t0.Add(6 * time.Minute)},
	}
}

func step(t *testing.T, m Sidebar, msg tea.Msg) (Sidebar, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(msg)
	return next.(Sidebar), cmd
}

func loaded(t *testing.T, a Actions) Sidebar {
	t.Helper()
	m := NewSidebar(a)
	m, _ = step(t, m, tea.WindowSizeMsg{Width: 34, Height: 30})
	use := map[string]string{
		"shop-api/refactor": usageLine(agent.Row{Running: true, UsageOK: true, CPU: 5, Mem: 266}),
		"tabs/shell-2":      usageLine(agent.Row{Running: true, UsageOK: true, CPU: 3, Mem: 1229, Tokens: &usage.Tokens{In: 3, Out: 40_000, CacheRead: 1_160_000}}),
	}
	m, _ = step(t, m, dataMsg{recs: fleet(), use: use, mach: usage.MachineStatus{Name: "laptop", MemPct: 78, CPUPct: 41, DiskPct: 85},
		machines: []MachineLoad{{Name: "homebox", Max: 3, Reachable: true, Status: usage.MachineStatus{MemPct: 31, CPUPct: 10, DiskPct: 50}}, {Name: "gcp-1", Max: 0}}})
	return m
}

func TestSidebarRender(t *testing.T) {
	got := loaded(t, Actions{}).View()
	golden := filepath.Join("testdata", "sidebar.golden")
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("View() =\n%s\nwant\n%s", got, want)
	}
	ws, blocked, working := strings.Index(got, "▾ shop-api"), strings.Index(got, "! fix-login"), strings.Index(got, "▶ refactor")
	if !(ws >= 0 && ws < blocked && blocked < working) {
		t.Fatalf("want the shop-api header, then the blocked row, then the working row:\n%s", got)
	}
	// A tab's title replaces its shell-N name and the detected CLI.
	if !strings.Contains(got, "▶ Fix the login bug") || strings.Contains(got, "▶ shell · ") {
		t.Fatalf("want the titled tab as just \"Fix the login bug\":\n%s", got)
	}
	if !strings.Contains(got, "✓ docs · Auth") {
		t.Fatalf("want the titled Agent as \"docs · Auth\":\n%s", got)
	}
	// Plain tabs sit under their Place, never under a "tabs" Workspace.
	if strings.Contains(got, "tabs") {
		t.Fatalf("no tabs group wanted:\n%s", got)
	}
	if tab, web := strings.Index(got, "· shell · shell"), strings.Index(got, "▾ website"); tab < 0 || tab > web {
		t.Fatalf("want the idle plain tab under shop-api:\n%s", got)
	}
	if blog := strings.Index(got, "▾ blog"); blog < 0 || !strings.Contains(got[blog:], "▶ shell-2 · claude") {
		t.Fatalf("want the blog tab under ▾ blog:\n%s", got)
	}
	for _, line := range strings.Split(got, "\n") {
		if w := lipgloss.Width(line); w > 34 {
			t.Fatalf("line %q is %d wide", line, w)
		}
	}
}

func TestSidebarRemoteRows(t *testing.T) {
	v := loaded(t, Actions{}).View()
	for _, want := range []string{"@homebox", "? api-tests", "homebox\n", "1/3 agents", "gcp-1  unreachable"} {
		if !strings.Contains(v, want) {
			t.Errorf("want %q in\n%s", want, v)
		}
	}
	if !strings.Contains(stateStyle(agent.Lost).Render("?"), "?") || stateStyle(agent.Lost).GetForeground() != stateStyle(agent.Blocked).GetForeground() {
		t.Error("lost mark must use the blocked color")
	}
}

func TestSidebarKeys(t *testing.T) {
	var calls []string
	rec := func(what string) func(string) error {
		return func(id string) error { calls = append(calls, what+" "+id); return nil }
	}
	m := loaded(t, Actions{
		Show: rec("show"), Stop: rec("stop"), Resume: func(id string, _ io.Writer) error { return rec("resume")(id) }, Select: rec("select"), Title: rec("title"),
		New:   func() error { calls = append(calls, "new"); return nil },
		Shell: func() error { calls = append(calls, "shell"); return nil },
	})
	press := func(k tea.KeyMsg) {
		var cmd tea.Cmd
		m, cmd = step(t, m, k)
		if cmd != nil {
			if msg := cmd(); msg != nil {
				m, _ = step(t, m, msg)
			}
		}
	}
	runes := func(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }
	press(tea.KeyMsg{Type: tea.KeyDown})
	press(runes("j"))
	press(runes("j"))
	press(runes("j"))
	press(runes("j"))
	press(runes("j"))
	press(runes("j")) // stays on the last row
	press(tea.KeyMsg{Type: tea.KeyEnter})
	press(runes("k"))
	press(runes("k"))
	press(runes("x"))
	press(tea.KeyMsg{Type: tea.KeyUp})
	press(runes("r"))
	press(runes("n"))
	press(runes("c"))
	press(runes("t"))
	want := []string{
		"select shop-api/refactor", "select tabs/shell", "select tabs/shell-2", "select website/docs",
		"select website/shell", "select website/api-tests-with-a-very-long-name", "show website/api-tests-with-a-very-long-name",
		"select website/shell", "select website/docs", "stop website/docs", "select tabs/shell-2", "resume tabs/shell-2", "new", "shell", "title tabs/shell-2",
	}
	if strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls =\n%s\nwant\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
	}
}

func TestSidebarShowsActionError(t *testing.T) {
	m := loaded(t, Actions{Show: func(string) error { return errors.New("boom") }})
	m, cmd := step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = step(t, m, cmd())
	if !strings.Contains(m.View(), "boom") {
		t.Fatalf("error not shown:\n%s", m.View())
	}
}

func TestSidebarKeepsSelectionAcrossRefresh(t *testing.T) {
	m := loaded(t, Actions{})
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyDown}) // refactor
	recs := fleet()
	recs[0].State = agent.Idle // fix-login no longer sorts first
	recs[0], recs[1] = recs[1], recs[0]
	m, _ = step(t, m, dataMsg{recs: recs})
	if m.selected() != "shop-api/refactor" {
		t.Fatalf("selected = %s", m.selected())
	}
}

func TestSidebarRefreshClearsErrorAndMemNA(t *testing.T) {
	m := loaded(t, Actions{Show: func(string) error { return errors.New("boom") }})
	m, cmd := step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = step(t, m, cmd())
	m, _ = step(t, m, dataMsg{recs: fleet(), machErr: errors.New("no gopsutil")})
	v := m.View()
	if strings.Contains(v, "boom") {
		t.Fatalf("error not cleared by a good refresh:\n%s", v)
	}
	if !strings.Contains(v, "laptop mem/cpu/disk n/a") {
		t.Fatalf("want an n/a line:\n%s", v)
	}
}

func TestSidebarRowAt(t *testing.T) {
	m := loaded(t, Actions{})
	// The golden: WORKSPACES, ▾ shop-api, fix-login, refactor, shell, ▾ blog,
	// shell-2, ▾ website, docs, shell, then the fleet.
	// refactor and shell-2 have a usage line under them, which selects them too.
	want := map[int]string{0: "", 1: "", 2: "shop-api/fix-login", 3: "shop-api/refactor", 4: "shop-api/refactor", 5: "tabs/shell", 6: "",
		7: "tabs/shell-2", 8: "tabs/shell-2", 9: "", 10: "website/docs", 11: "website/shell", 12: "website/api-tests-with-a-very-long-name", 13: "", 15: "", -1: ""}
	lines := strings.Split(m.View(), "\n")
	for y, id := range want {
		got := ""
		if k := m.rowAt(y); k >= 0 {
			got = m.recs[k].ID()
		}
		if got != id {
			t.Errorf("rowAt(%d) = %q, want %q", y, got, id)
		}
		if r := m.recs[max(m.rowAt(y), 0)]; id != "" && !strings.Contains(lines[y], r.Name) && !strings.Contains(lines[y], r.Title) && !strings.Contains(lines[y], "cpu") {
			t.Errorf("line %d %q is not %s", y, lines[y], id)
		}
	}
	if k := NewSidebar(Actions{}).rowAt(1); k != -1 {
		t.Fatalf("empty sidebar rowAt = %d", k)
	}
}

func TestSidebarMouse(t *testing.T) {
	var calls []string
	rec := func(what string) func(string) error {
		return func(id string) error { calls = append(calls, what+" "+id); return nil }
	}
	m := loaded(t, Actions{
		Show: rec("show"), Select: rec("select"),
		Menu: func(id string, x, y int) error {
			calls = append(calls, fmt.Sprintf("menu %s %d %d", id, x, y))
			return nil
		},
	})
	click := func(b tea.MouseButton, a tea.MouseAction, x, y int) {
		var cmd tea.Cmd
		m, cmd = step(t, m, tea.MouseMsg{X: x, Y: y, Button: b, Action: a})
		if cmd != nil {
			if msg := cmd(); msg != nil {
				m, _ = step(t, m, msg)
			}
		}
	}
	click(tea.MouseButtonLeft, tea.MouseActionPress, 5, 8)      // shell-2 (its usage line): select and show
	click(tea.MouseButtonLeft, tea.MouseActionRelease, 5, 8)    // ignored
	click(tea.MouseButtonRight, tea.MouseActionPress, 3, 10)    // docs: select, then the menu
	click(tea.MouseButtonRight, tea.MouseActionPress, 3, 10)    // already selected: just the menu
	click(tea.MouseButtonLeft, tea.MouseActionPress, 5, 9)      // a Workspace line: nothing
	click(tea.MouseButtonWheelDown, tea.MouseActionPress, 5, 2) // not a click
	click(tea.MouseButtonRight, tea.MouseActionPress, 1, 20)    // empty area: the menu for no row
	want := []string{"select tabs/shell-2", "show tabs/shell-2", "select website/docs", "menu website/docs 3 10", "menu website/docs 3 10", "menu  1 20"}
	if strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls =\n%s\nwant\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
	}
	if m.selected() != "website/docs" {
		t.Fatalf("selected = %s", m.selected())
	}
}

// Taller than the pane: the highlighted row stays on screen, and a click
// maps through the scroll to the row drawn there.
func TestSidebarScrolls(t *testing.T) {
	m := loaded(t, Actions{})
	m, cmd := step(t, m, tea.WindowSizeMsg{Width: 34, Height: 6})
	if cmd == nil {
		t.Fatal("a resize must clear the screen")
	}
	for i := 0; i < len(m.recs); i++ {
		m.cursor = i
		lines := strings.Split(m.View(), "\n")
		if len(lines) != 6 {
			t.Fatalf("cursor %d: %d lines, want 6", i, len(lines))
		}
		y := -1
		for j, l := range lines {
			if strings.Contains(l, "›") {
				y = j
			}
		}
		if y < 0 || m.rowAt(y) != i {
			t.Fatalf("cursor %d: drawn at %d, rowAt = %d\n%s", i, y, m.rowAt(y), strings.Join(lines, "\n"))
		}
	}
}

// r on a lost Agent: the restart's notes go to the status line, never to
// stderr under the TUI.
func TestSidebarResumeNote(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = w
	t.Cleanup(func() { os.Stderr = stderr })
	m := loaded(t, Actions{Resume: func(id string, warn io.Writer) error {
		fmt.Fprintln(warn, "no saved conversation for "+id+"; restarted with its task only")
		return nil
	}})
	m, cmd := step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	m, _ = step(t, m, cmd())
	os.Stderr = stderr
	w.Close()
	if leaked, _ := io.ReadAll(r); len(leaked) != 0 {
		t.Fatalf("stderr got %q", leaked)
	}
	if v := m.View(); !strings.Contains(v, "no saved conversation") {
		t.Fatalf("view:\n%s", v)
	}
}

// A right click on a Fleet Machine opens its menu; a opens Add server.
func TestSidebarMachineMenu(t *testing.T) {
	var calls []string
	m := loaded(t, Actions{
		MachineMenu: func(name string, x, y int) error { calls = append(calls, "menu "+name); return nil },
		AddMachine:  func() error { calls = append(calls, "add"); return nil },
	})
	lines := strings.Split(m.View(), "\n")
	y := -1
	for i, l := range lines {
		if strings.Contains(l, "1/3 agents") { // homebox's count line
			y = i
		}
	}
	m, cmd := step(t, m, tea.MouseMsg{X: 3, Y: y, Button: tea.MouseButtonRight, Action: tea.MouseActionPress})
	cmd()
	_, cmd = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	cmd()
	if strings.Join(calls, ",") != "menu homebox,add" {
		t.Fatalf("calls = %v", calls)
	}
}

// tmux 3.8 draws pane output over an open menu: hold new data while one is up.
func TestSidebarHoldsWhileMenuOpen(t *testing.T) {
	m := loaded(t, Actions{Menu: func(string, int, int) error { return nil }})
	m, _ = step(t, m, tea.MouseMsg{X: 1, Y: 20, Button: tea.MouseButtonRight, Action: tea.MouseActionPress})
	before := m.View()
	m, _ = step(t, m, dataMsg{recs: fleet()[:1]})
	if m.View() != before {
		t.Fatal("redrew under the menu")
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyDown})
	m, _ = step(t, m, dataMsg{recs: fleet()[:1]})
	if len(m.recs) != 1 {
		t.Fatal("still holding after a key")
	}
}

// TestSidebarCloudAccount: with a cloud account the Fleet panel shows today's
// spend and each Cloud Machine's state; without one it shows neither.
func TestSidebarCloudAccount(t *testing.T) {
	m := NewSidebar(Actions{})
	m, _ = step(t, m, tea.WindowSizeMsg{Width: 34, Height: 30})
	m, _ = step(t, m, dataMsg{recs: fleet(), mach: usage.MachineStatus{Name: "laptop", MemPct: 78, CPUPct: 41, DiskPct: 85},
		machines: []MachineLoad{{Name: "box-1", State: "stopped"}, {Name: "box-2", State: "starting"}, {Name: "gcp-1"}},
		today:    0.42, todayOK: true})
	got := m.View()
	golden := filepath.Join("testdata", "sidebar_cloud.golden")
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("View() =\n%s\nwant\n%s", got, want)
	}
	for _, s := range []string{"today $0.42", "box-1  stopped", "box-2  starting", "gcp-1  unreachable"} {
		if !strings.Contains(got, s) {
			t.Fatalf("want %q:\n%s", s, got)
		}
	}
	if v := loaded(t, Actions{}).View(); strings.Contains(v, "today") {
		t.Fatalf("no spend without a cloud account:\n%s", v)
	}
}

// TestFleetCloudRows: a running, Idle or unreachable Cloud Machine shows its
// price per hour by its name, a stopped one its state (no price: only its
// disk bills), an Idle one when it stops; a right click on any of them is a
// Machine menu.
func TestFleetCloudRows(t *testing.T) {
	var menuFor string
	m := NewSidebar(Actions{MachineMenu: func(name string, x, y int) error { menuFor = name; return nil }})
	m, _ = step(t, m, tea.WindowSizeMsg{Width: 34, Height: 40})
	m, _ = step(t, m, dataMsg{recs: fleet(), mach: usage.MachineStatus{Name: "laptop", MemPct: 78, CPUPct: 41, DiskPct: 85},
		machines: []MachineLoad{
			{Name: "hetzner-1", Reachable: true, PerHour: "$0.01/h", Status: usage.MachineStatus{MemPct: 31, CPUPct: 12, DiskPct: 20}},
			{Name: "gcp-1", State: "stopped", PerHour: "$0.03/h"},
			{Name: "hetzner-2", PerHour: "$0.02/h"},
			{Name: "aws-1", Reachable: true, Idle: "idle · stops in 6 min", PerHour: "$0.0083/h", Status: usage.MachineStatus{MemPct: 9}},
		},
		today: 0.42, todayOK: true})
	got := m.View()
	golden := filepath.Join("testdata", "sidebar_cloud_rows.golden")
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("View() =\n%s\nwant\n%s", got, want)
	}
	lines := strings.Split(got, "\n")
	for _, s := range []string{"$0.01/h", "gcp-1  stopped", "$0.02/h", "$0.0083/h", "idle · stops in 6 min"} {
		y := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, s) })
		if y < 0 {
			t.Fatalf("want %q:\n%s", s, got)
		}
		menuFor = ""
		_, cmd := step(t, m, tea.MouseMsg{X: 2, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonRight})
		if cmd == nil {
			t.Fatalf("no menu on %q", s)
		}
		cmd()
		if name := strings.Fields(lines[y])[0]; menuFor != name && !(name == "idle" && menuFor == "aws-1") {
			t.Fatalf("menu for %q on %q", menuFor, lines[y])
		}
	}
	if strings.Contains(got, "$0.03/h") {
		t.Fatalf("a stopped Machine shows a price:\n%s", got)
	}
}
