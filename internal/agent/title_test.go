package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCleanTitle(t *testing.T) {
	host, _ := os.Hostname()
	short, _, _ := strings.Cut(host, ".")
	long := strings.Repeat("é", 70)
	for in, want := range map[string]string{
		"✳ Fix the login bug":    "Fix the login bug",
		"⠂ Planning the release": "Planning the release",
		"✻  Refactor auth  ":     "Refactor auth",
		"* Auth":                 "Auth",
		"Plain words":            "Plain words",
		"":                       "",
		"   ":                    "",
		host:                     "",
		short:                    "",
		strings.ToUpper(short):   "",
		"zsh":                    "",
		"-zsh":                   "",
		"bash":                   "",
		"fish":                   "",
		"sh":                     "",
		"/Users/me/repos":        "",
		"~/repos/pods":           "",
		"✳ Claude Code":          "", // the CLI's idle title says nothing the row does not
		"codex":                  "",
		long:                     strings.Repeat("é", 60),
		"a\x07b\tc":              "abc",
	} {
		if got := cleanTitle(in); got != want {
			t.Errorf("cleanTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

// setPaneTitle sets a pane's title as an OSC 2 sequence would.
func (e *env) setPaneTitle(t *testing.T, pane, title string) {
	t.Helper()
	if _, err := e.tm.Run("select-pane", "-t", pane, "-T", title); err != nil {
		t.Fatal(err)
	}
}

func observeOnce(t *testing.T, e *env, w *Watcher) {
	t.Helper()
	if err := w.Observe(e.tm, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// An Agent CLI's OSC title becomes the Agent's Title, glyphs stripped.
func TestObserveAdoptsOSCTitle(t *testing.T) {
	e := newEnv(t)
	r := e.codexRecord(t, "osc", `printf '\033]2;✳ Fix the login bug\007'; echo titled; sleep 60`, Idle)
	e.waitCapture(t, r, "titled")
	var w Watcher
	got := e.observeUntil(t, &w, r, "titled", func(g Record) bool { return g.Title != "" })
	if got.Title != "Fix the login bug" || got.TitleSet {
		t.Fatalf("record = %+v", got)
	}
	// An Agent with hooks gets one too.
	a := e.start(t, "x")
	e.setPaneTitle(t, a.PaneID, "⠂ Refactor auth")
	got = e.observeUntil(t, &w, a, "titled", func(g Record) bool { return g.Title != "" })
	if got.Title != "Refactor auth" {
		t.Fatalf("record = %+v", got)
	}
}

func TestObserveIgnoresMeaninglessTitles(t *testing.T) {
	e := newEnv(t)
	r := e.codexRecord(t, "t", "sleep 60", Idle)
	host, _ := os.Hostname()
	var w Watcher
	for _, title := range []string{"", host, "zsh", "bash", "/Users/me/repos", "~/x"} {
		e.setPaneTitle(t, r.PaneID, title)
		observeOnce(t, e, &w)
		if got := reload(t, r); got.Title != "" {
			t.Fatalf("title %q adopted: %+v", title, got)
		}
	}
}

func TestManualTitle(t *testing.T) {
	e := newEnv(t)
	r := e.codexRecord(t, "m", "sleep 60", Idle)
	e.setPaneTitle(t, r.PaneID, "✳ Automatic one")
	var w Watcher
	e.observeUntil(t, &w, r, "auto titled", func(g Record) bool { return g.Title == "Automatic one" })

	text := `it's #1; "ok"`
	if err := SetTitle(r.ID(), text); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, r); got.Title != text || !got.TitleSet {
		t.Fatalf("record = %+v", got)
	}
	e.setPaneTitle(t, r.PaneID, "✳ Another automatic one")
	observeOnce(t, e, &w)
	if got := reload(t, r); got.Title != text || !got.TitleSet {
		t.Fatalf("Observe overwrote a manual title: %+v", got)
	}
	// Clearing returns to automatic.
	if err := SetTitle(r.ID(), "  "); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, r); got.Title != "" || got.TitleSet {
		t.Fatalf("record = %+v", got)
	}
	got := e.observeUntil(t, &w, r, "auto again", func(g Record) bool { return g.Title != "" })
	if got.Title != "Another automatic one" || got.TitleSet {
		t.Fatalf("record = %+v", got)
	}
}

// When the Agent CLI in a plain tab exits, its automatic title goes with it
// (and the stale pane title is not picked up again); a manual one stays.
func TestTabAgentExitClearsAutoTitle(t *testing.T) {
	e := newEnv(t)
	fake := filepath.Join(t.TempDir(), "claude")
	writeFile(t, fake, "#!/bin/sh\nprintf '\\033]2;✳ Fix the login bug\\007'\necho fake claude working\nsleep 60\n", 0o755)
	r := e.startTab(t, realDir(t, "blog"), "")
	var w Watcher
	run := func() {
		t.Helper()
		e.typeLine(t, r.PaneID, fake)
		e.waitCapture(t, r, "fake claude working")
		e.observeUntil(t, &w, r, "detected claude", func(g Record) bool { return g.Detected == "claude" })
	}
	exit := func() Record {
		t.Helper()
		// A loaded machine can deliver ctrl+c to the shell before it hands
		// the terminal to the script; at the prompt an extra one is harmless.
		return e.observeUntil(t, &w, r, "back to the shell", func(g Record) bool {
			e.tm.Run("send-keys", "-t", r.PaneID, "C-c")
			return g.Detected == ""
		})
	}
	run()
	got := e.observeUntil(t, &w, r, "titled", func(g Record) bool { return g.Title != "" })
	if got.Title != "Fix the login bug" || got.TitleSet {
		t.Fatalf("record = %+v", got)
	}
	if got = exit(); got.Title != "" {
		t.Fatalf("automatic title kept after exit: %+v", got)
	}
	for i := 0; i < 3; i++ {
		observeOnce(t, e, &w)
	}
	if got = reload(t, r); got.Title != "" {
		t.Fatalf("stale pane title picked up again: %+v", got)
	}

	if err := SetTitle(r.ID(), "mine"); err != nil {
		t.Fatal(err)
	}
	run()
	if got = exit(); got.Title != "mine" || !got.TitleSet {
		t.Fatalf("manual title lost: %+v", got)
	}
}

func TestRowCarriesTitle(t *testing.T) {
	row := Probe{}.BuildRow(Record{Workspace: "ws", Name: "a", Title: "Fix it"})
	if row.Title != "Fix it" {
		t.Fatalf("row = %+v", row)
	}
}
