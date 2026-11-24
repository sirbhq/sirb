package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
