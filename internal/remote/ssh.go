// Package remote reaches Owned Machines over ssh with a shared connection.
package remote

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/sirbhq/sirb/internal/config"
)

type Conn struct {
	Name, Target string
	Cloud        bool // a cloud Machine: sirb's own key and known_hosts
}

func Dial(m config.Machine) Conn {
	return Conn{Name: m.Name, Target: target(m.SSH), Cloud: m.Cloud != ""}
}

var hostPort = regexp.MustCompile(`^([^:/\[\]]+|[^:/]*\[[^\]]+\]):([0-9]{1,5})$`)

// target turns "user@host:port" (port given) into the ssh:// form that both
// ssh and git take; anything else (user@host, an ~/.ssh/config alias) is kept.
func target(s string) string {
	if hostPort.MatchString(s) {
		return "ssh://" + s
	}
	return s
}

// url is the git URL of path, relative to the Machine's home.
func (c Conn) url(path string) string {
	if strings.HasPrefix(c.Target, "ssh://") {
		return c.Target + "/~/" + path
	}
	return c.Target + ":" + path
}

// SSHBinary is $SIRB_SSH, else ssh.
func SSHBinary() string {
	if s := os.Getenv("SIRB_SSH"); s != "" {
		return s
	}
	return "ssh"
}

// cloudOpts pins a cloud Machine to sirb's own key and known_hosts.
func cloudOpts() []string {
	d := filepath.Join(config.Home(), "ssh")
	return []string{
		"-i", filepath.Join(d, "cloud_ed25519"),
		"-o", "IdentitiesOnly=yes",
		"-o", "UserKnownHostsFile=" + filepath.Join(d, "known_hosts"),
	}
}

func (c Conn) opts() []string {
	o := baseOpts()
	if c.Cloud {
		o = append(o, cloudOpts()...)
	}
	return o
}

func baseOpts() []string {
	return []string{
		"-o", "ControlMaster=auto",
		"-o", "ControlPath=" + filepath.Join(config.Home(), "ssh", "%C"),
		"-o", "ControlPersist=10m",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		// A master gone stale after sleep or a Wi-Fi change fails in 10s.
		"-o", "ServerAliveInterval=5",
		"-o", "ServerAliveCountMax=2",
		"-o", "StrictHostKeyChecking=yes", // an unknown host key is an error, never trusted
	}
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Args is the full ssh argv. "--" keeps a Target starting with "-" from being an option.
func (c Conn) Args(tty bool, argv ...string) []string {
	a := c.opts()
	if tty {
		a = append(a, "-tt")
	}
	a = append(a, "--", c.Target)
	if len(argv) > 0 {
		q := make([]string, len(argv))
		for i, w := range argv {
			q[i] = quote(w)
		}
		a = append(a, strings.Join(q, " "))
	}
	return a
}

// Run executes argv on the Machine and returns stdout.
func (c Conn) Run(stdin io.Reader, argv ...string) (string, error) {
	return c.RunTimeout(0, stdin, argv...)
}

// RunTimeout is Run, killed after d (0: no limit).
func (c Conn) RunTimeout(d time.Duration, stdin io.Reader, argv ...string) (string, error) {
	if err := os.MkdirAll(filepath.Join(config.Home(), "ssh"), 0o700); err != nil {
		return "", err
	}
	ctx := context.Background()
	if d > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, SSHBinary(), c.Args(false, argv...)...)
	cmd.WaitDelay = time.Second // children holding stdout open don't keep us waiting
	cmd.Stdin = stdin
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("machine %s: %v: %s", c.Name, err, Plain(strings.TrimSpace(errb.String())))
	}
	return out.String(), nil
}

// GitSSH is the GIT_SSH_COMMAND value.
func (c Conn) GitSSH() string {
	parts := []string{quote(SSHBinary())}
	for _, o := range c.opts() {
		parts = append(parts, quote(o))
	}
	return strings.Join(parts, " ")
}

// Plain drops control characters (escape sequences included) from text a
// Machine sent, keeping newlines and tabs, so it is safe to print.
func Plain(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || (r >= 0x20 && r != 0x7f && (r < 0x80 || r > 0x9f)) {
			return r
		}
		return -1
	}, s)
}
