package agent

import (
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/sirbhq/sirb/internal/adapter"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/remote"
)

// SetupOpts says how SetupMachine sets a Machine up.
type SetupOpts struct {
	// Version and Helper are the Machine Helper to install (see
	// remote.InstallHelper; Helper "" picks the binary).
	Version, Helper string
	// Confirm asks before git and tmux are installed system-wide with line.
	// nil installs them without asking: sirb owns a Cloud Machine.
	Confirm func(tools []string, line string) bool
	// In is the system installer's terminal; nil runs it without one.
	In io.Reader
	// Note gets sirb's own progress and warning lines; Out what installers print.
	Note func(string)
	Out  io.Writer
	// Install is the command that installs an Agent CLI; nil means ad.Install.
	Install func(adapter.Adapter) string
}

// SetupMachine probes m, installs git and tmux when missing (after Confirm),
// installs the Machine Helper and every Agent CLI the laptop has. Nothing is
// changed in config. `machine add` and CreateCloud both set Machines up here.
func SetupMachine(m config.Machine, o SetupOpts) (remote.Info, error) {
	if o.Note == nil {
		o.Note = func(string) {}
	}
	if o.Out == nil {
		o.Out = io.Discard
	}
	if o.Install == nil {
		o.Install = adapter.Adapter.Install
	}
	c := remote.Dial(m)
	info, err := remote.Probe(c)
	if err != nil && strings.Contains(err.Error(), "Host key verification failed") {
		return info, fmt.Errorf("%s's host key is not known; run \"ssh %s\" once to check and accept it, then try again", m.SSH, m.SSH)
	}
	if err != nil {
		return info, fmt.Errorf("cannot reach %s: check that `ssh %s` logs in without a password prompt: %s", m.Name, m.SSH, firstLine(err))
	}
	if miss := remote.Missing(info); len(miss) > 0 {
		if info, err = installTools(c, info, miss, o); err != nil {
			return info, err
		}
		if miss = remote.Missing(info); len(miss) > 0 {
			return info, fmt.Errorf("%s", strings.Join(miss, "; "))
		}
	}
	if err := remote.InstallHelper(c, info, o.Version, o.Helper); err != nil {
		return info, fmt.Errorf("%s", firstLine(err))
	}
	installCLIs(c, o)
	return info, nil
}

// installTools installs git and tmux system-wide with the Machine's package
// manager, after o.Confirm says yes.
func installTools(c remote.Conn, info remote.Info, miss []string, o SetupOpts) (remote.Info, error) {
	var tools []string
	for _, l := range miss {
		if t := strings.Fields(l)[0]; t == "git" || t == "tmux" {
			tools = append(tools, t)
		}
	}
	if len(tools) == 0 {
		return info, nil
	}
	pm, _ := c.Run(nil, "sh", "-c", "for p in apt-get dnf brew; do command -v $p >/dev/null && echo $p && break; done")
	var line string
	switch strings.TrimSpace(pm) {
	case "apt-get":
		line = "sudo apt-get install -y " + strings.Join(tools, " ")
	case "dnf":
		line = "sudo dnf install -y " + strings.Join(tools, " ")
	case "brew":
		line = "brew install " + strings.Join(tools, " ")
	default:
		return info, nil
	}
	if o.Confirm != nil && !o.Confirm(tools, line) {
		return info, nil
	}
	x := exec.Command(remote.SSHBinary(), c.Args(o.In != nil, "sh", "-c", line)...)
	x.Stdin, x.Stdout, x.Stderr = o.In, o.Out, o.Out
	if err := x.Run(); err != nil {
		return info, fmt.Errorf("install on %s failed: %s", c.Name, firstLine(err))
	}
	return remote.Probe(c)
}

// installCLIs installs on the Machine each Agent CLI the laptop has and it
// lacks, so it is set up like the laptop. A failure is only a warning: sirb
// tries again when an Agent starts there.
func installCLIs(c remote.Conn, o SetupOpts) {
	installed := false
	for _, ad := range adapter.All() {
		b := ad.Binary()
		if _, err := FindBinary(b); err != nil {
			continue
		}
		have := fmt.Sprintf("command -v %s || test -x ~/.local/bin/%s || test -x ~/.opencode/bin/%s", b, b, b)
		if _, err := c.Run(nil, "sh", "-lc", have); err == nil {
			continue
		}
		o.Note(fmt.Sprintf("installing %s on %s: %s", b, c.Name, ad.Install()))
		x := exec.Command(remote.SSHBinary(), c.Args(false, "sh", "-lc", o.Install(ad))...)
		x.Stdout, x.Stderr = o.Out, o.Out
		if err := x.Run(); err != nil {
			o.Note(fmt.Sprintf("could not install %s on %s (%s); sirb tries again when an Agent starts there", b, c.Name, firstLine(err)))
		}
		installed = true
	}
	if installed { // the installers' user-space bin, so `claude` works in a shell there
		c.Run(nil, "sh", "-c", pathLine)
	}
}

// pathLine puts ~/.local/bin on PATH in the Machine's shell startup files,
// once, as the CLI installers ask you to.
const pathLine = `for f in ~/.profile ~/.bashrc; do grep -qs '.local/bin' $f || echo 'export PATH="$HOME/.local/bin:$PATH"' >> $f; done`

// firstLine is the first non-empty line of err's text.
func firstLine(err error) string {
	for _, l := range strings.Split(err.Error(), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return "unknown error"
}
