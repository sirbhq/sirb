package remote

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/sirbhq/sirb/internal/config"
)

// HelperPath is the Machine Helper, relative to the remote home.
const HelperPath = ".sirb/bin/sirb"

// Info is what Probe learned about a Machine. Missing tools are "".
type Info struct{ OS, Arch, Git, Tmux, Helper string }

const probeScript = `echo @@os; uname -sm; echo @@git; git --version 2>/dev/null; echo @@tmux; tmux -V 2>/dev/null; echo @@helper; ~/.sirb/bin/sirb version 2>/dev/null; true`

// Probe asks the Machine about itself in one ssh call.
func Probe(c Conn) (Info, error) {
	out, err := c.Run(nil, "sh", "-c", probeScript)
	if err != nil {
		return Info{}, err
	}
	f := map[string]string{}
	key := ""
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "@@") {
			key = l[2:]
		} else if key != "" && strings.TrimSpace(l) != "" && f[key] == "" {
			f[key] = strings.TrimSpace(l)
		}
	}
	var i Info
	if p := strings.Fields(f["os"]); len(p) == 2 {
		i.OS, i.Arch = strings.ToLower(p[0]), p[1]
		switch i.Arch {
		case "x86_64":
			i.Arch = "amd64"
		case "aarch64":
			i.Arch = "arm64"
		}
	}
	i.Git, i.Tmux = verOf(f["git"]), verOf(f["tmux"])
	i.Helper = strings.TrimPrefix(f["helper"], "sirb ")
	return i, nil
}

var verRe = regexp.MustCompile(`\d+\.\d+`)

func verOf(s string) string { return verRe.FindString(s) }

func atLeast(v string, maj, min int) bool {
	p := strings.Split(v, ".")
	a, _ := strconv.Atoi(p[0])
	b, _ := strconv.Atoi(p[1])
	return a > maj || (a == maj && b >= min)
}

// Missing lists what stops sirb using the Machine, each line saying what to do.
func Missing(i Info) []string {
	var m []string
	if i.OS != "linux" && i.OS != "darwin" {
		m = append(m, fmt.Sprintf("unsupported OS %q: sirb runs on Linux and macOS servers", i.OS))
	}
	if i.Git == "" {
		m = append(m, "git is not installed: install git 2.40 or newer on the server")
	} else if !atLeast(i.Git, 2, 40) {
		m = append(m, "git "+i.Git+" is too old: install git 2.40 or newer on the server")
	}
	if i.Tmux == "" {
		m = append(m, "tmux is not installed: install tmux 3.3 or newer on the server")
	} else if !atLeast(i.Tmux, 3, 3) {
		m = append(m, "tmux "+i.Tmux+" is too old: install tmux 3.3 or newer on the server")
	}
	return m
}

// InstallHelper puts sirb at ~/.sirb/bin/sirb on the Machine, unless it is
// already that version. The binary is helper, else this one (same OS/arch),
// else $SIRB_HOME/bin/sirb-<os>-<arch>, else the release download.
func InstallHelper(c Conn, i Info, version, helper string) error {
	if i.Helper == version {
		return nil
	}
	bin, err := helperBinary(i, version, helper)
	if err != nil {
		return err
	}
	_, err = c.Run(bytes.NewReader(bin), "sh", "-c", "mkdir -p ~/.sirb/bin && cat > ~/.sirb/bin/sirb.new && chmod 755 ~/.sirb/bin/sirb.new && mv ~/.sirb/bin/sirb.new ~/.sirb/bin/sirb")
	return err
}

func helperBinary(i Info, version, helper string) ([]byte, error) {
	if helper != "" {
		return os.ReadFile(helper)
	}
	if i.OS == runtime.GOOS && i.Arch == runtime.GOARCH {
		if exe, err := os.Executable(); err == nil {
			return os.ReadFile(exe)
		}
	}
	if b, err := os.ReadFile(filepath.Join(config.Home(), "bin", fmt.Sprintf("sirb-%s-%s", i.OS, i.Arch))); err == nil {
		return b, nil
	}
	url := fmt.Sprintf("https://github.com/sirbhq/sirb/releases/download/%s/sirb_%s_%s_%s.tar.gz", version, strings.TrimPrefix(version, "v"), i.OS, i.Arch)
	b, err := download(url)
	if err != nil {
		return nil, fmt.Errorf("no sirb build for %s/%s here (%v): pass --helper <path to a %s/%s sirb binary>", i.OS, i.Arch, err, i.OS, i.Arch)
	}
	return b, nil
}

func download(url string) ([]byte, error) {
	resp, err := (&http.Client{Timeout: 60 * time.Second}).Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	gz, err := gzip.NewReader(io.LimitReader(resp.Body, 200<<20))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err != nil {
			return nil, errors.New("no sirb in the release archive")
		}
		if filepath.Base(h.Name) == "sirb" {
			return io.ReadAll(tr)
		}
	}
}

// Command is the shell line that runs ssh with argv on the Machine.
func (c Conn) Command(tty bool, argv ...string) string {
	w := []string{quote(SSHBinary())}
	for _, a := range c.Args(tty, argv...) {
		w = append(w, quote(a))
	}
	return strings.Join(w, " ")
}
