// Package remote reaches Owned Machines over ssh with a shared connection.
package remote

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/sirbhq/sirb/internal/config"
)

type Conn struct{ Name, Target string }

func Dial(m config.Machine) Conn { return Conn{Name: m.Name, Target: m.SSH} }

// SSHBinary is $SIRB_SSH, else ssh.
func SSHBinary() string {
	if s := os.Getenv("SIRB_SSH"); s != "" {
		return s
	}
	return "ssh"
}

func opts() []string {
	return []string{
		"-o", "ControlMaster=auto",
		"-o", "ControlPath=" + filepath.Join(config.Home(), "ssh", "%C"),
		"-o", "ControlPersist=10m",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "StrictHostKeyChecking=accept-new",
	}
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Args is the full ssh argv. "--" keeps a Target starting with "-" from being an option.
func (c Conn) Args(tty bool, argv ...string) []string {
	a := opts()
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
	if err := os.MkdirAll(filepath.Join(config.Home(), "ssh"), 0o700); err != nil {
		return "", err
	}
	cmd := exec.Command(SSHBinary(), c.Args(false, argv...)...)
	cmd.Stdin = stdin
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("machine %s: %v: %s", c.Name, err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// GitSSH is the GIT_SSH_COMMAND value.
func (c Conn) GitSSH() string {
	parts := []string{quote(SSHBinary())}
	for _, o := range opts() {
		parts = append(parts, quote(o))
	}
	return strings.Join(parts, " ")
}

// Rsync runs rsync over the shared connection.
func (c Conn) Rsync(args ...string) error {
	os.MkdirAll(filepath.Join(config.Home(), "ssh"), 0o700)
	out, err := exec.Command("rsync", append([]string{"-e", c.GitSSH()}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("machine %s: rsync: %v: %s", c.Name, err, strings.TrimSpace(string(out)))
	}
	return nil
}
