package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func run(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	cmd := Root()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute %v: %v", args, err)
	}
	return out.String()
}

func TestVersionJSON(t *testing.T) {
	var got map[string]string
	if err := json.Unmarshal([]byte(run(t, "version", "--json")), &got); err != nil {
		t.Fatal(err)
	}
	if got["version"] != "dev" || len(got) != 1 {
		t.Fatalf("got %v", got)
	}
}

func TestVersionHumanAfterJSON(t *testing.T) {
	run(t, "version", "--json")
	if got := run(t, "version"); got != "sirb dev\n" {
		t.Fatalf("got %q", got)
	}
}

func TestNewOnUnknownMachine(t *testing.T) {
	cmd := Root()
	cmd.SetArgs([]string{"new", "claude", "task", "--on", "hetzner"})
	cmd.SetErr(io.Discard)
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "sirb machine ls") {
		t.Fatalf("err = %v", err)
	}
}

func TestNoHomeDirectory(t *testing.T) {
	t.Setenv("SIRB_HOME", "")
	t.Setenv("HOME", "")
	if _, err := runErr(t, "ls"); err == nil || err.Error() != "cannot determine home directory; set SIRB_HOME" {
		t.Fatalf("err = %v", err)
	}
}
