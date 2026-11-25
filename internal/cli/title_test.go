package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/agent"
	"github.com/sirbhq/sirb/internal/dash"
	"github.com/sirbhq/sirb/internal/tmux"
)

const oddTitle = `it's #1; "ok"`

func titleOf(t *testing.T, id string) agent.Record {
	t.Helper()
	r, err := agent.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestTitleCommand(t *testing.T) {
	isolate(t)
	if err := agent.Save(agent.Record{Workspace: "ws", Name: "a", CLI: "codex", State: agent.Idle}); err != nil {
		t.Fatal(err)
	}
	out, err := runErr(t, "title", "a", oddTitle)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r := titleOf(t, "ws/a"); r.Title != oddTitle || !r.TitleSet {
		t.Fatalf("record = %+v", r)
	}
	if _, err := runErr(t, "title", "a", "--clear"); err != nil {
		t.Fatal(err)
	}
	if r := titleOf(t, "ws/a"); r.Title != "" || r.TitleSet {
		t.Fatalf("--clear: %+v", r)
	}
	// After --, a title may start with a dash.
	if out, err := runErr(t, "title", "a", "--", "-x- marks"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r := titleOf(t, "ws/a"); r.Title != "-x- marks" {
		t.Fatalf("record = %+v", r)
	}
	if out, err := runErr(t, "title", "a", ""); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r := titleOf(t, "ws/a"); r.Title != "" || r.TitleSet {
		t.Fatalf("empty text: %+v", r)
	}
	out = run(t, "title", "ws/a", "Ship it", "--json")
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil || got["agent"] != "ws/a" || got["title"] != "Ship it" {
		t.Fatalf("json = %s (%v)", out, err)
	}
	for _, args := range [][]string{{"title"}, {"title", "a", "x", "--clear"}, {"title", "nope", "x"}} {
		if _, err := runErr(t, args...); err == nil {
			t.Errorf("%v: want an error", args)
		}
	}
}

// The sidebar's t: a popup reads the title, so no tmux or shell quoting
// ever touches the text.
func TestTitlePromptSelected(t *testing.T) {
	isolate(t)
	if err := agent.Save(agent.Record{Workspace: agent.Tabs, Name: "shell", CLI: agent.Shell, State: agent.Idle}); err != nil {
		t.Fatal(err)
	}
	if err := dash.SetSelected("tabs/shell"); err != nil {
		t.Fatal(err)
	}
	out, err := runIn(t, oddTitle+"\n", "title", "--selected", "--prompt")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r := titleOf(t, "tabs/shell"); r.Title != oddTitle || !r.TitleSet {
		t.Fatalf("record = %+v", r)
	}
	if !strings.Contains(out, "title for shell") {
		t.Fatalf("prompt = %q", out)
	}
	// An empty answer clears it.
	if out, err := runIn(t, "\n", "title", "--selected", "--prompt"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r := titleOf(t, "tabs/shell"); r.Title != "" || r.TitleSet {
		t.Fatalf("record = %+v", r)
	}
}

func TestTitlePopupArgs(t *testing.T) {
	got := strings.Join(titlePopup("/opt/my sirb/it's"), "\x00")
	want := strings.Join([]string{"display-popup", "-E", "-w", "72", "-h", "6", `'/opt/my sirb/it'\''s' title --selected --prompt`}, "\x00")
	if got != want {
		t.Fatalf("args = %q\nwant  %q", got, want)
	}
}

func TestLsShowsTitle(t *testing.T) {
	isolate(t)
	if err := agent.Save(agent.Record{Workspace: "ws", Name: "a", CLI: "codex", Title: "Fix the login bug", State: agent.Idle}); err != nil {
		t.Fatal(err)
	}
	if err := agent.Save(agent.Record{Workspace: "ws", Name: "b", CLI: "codex", State: agent.Idle}); err != nil {
		t.Fatal(err)
	}
	out := run(t, "ls")
	lines := strings.Split(out, "\n")
	if !strings.HasPrefix(lines[0], "AGENT  TITLE              WORKSPACE") || !strings.Contains(out, "a      Fix the login bug  ws") ||
		!strings.Contains(out, "b      -                  ws") {
		t.Fatalf("ls =\n%s", out)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(run(t, "ls", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	if rows[0]["title"] != "Fix the login bug" {
		t.Fatalf("rows = %v", rows)
	}
	if v, ok := rows[1]["title"]; !ok || v != "" {
		t.Fatalf("want an empty title key: %v", rows[1])
	}
}

// The right-click menu, shown on a real client: a second tmux server whose
// pane attaches to the test server, as a terminal would. Choosing each item
// runs sirb with the row's ID, even from a path tmux and sh both mangle.
func TestSidebarMenuOnClient(t *testing.T) {
	tm := isolate(t)
	if err := tm.Ensure(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), `it's #1 "$HOME"`)
	os.MkdirAll(dir, 0o755)
	out := filepath.Join(t.TempDir(), "args")
	sirb := filepath.Join(dir, "sirb")
	os.WriteFile(sirb, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" >> '"+out+"'\n"), 0o755)

	pane, err := tm.NewWindow("agents", "side", t.TempDir(), []string{"sleep", "60"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tm.Run("select-window", "-t", pane)
	outer := &tmux.Client{Socket: tm.Socket + "-outer", ConfPath: tm.ConfPath}
	t.Cleanup(func() { outer.Run("kill-server") })
	if _, err := outer.Run("new-session", "-d", "-s", "o", "-x", "80", "-y", "24", "--",
		"env", "-u", "TMUX", "tmux", "-L", tm.Socket, "attach", "-t", "agents"); err != nil {
		t.Fatal(err)
	}
	wait := func(what string, ok func() bool) {
		t.Helper()
		for i := 0; i < 50; i++ {
			if ok() {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", what)
	}
	wait("a client", func() bool { s, _ := tm.Run("list-clients"); return strings.TrimSpace(s) != "" })
	screen := func() string { s, _ := outer.Run("capture-pane", "-p", "-t", "o"); return s }
	rec := &agent.Record{Workspace: agent.Tabs, Name: "shell-2"}
	// tmux 3.4 holds display-menu until the menu closes; newer tmux returns at once.
	openMenu := func(r *agent.Record) chan error {
		done := make(chan error, 1)
		go func() { _, err := tm.Run(sidebarMenu(sirb, pane, r, 3, 4, tmux.AtLeast(3, 5))...); done <- err }()
		return done
	}
	for _, c := range []struct{ key, want string }{
		{"c", "rm\ntabs/shell-2\n"},
		{"n", "shell\n--prompt\n"},
		{"r", "title\n--prompt\ntabs/shell-2\n"},
	} {
		os.Remove(out)
		done := openMenu(rec)
		wait("the menu", func() bool { return strings.Contains(screen(), "Rename") })
		lines := strings.Split(screen(), "\n")
		// Top border just under the click (pane_top is 0), left edge at x.
		if !strings.HasPrefix(lines[5], "   ┌") || !strings.Contains(lines[6], "New tab") || !strings.Contains(lines[8], "Close") {
			t.Fatalf("menu not under the click:\n%s", screen())
		}
		outer.Run("send-keys", "-t", "o", c.key)
		wait(c.key+" to run sirb", func() bool { b, _ := os.ReadFile(out); return string(b) == c.want })
		wait("the menu to close", func() bool { return !strings.Contains(screen(), "Close") })
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	// Letting go of the right button (an SGR release, off the menu) keeps it open.
	if tmux.AtLeast(3, 5) {
		done := openMenu(rec)
		wait("the menu", func() bool { return strings.Contains(screen(), "Rename") })
		outer.Run("send-keys", "-t", "o", "-l", "\x1b[<2;5;5m")
		time.Sleep(500 * time.Millisecond)
		if !strings.Contains(screen(), "Rename") {
			t.Fatalf("the menu closed on the button's release:\n%s", screen())
		}
		outer.Run("send-keys", "-t", "o", "Escape")
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		wait("the menu to close", func() bool { return !strings.Contains(screen(), "Rename") })
	}
	// Off the rows: only New tab.
	done := openMenu(nil)
	wait("the menu", func() bool { return strings.Contains(screen(), "New tab") })
	if s := screen(); strings.Contains(s, "Rename") || strings.Contains(s, "Close") {
		t.Fatalf("want only New tab:\n%s", s)
	}
	outer.Run("send-keys", "-t", "o", "Escape")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Once the sidebar asks for mouse reporting, tmux's default right-click
// binding hands the click to it (send -M) instead of tmux's own menu.
func TestRightClickReachesMouseApp(t *testing.T) {
	tm := isolate(t)
	if err := tm.Ensure(); err != nil {
		t.Fatal(err)
	}
	pane, err := tm.NewWindow("agents", "m", t.TempDir(), []string{"sh", "-c", `printf '\033[?1002h'; sleep 60`}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		s, _ := tm.Run("display", "-p", "-t", pane, "#{mouse_any_flag}")
		if strings.TrimSpace(s) == "1" {
			break
		}
		if i > 50 {
			t.Fatal("mouse_any_flag never set")
		}
		time.Sleep(100 * time.Millisecond)
	}
	b, err := tm.Run("list-keys", "-T", "root", "MouseDown3Pane")
	// Always passed on to the pane, never tmux's own menu.
	if err != nil || !strings.Contains(b, "send-keys -M") || strings.Contains(b, "display-menu") {
		t.Fatalf("MouseDown3Pane = %q (%v)", b, err)
	}
}

// The Rename popup's line editor starts from the current title.
func TestEditLine(t *testing.T) {
	for _, c := range []struct{ initial, keys, want string }{
		{"Fix bug", "\r", "Fix bug"},
		{"Fix bug", "\x7f\x7f\x7fUI\r", "Fix UI"},
		{"Fix bug", "\x15" + oddTitle + "\r", oddTitle},
		{"Fix bug", "\x15\r", ""},
		{"", "é✳ ok\n", "é✳ ok"},
		{"é", "\x7f\x08x\r", "x"},
		{"a", "\x1b[Db\r", "ab"}, // arrow keys are ignored, not typed
	} {
		var out strings.Builder
		got, err := editLine("title: ", c.initial, strings.NewReader(c.keys), &out)
		if err != nil || got != c.want {
			t.Errorf("editLine(%q, %q) = %q, %v; want %q", c.initial, c.keys, got, err, c.want)
		}
		if !strings.Contains(out.String(), "title: "+c.initial) {
			t.Errorf("the current title is not shown first: %q", out.String())
		}
	}
	for _, keys := range []string{"x\x03", "x\x1b", "x"} { // ctrl+c, a lone esc, EOF
		if got, err := editLine("title: ", "keep", strings.NewReader(keys), &strings.Builder{}); err == nil {
			t.Errorf("%q: want cancelled, got %q", keys, got)
		}
	}
}
