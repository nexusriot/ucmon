package ui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/nexusriot/ucmon/internal/config"
	"github.com/nexusriot/ucmon/internal/probe"
)

// netState is the Network tab: interfaces and their throughput, the
// connection table, WiFi, the ping monitor and the modem.
type netState struct {
	netSampler   *probe.NetSampler
	netSnap      probe.NetSnapshot
	conns        []probe.ConnInfo
	connFilter   connState
	netVP        viewport.Model
	netHeader    string
	netText      string
	netSearch    textinput.Model
	netSearching bool
	netQuery     string
	rxHist       map[string][]float64
	txHist       map[string][]float64
	netIfaceName string // name of the selected interface ("" = none)
	iwLinks      map[string]probe.IWLink

	latSampler *probe.LatencySampler // nil when ping_enabled = false
	pings      []probe.PingResult
	rttHist    map[string][]float64 // ms, successful samples only
	lossWin    map[string][]bool    // rolling success window per target

	modem probe.ModemInfo
}

func newNetState(cfg config.Config) netState {
	var latSampler *probe.LatencySampler
	if cfg.PingEnabled {
		latSampler = probe.NewLatencySampler(cfg.PingTarget)
	}
	return netState{
		netSampler: probe.NewNetSampler(),
		latSampler: latSampler,
		netVP:      viewport.New(0, 0),
		netSearch:  newSearchInput("search connection / process"),
		rxHist:     map[string][]float64{},
		txHist:     map[string][]float64{},
		rttHist:    map[string][]float64{},
		lossWin:    map[string][]bool{},
		iwLinks:    map[string]probe.IWLink{},
	}
}

func (m *Model) applyNet(snap probe.NetSnapshot) {
	m.done(fetchNet)
	m.netSnap = snap
	m.netSnap.Ifaces = m.keepIfaces(m.netSnap.Ifaces)
	present := make(map[string]bool, len(m.netSnap.Ifaces))
	for _, ii := range m.netSnap.Ifaces {
		present[ii.Name] = true
		if !ii.IsUp {
			continue
		}
		m.rxHist[ii.Name] = append(m.rxHist[ii.Name], ii.RxBps)
		m.rxHist[ii.Name] = probe.ClampHistory(m.rxHist[ii.Name], m.histLen())
		m.txHist[ii.Name] = append(m.txHist[ii.Name], ii.TxBps)
		m.txHist[ii.Name] = probe.ClampHistory(m.txHist[ii.Name], m.histLen())
	}
	m.evictIfaceHistory(present)
	m.netVP.Height = m.calcNetVPHeight()
}

func (m *Model) applyConns(conns connMsg) {
	m.done(fetchConns)
	m.conns = conns
	m.netHeader = m.buildNetHeader()
	m.rerenderNet()
}

func (m *Model) applyLatency(pings latencyMsg) {
	m.done(fetchLatency)
	m.pings = pings
	for _, r := range pings {
		m.lossWin[r.Target] = append(m.lossWin[r.Target], r.OK)
		if n := len(m.lossWin[r.Target]); n > 50 {
			m.lossWin[r.Target] = m.lossWin[r.Target][n-50:]
		}
		if r.OK {
			ms := float64(r.RTT.Microseconds()) / 1000
			m.rttHist[r.Target] = append(m.rttHist[r.Target], ms)
			m.rttHist[r.Target] = probe.ClampHistory(m.rttHist[r.Target], m.histLen())
		}
	}
	m.netVP.Height = m.calcNetVPHeight()
}

// rerenderNet rebuilds the connection table into its viewport.
func (m *Model) rerenderNet() {
	m.netText = m.renderNetText()
	m.netVP.SetContent(hardClipLinesToWidth(m.netText, m.netVP.Width))
}

func (m *Model) netKey(key string) (tea.Cmd, bool) {
	switch key {
	case "j":
		m.moveIfaceSel(1)
	case "k":
		m.moveIfaceSel(-1)
	case "f":
		m.connFilter = (m.connFilter + 1) % numConnStates
		m.rerenderNet()
		m.netVP.GotoTop()
	case "/":
		openSearch(&m.netSearch, &m.netSearching, m.netQuery)
	case "ctrl+u":
		m.netQuery = ""
		m.netSearch.SetValue("")
		m.rerenderNet()
	default:
		return nil, false
	}
	return nil, true
}

func (m *Model) netSearchUpdate(msg tea.Msg) tea.Cmd {
	out, cmd := updateSearch(&m.netSearch, &m.netSearching, msg)
	if out == searchSubmitted {
		m.netQuery = submittedQuery(m.netSearch)
		m.rerenderNet()
		m.netVP.GotoTop()
	}
	return cmd
}

// connState filters the connection table by socket state.
type connState int

const (
	connAll connState = iota
	connListen
	connEstab
	numConnStates
)

func (c connState) String() string {
	switch c {
	case connListen:
		return "LISTEN"
	case connEstab:
		return "ESTABLISHED"
	default:
		return "ALL"
	}
}

func (c connState) match(status string) bool {
	switch c {
	case connListen:
		return status == "LISTEN"
	case connEstab:
		return status == "ESTABLISHED"
	default:
		return true
	}
}

// upIfaces returns only the active interfaces.
func (m Model) upIfaces() []probe.IfaceInfo {
	var out []probe.IfaceInfo
	for _, ii := range m.netSnap.Ifaces {
		if ii.IsUp {
			out = append(out, ii)
		}
	}
	return out
}

// moveIfaceSel steps the interface selection by delta, cycling through the up
// interfaces and back to "nothing selected". A selection whose interface has
// disappeared restarts from the end the caller is heading towards.
func (m *Model) moveIfaceSel(delta int) {
	up := m.upIfaces()
	if len(up) == 0 {
		m.netIfaceName = ""
		return
	}

	next := m.netIfaceIdx() + delta
	switch {
	case next >= len(up):
		m.netIfaceName = "" // stepped off the end: deselect
	case next == -1:
		m.netIfaceName = "" // stepped back off the start: deselect
	case next < -1:
		m.netIfaceName = up[len(up)-1].Name // wrap from "none" to the last
	default:
		m.netIfaceName = up[next].Name
	}
	m.netVP.Height = m.calcNetVPHeight()
}

// evictIfaceHistory drops the throughput history of interfaces that are no
// longer in the snapshot at all. Without it a host that churns interfaces —
// container veths, a reconnecting VPN, ppp — accumulates a history buffer per
// name that is never read again. Interfaces that are merely down keep theirs.
func (m *Model) evictIfaceHistory(present map[string]bool) {
	if len(present) == 0 {
		return // an empty snapshot is suspect; keep what we have
	}
	for name := range m.rxHist {
		if !present[name] {
			delete(m.rxHist, name)
			delete(m.txHist, name)
		}
	}
	for name := range m.txHist {
		if !present[name] {
			delete(m.txHist, name)
		}
	}
}

// netIfaceIdx is the position of the selected interface in the up list, or -1
// when nothing is selected or the selected interface has gone away. Selection
// is stored by name, so an interface going down no longer silently re-points
// it at whichever one shifted into that slot.
func (m Model) netIfaceIdx() int {
	if m.netIfaceName == "" {
		return -1
	}
	for i, ii := range m.upIfaces() {
		if ii.Name == m.netIfaceName {
			return i
		}
	}
	return -1
}

// netIfaceLines returns the number of lines the interface summary takes.
func (m Model) netIfaceLines() int {
	if m.netSnap.TakenAt.IsZero() {
		return 2 // "Interfaces … Collecting…" + blank
	}
	up := m.upIfaces()
	n := 2       // total traffic line + blank
	n += len(up) // one line per interface
	if sel := m.netIfaceIdx(); sel >= 0 {
		n += 2 // RX + TX sparklines for selected
		if up[sel].WiFi.Present {
			n++ // WiFi quality/signal detail line
			if _, ok := m.iwLinks[up[sel].Name]; ok {
				n++ // SSID / channel / bitrate line
			}
		}
	}
	n++ // blank line after
	return n
}

// modemLines returns the height of the modem block (0 when absent).
func (m Model) modemLines() int {
	if !m.modem.Present {
		return 0
	}
	return 2 // status line + blank
}

// latencyLines returns the height of the ping block (0 when disabled).
func (m Model) latencyLines() int {
	if m.latSampler == nil {
		return 0
	}
	n := len(m.pings)
	if n == 0 {
		n = 1 // "measuring…" placeholder
	}
	return n + 1 // + trailing blank
}

// netVPOverhead counts the lines viewNet draws around the connection
// viewport. bodyHeight already excludes the box border, so budgeting for it
// again here just left blank rows at the bottom of the Network tab.
func (m Model) netVPOverhead() int {
	const (
		connSummary = 1
		searchBlock = 2 // search line + blank
		tableHeader = 2 // column header + rule
	)
	return m.netIfaceLines() + m.modemLines() + m.latencyLines() + connSummary + searchBlock + tableHeader
}

func (m Model) calcNetVPHeight() int {
	return max(3, m.bodyHeight()-m.netVPOverhead())
}

// connPID renders a socket's owner. 0 means the owner could not be read
// (another user's socket without privileges): PID 0 is the kernel's idle
// task, so printing it would name the wrong process.
func connPID(pid int32) string {
	if pid <= 0 {
		return "-"
	}
	return strconv.Itoa(int(pid))
}

func (m Model) viewNet() string {
	w := m.boxWidth()

	var b strings.Builder

	if m.netSnap.TakenAt.IsZero() {
		b.WriteString(titleStyle.Render("Interfaces") + "  Collecting network data…\n\n")
	} else {
		up := m.upIfaces()
		chartW := min(25, w/4)

		var totalRx, totalTx float64
		for _, ii := range up {
			totalRx += ii.RxBps
			totalTx += ii.TxBps
		}
		b.WriteString(fmt.Sprintf("%s  RX: %s  TX: %s  (%d ifaces, j/k select)\n\n",
			titleStyle.Render("Interfaces"),
			okStyle.Render(probe.HumanBytesPerSec(totalRx)),
			okStyle.Render(probe.HumanBytesPerSec(totalTx)),
			len(up),
		))

		// Compact interface list: one line each, selected gets expanded
		selIdx := m.netIfaceIdx()
		for i, ii := range up {
			selected := i == selIdx
			marker := "  "
			nameStyle := subtleStyle
			if selected {
				marker = "▸ "
				nameStyle = okStyle
			}

			// Highlight interfaces with active traffic
			rxS := probe.HumanBytesPerSec(ii.RxBps)
			txS := probe.HumanBytesPerSec(ii.TxBps)
			rateStyle := subtleStyle
			if ii.RxBps > 0 || ii.TxBps > 0 {
				rateStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
			}

			addr := ""
			if len(ii.Addrs) > 0 {
				addr = trunc(ii.Addrs[0], 22)
			}

			wifi := ""
			if ii.WiFi.Present {
				wifi = "  " + wifiSummary(ii.WiFi)
			}
			if tag := ifaceErrTag(ii); tag != "" {
				wifi += "  " + tag
			}

			b.WriteString(fmt.Sprintf("%s%s  %s  %s  %s%s\n",
				marker,
				nameStyle.Render(padRight(ii.Name, 16)),
				subtleStyle.Render(padRight(addr, 22)),
				rateStyle.Render(fmt.Sprintf("RX:%-10s", rxS)),
				rateStyle.Render(fmt.Sprintf("TX:%-10s", txS)),
				wifi,
			))

			if selected {
				rxSpark := Spark(m.rxHist[ii.Name], chartW)
				txSpark := Spark(m.txHist[ii.Name], chartW)
				b.WriteString(fmt.Sprintf("    RX: %-12s %s\n", rxS, rxSpark))
				b.WriteString(fmt.Sprintf("    TX: %-12s %s\n", txS, txSpark))
				if ii.WiFi.Present {
					w := ii.WiFi
					col := wifiColor(w)
					wStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(col))
					b.WriteString("    " + subtleStyle.Render("WiFi: ") +
						wStyle.Render(fmt.Sprintf("%.0f%% quality", w.QualityPct)) + "  " +
						wStyle.Render(fmt.Sprintf("%.0f dBm", w.SignalDBm)) + "  " +
						RenderBar(w.QualityPct, min(20, chartW), col) + "\n")
					if link, ok := m.iwLinks[ii.Name]; ok {
						var det []string
						if link.SSID != "" {
							det = append(det, "SSID "+link.SSID)
						}
						if link.Channel > 0 {
							det = append(det, fmt.Sprintf("ch %d (%d MHz)", link.Channel, link.FreqMHz))
						}
						if link.TxMbps > 0 {
							det = append(det, fmt.Sprintf("tx %.0f Mbit/s", link.TxMbps))
						}
						if link.RxMbps > 0 {
							det = append(det, fmt.Sprintf("rx %.0f Mbit/s", link.RxMbps))
						}
						if len(det) == 0 {
							det = append(det, "associated")
						}
						b.WriteString("    " + subtleStyle.Render(strings.Join(det, "  •  ")) + "\n")
					}
				}
			}
		}
		b.WriteString("\n")
	}

	if m.modem.Present {
		b.WriteString(modemLine(m.modem) + "\n\n")
	}

	if m.latSampler != nil {
		b.WriteString(m.renderLatency())
	}

	b.WriteString(m.connSummaryLine() + "\n")

	searchLine := subtleStyle.Render("Press / to search connections")
	if m.netQuery != "" {
		searchLine = subtleStyle.Render("Filter: ") + titleStyle.Render(m.netQuery) + subtleStyle.Render("  (/ change, ctrl+u clear)")
	}
	if m.netSearching {
		searchLine = m.netSearch.View()
	}

	b.WriteString(searchLine + "\n\n")
	b.WriteString(m.netHeader + "\n")
	b.WriteString(m.netVP.View())

	return m.box(b.String())
}

// renderLatency renders the ping block: one line per target plus a trailing
// blank, matching latencyLines().
func (m Model) renderLatency() string {
	var b strings.Builder
	if len(m.pings) == 0 {
		b.WriteString(subtleStyle.Render("Ping: measuring…") + "\n\n")
		return b.String()
	}
	for _, r := range m.pings {
		label := r.Target
		if r.Target == "gateway" && r.Addr != "" {
			label = fmt.Sprintf("gateway %s", r.Addr)
		}

		var rttS string
		if r.OK {
			ms := float64(r.RTT.Microseconds()) / 1000
			col := "42"
			switch {
			case ms >= 200:
				col = "196"
			case ms >= 80:
				col = "214"
			case ms >= 30:
				col = "226"
			}
			rttS = lipgloss.NewStyle().Foreground(lipgloss.Color(col)).
				Render(fmt.Sprintf("%6.1f ms", ms))
		} else {
			rttS = errStyle.Render("  lost  ")
		}

		lossS := ""
		if win := m.lossWin[r.Target]; len(win) > 0 {
			loss := lossPct(win)
			col := "42"
			switch {
			case loss >= 20:
				col = "196"
			case loss > 0:
				col = "214"
			}
			lossS = lipgloss.NewStyle().Foreground(lipgloss.Color(col)).
				Render(fmt.Sprintf("loss %.0f%%", loss)) +
				subtleStyle.Render(fmt.Sprintf("/%d", len(win)))
		}

		spark := Spark(m.rttHist[r.Target], 20)
		b.WriteString(fmt.Sprintf("%s %s  %s  %s %s  %s\n",
			titleStyle.Render("Ping"),
			subtleStyle.Render(padRight(trunc(label, 28), 28)),
			rttS,
			spark,
			lossS,
			subtleStyle.Render("("+r.Method+")"),
		))
	}
	b.WriteString("\n")
	return b.String()
}

// connSummaryLine renders connection counts and the active state filter.
func (m Model) connSummaryLine() string {
	listen, estab, other := 0, 0, 0
	for _, c := range m.conns {
		switch c.Status {
		case "LISTEN":
			listen++
		case "ESTABLISHED":
			estab++
		default:
			other++
		}
	}
	line := titleStyle.Render("Connections") + "  " +
		subtleStyle.Render(fmt.Sprintf("%d total • %d listen • %d estab • %d other",
			len(m.conns), listen, estab, other))
	if m.connFilter != connAll {
		line += "  " + warnStyle.Render("state: "+m.connFilter.String()) + subtleStyle.Render(" (f cycles)")
	} else {
		line += subtleStyle.Render("  (f filters state)")
	}
	return line
}

// netCols computes the connection-table column widths for the current
// viewport; the header and the rows must agree on them.
func (m Model) netCols() (w, colProto, colLocal, colRemote, colStatus, colPID int) {
	w = m.netVP.Width
	if w <= 0 {
		w = 120
	}
	colProto = 4
	colLocal = min(28, max(16, w/4))
	colRemote = colLocal
	colStatus = 12
	colPID = 7
	return w, colProto, colLocal, colRemote, colStatus, colPID
}

func (m Model) buildNetHeader() string {
	w, colProto, colLocal, colRemote, colStatus, colPID := m.netCols()

	h := fmt.Sprintf("%s  %s  %s  %s  %s  %s",
		padRight("PR", colProto),
		padRight("LOCAL", colLocal),
		padRight("REMOTE", colRemote),
		padRight("STATUS", colStatus),
		padRight("PID", colPID),
		"PROCESS",
	)
	sep := rule(min(w, colProto+colLocal+colRemote+colStatus+colPID+20))
	return h + "\n" + sep
}

func (m Model) renderNetText() string {
	var b strings.Builder

	w, colProto, colLocal, colRemote, colStatus, colPID := m.netCols()

	if len(m.conns) == 0 {
		b.WriteString("No data (yet)…\n")
		return b.String()
	}

	q := m.netQuery
	shown := 0
	for _, c := range m.conns {
		if !m.connFilter.match(c.Status) {
			continue
		}

		proc := c.Process
		if proc == "" {
			proc = "-"
		}

		if q != "" && !(containsFold(c.LocalAddr, q) || containsFold(c.RemoteAddr, q) ||
			containsFold(proc, q) || containsFold(c.Status, q) || containsFold(c.Proto, q)) {
			continue
		}
		shown++

		rest := max(5, w-(colProto+colLocal+colRemote+colStatus+colPID+12))
		procS := trunc(proc, rest)

		localS := padRight(trunc(c.LocalAddr, colLocal), colLocal)
		remoteS := padRight(trunc(c.RemoteAddr, colRemote), colRemote)

		localS = highlightFold(localS, q)
		remoteS = highlightFold(remoteS, q)
		procS = highlightFold(procS, q)

		b.WriteString(fmt.Sprintf("%s  %s  %s  %s  %s  %s\n",
			padRight(c.Proto, colProto),
			localS,
			remoteS,
			padRight(c.Status, colStatus),
			padRight(connPID(c.PID), colPID),
			procS,
		))
	}

	if shown == 0 {
		b.WriteString(subtleStyle.Render("No connections match the filter.") + "\n")
	}

	return b.String()
}

// wifiColor picks a color for a wireless link by quality/signal strength.
func wifiColor(w probe.WiFiInfo) string {
	switch {
	case w.QualityPct >= 66 || w.SignalDBm >= -55:
		return "42" // green: strong
	case w.QualityPct >= 33 || w.SignalDBm >= -70:
		return "214" // orange: fair
	default:
		return "196" // red: weak
	}
}

// wifiSummary renders a compact, colored "WiFi 72% -48dBm" tag for a list row.
func wifiSummary(w probe.WiFiInfo) string {
	col := wifiColor(w)
	style := lipgloss.NewStyle().Foreground(lipgloss.Color(col))
	return style.Render(fmt.Sprintf("WiFi %.0f%% %.0fdBm", w.QualityPct, w.SignalDBm))
}

// ifaceErrTag renders a compact, coloured error/drop tag for an interface
// row, or "" when the link is clean.
func ifaceErrTag(ii probe.IfaceInfo) string {
	total := ii.BadFramesTotal()
	if total == 0 {
		return ""
	}
	rate := ii.BadFrames()
	style := subtleStyle
	switch {
	case rate >= 1:
		style = errStyle // actively dropping frames right now
	case rate > 0:
		style = warnStyle
	}
	if rate > 0 {
		return style.Render(fmt.Sprintf("err/drop %d (+%.0f/s)", total, rate))
	}
	return style.Render(fmt.Sprintf("err/drop %d", total))
}

// modemLine renders the WWAN modem status for the Network tab.
func modemLine(mi probe.ModemInfo) string {
	state := errStyle.Render(mi.State)
	if mi.Registered() {
		state = okStyle.Render(mi.State)
	}

	var det []string
	if mi.Operator != "" {
		det = append(det, mi.Operator)
	}
	if mi.AccessTech != "" {
		det = append(det, strings.ToUpper(mi.AccessTech))
	}
	if mi.SignalPct >= 0 {
		det = append(det, fmt.Sprintf("%d%%", mi.SignalPct))
	}
	if mi.HasRSSI {
		det = append(det, fmt.Sprintf("%.0f dBm", mi.RSSIdBm))
	}
	if mi.FailedReason != "" {
		det = append(det, "reason: "+mi.FailedReason)
	}

	line := titleStyle.Render("Modem") + "  " + state
	if len(det) > 0 {
		line += "  " + subtleStyle.Render(strings.Join(det, "  •  "))
	}
	return line
}
