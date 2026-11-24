package tui

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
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
// Workspaces, and two plain tabs: one in a shop-api directory, one in weno.
// In agent.List order.
func fleet() []agent.Record {
	t0 := time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)
	return []agent.Record{
		{Workspace: "shop-api", Name: "fix-login", Machine: "laptop", State: agent.Blocked, CreatedAt: t0.Add(2 * time.Minute)},
		{Workspace: "shop-api", Name: "refactor", Machine: "laptop", State: agent.Working, CreatedAt: t0},
		{Workspace: agent.Tabs, Place: "shop-api", Name: "shell", CLI: agent.Shell, Machine: "laptop", State: agent.Idle, CreatedAt: t0.Add(4 * time.Minute)},
		{Workspace: agent.Tabs, Place: "weno", Name: "shell-2", CLI: agent.Shell, Detected: "claude", Machine: "laptop", State: agent.Working, CreatedAt: t0.Add(5 * time.Minute)},
		{Workspace: "website", Name: "docs", Machine: "laptop", State: agent.Done, CreatedAt: t0.Add(time.Minute)},
		{Workspace: "website", Name: "shell", CLI: agent.Shell, Detected: "claude", Machine: "laptop", State: agent.Working, CreatedAt: t0.Add(3 * time.Minute)},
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
	m, _ = step(t, m, dataMsg{recs: fleet(), mach: usage.MachineStatus{Name: "laptop", MemPct: 78, CPUPct: 41, DiskPct: 85}})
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
	if !strings.Contains(got, "▶ shell · claude") {
		t.Fatalf("want the shell tab as \"shell · claude\":\n%s", got)
	}
	// Plain tabs sit under their Place, never under a "tabs" Workspace.
	if strings.Contains(got, "tabs") {
		t.Fatalf("no tabs group wanted:\n%s", got)
	}
	if tab, web := strings.Index(got, "· shell · shell"), strings.Index(got, "▾ website"); tab < 0 || tab > web {
		t.Fatalf("want the idle plain tab under shop-api:\n%s", got)
	}
	if weno := strings.Index(got, "▾ weno"); weno < 0 || !strings.Contains(got[weno:], "▶ shell-2 · claude") {
		t.Fatalf("want the weno tab under ▾ weno:\n%s", got)
	}
	for _, line := range strings.Split(got, "\n") {
		if w := lipgloss.Width(line); w > 34 {
			t.Fatalf("line %q is %d wide", line, w)
		}
	}
}

func TestSidebarKeys(t *testing.T) {
	var calls []string
	rec := func(what string) func(string) error {
		return func(id string) error { calls = append(calls, what+" "+id); return nil }
	}
	m := loaded(t, Actions{
		Show: rec("show"), Stop: rec("stop"), Resume: rec("resume"), Select: rec("select"),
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
	press(runes("j")) // stays on the last row
	press(tea.KeyMsg{Type: tea.KeyEnter})
	press(runes("k"))
	press(runes("k"))
	press(runes("x"))
	press(tea.KeyMsg{Type: tea.KeyUp})
	press(runes("r"))
	press(runes("n"))
	press(runes("c"))
	want := []string{
		"select shop-api/refactor", "select tabs/shell", "select tabs/shell-2", "select website/docs",
		"select website/shell", "show website/shell", "select website/docs", "select tabs/shell-2",
		"stop tabs/shell-2", "select tabs/shell", "resume tabs/shell", "new", "shell",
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
