package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type tab int

const (
	tabCPU      tab = iota // CPU load & temperatures
	tabMem                 // memory & swap
	tabProc                // processes
	tabDisk                // disk usage
	tabNet                 // network
	tabPower               // battery, throttle, load
	tabGPU                 // GPU/VideoCore stats & backlight
	tabAlerts              // threshold alert log
	tabKernel              // kernel log tail
	tabServices            // systemd services
	numTabs
)

// tabSpec describes one tab: what the header calls it and which start_tab /
// --tab names select it. The jump key is the tab's position (1–9, then 0).
type tabSpec struct {
	title string
	names []string
}

var tabSpecs = [numTabs]tabSpec{
	tabCPU:      {"CPU/Temp", []string{"cpu", "temp"}},
	tabMem:      {"Memory", []string{"mem", "memory"}},
	tabProc:     {"Processes", []string{"proc", "procs", "processes"}},
	tabDisk:     {"Disk", []string{"disk"}},
	tabNet:      {"Network", []string{"net", "network"}},
	tabPower:    {"Power", []string{"power"}},
	tabGPU:      {"GPU", []string{"gpu", "soc", "videocore"}},
	tabAlerts:   {"Alerts", []string{"alert", "alerts"}},
	tabKernel:   {"Kernel", []string{"kernel", "kmsg", "dmesg", "klog"}},
	tabServices: {"Services", []string{"services", "service", "svc", "systemd"}},
}

// jumpKey is the digit that selects t: 1–9 for the first nine tabs, 0 for
// the tenth.
func (t tab) jumpKey() string { return fmt.Sprint((int(t) + 1) % 10) }

// tabForKey maps a digit to the tab it jumps to.
func tabForKey(key string) (tab, bool) {
	for t := tab(0); t < numTabs; t++ {
		if t.jumpKey() == key {
			return t, true
		}
	}
	return 0, false
}

// tabFromName maps a config start_tab string to a tab index.
func tabFromName(s string) tab {
	for t, spec := range tabSpecs {
		for _, n := range spec.names {
			if s == n {
				return tab(t)
			}
		}
	}
	return tabCPU
}

// switchTab makes t the active tab.
func (m *Model) switchTab(t tab) tea.Cmd {
	m.activeTab = (t + numTabs) % numTabs
	return m.refreshOnEnterTab()
}

// refreshOnEnterTab rebuilds content that is only regenerated on demand, so
// arriving at a tab by cycling shows the same thing the numeric jump does.
func (m *Model) refreshOnEnterTab() tea.Cmd {
	switch m.activeTab {
	case tabAlerts:
		m.refreshAlerts()
	case tabKernel:
		if m.kernDirty {
			m.renderKernel()
		}
	case tabServices:
		if m.servicesStale() {
			return m.queueUser(fetchServices, fetchServicesCmd)
		}
	}
	return nil
}

// tabLabel is the header text for t, with any live badge.
func (m Model) tabLabel(t tab) string {
	switch t {
	case tabAlerts:
		return m.alertsTabLabel()
	case tabServices:
		return m.servicesTabLabel()
	}
	return t.jumpKey() + " " + tabSpecs[t].title
}

// viewTab draws the active tab's body.
func (m Model) viewTab() string {
	switch m.activeTab {
	case tabMem:
		return m.viewMem()
	case tabProc:
		return m.viewProcs()
	case tabDisk:
		return m.viewDisk()
	case tabNet:
		return m.viewNet()
	case tabPower:
		return m.viewPower()
	case tabGPU:
		return m.viewGPU()
	case tabAlerts:
		return m.viewAlerts()
	case tabKernel:
		return m.viewKernel()
	case tabServices:
		return m.viewServices()
	default:
		return m.viewCPU()
	}
}

const defaultFooterKeys = "Keys: tab/←/→ switch • 0-9 jump • z graph • ? help • space pause • w snapshot • ctrl+c quit"

// footerKeys is the key hint line for what is on screen.
func (m Model) footerKeys() string {
	if m.zoom != nil {
		return "Keys: ←/→ metric • z/esc close • space pause • w snapshot • ctrl+c quit"
	}
	switch m.activeTab {
	case tabNet:
		if !m.netSearching {
			return "Keys: j/k iface • f conn state • / search • ? help • w snapshot • ctrl+c quit"
		}
	case tabProc:
		if !m.procsSearching {
			return "Keys: ↑↓ select • enter details • s sort • t tree • k/K kill • / filter • ? help"
		}
	case tabCPU:
		return "Keys: g governor • z graph • tab/←/→ switch • ? help • space pause • w snapshot"
	case tabGPU:
		return "Keys: +/- brightness • tab/←/→ switch • ? help • w snapshot • ctrl+c quit"
	case tabAlerts:
		return "Keys: ↑↓ scroll • m mute • c clear log • ? help • w snapshot • ctrl+c quit"
	case tabKernel:
		if !m.kernSearching {
			return "Keys: ↑↓ scroll • l level • f category • / search • home/end • c clear • ? help"
		}
	case tabServices:
		switch {
		case m.svcStatus != nil:
			return "Keys: ↑↓ scroll • esc close • ctrl+c quit"
		case !m.svcSearching:
			return "Keys: ↑↓ select • enter status • S/X/R start/stop/restart • f filter • / search • ? help"
		}
	}
	return defaultFooterKeys
}

// renderHeader draws the title and the tab strip on one row. Ten tabs do not
// fit a uConsole's 120 columns with every nicety, so it gives things up in
// order until they do: first the size readout (a debug aid), then the padding
// around each tab, and only then whole tabs — windowed so the active one
// stays in view.
func (m Model) renderHeader() string {
	title := titleStyle.Render(fmt.Sprintf("ucmon %s", version))
	var status string
	if m.paused {
		status += " " + warnStyle.Render("⏸ PAUSED")
	}
	if badge := m.behindBadge(); badge != "" {
		status += " " + badge
	}
	size := ""
	if m.w >= 60 {
		size = " " + subtleStyle.Render(fmt.Sprintf("(%dx%d)", m.w, m.h))
	}

	padded, compact := make([]string, numTabs), make([]string, numTabs)
	for t := tab(0); t < numTabs; t++ {
		label, active := m.tabLabel(t), m.activeTab == t
		padded[t] = renderTab(label, active)
		compact[t] = renderTabCompact(label, active)
	}

	tabs, left := compact, title+status
	for _, try := range []struct {
		tabs []string
		left string
	}{
		{padded, title + size + status},
		{padded, title + status},
		{compact, title + status},
	} {
		if lipgloss.Width(try.left)+1+stripWidth(try.tabs) <= m.w {
			tabs, left = try.tabs, try.left
			break
		}
	}

	// Clamping here keeps rem non-negative; lipgloss would otherwise wrap an
	// over-wide header onto a second row and push the frame past m.h.
	left = clampToWidthOneLine(left, m.w)
	rem := max(0, m.w-lipgloss.Width(left))
	// One column short of rem, so a full strip never touches the title.
	right := joinTabsAround(tabs, int(m.activeTab), rem-1)

	line := clampToWidthOneLine(left+padTo(rem, right), m.w)
	return lipgloss.NewStyle().Width(m.w).Render(line)
}

// stripWidth is the width of tabs joined by single spaces.
func stripWidth(tabs []string) int {
	w := max(0, len(tabs)-1)
	for _, t := range tabs {
		w += lipgloss.Width(t)
	}
	return w
}

func renderTab(s string, active bool) string {
	if active {
		return selectedStyle.Padding(0, 1).Render(s)
	}
	return subtleStyle.Padding(0, 1).Render(s)
}

// renderTabCompact is renderTab without the padding, for a strip that would
// not otherwise fit.
func renderTabCompact(s string, active bool) string {
	if active {
		return selectedStyle.Render(s)
	}
	return subtleStyle.Render(s)
}

// joinTabsAround joins tabs within maxW like joinTabsWithinWidth, but when
// they do not all fit it drops tabs from the front until the active one is
// shown, marking the cut with "…": a header that ends in an ellipsis before
// the tab you are on says nothing about where you are.
func joinTabsAround(tabs []string, active, maxW int) string {
	if active <= 0 || active >= len(tabs) {
		return joinTabsWithinWidth(tabs, maxW)
	}
	ell := subtleStyle.Render("…")
	for start := 0; start <= active; start++ {
		prefix, prefixW := "", 0
		if start > 0 {
			prefix, prefixW = ell+" ", lipgloss.Width(ell)+1
		}
		width := prefixW
		for i := start; i <= active; i++ {
			if i > start {
				width++
			}
			width += lipgloss.Width(tabs[i])
		}
		if width <= maxW {
			return prefix + joinTabsWithinWidth(tabs[start:], maxW-prefixW)
		}
	}
	return joinTabsWithinWidth(tabs[active:], maxW)
}

func joinTabsWithinWidth(tabs []string, maxW int) string {
	if maxW <= 0 || len(tabs) == 0 {
		return ""
	}

	var out strings.Builder
	used := 0
	sep := " "

	for i, t := range tabs {
		tw := lipgloss.Width(t)
		addSep := i > 0
		sepW := 0
		if addSep {
			sepW = lipgloss.Width(sep)
		}

		if used+sepW+tw > maxW {
			ell := subtleStyle.Render("…")
			ellW := lipgloss.Width(ell)
			if used > 0 && used+sepW+ellW <= maxW {
				out.WriteString(sep)
				out.WriteString(ell)
			} else if used == 0 && ellW <= maxW {
				out.WriteString(ell)
			}
			break
		}

		if addSep {
			out.WriteString(sep)
			used += sepW
		}

		out.WriteString(t)
		used += tw
	}

	return out.String()
}
