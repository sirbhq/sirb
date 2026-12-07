package cloud

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeRule answers a call whose joined argv contains Match (first rule wins).
type fakeRule struct {
	Match  string
	Out    string // printed on stdout
	Stderr string
	Exit   int
	Sleep  int // seconds to sleep before answering
}

// fakeCLI writes a shell script that stands in for a cloud CLI, points env at it
// and returns the path of the file that logs one argv line per call.
func fakeCLI(t *testing.T, env string, rules ...fakeRule) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "argv.log")
	var sb strings.Builder
	fmt.Fprintf(&sb, "#!/bin/sh\necho \"$*\" >> %q\nargs=\"$*\"\n", log)
	for i, r := range rules {
		out, errf := filepath.Join(dir, fmt.Sprintf("out%d", i)), filepath.Join(dir, fmt.Sprintf("err%d", i))
		if err := os.WriteFile(out, []byte(r.Out), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(errf, []byte(r.Stderr), 0o600); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&sb, "case \"$args\" in *%q*)\n", r.Match)
		if r.Sleep > 0 {
			fmt.Fprintf(&sb, "sleep %d\n", r.Sleep)
		}
		fmt.Fprintf(&sb, "cat %q\ncat %q >&2\nexit %d;;\nesac\n", out, errf, r.Exit)
	}
	sb.WriteString("exit 0\n")
	bin := filepath.Join(dir, "fake")
	if err := os.WriteFile(bin, []byte(sb.String()), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(env, bin)
	return log
}

func readLog(t *testing.T, log string) string {
	t.Helper()
	b, _ := os.ReadFile(log)
	return string(b)
}
