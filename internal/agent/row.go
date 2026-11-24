package agent

import (
	"time"

	"github.com/sirbhq/sirb/internal/adapter"
	"github.com/sirbhq/sirb/internal/gitx"
	"github.com/sirbhq/sirb/internal/tmux"
	"github.com/sirbhq/sirb/internal/usage"
)

// Row is one Agent with its measured usage and Result Branch diff: what `sirb
// ls` and the overview show.
type Row struct {
	ID        string        `json:"id"`
	Agent     string        `json:"agent"`
	Title     string        `json:"title"`
	Workspace string        `json:"workspace"` // a plain tab's Place
	CLI       string        `json:"cli"`
	Detected  string        `json:"detected,omitempty"` // a shell tab's running Agent CLI
	Machine   string        `json:"machine"`
	State     string        `json:"state"`
	CPU       float64       `json:"cpu"`              // share of the whole laptop, 0-100
	Mem       int           `json:"mem"`              // MB
	Disk      int           `json:"disk"`             // MB
	Tokens    *usage.Tokens `json:"tokens,omitempty"` // the running Claude Code session's; nil when unknown
	Sub       int           `json:"sub"`
	Branch    string        `json:"branch"`
	Added     int           `json:"added"`
	Removed   int           `json:"removed"`

	Running    bool `json:"-"` // the Agent has a live pane process
	UsageOK    bool `json:"-"` // CPU, Mem and Disk were measured
	DiffOK     bool `json:"-"` // Added and Removed were measured
	CountsSubs bool `json:"-"` // the Agent's CLI reports sub-agents
}

// Probe is how rows are measured; tests replace its funcs.
type Probe struct {
	PanePID  func(paneID string) (int, error)
	Usage    func(pid int, worktree string) (usage.AgentUsage, error)
	DiffStat func(root, base, branch string) (added, removed int, err error)
	Tokens   func(panePID int, dir string) (usage.Tokens, bool)
}

// NewProbe measures through tm, usage and gitx.
func NewProbe(tm *tmux.Client) Probe {
	return Probe{PanePID: tm.PanePID, Usage: usage.Agent, DiffStat: gitx.DiffStat, Tokens: ClaudeTokens}
}

// BuildRow measures r. A failed measurement leaves its OK flag false rather
// than failing the row.
func (p Probe) BuildRow(r Record) Row {
	row := Row{
		ID: r.ID(), Agent: r.Name, Title: r.Title, Workspace: r.Group(), CLI: r.CLI, Detected: r.Detected, Machine: r.Machine,
		State: string(r.State), Sub: r.SubAgents, Branch: r.Branch,
	}
	if ad, err := adapter.Get(r.CLI); err == nil {
		row.CountsSubs = ad.CountsSubAgents()
	}
	pid := 0
	if r.State != Stopped && r.PaneID != "" && p.PanePID != nil {
		if n, err := p.PanePID(r.PaneID); err == nil {
			pid = n
		}
	}
	if p.Usage != nil {
		if u, err := p.Usage(pid, r.Worktree); err == nil {
			row.CPU, row.Mem, row.Disk, row.Running, row.UsageOK = u.CPUPct, u.MemMB, u.DiskMB, pid > 0, true
		}
	}
	if dir := r.Dir; p.Tokens != nil && pid > 0 && (r.CLI == "claude" || r.Detected == "claude") {
		if dir == "" {
			dir = r.Worktree
		}
		if t, ok := p.Tokens(pid, dir); ok {
			row.Tokens = &t
		}
	}
	if p.DiffStat != nil && !r.Plain() { // a plain tab has no Result Branch
		if a, d, err := p.DiffStat(r.Root, r.Base, r.Branch); err == nil {
			row.Added, row.Removed, row.DiffOK = a, d, true
		}
	}
	return row
}

// ClaudeTokens is the token use of the claude process under panePID, run in
// dir: its session is the transcript written since that process started.
func ClaudeTokens(panePID int, dir string) (usage.Tokens, bool) {
	ps, err := usage.Procs(panePID)
	if err != nil {
		return usage.Tokens{}, false
	}
	var since time.Time
	for _, p := range ps {
		if runs(p, "claude") && p.Started.After(since) {
			since = p.Started
		}
	}
	if since.IsZero() {
		return usage.Tokens{}, false
	}
	return usage.ClaudeTokens(dir, since)
}
