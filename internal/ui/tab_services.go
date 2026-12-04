package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/nexusriot/ucmon/internal/probe"
)

// svcBackgroundEvery is how many slow rounds pass between service polls while
// another tab is in front: often enough for the failed-unit alert, rarely
// enough that a fork of systemctl is not part of every slow tick.
const svcBackgroundEvery = 6

// svcState is the Services tab: systemd units, a cursor, filters, the
// start/stop/restart confirmation and the status overlay.
type svcState struct {
	svcSnap      probe.ServicesSnapshot
	svcView      []probe.ServiceUnit // filtered (the cursor indexes this)
	svcVP        viewport.Model
	svcSel       int
	svcFilter    svcFilter
	svcSearch    textinput.Model
	svcSearching bool
	svcQuery     string
	svcPrompt    *svcPrompt // non-nil while confirming an action
	svcBusy      string     // the unit an action is running on
	svcNotice    notice
	svcStatus    *svcStatusView // non-nil while the status overlay is open
}

func newSvcState() svcState {
	return svcState{
		svcVP:     viewport.New(0, 0),
		svcSearch: newSearchInput("search unit / description"),
	}
}

// svcPrompt is a pending y/N confirmation.
type svcPrompt struct {
	verb, unit string
}

// svcStatusView is the `systemctl status` overlay.
type svcStatusView struct {
	unit    string
	vp      viewport.Model
	loading bool
}

// svcFilter narrows the list by state.
type svcFilter int

const (
	svcAll svcFilter = iota
	svcFailed
	svcRunning
	svcInactive
	numSvcFilters
)

func (f svcFilter) String() string {
	switch f {
	case svcFailed:
		return "failed"
	case svcRunning:
		return "active"
	case svcInactive:
		return "inactive"
	}
	return "all"
}

func (f svcFilter) match(u probe.ServiceUnit) bool {
	switch f {
	case svcFailed:
		return u.Failed()
	case svcRunning:
		return u.Active == "active" || u.Active == "activating" || u.Active == "reloading"
	case svcInactive:
		return u.Active == "inactive" || u.Active == "deactivating"
	}
	return true
}

type servicesMsg probe.ServicesSnapshot

type svcActionMsg struct {
	verb, unit string
	err        error
}

type svcStatusMsg struct {
	unit, text string
	err        error
}

func fetchServicesCmd() tea.Cmd {
	return func() tea.Msg { return servicesMsg(probe.ListServices()) }
}

// servicesDue reports whether this tick should poll systemd: every slow round
// while the tab is in front, every svcBackgroundEvery rounds otherwise.
func (m Model) servicesDue() bool {
	if !m.cfg.ServicesEnabled || m.tickCount%m.slowEvery != 0 {
		return false
	}
	if m.activeTab == tabServices {
		return true
	}
	return (m.tickCount/m.slowEvery)%svcBackgroundEvery == 0
}

// servicesStale reports whether the list is older than a slow round, so
// arriving at the tab fetches instead of showing a minutes-old background
// poll.
func (m Model) servicesStale() bool {
	return m.cfg.ServicesEnabled && time.Since(m.svcSnap.TakenAt) > m.cfg.SlowInterval
}

func (m *Model) applyServices(snap probe.ServicesSnapshot) {
	m.done(fetchServices)
	m.svcSnap = snap
	m.refreshServicesFollow()
}

// refreshServicesFollow refilters the list, keeping the cursor on the unit it
// was on.
func (m *Model) refreshServicesFollow() {
	sel, had := m.selectedService()
	m.svcView = m.svcView[:0]
	for _, u := range m.svcSnap.Units {
		if !m.svcFilter.match(u) {
			continue
		}
		if q := strings.ToLower(m.svcQuery); q != "" &&
			!strings.Contains(strings.ToLower(u.Name), q) &&
			!strings.Contains(strings.ToLower(u.Description), q) {
			continue
		}
		m.svcView = append(m.svcView, u)
	}
	if had {
		for i, u := range m.svcView {
			if u.Name == sel.Name {
				m.svcSel = i
				break
			}
		}
	}
	m.svcSel = max(0, min(m.svcSel, len(m.svcView)-1))
	m.renderServices()
}

func (m Model) selectedService() (probe.ServiceUnit, bool) {
	if m.svcSel < 0 || m.svcSel >= len(m.svcView) {
		return probe.ServiceUnit{}, false
	}
	return m.svcView[m.svcSel], true
}

// svcCols are the widths of the unit, active and sub columns; the
// description takes the rest.
func (m Model) svcCols() (unit, active, sub int) {
	w := max(40, m.svcVP.Width)
	unit = min(40, max(16, w/3))
	return unit, 10, 12
}

func (m Model) svcHeader() string {
	cu, ca, cs := m.svcCols()
	return subtleStyle.Render("  " + padRight("UNIT", cu) + "  " + padRight("ACTIVE", ca) + "  " + padRight("SUB", cs) + "  DESCRIPTION")
}

func (m *Model) renderServices() {
	w := max(10, m.svcVP.Width)
	cu, ca, cs := m.svcCols()
	var b strings.Builder
	switch {
	case !m.svcSnap.Available:
		// viewServices says why; the viewport stays empty.
	case len(m.svcView) == 0:
		b.WriteString(subtleStyle.Render("No services match the filter.") + "\n")
	}
	for i, u := range m.svcView {
		marker := "  "
		if i == m.svcSel {
			marker = "▸ "
		}
		name := strings.TrimSuffix(u.Name, ".service")
		if u.Name == m.svcBusy {
			name = "⟳ " + name
		}
		row := marker + padRight(trunc(name, cu), cu) + "  " +
			padRight(trunc(u.Active, ca), ca) + "  " +
			padRight(trunc(u.Sub, cs), cs) + "  " + u.Description
		row = clampToWidthOneLine(row, w)
		switch {
		case i == m.svcSel:
			row = selectedStyle.Render(row)
		case u.Failed():
			row = errStyle.Render(row)
		case u.Active == "activating" || u.Active == "deactivating" || u.Active == "reloading":
			row = warnStyle.Render(row)
		case u.Active != "active":
			row = subtleStyle.Render(row)
		case m.svcQuery != "":
			row = highlightFold(row, m.svcQuery)
		}
		b.WriteString(row + "\n")
	}
	m.svcVP.SetContent(strings.TrimSuffix(b.String(), "\n"))
	m.ensureSvcVisible()
}

func (m *Model) ensureSvcVisible() {
	h := m.svcVP.Height
	if h <= 0 {
		return
	}
	if m.svcSel < m.svcVP.YOffset {
		m.svcVP.SetYOffset(m.svcSel)
	} else if m.svcSel >= m.svcVP.YOffset+h {
		m.svcVP.SetYOffset(m.svcSel - h + 1)
	}
}

// svcVPHeight leaves room for the title, status, blank, header and rule.
func (m Model) svcVPHeight() int { return max(1, m.bodyHeight()-5) }

// servicesTabLabel flags failed units in the tab header.
func (m Model) servicesTabLabel() string {
	label := tabServices.jumpKey() + " " + tabSpecs[tabServices].title
	if n := m.svcSnap.Failed(); n > 0 {
		label += fmt.Sprintf("(%d!)", n)
	}
	return label
}

func (m Model) viewServices() string {
	if m.svcStatus != nil {
		return m.viewSvcStatus()
	}
	title := titleStyle.Render("Services")
	if !m.cfg.ServicesEnabled {
		return m.box(title + "\n\n" + subtleStyle.Render("Service listing is disabled (services_enabled = false in config.toml)."))
	}
	if m.svcSnap.TakenAt.IsZero() {
		return m.box(title + "\n\n" + subtleStyle.Render("Collecting…"))
	}
	if !m.svcSnap.Available {
		return m.box(title + "\n\n" + warnStyle.Render("No service list: "+m.svcSnap.Reason))
	}

	active, failed := 0, m.svcSnap.Failed()
	for _, u := range m.svcSnap.Units {
		if u.Active == "active" {
			active++
		}
	}
	counts := subtleStyle.Render(fmt.Sprintf("%d units  %d active", len(m.svcSnap.Units), active))
	if failed > 0 {
		counts += "  " + errStyle.Render(fmt.Sprintf("%d failed", failed))
	}
	title += "  " + counts

	var status string
	switch {
	case m.svcPrompt != nil:
		status = warnStyle.Render(fmt.Sprintf("%s %s? y/N", m.svcPrompt.verb, m.svcPrompt.unit))
	case m.svcSearching:
		status = m.svcSearch.View()
	case m.svcNotice.get() != "":
		status = m.svcNotice.get()
	default:
		status = subtleStyle.Render("filter: " + m.svcFilter.String())
		if m.svcQuery != "" {
			status += subtleStyle.Render("  search: ") + m.svcQuery
		}
	}

	rule := subtleStyle.Render(strings.Repeat("─", max(1, m.svcVP.Width)))
	return m.box(title + "\n" + status + "\n\n" + m.svcHeader() + "\n" + rule + "\n" + m.svcVP.View())
}

func (m Model) viewSvcStatus() string {
	s := m.svcStatus
	title := titleStyle.Render("systemctl status "+s.unit) + "  " + subtleStyle.Render("esc close • ↑↓ scroll")
	body := s.vp.View()
	if s.loading {
		body = subtleStyle.Render("loading…")
	}
	return m.box(title + "\n\n" + body)
}

// svcKey is the Services tab's key map.
func (m *Model) svcKey(key string) (tea.Cmd, bool) {
	switch key {
	case "up":
		m.svcSel = max(0, m.svcSel-1)
	case "down":
		m.svcSel = max(0, min(m.svcSel+1, len(m.svcView)-1))
	case "pgup":
		m.svcSel = max(0, m.svcSel-max(1, m.svcVP.Height))
	case "pgdown":
		m.svcSel = max(0, min(m.svcSel+max(1, m.svcVP.Height), len(m.svcView)-1))
	case "home":
		m.svcSel = 0
	case "end":
		m.svcSel = max(0, len(m.svcView)-1)
	case "f":
		m.svcFilter = (m.svcFilter + 1) % numSvcFilters
		m.svcSel = 0
		m.refreshServicesFollow()
		m.svcVP.GotoTop()
		return nil, true
	case "/":
		openSearch(&m.svcSearch, &m.svcSearching, m.svcQuery)
		return nil, true
	case "ctrl+u":
		m.svcQuery = ""
		m.svcSearch.SetValue("")
		m.svcSel = 0
		m.refreshServicesFollow()
		return nil, true
	case "S", "X", "R":
		u, ok := m.selectedService()
		if !ok {
			return nil, true
		}
		if m.svcBusy != "" {
			m.svcNotice.set(warnStyle.Render("waiting for " + m.svcBusy))
			return nil, true
		}
		verb := map[string]string{"S": "start", "X": "stop", "R": "restart"}[key]
		m.svcPrompt = &svcPrompt{verb: verb, unit: u.Name}
		return nil, true
	case "enter":
		u, ok := m.selectedService()
		if !ok {
			return nil, true
		}
		vp := viewport.New(max(10, m.boxWidth()-2), max(1, m.bodyHeight()-2))
		m.svcStatus = &svcStatusView{unit: u.Name, vp: vp, loading: true}
		unit := u.Name
		return func() tea.Msg {
			text, err := probe.ServiceStatus(unit)
			return svcStatusMsg{unit: unit, text: text, err: err}
		}, true
	default:
		return nil, false
	}
	m.renderServices()
	return nil, true
}

// confirmSvc answers the pending y/N prompt.
func (m *Model) confirmSvc(key string) tea.Cmd {
	p := *m.svcPrompt
	m.svcPrompt = nil
	switch key {
	case "y", "Y", "enter":
	default:
		return nil
	}
	m.svcBusy = p.unit
	gerund := map[string]string{"start": "starting", "stop": "stopping", "restart": "restarting"}[p.verb]
	m.svcNotice.set(subtleStyle.Render(fmt.Sprintf("%s %s…", gerund, p.unit)))
	m.renderServices()
	return func() tea.Msg {
		return svcActionMsg{verb: p.verb, unit: p.unit, err: probe.ServiceAction(p.verb, p.unit)}
	}
}

func (m *Model) applySvcAction(msg svcActionMsg) tea.Cmd {
	m.svcBusy = ""
	if msg.err != nil {
		m.svcNotice.set(errStyle.Render(fmt.Sprintf("%s %s failed: %v", msg.verb, msg.unit, msg.err)))
	} else {
		m.svcNotice.set(okStyle.Render(fmt.Sprintf("%s %s: done", msg.verb, msg.unit)))
	}
	m.renderServices()
	return m.queueUser(fetchServices, fetchServicesCmd)
}

func (m *Model) applySvcStatus(msg svcStatusMsg) {
	if m.svcStatus == nil || m.svcStatus.unit != msg.unit {
		return
	}
	m.svcStatus.loading = false
	text := msg.text
	if msg.err != nil && text == "" {
		text = errStyle.Render(msg.err.Error())
	}
	m.svcStatus.vp.SetContent(hardClipLinesToWidth(text, m.svcStatus.vp.Width))
}

// svcStatusKey is the key map of the status overlay.
func (m *Model) svcStatusKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "ctrl+c":
		return tea.Quit
	case "esc", "q", "enter":
		m.svcStatus = nil
		return nil
	}
	var cmd tea.Cmd
	m.svcStatus.vp, cmd = m.svcStatus.vp.Update(msg)
	return cmd
}

func (m *Model) svcSearchUpdate(msg tea.Msg) tea.Cmd {
	out, cmd := updateSearch(&m.svcSearch, &m.svcSearching, msg)
	if out == searchSubmitted {
		m.svcQuery = submittedQuery(m.svcSearch)
		m.svcSel = 0
		m.refreshServicesFollow()
		m.svcVP.GotoTop()
	}
	return cmd
}

// serviceConds raises a warning per failed unit. The list is only as fresh
// as the last poll, which is the point of polling in the background.
func (m Model) serviceConds(conds map[string]alertCond) {
	if !m.cfg.ServicesEnabled {
		return
	}
	for _, u := range m.svcSnap.Units {
		if u.Failed() {
			conds["svc:"+u.Name] = alertCond{sevWarn, fmt.Sprintf("service %s failed (%s)", u.Name, u.Sub)}
		}
	}
}
