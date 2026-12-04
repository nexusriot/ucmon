package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/nexusriot/ucmon/internal/config"
)

// alertsState is the Alerts tab and the engine behind the banner.
type alertsState struct {
	alerts   alertEngine
	alertsVP viewport.Model
}

func newAlertsState(cfg config.Config) alertsState {
	return alertsState{
		alerts:   newAlertEngine(cfg.AlertLogCap, cfg.AlertClearTicks),
		alertsVP: viewport.New(0, 0),
	}
}

func (m *Model) alertsKey(key string) (tea.Cmd, bool) {
	switch key {
	case "m":
		m.alerts.muted = !m.alerts.muted
		if m.alerts.muted {
			m.setNotice(subtleStyle.Render("alert banner muted"))
		} else {
			m.setNotice(okStyle.Render("alert banner unmuted"))
		}
		m.refreshAlerts()
		return nil, true
	case "c":
		m.alerts.clearLog()
		m.refreshAlerts()
		m.setNotice(subtleStyle.Render("alert log cleared"))
		return nil, true
	}
	return nil, false
}

// alertsTabLabel adds a live count badge to the Alerts tab when conditions fire.
func (m Model) alertsTabLabel() string {
	if _, n, any := m.alerts.summary(); any {
		return fmt.Sprintf("%s Alerts(%d)", tabAlerts.jumpKey(), n)
	}
	return tabAlerts.jumpKey() + " Alerts"
}

// alertBanner is the single-line, severity-colored footer banner. Empty when
// alerting is disabled, muted, or nothing is firing.
func (m Model) alertBanner() string {
	if !m.cfg.AlertsEnabled || m.alerts.muted {
		return ""
	}
	top, n, any := m.alerts.summary()
	if !any {
		return ""
	}
	prefix := fmt.Sprintf("⚠ %s", top.sev.label())
	if n > 1 {
		prefix += fmt.Sprintf(" (+%d more)", n-1)
	}
	return top.sev.style().Render(prefix + ": " + top.msg)
}

// refreshAlerts rebuilds the scrolling alert-log content for the Alerts tab.
func (m *Model) refreshAlerts() {
	w := m.alertsVP.Width
	if w <= 0 {
		w = 60
	}

	var b strings.Builder

	active := m.alerts.activeList()
	b.WriteString(titleStyle.Render(fmt.Sprintf("Active (%d)", len(active))) + "\n")
	if len(active) == 0 {
		b.WriteString(okStyle.Render("  all clear") + "\n")
	} else {
		for _, a := range active {
			line := fmt.Sprintf("  [%s] %s", a.sev.label(), a.msg)
			b.WriteString(a.sev.style().Render(clampToWidthOneLine(line, w)) + "\n")
		}
	}

	b.WriteString("\n" + titleStyle.Render(fmt.Sprintf("Log (%d)", len(m.alerts.log))) + "\n")
	if len(m.alerts.log) == 0 {
		b.WriteString(subtleStyle.Render("  no events recorded yet") + "\n")
	} else {
		// Newest first.
		for i := len(m.alerts.log) - 1; i >= 0; i-- {
			en := m.alerts.log[i]
			ts := en.when.Format("15:04:05")
			if en.cleared {
				line := fmt.Sprintf("  %s  OK    %s", ts, en.msg)
				b.WriteString(okStyle.Render(clampToWidthOneLine(line, w)) + "\n")
			} else {
				line := fmt.Sprintf("  %s  %-4s  %s", ts, en.sev.label(), en.msg)
				b.WriteString(en.sev.style().Render(clampToWidthOneLine(line, w)) + "\n")
			}
		}
	}

	m.alertsVP.SetContent(b.String())
}

func (m Model) viewAlerts() string {
	if !m.cfg.AlertsEnabled {
		body := titleStyle.Render("Alerts") + "\n\n" +
			subtleStyle.Render("Alerting is disabled (set alerts_enabled = true in config.toml).")
		return m.box(body)
	}

	_, n, _ := m.alerts.summary()
	status := okStyle.Render("all clear")
	if n > 0 {
		status = warnStyle.Render(fmt.Sprintf("%d active", n))
	}
	if m.alerts.muted {
		status += subtleStyle.Render("  • banner muted")
	}

	title := titleStyle.Render("Alerts") + "  " + status
	content := title + "\n\n" + m.alertsVP.View()
	return m.box(content)
}
