package handoff

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func gone(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s still exists (%v)", p, err)
		}
	}
}

func TestHandoffOnce(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	sock, done, err := Serve(map[string]string{"ANTHROPIC_API_KEY": "sk-test"}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Dir(sock))
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("dir: %v %v", fi, err)
	}
	env, err := Receive(sock)
	if err != nil || len(env) != 1 || env["ANTHROPIC_API_KEY"] != "sk-test" {
		t.Fatalf("Receive = %v, %v", env, err)
	}
	if env, err := Receive(sock); err == nil {
		t.Fatalf("second Receive got %v", env)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("done: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("done never fired")
	}
	gone(t, sock, filepath.Dir(sock))
}

func TestHandoffTimeout(t *testing.T) {
	sock, done, err := Serve(map[string]string{"K": "v"}, 200*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("done reported success with nobody connected")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("done never fired")
	}
	gone(t, sock, filepath.Dir(sock))
}

func TestServeUsesXDGRuntimeDir(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "xdg")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	t.Setenv("XDG_RUNTIME_DIR", dir)
	sock, _, err := Serve(map[string]string{"K": "v"}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(filepath.Dir(sock)) != dir {
		t.Fatalf("sock %s not under %s", sock, dir)
	}
	Receive(sock)
}
