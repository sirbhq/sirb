package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/dash"
)

// shownAgent makes an Agent whose (fake) pane is shown in the dashboard and
// returns it with the slot's placeholder.
func shownAgent(t *testing.T, name string) (agent.Record, string) {
	t.Helper()
	tm := isolate(t)
	// The dashboard's own panes just wait; they are not under test here.
	idle := filepath.Join(t.TempDir(), "idle")
	if err := os.WriteFile(idle, []byte("#!/bin/sh\nsleep 600\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := dash.SirbBinary
	dash.SirbBinary = func() (string, error) { return idle, nil }
	t.Cleanup(func() { dash.SirbBinary = old })

	rec, _ := repoWithAgent(t, name, agent.Working, map[string]string{"a.txt": "a\n"})
	if err := tm.Ensure(); err != nil {
		t.Fatal(err)
	}
	pane, err := tm.NewWindow("agents", rec.ID(), rec.Worktree, []string{"sleep", "600"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tm.TagPane(pane, rec.ID()); err != nil {
		t.Fatal(err)
	}
	if err := agent.Update(rec.ID(), func(r *agent.Record) { r.PaneID = pane }); err != nil {
		t.Fatal(err)
	}
	rec.PaneID = pane
	if err := dash.Show(tm, rec.ID()); err != nil {
		t.Fatal(err)
	}
	return rec, slotOf(t, pane)
}

func dashSlots(t *testing.T) map[string]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(config.Home(), "dash.json"))
	if err != nil {
		t.Fatal(err)
	}
	var st dash.State
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	return st.Slots
}

func slotOf(t *testing.T, pane string) string {
	t.Helper()
	for ph, shown := range dashSlots(t) {
		if shown == pane {
			return ph
		}
	}
	t.Fatalf("%s not shown: %v", pane, dashSlots(t))
	return ""
}

// assertReleased checks the slot kept its own placeholder, back in the dash:
// stopping without releasing first kills the shown pane and strands the
// placeholder, which healing replaces with a new one.
func assertReleased(t *testing.T, ph string) {
	t.Helper()
	tm, _ := newTmux()
	slots := dashSlots(t)
	if shown, ok := slots[ph]; !ok || shown != "" || len(slots) != 1 {
		t.Fatalf("slots = %v, want {%s: \"\"}", slots, ph)
	}
	out, err := tm.Run("display", "-p", "-t", ph, "#{session_name}")
	if err != nil || strings.TrimSpace(out) != "dash" {
		t.Fatalf("placeholder in %q (%v)", out, err)
	}
}

func TestStopReleasesShownAgent(t *testing.T) {
	rec, ph := shownAgent(t, "x")
	if _, err := runErr(t, "stop", rec.Name); err != nil {
		t.Fatal(err)
	}
	assertReleased(t, ph)
}

func TestRmReleasesShownAgent(t *testing.T) {
	rec, ph := shownAgent(t, "x")
	if _, err := runErr(t, "rm", rec.Name); err != nil {
		t.Fatal(err)
	}
	assertReleased(t, ph)
}
