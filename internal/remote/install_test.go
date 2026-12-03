package remote

import (
	"strings"
	"testing"

	"github.com/sirbhq/sirb/internal/testenv"
)

func TestInstallSourceForOtherArch(t *testing.T) {
	testenv.FakeSSH(t)
	err := InstallHelper(Conn{Name: "x", Target: "me@h"}, Info{OS: "linux", Arch: "riscv64"}, "v0.0.0-none", "")
	if err == nil || !strings.Contains(err.Error(), "--helper") {
		t.Fatalf("got %v", err)
	}
}

func TestMissing(t *testing.T) {
	if m := Missing(Info{OS: "linux", Git: "2.43", Tmux: "3.4"}); len(m) != 0 {
		t.Fatal(m)
	}
	m := Missing(Info{OS: "freebsd", Git: "2.39", Tmux: ""})
	if len(m) != 3 {
		t.Fatal(m)
	}
}
