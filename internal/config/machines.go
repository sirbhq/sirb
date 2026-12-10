package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// Laptop is the Local Machine's name; Owned Machines can't use it.
const Laptop = "laptop"

type Machine struct {
	Name      string `toml:"name" json:"name"`
	SSH       string `toml:"ssh" json:"ssh"`
	MaxAgents int    `toml:"max_agents" json:"max_agents"` // 0 = no Agent Limit
	// Cloud Machine fields: the cloud account name, the provider's instance
	// id, and the hourly price in USD.
	Cloud    string  `toml:"cloud,omitempty" json:"cloud,omitempty"`
	Instance string  `toml:"instance,omitempty" json:"instance,omitempty"`
	PriceUSD float64 `toml:"price_usd,omitempty" json:"price_usd,omitempty"`
	// Region is where it was created: the AWS region or Hetzner location,
	// the GCP zone. Empty: its account's.
	Region string `toml:"region,omitempty" json:"region,omitempty"`
}

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// FindMachine looks an Owned Machine up by name.
func FindMachine(g Global, name string) (Machine, bool) {
	for _, m := range g.Machines {
		if m.Name == name {
			return m, true
		}
	}
	return Machine{}, false
}

// AddMachine appends a [[machines]] block as text, keeping the user's comments.
func AddMachine(m Machine) error {
	if m.Name == Laptop || !nameRe.MatchString(m.Name) {
		return fmt.Errorf("machine name %q: use lowercase letters, digits and hyphens (%q is reserved)", m.Name, Laptop)
	}
	if m.SSH == "" || m.MaxAgents < 0 {
		return fmt.Errorf("machine %s needs an ssh target and a max_agents of 0 or more", m.Name)
	}
	g, err := LoadGlobal()
	if err != nil {
		return err
	}
	if _, ok := FindMachine(g, m.Name); ok {
		return fmt.Errorf("machine %s already exists", m.Name)
	}
	text := readGlobalText()
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	text += fmt.Sprintf("\n[[machines]]\nname = %s\nssh = %s\nmax_agents = %d\n", strconv.Quote(m.Name), strconv.Quote(m.SSH), m.MaxAgents)
	if m.Cloud != "" {
		text += "cloud = " + strconv.Quote(m.Cloud) + "\n"
	}
	if m.Instance != "" {
		text += "instance = " + strconv.Quote(m.Instance) + "\n"
	}
	if m.PriceUSD != 0 {
		text += "price_usd = " + strconv.FormatFloat(m.PriceUSD, 'g', -1, 64) + "\n"
	}
	if m.Region != "" {
		text += "region = " + strconv.Quote(m.Region) + "\n"
	}
	return writeGlobalText(text)
}

// RemoveMachine deletes the [[machines]] block named name (up to the next
// [ header or EOF).
func RemoveMachine(name string) error {
	text, ok := removeBlock(readGlobalText(), "[[machines]]", name)
	if !ok {
		return fmt.Errorf("no machine named %s", name)
	}
	return writeGlobalText(text)
}

// SetMachineSSH rewrites only the ssh line of the named [[machines]] block.
func SetMachineSSH(name, ssh string) error {
	lines := strings.SplitAfter(readGlobalText(), "\n")
	for i := 0; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) != "[[machines]]" {
			continue
		}
		j := blockEnd(lines, i)
		if blockNamed(lines[i:j], "machines", name) {
			for k := i + 1; k < j; k++ {
				if strings.HasPrefix(strings.TrimSpace(lines[k]), "ssh") && strings.Contains(lines[k], "=") {
					lines[k] = "ssh = " + strconv.Quote(ssh) + "\n"
					return writeGlobalText(strings.Join(lines, ""))
				}
			}
		}
	}
	return fmt.Errorf("no machine named %s", name)
}

// blockEnd is the index after the block starting at lines[i]: the next
// [ header or EOF.
func blockEnd(lines []string, i int) int {
	j := i + 1
	for j < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[j]), "[") {
		j++
	}
	return j
}

// removeBlock drops the header block (machines or clouds) named name.
func removeBlock(text, header, name string) (string, bool) {
	lines := strings.SplitAfter(text, "\n")
	var out []string
	removed := false
	for i := 0; i < len(lines); {
		if strings.TrimSpace(lines[i]) != header {
			out = append(out, lines[i])
			i++
			continue
		}
		j := blockEnd(lines, i)
		if blockNamed(lines[i:j], strings.Trim(header, "[]"), name) {
			removed = true
		} else {
			out = append(out, lines[i:j]...)
		}
		i = j
	}
	return strings.Join(out, ""), removed
}

func blockNamed(block []string, table, name string) bool {
	var g Global
	toml.Decode(strings.Join(block, ""), &g)
	if table == "clouds" {
		return len(g.Clouds) == 1 && g.Clouds[0].Name == name
	}
	return len(g.Machines) == 1 && g.Machines[0].Name == name
}

func readGlobalText() string {
	b, _ := os.ReadFile(GlobalPath())
	return string(b)
}

// writeGlobalText refuses to write a file that no longer parses.
func writeGlobalText(text string) error {
	if _, err := toml.Decode(text, &Global{}); err != nil {
		return fmt.Errorf("refusing to write %s: %w", GlobalPath(), err)
	}
	if err := os.MkdirAll(filepath.Dir(GlobalPath()), 0o755); err != nil {
		return err
	}
	return os.WriteFile(GlobalPath(), []byte(text), 0o644)
}
