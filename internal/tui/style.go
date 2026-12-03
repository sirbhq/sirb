// Package tui holds sirb's Bubble Tea screens.
package tui

import (
	"github.com/charmbracelet/lipgloss"

	"github.com/sirbhq/sirb/internal/agent"
)

// The website palette.
var (
	colBlocked = lipgloss.Color("#ff6b78")
	colWorking = lipgloss.Color("#f5c95c")
	colDone    = lipgloss.Color("#5fd3a4")
	colAccent  = lipgloss.Color("#4d8dff")

	styleHeader   = lipgloss.NewStyle().Foreground(colAccent).Bold(true)
	styleSelected = lipgloss.NewStyle().Foreground(colAccent).Bold(true)
	styleDim      = lipgloss.NewStyle().Faint(true)
	styleError    = lipgloss.NewStyle().Foreground(colBlocked)
)

// symbol is the Agent State's one-character mark.
func symbol(s agent.State) string {
	switch s {
	case agent.Blocked:
		return "!"
	case agent.Working:
		return "▶"
	case agent.Done:
		return "✓"
	case agent.Idle:
		return "·"
	case agent.Stopped:
		return "■"
	}
	return "?"
}

// stateStyle colours an Agent State's mark.
func stateStyle(s agent.State) lipgloss.Style {
	switch s {
	case agent.Blocked, agent.Lost:
		return lipgloss.NewStyle().Foreground(colBlocked)
	case agent.Working:
		return lipgloss.NewStyle().Foreground(colWorking)
	case agent.Done:
		return lipgloss.NewStyle().Foreground(colDone)
	}
	return styleDim
}
