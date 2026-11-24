package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/usage"
)

func overviewRows() []agent.Row {
	return []agent.Row{
		{ID: "website/docs", Agent: "docs", Workspace: "website", CLI: "codex", Machine: "laptop", State: "done",
			Running: true, UsageOK: true, CPU: 2, Mem: 410, Disk: 95, Branch: "sirb/docs", DiffOK: true, Added: 12, Removed: 3},
		{ID: "shop-api/fix-login", Agent: "fix-login", Workspace: "shop-api", CLI: "claude", Machine: "laptop", State: "blocked",
			Running: true, UsageOK: true, CPU: 14, Mem: 812, Disk: 340, Sub: 3, CountsSubs: true, Branch: "sirb/fix-login", DiffOK: true, Added: 140, Removed: 22},
		{ID: "shop-api/refactor", Agent: "refactor", Workspace: "shop-api", CLI: "claude", Machine: "laptop", State: "stopped",
			UsageOK: true, Disk: 1200, CountsSubs: true, Branch: "sirb/refactor"},
		{ID: "shop-api/flaky", Agent: "flaky", Workspace: "shop-api", CLI: "gemini", Machine: "laptop", State: "working",
			Branch: "sirb/flaky"},
		{ID: "tabs/shell", Agent: "shell", Title: "Fix the login bug", Workspace: "blog", CLI: "shell", Detected: "claude", Machine: "laptop", State: "working", Tokens: &usage.Tokens{Out: 41_000},
			Running: true, UsageOK: true, CPU: 5, Mem: 300},
	}
}

func loadedOverview(t *testing.T, a OverviewActions) Overview {
	t.Helper()
	m := NewOverview(a)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	next, _ = next.(Overview).Update(overviewMsg{rows: overviewRows()})
	return next.(Overview)
}

func TestOverviewGolden(t *testing.T) {
	got := loadedOverview(t, OverviewActions{}).View()
	golden := filepath.Join("testdata", "overview.golden")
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
	for _, l := range lines {
		if w := lipgloss.Width(l); w > 120 {
			t.Fatalf("line %q is %d wide", l, w)
		}
	}
	blocked, working := strings.Index(got, "fix-login"), strings.Index(got, "docs")
	if blocked < 0 || blocked > working {
		t.Fatalf("blocked Agent must come first:\n%s", got)
	}
	for _, want := range []string{"RESULT BRANCH (+a −r)", " 3 ", "?", "AGENT      TITLE", "shell      Fix the login bug  blog"} {
		if !strings.Contains(got, want) {
			t.Errorf("View() lacks %q", want)
		}
	}
	for _, l := range lines {
		if strings.Contains(l, "docs") && !strings.Contains(l, "–") {
			t.Errorf("codex row must show – for SUB: %q", l)
		}
		// A plain tab: its Place, and – for the Result Branch it has none of.
		if strings.HasPrefix(strings.TrimSpace(l), "shell ") && (!strings.Contains(l, "blog") || !strings.HasSuffix(l, "–") || strings.Contains(l, "?")) {
			t.Errorf("plain tab row: %q", l)
		}
	}
}

func TestOverviewKeys(t *testing.T) {
	var shown []string
	m := loadedOverview(t, OverviewActions{Show: func(id string) error { shown = append(shown, id); return nil }})
	press := func(k tea.KeyMsg) tea.Cmd {
		next, cmd := m.Update(k)
		m = next.(Overview)
		return cmd
	}
	runes := func(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }
	press(runes("j"))
	press(tea.KeyMsg{Type: tea.KeyDown})
	press(tea.KeyMsg{Type: tea.KeyDown})
	press(tea.KeyMsg{Type: tea.KeyDown})
	press(tea.KeyMsg{Type: tea.KeyDown}) // stays on the last row
	press(runes("k"))
	cmd := press(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("enter returned no command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("enter must quit the program after showing")
	}
	if len(shown) != 1 || shown[0] != "shop-api/flaky" {
		t.Fatalf("shown = %v, want [shop-api/flaky]", shown)
	}
	for _, k := range []tea.KeyMsg{runes("q"), {Type: tea.KeyEsc}} {
		if _, ok := press(k)().(tea.QuitMsg); !ok {
			t.Errorf("%v must quit", k)
		}
	}
}

func TestOverviewShowErrorStaysOpen(t *testing.T) {
	m := loadedOverview(t, OverviewActions{Show: func(string) error { return errors.New("no pane") }})
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	msg := cmd()
	if _, ok := msg.(tea.QuitMsg); ok {
		t.Fatal("a failed Show must not close the popup")
	}
	next, _ := m.Update(msg)
	if v := next.(Overview).View(); !strings.Contains(v, "no pane") {
		t.Fatalf("error not shown:\n%s", v)
	}
}

func TestOverviewRefreshes(t *testing.T) {
	m := NewOverview(OverviewActions{Rows: func() ([]agent.Row, error) { return overviewRows(), nil }})
	if m.Init() == nil {
		t.Fatal("Init must start a refresh and the 2s tick")
	}
	_, cmd := m.Update(overviewTick{})
	if cmd == nil {
		t.Fatal("a tick must schedule a refresh")
	}
}
