package ui

import (
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// handleKey routes one key press. Whatever is in front owns the keyboard, in
// this order: a pending confirmation, the help overlay, the zoomed graph, the
// process detail, a focused search box. Only then do the global keys apply,
// then the active tab's own, and finally the tab's viewport (scrolling).
func (m *Model) handleKey(msg tea.KeyMsg) tea.Cmd {
	key := msg.String()

	// A pending confirmation captures all keys.
	if m.activeTab == tabProc && m.procsKill != nil {
		return m.confirmKill(key)
	}
	if m.activeTab == tabServices && m.svcPrompt != nil {
		return m.confirmSvc(key)
	}

	// The help overlay swallows keys until it is closed.
	if m.showHelp {
		switch key {
		case "ctrl+c":
			return tea.Quit
		case "?", "esc", "q", "enter":
			m.showHelp = false
		}
		return nil
	}

	// The zoom overlay owns its keys while open.
	if m.zoom != nil {
		return m.zoomKey(key)
	}

	// The process-detail overlay has its own key map.
	if m.detail != nil && m.activeTab == tabProc && !m.procsSearching {
		return m.updateProcDetail(key)
	}
	if m.svcStatus != nil && m.activeTab == tabServices {
		return m.svcStatusKey(msg)
	}

	// A focused search box owns every key but ctrl+c: the global map would
	// otherwise steal the digits, arrows, tab and "/" that belong in the text
	// input.
	if m.searching() {
		if key == "ctrl+c" {
			return tea.Quit
		}
		return m.routeToTab(msg)
	}

	if cmd, ok := m.globalKey(key); ok {
		return cmd
	}
	if cmd, ok := m.tabKey(key); ok {
		return cmd
	}
	return m.routeToTab(msg)
}

// globalKey handles the keys that mean the same thing on every tab.
func (m *Model) globalKey(key string) (tea.Cmd, bool) {
	switch key {
	case "ctrl+c":
		return tea.Quit, true
	case "?":
		m.showHelp = true
	case " ":
		m.togglePause()
	case "z":
		m.toggleZoom()
	case "Z":
		m.peaks = newSessionPeaks()
		m.trends.reset()
		m.peaksReset = time.Now()
		m.setNotice(okStyle.Render("session peaks reset"))
	case "tab", "right":
		return m.switchTab(m.activeTab + 1), true
	case "shift+tab", "left":
		return m.switchTab(m.activeTab - 1), true
	case "w":
		m.writeSnapshot()
	default:
		t, ok := tabForKey(key)
		if !ok {
			return nil, false
		}
		return m.switchTab(t), true
	}
	return nil, true
}

// tabKey hands a key to the active tab. ok is false when the tab has no use
// for it, so it can still scroll the tab's viewport.
func (m *Model) tabKey(key string) (tea.Cmd, bool) {
	switch m.activeTab {
	case tabCPU:
		return m.cpuKey(key)
	case tabProc:
		return m.procKey(key)
	case tabNet:
		return m.netKey(key)
	case tabGPU:
		return m.gpuKey(key)
	case tabAlerts:
		return m.alertsKey(key)
	case tabKernel:
		return m.kernelKey(key)
	case tabServices:
		return m.svcKey(key)
	}
	return nil, false
}

func (m *Model) togglePause() {
	m.paused = !m.paused
	if m.paused {
		m.setNotice(warnStyle.Render("sampling paused (space to resume)"))
	} else {
		m.setNotice(okStyle.Render("sampling resumed"))
	}
}

// zoomKey is the key map of the full-screen graph.
func (m *Model) zoomKey(key string) tea.Cmd {
	switch key {
	case "ctrl+c":
		return tea.Quit
	case "z", "esc", "q", "enter":
		m.zoom = nil
	case "right", "down", "j", "tab":
		m.cycleZoom(1)
	case "left", "up", "k", "shift+tab":
		m.cycleZoom(-1)
	case " ":
		m.paused = !m.paused
	case "w":
		m.writeSnapshot()
	}
	return nil
}

// searching reports whether the active tab's search box has focus.
func (m Model) searching() bool {
	switch m.activeTab {
	case tabProc:
		return m.procsSearching
	case tabNet:
		return m.netSearching
	case tabKernel:
		return m.kernSearching
	case tabServices:
		return m.svcSearching
	}
	return false
}

// routeToTab gives a message nobody else claimed to the active tab: its
// focused search box if there is one, otherwise its scrolling viewport.
func (m *Model) routeToTab(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	switch m.activeTab {
	case tabProc:
		if m.procsSearching {
			return m.procSearchUpdate(msg)
		}
		// Only non-key messages (mouse wheel) reach the viewport — the
		// cursor keys own navigation, and the viewport's own j/d/u/b/f
		// bindings would scroll away from the cursor only for
		// ensureProcVisible to snap it back on the next refresh.
		if _, isKey := msg.(tea.KeyMsg); isKey {
			return nil
		}
		m.procsVP, cmd = m.procsVP.Update(msg)
	case tabNet:
		if m.netSearching {
			return m.netSearchUpdate(msg)
		}
		m.netVP, cmd = m.netVP.Update(msg)
	case tabAlerts:
		m.alertsVP, cmd = m.alertsVP.Update(msg)
	case tabKernel:
		if m.kernSearching {
			return m.kernelSearchUpdate(msg)
		}
		return m.kernelScroll(msg)
	case tabServices:
		if m.svcSearching {
			return m.svcSearchUpdate(msg)
		}
		if m.svcStatus != nil {
			m.svcStatus.vp, cmd = m.svcStatus.vp.Update(msg)
			return cmd
		}
		// Like the process list: the cursor keys own navigation, so
		// only the mouse wheel scrolls the viewport.
		if _, isKey := msg.(tea.KeyMsg); isKey {
			return nil
		}
		m.svcVP, cmd = m.svcVP.Update(msg)
	}
	return cmd
}

// searchOutcome is what a key did to a search box.
type searchOutcome int

const (
	searchTyping    searchOutcome = iota // still editing
	searchSubmitted                      // enter: the query is the box's value
	searchCancelled                      // esc: the query is unchanged
)

// updateSearch feeds msg to a focused search box. On enter or esc the box
// loses focus and *active drops; the caller applies the outcome.
func updateSearch(in *textinput.Model, active *bool, msg tea.Msg) (searchOutcome, tea.Cmd) {
	var cmd tea.Cmd
	*in, cmd = in.Update(msg)
	km, ok := msg.(tea.KeyMsg)
	if !ok {
		return searchTyping, cmd
	}
	switch km.String() {
	case "enter":
		*active = false
		in.Blur()
		return searchSubmitted, nil
	case "esc":
		*active = false
		in.Blur()
		return searchCancelled, nil
	case "ctrl+u":
		in.SetValue("")
	}
	return searchTyping, cmd
}

// openSearch focuses a search box, seeded with the current query.
func openSearch(in *textinput.Model, active *bool, query string) {
	*active = true
	in.Focus()
	in.SetValue(query)
}

// newSearchInput builds a tab's search box.
func newSearchInput(placeholder string) textinput.Model {
	in := textinput.New()
	in.Placeholder = placeholder
	in.Prompt = "/ "
	in.CharLimit = 64
	return in
}

// submittedQuery is the trimmed value of a submitted search box.
func submittedQuery(in textinput.Model) string { return strings.TrimSpace(in.Value()) }
