package ui

import (
	"fmt"

	"github.com/charmbracelet/lipgloss"

	"github.com/nexusriot/ucmon/internal/probe"
)

// psiColor grades a pressure-stall percentage.
func psiColor(pct float64) string {
	switch {
	case pct >= 50:
		return "196" // red
	case pct >= 25:
		return "214" // orange
	case pct >= 10:
		return "226" // yellow
	default:
		return "42" // green
	}
}

// psiLine renders "some 2.1% (10s)  0.8% (60s)" plus the full column when
// requested; "" when the kernel offers no PSI for this resource.
func (m Model) psiLine(r probe.PSIRes, withFull bool) string {
	if !m.psi.Present || !r.HasSome {
		return ""
	}
	someStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(psiColor(r.SomeAvg10)))
	out := subtleStyle.Render("some ") +
		someStyle.Render(fmt.Sprintf("%.1f%%", r.SomeAvg10)) +
		subtleStyle.Render(fmt.Sprintf(" (10s)  %.1f%% (60s)", r.SomeAvg60))
	if withFull && r.HasFull {
		fullStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(psiColor(r.FullAvg10)))
		out += subtleStyle.Render("  •  full ") +
			fullStyle.Render(fmt.Sprintf("%.1f%%", r.FullAvg10)) +
			subtleStyle.Render(fmt.Sprintf(" (10s)  %.1f%% (60s)", r.FullAvg60))
	}
	return out
}
