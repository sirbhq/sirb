package cloud

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/sirbhq/sirb/internal/config"
)

func sshDir() string { return filepath.Join(config.Home(), "ssh") }

func keygen(path string) error {
	out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "sirb", "-f", path).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ssh-keygen: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func readPub(path string) (string, error) {
	b, err := os.ReadFile(path)
	return strings.TrimSpace(string(b)), err
}

// ClientKey makes sirb's own cloud key, ~/.sirb/ssh/cloud_ed25519, once, and
// returns its public half.
func ClientKey() (string, error) {
	if err := os.MkdirAll(sshDir(), 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(sshDir(), "cloud_ed25519")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if err := keygen(path); err != nil {
			return "", err
		}
		if err := os.Chmod(path, 0o600); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}
	return readPub(path + ".pub")
}

// HostKey generates a fresh ed25519 host key for a Machine. The private half
// lives only in memory (a temp dir ssh-keygen writes into, removed at once).
func HostKey(machine string) (priv, pub string, err error) {
	dir, err := os.MkdirTemp("", "sirb-hostkey-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "k")
	if err := keygen(path); err != nil {
		return "", "", err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	pub, err = readPub(path + ".pub")
	if err != nil {
		return "", "", err
	}
	return string(b), pub, nil
}

func knownHosts() string { return filepath.Join(sshDir(), "known_hosts") }

func tag(machine string) string { return "sirb:" + machine }

func hostLines() ([]string, error) {
	b, err := os.ReadFile(knownHosts())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n"), nil
}

// writeHosts replaces known_hosts atomically: ssh never reads half a file.
func writeHosts(lines []string) error {
	if err := os.MkdirAll(sshDir(), 0o700); err != nil {
		return err
	}
	s := ""
	if len(lines) > 0 {
		s = strings.Join(lines, "\n") + "\n"
	}
	tmp, err := os.CreateTemp(sshDir(), ".known_hosts.*.tmp")
	if err != nil {
		return err
	}
	_, err = tmp.WriteString(s)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), knownHosts())
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

// editHosts runs a read-modify-write of known_hosts under
// ~/.sirb/ssh/known_hosts.lock, so two processes never drop each other's
// lines.
func editHosts(edit func([]string) []string) error {
	if err := os.MkdirAll(sshDir(), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(sshDir(), "known_hosts.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	lines, err := hostLines()
	if err != nil {
		return err
	}
	return writeHosts(edit(lines))
}

func without(lines []string, machine string) []string {
	var keep []string
	for _, l := range lines {
		if l != "" && !strings.HasSuffix(l, " "+tag(machine)) {
			keep = append(keep, l)
		}
	}
	return keep
}

// TrustHost makes ip's host key pub the one trusted for machine, replacing
// any earlier line of that Machine.
func TrustHost(machine, ip, pub string) error {
	f := strings.Fields(pub)
	if len(f) < 2 {
		return fmt.Errorf("bad host public key")
	}
	return editHosts(func(lines []string) []string {
		return append(without(lines, machine), fmt.Sprintf("%s %s %s %s", ip, f[0], f[1], tag(machine)))
	})
}

// UntrustHost drops machine's line.
func UntrustHost(machine string) error {
	return editHosts(func(lines []string) []string { return without(lines, machine) })
}

// HostPub reads machine's trusted public key ("type base64") back.
func HostPub(machine string) (string, bool) {
	lines, _ := hostLines()
	for _, l := range lines {
		f := strings.Fields(l)
		if len(f) == 4 && f[3] == tag(machine) {
			return f[1] + " " + f[2], true
		}
	}
	return "", false
}
