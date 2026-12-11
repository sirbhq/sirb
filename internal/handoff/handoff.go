// Package handoff hands a Provider Login from `sirb helper start` to the
// Agent's exec-agent in memory: over a one-shot unix socket, never through a
// file, tmux's environment or any process's arguments.
package handoff

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"time"
)

// Serve answers one connection from this uid on a new unix socket with env
// as JSON, then removes the socket and its directory (a fresh 0700 one under
// $XDG_RUNTIME_DIR, else os.TempDir()). done reports the outcome: an error
// when nobody connected within timeout.
func Serve(env map[string]string, timeout time.Duration) (sock string, done <-chan error, err error) {
	base := os.Getenv("XDG_RUNTIME_DIR")
	if base == "" {
		base = os.TempDir()
	}
	dir, err := os.MkdirTemp(base, "sirb-login-") // 0700
	if err != nil {
		return "", nil, err
	}
	sock = filepath.Join(dir, "s")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		os.RemoveAll(dir)
		return "", nil, err
	}
	l.SetUnlinkOnClose(false) // RemoveAll does it, before anything is sent
	l.SetDeadline(time.Now().Add(timeout))
	ch := make(chan error, 1)
	go func() {
		ch <- serve(l, dir, env)
	}()
	return sock, ch, nil
}

func serve(l *net.UnixListener, dir string, env map[string]string) error {
	defer os.RemoveAll(dir)
	defer l.Close()
	for {
		c, err := l.AcceptUnix()
		if err != nil {
			return err
		}
		if !sameUID(c) {
			c.Close()
			continue
		}
		l.Close()
		os.RemoveAll(dir) // gone before the login is sent: nobody else gets it
		defer c.Close()
		c.SetDeadline(time.Now().Add(10 * time.Second))
		return json.NewEncoder(c).Encode(env)
	}
}

// Receive reads the env Serve hands out on sock.
func Receive(sock string) (map[string]string, error) {
	c, err := net.DialTimeout("unix", sock, 10*time.Second)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	var env map[string]string
	if err := json.NewDecoder(c).Decode(&env); err != nil {
		return nil, err
	}
	return env, nil
}

// SameUID reports whether c's peer runs as this uid.
func SameUID(c *net.UnixConn) bool { return sameUID(c) }
