package config

import (
	"fmt"
	"strconv"
	"strings"
)

// Cloud is a cloud account the user connected; Cloud Machines are created in it.
type Cloud struct {
	Name     string `toml:"name"`
	Provider string `toml:"provider"` // hetzner | aws | gcp
	Region   string `toml:"region"`   // Hetzner location or AWS region
	Zone     string `toml:"zone"`     // GCP
	Type     string `toml:"type"`     // instance/server type; empty = default
	Profile  string `toml:"profile"`  // AWS
	Project  string `toml:"project"`  // GCP
}

// CloudSettings holds the [cloud] table.
type CloudSettings struct {
	DailyLimitUSD    float64 `toml:"daily_limit_usd"` // 0 = no limit
	IdleMinutes      int     `toml:"idle_minutes"`
	BlockedHours     int     `toml:"blocked_hours"`
	DeleteAfterHours int     `toml:"delete_after_hours"`
}

// FindCloud looks a cloud account up by name.
func FindCloud(g Global, name string) (Cloud, bool) {
	for _, c := range g.Clouds {
		if c.Name == name {
			return c, true
		}
	}
	return Cloud{}, false
}

// AddCloud appends a [[clouds]] block as text, keeping the user's comments.
func AddCloud(c Cloud) error {
	if c.Name == Laptop || !nameRe.MatchString(c.Name) {
		return fmt.Errorf("cloud name %q: use lowercase letters, digits and hyphens (%q is reserved)", c.Name, Laptop)
	}
	switch c.Provider {
	case "hetzner", "aws", "gcp":
	default:
		return fmt.Errorf("cloud %s: provider %q must be hetzner, aws or gcp", c.Name, c.Provider)
	}
	g, err := LoadGlobal()
	if err != nil {
		return err
	}
	if _, ok := FindCloud(g, c.Name); ok {
		return fmt.Errorf("cloud %s already exists", c.Name)
	}
	text := readGlobalText()
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	text += "\n[[clouds]]\nname = " + strconv.Quote(c.Name) + "\nprovider = " + strconv.Quote(c.Provider) + "\n"
	for _, kv := range [][2]string{{"region", c.Region}, {"zone", c.Zone}, {"type", c.Type}, {"profile", c.Profile}, {"project", c.Project}} {
		if kv[1] != "" {
			text += kv[0] + " = " + strconv.Quote(kv[1]) + "\n"
		}
	}
	return writeGlobalText(text)
}

// RemoveCloud deletes the [[clouds]] block named name, unless a Cloud Machine
// still runs on it.
func RemoveCloud(name string) error {
	g, err := LoadGlobal()
	if err != nil {
		return err
	}
	for _, m := range g.Machines {
		if m.Cloud == name {
			return fmt.Errorf("cannot remove cloud %s: %s still runs on it", name, m.Name)
		}
	}
	text, ok := removeBlock(readGlobalText(), "[[clouds]]", name)
	if !ok {
		return fmt.Errorf("no cloud named %s", name)
	}
	return writeGlobalText(text)
}
