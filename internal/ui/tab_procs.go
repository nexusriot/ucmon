package ui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/nexusriot/ucmon/internal/probe"
)

// procState is the Processes tab: the process list, its cursor, search,
// sort and tree modes, the kill confirmation and the detail overlay.
type procState struct {
	procSampler    *probe.ProcSampler
	detail         *procDetailState // non-nil while the detail overlay is open
	procs          []probe.ProcInfo
	procsView      []probe.ProcInfo // filtered + sorted + capped (cursor maps to this)
	procsVP        viewport.Model
	procsHeader    string
	procsSearch    textinput.Model
	procsSearching bool
	procsQuery     string
	procsSort      procSort
	procsTree      bool        // true = render as a process tree
	procsPrefix    []string    // tree-branch prefix per procsView row (tree mode)
	procsSel       int         // cursor index into procsView
	procsKill      *killPrompt // non-nil while confirming a kill
	procsNotice    notice      // transient status (e.g. "sent SIGTERM …")
}

func newProcState() procState {
	return procState{
		procSampler: probe.NewProcSampler(),
		procsVP:     viewport.New(0, 0),
		procsSearch: newSearchInput("search process name / pid"),
	}
}

func (m *Model) applyProcs(msg procMsg) {
	m.done(fetchProcs)
	if msg.err != nil {
		m.err = msg.err
		return
	}
	m.procs = msg.procs
	m.refreshProcsFollow()
}

// procKey is the Processes tab's key map (outside the detail overlay).
func (m *Model) procKey(key string) (tea.Cmd, bool) {
	switch key {
	case "up":
		if m.procsSel > 0 {
			m.procsSel--
		}
		m.rerenderProcs()
	case "down":
		if m.procsSel < len(m.procsView)-1 {
			m.procsSel++
		}
		m.rerenderProcs()
	case "pgup":
		m.procsSel = max(0, m.procsSel-max(1, m.procsVP.Height))
		m.rerenderProcs()
	case "pgdown":
		m.procsSel = min(m.procsSel+max(1, m.procsVP.Height), max(0, len(m.procsView)-1))
		m.rerenderProcs()
	case "home":
		m.procsSel = 0
		m.rerenderProcs()
	case "end":
		m.procsSel = max(0, len(m.procsView)-1)
		m.rerenderProcs()
	case "s":
		m.procsSort = (m.procsSort + 1) % numProcSorts
		m.resetProcsView()
	case "t":
		m.procsTree = !m.procsTree
		m.resetProcsView()
	case "k", "K":
		if p, ok := m.selectedProc(); ok {
			m.procsKill = &killPrompt{pid: p.PID, start: p.StartTime, name: p.Name, hard: key == "K"}
		}
	case "enter":
		return m.openProcDetail(), true
	case "/":
		openSearch(&m.procsSearch, &m.procsSearching, m.procsQuery)
	case "ctrl+u":
		m.procsQuery = ""
		m.procsSearch.SetValue("")
		m.resetProcsView()
	default:
		return nil, false
	}
	return nil, true
}

// resetProcsView re-sorts/re-filters the list and puts the cursor back on
// the first row: after a sort, tree or filter change, the old position names
// a different process.
func (m *Model) resetProcsView() {
	m.procsSel = 0
	m.procsNotice.clear()
	m.refreshProcs()
	m.procsVP.GotoTop()
}

func (m *Model) procSearchUpdate(msg tea.Msg) tea.Cmd {
	out, cmd := updateSearch(&m.procsSearch, &m.procsSearching, msg)
	if out == searchSubmitted {
		m.procsQuery = submittedQuery(m.procsSearch)
		m.procsSel = 0
		m.refreshProcs()
		m.procsVP.GotoTop()
	}
	return cmd
}

// confirmKill answers the pending y/N kill prompt.
func (m *Model) confirmKill(key string) tea.Cmd {
	kp := *m.procsKill
	m.procsKill = nil
	switch key {
	case "y", "Y", "enter":
	default: // n / esc / anything else cancels
		return nil
	}
	notice := okStyle.Render(
		fmt.Sprintf("sent %s to %s (%d)", kp.signal(), kp.name, kp.pid))
	if err := probe.KillProcess(kp.pid, kp.start, kp.hard); err != nil {
		notice = errStyle.Render(
			fmt.Sprintf("%s %d failed: %v", kp.signal(), kp.pid, err))
	}
	m.setProcsNotice(notice)
	var cmds []tea.Cmd
	if c := m.queueUser(fetchProcs, m.fetchProcsCmd); c != nil {
		cmds = append(cmds, c)
	}
	if m.detail != nil {
		m.detail.notice = notice
		cmds = append(cmds, fetchProcDetailCmd(m.detail.pid))
	}
	return tea.Batch(cmds...)
}

// procsDisplayCap is the fallback bound on rendered process rows (the
// viewport scrolls within it) for a model built without a sanitized config.
const procsDisplayCap = 200

// procsCap is the configured cap on rendered process rows.
func (m Model) procsCap() int {
	if m.cfg.ProcsCap > 0 {
		return m.cfg.ProcsCap
	}
	return procsDisplayCap
}

type procSort int

const (
	sortCPU procSort = iota
	sortMem
	sortIO
	sortPID
	sortName
	numProcSorts
)

func (s procSort) String() string {
	switch s {
	case sortMem:
		return "MEM"
	case sortIO:
		return "I/O"
	case sortPID:
		return "PID"
	case sortName:
		return "NAME"
	default:
		return "CPU"
	}
}

// killPrompt holds the pending kill confirmation.
type killPrompt struct {
	pid   int32
	start uint64 // with pid, the process's identity; see probe.KillProcess
	name  string
	hard  bool // true = SIGKILL, false = SIGTERM
}

func (k killPrompt) signal() string {
	if k.hard {
		return "SIGKILL"
	}
	return "SIGTERM"
}

// setProcsNotice shows a transient status line on the Processes tab.
func (m *Model) setProcsNotice(s string) { m.procsNotice.set(s) }

func (m Model) viewProcs() string {
	innerW := max(10, m.boxWidth()-2)

	// Status line: kill prompt > notice > search/filter.
	statusLine := subtleStyle.Render("Press / to search")
	if m.procsQuery != "" {
		statusLine = subtleStyle.Render("Filter: ") + titleStyle.Render(m.procsQuery) + subtleStyle.Render("  (/ change, ctrl+u clear)")
	}
	if m.procsSearching {
		statusLine = m.procsSearch.View()
	}
	if n := m.procsNotice.get(); n != "" && !m.procsSearching {
		statusLine = n
	}
	if m.procsKill != nil {
		kp := *m.procsKill
		style := warnStyle
		if kp.hard {
			style = errStyle
		}
		statusLine = style.Render(fmt.Sprintf("Send %s to %s (pid %d)?", kp.signal(), kp.name, kp.pid)) +
			subtleStyle.Render("  y / N")
	}
	statusLine = clampToWidthOneLine(statusLine, innerW)

	// Detail line: full command line of the selected process.
	detailLine := subtleStyle.Render("—")
	if p, ok := m.selectedProc(); ok {
		cmd := p.CmdLine
		if strings.TrimSpace(cmd) == "" {
			cmd = p.Name
		}
		detailLine = subtleStyle.Render(clampToWidthOneLine(
			fmt.Sprintf("pid %d  %s  %s", p.PID, p.User, cmd), innerW))
	}

	content := statusLine + "\n" + detailLine + "\n\n" + m.procsHeader + "\n" + m.procsVP.View()
	return m.box(content)
}

// procsCols computes the process-table column widths for the current
// viewport; the header and the rows must agree on them.
func (m Model) procsCols() (colPID, colUser, colName, colCPU, colMem, colRSS, colIO, colStat int) {
	w := m.procsVP.Width
	if w <= 0 {
		w = 120
	}

	colPID, colUser, colCPU, colMem, colRSS, colStat = 7, 10, 7, 7, 10, 3
	// The I/O column answers "what is thrashing the card", which is the
	// question that matters most on an SD-booted board — but it costs 11
	// columns, so a narrow terminal keeps the name instead.
	colIO = 11
	if w < 92 {
		colIO = 0
	}
	nameCap := 30
	if m.procsTree && m.procsQuery == "" {
		nameCap = 48 // leave room for tree-branch indentation
	}
	fixed := colPID + colUser + colCPU + colMem + colRSS + colStat + 14
	if colIO > 0 {
		fixed += colIO + 2
	}
	colName = max(12, w-fixed)
	if colName > nameCap {
		colName = nameCap
	}
	return colPID, colUser, colName, colCPU, colMem, colRSS, colIO, colStat
}

func (m Model) buildProcsHeader() string {
	w := m.procsVP.Width
	if w <= 0 {
		w = 120
	}

	colPID, colUser, colName, colCPU, colMem, colRSS, colIO, colStat := m.procsCols()

	h := fmt.Sprintf("  %s  %s  %s  %s  %s  %s",
		padRight("PID", colPID),
		padRight("USER", colUser),
		padRight("NAME", colName),
		padRight("CPU%", colCPU),
		padRight("MEM%", colMem),
		padRight("RSS", colRSS),
	)
	total := colPID + colUser + colName + colCPU + colMem + colRSS + colStat + 14
	if colIO > 0 {
		h += "  " + padRight("DISK I/O", colIO)
		total += colIO + 2
	}
	h += "  " + padRight("S", colStat)
	sep := rule(min(w, total))

	view := "flat"
	if m.procsTree {
		view = "tree"
		if m.procsQuery != "" {
			view = "tree (flat while filtered)"
		}
	}
	title := fmt.Sprintf("Processes  sort: %s  view: %s",
		titleStyle.Render(m.procsSort.String()),
		titleStyle.Render(view))
	hint := subtleStyle.Render("↑↓ select • s sort • t tree • k SIGTERM • K SIGKILL • / filter")
	return title + "  " + hint + "\n\n" + h + "\n" + sep
}

// computeProcsView filters m.procs by the active query, sorts by the active
// sort mode, and caps the result for rendering.
func (m Model) computeProcsView() []probe.ProcInfo {
	q := m.procsQuery
	out := make([]probe.ProcInfo, 0, len(m.procs))
	for _, p := range m.procs {
		name := p.Name
		if name == "" {
			name = "-"
		}
		if q != "" && !(containsFold(name, q) ||
			containsFold(fmt.Sprintf("%d", p.PID), q) ||
			containsFold(p.User, q) ||
			containsFold(p.CmdLine, q)) {
			continue
		}
		out = append(out, p)
	}

	m.sortProcSlice(out)

	if cap := m.procsCap(); len(out) > cap {
		out = out[:cap]
	}
	return out
}

// sortProcSlice orders ps in place by the active process sort mode.
func (m Model) sortProcSlice(ps []probe.ProcInfo) {
	// Ties (most rows sit at 0.0% CPU) fall back to numeric PID; left to
	// the /proc listing they came out in text order, PID 114 after 1139.
	sort.SliceStable(ps, func(i, j int) bool {
		a, b := ps[i], ps[j]
		switch m.procsSort {
		case sortMem:
			if a.MemPct != b.MemPct {
				return a.MemPct > b.MemPct
			}
		case sortIO:
			if ai, bi := a.IOReadBps+a.IOWriteBps, b.IOReadBps+b.IOWriteBps; ai != bi {
				return ai > bi
			}
		case sortName:
			if an, bn := strings.ToLower(a.Name), strings.ToLower(b.Name); an != bn {
				return an < bn
			}
		case sortPID:
		default:
			if a.CPUPct != b.CPUPct {
				return a.CPUPct > b.CPUPct
			}
		}
		return a.PID < b.PID
	})
}

// computeProcsTree builds a depth-first ordering of m.procs as a process
// tree, sorting siblings by the active sort mode. It returns the ordered
// rows and a parallel slice of tree-branch prefixes. Used only when no
// search filter is active.
func (m Model) computeProcsTree() ([]probe.ProcInfo, []string) {
	byPID := make(map[int32]probe.ProcInfo, len(m.procs))
	for _, p := range m.procs {
		byPID[p.PID] = p
	}
	children := make(map[int32][]probe.ProcInfo)
	var roots []probe.ProcInfo
	for _, p := range m.procs {
		if _, ok := byPID[p.PPID]; ok && p.PPID != p.PID {
			children[p.PPID] = append(children[p.PPID], p)
		} else {
			roots = append(roots, p)
		}
	}
	m.sortProcSlice(roots)
	for pp := range children {
		m.sortProcSlice(children[pp])
	}

	var out []probe.ProcInfo
	var prefixes []string
	visited := make(map[int32]bool, len(m.procs))
	var walk func(p probe.ProcInfo, indent string, last, isRoot bool)
	walk = func(p probe.ProcInfo, indent string, last, isRoot bool) {
		if len(out) >= m.procsCap() || visited[p.PID] {
			return
		}
		visited[p.PID] = true

		prefix := ""
		childIndent := ""
		if !isRoot {
			if last {
				prefix = indent + "└─ "
				childIndent = indent + "   "
			} else {
				prefix = indent + "├─ "
				childIndent = indent + "│  "
			}
		}
		out = append(out, p)
		prefixes = append(prefixes, prefix)

		kids := children[p.PID]
		for i, k := range kids {
			walk(k, childIndent, i == len(kids)-1, false)
		}
	}
	for i, r := range roots {
		walk(r, "", i == len(roots)-1, true)
	}
	return out, prefixes
}

// refreshProcs recomputes the view, clamps the cursor, and re-renders.
func (m *Model) refreshProcs() {
	m.recomputeProcs()
	m.renderProcs()
}

// refreshProcsFollow is refreshProcs for new data: the list re-sorts on every
// sample, so a cursor that stayed on its row index would silently slide onto
// a different process — and k/K/enter would act on that one. Keep it on the
// same PID instead; only a process that is gone falls back to the clamp.
func (m *Model) refreshProcsFollow() {
	sel, had := m.selectedProc()
	m.recomputeProcs()
	if had {
		for i, p := range m.procsView {
			if p.PID == sel.PID {
				m.procsSel = i
				break
			}
		}
	}
	m.renderProcs()
}

func (m *Model) recomputeProcs() {
	if m.procsTree && m.procsQuery == "" {
		m.procsView, m.procsPrefix = m.computeProcsTree()
	} else {
		m.procsView = m.computeProcsView()
		m.procsPrefix = nil
	}
}

func (m *Model) renderProcs() {
	if m.procsSel >= len(m.procsView) {
		m.procsSel = len(m.procsView) - 1
	}
	if m.procsSel < 0 {
		m.procsSel = 0
	}
	m.procsHeader = m.buildProcsHeader()
	m.procsVP.SetContent(hardClipLinesToWidth(m.renderProcsText(), m.procsVP.Width))
	m.ensureProcVisible()
}

// rerenderProcs re-renders the (unchanged) view after a cursor move.
func (m *Model) rerenderProcs() {
	m.procsVP.SetContent(hardClipLinesToWidth(m.renderProcsText(), m.procsVP.Width))
	m.ensureProcVisible()
}

// ensureProcVisible scrolls the viewport so the cursor row stays on screen.
func (m *Model) ensureProcVisible() {
	h := m.procsVP.Height
	if h <= 0 {
		return
	}
	if m.procsSel < m.procsVP.YOffset {
		m.procsVP.SetYOffset(m.procsSel)
	} else if m.procsSel >= m.procsVP.YOffset+h {
		m.procsVP.SetYOffset(m.procsSel - h + 1)
	}
}

func (m Model) selectedProc() (probe.ProcInfo, bool) {
	if m.procsSel >= 0 && m.procsSel < len(m.procsView) {
		return m.procsView[m.procsSel], true
	}
	return probe.ProcInfo{}, false
}

func (m Model) renderProcsText() string {
	var b strings.Builder

	colPID, colUser, colName, colCPU, colMem, colRSS, colIO, colStat := m.procsCols()

	if len(m.procs) == 0 {
		b.WriteString("No data (yet)…\n")
		return b.String()
	}
	if len(m.procsView) == 0 {
		b.WriteString(subtleStyle.Render("No processes match the filter.") + "\n")
		return b.String()
	}

	q := m.procsQuery
	for i, p := range m.procsView {
		name := p.Name
		if name == "" {
			name = "-"
		}
		user := p.User
		if user == "" {
			user = "-"
		}

		selected := i == m.procsSel
		marker := "  "
		if selected {
			marker = "▸ "
		}

		if len(m.procsPrefix) == len(m.procsView) {
			name = m.procsPrefix[i] + name
		}

		pidS := padRight(trunc(fmt.Sprintf("%d", p.PID), colPID), colPID)
		userS := padRight(trunc(user, colUser), colUser)
		nameS := padRight(trunc(name, colName), colName)
		cpuS := padRight(fmt.Sprintf("%5.1f", p.CPUPct), colCPU)
		memS := padRight(fmt.Sprintf("%5.1f", p.MemPct), colMem)
		rssS := padRight(probe.HumanBytes(p.MemRSS), colRSS)
		statS := padRight(p.Status, colStat)

		row := fmt.Sprintf("%s%s  %s  %s  %s  %s  %s",
			marker, pidS, userS, nameS, cpuS, memS, rssS)
		if colIO > 0 {
			row += "  " + padRight(trunc(procIOText(p), colIO), colIO)
		}
		row += "  " + statS

		if selected {
			b.WriteString(selectedStyle.Render(row) + "\n")
		} else {
			row = highlightFold(row, q)
			b.WriteString(row + "\n")
		}
	}

	return b.String()
}

// procIOText renders a process's combined block-I/O rate. "-" means the
// counters were unreadable (another user's process without CAP_SYS_PTRACE),
// which is a different statement from a confident zero.
func procIOText(p probe.ProcInfo) string {
	if !p.IOKnown {
		return "-"
	}
	total := p.IOReadBps + p.IOWriteBps
	if total <= 0 {
		return ""
	}
	return probe.HumanBytesPerSec(total)
}
