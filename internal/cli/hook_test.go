package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHookBinaryIsSilentAndExitsZero(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "sirb")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/sirb").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	home := filepath.Join(dir, "home")
	c := exec.Command(bin, "hook", "done", "--weird", "-h", `{"json":1}`)
	c.Env = append(os.Environ(), "SIRB_HOME="+home, "SIRB_AGENT=")
	out, err := c.Output()
	if err != nil {
		t.Fatalf("exit: %v", err)
	}
	if len(out) != 0 {
		t.Fatalf("stdout = %q", out)
	}
	log, err := os.ReadFile(filepath.Join(home, "hook.log"))
	if err != nil || !strings.Contains(string(log), "SIRB_AGENT is not set") {
		t.Fatalf("hook.log = %q, %v", log, err)
	}
	// Not even without a home directory.
	c = exec.Command(bin, "hook", "done")
	c.Env = append(os.Environ(), "SIRB_HOME=", "HOME=", "SIRB_AGENT=x/y")
	if out, err := c.CombinedOutput(); err != nil || len(out) != 0 {
		t.Fatalf("no home: %v, %q", err, out)
	}
}

// On a terminal, esc or ctrl+c at a popup's prompt closes it at once.
func TestPromptCancelsOnTerminal(t *testing.T) {
	tm := isolate(t)
	if err := tm.Ensure(); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "sirb")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/sirb").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	for _, c := range []struct{ name, key string }{{"esc", "Escape"}, {"ctrl+c", "C-c"}} {
		pane, err := tm.NewWindow("agents", "p", t.TempDir(),
			[]string{"sh", "-c", shellQuote(bin) + " new --prompt; echo EXIT=$?; sleep 60"},
			map[string]string{"SIRB_HOME": os.Getenv("SIRB_HOME")})
		if err != nil {
			t.Fatal(err)
		}
		screen := func() string { s, _ := tm.Run("capture-pane", "-p", "-t", pane); return s }
		waitFor := func(what string) {
			t.Helper()
			for i := 0; !strings.Contains(screen(), what); i++ {
				if i > 150 {
					t.Fatalf("%s: no %q:\n%s", c.name, what, screen())
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
		waitFor("cli [")
		tm.Run("send-keys", "-t", pane, "-l", "co")
		tm.Run("send-keys", "-t", pane, c.key)
		waitFor("EXIT=0")
		if s := screen(); strings.Contains(s, "press") || strings.Contains(s, "^[") {
			t.Fatalf("%s did not close at once:\n%s", c.name, s)
		}
	}
}
