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
	return writeGlobalText(text)
}

// RemoveMachine deletes the [[machines]] block named name (up to the next
// [ header or EOF).
func RemoveMachine(name string) error {
	lines := strings.SplitAfter(readGlobalText(), "\n")
	var out []string
	removed := false
	for i := 0; i < len(lines); {
		if strings.TrimSpace(lines[i]) != "[[machines]]" {
			out = append(out, lines[i])
			i++
			continue
		}
		j := i + 1
		for j < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[j]), "[") {
			j++
		}
		if blockNamed(lines[i:j], name) {
			removed = true
		} else {
			out = append(out, lines[i:j]...)
		}
		i = j
	}
	if !removed {
		return fmt.Errorf("no machine named %s", name)
	}
	return writeGlobalText(strings.Join(out, ""))
}

func blockNamed(block []string, name string) bool {
	var g Global
	toml.Decode(strings.Join(block, ""), &g)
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
