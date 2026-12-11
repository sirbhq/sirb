package cloud

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUserDataSetsHostKey(t *testing.T) {
	u := UserData("-----BEGIN\nabc\n-----END\n", "ssh-ed25519 AAAA", "sirb")
	for _, w := range []string{"#cloud-config", "ssh_deletekeys: true", "ed25519_private: |\n    -----BEGIN\n    abc\n    -----END\n", "ed25519_public: ssh-ed25519 AAAA", "- git", "- tmux", "NOPASSWD:ALL"} {
		if !strings.Contains(u, w) {
			t.Fatalf("missing %q in\n%s", w, u)
		}
	}
	if strings.Contains(UserData("k", "p", "root"), "NOPASSWD") {
		t.Fatal("sudo user for non-sirb")
	}
}

func TestTrustHostReplaces(t *testing.T) {
	t.Setenv("SIRB_HOME", t.TempDir())
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(TrustHost("other", "9.9.9.9", "ssh-ed25519 OTHER"))
	must(TrustHost("box", "1.1.1.1", "ssh-ed25519 AAA x"))
	must(TrustHost("box", "2.2.2.2", "ssh-ed25519 BBB"))
	b, _ := os.ReadFile(filepath.Join(os.Getenv("SIRB_HOME"), "ssh", "known_hosts"))
	s := string(b)
	if strings.Count(s, "sirb:box") != 1 || !strings.Contains(s, "2.2.2.2 ssh-ed25519 BBB sirb:box") || !strings.Contains(s, "9.9.9.9 ssh-ed25519 OTHER sirb:other") {
		t.Fatalf("got %q", s)
	}
	if p, ok := HostPub("box"); !ok || p != "ssh-ed25519 BBB" {
		t.Fatal(p, ok)
	}
	must(UntrustHost("box"))
	if _, ok := HostPub("box"); ok {
		t.Fatal("still trusted")
	}
	if _, ok := HostPub("other"); !ok {
		t.Fatal("other lost")
	}
}

func TestKeys(t *testing.T) {
	t.Setenv("SIRB_HOME", t.TempDir())
	p1, err := ClientKey()
	if err != nil || !strings.HasPrefix(p1, "ssh-ed25519 ") {
		t.Fatal(p1, err)
	}
	p2, _ := ClientKey()
	st, _ := os.Stat(filepath.Join(os.Getenv("SIRB_HOME"), "ssh", "cloud_ed25519"))
	if p1 != p2 || st.Mode().Perm() != 0o600 {
		t.Fatal("not stable or bad mode")
	}
	priv, pub, err := HostKey("m")
	if err != nil || !strings.Contains(priv, "PRIVATE KEY") || !strings.HasPrefix(pub, "ssh-ed25519 ") {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("SIRB_HOME"), "ssh", "m")); err == nil {
		t.Fatal("host key on disk")
	}
}

// Writers at once (Follower, resume, create) never drop each other's lines.
func TestTrustHostConcurrent(t *testing.T) {
	t.Setenv("SIRB_HOME", t.TempDir())
	done := make(chan error)
	for i := range 20 {
		go func() { done <- TrustHost(fmt.Sprintf("m-%d", i), "10.0.0.1", "ssh-ed25519 K") }()
	}
	for range 20 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	for i := range 20 {
		if _, ok := HostPub(fmt.Sprintf("m-%d", i)); !ok {
			t.Fatalf("m-%d lost", i)
		}
	}
}
